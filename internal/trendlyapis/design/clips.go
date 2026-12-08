package design

// Carrying a project's timeline onto the design document.
//
// One converter, used by every path that writes a project — authoring, the
// inspector, a scoped AI edit, a structural change, media placement. The
// alternative was the same loop copied five times, and the copy that
// drifted would be the one that left the timeline describing a film that
// is no longer there.
//
// ⚠️ The loop itself now lives in internal/models/hfdoc, because "one
// converter" was only true inside this package: internal/trendlyapis/ai kept
// a second copy for the revision-restore path, and when Phase 21e added the
// mixing fields to the parser, both copies went on writing the old nine and
// dropped them. These two are thin aliases so every caller in this package
// keeps its name and there is one loop left in the codebase.

import (
	"github.com/idivarts/backend-sls/internal/models/hfdoc"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/hfproject"
)

// scenesOf is the film's spine, for the layer tree and the scene panel.
func scenesOf(p *hfproject.Project) []trendlymodels.DesignScene { return hfdoc.Scenes(p) }

// clipsOf is everything on the timeline, on its row.
func clipsOf(p *hfproject.Project) []trendlymodels.DesignClip { return hfdoc.Clips(p) }
