package design

// What the director is told when the design is NOT a film, and how the gate
// looks at a frame that will never be seen moving.
//
// ── Why the authoring prompt needed a mode at all ───────────────────────────
// Everything upstream of this file learned about kinds: Design.Kind is
// film|still|slides, PlanExports knows a still is one snapshot and a carousel
// is one artifact per scene, and the publisher knows how to send ten children
// to Instagram. The one thing that did not know was the MODEL. It was handed
// the film contract — scenes, transitions, a voiceover, a soundtrack, captions
// timed against it — and asked for a carousel, so it wrote a film and the
// export sliced it into ten frames of a film: words mid-flight, a transition
// cut in half at every seam, and a score nobody will ever hear because no
// carousel plays anything.
//
// So a carousel is briefed as a carousel. Three things in it are OURS and
// appear in no Hyperframes document, which is why they have to be said here
// rather than left to the contract:
//
//	data-slide         how a slide exports; the renderer has never heard of it
//	the slide boundary the renderer sees one timeline, the viewer sees ten cards
//	the frozen frame   what a still slide is JUDGED on, 50 ms before its end
//
// ── Why the gate moved with it ──────────────────────────────────────────────
// `check` samples nine midpoints spread evenly across the duration (measured in
// the installed CLI: buildLayoutSampleTimes, samples=9). On a film that is the
// film. On a six-slide carousel it is nine instants that need not land on ANY
// of the six frames that actually get published — so the one frame a slide is
// judged on could be the only frame nobody measured. `--at` replaces the
// midpoint grid with times we choose (it REPLACES it — see the same function),
// so the contrast and layout passes run on the published frames themselves.
//
// ── Why the findings here are ours and not the gate's ───────────────────────
// Everything in slideShapeFindings is invisible to `check`, for one reason: the
// gate sees ONE timeline. It cannot know that the timeline is going to be cut
// into cards, so a score across the whole thing, a tween spanning two scenes
// and an eleventh slide are all perfectly good films to it. They are only
// wrong because of what happens after the render, which is the one thing the
// renderer does not do.
//
// Every rule below fails silently and late — at the publish gate, or on a post
// somebody looks at — so each one is a pure function with a table test instead.

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/hfproject"
)

// defaultCarouselSlides is how many slides a brief that does not say gets.
//
// Five: enough to open, make three points and close, and half the cap, so a
// brief that wanted more has room to ask. Stated in the prompt rather than
// enforced anywhere — a brief asking for three gets three.
const defaultCarouselSlides = 5

// kind is the design's kind, normalised, and film for a run with no design.
//
// Nil-safe because every caller is on the authoring path, where the design is
// read before the run begins — but a prompt builder that panics takes the whole
// job with it, and the fallback is the behaviour this package had before kinds
// existed.
func (a *authorRun) kind() string {
	if a == nil || a.design == nil {
		return trendlymodels.DesignKindFilm
	}
	return trendlymodels.NormalizeDesignKind(a.design.Kind)
}

// authoringKindBrief is the block added to the authoring system prompt for a
// design that is not a film.
//
// ⚠️ EMPTY FOR A FILM, deliberately. A film's prompt is the one that has been
// measured, repaired and shipped, and this phase has no business moving a comma
// in it: a carousel is a new mode, not a reinterpretation of the old one. The
// test pins that the film prompt is byte-identical to the one without this.
//
// Placed AFTER the canvas line and BEFORE "HOW THIS RUN WORKS", because it
// overrides the contract above it (a carousel has no soundtrack; a photograph
// has no voiceover) and an override only reads as one when it comes second.
func authoringKindBrief(kind string) string {
	switch trendlymodels.NormalizeDesignKind(kind) {
	case trendlymodels.DesignKindStill:
		return stillBrief
	case trendlymodels.DesignKindSlides:
		return slidesBrief
	default:
		return ""
	}
}

