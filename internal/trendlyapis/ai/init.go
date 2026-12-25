package ai

import (
	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/middlewares"
)

func RegisterRoutes(engine *gin.Engine) {
	g := engine.Group("/api/ai",
		middlewares.ValidateSessionMiddleware(),
		middlewares.TrendlyMiddleware("managers"),
	)

	// Reads (thread list + message history) come straight from Firestore via the
	// client SDK — Firestore is the source of truth for displayed chat content.
	// The backend only owns writes (create/delete/rename) + the streaming WS.
	g.POST("/conversations", CreateConversation)
	g.DELETE("/conversations/:conversationId", DeleteConversation)
	g.PATCH("/conversations/:conversationId", RenameConversation)
	g.POST("/conversations/:conversationId/message", HTTPMessage)

	// Onboarding seeding — one-shot setup for the /onboarding "what next" branch.
	g.POST("/onboarding/strategy-init", HTTPOnboardingStrategyInit)
	g.POST("/onboarding/calendar-init", HTTPOnboardingCalendarInit)

	g.POST("/quick-edit", HTTPQuickEdit)

	g.POST("/content/caption", HTTPCaption)
	g.POST("/content/hashtags", HTTPHashtags)

	// Scores a script against the virality rubric: five dimensions, one judge
	// call each, rolled up in code. See virality_score.go.
	g.POST("/content/score", HTTPScore)
	g.POST("/content/hooks", HTTPHooks)

	g.GET("/models", ListModels)

	// What the design chat is told about the film and the content it is for,
	// read from the same functions that build the system prompt. The
	// assistant shows it so the user can see the context exists and what is
	// in it; see design_context_view.go for why it is not rebuilt client-side.
	g.GET("/brands/:brandId/designs/:designId/context", HTTPDesignContext)

	// The fetch tools, for a caller that is not our own model loop — the
	// desktop's local agent, which runs on the user's own Claude and has no
	// other way to ask the brand anything. Both membership-checked on the
	// brand in the path; see tools_http.go.
	g.GET("/brands/:brandId/tools", HTTPListTools)
	g.POST("/brands/:brandId/tools/:name", HTTPRunTool)

	// Strategy → calendar conversion lives under its own prefix (documented
	// contract), same manager-session middleware.
	cs := engine.Group("/api/content-strategy",
		middlewares.ValidateSessionMiddleware(),
		middlewares.TrendlyMiddleware("managers"),
	)
	cs.POST("/:strategyId/push-to-calendar", HTTPPushToCalendar)
	cs.POST("/:strategyId/recheck-duration", HTTPRecheckDuration)
}
