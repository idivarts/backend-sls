package design

/*
A film rendered on someone's own computer, landed where the post can show it.

── Why this exists at all ──────────────────────────────────────────────────
Trendly Studio renders LOCALLY. Its Export button goes to the HyperFrames
CLI running on the user's machine, which writes an MP4 into the project
directory and tells nobody. The cloud never hears about it: no renderUrl on
the design, no attachment on the post, so a content whose film had already
been exported still read "This post has a design and no film in it".

The web does not have this problem — there, Export enqueues the render
worker, which finishes by writing renderUrl on the design AND the video
attachment on the content (services/render-worker → setDesignV3Result).
That path is proven, and this is the desktop's way onto it.

── Why upload rather than re-render in the cloud ───────────────────────────
Re-rendering would need no new endpoint: push the project, enqueue the
worker, done. It is also the wrong trade. The user has already waited for
a render and already has the exact bytes; paying for a Fargate render of
the same film, and waiting again, to produce a file they are looking at is
work for its own sake. So the desktop sends the file it has.

── Why two calls, and why the bytes never pass through here ───────────────
A reel is tens of megabytes and API Gateway's payload ceiling is single
digits, so the transfer goes device → bucket directly, exactly as every
other user upload does. This issues the pre-signed PUT, and then confirms
the object actually landed before claiming a render on the design.

⚠️ THE KEY IS NOT TRUSTED. The second call echoes back the key the first
one handed out, and a client is free to echo a different one — a key under
another brand's prefix, or a project file it would rather have overwritten.
So the key is checked against THIS design's render prefix before anything
reads it, and that check is a test, not a comment.
*/

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/mediastore"
)

// studioRenderPrefix is where a design's Studio renders live.
//
// ⚠️ OUTSIDE design-projects/, and that is the whole point.
//
// Putting them under the design's own project root read better — one place
// for everything about a design — and was wrong twice over:
//
//   - Every push copies the current project prefix forward to build the
//     next revision (commitProject → mediastore.CopyPrefix). Renders
//     sitting under it would be copied too, so an 8MB film would be
//     duplicated into every revision, forever, for nothing.
//   - The listing helpers guard their argument against the design project
//     pattern, which a renders subdirectory does not match — so the one
//     call that checked whether the upload landed could never succeed.
//
// A sibling prefix has neither problem. The bucket and its distribution
// serve the whole key space (the render worker's own output lives under
// uploads/), so nothing about the URL changes.
func studioRenderPrefix(brandID, designID string) string {
	return fmt.Sprintf("design-renders/%s/%s", brandID, designID)
}

// newStudioRenderKey names one render.
//
// Timestamped and random rather than "render.mp4": a render is IMMUTABLE
// once written (the worker's uploads are too, for the same reason) and the
// CDN caches it hard. Reusing a key would serve yesterday's film from the
// edge while S3 had today's — the failure the project files carry a
// no-cache header to avoid, which a render must not need.
func newStudioRenderKey(brandID, designID string) string {
	return newStudioRenderKeyExt(brandID, designID, ".mp4")
}

// newStudioRenderKeyExt is the same key with a chosen extension, because a
// design is no longer always a film: a still exports one PNG and a carousel
// exports up to ten, and an mp4-suffixed PNG is a file CloudFront serves as
// video/mp4 — which the app then tries to play.
//
// ⚠️ THE EXTENSION IS SANITISED, not trusted. It reaches here from a request's
// content type, and this key is the one we SIGN: a "../../index.html" dressed
// up as an extension would hand out a pre-signed PUT over the design's own
// project. ownsStudioRenderKey guards the read side; this guards the write
// side, and the two are not the same call.
func newStudioRenderKeyExt(brandID, designID, ext string) string {
	return fmt.Sprintf("%s/%d-%s%s",
		studioRenderPrefix(brandID, designID),
		time.Now().UnixMilli(),
		uuid.NewString()[:8],
		safeRenderExt(ext),
	)
}

