package design

// Turning a design into a post.
//
// ── Why this is a backend endpoint and not two client writes ────────────────
// Two surfaces need it and neither can do it from the client. Trendly Studio
// has no Firestore client at all, and firestore.rules says `allow write: if
// false` for designs — the deliberate rule that stops a client marking an
// unrendered design done or pointing its ProjectPrefix at another brand's
// files (see init.go). So the link can only be set here, and one endpoint
// serves both apps rather than each growing its own half-correct version.
//
// ── What the answer is for ──────────────────────────────────────────────────
// contentId is what the caller navigates to. alreadyLinked says that post
// already existed, so the caller opens it instead of announcing a new one.
// attachedRender says the post went out with its film already on it, which is
// the difference between a post that can be scheduled now and one waiting on a
// render.

import (
	"context"
	"errors"
	"html"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/middlewares"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/mysentry"
)

// createContentForDesignRequest is everything a caller MAY say. All of it is
// optional — the button that sends an empty body is the normal case, and the
// design answers for the rest.
type createContentForDesignRequest struct {
	Title         string `json:"title"`
	ContentFormat string `json:"contentFormat"`
	// A POINTER, because [] and absent mean different things here. Absent is
	// "I did not say", which takes every platform the format supports; an
	// explicit [] is a brand planning a post before deciding where it goes,
	// and overruling that with the default would discard a real choice. See
	// NewContentFromDesign.Platforms.
	Platforms *[]string `json:"platforms"`
}

