// Package hfdoc carries a parsed Hyperframes project onto the design
// document.
//
// ── Why this is its own package ─────────────────────────────────────────────
// The conversion wants to live on trendlymodels, next to the structs it
// fills. It cannot: hfproject imports mediastore, and mediastore imports
// trendlymodels, so a trendlymodels that imported hfproject would close an
// import cycle. It also cannot live in either caller, because the point is
// that both callers share it. So: a leaf package that imports both sides and
// that nothing else imports.
//
// ⚠️ It exists because there were TWO hand-written copies of this loop — one
// in internal/trendlyapis/design and one in internal/trendlyapis/ai — and
// Phase 21e added six fields to the parser, to its tests and to the frontend
// type while both copies went on writing the old nine. The parser was right,
// the tests passed, the authored film carried a correct ducking envelope, and
// the timeline still showed nothing: every new field was dropped in the gap
// between the two structs. The unit tests could not see it, because what was
// wrong was not in either struct but in the copy between them.
//
// Both functions are FIELD-BY-FIELD on purpose — the two structs are
// deliberately separate types, since one is a parse result and the other is a
// stored document — so adding a field to hfproject.Clip and not to Clips here
// still silently drops it. One function at least cannot disagree with itself.
package hfdoc

import (
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/hfproject"
)

// Scenes is the film's spine, for the layer tree and the scene panel.
func Scenes(p *hfproject.Project) []trendlymodels.DesignScene {
	out := make([]trendlymodels.DesignScene, 0, len(p.Scenes))
	for _, s := range p.Scenes {
		out = append(out, trendlymodels.DesignScene{
			ID:         s.ID,
			Src:        s.Src,
			StartMs:    s.StartMs,
			DurationMs: s.DurationMs,
			TrackIndex: s.TrackIndex,
			TrackKind:  s.TrackKind,
			// How this scene exports on a carousel. Carried verbatim,
			// including the empty string: "" means the film did not say, and
			// only a SLIDES design turns that into "still" (see
			// trendlymodels.NormalizeSlideKind). Defaulting it here would
			// write "every scene of this film is a still slide" onto every
			// film in the collection.
			Slide: s.Slide,
		})
	}
	return out
}

// Clips is everything on the timeline, on its row, with its mixing.
func Clips(p *hfproject.Project) []trendlymodels.DesignClip {
	out := make([]trendlymodels.DesignClip, 0, len(p.Clips))
	for _, c := range p.Clips {
		dc := trendlymodels.DesignClip{
			ElementID:  c.ElementID,
			Kind:       c.Kind,
			TrackIndex: c.TrackIndex,
			Authored:   c.Authored,
			StartMs:    c.StartMs,
			DurationMs: c.DurationMs,
			Label:      c.Label,
			Src:        c.Src,
			Pending:    c.Pending,
			// The mixing contract, added in 21e.
			MediaStartMs:   c.MediaStartMs,
			Volume:         c.Volume,
			FadeInMs:       c.FadeInMs,
			FadeOutMs:      c.FadeOutMs,
			CompositionSrc: c.CompositionSrc,
		}
		// Copied point by point rather than by assigning the slice: the
		// parser's lane and the document's are different types, and
		// sharing the backing array between a parse result and a document
		// about to be written is a way to have one mutate the other.
		for _, pt := range c.VolumeLane {
			dc.VolumeLane = append(dc.VolumeLane, trendlymodels.DesignVolumePoint{Ms: pt.Ms, Value: pt.Value})
		}
		out = append(out, dc)
	}
	return out
}