// stillBrief is the photograph mode.
//
// A still is a one-scene brief, and the three things it must not have —
// voiceover, beats, soundtrack — are not style notes: nothing about a
// photograph is ever played, so every one of them is generated, paid for, and
// then discarded by the exporter.
const stillBrief = `

THIS IS A PHOTOGRAPH, NOT A FILM.

What is exported is ONE IMAGE: the frame taken 50 ms before the end of the
document. Nothing is played, nothing is heard, and no other instant of this
document reaches anybody.

ONE SCENE. Put everything the photograph says inside a single <section
data-scene="…"> spanning the whole document. A second scene is never seen.
Keep the document short — two or three seconds is plenty, since its only job is
to hold the frame — and put data-hold on the scene so the deliberate stillness
is not read as a dead stretch.

EVERYTHING MUST HAVE LANDED BY THE END. The frame is taken near the end, so
anything still on its way in is caught mid-flight and anything already animated
out is simply missing. Animate in early, in the first half-second, and leave it
there. NO EXIT ANIMATION, on anything.

NO SOUND AND NO CAPTIONS. No <audio>, no voiceover, no music, no sound effect,
no caption track. A photograph plays nothing: every one of those is written,
fetched or generated — some of them charged — and then thrown away by the
export. A film with no sound is a warning; a photograph with sound is waste.

The check is run at exactly the instant that gets published, so its contrast and
overlap findings are about the actual picture.`

// slidesBrief is the carousel mode.
//
// The hard part is not that a carousel is several files; it is that the model
// is writing ONE timeline and a viewer is going to see it as separate cards.
// Everything below follows from that one gap.
//
// ⚠️ Built from the constants rather than typed, because the cap it states is
// the cap the plan ENFORCES (CappedPlan drops past MaxCarouselSlides). A number
// in prose that drifts from the one in the code is worse than no number: the
// model writes eleven slides, is told ten is the limit nowhere, and the
// eleventh is dropped silently at publish.
var slidesBrief = fmt.Sprintf(slidesBriefTemplate,
	defaultCarouselSlides, MaxCarouselSlides, MaxCarouselSlides)

const slidesBriefTemplate = `

THIS IS A CAROUSEL, NOT A FILM.

Each top-level <section data-scene="…"> IS ONE SLIDE. Every slide is exported as
its own file and published as one card, in timeline order, and the viewer swipes
between them. There is no playback across a carousel and nothing joins one card
to the next.

  <section id="slide-2" class="scene" data-scene="slide-2"
           data-start="4" data-duration="4" data-slide="still">

HOW MANY. The brief says; make exactly that many. If it does not say, make %d.
At most %d, which is Instagram's own limit: it publishes the first %d children
of a carousel and drops the rest without saying so, so one slide past the cap is
work nobody ever sees.

SLIDE 1 IS THE HOOK. It is the only card most people ever look at, so it has to
stand alone: it cannot be a title that pays off two cards later. THE LAST SLIDE
IS THE CALL TO ACTION. Everything between them makes one point each.

data-slide SAYS HOW A SLIDE IS EXPORTED. It is ours, not the renderer's, and it
appears in no Hyperframes document:

  still   (THE DEFAULT, and what you should write unless movement is the point)
          exported as a PHOTOGRAPH, taken 50 ms before the scene ends.
  motion  exported as a short film of that scene's own time range.

A still slide costs nothing to export. A motion slide is charged for its
duration. Write still unless the slide's meaning depends on something moving.

A STILL SLIDE MUST READ FROZEN. The frame published is the one 50 ms before the
scene ends, so everything that slide says has to have LANDED by then and nothing
may have left: no exit animation, nothing fading out inside its own slide, no
word still arriving. The check is run at exactly those instants, so what it
measures for contrast and overlap is the published card itself. Footage on a
still slide is one frozen frame and a talking avatar on one is never heard —
either declare an image instead, or mark that slide data-slide="motion".

NOTHING MAY CROSS A SLIDE BOUNDARY. Each slide becomes a separate file, so a
transition that starts on slide 2 and lands on slide 3 is cut in half and
published as a half-finished frame on both. Every element, every tween and every
piece of media must sit inside ONE slide's window — from that section's
data-start to data-start plus data-duration, and no wider. Do not write
transitions BETWEEN slides: the swipe is the transition.

NO SOUNDTRACK ACROSS THE CAROUSEL. Nothing is played across the cards, so a
score over the whole thing is heard by nobody. Sound exists only inside a motion
slide, timed to that slide's own window, and a still slide has none at all — no
voiceover and no caption track.

A motion slide's <video> still goes directly under the root rather than inside
the section (that rule above stands), with EXACTLY that slide's data-start and
data-duration. The window is what makes it part of the slide.

EVERY SLIDE SHARES ONE CANVAS. Instagram crops every card to the shape of the
first one, so every scene uses the size given above and none of them differs.`

