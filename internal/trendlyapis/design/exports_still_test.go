package design

import (
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

func planScene(id string, startMs, durMs int, slide string) trendlymodels.DesignScene {
	return trendlymodels.DesignScene{ID: id, StartMs: startMs, DurationMs: durMs, Slide: slide}
}

// A film is still one video over the whole timeline. This is the regression
// guard on the path every design in the product currently takes.
func TestPlanExportsFilmIsOneVideo(t *testing.T) {
	for _, kind := range []string{trendlymodels.DesignKindFilm, "", "something-new"} {
		plan := PlanExports(kind, []trendlymodels.DesignScene{
			planScene("hook", 0, 3000, ""),
			planScene("payoff", 3000, 3000, ""),
		}, 6000)
		if len(plan) != 1 {
			t.Fatalf("kind %q planned %d exports, want 1", kind, len(plan))
		}
		got := plan[0]
		if got.Type != trendlymodels.DesignExportVideo || got.StartMs != 0 || got.EndMs != 6000 || got.Index != 0 {
			t.Fatalf("kind %q planned %+v", kind, got)
		}
		if got.SceneID != "" {
			t.Fatalf("a film's export names a scene (%q); it is the whole document", got.SceneID)
		}
	}
}

// ⚠️ The still is taken at the END of the scene, not its middle. A mid-scene
// snapshot catches text mid-flight — the one thing a photograph must not show
// — and nothing about the resulting PNG says it was captured too early.
func TestPlanExportsStillSnapshotsNearTheEnd(t *testing.T) {
	plan := PlanExports(trendlymodels.DesignKindStill, nil, 4000)
	if len(plan) != 1 {
		t.Fatalf("planned %d exports, want 1", len(plan))
	}
	got := plan[0]
	if got.Type != trendlymodels.DesignExportImage {
		t.Fatalf("a still planned a %s", got.Type)
	}
	if got.StartMs != got.EndMs {
		t.Fatalf("an image's range is one instant, got %d..%d", got.StartMs, got.EndMs)
	}
	if got.StartMs != 4000-snapshotSettleMs {
		t.Fatalf("snapshot at %dms, want %dms (the end, settled)", got.StartMs, 4000-snapshotSettleMs)
	}
	if got.DurationMs() != 0 {
		t.Fatalf("an image covers %dms of film; a screenshot covers none", got.DurationMs())
	}
}

// A design whose project was never measured. Snapshotting at `0 - 50` would be
// a negative seek, which the CLI reads as an error or as frame zero depending
// on the version — neither of which is a photograph of the design.
func TestPlanExportsStillWithNoDurationSnapshotsTheFirstFrame(t *testing.T) {
	plan := PlanExports(trendlymodels.DesignKindStill, nil, 0)
	if plan[0].StartMs != 0 {
		t.Fatalf("snapshot at %dms, want 0", plan[0].StartMs)
	}
}

// The whole of A3 in one assertion: five slides, three stills and two motion,
// come back as five items in timeline order with the right types and ranges.
func TestPlanExportsSlidesWalksScenesInOrder(t *testing.T) {
	// Deliberately out of document order, because the carousel's order is
	// what a user sees and it must not depend on the parser's.
	plan := PlanExports(trendlymodels.DesignKindSlides, []trendlymodels.DesignScene{
		planScene("s3", 8000, 4000, trendlymodels.DesignSlideMotion),
		planScene("s1", 0, 4000, ""),
		planScene("s5", 16000, 4000, trendlymodels.DesignSlideStill),
		planScene("s2", 4000, 4000, trendlymodels.DesignSlideStill),
		planScene("s4", 12000, 4000, trendlymodels.DesignSlideMotion),
	}, 20000)

	if len(plan) != 5 {
		t.Fatalf("planned %d exports, want 5", len(plan))
	}
	wantIDs := []string{"s1", "s2", "s3", "s4", "s5"}
	wantTypes := []string{
		trendlymodels.DesignExportImage,
		trendlymodels.DesignExportImage,
		trendlymodels.DesignExportVideo,
		trendlymodels.DesignExportVideo,
		trendlymodels.DesignExportImage,
	}
	for i, p := range plan {
		if p.Index != i {
			t.Fatalf("item %d carries index %d; index IS publish order", i, p.Index)
		}
		if p.SceneID != wantIDs[i] {
			t.Fatalf("item %d is scene %q, want %q", i, p.SceneID, wantIDs[i])
		}
		if p.Type != wantTypes[i] {
			t.Fatalf("item %d (%s) is a %s, want %s", i, p.SceneID, p.Type, wantTypes[i])
		}
	}

	// s3 is motion: the whole scene, so the MP4 is the scene's own range.
	if plan[2].StartMs != 8000 || plan[2].EndMs != 12000 {
		t.Fatalf("motion slide s3 renders %d..%d, want 8000..12000", plan[2].StartMs, plan[2].EndMs)
	}
	// s2 is a still: one instant at the end of ITS scene, not the film's.
	if plan[1].StartMs != 8000-snapshotSettleMs {
		t.Fatalf("still slide s2 snapshots at %dms, want %dms", plan[1].StartMs, 8000-snapshotSettleMs)
	}
}

// No attribute on a slides design means still (design_shape.go). A carousel of
// photographs must not have to say so ten times, and reading an absent
// attribute as motion would charge a render per slide.
func TestPlanExportsSlidesDefaultToStills(t *testing.T) {
	plan := PlanExports(trendlymodels.DesignKindSlides, []trendlymodels.DesignScene{
		planScene("a", 0, 3000, ""),
		planScene("b", 3000, 3000, ""),
	}, 6000)
	for _, p := range plan {
		if p.Type != trendlymodels.DesignExportImage {
			t.Fatalf("slide %s with no data-slide planned a %s", p.SceneID, p.Type)
		}
	}
	if ms := ExportBillableMs(plan); ms != 0 {
		t.Fatalf("an all-stills carousel bills %dms of film; it encodes none", ms)
	}
}

// ⚠️ The price of a carousel is the sum of its MOTION slides and nothing else.
// Charging the film's whole duration would bill a ten-photograph carousel for
// forty seconds of video it never encodes.
func TestExportBillableMsCountsOnlyTheMotionSlides(t *testing.T) {
	plan := PlanExports(trendlymodels.DesignKindSlides, []trendlymodels.DesignScene{
		planScene("s1", 0, 4000, trendlymodels.DesignSlideStill),
		planScene("s2", 4000, 4000, trendlymodels.DesignSlideMotion),
		planScene("s3", 8000, 4000, trendlymodels.DesignSlideStill),
		planScene("s4", 12000, 2500, trendlymodels.DesignSlideMotion),
	}, 14500)
	if ms := ExportBillableMs(plan); ms != 6500 {
		t.Fatalf("billed %dms, want 6500 (4000 + 2500)", ms)
	}
	// And a film still bills its whole length, which is what it has always
	// been charged.
	film := PlanExports(trendlymodels.DesignKindFilm, nil, 14500)
	if ms := ExportBillableMs(film); ms != 14500 {
		t.Fatalf("a film bills %dms, want 14500", ms)
	}
}

// A slides design whose scenes were never parsed. An empty plan would let a
// render report success having produced no files at all.
func TestPlanExportsSlidesWithNoScenesFallsBackToOneStill(t *testing.T) {
	plan := PlanExports(trendlymodels.DesignKindSlides, nil, 5000)
	if len(plan) != 1 || plan[0].Type != trendlymodels.DesignExportImage {
		t.Fatalf("planned %+v, want one image", plan)
	}
}

// A scene the parser could not measure must still render something. A
// zero-length range is a file the encoder refuses, which reads to the user as
// a failed carousel rather than as a malformed scene.
func TestPlanExportsSlidesGivesAnUnmeasuredSceneARange(t *testing.T) {
	plan := PlanExports(trendlymodels.DesignKindSlides, []trendlymodels.DesignScene{
		planScene("s1", 0, 0, trendlymodels.DesignSlideMotion),
		planScene("s2", 3000, 3000, trendlymodels.DesignSlideMotion),
	}, 6000)
	if plan[0].EndMs != 3000 {
		t.Fatalf("unmeasured s1 renders 0..%d, want 0..3000 (the next scene's start)", plan[0].EndMs)
	}
	// The last scene has no successor, so it reaches the end of the film.
	if plan[1].EndMs != 6000 {
		t.Fatalf("s2 renders ..%d, want ..6000", plan[1].EndMs)
	}
}

// A slide shorter than the settle window would otherwise be snapshotted BEFORE
// it starts — i.e. a photograph of the previous slide, with nothing to say so.
func TestPlanExportsClampsAShortSlideIntoItsOwnScene(t *testing.T) {
	plan := PlanExports(trendlymodels.DesignKindSlides, []trendlymodels.DesignScene{
		planScene("s1", 0, 4000, trendlymodels.DesignSlideStill),
		planScene("s2", 4000, 20, trendlymodels.DesignSlideStill),
	}, 4020)
	if plan[1].StartMs < 4000 {
		t.Fatalf("slide s2 snapshots at %dms, which is inside slide s1", plan[1].StartMs)
	}
}

// Instagram takes ten children and silently ignores the rest, so an eleventh
// slide is a render charged for a file that can never publish.
func TestCappedPlanDropsPastTenAndNamesWhatItDropped(t *testing.T) {
	var scenes []trendlymodels.DesignScene
	for i := 0; i < 12; i++ {
		scenes = append(scenes, planScene("s"+itoa(i+1), i*1000, 1000, trendlymodels.DesignSlideStill))
	}
	kept, dropped := CappedPlan(PlanExports(trendlymodels.DesignKindSlides, scenes, 12000))
	if len(kept) != MaxCarouselSlides {
		t.Fatalf("kept %d slides, want %d", len(kept), MaxCarouselSlides)
	}
	if len(dropped) != 2 || dropped[0] != "s11" || dropped[1] != "s12" {
		t.Fatalf("dropped %v, want [s11 s12] — by name, so the message can say which", dropped)
	}
	// Ten or fewer is untouched, and reports nothing.
	kept, dropped = CappedPlan(PlanExports(trendlymodels.DesignKindSlides, scenes[:10], 10000))
	if len(kept) != 10 || dropped != nil {
		t.Fatalf("a ten-slide carousel was capped: kept=%d dropped=%v", len(kept), dropped)
	}
}
