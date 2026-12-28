package design

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/middlewares"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/internal/studiojobs"
	"github.com/idivarts/backend-sls/internal/trendlyapis/ai"
	"github.com/idivarts/backend-sls/internal/trendlyapis/rendering"
	"github.com/idivarts/backend-sls/pkg/mysentry"
	"github.com/idivarts/backend-sls/pkg/openrouter"
)

// guard checks the caller may work on this brand's designs and returns the
// ids. Authoring a design is an edit of the brand's content, so the calendar
// EDITOR privilege is the bar for writes and VIEW for reads — the same bar
// the studio package uses, because it is the same act.
func guard(c *gin.Context, editor bool) (brandID, designID string, ok bool) {
	brandID = c.Param("brandId")
	priv := trendlymodels.PrivCalendarView
	if editor {
		priv = trendlymodels.PrivCalendarEditor
	}
	if _, allowed := middlewares.RequireFeaturePrivilege(c, brandID,
		trendlymodels.FeatureContentCalendar, priv); !allowed {
		return "", "", false
	}
	return brandID, c.Param("designId"), true
}

type createDesignRequest struct {
	Name string `json:"name"`
	// ContentID is OPTIONAL. Empty means a standalone design, which is the
	// normal case when Design Studio is opened from the drawer rather than
	// from a post. "Design with AI" on a content sets it.
	ContentID string `json:"contentId"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	FPS       int    `json:"fps"`
	// Kind is OPTIONAL and is "film", "still" or "slides". Absent means a
	// film — see designKindForCreate on why it is not stored as one.
	//
	// It arrives beside the canvas because the two answers have to agree: a
	// carousel laid out on a reel's canvas is a carousel Instagram will crop.
	// The web derives both from the content type in one place
	// (designKindForContentType / canonicalSize in media-spec.ts).
	Kind string `json:"kind"`
}

// designKindForCreate decides what Kind a create request should store, and
// whether the caller asked for something that exists.
//
// Two rules that look contradictory and are not:
//
//   - a caller that NAMES a kind and gets it wrong is refused, which is what
//     IsValidDesignKind is for — a typo that silently became a film would show
//     up as a carousel exporting one MP4, nowhere near the request that caused
//     it;
//   - a caller that names NOTHING stores nothing, not "film". The empty string
//     already reads as film everywhere (NormalizeDesignKind), which is the
//     whole reason the designs predating this field needed no backfill;
//     writing "film" here would split one meaning across two stored values and
//     make `kind == ""` mean "old" instead of "film".
func designKindForCreate(asked string) (kind string, ok bool) {
	if asked == "" {
		return "", true
	}
	if !trendlymodels.IsValidDesignKind(asked) {
		return "", false
	}
	return asked, true
}

// designShapeFromContent derives BOTH the kind and the canvas from the post a
// design is being made for.
//
// One function and one read, because the two answers must agree and a caller
// that takes only one of them is the bug this replaced. See
// CanvasForContentFormat.
//
// Best-effort on purpose. An empty kind is a film, which is what this endpoint
// produced before kinds existed, so a content that cannot be read costs the
// old behaviour rather than the create call — the design is still created,
// still linked, still editable. A render for the wrong shape is visible and
// fixable; a create that 502s because a post could not be read is not.
func designShapeFromContent(ctx context.Context, brandID, contentID string) (kind string, width, height int, haveCanvas bool) {
	ct, err := trendlymodels.GetContent(brandID, contentID)
	if err != nil || ct == nil {
		log.Printf("design create: reading content %s/%s for its shape: %v", brandID, contentID, err)
		return "", 0, 0, false
	}
	if ct.ContentFormat == "" {
		return "", 0, 0, false
	}
	w, h, ok := trendlymodels.CanvasForContentFormat(ct.ContentFormat)
	return trendlymodels.DesignKindForContentFormat(ct.ContentFormat), w, h, ok
}

// CreateDesign makes an empty design.
// POST /api/design/brands/:brandId/designs
func CreateDesign(c *gin.Context) {
	brandID, _, ok := guard(c, true)
	if !ok {
		return
	}
	var req createDesignRequest
	_ = c.ShouldBindJSON(&req)

	kind, ok := designKindForCreate(req.Kind)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": fmt.Sprintf("a design is one of %s", strings.Join(trendlymodels.AllDesignKinds, ", ")),
		})
		return
	}

	// A design made FOR a post is whatever that post's format says it is,
	// unless the caller insisted otherwise.
	//
	// ⚠️ Not left to the client. An empty kind reads as a film everywhere, so
	// a caller that omits it files a carousel's design as a film, and the
	// export path then renders one MP4 for a post whose contentFormat is
	// carousel. Every client in the tree sends the kind today; this is what
	// keeps an older native bundle (a failed OTA leaves one in the field while
	// web is green) and any other API caller from writing a design that
	// disagrees with its own post.
	//
	// ⚠️ ONE read, BOTH answers. The kind and the canvas are two halves of the
	// same derivation and have to agree: deriving the kind alone filed a
	// carousel as slides on the 1080x1920 default, which is a carousel laid
	// out on a reel's canvas — exactly what CanvasForContentFormat's warning
	// is about, and what the first dev run of this produced.
	if req.ContentID != "" && (kind == "" || req.Width <= 0 || req.Height <= 0) {
		fromPost, cw, ch, haveCanvas := designShapeFromContent(c.Request.Context(), brandID, req.ContentID)
		if kind == "" {
			kind = fromPost
		}
		// The caller's canvas still wins where it gave one — a still made
		// deliberately at 4:5 for a feed post is theirs to choose.
		if haveCanvas && (req.Width <= 0 || req.Height <= 0) {
			req.Width, req.Height = cw, ch
		}
	}

	// A sensible canvas rather than a required one. The overwhelmingly common
	// case is a vertical social video, and making the caller state it every
	// time buys nothing.
	if req.Width <= 0 || req.Height <= 0 {
		req.Width, req.Height = 1080, 1920
	}
	if req.FPS <= 0 {
		req.FPS = 30
	}
	if req.Name == "" {
		req.Name = "Untitled design"
	}

	// From the middleware's accessor, not a raw key. See managerOf in
	// sync.go: the uid lives under "firebaseUID", and the "userId" this
	// used to read is set by nothing, so every design ever made through
	// here carries an empty managerId.
	managerID, _ := middlewares.GetUserId(c)

	d := &trendlymodels.Design{
		Name:      req.Name,
		ContentID: req.ContentID,
		ManagerID: managerID,
		Kind:      kind,
		Format: trendlymodels.DesignFormat{
			Width:  req.Width,
			Height: req.Height,
			FPS:    req.FPS,
		},
	}
	id, err := trendlymodels.CreateDesign(c.Request.Context(), brandID, d)
	if err != nil {
		log.Printf("design create failed for %s: %v", brandID, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not create the design"})
		return
	}
	d.ID = id

	// ── Say so on the post, immediately ──────────────────────────────────
	// A design linked to a content is created EMPTY and the AI then takes a
	// minute or more to write the film. Until something points the post at
	// it, the post's media section has no evidence a design exists and shows
	// the lane chooser — asking a user who just pressed "Design with AI" how
	// they would like to make the media they are already making.
	//
	// Best-effort, like every other write to this pointer: the design is
	// real whether or not the post has heard about it, and the next edit
	// mirrors again.
	if req.ContentID != "" {
		if err := trendlymodels.MirrorDesignToContent(c.Request.Context(), brandID, req.ContentID,
			trendlymodels.DesignContentMirror{
				DesignID: id,
				Width:    req.Width,
				Height:   req.Height,
			}); err != nil {
			log.Printf("design %s/%s: could not link to content %s: %v", brandID, id, req.ContentID, err)
		}
	}
	c.JSON(http.StatusOK, gin.H{"design": d})
}

// ListDesigns returns the brand's designs, newest first, optionally filtered
// to one content.
// GET /api/design/brands/:brandId/designs?contentId=…
func ListDesigns(c *gin.Context) {
	brandID, _, ok := guard(c, false)
	if !ok {
		return
	}
	ctx := c.Request.Context()

	var (
		designs []trendlymodels.Design
		err     error
	)
	if contentID := c.Query("contentId"); contentID != "" {
		designs, err = trendlymodels.ListDesignsForContent(ctx, brandID, contentID, 50)
	} else {
		designs, err = trendlymodels.ListDesigns(ctx, brandID, 50)
	}
	if err != nil {
		log.Printf("design list failed for %s: %v", brandID, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not read the designs"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"designs": designs})
}

// GetDesign returns one design.
// GET /api/design/brands/:brandId/designs/:designId
func GetDesign(c *gin.Context) {
	brandID, designID, ok := guard(c, false)
	if !ok {
		return
	}
	d, err := trendlymodels.GetDesign(c.Request.Context(), brandID, designID)
	if err != nil {
		log.Printf("design get failed for %s/%s: %v", brandID, designID, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not read the design"})
		return
	}
	if d == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no such design"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"design": d})
}

// maxDesignNameLen bounds a name to something a header can draw.
//
// Generous: it is the one free-text field on a design and a person may
// well paste a whole hook into it. Enforced here rather than by a
// maxLength on the input, because a cap in the box truncates a paste
// silently and the user never learns their name was cut.
const maxDesignNameLen = 200

type renameDesignRequest struct {
	Name string `json:"name" binding:"required"`
}

// RenameDesign changes a design's name.
// PATCH /api/design/brands/:brandId/designs/:designId
//
// The name is the one field on a design that belongs to the person rather
// than to the pipeline, and until now there was no way to set it after
// creation — every film in the list read "Untitled design".
func RenameDesign(c *gin.Context) {
	brandID, designID, ok := guard(c, true)
	if !ok {
		return
	}
	var req renameDesignRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "a design needs a name"})
		return
	}
	if len([]rune(name)) > maxDesignNameLen {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": fmt.Sprintf("a design's name is at most %d characters", maxDesignNameLen),
		})
		return
	}

	d, err := trendlymodels.GetDesign(c.Request.Context(), brandID, designID)
	if err != nil {
		log.Printf("design rename read failed for %s/%s: %v", brandID, designID, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not read the design"})
		return
	}
	if d == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no such design"})
		return
	}
	if err := trendlymodels.RenameDesign(c.Request.Context(), brandID, designID, name); err != nil {
		log.Printf("design rename failed for %s/%s: %v", brandID, designID, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not rename the design"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"name": name})
}

type renderDesignRequest struct {
	// Force re-renders one that already has a url, and charges again — it is
	// a deliberate new request, not a retry.
	Force bool `json:"force"`
	// Quality is the real cost lever: draft while iterating, delivery for the
	// file that gets published. Defaults to delivery, because the common case
	// for pressing Render is wanting the finished thing.
	Quality string `json:"quality"`
}

// RenderDesign charges the wallet and queues the render.
// POST /api/design/brands/:brandId/designs/:designId/render
func RenderDesign(c *gin.Context) {
	brandID, designID, ok := guard(c, true)
	if !ok {
		return
	}
	var req renderDesignRequest
	_ = c.ShouldBindJSON(&req)
	if req.Quality != "draft" && req.Quality != "looks" && req.Quality != "delivery" {
		req.Quality = "delivery"
	}

	ctx := c.Request.Context()
	d, err := trendlymodels.GetDesign(ctx, brandID, designID)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not read the design"})
		return
	}
	if d == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no such design"})
		return
	}

	/*
	 * Starting one of these while the design is on someone's computer
	 * would overwrite their work.
	 *
	 * Not because of the status it writes — the desktop never touches
	 * that — but because MEDIA RESOLUTION REWRITES index.html IN THE
	 * WORKER (see hfproject/player.go). The job lands minutes later in a
	 * Lambda that knows nothing of the laptop and replaces the very file
	 * it pulled.
	 *
	 * STARTING is refused; FINISHING is not. The stuck-render sweep
	 * closes a job through the model, not through this handler, so a
	 * render queued before a checkout can still be marked failed and
	 * does not strand the design as "rendering" until the laptop opens.
	 */
	if refuseIfCheckedOut(c, d) {
		return
	}

	// Nothing to render yet. This is the state a design sits in between being
	// created and the director writing its project, and it is a user-visible
	// no-op rather than an error — so it says so, and does not charge.
	if d.ProjectPrefix == "" {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":   "not_renderable",
			"message": "This design has nothing in it yet.",
		})
		return
	}

	// Already running: answer with the job rather than starting a second one.
	// Two renders of the same design race to write the same url, and the
	// loser is charged for output nobody sees.
	// ⚠️ `force` does NOT buy a second concurrent render, and since a
	// zero-priced export skips the wallet gate this is the only brake left on
	// one. An org with a drained wallet and an all-still carousel (price 0)
	// could otherwise POST {"force":true} in a loop and queue unbounded export
	// tasks — browser launch, project load, media resolution, snapshot and
	// upload each time — with no price, no gate and no refusal. PreviewDesign,
	// the precedent for "free because it is a screenshot", has an in-flight
	// check with no force escape; this matches it.
	//
	// Force still does what it is for: re-rendering a design that is DONE, and
	// charging again for it.
	inFlight := d.RenderStatus == trendlymodels.DesignRenderQueued ||
		d.RenderStatus == trendlymodels.DesignRenderRendering
	if inFlight && (!req.Force || tokensWouldBeFree(d)) {
		c.JSON(http.StatusOK, gin.H{
			"status":  d.RenderStatus,
			"message": "This is already rendering.",
		})
		return
	}

	// Already done and unchanged: say so rather than doing the work, and
	// charging for it, twice.
	if !req.Force && d.RenderStatus == trendlymodels.DesignRenderDone && d.RenderURL != "" {
		c.JSON(http.StatusOK, gin.H{"status": "done", "url": d.RenderURL})
		return
	}

	// ── What this export will cost, from what it will PRODUCE ────────────
	//
	// Not from the design's duration. A design is no longer always a film: a
	// still is one browser screenshot with no encode, and a carousel is up to
	// ten artifacts of which only the motion slides are encoded at all. Priced
	// on duration alone a photograph cost what a ten-second reel costs — the
	// cheapest thing the renderer does, billed as the most expensive.
	//
	// The plan is the authority on what comes out (exports_still.go), and it is
	// readable from the document, which is what lets the charge happen BEFORE
	// the queue. Capped first, so an eleventh slide — which Instagram would
	// drop in silence anyway — is neither rendered nor charged for.
	plan, _ := CappedPlan(PlanExports(d.Kind, d.Scenes, d.DurationMs))
	billableMs := ExportBillableMs(plan)
	tokens := ExportTokenCost(plan)
	orgID, _ := trendlymodels.OrgIDForBrand(brandID)

	// ── Repay the last failure BEFORE charging for this attempt ───────────
	//
	// A render that dies in the WORKER was charged in the API minutes
	// earlier, and the worker — TypeScript, no access to the wallet — cannot
	// give it back. So the debt is settled here, on the retry, which is the
	// next moment the Go side touches this design.
	//
	// Before the gate and before the charge, deliberately. A user whose
	// render failed may be out of tokens BECAUSE of that failed render;
	// refusing them at the gate while still holding their refund would be the
	// worst possible order. Repaying first can be the very thing that lets
	// the retry through.
	//
	// The claim is transactional (see ClaimDesignRefund): two retries
	// racing cannot both be handed the same debt. Whatever it hands back MUST
	// be refunded — dropping it loses the user their tokens for good.
	var refundedTokens int64
	if refunded, cerr := trendlymodels.ClaimDesignRefund(ctx, brandID, designID); cerr != nil {
		// Not fatal to the render. Logged loudly because the debt is still
		// recorded on the design and the next retry will claim it again.
		log.Printf("design refund claim failed for %s/%s: %v", brandID, designID, cerr)
		mysentry.Capture(cerr, map[string]string{"op": "design.render.refundClaim", "brandId": brandID, "designId": designID})
	} else if refunded > 0 {
		if _, rerr := trendlymodels.RefundTokens(orgID, refunded); rerr != nil {
			// The claim already cleared the field, so this is the one path
			// that can genuinely lose tokens. It has to be visible.
			log.Printf("design refund PAYOUT FAILED for %s/%s, %d tokens owed: %v", brandID, designID, refunded, rerr)
			mysentry.Capture(rerr, map[string]string{
				"op": "design.render.refundPayout", "brandId": brandID,
				"designId": designID, "tokens": fmt.Sprint(refunded),
			})
		} else {
			refundedTokens = refunded
			log.Printf("design %s/%s: refunded %d tokens for the previous failed render", brandID, designID, refunded)
		}
	}

	// Gated on the wallet before any work is queued. Refusing here is honest,
	// and the app can say what it would have cost.
	//
	// ⚠️ ONLY WHEN THERE IS SOMETHING TO CHARGE. An export that costs nothing
	// — a photograph, a carousel of photographs — must not be refused for an
	// empty wallet: refusing what you have decided not to charge for is
	// charging for it by another name, and the user would be told to top up to
	// take a screenshot. The frontend has to agree (see design-status.ts
	// resolveDesignGate, which blocks pre-emptively on an exhausted wallet);
	// a 200 here with a lock on the button is the worse half of both.
	if tokens > 0 && trendlymodels.TokensExhausted(orgID) {
		c.JSON(http.StatusPaymentRequired, gin.H{
			"error":   "upgrade_required",
			"reason":  "tokens_exhausted",
			"feature": "design_render",
			"cost":    tokens,
		})
		return
	}
	charged := false
	if orgID != "" && tokens > 0 {
		if _, derr := trendlymodels.DeductTokens(orgID, tokens); derr == nil {
			charged = true
			// Recorded on the design, because this is the only thing that
			// will still know the amount when the worker fails in a few
			// minutes' time. The billable film goes with it: a PARTIAL
			// failure has to give back the share belonging to the slides that
			// never rendered, and a token total alone cannot be apportioned.
			// Best-effort: a render is not worth refusing over the
			// bookkeeping, but a failure here means a later worker failure
			// goes unrefunded, so it is logged.
			if serr := trendlymodels.SetDesignCharge(ctx, brandID, designID, tokens, billableMs); serr != nil {
				log.Printf("design %s/%s: could not record the %d-token charge: %v", brandID, designID, tokens, serr)
				mysentry.Capture(serr, map[string]string{"op": "design.render.recordCharge", "brandId": brandID, "designId": designID})
			}
		}
	}

	// From here on, every failure path must give the tokens back. The charge
	// happens before the work so the wallet cannot be raced, which means the
	// moment the work does not start we owe a refund — otherwise the user has
	// paid for a render that never existed. This is not hypothetical: it is
	// exactly what happened the first time a v3 render was fired on dev, when
	// dispatch refused and the wallet went to -2229 for nothing.
	refund := func() {
		if !charged {
			return
		}
		_, _ = trendlymodels.RefundTokens(orgID, tokens)
		// And clear the debt we just recorded. Without this the charge is
		// repaid here AND claimed again by the next retry — paying the user
		// twice for one failed render, which is the mirror of the bug this
		// whole change exists to fix.
		if cerr := trendlymodels.ClearDesignCharge(ctx, brandID, designID); cerr != nil {
			log.Printf("design %s/%s: refunded in-request but could not clear the debt: %v", brandID, designID, cerr)
		}
	}

	// Queued BEFORE dispatch, so the app shows the job the instant this
	// returns rather than sitting on a stale state until a worker starts.
	if err := trendlymodels.MarkDesignRenderQueued(ctx, brandID, designID); err != nil {
		refund()
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not queue the render"})
		return
	}

	if err := rendering.SubmitDesignV3Render(brandID, designID, req.Quality, req.Force, MediaCreditCeiling(orgID)); err != nil {
		// Logged and reported, because the user-facing sentence is
		// deliberately vague and this would otherwise be the only record of
		// why a render refused. Every studio render on dev once answered a
		// 502 for want of two environment variables, and the logs said
		// nothing at all.
		log.Printf("design render dispatch failed for %s/%s: %v", brandID, designID, err)
		mysentry.Capture(err, map[string]string{
			"op":       "design.render.dispatch",
			"brandId":  brandID,
			"designId": designID,
		})
		refund()
		_ = trendlymodels.MarkDesignRenderFailed(ctx, brandID, designID,
			"We couldn't start the render. Please try again.")
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not start the render"})
		return
	}

	// `refunded` is reported so the app can SAY it. A user retrying a render
	// that failed watched their balance drop for nothing; telling them it
	// came back is the difference between a refund and a silent correction
	// they never learn about.
	resp := gin.H{"status": "queued", "cost": tokens}
	if refundedTokens > 0 {
		resp["refunded"] = refundedTokens
	}
	c.JSON(http.StatusOK, resp)
}

// PreviewDesign captures still frames across the film so the user can see it
// before paying to render it.
// POST /api/design/brands/:brandId/designs/:designId/preview
//
// ── Why this charges nothing ───────────────────────────────────────────────
// It is the answer to "a user can see and approve before a single token is
// spent on rendering". A preview that cost tokens would not be that answer:
// the user would be paying to find out whether it is worth paying, and the
// one thing they cannot do is judge a design they have not seen.
//
// It is not free to US — it runs the same Fargate task, seeking six frames
// instead of three hundred — so it is rate-limited by the in-flight check
// below rather than by a price. If the compute turns out to matter, the lever
// is the frame count, not a charge.
//
// ⚠️ Phase-1 token values are provisional (see organization.go PlanLimitsMap),
// and so is this zero. It is a deliberate product decision, not an oversight.
func PreviewDesign(c *gin.Context) {
	brandID, designID, ok := guard(c, true)
	if !ok {
		return
	}

	ctx := c.Request.Context()
	d, err := trendlymodels.GetDesign(ctx, brandID, designID)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not read the design"})
		return
	}
	if d == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no such design"})
		return
	}

	/*
	 * Starting one of these while the design is on someone's computer
	 * would overwrite their work.
	 *
	 * Not because of the status it writes — the desktop never touches
	 * that — but because MEDIA RESOLUTION REWRITES index.html IN THE
	 * WORKER (see hfproject/player.go). The job lands minutes later in a
	 * Lambda that knows nothing of the laptop and replaces the very file
	 * it pulled.
	 *
	 * STARTING is refused; FINISHING is not. The stuck-render sweep
	 * closes a job through the model, not through this handler, so a
	 * render queued before a checkout can still be marked failed and
	 * does not strand the design as "rendering" until the laptop opens.
	 */
	if refuseIfCheckedOut(c, d) {
		return
	}

	if d.ProjectPrefix == "" {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":   "not_previewable",
			"message": "This design has nothing in it yet.",
		})
		return
	}

	// Already running: answer with the job rather than starting a second one.
	// Two previews of the same design would each overwrite the other's frames,
	// and the filmstrip the user ends up reading would be a mix of the two.
	if d.PreviewStatus == trendlymodels.DesignPreviewQueued ||
		d.PreviewStatus == trendlymodels.DesignPreviewRunning {
		c.JSON(http.StatusOK, gin.H{
			"status":  d.PreviewStatus,
			"message": "This is already being previewed.",
		})
		return
	}

	// ── Hand it to the worker when there is one ─────────────────────────
	// Finishing a film can mean putting back brand assets it lost, and
	// fetching those is up to 8 seconds apiece against API Gateway's hard
	// 29. The job does the same work with 900 seconds and one definition
	// of "finish", so a film repaired by the chat and a film repaired by
	// this button come out the same. The inline path below stays for a
	// stage with no queue.
	if studiojobs.Configured() {
		if err := trendlymodels.MarkDesignPreviewQueued(ctx, brandID, designID); err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": "could not queue the preview"})
			return
		}
		if err := studiojobs.Enqueue(studiojobs.Message{
			Type:     studiojobs.JobDesignPrepare,
			BrandID:  brandID,
			DesignID: designID,
		}); err != nil {
			log.Printf("design preview enqueue failed for %s/%s: %v", brandID, designID, err)
			mysentry.Capture(err, map[string]string{"op": "design.preview.enqueue", "brandId": brandID, "designId": designID})
			_ = trendlymodels.MarkDesignPreviewFailed(ctx, brandID, designID,
				"We couldn't start the preview. Please try again.")
			c.JSON(http.StatusBadGateway, gin.H{"error": "could not start the preview"})
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"status": trendlymodels.DesignPreviewQueued})
		return
	}

	// Queued BEFORE dispatch, so the app shows the job the instant this
	// returns rather than sitting on a stale filmstrip until a worker starts.
	if err := trendlymodels.MarkDesignPreviewQueued(ctx, brandID, designID); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not queue the preview"})
		return
	}

	// The media ceiling travels with the job, because the worker has no
	// wallet. A free preview can still resolve media — that is the point of
	// resolving before the gate — so it needs the same cap the render has.
	orgID, _ := trendlymodels.OrgIDForBrand(brandID)
	if err := rendering.SubmitDesignV3Preview(brandID, designID, MediaCreditCeiling(orgID)); err != nil {
		log.Printf("design preview dispatch failed for %s/%s: %v", brandID, designID, err)
		mysentry.Capture(err, map[string]string{"op": "design.preview.dispatch", "brandId": brandID, "designId": designID})
		// No refund to make — nothing was charged — but the document must not
		// be left at "queued" for a job that will never run, or the spinner
		// never resolves and reads as slowness rather than breakage.
		_ = trendlymodels.MarkDesignPreviewFailed(ctx, brandID, designID,
			"We couldn't start the preview. Please try again.")
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not start the preview"})
		return
	}

	c.JSON(http.StatusAccepted, gin.H{"status": trendlymodels.DesignPreviewQueued})
}

// ScoreDesign judges the film and stores the verdict on the design.
// POST /api/design/brands/:brandId/designs/:designId/score
//
// ── Why this is a separate call and not part of previewing ────────────────
// The preview is free and runs in the TypeScript worker; the judge is a
// frontier vision call that costs money and lives in Go. Folding one into the
// other would make the free thing quietly expensive, and the user asked for a
// look, not an opinion.
//
// It uses TaskDesign rather than a task of its own, deliberately: the
// Firestore ai_config registry REPLACES the built-in model list, so a new
// TaskType with no key there hard-locks every plan as "upgrade your plan".
// The v2 design judge made the same choice for the same reason.
func ScoreDesign(c *gin.Context) {
	brandID, designID, ok := guard(c, true)
	if !ok {
		return
	}
	ctx := c.Request.Context()

	orgID, _ := trendlymodels.OrgIDForBrand(brandID)
	if trendlymodels.TokensExhausted(orgID) {
		c.JSON(http.StatusPaymentRequired, gin.H{
			"error": "upgrade_required", "reason": "tokens_exhausted", "feature": "design_score",
		})
		return
	}
	model, locked := ai.PickModelFor(ctx, brandID, openrouter.TaskDesign)
	if locked || model == "" {
		c.JSON(http.StatusPaymentRequired, gin.H{
			"error": "upgrade_required", "reason": "plan_locked", "feature": "design_score",
		})
		return
	}

	score, usage, err := ai.ScoreDesignV3(ctx, brandID, designID, model)
	// Metered whether or not the judge answered usefully: the tokens were
	// spent either way, and a meter that only counts successes under-reports
	// exactly when something is going wrong.
	ai.MeterBrandUsage(brandID, usage)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// Persisted through FirestoreMap, never the struct: Firestore ignores
	// `json:` tags and would store the Go field names.
	if doc, derr := score.FirestoreMap(); derr != nil {
		log.Printf("design score encode %s/%s: %v", brandID, designID, derr)
	} else if derr := trendlymodels.SetDesignScore(ctx, brandID, designID, doc); derr != nil {
		log.Printf("design score persist %s/%s: %v", brandID, designID, derr)
	}

	c.JSON(http.StatusOK, gin.H{"score": score})
}

// tokensWouldBeFree says whether this design's export is charged nothing, so
// the in-flight refusal can stay unconditional for the exports that have no
// price to deter a loop.
//
// Computed from the plan rather than the kind, because "free" is a property of
// what comes out: a carousel of photographs is free and a carousel with one
// motion slide is not.
func tokensWouldBeFree(d *trendlymodels.Design) bool {
	plan, _ := CappedPlan(PlanExports(d.Kind, d.Scenes, d.DurationMs))
	return ExportTokenCost(plan) == 0
}
