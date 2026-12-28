package design

/*
A multi-file export, landed as ONE thing.

── The gap this closes ─────────────────────────────────────────────────────
`studio-render/done` takes one file at a time, which is right: each file is
uploaded separately, each has its own pre-signed PUT, and each is confirmed
against the bucket on its own. But it also does this, at the end:

	if req.Cut == "" && req.Index == 0 {
		SetDesignRenderResult(...)   // the DESIGN is now "rendered"
	}

On slide 1 of a ten-slide carousel. Slides 2..10 are still uploading, the
design reads `renderStatus: done` with a `renderUrl`, and the publish gate —
which reads exactly that — says the post is ready. Press publish there and a
ten-slide carousel goes out with one slide in it, or fails the two-item
minimum complaining the carousel needs two images about a carousel that has
ten.

The comment in studio_render.go is honest about why it stops there: "deciding
when a multi-file export is COMPLETE belongs to whatever orchestrates the
sweep, not to a per-file callback that cannot know how many files are
coming." This is that orchestrator's endpoint.

── Why a second call rather than a count on the first ──────────────────────
An `expected: 10` field on `done` would let each call ask "am I the last
one?", and every answer would be a guess: the calls are concurrent, Firestore
array writes serialise through a transaction, and the ninth call can observe
ten entries because the tenth landed first. Worse, a slide that fails to
upload means the count is never reached and the design stays "rendering"
forever with nine finished files on it.

One call that names the WHOLE list has neither problem. It is also the only
shape that can write the list atomically — ReplaceDesignExportsForCut, not
ten upserts — which is what makes a re-export that produced FEWER slides than
the last one drop the leftovers instead of publishing a slide the design no
longer has.

── What it does NOT do ─────────────────────────────────────────────────────
It does not publish, and it does not schedule. It lands files on the design,
attaches them to the post (or to the variations the cut serves), and stops.
Pressing publish stays a person's action.
*/

import (
	"log"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/mediastore"
)