// ── The gate ────────────────────────────────────────────────────────────────

// checkBaseArgs is what `check` was called with before kinds existed, and what
// a film is still called with.
//
// --max-issues, and not for the model's sake: see (*authorRun).check.
func checkBaseArgs() []string { return []string{"--json", "--max-issues", "20"} }

// checkArgsForKind is how this draft is checked.
//
// A film is checked exactly as it always was. A still or a carousel is checked
// AT the instants that get published, because `check`'s own nine-midpoint grid
// need not land on any of them.
func checkArgsForKind(kind string, scenes []trendlymodels.DesignScene, durationMs int) []string {
	args := checkBaseArgs()
	times := checkSampleTimesMs(kind, scenes, durationMs)
	if len(times) == 0 {
		return args
	}
	return append(args, "--at", atArg(times))
}

// frozenFrame is one instant that becomes a PHOTOGRAPH somebody looks at — the
// frame a still slide publishes, or a photograph's single frame.
//
// It carries the card's name because a finding about it has to say which card:
// "contrast is 1:1" on a six-slide carousel is six different repairs.
type frozenFrame struct {
	atMs  int
	label string
}

// plannedFrames is the instant per exported file that `check` should look at,
// in MILLISECONDS and in timeline order, and the subset of them that is
// published as a still picture.
//
// ⚠️ Derived from PlanExports rather than recomputed, so the frame the gate
// measures is by construction the frame the exporter takes. Two copies of
// "50 ms before the end of the scene" would be two chances to disagree, and the
// disagreement would be invisible: a gate that passes a frame nobody publishes.
//
//   - a still item is a single instant — the one that becomes the PNG, and the
//     one a legibility finding counts on (see frozenLegibilityFindings);
//   - a motion item is a RANGE, and the gate gets its midpoint. One sample, not
//     two, so a ten-slide carousel costs about what the default grid costs.
//     Without it a motion slide would be the only part of the film NOTHING
//     looked at, since --at replaces the default grid rather than adding to it.
//
// Capped first: a slide past the cap is never exported and never published, so
// spending browser time on its frame is spending it on nothing.
//
// Empty for a film — which is what keeps the film path byte-identical.
func plannedFrames(kind string, scenes []trendlymodels.DesignScene, durationMs int) (all []int, frozen []frozenFrame) {
	kind = trendlymodels.NormalizeDesignKind(kind)
	if kind == trendlymodels.DesignKindFilm {
		return nil, nil
	}
	plan, _ := CappedPlan(PlanExports(kind, scenes, durationMs))
	for _, p := range plan {
		at := p.StartMs
		if p.EndMs > p.StartMs {
			at = p.StartMs + (p.EndMs-p.StartMs)/2
		}
		// ⚠️ Clamped under the duration, not just inside it. The CLI drops an
		// --at past the composition's own duration, and if EVERY time is
		// dropped it throws "no layout samples run" instead of checking the
		// film — turning a disagreement between our parse and the renderer's
		// into a draft nothing examined.
		if durationMs > 0 && at >= durationMs {
			at = durationMs - 1
		}
		if at < 0 {
			at = 0
		}
		all = append(all, at)
		if p.Type == trendlymodels.DesignExportImage {
			frozen = append(frozen, frozenFrame{atMs: at, label: frameLabel(kind, p)})
		}
	}
	return all, frozen
}

// frameLabel names the card a published frame belongs to.
func frameLabel(kind string, p PlannedExport) string {
	if kind == trendlymodels.DesignKindStill {
		return "the photograph"
	}
	w := slideWindow{index: p.Index, id: p.SceneID}
	return w.label()
}

