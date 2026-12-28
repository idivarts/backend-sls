package design

/*
An export that produced SOME of what was asked for, landed as what it is.

── The two things that were wrong, both in the user's disfavour ────────────
A carousel is up to ten renders. Slide 4 of 6 failing used to do this:

	for (const item of plan) {
	    exports.push(await renderOrSnapshot(item));   // throws on slide 4
	}

The throw unwinds with slides 1-3 — real files, already in the bucket — held
in a local array nobody ever reads again. The design is marked failed, so:

  - the three finished slides are lost. The user waited for them, they exist,
    and nothing on the document knows about them.
  - the whole carousel is charged until the user presses Render again, which
    is the only moment anything repays a failed render.

So a nine-of-ten failure charged in full and delivered nothing. This endpoint
is the other answer: land what landed, say what did not, and give back the
share of the charge that belongs to the slides that were never encoded.

── Why it is not `studio-render/complete` with a flag ──────────────────────
Those two calls assert opposite things. `complete` means "every file is here",
and it is what moves the design to `done` and attaches the media to the post —
the one call allowed to make the publish gate green. This one means "this
export is over and it is short", and it must do the reverse: mark the design
failed, so nothing publishes a carousel with holes in it. A boolean between
them would be a boolean that decides whether a post can go out.

── What it deliberately does NOT do ───────────────────────────────────────
It does not attach anything to the post. A post publishing three slides of a
six-slide carousel is the exact failure `complete` was written to prevent, and
an incomplete carousel is not improved by being published. The files are
recorded on the DESIGN, where a retry can see them and the studio can show
what came back.
*/

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/mysentry"
)

type studioExportPartialRequest struct {
	// Cut is the platform layout this export was of; empty is the master cut.
	Cut string `json:"cut"`

	// Files is everything that DID land, in any order. May be empty: an export
	// that failed on its first slide produced nothing, and saying so is still
	// worth a call — it is what repays the charge.
	Files []studioExportFile `json:"files"`

	// Reason is what to tell the user. Optional; a sentence naming the missing
	// slides is derived when this is empty, which is better than a generic
	// failure and is all the desktop can honestly say anyway.
	Reason string `json:"reason"`
}

