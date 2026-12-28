package design

// Everything A5 adds is a rule a model's output has to satisfy, and every one
// of them fails silently and late: a prompt that forgot to mention data-slide
// produces a film the exporter slices into frames of a film, and a gate that
// sampled the wrong instants passes a carousel whose published cards nobody
// measured. Neither raises anything anywhere.
//
// So the rules are pure functions and this is where they are held. ⚠️ No test
// in here drives a model, and none of them may start to: the point of putting
// the rules in functions was that they are checkable without a frontier-model
// call on somebody's wallet.

import (
	"strconv"
	"strings"
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/hfproject"
)

func slideClip(id, kind string, startMs, durMs int) trendlymodels.DesignClip {
	return trendlymodels.DesignClip{ElementID: id, Kind: kind, StartMs: startMs, DurationMs: durMs}
}

// ── The prompt ──────────────────────────────────────────────────────────────

// The film path is the one that has been measured, repaired and shipped, and
// this phase has no business moving a comma in it. A legacy design carrying no
// kind at all is a film too.
func TestAFilmsPromptIsUntouchedByTheKindBlock(t *testing.T) {
	for _, kind := range []string{trendlymodels.DesignKindFilm, "", "something-a-newer-client-sent"} {
		if got := authoringKindBrief(kind); got != "" {
			t.Fatalf("kind %q added %d characters to the film prompt", kind, len(got))
		}
		if got := checkSampleTimesMs(kind, []trendlymodels.DesignScene{
			planScene("hook", 0, 3000, ""),
		}, 6000); got != nil {
			t.Fatalf("kind %q asked the gate for %v; a film is checked as it always was", kind, got)
		}
		if got := slideShapeFindings(kind, []trendlymodels.DesignScene{
			planScene("hook", 0, 3000, ""),
		}, []trendlymodels.DesignClip{slideClip("score", hfproject.ClipMusic, 0, 6000)}, 6000); got != nil {
			t.Fatalf("kind %q produced slide findings on a film: %v", kind, got)
		}
	}
}

// The three things the renderer has never heard of. data-slide is ours; the
// slide boundary is invisible to a renderer that sees one timeline; and the
// frozen frame is what a still slide is judged on. A carousel brief missing any
// of them is a film brief with a different title.
func TestTheCarouselBriefSaysWhatTheRendererCannotTellTheModel(t *testing.T) {
	brief := authoringKindBrief(trendlymodels.DesignKindSlides)
	for _, want := range []string{
		`data-slide`,
		`data-slide="still"`,
		`data-slide="motion"`,
		`<section id="slide-2"`,
		"SLIDE 1 IS THE HOOK",
		"THE LAST SLIDE\nIS THE CALL TO ACTION",
		"NOTHING MAY CROSS A SLIDE BOUNDARY",
		"the swipe is the transition",
		"NO SOUNDTRACK ACROSS THE CAROUSEL",
		"A STILL SLIDE MUST READ FROZEN",
		"no exit animation",
		"EVERY SLIDE SHARES ONE CANVAS",
	} {
		if !strings.Contains(brief, want) {
			t.Fatalf("the carousel brief never says %q", want)
		}
	}
}

// ⚠️ The cap in the prose is the cap CappedPlan enforces. A number typed into
// the prompt that drifts from the one in the code is worse than no number: the
// model writes eleven slides, is told the limit nowhere, and the eleventh is
// dropped without a word at publish.
func TestTheCarouselBriefStatesTheCapTheCodeEnforces(t *testing.T) {
	brief := authoringKindBrief(trendlymodels.DesignKindSlides)
	cap := strconv.Itoa(MaxCarouselSlides)
	if !strings.Contains(brief, "At most "+cap+",") {
		t.Fatalf("the brief does not state the real cap of %s:\n%s", cap, brief)
	}
	if !strings.Contains(brief, "the first "+cap+" children") {
		t.Fatalf("the brief does not say Instagram publishes the first %s children", cap)
	}
	if !strings.Contains(brief, "make "+strconv.Itoa(defaultCarouselSlides)+".") {
		t.Fatalf("the brief does not state the default slide count of %d", defaultCarouselSlides)
	}
}

