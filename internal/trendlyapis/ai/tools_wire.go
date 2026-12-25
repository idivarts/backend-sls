package ai

import (
	"context"

	"github.com/idivarts/backend-sls/internal/trendlyapis/ai/tools"
)

/*
 * One thing the tool registry cannot reach on its own.
 *
 * get_design_brief answers with designFilmFacts, which lives here — and
 * this package imports `tools`, so `tools` importing this one back would be
 * a cycle. The registry exposes a function variable instead and this fills
 * it in, which keeps the tool listed with all the others rather than hidden
 * behind a second registration mechanism.
 *
 * init rather than an explicit call from a lambda's main: there are four
 * lambdas that attach these tools and a fifth would forget.
 */
func init() {
	tools.DesignBrief = func(_ context.Context, brandID, designID string) (string, error) {
		return designFilmFacts(brandID, designID), nil
	}
}
