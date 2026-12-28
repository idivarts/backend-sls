package design

import (
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

/*
What an export costs, taken from the plan rather than from the design's
duration — the fix A7 exists for. Every figure here is one nobody sees: a
still billed as a film over-charges by a whole reel and reports nothing.
*/

func chargeScene(id string, startMs, durationMs int, slide string) trendlymodels.DesignScene {
	return trendlymodels.DesignScene{ID: id, StartMs: startMs, DurationMs: durationMs, Slide: slide}
}

// The settled decision, end to end: a photo export costs nothing, because it
// is a screenshot.
//
// ⚠️ THE REGRESSION THIS PINS. The old charge was
// DesignV3RenderTokenCost(d.DurationMs), which for a 4-second photograph is
// 1,239 tokens — a film's price for a browser screenshot.
func TestAStillCostsNothing(t *testing.T) {
	plan := PlanExports(trendlymodels.DesignKindStill, nil, 4_000)
	if got := ExportTokenCost(plan); got != 0 {
		t.Fatalf("a still costs %d tokens, want 0", got)
	}
	if asFilm := trendlymodels.DesignV3RenderTokenCost(4_000); asFilm != 1239 {
		t.Fatalf("the old film price for a 4s design is %d, expected 1239 — "+
			"if this moved, the saving stated in the handoff moved with it", asFilm)
	}
}

// A carousel of nothing but photographs is the same arithmetic. Ten
// screenshots are ten screenshots.
func TestACarouselOfStillsCostsNothing(t *testing.T) {
	scenes := []trendlymodels.DesignScene{
		chargeScene("s1", 0, 3_000, ""),
		chargeScene("s2", 3_000, 3_000, trendlymodels.DesignSlideStill),
		chargeScene("s3", 6_000, 3_000, ""),
	}
	plan := PlanExports(trendlymodels.DesignKindSlides, scenes, 9_000)
	if len(plan) != 3 {
		t.Fatalf("plan has %d items, want 3", len(plan))
	}
	if ms := ExportBillableMs(plan); ms != 0 {
		t.Fatalf("billable = %dms, want 0 — no slide is encoded", ms)
	}
	if got := ExportTokenCost(plan); got != 0 {
		t.Fatalf("an all-stills carousel costs %d tokens, want 0", got)
	}
}

// The brief's own sentence: a carousel's charge is the sum of its motion
// slides' durations, computable before the queue.
func TestAMixedCarouselChargesItsMotionSlidesOnly(t *testing.T) {
	scenes := []trendlymodels.DesignScene{
		chargeScene("s1", 0, 3_000, trendlymodels.DesignSlideStill),
		chargeScene("s2", 3_000, 4_000, trendlymodels.DesignSlideMotion),
		chargeScene("s3", 7_000, 3_000, trendlymodels.DesignSlideStill),
		chargeScene("s4", 10_000, 5_000, trendlymodels.DesignSlideMotion),
		chargeScene("s5", 15_000, 5_000, trendlymodels.DesignSlideStill),
	}
	plan := PlanExports(trendlymodels.DesignKindSlides, scenes, 20_000)

	if len(plan) != 5 {
		t.Fatalf("plan has %d items, want one per slide", len(plan))
	}
	if n := ExportVideoItems(plan); n != 2 {
		t.Fatalf("%d video items, want 2", n)
	}
	if ms := ExportBillableMs(plan); ms != 9_000 {
		t.Fatalf("billable = %dms, want 9000 (4000 + 5000)", ms)
	}
	if got := ExportTokenCost(plan); got != 1858 {
		t.Fatalf("the carousel costs %d tokens, want 1858", got)
	}
	// What it used to cost: the whole 20-second timeline, as a film.
	if asFilm := trendlymodels.DesignV3RenderTokenCost(20_000); asFilm <= 1858 {
		t.Fatalf("the old film price was %d, which is not more than the %d A7 charges", asFilm, 1858)
	}
}

// Nothing observable changes for the path every design in the product takes.
func TestAFilmIsChargedExactlyAsBefore(t *testing.T) {
	for _, ms := range []int{0, 1_000, 12_000, 15_000, 30_000} {
		plan := PlanExports(trendlymodels.DesignKindFilm, nil, ms)
		got := ExportTokenCost(plan)
		want := trendlymodels.DesignV3RenderTokenCost(ms)
		if got != want {
			t.Fatalf("a %dms film costs %d, want %d — the figure RenderDesign charged before A7", ms, got, want)
		}
	}
}

// A design predating the kind field, or one from a client ahead of this build,
// is a film — and must be charged as one rather than given away.
func TestAnUnknownKindIsChargedAsAFilm(t *testing.T) {
	for _, kind := range []string{"", "lenticular"} {
		plan := PlanExports(kind, nil, 12_000)
		if got, want := ExportTokenCost(plan), trendlymodels.DesignV3RenderTokenCost(12_000); got != want {
			t.Fatalf("kind %q costs %d, want the film price %d", kind, got, want)
		}
	}
}

// The eleventh slide is never rendered, so it is never charged for. Capping
// before pricing is what makes that true rather than aspirational.
func TestSlidesPastTheCapAreNotCharged(t *testing.T) {
	scenes := make([]trendlymodels.DesignScene, 0, 12)
	for i := 0; i < 12; i++ {
		scenes = append(scenes, chargeScene("s", i*2_000, 2_000, trendlymodels.DesignSlideMotion))
	}
	full := PlanExports(trendlymodels.DesignKindSlides, scenes, 24_000)
	kept, dropped := CappedPlan(full)

	if len(kept) != MaxCarouselSlides || len(dropped) != 2 {
		t.Fatalf("capped to %d with %d dropped, want %d and 2", len(kept), len(dropped), MaxCarouselSlides)
	}
	if ms := ExportBillableMs(kept); ms != 20_000 {
		t.Fatalf("billable after the cap = %dms, want 20000 — ten slides, not twelve", ms)
	}
	if ExportTokenCost(kept) >= ExportTokenCost(full) {
		t.Fatalf("capping did not reduce the charge")
	}
}

// ── What a partial failure gives back ──────────────────────────────────────

// Slide 4 of 6 failing refunds 4-6, and the stills among them contribute
// nothing because nothing was charged for them.
func TestUndeliveredBillableMsCountsOnlyTheMissingMotion(t *testing.T) {
	scenes := []trendlymodels.DesignScene{
		chargeScene("s1", 0, 3_000, trendlymodels.DesignSlideStill),
		chargeScene("s2", 3_000, 4_000, trendlymodels.DesignSlideMotion),
		chargeScene("s3", 7_000, 3_000, trendlymodels.DesignSlideStill),
		chargeScene("s4", 10_000, 5_000, trendlymodels.DesignSlideMotion),
		chargeScene("s5", 15_000, 2_000, trendlymodels.DesignSlideStill),
		chargeScene("s6", 17_000, 3_000, trendlymodels.DesignSlideMotion),
	}
	plan := PlanExports(trendlymodels.DesignKindSlides, scenes, 20_000)
	if ms := ExportBillableMs(plan); ms != 12_000 {
		t.Fatalf("billable = %dms, want 12000", ms)
	}

	// Slides 1-3 landed (indices 0,1,2); 4, 5 and 6 did not.
	delivered := map[int]bool{0: true, 1: true, 2: true}
	if ms := UndeliveredBillableMs(plan, delivered); ms != 8_000 {
		t.Fatalf("undelivered = %dms, want 8000 — slide 4's 5,000 and slide 6's 3,000, "+
			"with slide 5's photograph contributing nothing", ms)
	}

	// Nothing missing, nothing owed.
	all := map[int]bool{0: true, 1: true, 2: true, 3: true, 4: true, 5: true}
	if ms := UndeliveredBillableMs(plan, all); ms != 0 {
		t.Fatalf("a complete export has %dms undelivered, want 0", ms)
	}

	// Nothing landed: the whole charge is owed back.
	if ms := UndeliveredBillableMs(plan, nil); ms != 12_000 {
		t.Fatalf("a total failure has %dms undelivered, want the whole 12000", ms)
	}
}

// A carousel of photographs that fails owes nothing, because it cost nothing.
func TestAFailedStillOwesNothingBack(t *testing.T) {
	plan := PlanExports(trendlymodels.DesignKindStill, nil, 4_000)
	if ms := UndeliveredBillableMs(plan, nil); ms != 0 {
		t.Fatalf("a failed still has %dms undelivered, want 0", ms)
	}
}

// The end-to-end arithmetic the handoff quotes: charge, partial failure,
// refund, remainder.
func TestTheChargeAndTheRefundAgree(t *testing.T) {
	scenes := []trendlymodels.DesignScene{
		chargeScene("s1", 0, 3_000, trendlymodels.DesignSlideStill),
		chargeScene("s2", 3_000, 4_000, trendlymodels.DesignSlideMotion),
		chargeScene("s3", 7_000, 3_000, trendlymodels.DesignSlideStill),
		chargeScene("s4", 10_000, 5_000, trendlymodels.DesignSlideMotion),
		chargeScene("s5", 15_000, 5_000, trendlymodels.DesignSlideStill),
	}
	plan := PlanExports(trendlymodels.DesignKindSlides, scenes, 20_000)
	charged := ExportTokenCost(plan)
	billable := ExportBillableMs(plan)

	// Slides 1-3 landed; 4 (a 5,000ms film) and 5 (a photograph) did not.
	undelivered := UndeliveredBillableMs(plan, map[int]bool{0: true, 1: true, 2: true})
	refund := trendlymodels.DesignRefundShare(charged, billable, undelivered)

	if charged != 1858 || refund != 1033 {
		t.Fatalf("charged %d and refunded %d, want 1858 and 1033", charged, refund)
	}
	if refund > charged {
		t.Fatalf("refunded %d against a charge of %d", refund, charged)
	}
	if kept := charged - refund; kept != 825 {
		t.Fatalf("kept %d for the one motion slide that rendered, want 825", kept)
	}
}