// A still is a one-scene brief with no voiceover, no beats and no soundtrack —
// the three things that are written, sometimes paid for, and then discarded by
// an exporter that takes one frame.
func TestThePhotographBriefIsAOneSceneBrief(t *testing.T) {
	brief := authoringKindBrief(trendlymodels.DesignKindStill)
	for _, want := range []string{
		"THIS IS A PHOTOGRAPH, NOT A FILM",
		"ONE SCENE",
		"NO SOUND AND NO CAPTIONS",
		"NO EXIT ANIMATION",
		"data-hold",
	} {
		if !strings.Contains(brief, want) {
			t.Fatalf("the photograph brief never says %q", want)
		}
	}
	// It must NOT invite the film's furniture back in.
	if strings.Contains(brief, "voiceover is") {
		t.Fatal("the photograph brief explains how to write a voiceover")
	}
}

// ── The gate's sample times ─────────────────────────────────────────────────

// A film is checked with exactly the arguments it was checked with before this
// phase existed. The regression guard on every design in the product today.
func TestCheckArgumentsAreUnchangedForAFilm(t *testing.T) {
	got := checkArgsForKind(trendlymodels.DesignKindFilm, []trendlymodels.DesignScene{
		planScene("hook", 0, 3000, ""),
		planScene("payoff", 3000, 3000, ""),
	}, 6000)
	want := []string{"--json", "--max-issues", "20"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("a film is now checked with %v, want %v", got, want)
	}
}

// ⚠️ The whole of A5's gate in one assertion. `check` samples nine midpoints
// spread across the duration, and on a 4-second still none of them is the frame
// that gets published — the one 50 ms before the end. --at moves the contrast
// and layout passes onto it.
func TestTheGateLooksAtTheFrameAPhotographPublishes(t *testing.T) {
	args := checkArgsForKind(trendlymodels.DesignKindStill, nil, 4000)
	if len(args) != 5 || args[3] != "--at" {
		t.Fatalf("a still is checked with %v", args)
	}
	// 4000 - 50, in SECONDS.
	if args[4] != "3.950" {
		t.Fatalf("the gate looks at %ss, want 3.950 — the instant PlanExports snapshots", args[4])
	}
	// And it is the same instant the exporter takes, not a second opinion
	// about it.
	plan := PlanExports(trendlymodels.DesignKindStill, nil, 4000)
	if got := checkSampleTimesMs(trendlymodels.DesignKindStill, nil, 4000); len(got) != 1 || got[0] != plan[0].StartMs {
		t.Fatalf("the gate looks at %vms and the exporter takes %dms", got, plan[0].StartMs)
	}
}

// Five slides, three frozen and two moving. Each still is sampled at the
// instant it is published; each motion slide gets its midpoint, because --at
// REPLACES the default grid rather than adding to it — without this the motion
// slides would be the only part of the film nothing looked at.
func TestTheGateLooksAtEverySlide(t *testing.T) {
	scenes := []trendlymodels.DesignScene{
		planScene("s1", 0, 3000, ""),                                  // still  → 2950
		planScene("s2", 3000, 4000, trendlymodels.DesignSlideMotion),  // motion → 5000
		planScene("s3", 7000, 3000, trendlymodels.DesignSlideStill),   // still  → 9950
		planScene("s4", 10000, 5000, trendlymodels.DesignSlideMotion), // motion → 12500
		planScene("s5", 15000, 3000, ""),                              // still  → 17950
	}
	got := checkSampleTimesMs(trendlymodels.DesignKindSlides, scenes, 18000)
	want := []int{2950, 5000, 9950, 12500, 17950}
	if len(got) != len(want) {
		t.Fatalf("the gate looks at %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("slide %d sampled at %dms, want %dms", i+1, got[i], want[i])
		}
	}
	if arg := atArg(got); arg != "2.950,5.000,9.950,12.500,17.950" {
		t.Fatalf("--at %s", arg)
	}
}

// ⚠️ SECONDS. Every time the Hyperframes CLI takes is in seconds and every time
// on our side is in milliseconds. Read as milliseconds, 3950 asks for an
// instant an hour into a four-second film — which the CLI drops as out of range,
// leaving the check with nothing to sample at all.
func TestTheAtArgumentIsSecondsNotMilliseconds(t *testing.T) {
	for _, c := range []struct {
		ms   []int
		want string
	}{
		{[]int{0}, "0.000"},
		{[]int{50}, "0.050"},
		{[]int{3950}, "3.950"},
		{[]int{1, 999}, "0.001,0.999"},
		{nil, ""},
	} {
		if got := atArg(c.ms); got != c.want {
			t.Fatalf("atArg(%v) = %q, want %q", c.ms, got, c.want)
		}
	}
}

