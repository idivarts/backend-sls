package design

/*
Per-platform cuts: one root document per platform, each laid out to that
platform's own safe band at its own resolution.

── Why there are four routes and not one ───────────────────────────────────
Because creating cuts is NOT rendering them, and that separation is settled
product behaviour rather than an implementation detail (§7.5).

	GET    …/cuts              what Export should ask, and the chip row
	POST   …/cuts              create them. RENDERS NOTHING.
	PATCH  …/cuts/:cutKey      what the studio learned about one cut
	DELETE …/cuts/:cutKey      drop one by hand

Pressing Export on a design with a post and no cuts shows a prompt naming what
that post targets, with two buttons: export this one film, or create the cuts
and stop. The cuts then arrive as DOCUMENTS TO LOOK AT — each checked as it is
made, each warning named on its chip — and rendering is the NEXT press of
Export, by which time every cut is one someone has seen. That review is the
whole point of keeping the two actions apart.

⚠️ So nothing here renders, and nothing here is reachable by the assistant.
There is deliberately no AI tool that creates cuts: a design never gains one
without a person pressing for it. The studio assistant's job is to EDIT a cut's
document once it exists, which is an ordinary project write and needs nothing
from this file.

── Why the chip row comes from the backend ─────────────────────────────────
GET answers with the master row, every cut with its DERIVED state, and the
offer — everything the row needs — because there are two studios drawing it.
A row each client assembles from the design document is two implementations of
"is this cut stale", and the day one of them is wrong it is wrong confidently.
Same argument the design-context endpoint already makes for the AI panel.
*/