// StudioExportPartial records an export that finished short of its plan.
// POST /api/design/brands/:brandId/designs/:designId/studio-render/partial
func StudioExportPartial(c *gin.Context) {
	brandID, designID, ok := guard(c, true)
	if !ok {
		return
	}
	var req studioExportPartialRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "say what landed and what did not"})
		return
	}
	// Normalised once, here — the same rule and the same reason as
	// StudioExportComplete: this value is stored as DesignExport.CutKey and is
	// the join column ExportsForCut reads, while MarkDesignCutFailed
	// normalises its own. "Instagram" and "instagram" must not be two cuts.
	req.Cut = trendlymodels.NormalizeDesignCutKey(req.Cut)

	if len(req.Files) > maxExportFilesPerCall {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "that is more files than one export can hold",
			"max":   maxExportFilesPerCall,
		})
		return
	}
	if dup, dupOK := duplicateExportIndex(req.Files); dupOK {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "two files claim the same slide",
			"index": dup,
		})
		return
	}

	ctx := c.Request.Context()
	d, err := trendlymodels.GetDesign(ctx, brandID, designID)
	if err != nil {
		log.Printf("studio export partial %s/%s: reading the design: %v", brandID, designID, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not read the design"})
		return
	}
	if d == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no such design"})
		return
	}

	// ── ⚠️ ONLY A RENDER THAT IS ACTUALLY IN FLIGHT ─────────────────────
	//
	// Without this the endpoint is a refund machine. `PlanDesignRefund`
	// refuses a design that is not in a failed state precisely so a render
	// still running owes nothing — and this handler used to defeat that guard
	// by calling MarkDesignRenderFailed itself, two lines before claiming.
	//
	// Nothing clears `chargedTokens` when a render SUCCEEDS, so the debt
	// record outlives a delivered film. The sequence was: render a 20s film
	// (charged 1,858), let it finish, then POST {"cut":"","files":[]} — every
	// planned slide reads as missing, the existing exports and renderUrl are
	// left untouched because there is nothing to replace them with, the status
	// flips to failed, and the whole charge comes back. The user keeps the
	// film, the post keeps its attachments, and the wallet is whole. Repeat
	// per render and every render in the product is free.
	//
	// The guard is "not already DELIVERED" rather than "currently in flight",
	// because a desktop export is never in flight: nothing on the
	// studio-render path writes a design-level render status, so requiring
	// queued/rendering would refuse this endpoint's only caller.
	//
	// Delivered is the state the exploit needs, and the state in which the
	// claim is meaningless: the film is on the design and its files are on the
	// post. The charge record is now cleared by delivery too
	// (SetDesignRenderResult), so this is the second of two locks rather than
	// the only one.
	if d.RenderStatus == trendlymodels.DesignRenderDone && d.RenderURL != "" {
		c.JSON(http.StatusConflict, gin.H{
			"error":  "already_delivered",
			"status": d.RenderStatus,
			"message": "This design's render finished. There is nothing to report " +
				"short — export it again if you want to change it.",
		})
		return
	}

	exports, ok := resolveExportFiles(c, brandID, designID, req.Cut, req.Files, "studio export partial")
	if !ok {
		return
	}

	// ── What was asked for, against what arrived ─────────────────────────
	//
	// The plan is re-derived rather than the client's word being taken for
	// which slides are missing. It is the same plan the charge was computed
	// from, it is ours, and the alternative is a refund whose size a client
	// chooses. Capped for the same reason the charge was: slide 11 was never
	// planned, never rendered and never paid for, so it cannot be missing.
	plan, _ := CappedPlan(PlanExports(d.Kind, d.Scenes, d.DurationMs))
	planned := make(map[int]bool, len(plan))
	for _, p := range plan {
		planned[p.Index] = true
	}
	// ⚠️ An index the plan never asked for is REFUSED, not ignored. `delivered`
	// decides the refund, and it was keyed by the client's own Index with no
	// check: six real files reported at indices 10..15 made every planned
	// slide read as missing and bought a full refund, while the files
	// themselves were recorded perfectly well. Refusing is right rather than
	// dropping the stray — a client this far out of step with the plan has
	// nothing useful to say about what is missing.
	delivered := make(map[int]bool, len(exports))
	for _, e := range exports {
		if !planned[e.Index] {
			c.JSON(http.StatusBadRequest, gin.H{
				"error":   "unplanned_index",
				"index":   e.Index,
				"planned": len(plan),
				"message": "That slide is not in this design's export plan.",
			})
			return
		}
		delivered[e.Index] = true
	}
	missing := missingSlideNumbers(plan, delivered)
	unbilledMs := UndeliveredBillableMs(plan, delivered)

	if len(missing) == 0 {
		// Every planned slide landed. Refusing rather than quietly treating it
		// as a success: this endpoint marks the design FAILED, and doing that
		// to a complete export would take a finished carousel off the post.
		// The caller wants studio-render/complete.
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "every slide in the plan landed; hand this in as complete",
		})
		return
	}

	// The files first, the status second. A design marked failed with its
	// landed files still missing is a design that says the work was lost; the
	// other order is only ever briefly wrong in the direction of "we have
	// these, we are still deciding".
	//
	// ⚠️ REPLACE, not upsert-each, and that is a real trade: a previous
	// COMPLETE export of this cut is dropped in favour of this short one. It is
	// the right way round. The export list has to be a record of one attempt —
	// merging this attempt's slides 1-3 over a previous attempt's 4-6 would
	// publish a carousel assembled from two different renders, and a second
	// partial report would then count slides as delivered that this attempt
	// never produced, which is how a refund silently shrinks.
	if len(exports) > 0 {
		if xerr := trendlymodels.ReplaceDesignExportsForCut(ctx, brandID, designID, req.Cut, exports); xerr != nil {
			log.Printf("studio export partial %s/%s: recording %d landed export(s) for cut %q: %v",
				brandID, designID, len(exports), req.Cut, xerr)
			c.JSON(http.StatusBadGateway, gin.H{"error": "could not record the export"})
			return
		}
	}

	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = partialFailureReason(missing, len(plan))
	}

	if req.Cut != "" {
		// A per-platform cut's chip, so the studio shows which cut came up
		// short rather than only the design reading failed. Best-effort: the
		// files are recorded either way.
		if merr := trendlymodels.MarkDesignCutFailed(ctx, brandID, designID, req.Cut); merr != nil {
			log.Printf("studio export partial %s/%s: marking cut %q failed: %v",
				brandID, designID, req.Cut, merr)
		}
	}

	// ── The refund, and why only the master cut gets one ─────────────────
	//
	// The charge lives on the DESIGN — one render, one debt — because
	// RenderDesign charges once, for the design's own index.html. Per-cut
	// renders are not charged separately yet (that arrives with C3, when the
	// desktop gains a per-cut render engine), so a named cut has no debt of its
	// own to give back and marking the design failed on its account would take
	// a perfectly good master film off the publish gate.
	//
	// So: a named cut's short export lands its files and says so. The master's
	// also repays.
	refunded := int64(0)
	if req.Cut == "" {
		if ferr := trendlymodels.MarkDesignRenderFailed(ctx, brandID, designID, reason); ferr != nil {
			log.Printf("studio export partial %s/%s: marking the design failed: %v", brandID, designID, ferr)
			c.JSON(http.StatusBadGateway, gin.H{"error": "could not record the failure"})
			return
		}
		refunded = repayUndelivered(ctx, brandID, designID, unbilledMs)
	}

	c.JSON(http.StatusOK, gin.H{
		"exports":  len(exports),
		"missing":  missing,
		"refunded": refunded,
		"reason":   reason,
	})
}