// A time at or past the composition's own duration is dropped by the CLI, and
// if every time is dropped it throws "no layout samples run" instead of
// checking the film — so a disagreement between our parse of the duration and
// the renderer's would become a draft that nothing examined.
func TestNoSampleSitsAtOrPastTheDuration(t *testing.T) {
	for _, c := range []struct {
		name       string
		kind       string
		scenes     []trendlymodels.DesignScene
		durationMs int
	}{
		{"a still shorter than the settle window", trendlymodels.DesignKindStill, nil, 20},
		{"a still nobody measured", trendlymodels.DesignKindStill, nil, 0},
		{"a motion slide running to the last frame", trendlymodels.DesignKindSlides, []trendlymodels.DesignScene{
			planScene("a", 0, 1000, ""),
			planScene("b", 1000, 1000, trendlymodels.DesignSlideMotion),
		}, 2000},
		{"a slide the parser could not measure", trendlymodels.DesignKindSlides, []trendlymodels.DesignScene{
			planScene("a", 0, 0, trendlymodels.DesignSlideMotion),
		}, 3000},
	} {
		for _, at := range checkSampleTimesMs(c.kind, c.scenes, c.durationMs) {
			if at < 0 {
				t.Fatalf("%s: sampled at %dms", c.name, at)
			}
			if c.durationMs > 0 && at >= c.durationMs {
				t.Fatalf("%s: sampled at %dms, which is at or past the %dms duration",
					c.name, at, c.durationMs)
			}
		}
	}
}

// An eleventh slide is never exported and never published, so spending a
// browser sample on its frame is spending it on nothing.
func TestTheGateDoesNotSampleASlidePastTheCap(t *testing.T) {
	scenes := make([]trendlymodels.DesignScene, 0, MaxCarouselSlides+3)
	for i := 0; i < MaxCarouselSlides+3; i++ {
		scenes = append(scenes, planScene("s"+strconv.Itoa(i), i*1000, 1000, ""))
	}
	got := checkSampleTimesMs(trendlymodels.DesignKindSlides, scenes, (MaxCarouselSlides+3)*1000)
	if len(got) != MaxCarouselSlides {
		t.Fatalf("the gate looks at %d frames, want the %d that publish", len(got), MaxCarouselSlides)
	}
}

// ⚠️ The agreement this phase rests on: the windows these findings are computed
// from are the SAME windows the exporter slices. Two copies of "the end of the
// scene, settled" would be two chances to disagree, and the disagreement would
// be invisible — a gate passing a frame nobody publishes.
func TestSlideWindowsAgreeWithThePlan(t *testing.T) {
	scenes := []trendlymodels.DesignScene{
		planScene("s1", 0, 3000, ""),
		planScene("s2", 3000, 4000, trendlymodels.DesignSlideMotion),
		planScene("s3", 7000, 0, ""), // unmeasured: ends where the next one starts
		planScene("s4", 9000, 3000, trendlymodels.DesignSlideMotion),
	}
	const durationMs = 12000
	windows := slideWindows(trendlymodels.DesignKindSlides, scenes, durationMs)
	plan := PlanExports(trendlymodels.DesignKindSlides, scenes, durationMs)
	if len(windows) != len(plan) {
		t.Fatalf("%d windows against %d planned exports", len(windows), len(plan))
	}
	for i, p := range plan {
		w := windows[i]
		if w.id != p.SceneID {
			t.Fatalf("window %d is %q and the plan's item is %q", i, w.id, p.SceneID)
		}
		if p.Type == trendlymodels.DesignExportVideo {
			if p.StartMs != w.startMs || p.EndMs != w.endMs {
				t.Fatalf("slide %d renders %d..%d and its window is %d..%d",
					i+1, p.StartMs, p.EndMs, w.startMs, w.endMs)
			}
			if !w.motion {
				t.Fatalf("slide %d renders a film and its window says still", i+1)
			}
			continue
		}
		if p.StartMs < w.startMs || p.StartMs >= w.endMs {
			t.Fatalf("slide %d is snapshotted at %dms, outside its window %d..%d",
				i+1, p.StartMs, w.startMs, w.endMs)
		}
		if w.motion {
			t.Fatalf("slide %d is snapshotted and its window says motion", i+1)
		}
	}
}

// ── The findings the gate cannot make ───────────────────────────────────────