// studioExportFile is one artifact of a multi-file export, already uploaded.
type studioExportFile struct {
	// Key is the object the client PUT, as studio-render/upload-url handed it
	// out. Checked against this design's render prefix, never trusted.
	Key string `json:"key"`
	// Index is the publish order within the cut. A carousel's slide number.
	Index int `json:"index"`
	// Type is "video" or "image". Empty reads as video, which is what every
	// export before stills existed was.
	Type string `json:"type"`
	// PosterKey is a still for a video export, uploaded the same way and
	// checked by the same guard.
	PosterKey  string `json:"posterKey,omitempty"`
	SceneID    string `json:"sceneId,omitempty"`
	DurationMs int    `json:"durationMs,omitempty"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
}

type studioExportCompleteRequest struct {
	// Cut is the platform layout these files came out of; empty is the
	// master cut, the design's own index.html.
	Cut string `json:"cut"`
	// Files is the COMPLETE list for that cut, in any order — Index decides
	// publish order, not position in this array.
	Files []studioExportFile `json:"files"`
}

// maxExportFilesPerCall bounds one call.
//
// Ten is the carousel cap (MaxCarouselSlides) and a film is one file, so
// nothing legitimate needs more. A little headroom above it rather than
// exactly ten: a design whose editor has not yet been taught the cap should
// get the named, actionable refusal below rather than a silently truncated
// carousel.
const maxExportFilesPerCall = 24

// StudioExportComplete records a whole multi-file export at once.
// POST /api/design/brands/:brandId/designs/:designId/studio-render/complete
func StudioExportComplete(c *gin.Context) {
	brandID, designID, ok := guard(c, true)
	if !ok {
		return
	}
	var req studioExportCompleteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "say which files landed"})
		return
	}
	// ⚠️ NORMALISED ONCE, HERE. req.Cut is stored on every export as
	// DesignExport.CutKey, and it is also the join column ExportsForCut
	// reads. MarkDesignCutRendered normalises its own argument and
	// ReplaceDesignExportsForCut does not, so a client sending "Instagram"
	// got a cut marked rendered whose exports ExportsForCut("instagram")
	// could never find: the chip read "rendered, 0 files" and nothing
	// reached the post.
	req.Cut = trendlymodels.NormalizeDesignCutKey(req.Cut)

	if len(req.Files) == 0 {
		// Refused rather than treated as "clear this design's exports". An
		// export has never meant "take the media off this post", and
		// AttachExportsToContent refuses an empty slice for the same reason —
		// this is that refusal one step earlier, where it can say so.
		c.JSON(http.StatusBadRequest, gin.H{"error": "an export with no files is not an export"})
		return
	}
	if len(req.Files) > maxExportFilesPerCall {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "that is more files than one export can hold",
			"max":   maxExportFilesPerCall,
		})
		return
	}
	if dup, ok := duplicateExportIndex(req.Files); ok {
		// Two files claiming slide 3 would publish one of them twice and push
		// the rest of the carousel along by one — and which one wins would
		// depend on upload order, so the same export would land differently on
		// a retry. Named so the desktop can say which slide it double-counted.
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "two files claim the same slide",
			"index": dup,
		})
		return
	}

	ctx := c.Request.Context()
	d, err := trendlymodels.GetDesign(ctx, brandID, designID)
	if err != nil {
		log.Printf("studio export complete %s/%s: reading the design: %v", brandID, designID, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not read the design"})
		return
	}
	if d == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no such design"})
		return
	}

	exports, ok := resolveExportFiles(c, brandID, designID, req.Cut, req.Files, "studio export complete")
	if !ok {
		return
	}

	// ⚠️ REPLACE, not upsert-each. A re-export that produced fewer slides than
	// the previous run would otherwise leave slide 6 of the old run behind, and
	// the post would publish a slide the design no longer has. One write, one
	// transaction, so no reader ever sees a half-replaced list.
	if xerr := trendlymodels.ReplaceDesignExportsForCut(ctx, brandID, designID, req.Cut, exports); xerr != nil {
		log.Printf("studio export complete %s/%s: recording %d export(s) for cut %q: %v",
			brandID, designID, len(exports), req.Cut, xerr)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not record the export"})
		return
	}

	// The cut produced its files, so its chip stops reading "pending".
	// renderedPrefix is what makes "rendered, then edited" tellable later —
	// see CutRenderState, which derives "stale" from exactly this.
	// Best-effort: the files are on the design either way, and failing here
	// would tell the user their export was wasted when it was not.
	//
	// ⚠️ HERE and not in the per-file studio-render/done path. This endpoint
	// knows the WHOLE cut finished; `done` knows one file landed, and marking
	// from there would declare a 6-slide cut rendered on slide 1 — the same
	// bug this endpoint exists to fix for renderUrl.
	if req.Cut != "" {
		if merr := trendlymodels.MarkDesignCutRendered(ctx, brandID, designID, req.Cut, d.ProjectPrefix); merr != nil {
			log.Printf("studio export complete %s/%s: marking cut %q rendered: %v",
				brandID, designID, req.Cut, merr)
		}
	}

	// ── NOW the design is rendered ──────────────────────────────────────
	// After the whole list is on the document, not after slide 1. This is the
	// difference between this endpoint and ten calls to studio-render/done:
	// renderUrl is what the publish gate reads, and it must not become true
	// while slides are still missing.
	//
	// Only for the MASTER cut: a per-platform cut's film is that platform's,
	// not the design's own, and marking the design rendered from a TikTok
	// export would say a design with no master film has one.
	primary := primaryStudioExportURL(exports)
	if req.Cut == "" && primary.URL != "" {
		if rerr := trendlymodels.SetDesignRenderResult(ctx, brandID, designID, primary.URL, primary.PosterURL); rerr != nil {
			log.Printf("studio export complete %s/%s: recording on the design: %v", brandID, designID, rerr)
			c.JSON(http.StatusBadGateway, gin.H{"error": "could not record the export"})
			return
		}
	}

	attached := false
	if d.ContentID != "" {
		// attachCutExports re-reads the design and attaches the cut's WHOLE
		// current list, which is now exactly what this call wrote. Best-effort,
		// like every other attach: the files are safe on the design and the
		// desktop can ask again, and failing here would tell the user their
		// upload was wasted when it was not.
		attached = attachCutExports(ctx, brandID, designID, d.ContentID, req.Cut)
	}

	c.JSON(http.StatusOK, gin.H{
		"exports":           len(exports),
		"renderUrl":         primary.URL,
		"attachedToContent": attached,
	})
}

// resolveExportFiles turns the files a client says it uploaded into the
// entries this design will store, or answers the request and returns false.
//
// Shared by the complete and the partial hand-in because the checks are the
// same checks and the one that matters is a security check: the key is echoed
// back by the client, so without ownsStudioRenderKey a caller could name any
// object in the bucket and have the backend publish it as this post's media.
// Two copies of that guard is one copy too many.
//
// ⚠️ EVERY file is checked before ANY entry is returned. A half-uploaded
// carousel must not half-land: the caller writes the whole list in one
// transaction, and a list assembled past a missing object would record an
// export whose URL 404s — which reads to the user as a broken player rather
// than a failed upload.
func resolveExportFiles(
	c *gin.Context,
	brandID, designID, cut string,
	files []studioExportFile,
	logTag string,
) ([]trendlymodels.DesignExport, bool) {
	ctx := c.Request.Context()
	exports := make([]trendlymodels.DesignExport, 0, len(files))
	for _, f := range files {
		key := strings.TrimSpace(f.Key)
		if !ownsStudioRenderKey(brandID, designID, key) {
			// Same wording as studio-render/done: a caller probing for other
			// designs' keys learns nothing from this either way, and the
			// honest reading for the one legitimate caller — a desktop that
			// mixed up two designs — is that the key does not belong here.
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "that is not this design's render",
				"index": f.Index,
			})
			return nil, false
		}
		// Measured, not believed — a client that signed an upload and then
		// crashed mid-PUT would otherwise have the post claim media at a URL
		// that 404s.
		size, found, serr := mediastore.Stat(ctx, mediastore.TargetAttachment, key)
		if serr != nil {
			log.Printf("%s %s/%s: checking %s: %v", logTag, brandID, designID, key, serr)
			c.JSON(http.StatusBadGateway, gin.H{"error": "could not check the upload"})
			return nil, false
		}
		if !found || size <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "that file has not finished uploading",
				"index": f.Index,
			})
			return nil, false
		}
		url, uerr := mediastore.PublicURL(mediastore.TargetAttachment, key)
		if uerr != nil {
			log.Printf("%s %s/%s: public url for %s: %v", logTag, brandID, designID, key, uerr)
			c.JSON(http.StatusBadGateway, gin.H{"error": "could not publish the export"})
			return nil, false
		}
		exports = append(exports, trendlymodels.DesignExport{
			Index:      f.Index,
			CutKey:     cut,
			Type:       trendlymodels.NormalizeExportType(f.Type),
			URL:        url,
			PosterURL:  studioRenderPosterURL(ctx, brandID, designID, f.PosterKey),
			Width:      f.Width,
			Height:     f.Height,
			DurationMs: f.DurationMs,
			SceneID:    f.SceneID,
			Bytes:      size,
		})
	}
	return exports, true
}

// duplicateExportIndex finds the first (cut, index) pair claimed twice.
//
// Pure and separate so the rule is tested without a Firestore: mergeExport
// treats the pair as an identity and silently drops the later entry, so two
// files at index 3 would publish one slide twice and the symptom would be a
// carousel one slide short with no error anywhere.
func duplicateExportIndex(files []studioExportFile) (int, bool) {
	seen := make(map[int]bool, len(files))
	for _, f := range files {
		if seen[f.Index] {
			return f.Index, true
		}
		seen[f.Index] = true
	}
	return 0, false
}

// studioExportPrimary is the one file that stands for a design's output.
type studioExportPrimary struct {
	URL       string
	PosterURL string
}

// primaryStudioExportURL picks it: the first VIDEO in publish order, falling
// back to the first export at all.
//
// ⚠️ The same rule as primaryExportURL in design_content.go, deliberately.
// The content screen's "this post has a film" test reads designV3Ref.renderUrl
// and the design header reads the design's own renderUrl; if the two chose
// differently, a carousel would read as rendered in one place and not the
// other. A mixed carousel names its video because that is the thing a player
// can open.
//
// The poster travels with it, and only when it is a DIFFERENT file: a
// photograph is already its own poster, and SetDesignRenderResult refuses to
// write an empty one because a thumbnail URL that 404s draws a broken image.
func primaryStudioExportURL(exports []trendlymodels.DesignExport) studioExportPrimary {
	ordered := make([]trendlymodels.DesignExport, len(exports))
	copy(ordered, exports)
	for i := 1; i < len(ordered); i++ {
		for j := i; j > 0 && ordered[j].Index < ordered[j-1].Index; j-- {
			ordered[j], ordered[j-1] = ordered[j-1], ordered[j]
		}
	}
	for _, e := range ordered {
		if e.IsVideo() {
			return studioExportPrimary{URL: e.URL, PosterURL: e.PosterURL}
		}
	}
	if len(ordered) == 0 {
		return studioExportPrimary{}
	}
	return studioExportPrimary{URL: ordered[0].URL}
}
