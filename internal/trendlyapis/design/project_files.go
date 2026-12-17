package design

import (
	"mime"
	"net/http"
	"path"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/mediastore"
	"github.com/idivarts/backend-sls/pkg/mysentry"
)

// The project directory, over the API.
//
// A design's Hyperframes project lives in S3 under Design.ProjectPrefix, and
// until now the only things that read it were Go code in this process and the
// render worker, both of which talk to S3 directly.
//
// The studio-server adapter cannot. It is a Node service whose single rule is
// that it reaches Trendly ONLY through this API — no Firestore client, no
// bucket credentials — because that is what keeps one authority over who may
// read a brand's film. These two routes are how it gets the bytes.
//
// Deliberately NOT ListDesignAssets, which exists and looks similar: that one
// answers the media panel and so filters to things with an assetKind — the
// photographs and audio. A project is also its HTML, and an adapter handed
// only the media would be handed a film with no film in it.

// maxProjectFiles bounds a manifest. mediastore.ListPrefix already caps its
// own listing; this is the same bound restated where the HTTP answer is
// built, so a caller reading this file can see what it may receive.
const maxProjectFiles = 500

// projectRelPath validates a caller-supplied path and returns it in canonical
// form.
//
// The path arrives from outside and is concatenated onto an S3 key, so it is
// the one input here that could read another brand's film. Cleaning and then
// comparing against the original is deliberate: it rejects rather than
// silently rewrites, so "assets/../../other/index.html" is an error instead of
// quietly becoming something else.
func projectRelPath(raw string) (string, bool) {
	if raw == "" || strings.HasPrefix(raw, "/") || strings.Contains(raw, "\\") {
		return "", false
	}
	// A NUL or a leading dot-dot never survives Clean in a form we would
	// accept, but checking before it keeps the reason legible.
	if strings.ContainsRune(raw, 0) {
		return "", false
	}
	clean := path.Clean(raw)
	if clean != raw || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", false
	}
	// Other revisions live under the design's own root and are not files of
	// this one — the same rule mediastore.ListPrefix applies when listing.
	if clean == "revisions" || strings.HasPrefix(clean, "revisions/") {
		return "", false
	}
	return clean, true
}

// ListDesignProjectFiles returns every path in the design's project
// directory, relative to it.
// GET /api/design/brands/:brandId/designs/:designId/project
func ListDesignProjectFiles(c *gin.Context) {
	brandID, designID, ok := guard(c, false)
	if !ok {
		return
	}
	ctx := c.Request.Context()

	d, err := trendlymodels.GetDesign(ctx, brandID, designID)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not read the design"})
		return
	}
	if d == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no such design"})
		return
	}
	// An empty project is a real state — a design exists from the moment it
	// is created, and the director writes its files later — so it answers
	// with an empty list rather than a 404. An adapter can then show the
	// design and say it is empty, which is true.
	if d.ProjectPrefix == "" {
		c.JSON(http.StatusOK, gin.H{"files": []string{}, "empty": true})
		return
	}

	paths, lerr := mediastore.ListPrefix(ctx, mediastore.TargetAttachment, d.ProjectPrefix)
	if lerr != nil {
		mysentry.Capture(lerr, map[string]string{
			"op": "design.project.list", "brandId": brandID, "designId": designID,
		})
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not read this film's files"})
		return
	}
	if len(paths) > maxProjectFiles {
		paths = paths[:maxProjectFiles]
	}
	if paths == nil {
		paths = []string{}
	}
	c.JSON(http.StatusOK, gin.H{
		"files": paths,
		// The revision this manifest describes. An adapter that materialises
		// a directory needs to know when what it holds has gone stale, and
		// the prefix IS the revision pointer (see Design.ProjectPrefix).
		"prefix": d.ProjectPrefix,
	})
}

// GetDesignProjectFile returns one file from the design's project directory.
// GET /api/design/brands/:brandId/designs/:designId/project/file?path=index.html
//
// A query parameter rather than a wildcard route: gin cannot host a wildcard
// beside the sibling routes this group already registers, and a single
// validated parameter is easier to prove safe than a path segment that gin
// has already partially decoded.
func GetDesignProjectFile(c *gin.Context) {
	brandID, designID, ok := guard(c, false)
	if !ok {
		return
	}
	rel, valid := projectRelPath(c.Query("path"))
	if !valid {
		c.JSON(http.StatusBadRequest, gin.H{"error": "that is not a path inside this project"})
		return
	}
	ctx := c.Request.Context()

	d, err := trendlymodels.GetDesign(ctx, brandID, designID)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not read the design"})
		return
	}
	if d == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no such design"})
		return
	}
	if d.ProjectPrefix == "" {
		c.JSON(http.StatusNotFound, gin.H{"error": "this design has nothing in it yet"})
		return
	}

	key := d.ProjectPrefix + "/" + rel
	raw, gerr := mediastore.Get(ctx, mediastore.TargetAttachment, key)
	if gerr != nil {
		// ── Too big to inline is not the same as missing ──────────────────
		// mediastore.Get reads into memory and refuses anything over 4 MiB,
		// which a film's soundtrack passes without trying: the first real
		// design this served lost a 5.1 MB .wav and came back as a film with
		// no music, silently, because a read error and a missing object look
		// identical here.
		//
		// So fall back to the file's own address. These URLs are already
		// public and already handed to the app by the /assets route beside
		// this one, and the player loads them directly — this exposes
		// nothing that was not exposed, while keeping the decision about who
		// may ask in this handler, behind the same session.
		if url, uerr := mediastore.PublicURL(mediastore.TargetAttachment, key); uerr == nil && url != "" {
			c.Redirect(http.StatusFound, url)
			return
		}
		// Not reported to Sentry: asking for a file a project does not have
		// is an ordinary answer to an adapter walking a manifest it may have
		// read a moment before a revision moved.
		c.JSON(http.StatusNotFound, gin.H{"error": "no such file in this project"})
		return
	}

	ct := mime.TypeByExtension(path.Ext(rel))
	if ct == "" {
		ct = "application/octet-stream"
	}
	// nosniff because this serves caller-named files from a shared bucket
	// under our own origin: a browser that sniffed one of them into HTML
	// would be running it here.
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, ct, raw)
}
