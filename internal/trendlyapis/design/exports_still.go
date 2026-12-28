package design

// The export plan, re-exported.
//
// ── Why this file is now five aliases ──────────────────────────────────────
// The plan used to LIVE here, and that put it on the wrong side of a line.
//
// Two places decide what a design costs. This package charges when somebody
// presses Export (handlers.go RenderDesign). The PUBLISH GATE charges when a
// scheduled post discovers its film was never rendered and renders it for them
// (publishing/render_gate.go, through rendering.ResolveFilmTarget). Both must
// price the same design the same way — a carousel billed as a film by one of
// them is the same overcharge whichever door the user came through.
//
// They could not. `rendering` cannot import `design`, because `design` already
// imports `rendering`; so the gate priced every design as a film on its
// duration alone, and a scheduled carousel or photograph was charged for
// encoding it never did. The plan touches nothing but DesignScene, the kind
// and slide normalisers and the export-type constants — all model-level — so
// it belongs in `trendlymodels`, which every caller can already reach.
//
// It moved to internal/models/trendlymodels/design_export_plan.go. These
// aliases stay because the names are referenced from a good many call sites and
// from the TypeScript mirror's own comments (services/render-worker/src/
// exports-plan.ts cites `PlanExports` by name), and a rename across a
// cross-language contract buys nothing.

import "github.com/idivarts/backend-sls/internal/models/trendlymodels"

// PlannedExport is one file a design is going to produce.
// Moved to trendlymodels; see the note above.
type PlannedExport = trendlymodels.PlannedExport

// MaxCarouselSlides is the ten-child Instagram cap.
const MaxCarouselSlides = trendlymodels.MaxCarouselSlides

// PlanExports is the ordered list of files a design will produce.
func PlanExports(kind string, scenes []trendlymodels.DesignScene, durationMs int) []PlannedExport {
	return trendlymodels.PlanExports(kind, scenes, durationMs)
}

// CappedPlan drops the slides past the cap and names them.
func CappedPlan(plan []PlannedExport) (kept []PlannedExport, dropped []string) {
	return trendlymodels.CappedPlan(plan)
}

// ExportBillableMs is the film in a plan that has to be encoded.
func ExportBillableMs(plan []PlannedExport) int {
	return trendlymodels.ExportBillableMs(plan)
}

// ExportVideoItems is how many items in a plan are films rather than frames.
func ExportVideoItems(plan []PlannedExport) int {
	return trendlymodels.ExportVideoItems(plan)
}

// ExportTokenCost is what a plan costs the wallet.
func ExportTokenCost(plan []PlannedExport) int64 {
	return trendlymodels.ExportTokenCost(plan)
}

// UndeliveredBillableMs is the billable film in a plan that never landed.
func UndeliveredBillableMs(plan []PlannedExport, delivered map[int]bool) int {
	return trendlymodels.UndeliveredBillableMs(plan, delivered)
}

// scenesInTimelineOrder and nextSceneStart are the two plan helpers the
// authoring gate shares, kept reachable under their old names so the kind
// briefs read the same as the plan they are checked against.
func scenesInTimelineOrder(scenes []trendlymodels.DesignScene) []trendlymodels.DesignScene {
	return trendlymodels.ScenesInTimelineOrder(scenes)
}

func nextSceneStart(ordered []trendlymodels.DesignScene, i, durationMs int) int {
	return trendlymodels.NextSceneStart(ordered, i, durationMs)
}
