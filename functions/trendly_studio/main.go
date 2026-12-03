package main

import (
	"github.com/idivarts/backend-sls/internal/trendlyapis/canva"
	"github.com/idivarts/backend-sls/internal/trendlyapis/design"
	"github.com/idivarts/backend-sls/internal/trendlyapis/media"
	apihandler "github.com/idivarts/backend-sls/pkg/api_handler"
)

// trendly_studio hosts Design Studio and the integrations it leans on:
// designs (/api/design/*), ElevenLabs audio (/api/media/*) and the Canva
// Connect deep-edit bridge (/api/integrations/canva/*).
//
// ⚠️ THE FUNCTION KEEPS ITS NAME. It used to host /api/studio too — the
// content-scoped v2 studio, now retired — and the handler directory, the
// serverless key `trendly_studio_apis` and this path all still say "studio".
// Renaming any of them would make CloudFormation delete the function and
// create a new one, which means a new API Gateway integration for three live
// route trees, to fix a word.
func main() {
	design.RegisterRoutes(apihandler.GinEngine)
	media.RegisterRoutes(apihandler.GinEngine)
	canva.RegisterRoutes(apihandler.GinEngine)
	apihandler.StartLambda()
}
