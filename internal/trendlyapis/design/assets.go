package design

import (
	"log"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/hfproject"
	"github.com/idivarts/backend-sls/pkg/mediastore"
)

/*
 * Getting a LOCAL design's media into the cloud.
 *
 * ── The gap these close ────────────────────────────────────────────────────
 * A design made in Trendly Studio on somebody's computer could never become a
 * cloud design, so it could never have a post, cuts, or anything else Trendly
 * does. Creating the document and pushing looked like all it needed — both
 * endpoints already exist — but a push carries SOURCE ONLY. `collectPush`
 * filters through `travelsBack`, which refuses .mp4 and .jpg deliberately:
 * for a design pulled FROM the cloud that is right, because its media is
 * already in the bucket and `commitProject` copies it forward from the
 * previous revision.
 *
 * A local-first design has no previous revision and its media has never left
 * the laptop. Create-then-push would have produced a cloud design whose film
 * references files that are not there — a render failing on missing media,
 * which looks like a bug in the render rather than in the handover.
 *
 * So the media goes up FIRST, to the design's own root prefix, and then
 * `projectPrefix` is set to it. The first push then copies it forward exactly
 * as it would any other revision's media. No new copy path, no reference
 * rewriting, and the project in the bucket has the same shape as one that was
 * always there.
 *
 * ── Why two calls and not one ──────────────────────────────────────────────
 * The bytes go device → bucket directly, as they do for a Studio render: a
 * project's media is tens of megabytes and API Gateway's payload ceiling is
 * single digits. So this signs a PUT per file, and `commit` is what says they
 * all arrived. Setting `projectPrefix` on the first signature instead would
 * point a design at a project area that a half-finished upload had only
 * partly filled.
 */

type assetUploadURLRequest struct {
	// Path is relative and inside the project: "media/clip.mp4".
	Path string `json:"path"`
	// ContentType is what the browser or OS said the file is.
	ContentType string `json:"contentType"`
}

// DesignAssetUploadURL signs one PUT into the design's project root.
//
//	POST /api/design/brands/:brandId/designs/:designId/assets/upload-url
func DesignAssetUploadURL(c *gin.Context) {
	brandID, designID, ok := guard(c, true)
	if !ok {
		return
	}
	var req assetUploadURLRequest
	_ = c.ShouldBindJSON(&req)

	// ⚠️ The path comes from the caller and becomes part of an S3 key, so
	// this is the whole of what stops one design writing into another's
	// prefix. CleanPath refuses a leading slash, a backslash and anything
	// that resolves outside the project.
	clean, cerr := hfproject.CleanPath(req.Path)
	if cerr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": cerr.Error()})
		return
	}

	ctx := c.Request.Context()
	d, err := trendlymodels.GetDesign(ctx, brandID, designID)
	if err != nil {
		log.Printf("design asset url %s/%s: reading the design: %v", brandID, designID, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not read the design"})
		return
	}
	if d == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no such design"})
		return
	}

	contentType := strings.TrimSpace(req.ContentType)
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	key := hfproject.RevisionPrefix(brandID, designID, 0) + "/" + clean
	out, perr := mediastore.PresignUpload(ctx, mediastore.Spec{
		BrandID:     brandID,
		Target:      mediastore.TargetAttachment,
		ExactKey:    key,
		Filename:    lastSegment(clean),
		ContentType: contentType,
		// NoLibrary, like every other byte a design writes: a project's
		// media is the design's own, and a copy in the brand's picker is
		// something somebody could delete out from under a film.
		NoLibrary: true,
	})
	if perr != nil {
		log.Printf("design asset url %s/%s %q: %v", brandID, designID, clean, perr)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not prepare the upload"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"uploadUrl": out.UploadURL, "path": clean, "key": key})
}

// DesignAssetsCommit says the media has all arrived.
//
//	POST /api/design/brands/:brandId/designs/:designId/assets/commit
//
// Sets `projectPrefix` to the root the signatures wrote into, which is what
// makes the first push copy the media forward instead of producing a revision
// of source with nothing behind it.
func DesignAssetsCommit(c *gin.Context) {
	brandID, designID, ok := guard(c, true)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	d, err := trendlymodels.GetDesign(ctx, brandID, designID)
	if err != nil {
		log.Printf("design assets commit %s/%s: reading the design: %v", brandID, designID, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not read the design"})
		return
	}
	if d == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no such design"})
		return
	}

	/*
	 * ⚠️ ONLY a design that has never had a project.
	 *
	 * This points `projectPrefix` at the design's ROOT. On a design that has
	 * revisions, that would walk it back to whatever is at the root — older
	 * than its current revision, or nothing at all — and the next push would
	 * then carry THAT forward as the media. A design with a project already
	 * has a way to change its media: check it out and push.
	 */
	if d.ProjectPrefix != "" {
		c.JSON(http.StatusConflict, gin.H{
			"error":  "this design already has a project; check it out and push instead",
			"reason": "already_has_project",
		})
		return
	}

	prefix := hfproject.RevisionPrefix(brandID, designID, 0)
	if err := trendlymodels.SetDesignProjectPrefix(ctx, brandID, designID, prefix); err != nil {
		log.Printf("design assets commit %s/%s: %v", brandID, designID, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not record the project"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"projectPrefix": prefix})
}

// lastSegment is path.Base without importing path for one call that already
// knows its input is clean and slash-separated.
func lastSegment(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}
