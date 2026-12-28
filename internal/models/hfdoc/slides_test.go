package hfdoc

import (
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/hfproject"
)

// The slide vocabulary exists TWICE — once in the parser (hfproject.SlideStill
// / SlideMotion) and once on the document (trendlymodels.DesignSlideStill /
// DesignSlideMotion) — because hfproject cannot import trendlymodels without
// closing an import cycle. hfdoc is the one package that imports both, so this
// is the only place the two can be held against each other.
//
// ⚠️ A drift here is invisible. The parser would write "motion" and
// NormalizeSlideKind would read anything that is not its own constant as a
// still, so every moving slide in the product would silently export as a
// frozen frame and the only symptom would be a carousel that looks wrong.
func TestSlideKindsMatchTheModel(t *testing.T) {
	if hfproject.SlideStill != trendlymodels.DesignSlideStill {
		t.Fatalf("parser says %q, document says %q", hfproject.SlideStill, trendlymodels.DesignSlideStill)
	}
	if hfproject.SlideMotion != trendlymodels.DesignSlideMotion {
		t.Fatalf("parser says %q, document says %q", hfproject.SlideMotion, trendlymodels.DesignSlideMotion)
	}
	// And the normaliser must actually accept what the parser produces. The
	// check above only pins the strings; this pins the round trip, which is
	// what a reader of a slides design actually does.
	if got := trendlymodels.NormalizeSlideKind(hfproject.SlideMotion); got != trendlymodels.DesignSlideMotion {
		t.Fatalf("NormalizeSlideKind(parser motion) = %q", got)
	}
	if got := trendlymodels.NormalizeSlideKind(hfproject.SlideStill); got != trendlymodels.DesignSlideStill {
		t.Fatalf("NormalizeSlideKind(parser still) = %q", got)
	}
}

// hfdoc.Scenes is a FIELD-BY-FIELD copy, and the package comment is explicit
// that a field added to the parser and not to the copy is parsed, tested and
// then dropped on the way to the document. Slide is the newest such field, and
// dropping it would strand every carousel as ten stills.
func TestScenesCarriesTheSlideKindOntoTheDocument(t *testing.T) {
	p := &hfproject.Project{Scenes: []hfproject.Scene{
		{ID: "slide-1", StartMs: 0, DurationMs: 4000},
		{ID: "slide-2", StartMs: 4000, DurationMs: 4000, Slide: hfproject.SlideMotion},
		{ID: "slide-3", StartMs: 8000, DurationMs: 4000, Slide: hfproject.SlideStill},
	}}
	got := Scenes(p)
	if len(got) != 3 {
		t.Fatalf("copied %d scenes, want 3", len(got))
	}
	for i, want := range []string{"", trendlymodels.DesignSlideMotion, trendlymodels.DesignSlideStill} {
		if got[i].Slide != want {
			t.Fatalf("scene %d carried slide=%q, want %q", i, got[i].Slide, want)
		}
	}
}
