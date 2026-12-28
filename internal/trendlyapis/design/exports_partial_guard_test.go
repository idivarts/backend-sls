package design

// The locks on the partial-export refund.
//
// A review found that this endpoint was a refund machine: nothing clears a
// charge when a render SUCCEEDS, and the handler flipped the design to failed
// itself before claiming — so a delivered 20s film could be reported as
// "nothing landed" and refunded in full, repeatably, while the film, the post
// and its attachments all stayed exactly where they were. Every render in the
// product could be made free.
//
// Two locks now stand in the way, and these pin both.

import (
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

// Lock 1: delivery settles the debt, so there is nothing left to claim.
func TestADeliveredRenderOwesNothing(t *testing.T) {
	// The exploit's starting state: charged, and the render came back.
	d := &trendlymodels.Design{
		RenderStatus:      trendlymodels.DesignRenderDone,
		RenderURL:         "https://cdn/film.mp4",
		ChargedTokens:     1858,
		ChargedBillableMs: 20000,
	}
	// PlanDesignRefund is the one decision every claim goes through.
	if got := trendlymodels.PlanDesignRefund(d, 20000, false); got.Tokens != 0 {
		t.Fatalf("a done render offered %d tokens back; it must offer 0", got.Tokens)
	}
	// And the same design after SetDesignRenderResult has run, which is what
	// the fix actually writes: no debt at all.
	cleared := &trendlymodels.Design{
		RenderStatus: trendlymodels.DesignRenderDone,
		RenderURL:    "https://cdn/film.mp4",
	}
	if got := trendlymodels.PlanDesignRefund(cleared, 20000, false); got.Tokens != 0 {
		t.Fatalf("a settled design offered %d tokens back", got.Tokens)
	}
}

// Lock 2: a report whose indices the plan never asked for is refused, so a
// client cannot manufacture "everything is missing".
func TestAnUnplannedIndexCannotManufactureAFullRefund(t *testing.T) {
	five := []trendlymodels.DesignScene{
		planScene("s1", 0, 3000, "still"), planScene("s2", 3000, 4000, "motion"),
		planScene("s3", 7000, 3000, "still"), planScene("s4", 10000, 5000, "motion"),
		planScene("s5", 15000, 3000, "still"),
	}
	plan, _ := CappedPlan(PlanExports(trendlymodels.DesignKindSlides, five, 18000))

	planned := map[int]bool{}
	for _, p := range plan {
		planned[p.Index] = true
	}
	for _, idx := range []int{10, 11, 12, 13, 14, 15} {
		if planned[idx] {
			t.Fatalf("index %d is in the plan; the test's premise is wrong", idx)
		}
	}
	// Reporting six real files at indices 10..15 used to leave `delivered`
	// empty of every PLANNED index, so the whole charge read as undelivered.
	all := UndeliveredBillableMs(plan, map[int]bool{})
	some := UndeliveredBillableMs(plan, map[int]bool{10: true, 11: true, 12: true})
	if all != some {
		t.Fatalf("premise check: unplanned indices should not reduce the undelivered film (%d vs %d)", all, some)
	}
	if all != 9000 {
		t.Fatalf("the two motion slides are 9000ms of billable film, got %d", all)
	}
	// The handler now refuses such a request outright; this records why it
	// must, since the arithmetic alone cannot tell a stray index from a
	// genuinely missing slide.
}

// And the legitimate case still works: a real 4-of-5 short export apportions.
func TestARealShortExportStillApportions(t *testing.T) {
	five := []trendlymodels.DesignScene{
		planScene("s1", 0, 3000, "still"), planScene("s2", 3000, 4000, "motion"),
		planScene("s3", 7000, 3000, "still"), planScene("s4", 10000, 5000, "motion"),
		planScene("s5", 15000, 3000, "still"),
	}
	plan, _ := CappedPlan(PlanExports(trendlymodels.DesignKindSlides, five, 18000))
	// Slides 1-3 landed (indices 0,1,2); the 5000ms motion slide did not.
	delivered := map[int]bool{0: true, 1: true, 2: true}
	if got := UndeliveredBillableMs(plan, delivered); got != 5000 {
		t.Fatalf("undelivered billable film = %d, want 5000", got)
	}
	d := &trendlymodels.Design{
		RenderStatus:      trendlymodels.DesignRenderFailed,
		ChargedTokens:     1858,
		ChargedBillableMs: 9000,
	}
	got := trendlymodels.PlanDesignRefund(d, 5000, false)
	if got.Tokens != 1033 {
		t.Fatalf("refund = %d, want 1033 (ceil(1858 * 5000/9000))", got.Tokens)
	}
}