// checkSampleTimesMs is what --at asks for.
func checkSampleTimesMs(kind string, scenes []trendlymodels.DesignScene, durationMs int) []int {
	all, _ := plannedFrames(kind, scenes, durationMs)
	return all
}

// frozenFrames are the instants that become a picture.
func frozenFrames(kind string, scenes []trendlymodels.DesignScene, durationMs int) []frozenFrame {
	_, frozen := plannedFrames(kind, scenes, durationMs)
	return frozen
}

// atArg renders milliseconds as the CLI's seconds.
//
// ⚠️ SECONDS. data-start, data-duration, --start, --end, --at: every time the
// Hyperframes CLI takes is in seconds, while every time on our side of the line
// is in milliseconds. Read as milliseconds, 3950 would ask for an instant an
// hour into a four-second film — which the CLI silently drops as out of range,
// leaving the check with nothing to sample.
func atArg(timesMs []int) string {
	parts := make([]string, 0, len(timesMs))
	for _, ms := range timesMs {
		parts = append(parts, strconv.FormatFloat(float64(ms)/1000, 'f', 3, 64))
	}
	return strings.Join(parts, ",")
}

// frozenLegibilityCode is the one warning that becomes a finding when it lands
// on a published frame.
//
// ⚠️ MEASURED, and this is the single least obvious thing in the phase. In the
// installed CLI a contrast failure is an error ONLY when it is HELD:
//
//	severity: held ? "error" : "warning"
//	held = sampledTimes < 2 || (failures for this element) >= 2
//
// That rule is right for a film — a word that fails contrast for one frame
// mid-tween is a flash, not a defect — and it is exactly wrong for a carousel,
// because --at gives each card ONE sample by construction, so a card can never
// fail twice and every failure on one is a warning. Run against a real
// two-slide project with white type on a plate that turns white 100 ms before
// the slide ends:
//
//	default 9-sample grid   0 findings     (it never sampled the published frame)
//	--at 2.950,5.950        1 WARNING      (one sample per card, so never "held")
//	--at 2.950 alone        1 ERROR        (sampledTimes < 2, so held by the rule)
//
// All three looked at the same unreadable white-on-white card. Without this
// promotion the carousel case is the one that reports nothing — and worse,
// moving to --at would have DEMOTED a sustained failure that the old grid
// caught across several samples. So a contrast failure measured on a frame
// that is PUBLISHED AS A PICTURE is raised here: it is not a flash, it is the
// whole artefact.
//
// Deliberately one code. Everything else the layout pass raises keeps its own
// severity under --at — a tiered layout issue seen at the only sample inside
// its element's lifetime counts as caught for that whole lifetime — so contrast
// is the only pass whose "held" rule this sampling defeats.
const frozenLegibilityCode = "contrast_aa_failure"

// frozenInstantTolerance is how close a reported time must be to an instant we
// asked for. The CLI echoes --at back as it parsed it, so this is rounding
// slack and nothing more.
const frozenInstantTolerance = 0.0015

// frozenLegibilityFindings are the warnings that are not warnings, because the
// frame they were measured on is one somebody is handed as a picture.
//
// Walks the report the same way digestCheck does — anything carrying a severity
// and a message, at any depth — because findings nest differently under lint /
// runtime / layout / contrast / craft and have moved between releases.
func frozenLegibilityFindings(report []byte, frozen []frozenFrame) []string {
	if len(report) == 0 || len(frozen) == 0 {
		return nil
	}
	var tree map[string]any
	// Into a map and not `any`, for digestCheck's own reason: a bare `null`
	// decodes into `any` without error.
	if json.Unmarshal(report, &tree) != nil || tree == nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	var walk func(node any)
	walk = func(node any) {
		switch n := node.(type) {
		case []any:
			for _, item := range n {
				walk(item)
			}
		case map[string]any:
			if finding := frozenFinding(n, frozen); finding != "" && !seen[finding] {
				seen[finding] = true
				out = append(out, finding)
			}
			// Sorted, not map order: Go randomises map iteration, and a repair
			// turn whose findings come out in a different order every run is a
			// repair nobody can reproduce. Same rule as digestCheck.
			keys := make([]string, 0, len(n))
			for key := range n {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				walk(n[key])
			}
		}
	}
	walk(map[string]any(tree))
	return out
}

