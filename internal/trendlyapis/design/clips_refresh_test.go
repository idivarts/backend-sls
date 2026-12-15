package design

import (
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

// The refresh job's whole decision is "has the preparation finished writing
// the film yet", and getting it wrong is invisible: too eager and it reads a
// half-resolved project and stores THAT as the timeline; too patient and it
// gives up on a film that was never being prepared at all.

func TestARefreshWaitsWhileThePreparationIsStillRunning(t *testing.T) {
	for _, status := range []string{
		trendlymodels.DesignPreviewQueued,
		trendlymodels.DesignPreviewRunning,
	} {
		if got := planClipRefresh(status, 0); got != clipRefreshLater {
			t.Errorf("a preparation that is %q should be waited for, got plan %d", status, got)
		}
	}
}

func TestARefreshReadsTheFilmOnceThePreparationHasReported(t *testing.T) {
	for _, status := range []string{
		trendlymodels.DesignPreviewDone,
		// Failed too. The media is resolved BEFORE the gate runs, so a film
		// the gate refused still has a rewritten index.html — and the
		// document should describe the film in the bucket either way.
		trendlymodels.DesignPreviewFailed,
	} {
		if got := planClipRefresh(status, 0); got != clipRefreshNow {
			t.Errorf("a preparation that is %q is over; expected a read, got plan %d", status, got)
		}
	}
}

// ⚠️ The case that cost the most thought. A design that has never been
// prepared has an EMPTY previewStatus, and reading that as "in flight" would
// make the job wait out the whole ceiling and then give up — on a film whose
// project was final before the job was sent.
func TestADesignThatWasNeverPreparedIsNotWaitedFor(t *testing.T) {
	if got := planClipRefresh("", 0); got != clipRefreshNow {
		t.Fatalf("an empty preview status means there is nothing to wait for, got plan %d", got)
	}
}

func TestTheWaitHasACeiling(t *testing.T) {
	if got := planClipRefresh(trendlymodels.DesignPreviewRunning, maxClipRefreshAttempts); got != clipRefreshGiveUp {
		t.Fatalf("at the attempt ceiling the job must stop re-queueing itself, got plan %d", got)
	}
	if got := planClipRefresh(trendlymodels.DesignPreviewRunning, maxClipRefreshAttempts+1); got != clipRefreshGiveUp {
		t.Fatalf("past the ceiling too, got plan %d", got)
	}
	if got := planClipRefresh(trendlymodels.DesignPreviewRunning, maxClipRefreshAttempts-1); got != clipRefreshLater {
		t.Fatalf("one attempt short of the ceiling should still wait, got plan %d", got)
	}
}

// The delay must be inside what SQS will accept, or the re-queue is rejected
// and the refresh is lost — silently, because the job swallows its own
// enqueue failures at the first hop.
func TestTheDelaysAreSendableOnSQS(t *testing.T) {
	const sqsMax = 900
	if clipRefreshFirstDelay.Seconds() > sqsMax || clipRefreshRetryDelay.Seconds() > sqsMax {
		t.Fatalf("SQS caps a message delay at %ds; first=%s retry=%s",
			sqsMax, clipRefreshFirstDelay, clipRefreshRetryDelay)
	}
	if clipRefreshFirstDelay <= 0 || clipRefreshRetryDelay <= 0 {
		t.Fatal("a refresh with no delay reads the project before the preparation has touched it")
	}
}
