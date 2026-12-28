package hfproject

// How a scene of a SLIDES design exports: as a photograph, or as a short film.
//
// ── Why this is in the parser and not in the worker ─────────────────────────
// The wallet charges a carousel the sum of its MOTION slides' durations, and
// it charges before the work starts (handlers.go RenderDesign deducts, then
// queues). So "which slides are films" has to be answerable from the DOCUMENT,
// minutes before any worker opens the project. A kind computed when the
// renderer parses the HTML is a kind that arrives after the charge — which is
// not a gate, it is an audit.
//
// Hence: parsed here, carried onto Design.Scenes by internal/models/hfdoc, and
// read from the document by everything downstream.
//
// ── Why `data-slide` and not a separate manifest ───────────────────────────
// A slide IS a top-level scene of the one root document (see contract.go on
// why sub-compositions are not an option), so the only place that can say
// whether slide 3 is frozen or moving is slide 3's own element. A manifest
// beside it would be a second list to keep in step with the film, and the
// first edit that added a scene without touching the manifest would publish a
// carousel one slide short.

import "strings"

// Slide kinds. These three strings are the SAME vocabulary as
// trendlymodels.DesignSlideStill / DesignSlideMotion — deliberately duplicated
// rather than imported, because hfproject cannot import trendlymodels (it
// imports mediastore, which imports trendlymodels, so the edge would close a
// cycle — the same reason package hfdoc exists at all).
//
// ⚠️ Change one, change both. internal/models/hfdoc carries this value onto
// the document verbatim and TestSlideKindsMatchTheModel pins that the strings
// agree.
const (
	SlideStill  = "still"
	SlideMotion = "motion"
)

// sceneSlideRe reads data-slide off a scene's opening tag.
//
// Declared here rather than in project.go's attribute table so the whole rule
// — the attribute, its default and its normalisation — reads in one place.
var sceneSlideRe = attrRe(`data-slide`)

// slideKind is how the scene carrying this opening tag exports.
//
// ⚠️ ABSENT MEANS STILL, and that default is the common case by a distance: a
// carousel of photographs should not have to say "still" ten times. An
// unrecognised value is a still too, for the reason every normaliser in this
// codebase falls back rather than refusing — a client ahead of or behind this
// build must not turn somebody's carousel into an error, and a photograph is
// the cheaper of the two wrong answers (it costs nothing to export, where a
// wrongly-motion slide costs a render).
//
// It returns "" for a tag with no data-slide at all, NOT "still". The
// distinction matters one level up: Scene.Slide is meaningless on a film, and
// "every scene of this film is a still slide" is not a fact about a film.
// NormalizeSlideKind (trendlymodels) is what turns "" into "still", and it is
// called where a design is KNOWN to be slides.
func slideKind(tag string) string {
	v := strings.ToLower(strings.TrimSpace(first(sceneSlideRe, tag)))
	switch v {
	case SlideMotion:
		return SlideMotion
	case "":
		return ""
	default:
		return SlideStill
	}
}
