package design

import (
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/hfproject"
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

// revisionPrefix resolves the ?revision= parameter to the prefix holding that
// revision's files.
//
// Only a revision this design actually recorded: the number comes from a URL,
// and answering for one that is merely plausible would mean serving whatever
// happens to sit at a constructed key.
func revisionPrefix(d *trendlymodels.Design, brandID, designID, raw string) (string, bool) {
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return "", false
	}
	for _, r := range d.Revisions {
		if r.N == n {
			// The recorded prefix, not a reconstructed one. A revision
			// knows where its own files are, and that is the thing a
			// restore moves.
			if r.Prefix != "" {
				return r.Prefix, true
			}
			return hfproject.RevisionPrefix(brandID, designID, n), true
		}
	}
	return "", false
}

// maxDocumentBytes bounds a document this accepts. An index.html for a film
// is tens of kilobytes; anything near this is not a composition.
const maxDocumentBytes = 4 << 20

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

// isInlineTextType says whether this file may be written into the response
// body directly.
//
// Only text, because only a valid-UTF-8 body survives the Lambda response
// path intact (see the note in GetDesignProjectFile). Anything else is
// redirected to its own URL. The list is deliberately an allowlist: a type
// nobody thought about is redirected, which is correct, rather than inlined
// and corrupted, which is not.
//
// The extension is a proxy for "is this text", not for the content type —
// .md and .map resolve to no MIME type at all and are still safe to inline,
// because what matters is that their bytes are UTF-8.
func isInlineTextType(rel string) bool {
	switch strings.ToLower(path.Ext(rel)) {
	case ".html", ".htm", ".css", ".js", ".mjs", ".json", ".svg", ".txt", ".md", ".map", ".xml":
		return true
	default:
		return false
	}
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
	// The current revision by default, an explicit one when asked. This is
	// what `loadFrom` on the persist adapter reads: the SDK hands back a
	// version key it was given by `listVersions`, which is a revision
	// number on this design.
	base := d.ProjectPrefix
	if want := c.Query("revision"); want != "" {
		p, ok := revisionPrefix(d, brandID, designID, want)
		if !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": "this design has no such revision"})
			return
		}
		base = p
	}
	if base == "" {
		c.JSON(http.StatusNotFound, gin.H{"error": "this design has nothing in it yet"})
		return
	}

	key := base + "/" + rel

	// ── Binary files are redirected, never inlined ────────────────────────
	//
	// This endpoint is served by a Lambda, and aws-lambda-go-api-proxy
	// base64-encodes any response body that is not valid UTF-8
	// (`core/response.go`: `if utf8.Valid(bb) … else EncodeToString`). API
	// Gateway turns that back into bytes only when the response's content
	// type is listed in the API's `binaryMediaTypes`, and ours lists none.
	//
	// So the trigger is the BYTES, not the content type: a PNG handed to
	// c.Data is encoded because it is not UTF-8, and then never decoded —
	// it arrives as the ASCII of its base64, 4/3 the size, garbage to
	// anything that opens it. Text passes through untouched, which is why
	// setting a content type correctly never made any difference.
	//
	// It was invisible for a while because the only thing being read was
	// index.html, which is text and so passes through untouched. The first
	// binary to escape it was a 5.3 MB .wav, and only because it tripped the
	// size fallback below and went to the CDN instead. Everything smaller —
	// every image, font, voiceover and sound effect in every project — was
	// materialised as base64 text. Renders from such a project fail at the
	// audio mix with `invalid_media`, and the studio's preview silently shows
	// no imagery.
	//
	// Redirecting is the fix rather than widening binaryMediaTypes: that
	// setting is API-wide and would change how every other route encodes its
	// responses. These URLs are public already, are what the player itself
	// loads, and the decision about who may ask stays here, behind the same
	// session check. It is also simply better — the bytes come from the CDN
	// instead of through a Lambda, with no 4 MiB ceiling.
	if !isInlineTextType(rel) {
		if url, uerr := mediastore.PublicURL(mediastore.TargetAttachment, key); uerr == nil && url != "" {
			c.Redirect(http.StatusFound, url)
			return
		}
		// No public URL for it: fall through and inline it anyway. Base64 is
		// wrong, but it is less wrong than refusing a file that exists.
	}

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

// PutDesignProjectDocument makes an edited index.html the design's next
// revision.
// PUT /api/design/brands/:brandId/designs/:designId/project/document
//
// The write half of the studio adapter. `PersistAdapter.write(path, content)`
// hands over a whole document, so this takes one — as the raw body rather
// than wrapped in JSON, because the alternative is escaping a composition
// into a string field and back for no gain.
//
// It commits through `commitEditedDocument`, the same helper the inspector,
// the scoped AI edit and a structural change all use. A fourth way to write
// a revision is a fourth way for one to end up pointing at an incomplete
// project, which is the exact reason that helper exists.
//
// Recorded as `DesignRevisionInspector` — "Edited by hand" in the app.
// Editing a document in the studio IS a hand edit, and a new source constant
// would read as "unknown" in every client until each one learned it,
// including the native app, which keeps the v3 studio.
func PutDesignProjectDocument(c *gin.Context) {
	brandID, designID, ok := guard(c, true)
	if !ok {
		return
	}
	ctx := c.Request.Context()

	body, rerr := io.ReadAll(io.LimitReader(c.Request.Body, maxDocumentBytes+1))
	if rerr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "could not read the document"})
		return
	}
	if len(body) > maxDocumentBytes {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{
			"error": fmt.Sprintf("a composition is at most %d bytes", maxDocumentBytes),
		})
		return
	}
	edited := strings.TrimSpace(string(body))
	if edited == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "there is no document here"})
		return
	}

	d, err := trendlymodels.GetDesign(ctx, brandID, designID)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not read the design"})
		return
	}
	if d == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no such design"})
		return
	}
	// A revision copies everything but the document from the one before it,
	// so there has to be one before it. A design whose film has never been
	// written is authored, not edited.
	if d.ProjectPrefix == "" {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":   "not_editable",
			"message": "This design has nothing in it yet.",
		})
		return
	}

	out, message, theirs, cerr := commitEditedDocument(ctx, brandID, designID, d, edited,
		trendlymodels.DesignRevisionInspector, "Edited in the studio")
	if cerr != nil || out == nil {
		status := http.StatusBadGateway
		resp := gin.H{"error": message}
		if theirs {
			// A document that will not validate is the user's to fix, and
			// the previous revision is untouched. The adapter turns this
			// into `persist:error` rather than a thrown exception, so the
			// editing session survives it.
			status = http.StatusBadRequest
			resp = gin.H{"error": "that change would break the film", "message": message}
		}
		c.JSON(status, resp)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"revision":   out.Revision,
		"previewUrl": out.PreviewURL,
		"durationMs": out.DurationMs,
		// Where this revision's files now are. The caller materialised the
		// project under the PREVIOUS prefix and is still editing in that
		// directory, so it has to be able to recognise this revision as the
		// one it just wrote rather than as someone else's change.
		"projectPrefix": hfproject.RevisionPrefix(brandID, designID, out.Revision),
	})
}