// A carousel of photographs with nothing crossing a seam is the shape this
// whole phase is trying to produce. It must come back with nothing to say.
func TestAWellMadeCarouselHasNoFindings(t *testing.T) {
	scenes := []trendlymodels.DesignScene{
		planScene("hook", 0, 3000, ""),
		planScene("point", 3000, 3000, ""),
		planScene("cta", 6000, 3000, ""),
	}
	clips := []trendlymodels.DesignClip{
		slideClip("hook-shot", hfproject.ClipImage, 0, 3000),
		slideClip("point-shot", hfproject.ClipImage, 3000, 3000),
		// A clip that states only its start inherits the scene's end, which is
		// exactly where the next slide begins — the half-open window is what
		// keeps a perfectly tiled carousel clean.
		slideClip("cta-mark", hfproject.ClipImage, 6000, 3000),
	}
	if got := slideShapeFindings(trendlymodels.DesignKindSlides, scenes, clips, 9000); len(got) != 0 {
		t.Fatalf("a well-made carousel was refused: %v", got)
	}
}

// A score over the whole carousel: the most expensive thing a film-shaped model
// writes here, and the one the renderer's gate is happiest with. Nothing plays
// across a carousel, so it is heard by nobody.
func TestACarouselWideSoundtrackIsAFinding(t *testing.T) {
	scenes := []trendlymodels.DesignScene{
		planScene("a", 0, 3000, ""),
		planScene("b", 3000, 3000, ""),
	}
	got := slideShapeFindings(trendlymodels.DesignKindSlides, scenes,
		[]trendlymodels.DesignClip{slideClip("score", hfproject.ClipMusic, 0, 6000)}, 6000)
	if len(got) != 1 {
		t.Fatalf("got %d findings, want 1: %v", len(got), got)
	}
	for _, want := range []string{"#score", "spans", "slide 1 (a)", "slide 2 (b)", "heard by nobody"} {
		if !strings.Contains(got[0], want) {
			t.Fatalf("the finding never says %q:\n%s", want, got[0])
		}
	}
}

// Each slide is its own file, so a thing spanning two of them is cut in half
// and published as a half-finished frame on both.
func TestSomethingCrossingASlideBoundaryIsAFinding(t *testing.T) {
	scenes := []trendlymodels.DesignScene{
		planScene("a", 0, 4000, ""),
		planScene("b", 4000, 4000, ""),
	}
	got := slideShapeFindings(trendlymodels.DesignKindSlides, scenes,
		[]trendlymodels.DesignClip{slideClip("drift", hfproject.ClipImage, 3000, 2000)}, 8000)
	if len(got) != 1 || !strings.Contains(got[0], "#drift") {
		t.Fatalf("a clip crossing a seam produced %v", got)
	}
	if !strings.Contains(got[0], "cut in half") {
		t.Fatalf("the finding does not say what happens to it:\n%s", got[0])
	}
}

// A clip the film timed outside every slide is published nowhere, which looks
// identical in the document to one that works.
func TestAClipOutsideEverySlideIsAFinding(t *testing.T) {
	scenes := []trendlymodels.DesignScene{
		planScene("a", 0, 3000, ""),
		planScene("b", 3000, 3000, ""),
	}
	got := slideShapeFindings(trendlymodels.DesignKindSlides, scenes,
		[]trendlymodels.DesignClip{slideClip("stray", hfproject.ClipImage, 9000, 1000)}, 6000)
	if len(got) != 1 || !strings.Contains(got[0], "outside every slide") {
		t.Fatalf("a clip past the last slide produced %v", got)
	}
}

// The settled decision: each motion slide carries its OWN audio. Sound inside
// one motion slide's window is the one place sound belongs in a carousel, and
// refusing it would make the decision unimplementable.
func TestSoundInsideAMotionSlideIsLeftAlone(t *testing.T) {
	scenes := []trendlymodels.DesignScene{
		planScene("a", 0, 3000, ""),
		planScene("b", 3000, 4000, trendlymodels.DesignSlideMotion),
		planScene("c", 7000, 3000, ""),
	}
	clips := []trendlymodels.DesignClip{
		slideClip("b-vo", hfproject.ClipVoice, 3000, 4000),
		slideClip("b-words", hfproject.ClipCaptions, 3000, 4000),
		slideClip("b-sfx", hfproject.ClipSound, 3500, 500),
	}
	if got := slideShapeFindings(trendlymodels.DesignKindSlides, scenes, clips, 10000); len(got) != 0 {
		t.Fatalf("a motion slide's own audio was refused: %v", got)
	}
}

