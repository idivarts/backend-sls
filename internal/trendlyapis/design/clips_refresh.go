package design

// Bringing a design's stored timeline back into agreement with its film.
//
// ── The bug this closes ─────────────────────────────────────────────────
// A design's `clips` array is derived from index.html at the moment the
// project is written. At that moment the film only DECLARES its media:
//
//	<audio id="score" data-media="bgm" data-media-intent="warm, minimal"></audio>
//
// — no src, because nothing has fetched the song yet. hfproject reads that
// as a clip with `pending: true` and no src, which is exactly right.
//
// The preparation then resolves the media in the render worker, writes the
// srcs into index.html and uploads the document back to the same prefix.
// Nothing re-derived the clips. So every authored film with music or a
// voiceover kept a timeline claiming its soundtrack had never arrived,
// while the .wav sat in the same folder as the document that pointed at it.
// Confirmed on dev on two independent films, weeks apart.
//
// ── Why the fix comes back here rather than happening there ─────────────
// What "pending" means is a rule in the parser, and the parser is Go. The
// worker is TypeScript. Writing the timeline where the rewrite happens
// means a second implementation of that rule in another language, kept in
// step by hand — which is the same construction that produced 21e's
// persistence gap, where a struct grew six fields and the loop that copied
// them did not. So the rewrite stays where it is and the backend comes
// back for the finished project: one parser, one place that decides.

import (
	"context"
	"log"
	"time"

	"github.com/idivarts/backend-sls/internal/models/hfdoc"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/internal/studiojobs"
	"github.com/idivarts/backend-sls/pkg/hfproject"
	"github.com/idivarts/backend-sls/pkg/mysentry"
)

// How long the refresh waits for a preparation to report.
//
// The first delay is longer than the retries because a preparation has only
// just been dispatched when the job is queued: downloading a project,
// fetching its media, running the gate and capturing six stills measures at
// one to three minutes on dev, so a check at ten seconds would only ever
// re-queue itself.
const (
	clipRefreshFirstDelay = 90 * time.Second
	clipRefreshRetryDelay = 60 * time.Second

	// maxClipRefreshAttempts × clipRefreshRetryDelay is the ceiling on how
	// long a preparation is given to finish, and it is a ceiling rather
	// than a wait because a message that re-queues itself without one
	// circles the queue until somebody notices the bill.
	maxClipRefreshAttempts = 8
)

// clipRefreshPlan is what to do with a refresh job that has just arrived.
type clipRefreshPlan int

const (
	// clipRefreshNow — the preparation has reported, so the project in the
	// bucket is final and can be read.
	clipRefreshNow clipRefreshPlan = iota
	// clipRefreshLater — still in flight; come back.
	clipRefreshLater
	// clipRefreshGiveUp — still in flight after the ceiling. The film keeps
	// the timeline it has, which is stale rather than wrong.
	clipRefreshGiveUp
)

// planClipRefresh decides from the preparation's own status.
//
// An EMPTY status reads as finished, not as in flight. A design that was
// never prepared has no preparation to wait for — and waiting for one would
// make the job re-queue itself eight times and then give up, on a film
// whose project was final before the job was even sent.
func planClipRefresh(previewStatus string, attempt int) clipRefreshPlan {
	switch previewStatus {
	case trendlymodels.DesignPreviewQueued, trendlymodels.DesignPreviewRunning:
		if attempt >= maxClipRefreshAttempts {
			return clipRefreshGiveUp
		}
		return clipRefreshLater
	default:
		return clipRefreshNow
	}
}

