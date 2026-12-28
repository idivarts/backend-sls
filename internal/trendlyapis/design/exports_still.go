package design

// What a design will export, decided from the DOCUMENT alone.
//
// ── Why a plan exists at all ────────────────────────────────────────────────
// A design used to export one MP4, so "what will this produce" was not a
// question anybody had to ask: it produced a film, the film cost the film's
// duration, and the renderer could be handed the project and left to it.
//
// Three kinds broke all three of those. A still exports one PNG — a browser
// screenshot with no encode. A carousel exports one artifact per top-level
// scene, some photographs and some short films, in a deliberate order. So
// before anything is queued, three parties need the same answer:
//
//	the WALLET      what this costs, which is the sum of the MOTION slides'
//	                durations and nothing else — and it is charged BEFORE the
//	                work starts (handlers.go RenderDesign deducts, then
//	                queues), so a cost that can only be computed once the
//	                renderer has opened the project is not a gate.
//	the RENDERER    which CLI call to make per artifact: `snapshot --at` for a
//	                still, `render --start/--end` for a motion slide.
//	the UPLOAD      how many files are coming, which is the only thing that
//	                can decide when a multi-file export is COMPLETE. A
//	                per-file callback cannot know.
//
// ── Why it is pure ─────────────────────────────────────────────────────────
// Every rule below fails silently. A plan in the wrong order publishes a
// carousel in the wrong order, which is invisible until somebody looks at the
// post. A plan that reads a motion slide as a still publishes a frozen frame.
// A plan that reads a still as motion charges for a render nobody asked for.
// None of those raises anything anywhere, so they are tested here instead.
//
// ⚠️ THE RENDER WORKER CARRIES A SECOND COPY OF THIS, in TypeScript, at
// services/render-worker/src/exports-plan.ts — the worker is Node and cannot
// call Go, the same exception firestore.ts already is. The two are held
// against each other by a shared table of cases; see that file's header.