// And the mirror: the same audio on a FROZEN slide is written, fetched or
// generated, charged in the case of a voice, and then thrown away.
func TestSoundOnAStillSlideIsAFinding(t *testing.T) {
	scenes := []trendlymodels.DesignScene{
		planScene("a", 0, 3000, ""),
		planScene("b", 3000, 3000, trendlymodels.DesignSlideMotion),
	}
	got := slideShapeFindings(trendlymodels.DesignKindSlides, scenes, []trendlymodels.DesignClip{
		slideClip("a-vo", hfproject.ClipVoice, 0, 3000),
		slideClip("a-words", hfproject.ClipCaptions, 0, 3000),
	}, 6000)
	if len(got) != 1 {
		t.Fatalf("got %d findings, want 1: %v", len(got), got)
	}
	for _, want := range []string{"#a-vo", "#a-words", "a still slide", `data-slide="motion"`} {
		if !strings.Contains(got[0], want) {
			t.Fatalf("the finding never says %q:\n%s", want, got[0])
		}
	}
}

// A photograph is one frame: a voiceover on it is paid for and discarded, and a
// caption track over it shows words for something nobody hears.
func TestSoundOnAPhotographIsAFinding(t *testing.T) {
	got := slideShapeFindings(trendlymodels.DesignKindStill,
		[]trendlymodels.DesignScene{planScene("only", 0, 3000, "")},
		[]trendlymodels.DesignClip{slideClip("vo", hfproject.ClipVoice, 0, 3000)}, 3000)
	if len(got) != 1 || !strings.Contains(got[0], "a photograph") {
		t.Fatalf("sound on a photograph produced %v", got)
	}
	// And a photograph with nothing to play is clean.
	if got := slideShapeFindings(trendlymodels.DesignKindStill,
		[]trendlymodels.DesignScene{planScene("only", 0, 3000, "")},
		[]trendlymodels.DesignClip{slideClip("shot", hfproject.ClipImage, 0, 3000)}, 3000); len(got) != 0 {
		t.Fatalf("a clean photograph was refused: %v", got)
	}
}

// A second scene on a photograph is laid out, checked and never seen — and
// nothing about the exported PNG says there was more.
func TestASecondSceneOnAPhotographIsAFinding(t *testing.T) {
	got := slideShapeFindings(trendlymodels.DesignKindStill, []trendlymodels.DesignScene{
		planScene("one", 0, 2000, ""),
		planScene("two", 2000, 2000, ""),
	}, nil, 4000)
	if len(got) != 1 {
		t.Fatalf("got %d findings, want 1: %v", len(got), got)
	}
	for _, want := range []string{"PHOTOGRAPH", "2 scenes", "one and two", "ONE scene"} {
		if !strings.Contains(got[0], want) {
			t.Fatalf("the finding never says %q:\n%s", want, got[0])
		}
	}
}

// A one-slide carousel is REFUSED at publish — Instagram will not take it — so
// it is not a smaller carousel, it is a post that cannot go out.
func TestAOneSlideCarouselIsAFinding(t *testing.T) {
	got := slideShapeFindings(trendlymodels.DesignKindSlides,
		[]trendlymodels.DesignScene{planScene("only", 0, 4000, "")}, nil, 4000)
	if len(got) != 1 || !strings.Contains(got[0], "ONE slide") {
		t.Fatalf("a one-slide carousel produced %v", got)
	}
	if !strings.Contains(got[0], "refused at publish") {
		t.Fatalf("the finding does not say it cannot go out:\n%s", got[0])
	}
	// And a carousel with no scenes at all says so in its own words rather
	// than reporting one slide.
	none := slideShapeFindings(trendlymodels.DesignKindSlides, nil, nil, 4000)
	if len(none) != 1 || !strings.Contains(none[0], "no slides at all") {
		t.Fatalf("an empty carousel produced %v", none)
	}
}