// CreateContentForDesign creates the post a design belongs to and links it.
// POST /api/design/brands/:brandId/designs/:designId/content
func CreateContentForDesign(c *gin.Context) {
	brandID, designID, ok := guard(c, true)
	if !ok {
		return
	}

	// An empty body is the normal case and not an error. A body that does not
	// parse is: silently falling back to defaults would create a post that
	// ignores the platforms the caller named, with nothing said about it.
	var req createContentForDesignRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	format := trendlymodels.ContentFormat(strings.ToLower(strings.TrimSpace(req.ContentFormat)))
	if format != "" && !trendlymodels.IsValidContentFormat(format) {
		// Said rather than ignored. A client sending a format we do not know
		// has a bug, and quietly making a different kind of post than it asked
		// for is how that bug survives.
		c.JSON(http.StatusBadRequest, gin.H{"error": "that is not a content format"})
		return
	}

	ctx := c.Request.Context()
	d, err := trendlymodels.GetDesign(ctx, brandID, designID)
	if err != nil {
		log.Printf("design content create: reading %s/%s: %v", brandID, designID, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not read the design"})
		return
	}
	if d == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no such design"})
		return
	}

	// Not refused while the design is checked out onto someone's computer.
	// Locality governs the PROJECT — the files a render would rewrite — and
	// this writes neither the project nor the render state. See Design.Locality.

	// From the middleware's accessor, never a raw key: the uid lives under
	// "firebaseUID" and the "userId" nothing in this repo sets returns "" for
	// every caller, which is how designs ended up with an empty managerId.
	managerID, _ := middlewares.GetUserId(c)

	// Read before the transaction, never inside it: this fetches the project
	// out of S3, and a transaction holding locks while it waits on a bucket is
	// a transaction that times out under contention.
	script := designScriptForContent(ctx, d)

	contentID, alreadyLinked, err := trendlymodels.LinkDesignToNewContent(ctx, brandID, designID,
		trendlymodels.NewContentFromDesign{
			ManagerID:     managerID,
			Title:         req.Title,
			ContentFormat: format,
			Platforms:     req.Platforms,
			Script:        script,
		})
	if err != nil {
		if errors.Is(err, trendlymodels.ErrDesignNotFound) {
			// Deleted between the read above and the transaction.
			c.JSON(http.StatusNotFound, gin.H{"error": "no such design"})
			return
		}
		log.Printf("design content create failed for %s/%s: %v", brandID, designID, err)
		mysentry.Capture(err, map[string]string{
			"op": "design.content.create", "brandId": brandID, "designId": designID,
		})
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not create the post"})
		return
	}

	// ── The film on the post ─────────────────────────────────────────────
	// The transaction already seeded `attachments`, so a design with output
	// produces a post that can be scheduled the moment this returns — which
	// is why attachedRender is simply whether there was something to carry,
	// and not the outcome of the calls below.
	//
	// One of them is still made, because these are the two places that decide
	// what a finished design looks like on a post, and they stamp the half of
	// designV3Ref the render worker owns. Best-effort: the post already
	// publishes without the stamp, and it arrives with the next render.
	//
	// ⚠️ A SLIDES DESIGN REACHES IT BY A DIFFERENT ROAD, and must.
	// AttachRenderToContent replaces `attachments` wholesale with ONE video,
	// so calling it for a carousel would throw away the six slides the
	// transaction just seeded and leave a post with one video whose URL is
	// the first slide. AttachExportsToContent is the same write over the
	// whole ordered list — so the branch here is not a preference, it is the
	// difference between a carousel and a post with five slides missing.
	//
	// Skipped entirely on the already-linked path. That post was not made by
	// this call and already got its film when it was: writing to it would be
	// this endpoint touching a document it was not asked to create.
	attachedRender := false
	if !alreadyLinked {
		// The MASTER cut only. A per-platform cut's files belong on that
		// platform's variation — see RouteExportsForCut — and this endpoint
		// makes the generic post, not the overrides.
		// ⚠️ Not a FAILED export's leavings. Same reasoning as
		// seedExportsFromDesign, and both are needed: that one seeds inside
		// the create transaction, this one attaches after it, and either on
		// its own leaves half a carousel reachable.
		exports := d.ExportsForCut("")
		if d.RenderStatus == trendlymodels.DesignRenderFailed {
			exports = nil
		}
		if len(exports) > 0 {
			attachedRender = true
			if aerr := trendlymodels.AttachExportsToContent(ctx, brandID, contentID, designID, exports,
				trendlymodels.DesignContentMirror{
					DesignID:   designID,
					DurationMs: d.DurationMs,
					Width:      d.Format.Width,
					Height:     d.Format.Height,
				}); aerr != nil {
				log.Printf("design content create %s/%s: stamping %d exports on content %s: %v",
					brandID, designID, len(exports), contentID, aerr)
			}
		} else if d.RenderURL != "" {
			// No exports recorded, which is every design made before the list
			// existed — the common case today.
			attachedRender = true
			if aerr := trendlymodels.AttachRenderToContent(ctx, brandID, contentID,
				designID, d.RenderURL, d.DurationMs, d.Format.Width, d.Format.Height); aerr != nil {
				log.Printf("design content create %s/%s: stamping the render on content %s: %v",
					brandID, designID, contentID, aerr)
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"contentId":      contentID,
		"attachedRender": attachedRender,
		"alreadyLinked":  alreadyLinked,
	})
}

// designScriptForContent reads the film as words for the post's script field.
//
// ── Why it never fails the creation ─────────────────────────────────────────
// It costs one read of the project out of S3, which is one more thing that can
// be slow or missing than everything else here. The post is worth having
// without its script — the content page drafts copy with AI anyway — so a
// failure is logged and the field is left empty, not turned into a 502 on a
// button the user expects to be instant.
func designScriptForContent(ctx context.Context, d *trendlymodels.Design) string {
	if d.ProjectPrefix == "" {
		// Nothing written yet. A design created a moment ago and still being
		// authored is the common case, not a fault.
		return ""
	}
	source, err := readCurrentDocument(ctx, d)
	if err != nil {
		log.Printf("design content create: reading the film of %s for its script: %v", d.ID, err)
		return ""
	}
	lines := readScript(source)
	texts := make([]string, 0, len(lines))
	for _, l := range lines {
		texts = append(texts, l.Text)
	}
	return scriptParagraphs(texts)
}

// scriptParagraphs wraps a film's lines as the rich text the script field
// holds.
//
// Content.Script comes from the Lexical editor on the web and is stored as
// HTML — trendly-brands renders it through react-native-render-html, falling
// back to plain text only when it finds no tags. Newline-separated text would
// therefore arrive as one collapsed blob, so each line is a paragraph.
//
// Escaped, because these are a person's words: an ampersand in a headline is
// copy, not markup, and an unescaped one breaks the rest of the document.
//
// Deliberately bare <p> runs with no scene headings. This is a starting point
// for someone who is about to edit it, and furniture they did not ask for is
// furniture they have to delete first.
func scriptParagraphs(lines []string) string {
	var b strings.Builder
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" {
			continue
		}
		b.WriteString("<p>")
		b.WriteString(html.EscapeString(t))
		b.WriteString("</p>")
	}
	return b.String()
}