// frozenFinding is this node's finding, or "" if it is not one.
func frozenFinding(n map[string]any, frozen []frozenFrame) string {
	if sev, _ := n["severity"].(string); sev != "warning" {
		return ""
	}
	if code, _ := n["code"].(string); code != frozenLegibilityCode {
		return ""
	}
	message, _ := n["message"].(string)
	if strings.TrimSpace(message) == "" {
		return ""
	}
	at, ok := n["time"].(float64)
	if !ok {
		return ""
	}
	frame, ok := frozenAt(at, frozen)
	if !ok {
		return ""
	}
	where := ""
	if selector, _ := n["selector"].(string); strings.TrimSpace(selector) != "" {
		where = " on " + strings.TrimSpace(selector)
	}
	file, _ := n["sourceFile"].(string)
	return describeFinding(file, fmt.Sprintf(
		"%s Measured%s, on the very frame %s is published as — so this is not a "+
			"flash mid-animation, it is the picture itself, and it has to clear WCAG "+
			"AA frozen. Change the colour or what sits behind it. The renderer calls "+
			"this a warning only because it saw it once, and it saw it once because a "+
			"card has one frame.",
		strings.TrimSpace(message), where, frame.label))
}

// frozenAt is the published frame a reported time belongs to.
func frozenAt(seconds float64, frozen []frozenFrame) (frozenFrame, bool) {
	for _, f := range frozen {
		d := seconds - float64(f.atMs)/1000
		if d < 0 {
			d = -d
		}
		if d <= frozenInstantTolerance {
			return f, true
		}
	}
	return frozenFrame{}, false
}

// ── What the gate cannot see ────────────────────────────────────────────────

// slideWindow is one published card's span on the one timeline.
type slideWindow struct {
	// index is 0-based; slideNo() is what a person is told.
	index int
	id    string
	// startMs and endMs are half-open: a thing ending exactly at endMs is on
	// this card and not the next.
	startMs, endMs int
	motion         bool
}

func (w slideWindow) slideNo() int { return w.index + 1 }

// label names a card the way a finding should: by its scene id where it has
// one, because that is what the model has to edit.
func (w slideWindow) label() string {
	if strings.TrimSpace(w.id) == "" {
		return "slide " + strconv.Itoa(w.slideNo())
	}
	return "slide " + strconv.Itoa(w.slideNo()) + " (" + w.id + ")"
}

// slideWindows is the cards this document will publish.
//
// ⚠️ It mirrors slidePlans' own end-resolution, including the fallback for a
// scene the parser could not measure, and calls that file's helpers rather than
// copying them — TestSlideWindowsAgreeWithThePlan pins that every window
// contains its planned instant, so a change to the plan cannot quietly move the
// windows out from under these findings.
//
// A still is one window over the whole document: there is one frame and it is
// the whole thing, which is what makes "sound on a photograph" and "sound on a
// still slide" the same rule rather than two.
func slideWindows(kind string, scenes []trendlymodels.DesignScene, durationMs int) []slideWindow {
	if trendlymodels.NormalizeDesignKind(kind) == trendlymodels.DesignKindStill {
		return []slideWindow{{index: 0, startMs: 0, endMs: maxInt(durationMs, 1)}}
	}
	ordered := scenesInTimelineOrder(scenes)
	out := make([]slideWindow, 0, len(ordered))
	for i, s := range ordered {
		end := s.StartMs + s.DurationMs
		if s.DurationMs <= 0 {
			end = nextSceneStart(ordered, i, durationMs)
		}
		out = append(out, slideWindow{
			index:   i,
			id:      s.ID,
			startMs: s.StartMs,
			endMs:   end,
			motion:  trendlymodels.NormalizeSlideKind(s.Slide) == trendlymodels.DesignSlideMotion,
		})
	}
	return out
}