// queueClipRefresh asks for a design's timeline to be re-read once its
// preparation has finished.
//
// Best effort, and never returned to the caller. Every path that finishes a
// film calls this (see markAndPrepare), and a queue that would not take the
// message must not fail the authoring run that produced the film: the
// outcome of losing it is a timeline that under-reports its own media,
// which is where we already were.
func queueClipRefresh(brandID, designID string) {
	if !studiojobs.Configured() {
		// Named rather than silent. ⚠️ Env vars in serverless.trendly.yml
		// are PER FUNCTION, and markAndPrepare runs in BOTH the HTTP
		// function and the queue worker — so this is exactly the shape of
		// the SOCIAL_SYNC_QUEUE_URL trap, where an enqueue no-opped for a
		// year because one function was never told the queue's name.
		log.Printf("design clips: no studio queue configured, so %s/%s keeps the timeline it was written with",
			brandID, designID)
		// Reported, not just logged. The whole failure mode this job exists
		// to fix is one that nothing complains about — a timeline quietly
		// describing a film that has moved on — so a misconfiguration that
		// reinstates it must not be quiet either. A stage with no queue at
		// all has no Sentry DSN, so this costs nothing locally.
		mysentry.CaptureMessage("design clips: STUDIO_JOB_QUEUE_URL is missing, so no timeline refresh was queued",
			map[string]string{"op": "design.clips.enqueue", "brandId": brandID, "designId": designID})
		return
	}
	if err := studiojobs.EnqueueAfter(studiojobs.Message{
		Type:     studiojobs.JobDesignClips,
		BrandID:  brandID,
		DesignID: designID,
	}, clipRefreshFirstDelay); err != nil {
		log.Printf("design clips: could not queue the refresh for %s/%s: %v", brandID, designID, err)
		mysentry.Capture(err, map[string]string{
			"op": "design.clips.enqueue", "brandId": brandID, "designId": designID,
		})
	}
}

// ExecuteDesignClipsJob re-reads a prepared design's project and rewrites
// its stored timeline if the film has changed under it.
func ExecuteDesignClipsJob(ctx context.Context, msg studiojobs.Message) error {
	brandID, designID := msg.BrandID, msg.DesignID

	d, err := trendlymodels.GetDesign(ctx, brandID, designID)
	if err != nil {
		return err
	}
	if d == nil {
		// Deleted between the enqueue and the run. An ordinary outcome.
		return nil
	}
	if d.ProjectPrefix == "" {
		// An authoring run that failed leaves the design empty. There is no
		// film to read a timeline from, and its own failure is already on
		// the document.
		return nil
	}

	switch planClipRefresh(d.PreviewStatus, msg.Attempt) {
	case clipRefreshLater:
		next := msg
		next.Attempt++
		if eerr := studiojobs.EnqueueAfter(next, clipRefreshRetryDelay); eerr != nil {
			// ⚠️ Returning this does NOT buy a retry. studio_sqs swallows
			// a per-record error on purpose — a replayed batch is a second
			// frontier-model call for the jobs beside this one — so the
			// message is gone either way and the chain ends here. What
			// returning it buys is the dispatcher's log line and Sentry
			// event, which is the only trace a lost refresh would leave.
			return eerr
		}
		return nil
	case clipRefreshGiveUp:
		log.Printf("design clips: %s/%s was still preparing after %s; leaving the timeline as written",
			brandID, designID,
			clipRefreshFirstDelay+time.Duration(maxClipRefreshAttempts)*clipRefreshRetryDelay)
		return nil
	}

	// The prefix is read HERE and passed to the write, so the write can
	// refuse to land on a film that moved on while we were reading it.
	prefix := d.ProjectPrefix
	raw, rerr := readCurrentDocument(ctx, d)
	if rerr != nil {
		return rerr
	}
	project, berr := hfproject.Build([]hfproject.File{{Path: "index.html", Content: raw}})
	if berr != nil {
		// NOT an error to retry. A stored film that will not parse is a
		// film the gate has already refused, and re-reading it will fail
		// the same way every time — three more times, with a Sentry event
		// each, for a document whose problem is already on the design.
		log.Printf("design clips: %s/%s does not parse, so its timeline stands: %v", brandID, designID, berr)
		return nil
	}

	changed, uerr := trendlymodels.RefreshDesignTimeline(ctx, brandID, designID, prefix,
		hfdoc.Scenes(project), hfdoc.Clips(project))
	if uerr != nil {
		return uerr
	}
	if changed {
		log.Printf("design clips: rewrote the timeline of %s/%s from %s (%d clip(s))",
			brandID, designID, prefix, len(project.Clips))
	}
	return nil
}
