package publishing

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/internal/trendlyapis/rendering"
	sqshandler "github.com/idivarts/backend-sls/pkg/sqs_handler"
)

// ── Never publish a film that hasn't been exported ──────────────────────────
//
// A post publishes its ATTACHMENTS, and for a post made in Design Studio those
// are written by the render worker when the MP4 lands. A film that has never
// been rendered therefore has nothing to publish, and the app's own gate says
// so before a person can press Publish.
//
// A SCHEDULED post has nobody to tell. Failing it at 9am because nobody
// pressed Render days earlier is the worse outcome, so the scheduler starts
// the render itself and comes back. That spends tokens without asking, which
// is deliberate and predates this: see the note on gating in SubmitDesignV3Render.

// renderWaitDelaySeconds is how long to wait before re-checking a render that
// is still running. Long enough that a carousel is usually done on the first
// re-check, short enough that a scheduled post is not meaningfully late.
const renderWaitDelaySeconds int64 = 60

// maxRenderWaits bounds the deferral loop. Ten minutes is far longer than any
// render should take, so reaching it means something is wrong — and a publish
// that waits forever is indistinguishable to the user from one that is stuck.
const maxRenderWaits = 10

// ensureRendered reports whether the publish should be DEFERRED because the
// content's design still has to be rendered.
//
// Returns (false, nil) for everything that is ready to publish now — including
// content with no design at all, which is the common case.
func ensureRendered(brandID, contentID string, ct *trendlymodels.Content, attempt int) (bool, error) {
	// The DESIGN document, not the pointer cached on the content: the pointer
	// is what the app reads, and a cache is exactly what must not decide
	// whether to spend money on a render.
	target, err := rendering.ResolveFilmTarget(context.Background(), brandID, ct)
	if err != nil || target == nil {
		// Can't tell, or no film — publish what we have rather than blocking
		// on a read. A post whose media is an upload lands here, which is the
		// common case.
		return false, nil
	}
	if target.RenderURL != "" {
		return false, nil
	}

	if attempt >= maxRenderWaits {
		return false, fmt.Errorf("the film for this post could not be rendered in time")
	}

	if target.InFlight() {
		// Already running — just come back.
		return true, nil
	}

	// A film that cannot be rendered will never become publishable however
	// long the gate waits, so it fails now with the reason rather than
	// burning ten deferrals to arrive at a generic timeout.
	if target.Problem != "" {
		return false, fmt.Errorf("%s", target.Problem)
	}

	// Not rendered and nothing running: start it.
	//
	// SubmitFilmRender, not SubmitDesignV3Render: the former charges the
	// wallet and — the part that matters here — stamps the design `queued`
	// before dispatching. Without that stamp this gate re-checks in 60
	// seconds, sees a document that says nothing is running, and fires a
	// second render; the worker does not write `rendering` until a Batch
	// task actually starts, which on Spot is routinely longer than that.
	alreadyPaid := target.ChargedTokens > 0
	if err := rendering.SubmitFilmRender(context.Background(), brandID, target, alreadyPaid); err != nil {
		return false, fmt.Errorf("could not render the film for this post: %w", err)
	}
	log.Printf("publishing: deferred content %s pending render of film %s", contentID, target.DesignID)
	return true, nil
}

// PublishOrDeferForRender is what the queue worker calls instead of
// PublishContent: it publishes when the design is ready, and re-queues itself
// when a render still has to happen first.
func PublishOrDeferForRender(msg ScheduleMessage) error {
	ct, err := trendlymodels.GetContent(msg.BrandID, msg.ContentID)
	if err != nil || ct == nil {
		// Let PublishContent produce the real error for a missing content.
		return PublishContent(msg.BrandID, msg.ContentID, msg.OnlyDestinations...)
	}

	deferred, gateErr := ensureRendered(msg.BrandID, msg.ContentID, ct, msg.RenderWaitAttempt)
	if gateErr != nil {
		// Out of patience. Say so on the document — a post stuck on
		// "publishing" with no explanation is the worst of the options.
		failAllDestinations(msg.BrandID, msg.ContentID, ct, gateErr.Error())
		return gateErr
	}
	if deferred {
		next := msg
		next.RenderWaitAttempt = msg.RenderWaitAttempt + 1
		return requeueAfterRender(next)
	}

	return PublishContent(msg.BrandID, msg.ContentID, msg.OnlyDestinations...)
}

// requeueAfterRender puts the publish back on the queue with a delay, to be
// re-checked once the render has had time to finish.
func requeueAfterRender(msg ScheduleMessage) error {
	if os.Getenv("SEND_MESSAGE_QUEUE_ARN") == "" {
		// Local dev has no queue; publishing inline would skip the render the
		// gate just started, so stop here rather than publish the wrong media.
		log.Printf("publishing: no queue configured, cannot wait for render of %s", msg.ContentID)
		return nil
	}
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return sqshandler.SendToMessageQueue(string(body), renderWaitDelaySeconds)
}

// failAllDestinations records a content-level failure on every destination that
// was going to publish, so the app shows a real reason and a retry.
func failAllDestinations(brandID, contentID string, ct *trendlymodels.Content, reason string) {
	results := buildSeedResults(ct, map[string]bool{})
	for i := range results {
		if results[i].Status == pubStatusPublishing {
			results[i].Status = pubStatusFailed
			results[i].Error = reason
		}
	}
	writePublishState(brandID, contentID, results, true)
}