// safeRenderExt reduces an extension to a dot and letters or digits, falling
// back to .mp4 — what every Studio render was before stills existed.
func safeRenderExt(ext string) string {
	ext = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ext)), ".")
	if ext == "" || len(ext) > 5 {
		return ".mp4"
	}
	for _, r := range ext {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return ".mp4"
		}
	}
	return "." + ext
}

// renderExtForContentType maps a content type to a file extension through a
// FIXED table.
//
// A table and not a parse of the subtype: the value is whatever a client sent,
// and the extension ends up in a key we sign. Anything unrecognised is an mp4,
// which is what the desktop has always uploaded.
func renderExtForContentType(contentType string) string {
	switch strings.ToLower(strings.TrimSpace(contentType)) {
	case "image/png":
		return ".png"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	default:
		return ".mp4"
	}
}

// ownsStudioRenderKey says whether a key is one of THIS design's renders.
//
// The whole safety of the second call rests here. Without it a client could
// name any key in the bucket and have the backend publish it as this post's
// film — another brand's render, or the design's own index.html.
//
// The trailing slash matters: design-projects/b/d2 must not pass the check
// for design d, and a prefix without it would let it.
func ownsStudioRenderKey(brandID, designID, key string) bool {
	if brandID == "" || designID == "" || key == "" {
		return false
	}
	if strings.Contains(key, "..") {
		return false
	}
	return strings.HasPrefix(key, studioRenderPrefix(brandID, designID)+"/")
}

type studioRenderURLRequest struct {
	// ContentType is advisory. The pre-sign does not bind it, so claiming
	// video/mp4 and sending something else is possible; nothing downstream
	// trusts it, and the app plays what the bytes are.
	ContentType string `json:"contentType"`
}

type studioRenderDoneRequest struct {
	Key        string `json:"key"`
	DurationMs int    `json:"durationMs"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`

	// ── Which file of which cut this is ─────────────────────────────────
	//
	// All five are optional, and a request carrying NONE of them is the
	// single film this endpoint has always taken — see isSingleFilm, which
	// is the only thing standing between today's behaviour and a new path.

	// Cut is the platform layout this file came out of; empty is the master
	// cut, the design's own index.html.
	Cut string `json:"cut"`
	// Index is the publish order within the cut: a carousel's slide number.
	Index int `json:"index"`
	// Type is "video" or "image". Empty reads as video.
	Type string `json:"type"`
	// PosterKey is a still for a video export, uploaded the same way and
	// checked by the same guard.
	PosterKey string `json:"posterKey,omitempty"`
	// SceneID is the slide this file came out of, so a per-slide re-export
	// can say WHICH slide failed rather than "slide 4".
	SceneID string `json:"sceneId,omitempty"`
}

// isSingleFilm reports whether this is the call this endpoint has always
// taken: one film, no cut, no index, nothing per-slide.
//
// ⚠️ ANY of the new fields takes the new path, including a poster on its own.
// The old path hardcodes an empty poster into SetDesignRenderResult, so
// treating "a master film with a poster" as the old case would accept the
// poster and silently drop it — and a dropped thumbnail looks like a render
// that produced a broken file.
func (r studioRenderDoneRequest) isSingleFilm() bool {
	return r.Cut == "" && r.Index == 0 && r.Type == "" && r.PosterKey == "" && r.SceneID == ""
}

// exportFromDoneRequest is the entry this call records.
//
// Split out and pure so the mapping is tested without S3 or a Firestore: the
// fields it fills are what decides where the file publishes and in what order,
// and every way of getting them wrong is invisible until someone looks at the
// post.
func exportFromDoneRequest(req studioRenderDoneRequest, url, posterURL string, bytes int64) trendlymodels.DesignExport {
	return trendlymodels.DesignExport{
		Index:      req.Index,
		CutKey:     req.Cut,
		Type:       trendlymodels.NormalizeExportType(req.Type),
		URL:        url,
		PosterURL:  posterURL,
		Width:      req.Width,
		Height:     req.Height,
		DurationMs: req.DurationMs,
		SceneID:    req.SceneID,
		Bytes:      bytes,
	}
}