// repayUndelivered claims and pays back the share of the charge belonging to
// film that never arrived.
//
// ⚠️ The claim is transactional and CLEARS WHAT IT HANDS OVER, so whatever
// comes back here must be refunded. Dropping it loses the user their tokens for
// good, because the record of the debt is already written down. Same contract
// as RenderDesign's retry refund, and the same loud failure when the payout
// itself breaks: that is the one path that can genuinely lose money.
//
// Marked failed BEFORE this is called, deliberately: the claim refuses a design
// that is not in a failed state, because refunding a render still in flight pays
// for work that is about to be delivered.
func repayUndelivered(ctx context.Context, brandID, designID string, unbilledMs int) int64 {
	// ⚠️ THE ORG FIRST, AND NO CLAIM WITHOUT ONE.
	//
	// The claim CLEARS the debt inside its transaction, so a payout that
	// cannot happen loses the tokens for good. `RefundTokens("", n)` returns
	// (0, nil) — a silent no-op, not an error — so resolving the org after the
	// claim and discarding its error meant a transient read failure wrote the
	// debt down, paid nothing, and still answered "refunded": n. The user is
	// permanently out of pocket with a success message on screen.
	orgID, found := trendlymodels.OrgIDForBrand(brandID)
	if !found || orgID == "" {
		log.Printf("studio export partial %s/%s: no org to refund to — debt left on the design",
			brandID, designID)
		mysentry.Capture(fmt.Errorf("partial refund: no org for brand %s", brandID),
			map[string]string{"op": "design.export.partialRefundOrg", "brandId": brandID, "designId": designID})
		// Deliberately NOT claimed. The debt stays on the design and the next
		// retry's whole-debt claim repays it, which is late but never lost.
		return 0
	}
	claimed, cerr := trendlymodels.ClaimDesignPartialRefund(ctx, brandID, designID, unbilledMs)
	if cerr != nil {
		// Not fatal: the files are recorded and the debt is still on the
		// design, so the next retry's full claim will repay it. Loud, because
		// until that retry the user is out of pocket.
		log.Printf("studio export partial %s/%s: claiming the partial refund: %v", brandID, designID, cerr)
		mysentry.Capture(cerr, map[string]string{
			"op": "design.export.partialRefundClaim", "brandId": brandID, "designId": designID,
		})
		return 0
	}
	if claimed <= 0 {
		return 0
	}
	if _, rerr := trendlymodels.RefundTokens(orgID, claimed); rerr != nil {
		log.Printf("studio export partial %s/%s: refund PAYOUT FAILED, %d tokens owed: %v",
			brandID, designID, claimed, rerr)
		mysentry.Capture(rerr, map[string]string{
			"op": "design.export.partialRefundPayout", "brandId": brandID,
			"designId": designID, "tokens": fmt.Sprint(claimed),
		})
		return 0
	}
	log.Printf("design %s/%s: refunded %d tokens for %dms of film that did not render",
		brandID, designID, claimed, unbilledMs)
	return claimed
}

// missingSlideNumbers is the 1-based slide numbers the plan asked for and the
// export did not produce, in plan order.
//
// One-based because it is shown to a person: the renderer's slide 3 is the
// user's slide 4 and nobody but the code counts from zero.
func missingSlideNumbers(plan []PlannedExport, delivered map[int]bool) []int {
	out := make([]int, 0, len(plan))
	for _, p := range plan {
		if delivered[p.Index] {
			continue
		}
		out = append(out, p.Index+1)
	}
	return out
}

// partialFailureReason is the sentence the app shows when the caller had none.
//
// It names the slides rather than counting them: "slide 4 did not render"
// tells somebody which scene to look at, where "1 slide failed" sends them
// counting tiles.
func partialFailureReason(missing []int, planned int) string {
	switch {
	case len(missing) == 0:
		return "The export failed."
	case len(missing) == planned:
		return "This export produced no files. Please try again."
	case len(missing) == 1:
		return fmt.Sprintf("Slide %d did not render. %s — try the export again.",
			missing[0], othersReady(planned-1))
	default:
		return fmt.Sprintf("Slides %s did not render. %s — try the export again.",
			joinNumbers(missing), othersReady(planned-len(missing)))
	}
}

// othersReady agrees with its own number. One landed slide used to read "The
// other 1 are ready", which a user sees on the one path this endpoint exists
// to make less bewildering.
func othersReady(n int) string {
	if n == 1 {
		return "The other one is ready"
	}
	return fmt.Sprintf("The other %d are ready", n)
}

// joinNumbers writes "4, 5 and 6".
func joinNumbers(ns []int) string {
	parts := make([]string, 0, len(ns))
	for _, n := range ns {
		parts = append(parts, fmt.Sprint(n))
	}
	if len(parts) < 2 {
		return strings.Join(parts, "")
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}