// Past the cap the slides are dropped SILENTLY by the API, so the finding names
// which ones rather than counting them: "slides 11 and 12" is actionable where
// "2 dropped" sends somebody counting.
func TestSlidesPastTheCapAreNamed(t *testing.T) {
	scenes := make([]trendlymodels.DesignScene, 0, MaxCarouselSlides+2)
	for i := 0; i < MaxCarouselSlides+2; i++ {
		scenes = append(scenes, planScene("s"+strconv.Itoa(i+1), i*1000, 1000, ""))
	}
	got := slideShapeFindings(trendlymodels.DesignKindSlides, scenes, nil, (MaxCarouselSlides+2)*1000)
	if len(got) != 1 {
		t.Fatalf("got %d findings, want 1: %v", len(got), got)
	}
	for _, want := range []string{
		"slide " + strconv.Itoa(MaxCarouselSlides+1),
		"slide " + strconv.Itoa(MaxCarouselSlides+2),
		"will never be seen",
	} {
		if !strings.Contains(got[0], want) {
			t.Fatalf("the finding never says %q:\n%s", want, got[0])
		}
	}
	// Exactly the cap is fine.
	if f := slideShapeFindings(trendlymodels.DesignKindSlides,
		scenes[:MaxCarouselSlides], nil, MaxCarouselSlides*1000); len(f) != 0 {
		t.Fatalf("a carousel at the cap was refused: %v", f)
	}
}

// ⚠️ The deliberate GAP, recorded so nobody fills it from the clip list. The
// clip parser maps a `cutout` declaration — which makes a STILL, on an <img> —
// to ClipVideo, so "footage on a frozen slide" cannot be told apart from "a
// cut-out photograph on a frozen slide" from here. A false finding costs a
// frontier-model repair and a film edited away from what was right, so this one
// is in the prompt, where being wrong costs nothing.
func TestFootageOnAStillSlideIsLeftToThePrompt(t *testing.T) {
	got := slideShapeFindings(trendlymodels.DesignKindSlides, []trendlymodels.DesignScene{
		planScene("a", 0, 3000, ""),
		planScene("b", 3000, 3000, ""),
	}, []trendlymodels.DesignClip{slideClip("cutout", hfproject.ClipVideo, 0, 3000)}, 6000)
	if len(got) != 0 {
		t.Fatalf("a video-kind clip on a frozen slide produced a finding: %v", got)
	}
	if !strings.Contains(authoringKindBrief(trendlymodels.DesignKindSlides),
		"Footage on a\nstill slide is one frozen frame") {
		t.Fatal("and the prompt does not cover it either")
	}
}

// Scene clips are the spine, not things ON a slide. Reading one as a clip would
// report every single slide as crossing its own boundary.
func TestTheScenesThemselvesAreNotClipsOnASlide(t *testing.T) {
	scenes := []trendlymodels.DesignScene{
		planScene("a", 0, 3000, ""),
		planScene("b", 3000, 3000, ""),
	}
	clips := []trendlymodels.DesignClip{
		slideClip("a", hfproject.ClipScene, 0, 3000),
		slideClip("b", hfproject.ClipScene, 3000, 3000),
	}
	if got := slideShapeFindings(trendlymodels.DesignKindSlides, scenes, clips, 6000); len(got) != 0 {
		t.Fatalf("the scenes were read as clips: %v", got)
	}
}