// StudioRenderUploadURL hands out a pre-signed PUT for one render.
// POST /api/design/brands/:brandId/designs/:designId/studio-render/upload-url
func StudioRenderUploadURL(c *gin.Context) {
	brandID, designID, ok := guard(c, true)
	if !ok {
		return
	}
	var req studioRenderURLRequest
	_ = c.ShouldBindJSON(&req)

	ctx := c.Request.Context()
	d, err := trendlymodels.GetDesign(ctx, brandID, designID)
	if err != nil {
		log.Printf("studio render url %s/%s: reading the design: %v", brandID, designID, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not read the design"})
		return
	}
	if d == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no such design"})
		return
	}

	contentType := strings.TrimSpace(req.ContentType)
	if contentType == "" {
		contentType = "video/mp4"
	}

	// The extension follows the content type through a fixed table, so a
	// still's PNG is not signed as render.mp4 — CloudFront serves the key's
	// type, and the app would try to PLAY a photograph.
	ext := renderExtForContentType(contentType)
	key := newStudioRenderKeyExt(brandID, designID, ext)
	out, perr := mediastore.PresignUpload(ctx, mediastore.Spec{
		BrandID:     brandID,
		Target:      mediastore.TargetAttachment,
		ExactKey:    key,
		Filename:    "render" + ext,
		ContentType: contentType,
		// NoLibrary, like every other byte a design writes. A render is the
		// design's own artifact; a copy of it in the brand's media picker
		// would be noise at best, and something a person could delete out
		// from under a published post at worst.
		NoLibrary: true,
	})
	if perr != nil {
		log.Printf("studio render url %s/%s: signing: %v", brandID, designID, perr)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not start the upload"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"uploadUrl": out.UploadURL,
		"url":       out.URL,
		"key":       out.Key,
	})
}