// soundClip reports whether a clip is something only playback delivers.
//
// Captions are in here with the sound, and they belong: a caption track exists
// to follow a voiceover, so on a card nothing plays it is the same waste by a
// different name — and it is the one that looks most like working, since the
// words are visible in the document.
//
// ⚠️ The three sound kinds are safe to read off Kind; a VIDEO kind is not. The
// clip parser maps a `cutout` declaration — which makes a still, on an <img> —
// to ClipVideo, so "footage on a still slide" cannot be told from "a cut-out
// photograph on a still slide" from here. That one is in the prompt instead,
// where being wrong costs nothing; a false finding costs a frontier-model
// repair and a film edited away from what was right.
func soundClip(kind string) bool {
	switch kind {
	case hfproject.ClipVoice, hfproject.ClipMusic, hfproject.ClipSound, hfproject.ClipCaptions:
		return true
	}
	return false
}

// maxNamed is how many element ids or slide labels one finding lists before it
// starts counting instead.
//
// A finding is read by a model that has to act on it, and twelve ids is a list
// it skims. Five plus a count names enough to find the pattern.
const maxNamed = 5

// slideShapeFindings are the things wrong with a carousel or a photograph that
// Hyperframes' own check cannot be wrong about, because it is looking at a film.
//
// Returned as separate strings rather than one paragraph: verdict numbers them
// into the repair turn, and a model fixing a numbered list fixes all of it,
// where a model handed a paragraph fixes the first sentence.
//
// Empty for a film — this whole file is a no-op on the path that already works.
func slideShapeFindings(kind string, scenes []trendlymodels.DesignScene, clips []trendlymodels.DesignClip, durationMs int) []string {
	kind = trendlymodels.NormalizeDesignKind(kind)
	if kind == trendlymodels.DesignKindFilm {
		return nil
	}
	windows := slideWindows(kind, scenes, durationMs)
	var out []string

	if f := countFinding(kind, scenes, windows); f != "" {
		out = append(out, f)
	}

	var crossing, silent []string
	for _, c := range clips {
		if c.Kind == hfproject.ClipScene {
			continue
		}
		span := spanOf(c, windows)
		switch {
		case len(span) != 1:
			crossing = append(crossing, describeSpan(c, span))
		case !span[0].motion && soundClip(c.Kind):
			silent = append(silent, clipName(c)+" on "+span[0].label())
		}
	}
	if len(crossing) > 0 && kind == trendlymodels.DesignKindSlides {
		out = append(out, crossingFinding(crossing))
	}
	if len(silent) > 0 {
		out = append(out, silentFinding(kind, silent))
	}
	return out
}

// countFinding is the wrong number of cards for the kind.
func countFinding(kind string, scenes []trendlymodels.DesignScene, windows []slideWindow) string {
	if kind == trendlymodels.DesignKindStill {
		if len(scenes) <= 1 {
			return ""
		}
		return fmt.Sprintf(
			"This is a PHOTOGRAPH and it has %d scenes (%s). One image is exported — "+
				"the frame near the end of the document — so every scene but the one "+
				"on screen at that instant is written, laid out and then never seen by "+
				"anybody. Put what the photograph says in ONE scene spanning the whole "+
				"document, and delete the rest.",
			len(scenes), namedList(sceneIDs(scenes)))
	}
	switch {
	case len(windows) == 0:
		return "This is a CAROUSEL and it has no slides at all. Each card is a top-level " +
			"<section data-scene=\"…\"> directly under the root; write one per slide, in " +
			"timeline order, none of them overlapping."
	case len(windows) == 1:
		return "This is a CAROUSEL and it has ONE slide. A carousel is refused at publish " +
			"below two cards, so this cannot go out at all. Each card is its own " +
			"top-level <section data-scene=\"…\"> under the root — split what you wrote " +
			"into a slide per point, the first one the hook and the last one the call to " +
			"action."
	case len(windows) > MaxCarouselSlides:
		dropped := make([]string, 0, len(windows)-MaxCarouselSlides)
		for _, w := range windows[MaxCarouselSlides:] {
			dropped = append(dropped, w.label())
		}
		return fmt.Sprintf(
			"This carousel has %d slides and only the first %d are published — Instagram "+
				"takes %d children and drops the rest without saying so, so %s will never "+
				"be seen. Cut it to %d slides by merging what they say into the ones that "+
				"stay, rather than leaving them to be dropped.",
			len(windows), MaxCarouselSlides, MaxCarouselSlides,
			namedList(dropped), MaxCarouselSlides)
	}
	return ""
}

