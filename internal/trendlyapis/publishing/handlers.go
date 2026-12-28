package publishing

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/middlewares"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	delayedsqs "github.com/idivarts/backend-sls/pkg/delayed_sqs"
	sqshandler "github.com/idivarts/backend-sls/pkg/sqs_handler"
)

// schedulePastGraceSeconds is how far into the past a requested scheduledAt may
// land before SchedulePublish rejects it. Covers client/server clock skew and
// the request round-trip, so "schedule for one minute from now" still succeeds.
const schedulePastGraceSeconds int64 = 120

// ScheduleMessage is the payload placed on the content-publish queue (for both
// scheduled publishes and instant publish-now / retry jobs).
type ScheduleMessage struct {
	BrandID   string `json:"brandId"`
	ContentID string `json:"contentId"`
	Action    string `json:"action"`
	// OnlyDestinations, when set, limits the run to these destination
	// socialAccountIds (Retry re-publishes just the failed socials). Empty =
	// publish to every destination.
	OnlyDestinations []string `json:"onlyDestinations,omitempty"`
	// RenderWaitAttempt counts how many times this publish has been deferred
	// waiting for the design to render. Bounded, so a render that never lands
	// surfaces as a failure instead of a post that is forever "publishing".
	RenderWaitAttempt int `json:"renderWaitAttempt,omitempty"`
}

// enqueuePublish hands a publish job to the shared content-publish queue with no
// delay — consumed by the scheduled_publish_sqs worker, which runs PublishContent
// off the HTTP path (no 30s API Gateway limit). When no queue is configured
// (local dev), it falls back to publishing inline so behaviour is identical, just
// synchronous.
func enqueuePublish(msg ScheduleMessage) error {
	if os.Getenv("SEND_MESSAGE_QUEUE_ARN") == "" {
		return PublishContent(msg.BrandID, msg.ContentID, msg.OnlyDestinations...)
	}
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return sqshandler.SendToMessageQueue(string(body), 0)
}

// PublishNow starts publishing the content to all of its destinations. The work
// is queued (not run inline) so slow multi-platform / video uploads never hit the
// API Gateway timeout; the doc is flipped to "publishing" immediately and the
// per-social results fill in live via the app's Firestore listener.
// POST /api/v2/brands/:brandId/contents/:contentId/publish
func PublishNow(c *gin.Context) {
	brandID := c.Param("brandId")
	contentID := c.Param("contentId")

	if _, ok := middlewares.RequireFeaturePrivilege(c, brandID, trendlymodels.FeatureContentCalendar, trendlymodels.PrivCalendarPublish); !ok {
		return
	}

	// ── Publishing SOME of the destinations ──────────────────────────────
	//
	// A post can be ready on Instagram and not on YouTube — one platform's cut
	// has rendered and another's has not — and the brief is explicit that such
	// a post "can go out to the ready ones and says plainly what the rest are
	// waiting on".
	//
	// It could not. This handler bound no body at all, so the app's "post to
	// the ones that are ready" had nowhere to send the subset; the only way it
	// could narrow a publish was to narrow the POST ITSELF, which is a
	// persisted field — the blocked accounts came off the post for good, and
	// when their cut finally rendered there was no destination left to publish
	// to. The machinery was already here: Retry has passed a subset through
	// SeedPublishing and OnlyDestinations since it was written.
	//
	// Unvalidated on purpose, because it cannot do harm: buildSeedResults
	// iterates the CONTENT's destinations and `onlySet` only selects among
	// them, so an id that is not on this post has no effect rather than
	// publishing somewhere new. An empty list is "everything", which is what
	// an app that knows nothing about this still sends.
	var req struct {
		OnlyDestinations []string `json:"onlyDestinations"`
	}
	_ = c.ShouldBindJSON(&req)

	// Reflect the in-flight state the instant we return, before the worker starts.
	if err := SeedPublishing(brandID, contentID, req.OnlyDestinations...); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "message": "Nothing to publish"})
		return
	}
	if err := enqueuePublish(ScheduleMessage{
		BrandID:          brandID,
		ContentID:        contentID,
		Action:           "PUBLISH",
		OnlyDestinations: req.OnlyDestinations,
	}); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error(), "message": "Could not start publishing"})
		return
	}
	c.JSON(http.StatusAccepted, gin.H{
		"message":      "Publishing",
		"destinations": req.OnlyDestinations,
	})
}