import (
	"log"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

// designCutView is a cut as a client draws it: the document plus the two things
// only the backend can say — what state the chip is in, and how many files this
// cut has produced.
type designCutView struct {
	trendlymodels.DesignCut
	// State is CutRenderState: the stored status, except that a cut rendered
	// from a revision the design has since moved off reads "stale". Clients
	// must draw THIS and not renderStatus, which cannot know about the edit.
	State string `json:"state"`
	// Exports is how many files this cut has produced — one for a film, N for
	// a carousel.
	Exports int `json:"exports"`
}

// designMasterView is the first chip: the design's own index.html.
//
// Not a DesignCut and never stored as one — the master is Design.Format and
// Design.RenderURL, which is what every reader that predates cuts still uses.
// It is reported here anyway so the chip row is one response rather than two
// sources the clients join differently.
type designMasterView struct {
	Name       string `json:"name"`
	Src        string `json:"src"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	DurationMs int    `json:"durationMs,omitempty"`
	State      string `json:"state"`
	ThumbURL   string `json:"thumbUrl,omitempty"`
	Exports    int    `json:"exports"`
}

// masterCutView maps the design's own render lifecycle onto the same four words
// the cut chips use, so one row can be drawn from one vocabulary.
//
// ⚠️ The master is never "stale". A cut knows the revision its film came from
// (DesignCut.RenderedPrefix); the design records no such thing for its own
// render, so "rendered then edited" is not derivable here. Reporting it as
// plainly rendered is the honest answer — inventing staleness from, say,
// CheckedPrefix would be reading one field to answer about another.
func masterCutView(d *trendlymodels.Design) designMasterView {
	state := trendlymodels.DesignCutPending
	switch d.RenderStatus {
	case trendlymodels.DesignRenderQueued, trendlymodels.DesignRenderRendering:
		state = trendlymodels.DesignCutRendering
	case trendlymodels.DesignRenderFailed:
		state = trendlymodels.DesignCutFailed
	case trendlymodels.DesignRenderDone:
		if d.RenderURL != "" {
			state = trendlymodels.DesignCutRendered
		}
	}
	return designMasterView{
		Name:       "Master",
		Src:        "index.html",
		Width:      d.Format.Width,
		Height:     d.Format.Height,
		DurationMs: d.DurationMs,
		State:      state,
		ThumbURL:   d.PosterURL,
		Exports:    len(d.ExportsForCut("")),
	}
}

func cutViews(d *trendlymodels.Design) []designCutView {
	out := make([]designCutView, 0, len(d.Cuts))
	for _, c := range d.Cuts {
		out = append(out, designCutView{
			DesignCut: c,
			State:     trendlymodels.CutRenderState(c, d.ProjectPrefix),
			Exports:   len(d.ExportsForCut(c.Key)),
		})
	}
	return out
}

// designCutContext reads the design and the platforms its post targets.
//
// ⚠️ A dangling link reads as "the post is gone", not as an error. Deleting a
// content clears the design's contentId, but a crash between those two writes
// does not — so a design pointing at nothing is a real state, and the offer
// says so rather than 500ing on it.
func designCutContext(c *gin.Context, brandID, designID string) (*trendlymodels.Design, []trendlymodels.Platform, bool, bool) {
	d, err := trendlymodels.GetDesign(c.Request.Context(), brandID, designID)
	if err != nil {
		log.Printf("design cuts %s/%s: reading the design: %v", brandID, designID, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not read the design"})
		return nil, nil, false, false
	}
	if d == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no such design"})
		return nil, nil, false, false
	}
	if d.ContentID == "" {
		return d, nil, false, true
	}
	ct, cerr := trendlymodels.GetContent(brandID, d.ContentID)
	if cerr != nil || ct == nil {
		return d, nil, true, true
	}
	return d, ct.Platforms, false, true
}

func cutsPayload(d *trendlymodels.Design, platforms []trendlymodels.Platform, postMissing bool) gin.H {
	return gin.H{
		"master": masterCutView(d),
		"cuts":   cutViews(d),
		"offer":  trendlymodels.OfferDesignCuts(d, platforms, postMissing),
	}
}

// ListDesignCuts answers with the chip row and what Export should ask.
// GET /api/design/brands/:brandId/designs/:designId/cuts
func ListDesignCuts(c *gin.Context) {
	// View, not editor: reading which cuts exist is not authoring in one.
	brandID, designID, ok := guard(c, false)
	if !ok {
		return
	}
	d, platforms, postMissing, ok := designCutContext(c, brandID, designID)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, cutsPayload(d, platforms, postMissing))
}

type createDesignCutsRequest struct {
	// Platforms is which cuts to create. ABSENT means "the ones this post
	// targets", which is what the Export prompt offered and the normal case.
	//
	// Naming them explicitly is for dropping one from the offer — "not YouTube
	// this time" — and a platform the post does not currently target is
	// ALLOWED: a user adding a destination to the post a minute later should
	// not have to redo the cut. What is never allowed is a design with no post
	// at all (§7.9.3), which is refused below whatever this field says.
	Platforms []string `json:"platforms"`
}

// CreateDesignCuts creates one cut per platform. IT RENDERS NOTHING.
// POST /api/design/brands/:brandId/designs/:designId/cuts
//
// Idempotent on purpose: a second press creates nothing and says so, rather
// than deleting and remaking cuts whose films are already attached to a post.
func CreateDesignCuts(c *gin.Context) {
	brandID, designID, ok := guard(c, true)
	if !ok {
		return
	}
	var req createDesignCutsRequest
	_ = c.ShouldBindJSON(&req)

	d, platforms, postMissing, ok := designCutContext(c, brandID, designID)
	if !ok {
		return
	}
	if d.ContentID == "" {
		// §7.9.3, settled: a standalone design cuts for nothing and is offered
		// nothing. Creating or linking a post is what unlocks this, which the
		// design→content endpoint now makes possible from inside the studio.
		c.JSON(http.StatusBadRequest, gin.H{
			"error":  "this design has no post, so there is nothing to cut for",
			"reason": trendlymodels.CutOfferNoPost,
		})
		return
	}
	if postMissing {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":  "this design points at a post that no longer exists",
			"reason": trendlymodels.CutOfferPostMissing,
		})
		return
	}

	// An explicit list wins; otherwise the post's own platforms, which is what
	// the prompt named.
	wanted := platforms
	if len(req.Platforms) > 0 {
		wanted = make([]trendlymodels.Platform, 0, len(req.Platforms))
		for _, p := range req.Platforms {
			if p = strings.ToLower(strings.TrimSpace(p)); p != "" {
				wanted = append(wanted, trendlymodels.Platform(p))
			}
		}
	}
	// Planned against the DESIGN, so Exists is read off the document rather
	// than from what the client believed when it drew the prompt.
	missing := trendlymodels.MissingCutPlans(trendlymodels.PlanDesignCuts(d, wanted))
	if len(missing) == 0 {
		// Not an error. The second press of a button whose job is "make these
		// exist" has nothing to do, and the state the user wanted is the state
		// they have — so answer with the row and an empty `created`.
		c.JSON(http.StatusOK, withCreated(cutsPayload(d, platforms, postMissing), nil))
		return
	}

	cuts := make([]trendlymodels.DesignCut, 0, len(missing))
	for _, p := range missing {
		cuts = append(cuts, p.ToDesignCut())
	}
	created, aerr := trendlymodels.AddDesignCuts(c.Request.Context(), brandID, designID, cuts)
	if aerr != nil {
		// 400 rather than 502: every error AddDesignCuts returns from its own
		// validation is about what was asked for — a src that cannot render, a
		// key that is not a platform key, more cuts than the cap.
		log.Printf("design cuts %s/%s: creating %d cuts: %v", brandID, designID, len(cuts), aerr)
		c.JSON(http.StatusBadRequest, gin.H{"error": aerr.Error()})
		return
	}

	// Re-read so the answer is the document and not our idea of it. The read is
	// strongly consistent, so it sees this call's own write.
	after, platformsAfter, missingAfter, ok := designCutContext(c, brandID, designID)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, withCreated(cutsPayload(after, platformsAfter, missingAfter), created))
}

// withCreated names which cuts this call actually made, so the studio can say
// "four cuts created" — or honestly say none on a second press.
func withCreated(payload gin.H, created []string) gin.H {
	if created == nil {
		created = []string{}
	}
	payload["created"] = created
	return payload
}

type patchDesignCutRequest struct {
	// Every field is a pointer because the zero value of each is meaningful. A
	// width of 0 is "I did not read the canvas", not "the canvas is zero wide",
	// and an empty checkWarnings is "the gate found nothing" — a real and very
	// different answer from "the gate has not run".
	Name       *string   `json:"name"`
	Src        *string   `json:"src"`
	Width      *int      `json:"width"`
	Height     *int      `json:"height"`
	DurationMs *int      `json:"durationMs"`
	Platforms  *[]string `json:"platforms"`
	// ThumbKey is an uploaded object key, not a URL: it goes through the same
	// ownership guard every studio render key does, because a client echoing a
	// key back is a client that can echo somebody else's.
	ThumbKey      *string   `json:"thumbKey"`
	CheckWarnings *[]string `json:"checkWarnings"`
}

// PatchDesignCut records what the studio learned about a cut after making it:
// the canvas read off its own document, a real frame for its chip, and what the
// safe-zone gate said about it.
// PATCH /api/design/brands/:brandId/designs/:designId/cuts/:cutKey
//
// ⚠️ Writing warnings here never changes the cut's render state, and must not.
// A cut that fails its safe-zone check is warned about by name and the film is
// still made (§7.9.4, settled) — the renderer itself treats it as a warning,
// and a decorative shape inside the band is no reason to refuse an export.
func PatchDesignCut(c *gin.Context) {
	brandID, designID, ok := guard(c, true)
	if !ok {
		return
	}
	// ⚠️ NORMALISED AT THE BOUNDARY, once, so every use below agrees.
	// The model functions normalise individually; the ones that take a key
	// straight through (ClearDesignExportsForCut) do not. DELETE
	// …/cuts/Instagram then removed the chip and left every export tagged
	// "instagram" behind it, orphaned and invisible.
	key := trendlymodels.NormalizeDesignCutKey(c.Param("cutKey"))
	var req patchDesignCutRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "say what changed about the cut"})
		return
	}

	patch := trendlymodels.DesignCutPatch{
		Name:          req.Name,
		Src:           req.Src,
		Width:         req.Width,
		Height:        req.Height,
		DurationMs:    req.DurationMs,
		CheckWarnings: req.CheckWarnings,
	}
	if req.Platforms != nil {
		// Changing which destinations a cut serves re-routes where its exports
		// land on the next render (RouteExportsForCut reads Platforms, not Key).
		// Allowed — dropping a destination is a thing people do — but it does
		// not move the files already attached to a variation.
		ps := make([]trendlymodels.Platform, 0, len(*req.Platforms))
		for _, p := range *req.Platforms {
			if p = strings.ToLower(strings.TrimSpace(p)); p != "" {
				ps = append(ps, trendlymodels.Platform(p))
			}
		}
		patch.Platforms = &ps
	}
	if req.ThumbKey != nil {
		// Reuses the render path's guard rather than copying it: a second
		// implementation of "is this key this design's" is a second place for
		// the check to be wrong. A key that did not land is dropped, which
		// leaves the chip without a frame rather than with a broken image.
		url := studioRenderPosterURL(c.Request.Context(), brandID, designID, *req.ThumbKey)
		patch.ThumbURL = &url
	}

	if err := trendlymodels.UpdateDesignCut(c.Request.Context(), brandID, designID, key, patch); err != nil {
		log.Printf("design cuts %s/%s: patching %q: %v", brandID, designID, key, err)
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	d, platforms, postMissing, ok := designCutContext(c, brandID, designID)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, cutsPayload(d, platforms, postMissing))
}

// DeleteDesignCut drops one cut and forgets the files it produced.
// DELETE /api/design/brands/:brandId/designs/:designId/cuts/:cutKey
//
// ⚠️ It does NOT unpublish anything. A cut's exports may already be attached to
// a platform variation on a scheduled post, and taking a scheduled post's media
// away is a decision for a person, not a side effect of tidying a chip row. The
// exports are cleared from the DESIGN because nothing can reach them once their
// cut is gone — ExportsForCut is keyed on exactly that — but the variation
// keeps whatever it was given.
//
// The cut's document is left in the project too. Removing a file is a project
// write with its own revision, and deleting someone's layout because they hid
// its chip is not a trade this endpoint gets to make.
func DeleteDesignCut(c *gin.Context) {
	brandID, designID, ok := guard(c, true)
	if !ok {
		return
	}
	key := trendlymodels.NormalizeDesignCutKey(c.Param("cutKey")) // see DeleteDesignCut
	ctx := c.Request.Context()

	if err := trendlymodels.RemoveDesignCut(ctx, brandID, designID, key); err != nil {
		log.Printf("design cuts %s/%s: removing %q: %v", brandID, designID, key, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not remove the cut"})
		return
	}
	// Best-effort and after the cut is gone: an orphaned export entry is
	// invisible rather than harmful, and failing the call here would say the
	// removal did not happen when it did.
	if err := trendlymodels.ClearDesignExportsForCut(ctx, brandID, designID, key); err != nil {
		log.Printf("design cuts %s/%s: clearing %q's exports: %v", brandID, designID, key, err)
	}

	d, platforms, postMissing, ok := designCutContext(c, brandID, designID)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, cutsPayload(d, platforms, postMissing))
}