// A finding is read by a model that has to act on it, and a wall of twelve ids
// is a list it skims.
func TestAFindingNamesEnoughAndThenCounts(t *testing.T) {
	for _, c := range []struct {
		in   []string
		want string
	}{
		{nil, ""},
		{[]string{"a"}, "a"},
		{[]string{"a", "b"}, "a and b"},
		{[]string{"a", "b", "c"}, "a, b and c"},
		{[]string{"a", "b", "c", "d", "e", "f", "g"}, "a, b, c, d and e and 2 more"},
	} {
		if got := namedList(c.in); got != c.want {
			t.Fatalf("namedList(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

// An element with no id is its own gate failure ("<audio> has data-start but no
// id … this audio will be SILENT in renders"), so the finding says so rather
// than printing "the voice #" and leaving the model hunting.
func TestAnUnnamedElementIsNamedByItsKind(t *testing.T) {
	got := slideShapeFindings(trendlymodels.DesignKindStill,
		[]trendlymodels.DesignScene{planScene("only", 0, 3000, "")},
		[]trendlymodels.DesignClip{slideClip("", hfproject.ClipMusic, 0, 3000)}, 3000)
	if len(got) != 1 || !strings.Contains(got[0], "an unnamed music element") {
		t.Fatalf("an unnamed element produced %v", got)
	}
}

// The run's kind is read through NormalizeDesignKind, and a job whose design
// could not be held is a film — the behaviour this package had before kinds
// existed. A prompt builder that panics takes the whole job with it.
func TestTheRunsKindIsNilSafeAndNormalised(t *testing.T) {
	var none *authorRun
	if none.kind() != trendlymodels.DesignKindFilm {
		t.Fatal("a nil run is not a film")
	}
	if (&authorRun{}).kind() != trendlymodels.DesignKindFilm {
		t.Fatal("a run with no design is not a film")
	}
	a := &authorRun{design: &trendlymodels.Design{Kind: "slides"}}
	if a.kind() != trendlymodels.DesignKindSlides {
		t.Fatalf("kind = %q", a.kind())
	}
	b := &authorRun{design: &trendlymodels.Design{Kind: "from-a-newer-client"}}
	if b.kind() != trendlymodels.DesignKindFilm {
		t.Fatalf("an unknown kind read as %q, want film", b.kind())
	}
}

// ── Raising a warning that is not a warning ─────────────────────────────────

// ⚠️ The fixture is the real thing, copied from a `check --json` run against a
// two-slide project whose first card is white type on a plate that turns white
// 100 ms before the slide ends — the most unreadable card it is possible to
// publish. Three runs over the same defect, same CLI, same project:
//
//	default 9-sample grid   0 findings   (it never sampled the published frame)
//	--at 2.950,5.950        1 WARNING    (one sample per card, so never "held")
//	--at 2.950 alone        1 ERROR      (sampledTimes < 2, so held by the rule)
//
// Those numbers are why this promotion exists. A carousel samples each card
// once by construction, so the contrast pass's "held" rule can never fire on
// one, and the finding arrives below the bar digestCheck reads.
const realContrastWarning = `{
  "contrast": {
    "ok": true, "errorCount": 0, "warningCount": 1,
    "findings": [{
      "code": "contrast_aa_failure",
      "severity": "warning",
      "message": "Contrast is 1:1; WCAG AA requires 3:1.",
      "text": "Cold brew, zero sugar",
      "fg": "rgb(255,255,255)", "bg": "rgb(255,255,255)",
      "ratio": 1, "requiredRatio": 3, "large": true,
      "selector": "#slide-1-title",
      "sourceFile": "index.html",
      "time": 2.95, "times": [2.95]
    }],
    "samples": [2.95, 5.95]
  }
}`

func TestAnUnreadableCardIsRaisedEvenThoughTheCliCallsItAWarning(t *testing.T) {
	frozen := []frozenFrame{{atMs: 2950, label: "slide 1 (hook)"}, {atMs: 5950, label: "slide 2 (cta)"}}
	got := frozenLegibilityFindings([]byte(realContrastWarning), frozen)
	if len(got) != 1 {
		t.Fatalf("got %d findings, want 1: %v", len(got), got)
	}
	for _, want := range []string{
		"index.html: ",
		"Contrast is 1:1; WCAG AA requires 3:1.",
		"#slide-1-title",
		"slide 1 (hook)",
		"it is the picture itself",
	} {
		if !strings.Contains(got[0], want) {
			t.Fatalf("the raised finding never says %q:\n%s", want, got[0])
		}
	}
	// And digestCheck on its own still reads nothing from it, which is the
	// whole reason the promotion is needed rather than a tidy-up.
	if v := digestCheck([]byte(realContrastWarning)); len(v.problems) != 0 {
		t.Fatalf("digestCheck already saw %v; the promotion is redundant", v.problems)
	}
}

// A contrast reading taken at a motion slide's midpoint IS a flash
// mid-animation — the case the CLI's rule is right about. Raising it would send
// a frontier model to repair a frame that is one of ninety in a card nobody
// pauses on.
func TestAContrastWarningAwayFromAPublishedCardIsLeftAlone(t *testing.T) {
	// 5.0 s is the midpoint of a motion slide — one frame of ninety, which is
	// exactly the flash the CLI's "held" rule is right to call a warning.
	// Raising it would send a frontier model to repair a frame nobody pauses on.
	motion := strings.Replace(realContrastWarning, `"time": 2.95`, `"time": 5`, 1)
	if got := frozenLegibilityFindings([]byte(motion),
		[]frozenFrame{{atMs: 2950, label: "slide 1 (hook)"}}); len(got) != 0 {
		t.Fatalf("a mid-motion reading was raised: %v", got)
	}
	// And a reading a whole second away from a published frame is not rounded
	// onto it.
	near := strings.Replace(realContrastWarning, `"time": 2.95`, `"time": 3.95`, 1)
	if got := frozenLegibilityFindings([]byte(near),
		[]frozenFrame{{atMs: 2950, label: "slide 1 (hook)"}}); len(got) != 0 {
		t.Fatalf("a reading 1s away was matched: %v", got)
	}
	// Rounding slack, though, must not lose the real one: the CLI echoes --at
	// back as it parsed it, and a hair of float drift is not a different frame.
	drift := strings.Replace(realContrastWarning, `"time": 2.95`, `"time": 2.9501`, 1)
	if got := frozenLegibilityFindings([]byte(drift),
		[]frozenFrame{{atMs: 2950, label: "slide 1 (hook)"}}); len(got) != 1 {
		t.Fatalf("float drift lost the finding: %v", got)
	}
}

// digestCheck already carries every error. Raising it again would list the same
// measurement twice in one repair turn, which reads as two problems.
func TestAContrastErrorIsNotRaisedASecondTime(t *testing.T) {
	asError := strings.Replace(realContrastWarning, `"severity": "warning"`, `"severity": "error"`, 1)
	if got := frozenLegibilityFindings([]byte(asError),
		[]frozenFrame{{atMs: 2950, label: "slide 1 (hook)"}}); len(got) != 0 {
		t.Fatalf("an error was raised a second time: %v", got)
	}
	if v := digestCheck([]byte(asError)); len(v.problems) != 1 {
		t.Fatalf("digestCheck found %v, want the one error", v.problems)
	}
}

// A film has no frozen frames, so nothing is promoted on the path that works —
// and an unreadable report promotes nothing rather than claiming a pass.
func TestNothingIsPromotedWithoutAPublishedFrame(t *testing.T) {
	for _, frozen := range [][]frozenFrame{nil, {}} {
		if got := frozenLegibilityFindings([]byte(realContrastWarning), frozen); got != nil {
			t.Fatalf("a film promoted %v", got)
		}
	}
	for _, report := range []string{"", "null", "not json at all", "[]"} {
		if got := frozenLegibilityFindings([]byte(report),
			[]frozenFrame{{atMs: 2950, label: "slide 1"}}); got != nil {
			t.Fatalf("report %q promoted %v", report, got)
		}
	}
}

// ⚠️ ONE code, deliberately. Everything else the layout pass raises keeps its
// own severity under --at, and promoting a craft warning would have the model
// repairing a dead stretch on a photograph — which is what a photograph IS.
func TestOnlyContrastIsPromoted(t *testing.T) {
	for _, code := range []string{"first_frame_empty", "dead_stretch", "audio_none", "blank_span"} {
		report := strings.Replace(realContrastWarning, `"code": "contrast_aa_failure"`,
			`"code": "`+code+`"`, 1)
		if got := frozenLegibilityFindings([]byte(report),
			[]frozenFrame{{atMs: 2950, label: "slide 1"}}); len(got) != 0 {
			t.Fatalf("%s was promoted: %v", code, got)
		}
	}
}

// Only the cards published as PICTURES count: a motion slide is a film, and a
// contrast reading inside it is one frame of ninety.
func TestFrozenFramesAreOnlyTheOnesPublishedAsPictures(t *testing.T) {
	scenes := []trendlymodels.DesignScene{
		planScene("hook", 0, 3000, ""),
		planScene("clip", 3000, 4000, trendlymodels.DesignSlideMotion),
		planScene("cta", 7000, 3000, ""),
	}
	frozen := frozenFrames(trendlymodels.DesignKindSlides, scenes, 10000)
	if len(frozen) != 2 {
		t.Fatalf("got %d frozen frames, want 2: %+v", len(frozen), frozen)
	}
	if frozen[0].atMs != 2950 || frozen[0].label != "slide 1 (hook)" {
		t.Fatalf("frozen[0] = %+v", frozen[0])
	}
	if frozen[1].atMs != 9950 || frozen[1].label != "slide 3 (cta)" {
		t.Fatalf("frozen[1] = %+v", frozen[1])
	}
	// A photograph names itself rather than claiming to be a slide.
	one := frozenFrames(trendlymodels.DesignKindStill, nil, 4000)
	if len(one) != 1 || one[0].atMs != 3950 || one[0].label != "the photograph" {
		t.Fatalf("a still's frozen frames = %+v", one)
	}
	if got := frozenFrames(trendlymodels.DesignKindFilm, scenes, 10000); got != nil {
		t.Fatalf("a film has frozen frames: %+v", got)
	}
}
