package rendering

import (
	"context"
	"log"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

// ── What is this content's film, and has it been exported? ──────────────────
//
// One question, asked by the publish gate when a scheduled post comes due. A
// post publishes its ATTACHMENTS, and for a post made in Design Studio those
// attachments are written by the render worker when the MP4 lands — so a post
// whose film has never been rendered has nothing to publish, and one whose
// film changed after the last render would publish the previous cut.
//
// ── What used to be here ────────────────────────────────────────────────────
// A precedence rule between two v2 media kinds: a content could carry an HTML
// design revision AND a composition (a timeline) and they disagreed about what
// "the current media" was, so the rule lived here once rather than in both the
// Render button and the publish gate. Both of those documents are gone. A post
// has one film or no film, which is why this file is now a lookup.
type FilmTarget struct {
	// DesignID is the film: brands/{brandID}/designs/{designID}.
	DesignID string

	RenderURL    string
	RenderStatus string

	// Tokens is what rendering this film will cost the wallet, and
	// ChargedTokens is what it has ALREADY been charged for the render
	// currently recorded on it. Non-zero means "owed": a retry after a
	// failure must not charge twice.
	Tokens        int64
	ChargedTokens int64

	// BillableMs is the film inside Tokens that actually has to be encoded —
	// the denominator a PARTIAL failure is apportioned against. A carousel's
	// photographs contribute nothing to it, which is the whole reason it is
	// not simply the design's duration.
	BillableMs int

	// Problem is a user-facing sentence when this film cannot be rendered at
	// all, however long anything waits. Empty means nothing is in the way.
	Problem string
}

// ResolveFilmTarget returns the content's film, or nil when it has none.
//
// nil is the common and correct answer: a post whose media is an upload has
// nothing to render, and the gate publishes it as it stands.
func ResolveFilmTarget(ctx context.Context, brandID string, ct *trendlymodels.Content) (*FilmTarget, error) {
	if ct == nil || ct.DesignV3Ref == nil || ct.DesignV3Ref.DesignID == "" {
		return nil, nil
	}
	// The DESIGN document, not the pointer on the content. The pointer caches
	// renderUrl for the app to read, and a cache is exactly what must not be
	// trusted by the thing deciding whether to spend money on a render.
	d, err := trendlymodels.GetDesign(ctx, brandID, ct.DesignV3Ref.DesignID)
	if err != nil || d == nil {
		return nil, err
	}
	// A film with no project has nothing to render and never will, however
	// long a caller waits. Saying so here is what stops the publish gate
	// burning its whole deferral budget to arrive at a generic timeout.
	problem := ""
	if d.ProjectPrefix == "" {
		problem = "This film has not been written yet, so there is nothing to render."
	}
	return &FilmTarget{
		DesignID:     d.ID,
		RenderURL:    d.RenderURL,
		RenderStatus: d.RenderStatus,
		// ⚠️ Priced from the PLAN, not from the duration.
		//
		// This is the publish gate's door into a render: a scheduled post
		// whose film was never rendered is rendered for the user here, and
		// charged here. Pricing it on duration alone charged a carousel for
		// encoding the whole timeline — including its photographs, which are
		// browser screenshots with no encode — and charged a photograph as a
		// full film. The Export button has priced from the plan since A7;
		// these two doors must not disagree about what one design costs.
		//
		// A film's plan is one video spanning the whole timeline, so for a
		// film this is identical to the duration curve it replaces.
		Tokens:        trendlymodels.ExportTokenCost(planForCharge(d)),
		BillableMs:    trendlymodels.ExportBillableMs(planForCharge(d)),
		ChargedTokens: d.ChargedTokens,
		Problem:       problem,
	}, nil
}

// InFlight reports whether a render for this film is already running, so the
// gate waits rather than starting a second one.
func (t *FilmTarget) InFlight() bool {
	return t.RenderStatus == trendlymodels.DesignRenderQueued ||
		t.RenderStatus == trendlymodels.DesignRenderRendering
}

// SubmitFilmRender starts a render of a film and leaves the document saying so.
//
// ⚠️ THE THREE STEPS ARE NOT OPTIONAL AND NOT REORDERABLE.
//
// Charge, then mark queued, THEN dispatch. The charge is first because the
// wallet must not be raced. The mark is before the dispatch because the
// document is the only place anything can see that a render is running: the
// worker does not write `rendering` until a Batch task actually starts, which
// on Spot is routinely longer than the publish gate's 60-second re-check. A
// caller that dispatches without marking therefore looks at an empty status a
// minute later, concludes nothing is running, and fires a second render — and
// a third, up to its retry budget, each one a Fargate task, with whichever
// finishes last overwriting the post's attachments.
//
// `alreadyPaid` is for a retry of a render the user has already been charged
// for: the debt is recorded on the design, and charging again for an attempt
// we lost is how one failure becomes two payments.
//
// It does NOT gate on the wallet — the caller decides that. A person pressing
// Render is refused when they are out of tokens; a scheduled post is not,
// since failing a publish the user set up days ago over a token balance is the
// worse outcome.
func SubmitFilmRender(ctx context.Context, brandID string, t *FilmTarget, alreadyPaid bool) error {
	if !alreadyPaid && t.Tokens > 0 {
		if orgID := orgIDForBrand(brandID); orgID != "" {
			// The billable film goes down WITH the charge, so a partial
			// failure of this render can be apportioned rather than refunded
			// whole.
			//
			// This used to write ZERO, which the refund path reads as "no
			// denominator" and repays everything still owed. The comment here
			// justified it by saying this path prices every design as a film
			// and cannot reach the export plan — both of which stopped being
			// true when the plan moved into trendlymodels. A scheduled
			// six-slide carousel charged 1,858 and failing on slide 5 gave
			// back all 1,858 for four delivered slides, where the Export
			// button's door would have kept 825.
			if _, err := trendlymodels.DeductTokens(orgID, t.Tokens); err != nil {
				log.Printf("render meter: deduct %d tokens for org %s: %v", t.Tokens, orgID, err)
			} else if err := trendlymodels.SetDesignCharge(ctx, brandID, t.DesignID, t.Tokens, t.BillableMs); err != nil {
				log.Printf("render meter: mark charged %s: %v", t.DesignID, err)
			}
		}
	}

	if err := trendlymodels.MarkDesignRenderQueued(ctx, brandID, t.DesignID); err != nil {
		// Loud, and then on: a dispatch nobody can see is worse than a
		// dispatch, but refusing to render at all is worse than both.
		log.Printf("render: mark queued %s: %v", t.DesignID, err)
	}

	// A media ceiling of ZERO: "resolve from anything free, buy nothing". The
	// film's media was fetched when it was written, so a render needs nothing
	// bought — and this is the one render nobody is watching, which makes it
	// the worst place to let an unattended job spend money.
	if err := SubmitDesignV3Render(brandID, t.DesignID, "", false, 0); err != nil {
		_ = trendlymodels.MarkDesignRenderFailed(ctx, brandID, t.DesignID,
			"We couldn't start the render. Please try again.")
		return err
	}
	return nil
}

// planForCharge is what this design will actually produce, capped.
//
// Capped because a slide past the ten-child cap is never exported and never
// published: charging for it would bill the user for a file the renderer is
// about to drop by name.
func planForCharge(d *trendlymodels.Design) []trendlymodels.PlannedExport {
	kept, _ := trendlymodels.CappedPlan(
		trendlymodels.PlanExports(d.Kind, d.Scenes, d.DurationMs),
	)
	return kept
}