// RetryPublish re-publishes ONLY the destinations that have not gone out —
// the ones that FAILED, and the ones HELD BACK from a partial publish —
// leaving already-published socials untouched.
// POST /api/v2/brands/:brandId/contents/:contentId/publish/retry
func RetryPublish(c *gin.Context) {
	brandID := c.Param("brandId")
	contentID := c.Param("contentId")

	if _, ok := middlewares.RequireFeaturePrivilege(c, brandID, trendlymodels.FeatureContentCalendar, trendlymodels.PrivCalendarPublish); !ok {
		return
	}

	ct, err := trendlymodels.GetContent(brandID, contentID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// Failed AND held-back. A destination the user deliberately left out of a
	// partial publish is not a failure, but it is still meant to go out — and
	// it was invisible here, so "post to the ones that are ready" had no
	// second half. A platform the content does not target stays out: retrying
	// that would publish somewhere nobody asked for, which is why the two skip
	// reasons are distinct constants rather than one bare status.
	failed := []string{}
	for _, r := range ct.PublishResults {
		if r.SocialAccountID == "" {
			continue
		}
		switch {
		case r.Status == pubStatusFailed:
			failed = append(failed, r.SocialAccountID)
		case r.Status == pubStatusSkipped && r.Error == PubSkipHeldBack:
			failed = append(failed, r.SocialAccountID)
		}
	}
	if len(failed) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"message": "No destinations are waiting to be published"})
		return
	}

	if err := SeedPublishing(brandID, contentID, failed...); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := enqueuePublish(ScheduleMessage{BrandID: brandID, ContentID: contentID, Action: "PUBLISH", OnlyDestinations: failed}); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error(), "message": "Could not start publishing"})
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"message": "Retrying", "destinations": failed})
}

// SchedulePublish enqueues a delayed publish via the delayed_sqs state machine.
// POST /api/v2/brands/:brandId/contents/:contentId/schedule  { "scheduledAt": <epoch ms> }
func SchedulePublish(c *gin.Context) {
	brandID := c.Param("brandId")
	contentID := c.Param("contentId")

	if _, ok := middlewares.RequireFeaturePrivilege(c, brandID, trendlymodels.FeatureContentCalendar, trendlymodels.PrivCalendarPublish); !ok {
		return
	}

	var req struct {
		ScheduledAt int64 `json:"scheduledAt" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// A past timestamp must NOT be silently treated as "publish now". Clamping
	// the delay to 0 (what this used to do) turned an accidental past schedule
	// into an immediate, irreversible live publish — and because it came in
	// through the schedule path, it skipped the publish-now confirmation
	// entirely. Reject it instead and let the client re-pick a time.
	//
	// SCHEDULE_PAST_GRACE absorbs clock skew between the client and Lambda plus
	// the round-trip, so a user scheduling "in a minute" isn't rejected for
	// being a few seconds stale by the time we see it.
	delaySeconds := (req.ScheduledAt - time.Now().UnixMilli()) / 1000
	if delaySeconds < -schedulePastGraceSeconds {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":   "scheduledAt is in the past",
			"message": "That time has already passed. Pick a future time, or publish now instead.",
			"reason":  "scheduled_at_in_past",
		})
		return
	}
	if delaySeconds < 0 {
		delaySeconds = 0
	}

	msg := ScheduleMessage{BrandID: brandID, ContentID: contentID, Action: "PUBLISH"}
	jData, err := json.Marshal(msg)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	exec, err := delayedsqs.Send(string(jData), delaySeconds)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error(), "message": "Could not schedule"})
		return
	}

	fields := map[string]interface{}{
		"status":               "scheduled",
		"scheduleMode":         "scheduled",
		"scheduledAt":          req.ScheduledAt,
		"scheduleExecutionArn": "",
	}
	if exec != nil && exec.ExecutionArn != nil {
		fields["scheduleExecutionArn"] = *exec.ExecutionArn
	}
	if err := trendlymodels.UpdateContentFields(brandID, contentID, fields); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "Scheduled", "scheduledAt": req.ScheduledAt})
}

// CancelSchedule stops a pending scheduled publish and reverts the content to approved.
// DELETE /api/v2/brands/:brandId/contents/:contentId/schedule
func CancelSchedule(c *gin.Context) {
	brandID := c.Param("brandId")
	contentID := c.Param("contentId")

	if _, ok := middlewares.RequireFeaturePrivilege(c, brandID, trendlymodels.FeatureContentCalendar, trendlymodels.PrivCalendarPublish); !ok {
		return
	}

	ct, err := trendlymodels.GetContent(brandID, contentID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if ct.ScheduleExecutionArn != "" {
		arn := ct.ScheduleExecutionArn
		if serr := delayedsqs.StopExecutions(&arn); serr != nil {
			// The execution may already have fired/expired — log and continue.
			log.Println("CancelSchedule: stop execution error:", serr)
		}
	}
	fields := map[string]interface{}{
		"status":               "approved",
		"scheduleExecutionArn": "",
	}
	if err := trendlymodels.UpdateContentFields(brandID, contentID, fields); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Schedule cancelled"})
}
