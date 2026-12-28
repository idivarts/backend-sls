package design

// The scene fixture the kind briefs and the charge tests share.
//
// It used to live in exports_still_test.go, beside the plan itself. The plan
// moved to trendlymodels (see exports_still.go for why) and took its own tests
// with it; this stays because the tests LEFT here — the authoring kind briefs
// and the charge — are about a design in this package's terms and still need a
// scene to talk about.

import "github.com/idivarts/backend-sls/internal/models/trendlymodels"

func planScene(id string, startMs, durMs int, slide string) trendlymodels.DesignScene {
	return trendlymodels.DesignScene{
		ID:         id,
		StartMs:    startMs,
		DurationMs: durMs,
		Slide:      slide,
	}
}
