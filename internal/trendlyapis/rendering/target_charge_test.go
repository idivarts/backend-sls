package rendering

// The publish gate and the Export button must price one design identically.
//
// They are two doors into the same render: a person pressing Export
// (design.RenderDesign) and a scheduled post discovering its film was never
// rendered (publishing's gate, through ResolveFilmTarget). Before this they
// disagreed — the gate could not reach the export plan, because `rendering`
// cannot import `design`, so it priced every design on its duration alone and
// charged a carousel for encoding its photographs.

import (
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

func scene(id string, startMs, durMs int, slide string) trendlymodels.DesignScene {
	return trendlymodels.DesignScene{ID: id, StartMs: startMs, DurationMs: durMs, Slide: slide}
}

func TestTheGatePricesWhatTheExportButtonPrices(t *testing.T) {
	five := []trendlymodels.DesignScene{
		scene("s1", 0, 3000, "still"), scene("s2", 3000, 4000, "motion"),
		scene("s3", 7000, 3000, "still"), scene("s4", 10000, 5000, "motion"),
		scene("s5", 15000, 3000, "still"),
	}
	cases := []struct {
		name string
		d    *trendlymodels.Design
	}{
		{"a photograph", &trendlymodels.Design{
			Kind: trendlymodels.DesignKindStill, DurationMs: 4000,
			Scenes: []trendlymodels.DesignScene{scene("only", 0, 4000, "still")}}},
		{"a mixed carousel", &trendlymodels.Design{
			Kind: trendlymodels.DesignKindSlides, DurationMs: 18000, Scenes: five}},
		{"an all-still carousel", &trendlymodels.Design{
			Kind: trendlymodels.DesignKindSlides, DurationMs: 9000,
			Scenes: []trendlymodels.DesignScene{
				scene("a", 0, 3000, "still"), scene("b", 3000, 3000, "still"),
				scene("c", 6000, 3000, "still")}}},
		{"a film", &trendlymodels.Design{
			Kind: trendlymodels.DesignKindFilm, DurationMs: 18000, Scenes: five}},
	}
	for _, c := range cases {
		gate := trendlymodels.ExportTokenCost(planForCharge(c.d))
		// What design.RenderDesign charges, expressed the only way this
		// package can reach it: the same two model calls, which is the point
		// of the plan living in trendlymodels at all.
		kept, _ := trendlymodels.CappedPlan(
			trendlymodels.PlanExports(c.d.Kind, c.d.Scenes, c.d.DurationMs))
		button := trendlymodels.ExportTokenCost(kept)
		if gate != button {
			t.Fatalf("%s: gate charges %d, Export charges %d", c.name, gate, button)
		}
		t.Logf("  %-22s both doors charge %d", c.name, gate)
	}
}

func TestAPhotographIsFreeThroughTheGateToo(t *testing.T) {
	d := &trendlymodels.Design{
		Kind: trendlymodels.DesignKindStill, DurationMs: 4000,
		Scenes: []trendlymodels.DesignScene{scene("only", 0, 4000, "still")},
	}
	if got := trendlymodels.ExportTokenCost(planForCharge(d)); got != 0 {
		t.Fatalf("a scheduled photograph still costs %d tokens", got)
	}
	// And the regression that matters: the duration curve it replaced.
	if old := trendlymodels.DesignV3RenderTokenCost(d.DurationMs); old == 0 {
		t.Fatal("the old curve was already zero — this test proves nothing")
	}
}

func TestAFilmIsPricedExactlyAsBefore(t *testing.T) {
	for _, ms := range []int{0, 5000, 18000, 60000} {
		d := &trendlymodels.Design{Kind: trendlymodels.DesignKindFilm, DurationMs: ms}
		got := trendlymodels.ExportTokenCost(planForCharge(d))
		want := trendlymodels.DesignV3RenderTokenCost(ms)
		if got != want {
			t.Fatalf("film %dms: gate now charges %d, used to charge %d", ms, got, want)
		}
	}
}