import (
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

// PlannedExport is one file a design is going to produce.
//
// It deliberately mirrors the shape of DesignExport without being one: an
// export is a file that EXISTS, with a URL and a size, and a plan is a file
// that does not yet. Conflating them is how an empty URL reaches the
// attachments array.
type PlannedExport struct {
	// Index is the publish order within the cut, 0-based. For a carousel it
	// is the slide number.
	Index int `json:"index"`

	// Type is trendlymodels.DesignExportImage or DesignExportVideo.
	Type string `json:"type"`

	// SceneID is the scene this file comes out of, on a slides design. Empty
	// on a film or a still, which are the whole document rather than a scene
	// of it.
	SceneID string `json:"sceneId,omitempty"`

	// StartMs and EndMs are the time range on the ROOT timeline.
	//
	// For an image they are equal: the single instant to snapshot. For a
	// video they bound `render --start/--end`.
	StartMs int `json:"startMs"`
	EndMs   int `json:"endMs"`
}

// DurationMs is how much film this item covers. Zero for an image.
func (p PlannedExport) DurationMs() int {
	if p.Type == trendlymodels.DesignExportImage {
		return 0
	}
	if p.EndMs <= p.StartMs {
		return 0
	}
	return p.EndMs - p.StartMs
}

// snapshotSettleMs is how far BEFORE a scene's end a still is captured.
//
// ⚠️ The end of the scene, not its middle — a mid-scene snapshot catches text
// mid-flight, which is the one thing a photograph must never show. But not the
// exact end either: the last instant of a scene is the instant its exit
// animation has finished, and on a scene whose elements animate out that is a
// blank frame. A few frames earlier is after everything has settled and before
// anything has left.
//
// 50ms is between one and two frames at 24–30fps, so it cannot land on the
// previous scene even for a slide of the minimum sensible length.
const snapshotSettleMs = 50

// PlanExports is the ordered list of files a design will produce.
//
// ⚠️ ORDER IS PUBLISH ORDER and Index is assigned here, not by whoever
// finishes first: slide 4 of 6 can be retried after slide 5 has landed, so the
// list a renderer completes in is not the list a carousel publishes in.
//
// The kind is normalised, so a design predating the field — or one from a
// client ahead of this build — plans as a film, which is what it has always
// been.
func PlanExports(kind string, scenes []trendlymodels.DesignScene, durationMs int) []PlannedExport {
	switch trendlymodels.NormalizeDesignKind(kind) {
	case trendlymodels.DesignKindStill:
		return []PlannedExport{stillPlan(durationMs)}
	case trendlymodels.DesignKindSlides:
		return slidePlans(scenes, durationMs)
	default:
		// A film: one video, the whole timeline. Expressed as a plan rather
		// than special-cased by every caller, so the single-film path and the
		// carousel path are the same loop with a different list.
		return []PlannedExport{{
			Index:   0,
			Type:    trendlymodels.DesignExportVideo,
			StartMs: 0,
			EndMs:   durationMs,
		}}
	}
}

// stillPlan is the one instant a photograph is taken at.
//
// A still is one composition frozen, so "the end of the scene" and "the end of
// the film" are the same moment — there is only the one scene. Reading the
// scene list instead would make a still of a project whose scenes were never
// parsed snapshot at 0, which is the frame before anything has appeared.
func stillPlan(durationMs int) PlannedExport {
	at := settledInstant(0, durationMs)
	return PlannedExport{
		Index:   0,
		Type:    trendlymodels.DesignExportImage,
		StartMs: at,
		EndMs:   at,
	}
}

// slidePlans is one item per top-level scene, in timeline order.
//
// ⚠️ SORTED BY START TIME, not taken as given. Scenes arrive from the document
// in whatever order the parser wrote them — which is already sorted today, but
// the carousel's order is the thing a user sees and it must not depend on that
// staying true.
//
// A design with NO scenes falls back to the still plan rather than to an empty
// list. An empty plan means "this design exports nothing", which would leave
// the render reporting success with no files; a carousel whose scenes were
// never parsed is at worst a one-slide carousel, which fails visibly at the
// publish gate instead.
func slidePlans(scenes []trendlymodels.DesignScene, durationMs int) []PlannedExport {
	ordered := scenesInTimelineOrder(scenes)
	if len(ordered) == 0 {
		return []PlannedExport{stillPlan(durationMs)}
	}

	out := make([]PlannedExport, 0, len(ordered))
	for i, s := range ordered {
		end := s.StartMs + s.DurationMs
		if s.DurationMs <= 0 {
			// A scene the parser could not measure. Treated as reaching the
			// next scene's start, or the end of the film for the last one, so
			// a motion slide still renders SOMETHING rather than a zero-length
			// file the encoder refuses.
			end = nextSceneStart(ordered, i, durationMs)
		}
		if trendlymodels.NormalizeSlideKind(s.Slide) == trendlymodels.DesignSlideMotion {
			out = append(out, PlannedExport{
				Index:   i,
				Type:    trendlymodels.DesignExportVideo,
				SceneID: s.ID,
				StartMs: s.StartMs,
				EndMs:   end,
			})
			continue
		}
		at := settledInstant(s.StartMs, end)
		out = append(out, PlannedExport{
			Index:   i,
			Type:    trendlymodels.DesignExportImage,
			SceneID: s.ID,
			StartMs: at,
			EndMs:   at,
		})
	}
	return out
}

// settledInstant is the moment inside [startMs, endMs] a photograph is taken.
//
// Clamped into the interval from both ends: a scene shorter than the settle
// window would otherwise be snapshotted BEFORE it starts, which captures the
// previous slide.
func settledInstant(startMs, endMs int) int {
	if endMs <= 0 {
		// A design whose length nobody measured. Zero is the first frame,
		// which is the only instant certain to be inside the timeline.
		return 0
	}
	at := endMs - snapshotSettleMs
	if at < startMs {
		at = startMs
	}
	if at < 0 {
		at = 0
	}
	return at
}

// nextSceneStart is where an unmeasured scene is taken to end.
func nextSceneStart(ordered []trendlymodels.DesignScene, i, durationMs int) int {
	if i+1 < len(ordered) && ordered[i+1].StartMs > ordered[i].StartMs {
		return ordered[i+1].StartMs
	}
	if durationMs > ordered[i].StartMs {
		return durationMs
	}
	return ordered[i].StartMs
}

// scenesInTimelineOrder sorts a COPY by start time.
//
// A copy because the caller is holding a decoded document it may still read,
// and an insertion sort because the slices are at most ten long and very
// nearly sorted already — the same choice sortExportsByIndex makes, for the
// same reason.
func scenesInTimelineOrder(scenes []trendlymodels.DesignScene) []trendlymodels.DesignScene {
	out := make([]trendlymodels.DesignScene, len(scenes))
	copy(out, scenes)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].StartMs < out[j-1].StartMs; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// ExportBillableMs is how much FILM a plan contains: the sum of its video
// items' durations.
//
// ⚠️ A still contributes nothing, and that is the decision rather than an
// omission. A photograph is a browser screenshot with no encode — the same
// capture the free preview already makes six of — so charging a render's price
// for one would be charging for the cheapest thing the renderer does. A
// carousel's price is therefore the sum of its motion slides, which is exactly
// the film it actually encodes.
//
// Wired into RenderDesign's charge through ExportTokenCost below.
func ExportBillableMs(plan []PlannedExport) int {
	total := 0
	for _, p := range plan {
		total += p.DurationMs()
	}
	return total
}

// ExportVideoItems is how many of a plan's items are encoded films.
//
// Reported separately from the billable total because zero milliseconds has
// two meanings — nothing to encode, versus film of unknown length — and
// trendlymodels.DesignExportTokenCost must price them differently. See its
// comment; collapsing the two gives every unmeasured film away or charges for
// every photograph, and both failures are silent.
func ExportVideoItems(plan []PlannedExport) int {
	n := 0
	for _, p := range plan {
		if p.Type == trendlymodels.DesignExportVideo {
			n++
		}
	}
	return n
}

// ExportTokenCost is what this plan will cost the wallet.
//
// ⚠️ THIS IS THE CHARGE, and the point is that it is answerable HERE — from
// the document, before anything is queued. A cost that could only be worked
// out once the renderer had opened the project would not be a gate: the money
// is deducted before the work starts, because a wallet consulted afterwards
// can be raced and overdrawn.
//
//	a still                nothing. It is a browser screenshot.
//	a carousel of stills   nothing, by the same arithmetic.
//	a mixed carousel       the sum of its motion slides' durations.
//	a film                 its duration — byte-identical to what it has always
//	                       been, because PlanExports gives a film one video
//	                       item spanning the whole timeline.
func ExportTokenCost(plan []PlannedExport) int64 {
	return trendlymodels.DesignExportTokenCost(ExportBillableMs(plan), ExportVideoItems(plan))
}

// UndeliveredBillableMs is how much of a plan's film did not arrive.
//
// `delivered` holds the plan indices that produced a file. Everything else is
// missing, and the MOTION among it is what the user is owed back: a still that
// failed was charged nothing and so refunds nothing, which is the settled
// decision read from the other end.
//
// ⚠️ Driven by the PLAN, never by the durations a client reported with its
// uploads. Those are echoed back by whoever is handing the files in, and a
// client claiming zero on every delivered slide would collect a full refund and
// keep the files. The plan is ours.
func UndeliveredBillableMs(plan []PlannedExport, delivered map[int]bool) int {
	total := 0
	for _, p := range plan {
		if delivered[p.Index] {
			continue
		}
		total += p.DurationMs()
	}
	return total
}

// MaxCarouselSlides is the most slides one carousel may hold.
//
// Instagram's own limit, and the reason it is Instagram's: every other surface
// that takes a carousel takes more (LinkedIn 20), so the binding constraint is
// always IG, and a design that exports eleven slides can only ever publish ten
// of them — silently, since the API takes the first ten children and says
// nothing. Enforced where the export is PLANNED so the eleventh slide is never
// rendered and never charged, rather than discovered at publish.
const MaxCarouselSlides = 10

// CappedPlan is the plan with anything past MaxCarouselSlides removed, and the
// ids of what was dropped.
//
// Returns the dropped scene ids rather than a count so the caller can name
// them: "slides 11 and 12 will not be exported" is actionable where "2 slides
// dropped" sends somebody counting.
func CappedPlan(plan []PlannedExport) (kept []PlannedExport, dropped []string) {
	if len(plan) <= MaxCarouselSlides {
		return plan, nil
	}
	for _, p := range plan[MaxCarouselSlides:] {
		id := p.SceneID
		if id == "" {
			id = "slide " + itoa(p.Index+1)
		}
		dropped = append(dropped, id)
	}
	return plan[:MaxCarouselSlides], dropped
}

// itoa avoids pulling strconv in for one call site.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