// StudioRenderDone records a render whose bytes have landed.
// POST /api/design/brands/:brandId/designs/:designId/studio-render/done
func StudioRenderDone(c *gin.Context) {
	brandID, designID, ok := guard(c, true)
	if !ok {
		return
	}
	var req studioRenderDoneRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "say which render landed"})
		return
	}
	key := strings.TrimSpace(req.Key)
	if !ownsStudioRenderKey(brandID, designID, key) {
		// Deliberately not "that key is not yours": a caller probing for
		// other designs' keys learns nothing from this either way, and the
		// honest reading for the one legitimate caller — a desktop that
		// mixed up two designs — is that the key does not belong here.
		c.JSON(http.StatusBadRequest, gin.H{"error": "that is not this design's render"})
		return
	}

	ctx := c.Request.Context()
	d, err := trendlymodels.GetDesign(ctx, brandID, designID)
	if err != nil {
		log.Printf("studio render done %s/%s: reading the design: %v", brandID, designID, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not read the design"})
		return
	}
	if d == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no such design"})
		return
	}

	// Measured, not believed. A client that signed an upload and then
	// crashed mid-PUT would otherwise have the post claim a film at a URL
	// that 404s, which looks to the user like a broken player rather than a
	// failed upload.
	//
	// Stat, not a prefix listing: this is one object at one key, and the
	// listing helpers refuse a key that is not a design project — which is
	// what made every render 502 the first time around.
	size, found, serr := mediastore.Stat(ctx, mediastore.TargetAttachment, key)
	if serr != nil {
		log.Printf("studio render done %s/%s: checking %s: %v", brandID, designID, key, serr)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not check the upload"})
		return
	}
	if !found || size <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "that render has not finished uploading"})
		return
	}

	url, uerr := mediastore.PublicURL(mediastore.TargetAttachment, key)
	if uerr != nil {
		log.Printf("studio render done %s/%s: public url for %s: %v", brandID, designID, key, uerr)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not publish the render"})
		return
	}

	// Design first, content second — the order the render worker uses, and
	// for its reason: a crash between the two leaves a film marked rendered
	// but unattached, which is visible and retryable, rather than a post
	// carrying a video nothing points at.
	if req.isSingleFilm() {
		if rerr := trendlymodels.SetDesignRenderResult(ctx, brandID, designID, url, ""); rerr != nil {
			log.Printf("studio render done %s/%s: recording on the design: %v", brandID, designID, rerr)
			c.JSON(http.StatusBadGateway, gin.H{"error": "could not record the render"})
			return
		}

		if d.ContentID != "" {
			if aerr := trendlymodels.AttachRenderToContent(ctx, brandID, d.ContentID,
				designID, url, req.DurationMs, req.Width, req.Height); aerr != nil {
				// Best-effort, and said so in the answer. The render is safe on
				// the design and the desktop can ask again; failing the whole
				// call would make the user think the upload was wasted.
				log.Printf("studio render done %s/%s: attaching to content %s: %v",
					brandID, designID, d.ContentID, aerr)
				c.JSON(http.StatusOK, gin.H{"renderUrl": url, "attachedToContent": false})
				return
			}
		}

		c.JSON(http.StatusOK, gin.H{
			"renderUrl":         url,
			"attachedToContent": d.ContentID != "",
		})
		return
	}

	// ── One file of several ─────────────────────────────────────────────
	// A slide of a carousel, or a per-platform cut. Same upload, same guard,
	// same stat; what changes is that the file joins an ORDERED LIST instead
	// of being the design's one film.
	// ⚠️ NORMALISED HERE TOO, for the reason spelled out in
	// StudioExportComplete: this value is stored as DesignExport.CutKey and
	// is the join column ExportsForCut reads, while MarkDesignCutRendered
	// normalises its own. "Instagram" and "instagram" must not be two cuts.
	req.Cut = trendlymodels.NormalizeDesignCutKey(req.Cut)

	posterURL := studioRenderPosterURL(ctx, brandID, designID, req.PosterKey)
	export := exportFromDoneRequest(req, url, posterURL, size)
	if xerr := trendlymodels.UpsertDesignExport(ctx, brandID, designID, export); xerr != nil {
		log.Printf("studio render done %s/%s: recording export %s#%d: %v",
			brandID, designID, req.Cut, req.Index, xerr)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not record the render"})
		return
	}

	// The MASTER cut's first file is still the design's own render, so the
	// header, the publish gate and everything else that reads renderUrl keeps
	// working for a still exactly as it does for a film.
	//
	// ⚠️ It marks the DESIGN rendered on slide 1 of a carousel, while slides 2
	// onward are still uploading. That is deliberately left as it is here:
	// deciding when a multi-file export is COMPLETE belongs to whatever
	// orchestrates the sweep, not to a per-file callback that cannot know how
	// many files are coming.
	// A cut's FIRST file moves its chip off "pending", which is the one
	// thing a per-file callback can honestly say: files are arriving.
	//
	// ⚠️ "rendering", never "rendered". Marking a cut rendered here would
	// declare a six-slide carousel finished on slide 1 — the same mistake
	// the master-cut branch below documents. StudioExportComplete, which
	// knows every file landed, is the only writer of "rendered".
	//
	// Best-effort: the export is already recorded, and failing the call now
	// would report a lost render that was not lost.
	if req.Cut != "" && req.Index == 0 {
		if merr := trendlymodels.MarkDesignCutRendering(ctx, brandID, designID, req.Cut); merr != nil {
			log.Printf("studio render done %s/%s: marking cut %q rendering: %v",
				brandID, designID, req.Cut, merr)
		}
	}

	if req.Cut == "" && req.Index == 0 {
		if rerr := trendlymodels.SetDesignRenderResult(ctx, brandID, designID, url, posterURL); rerr != nil {
			log.Printf("studio render done %s/%s: recording on the design: %v", brandID, designID, rerr)
			c.JSON(http.StatusBadGateway, gin.H{"error": "could not record the render"})
			return
		}
	}

	attached := false
	if d.ContentID != "" {
		attached = attachCutExports(ctx, brandID, designID, d.ContentID, req.Cut)
	}
	c.JSON(http.StatusOK, gin.H{
		"renderUrl":         url,
		"attachedToContent": attached,
	})
}