// crossingFinding is one or more things that do not belong to a single card.
func crossingFinding(items []string) string {
	return fmt.Sprintf(
		"%s %s not inside one slide. Every slide is exported as its OWN FILE, so "+
			"anything spanning two of them is cut in half — published as a "+
			"half-finished frame on the card it starts on and another on the card it "+
			"lands on — and anything outside every slide is published nowhere. A score "+
			"or a voiceover across the whole carousel is the common case of this, and "+
			"it is heard by nobody: a carousel plays nothing, and only a motion slide's "+
			"own audio, timed to that slide's window, is ever heard. Give each of these "+
			"the data-start and data-duration of ONE slide, or delete it. Do not write "+
			"transitions between slides — the swipe is the transition.",
		namedList(items), plural(len(items), "is", "are"))
}

// silentFinding is sound on a card that is published as a photograph.
func silentFinding(kind string, items []string) string {
	where := "a still slide"
	if kind == trendlymodels.DesignKindStill {
		where = "a photograph"
	}
	return fmt.Sprintf(
		"%s %s sound on %s, which plays nothing. The file is still written, fetched "+
			"or generated — some of it charged — and then thrown away by the export, "+
			"and a caption track over it shows words for a voiceover nobody hears. "+
			"Remove %s, or, if this card's meaning really depends on being heard, mark "+
			"its scene data-slide=\"motion\" and keep the audio inside that scene's own "+
			"window.",
		namedList(items), plural(len(items), "is", "are"), where,
		plural(len(items), "it", "them"))
}

// spanOf is the cards a clip touches, in order.
//
// Half-open, so a clip ending exactly where the next slide begins belongs to
// the one it started on — which is how a film that tiles its scenes perfectly
// is written, and reading it any other way would make every well-made carousel
// a wall of findings.
func spanOf(c trendlymodels.DesignClip, windows []slideWindow) []slideWindow {
	start := c.StartMs
	end := start + c.DurationMs
	if end <= start {
		// A clip the film gave no length. Treated as the instant it starts, so
		// it lands on the card that is on screen then rather than on none.
		end = start + 1
	}
	var out []slideWindow
	for _, w := range windows {
		if start < w.endMs && end > w.startMs {
			out = append(out, w)
		}
	}
	return out
}

// describeSpan says where a clip actually sits, in the terms a fix needs.
func describeSpan(c trendlymodels.DesignClip, span []slideWindow) string {
	if len(span) == 0 {
		return clipName(c) + ", which is outside every slide"
	}
	labels := make([]string, 0, len(span))
	for _, w := range span {
		labels = append(labels, w.label())
	}
	return clipName(c) + ", which spans " + namedList(labels)
}

// clipName is how a finding refers to an element.
func clipName(c trendlymodels.DesignClip) string {
	id := strings.TrimSpace(c.ElementID)
	kind := strings.TrimSpace(c.Kind)
	if kind == "" {
		kind = "clip"
	}
	if id == "" {
		// ⚠️ An unnamed element is its own gate failure ("<audio> has
		// data-start but no id"), so naming the kind is the most this can do —
		// and saying so points at the id rather than leaving the model hunting.
		return "an unnamed " + kind + " element"
	}
	return "the " + kind + " #" + id
}

func sceneIDs(scenes []trendlymodels.DesignScene) []string {
	out := make([]string, 0, len(scenes))
	for i, s := range scenes {
		if strings.TrimSpace(s.ID) == "" {
			out = append(out, "scene "+strconv.Itoa(i+1))
			continue
		}
		out = append(out, s.ID)
	}
	return out
}

// namedList is "a, b and c", capped at maxNamed with a count for the rest.
func namedList(items []string) string {
	if len(items) == 0 {
		return ""
	}
	rest := 0
	if len(items) > maxNamed {
		rest = len(items) - maxNamed
		items = items[:maxNamed]
	}
	var s string
	switch len(items) {
	case 1:
		s = items[0]
	default:
		s = strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
	}
	if rest > 0 {
		s += fmt.Sprintf(" and %d more", rest)
	}
	return s
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
