package main

import (
	"github.com/idivarts/backend-sls/internal/middlewares"
	"github.com/idivarts/backend-sls/internal/trendlyapis"
	"github.com/idivarts/backend-sls/internal/trendlyapis/admin"
	"github.com/idivarts/backend-sls/internal/trendlyapis/analytics"
	"github.com/idivarts/backend-sls/internal/trendlyapis/assets"
	"github.com/idivarts/backend-sls/internal/trendlyapis/contents"
	"github.com/idivarts/backend-sls/internal/trendlyapis/inbox"
	"github.com/idivarts/backend-sls/internal/trendlyapis/publishing"
	"github.com/idivarts/backend-sls/internal/trendlyapis/sharing"
	"github.com/idivarts/backend-sls/internal/trendlyapis/social_connect"
	"github.com/idivarts/backend-sls/internal/trendlyapis/studio"
	"github.com/idivarts/backend-sls/internal/trendlyapis/studio_oauth"
	apihandler "github.com/idivarts/backend-sls/pkg/api_handler"
)

func main() {
	handleManagerAPIs()
	handleUserAPIs()

	commonV1 := apihandler.GinEngine.Group("/api/v2", middlewares.ValidateSessionMiddleware(), middlewares.TrendlyMiddleware("common"))

	commonV1.POST("/chat/auth", trendlyapis.ChatAuth)
	commonV1.POST("/chat/connect", trendlyapis.ChatConnect)

	commonV1.DELETE("/users/deactivate", trendlyapis.DeativateUser)
	commonV1.DELETE("/users/delete", trendlyapis.DeleteUser)

	// Outside every group above on purpose: the ticket IS the credential here,
	// so a session middleware would reject the one caller this route is for.
	apihandler.GinEngine.POST("/api/v2/web-session/redeem", studio_oauth.RedeemWebSession)

	apihandler.StartLambda()
}
func handleManagerAPIs() {
	managerApisV1 := apihandler.GinEngine.Group("/api/v2", middlewares.ValidateSessionMiddleware(), middlewares.TrendlyMiddleware("managers"))
	// Which brands this manager can work in. The brand app reads this from
	// Firestore directly; the desktop app has no Firebase client, so it needs
	// the same answer over HTTP.
	managerApisV1.GET("/managers/me/brands", trendlyapis.ListMyBrands)
	managerApisV1.POST("/managers/me/web-session", studio_oauth.WebSession)
	// Hand-off tickets: the desktop asks for one, and the brand-app page it
	// embeds redeems it for the session. Minting needs the manager's session;
	// redeeming cannot have one, because a page with no session is the case it
	// exists to solve — see internal/trendlyapis/studio_oauth/web_session_ticket.go.
	managerApisV1.POST("/managers/me/web-session/ticket", studio_oauth.WebSessionTicket)

	// ── The HeyGen gateway for Trendly Studio ─────────────────────────────
	// The desktop runs the Hyperframes CLI, whose `media-use` calls HeyGen
	// directly. Rather than ship the HeyGen key to a laptop, the app points
	// the CLI's HEYGEN_API_BASE here and gives it a Trendly session token;
	// this forwards each call with the real key and meters it against the
	// brand's org. See internal/trendlyapis/studio/heygen_gateway.go.
	//
	// KeyAsBearer runs on the group BEFORE the session middleware because the
	// CLI authenticates with x-api-key and the middleware reads Authorization.
	// Under /api/v2 because that is the only path API Gateway maps to this
	// function ("ANY /api/v2/{proxy+}" in serverless.trendly.yml). A route
	// outside it is not a 404 you notice — API Gateway answers 403 "Missing
	// Authentication Token", identical to a path that was never deployed.
	heygenGW := apihandler.GinEngine.Group(studio.GatewayPrefix,
		studio.KeyAsBearer(), middlewares.ValidateSessionMiddleware(), middlewares.TrendlyMiddleware("managers"))
	heygenGW.Any("/:brandId/*path", studio.HeyGenProxy)

	managerApisV1.POST("/brands/members", trendlyapis.CreateBrandMember)
	managerApisV1.POST("/brands/create", trendlyapis.CreateBrand)

	// ── Organizations (top-level tenant above Brand) ──────────────────────────
	// Reads (list my orgs + org detail) go straight to Firestore from the app —
	// see contexts/organization-context.provider.tsx. Mutations stay here
	// because they need transactions and plan-cap / active-contract guards.
	managerApisV1.POST("/organizations", trendlyapis.CreateOrganization)
	managerApisV1.POST("/organizations/:id/brands", trendlyapis.AddBrandToOrganization)
	managerApisV1.DELETE("/organizations/:id", trendlyapis.DeleteOrganization)
	// Remove a member from the org entirely (strips them from every brand in it).
	managerApisV1.DELETE("/organizations/:id/members/:managerId", trendlyapis.RemoveOrganizationMember)
	// Move a brand into an organization the caller owns (cap-enforced).
	managerApisV1.POST("/organizations/:id/brands/:brandId/transfer", trendlyapis.TransferBrand)
	// Soft-delete a brand (blocked while it has active contracts).
	managerApisV1.DELETE("/brands/:brandId", trendlyapis.DeleteBrand)
	// Self-service switch to the free plan — the paywall/billing screen's
	// always-available fallback when a subscription is stuck/unwanted/lapsed.
	managerApisV1.POST("/organizations/:id/downgrade-to-free", trendlyapis.DowngradeOrgToFree)
	// Dismiss the "someone else already owns this subscription" popup.
	managerApisV1.POST("/organizations/:id/iap/dismiss-restore-conflict", trendlyapis.DismissIapRestoreConflict)

	// ── Admin / internal ops (Brand CRM) ──────────────────────────────────────
	// Cross-tenant product-usage metrics. Each handler gates on Manager.IsAdmin
	// itself — the Firestore rules cannot protect these reads.
	managerApisV1.GET("/admin/brands/usage", admin.ListBrandUsage)
	managerApisV1.GET("/admin/brands/:brandId/usage", admin.GetBrandUsage)

	// ── Account (self-service account deletion — App Store / Play requirement) ──
	// Blocked while the manager still solely owns an org with active brands or a
	// paid subscription (block-&-instruct).
	managerApisV1.DELETE("/managers/delete", trendlyapis.DeleteManager)

	// ── Brand member management (team assignment) ─────────────────────────────
	// Reads (list members) are served directly from Firestore by the apps.
	managerApisV1.PATCH("/brands/:brandId/members/:managerId", trendlyapis.UpdateBrandMember)
	managerApisV1.DELETE("/brands/:brandId/members/:managerId", trendlyapis.RemoveBrandMember)

	// ── Teams (brands/{brandId}/teams) ────────────────────────────────────────
	// Reads (list teams) are served directly from Firestore by the apps.
	managerApisV1.POST("/brands/:brandId/teams", trendlyapis.CreateTeam)
	managerApisV1.PATCH("/brands/:brandId/teams/:teamId", trendlyapis.UpdateTeam)
	managerApisV1.DELETE("/brands/:brandId/teams/:teamId", trendlyapis.DeleteTeam)

	// ── Brand social accounts (brands/{brandId}/socialAccounts) ───────────────
	managerApisV1.GET("/brands/:brandId/socials", social_connect.ListBrandSocials)
	managerApisV1.DELETE("/brands/:brandId/socials/:id", social_connect.DeleteBrandSocial)

	// ── Content publishing + scheduling (brands/{brandId}/contents) ───────────
	managerApisV1.POST("/brands/:brandId/contents/:contentId/publish", publishing.PublishNow)
	managerApisV1.POST("/brands/:brandId/contents/:contentId/publish/retry", publishing.RetryPublish)
	managerApisV1.POST("/brands/:brandId/contents/:contentId/schedule", publishing.SchedulePublish)
	managerApisV1.DELETE("/brands/:brandId/contents/:contentId/schedule", publishing.CancelSchedule)

	// Deleting a post. Server-side because the client could not do it
	// correctly: firestore.rules denies client writes to `designs`, so a
	// browser delete could never unlink them, and a Firestore document delete
	// leaves its subcollections behind. ?linkedDesign=keep (default) unlinks
	// the design, ?linkedDesign=delete takes it too.
	managerApisV1.DELETE("/brands/:brandId/contents/:contentId", contents.DeleteContent)

	// ── Server-side design rendering (brands/{brandId}/contents) ──────────────
	// Queues a render of the content's current design revision and returns 202;
	// the app watches renderStatus on the revision it already subscribes to.

	// The brand's media library. One endpoint for every surface that offers the
	// user something to pick, so they cannot disagree about what exists.
	managerApisV1.GET("/brands/:brandId/assets", assets.ListAssets)
	managerApisV1.POST("/brands/:brandId/assets", assets.RecordAsset)
	managerApisV1.DELETE("/brands/:brandId/assets/:assetId", assets.DeleteAsset)

	// The media collection. /assets is the brand's history (stored rows plus a
	// derived view of old attachments); /media is what can be placed in a
	// scene right now, plus the lifecycle calls a real collection needs.
	managerApisV1.GET("/brands/:brandId/media", assets.ListMedia)
	managerApisV1.GET("/brands/:brandId/media/usage", assets.MediaUsage)
	managerApisV1.POST("/brands/:brandId/media/:mediaId/confirm", assets.ConfirmMedia)
	managerApisV1.POST("/brands/:brandId/media/:mediaId/archive", assets.ArchiveMedia)
	managerApisV1.POST("/brands/:brandId/media/:mediaId/frame", assets.ExtractFrame)

	// Generated video. Returns 202 with a job id — a clip takes minutes, so
	// the strip shows it queued and a webhook or the polling cron resolves it.

	// ── Public sharing (Branch deep links for a share token) ──────────────────
	// The token + `enabled` toggle are owned by the app (it writes shareLinks/
	// {token} directly); only the Branch link is minted here, because it needs the
	// Branch key/secret. Idempotent — the minted link is cached on the doc.
	managerApisV1.POST("/brands/:brandId/share-links/:token/deep-link", sharing.CreateShareDeepLink)

	// ── Analytics / Reporting (unified Meta insights) ─────────────────────────
	managerApisV1.GET("/brands/:brandId/analytics/overview", analytics.GetBrandAnalyticsOverview)
	managerApisV1.GET("/brands/:brandId/analytics/accounts/:id", analytics.GetBrandAccountAnalytics)
	// Unit-level: recompute a single page's insights (async → Firestore).
	managerApisV1.POST("/brands/:brandId/analytics/accounts/:id/resync", analytics.ResyncBrandAccountAnalytics)
	// Per-post basic analytics for a single published media (Content details page).
	managerApisV1.GET("/brands/:brandId/analytics/media/:mediaId", analytics.GetPostAnalytics)

	// ── Inbox (omni-channel DMs + comments across connected Meta accounts) ────
	managerApisV1.GET("/brands/:brandId/inbox", inbox.GetInbox)
	managerApisV1.POST("/brands/:brandId/inbox/sync", inbox.SyncInbox)
	managerApisV1.POST("/brands/:brandId/inbox/resync", inbox.ResyncInbox)
	managerApisV1.POST("/brands/:brandId/inbox/conversations/:id/reply", inbox.ReplyToConversation)
	managerApisV1.POST("/brands/:brandId/inbox/conversations/:id/hide", inbox.HideComment)
	managerApisV1.DELETE("/brands/:brandId/inbox/conversations/:id", inbox.DeleteConversation)
	managerApisV1.POST("/brands/:brandId/inbox/conversations/:id/read", inbox.ReadConversation)
	// Unit-level resyncs (refresh one stale item — expired avatar/attachment, etc.).
	managerApisV1.POST("/brands/:brandId/inbox/conversations/:id/resync-profile", inbox.ResyncConversationProfile)
	managerApisV1.POST("/brands/:brandId/inbox/conversations/:id/resync", inbox.ResyncConversationThread)
	managerApisV1.POST("/brands/:brandId/inbox/conversations/:id/messages/:msgId/resync", inbox.ResyncConversationMessage)

	// Media tab — browse published posts/reels and their comments (on-demand
	// Graph reads). Comment actions are keyed by comment id (no stored conv).
	managerApisV1.GET("/brands/:brandId/inbox/media", inbox.GetMediaList)
	managerApisV1.POST("/brands/:brandId/inbox/media/:mediaId/resync", inbox.ResyncMedia)
	managerApisV1.GET("/brands/:brandId/inbox/media/:mediaId/comments", inbox.GetMediaComments)
	managerApisV1.POST("/brands/:brandId/inbox/comments/:commentId/reply", inbox.ReplyToMediaCommentHandler)
	managerApisV1.POST("/brands/:brandId/inbox/comments/:commentId/hide", inbox.HideMediaCommentHandler)
	managerApisV1.DELETE("/brands/:brandId/inbox/comments/:commentId", inbox.DeleteMediaCommentHandler)
}

func handleUserAPIs() {
	userApisV1 := apihandler.GinEngine.Group("/api/v2", middlewares.ValidateSessionMiddleware(), middlewares.TrendlyMiddleware("users"))

	// Legacy social connect (pre-connect-portal flow — kept for backward compat)
	userApisV1.POST("/socials/facebook", trendlyapis.FacebookLogin)
	userApisV1.POST("/socials/instagram", trendlyapis.ConnectInstagram)
	userApisV1.POST("/socials/instagram/manual", trendlyapis.ConnectInstagramManual)

	// Calculate Insights
	userApisV1.POST("/socials/insights", trendlyapis.FetchInsights)

	// Get Social Medias
	userApisV1.GET("/socials/medias", trendlyapis.FetchMedias)

	// ── Social V2 (connect-portal OAuth flow) ─────────────────────────────────
	userApisV1.GET("/socials/v2", social_connect.ListSocials)
	userApisV1.DELETE("/socials/v2/:id", social_connect.DeleteSocial)
}