// studioRenderPosterURL turns a poster key into a URL, or returns empty.
//
// ⚠️ The poster goes through ownsStudioRenderKey too. It is a second key the
// client echoes back, and without the check it is the same hole the render key
// would be: name another brand's object and have the backend publish it as
// this post's thumbnail.
//
// A poster that did not land is DROPPED rather than failing the call. The
// film is the thing the user waited for; a thumbnail URL that 404s draws a
// broken image, which is why SetDesignRenderResult refuses to write an empty
// one — and a missing poster is the same case one step earlier.
func studioRenderPosterURL(ctx context.Context, brandID, designID, posterKey string) string {
	posterKey = strings.TrimSpace(posterKey)
	if posterKey == "" {
		return ""
	}
	if !ownsStudioRenderKey(brandID, designID, posterKey) {
		log.Printf("studio render done %s/%s: poster key %q is not this design's; dropping it",
			brandID, designID, posterKey)
		return ""
	}
	if size, found, serr := mediastore.Stat(ctx, mediastore.TargetAttachment, posterKey); serr != nil || !found || size <= 0 {
		log.Printf("studio render done %s/%s: poster %s has not landed (found=%v err=%v); dropping it",
			brandID, designID, posterKey, found, serr)
		return ""
	}
	url, uerr := mediastore.PublicURL(mediastore.TargetAttachment, posterKey)
	if uerr != nil {
		log.Printf("studio render done %s/%s: public url for poster %s: %v", brandID, designID, posterKey, uerr)
		return ""
	}
	return url
}

// attachCutExports puts a cut's WHOLE current list on wherever that cut goes.
//
// ⚠️ The design is re-read rather than the one new file being attached on its
// own. `attachments` is replaced whole, so attaching slide 4 alone would leave
// a post holding exactly one slide — and the list this file just joined is the
// only thing that knows about the other five. The read is strongly consistent,
// so it sees at least this call's own write, and seeing a later slide's too is
// better rather than worse.
//
// Best-effort, like the single-film path: the files are safe on the design and
// the desktop can ask again, and failing the call would tell the user their
// upload was wasted when it was not.
func attachCutExports(ctx context.Context, brandID, designID, contentID, cutKey string) bool {
	d, err := trendlymodels.GetDesign(ctx, brandID, designID)
	if err != nil || d == nil {
		log.Printf("studio render done %s/%s: re-reading for the export list: %v", brandID, designID, err)
		return false
	}
	exports := d.ExportsForCut(cutKey)
	if len(exports) == 0 {
		// Cannot happen after a successful upsert, and is not worth a 502 if
		// it does: an empty list would CLEAR the post's media, which the model
		// refuses, and silence is the right answer to "nothing to attach".
		log.Printf("studio render done %s/%s: cut %q has no exports to attach", brandID, designID, cutKey)
		return false
	}

	platforms, generic := trendlymodels.RouteExportsForCut(d, cutKey)
	if generic {
		if aerr := trendlymodels.AttachExportsToContent(ctx, brandID, contentID, designID, exports,
			trendlymodels.DesignContentMirror{
				DesignID:   designID,
				DurationMs: d.DurationMs,
				Width:      d.Format.Width,
				Height:     d.Format.Height,
			}); aerr != nil {
			log.Printf("studio render done %s/%s: attaching to content %s: %v",
				brandID, designID, contentID, aerr)
			return false
		}
		return true
	}

	// Every platform this cut serves, and a failure on one does not stop the
	// others: two LinkedIn destinations share a cut, and half a cut landing is
	// better than none.
	ok := false
	for _, p := range platforms {
		if verr := trendlymodels.AttachExportsToVariation(ctx, brandID, contentID, p, exports); verr != nil {
			log.Printf("studio render done %s/%s: attaching cut %q to the %s variation: %v",
				brandID, designID, cutKey, p, verr)
			continue
		}
		ok = true
	}
	return ok
}
