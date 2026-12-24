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
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/hfproject"
	"github.com/idivarts/backend-sls/pkg/mediastore"
)

// studioRenderPrefix is where a design's Studio renders live.
//
// Under the design's own project root, so the bucket reads as "everything
// about this design is in one place" and the render task role — scoped to
// design-projects/* — needs no widening. Renders sit in their own
// subdirectory so the copy-forward that builds the next revision, which
// walks the project prefix, never mistakes a 30MB MP4 for a source file.
func studioRenderPrefix(brandID, designID string) string {
	return hfproject.Prefix(brandID, designID) + "/studio-renders"
}

// newStudioRenderKey names one render.
//
// Timestamped and random rather than "render.mp4": a render is IMMUTABLE
// once written (the worker's uploads are too, for the same reason) and the
// CDN caches it hard. Reusing a key would serve yesterday's film from the
// edge while S3 had today's — the failure the project files carry a
// no-cache header to avoid, which a render must not need.
func newStudioRenderKey(brandID, designID string) string {
	return fmt.Sprintf("%s/%d-%s.mp4",
		studioRenderPrefix(brandID, designID),
		time.Now().UnixMilli(),
		uuid.NewString()[:8],
	)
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

	key := newStudioRenderKey(brandID, designID)
	out, perr := mediastore.PresignUpload(ctx, mediastore.Spec{
		BrandID:     brandID,
		Target:      mediastore.TargetAttachment,
		ExactKey:    key,
		Filename:    "render.mp4",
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
	// failed upload. Listing the object is the cheapest proof it is there.
	objs, lerr := mediastore.ListPrefixDetailed(ctx, mediastore.TargetAttachment, key)
	if lerr != nil {
		log.Printf("studio render done %s/%s: checking %s: %v", brandID, designID, key, lerr)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not check the upload"})
		return
	}
	var size int64
	for _, o := range objs {
		if o.Path == key {
			size = o.Size
			break
		}
	}
	if size <= 0 {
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
}
