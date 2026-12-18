package design

// The audio gate: listening to a finished film before telling the user it is
// ready.
//
// ── What this caught ───────────────────────────────────────────────────────
// A survey of the Hyperframes verbs ran `audio` against a real dev film the
// product would have shipped without comment, and found two things wrong with
// it: the voiceover clipped 26 times and peaked over 0 dBTP, and it was
// QUIETER than the music bed it was supposed to be heard over (-15.3 LUFS
// against -12.8). Both are audible, both are fixable, and nothing in the
// product read any of it. The preparation checked the picture — `check` is the
// gate that refuses a contrast ratio under 3:1 — and said nothing at all about
// the sound.
//
// ── Why this runs in Go and not in the render worker ───────────────────────
// The worker is where the CLI lives, so running the verb there would be one
// subprocess instead of a Lambda invoke. It still belongs here, for three
// reasons that each outlive this change:
//
//  1. `pkg/hfverbs` and the verb service already exist, and `audio` is already
//     on the service's allowlist. Shelling out to the CLI a second way would
//     be a second place that decides which verbs may run — and ALLOWED_VERBS
//     in services/render-worker/src/verbs.ts is only a security boundary for
//     as long as it is the only door.
//  2. Findings go on the design document, and this repository's standing rule
//     is that every Firestore write goes through a model in
//     internal/models/trendlymodels. The worker writes Firestore directly
//     (services/render-worker/src/firestore.ts), which is grandfathered; new
//     state should not add to it.
//  3. The verb needs the project AFTER media resolution, and the authoritative
//     post-resolution copy is the one materialiseAndGate uploaded back to S3.
//     The verb service downloads exactly that, so running from here reads the
//     same bytes the player and the render will.
//
// The cost is the wait below. Measured on dev, the verb itself answers in
// 1.8–4.3 seconds; the waiting is for the preparation, which the authoring job
// already sits through for the same reason — the worker has no route back into
// this process, and the document is the channel both sides already share.
//
// ── Why these are warnings and not a refusal ───────────────────────────────
// A clipping voiceover is a defect in a file, not a reason a film cannot
// render. Blocking the render on it would mean a user who is happy with their
// film — or who cannot re-record the voice, because the voice came from a
// provider — cannot get their video at all, over a measurement with a
// threshold in it. So the film renders, and the strip above the composer says
// what will sound wrong. Pre-empt, don't punish.

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/hfaudio"
	"github.com/idivarts/backend-sls/pkg/hfverbs"
	"github.com/idivarts/backend-sls/pkg/mysentry"
)

const (
	// audioGateWait is how long to wait for a preparation to report before
	// giving up on listening to it.
	//
	// It is longer than prepareWait (the authoring loop's own wait) because
	// nothing downstream is blocked on this: the authoring loop waits in
	// order to spend a rewrite inside its budget, whereas a film whose
	// warnings arrive late simply gets them late. The ceiling that matters is
	// the studio job Lambda's 900 seconds.
	audioGateWait = 8 * time.Minute

	// audioGatePoll is how often the design document is re-read while waiting.
	audioGatePoll = 5 * time.Second

	// audioVerbBudget is how long the verb itself may take. The service's own
	// ceiling is 100 s; a film long enough to need more than this has
	// something wrong with it that a louder voiceover is not the headline.
	audioVerbBudget = 60 * time.Second

	// maxStoredAudioFindings caps what reaches the document, for the same
	// reason PreviewFindings is capped: a film with twelve tracks could raise
	// a finding per track, and the app shows these in a strip.
	maxStoredAudioFindings = 8
)

// gateAudioAfterPreparation waits for a preparation to settle and then
// measures the film's sound, storing what it finds on the design.
//
// Every failure path here is non-fatal and logged. This runs AFTER the work
// the user was waiting for has finished and written its own result; returning
// an error would have SQS redrive the whole job, re-preparing a film that is
// already prepared in order to retry a warning.
func gateAudioAfterPreparation(ctx context.Context, brandID, designID string) {
	if hfverbs.FunctionName() == "" {
		// ⚠️ serverless.trendly.yml's env vars are per function and a missing
		// one fails nothing at deploy. Named rather than silent, because the
		// symptom is a gate that reports no findings — indistinguishable from
		// a clean film, which is the one shape of failure this must not have.
		log.Printf("design audio: DESIGN_VERBS_FUNCTION is not set on this function; %s/%s not measured",
			brandID, designID)
		return
	}

	d := awaitPreparedDesign(ctx, brandID, designID, audioGateWait)
	if d == nil {
		return
	}
	gateAudioNow(ctx, brandID, designID, d)
}

// awaitPreparedDesign polls until the preparation has settled, and returns the
// design when there is something worth listening to.
//
// nil covers every other outcome: the design was deleted, the preparation
// failed (the film has a louder problem than its mix, and the user is already
// being told about it), or nothing reported in time.
func awaitPreparedDesign(ctx context.Context, brandID, designID string, within time.Duration) *trendlymodels.Design {
	deadline := time.Now().Add(within)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(audioGatePoll):
		}

		d, err := trendlymodels.GetDesign(ctx, brandID, designID)
		switch {
		case err != nil:
			// One bad read is not an answer. The deadline below ends this.
			log.Printf("design audio: could not read %s/%s: %v", brandID, designID, err)
		case d == nil:
			return nil
		case d.ProjectPrefix == "":
			// Nothing written. An authoring run that failed leaves this empty.
			return nil
		case d.PreviewStatus == trendlymodels.DesignPreviewDone:
			return d
		case d.PreviewStatus == trendlymodels.DesignPreviewFailed:
			log.Printf("design audio: %s/%s did not finish preparing (%q); not measuring",
				brandID, designID, d.PreviewError)
			return nil
		}

		if time.Now().After(deadline) {
			log.Printf("design audio: %s/%s had not reported after %s; not measuring",
				brandID, designID, within)
			return nil
		}
	}
}

// gateAudioNow runs the verb against a design that is ready and stores the
// result. Split out so it can be called directly once a design is known to be
// prepared, without a second wait.
func gateAudioNow(ctx context.Context, brandID, designID string, d *trendlymodels.Design) {
	started := time.Now()
	vctx, cancel := context.WithTimeout(ctx, audioVerbBudget)
	defer cancel()

	res, err := hfverbs.Invoke(vctx, hfverbs.Request{
		Mode:          hfverbs.ModeRun,
		Verb:          "audio",
		ProjectPrefix: d.ProjectPrefix,
		DesignID:      designID,
	})
	if err != nil {
		log.Printf("design audio: the verb service could not measure %s/%s: %v", brandID, designID, err)
		mysentry.Capture(err, map[string]string{
			"op": "design.audio.invoke", "brandId": brandID, "designId": designID,
		})
		return
	}
	if res.Refused != "" {
		// Should be unreachable — `audio` is on the allowlist and takes no
		// subcommand — so a refusal means the allowlist moved under us.
		log.Printf("design audio: the verb service refused `audio` for %s/%s: %s", brandID, designID, res.Refused)
		return
	}
	if !res.Ok {
		// A CLI that could not read the project. Not a finding about the
		// film: a film whose audio cannot be measured is not a film with
		// quiet audio, and saying so would be a lie.
		log.Printf("design audio: `audio` failed for %s/%s (exit %d): %s",
			brandID, designID, res.ExitCode, firstLine(res.Stderr))
		return
	}
	if res.Truncated {
		// The text form of a four-track film is under a kilobyte against the
		// service's 32,768-character cap, so this means something unexpected
		// — and a truncated block would parse as a track with half its
		// numbers missing, which is worse than no answer.
		log.Printf("design audio: `audio` output for %s/%s was truncated; not measuring", brandID, designID)
		return
	}

	tracks := hfaudio.Parse(res.Stdout)
	findings := hfaudio.Findings(tracks, kindByElement(d))
	if len(findings) > maxStoredAudioFindings {
		findings = findings[:maxStoredAudioFindings]
	}

	stored := make([]trendlymodels.DesignAudioFinding, 0, len(findings))
	for _, f := range findings {
		stored = append(stored, trendlymodels.DesignAudioFinding{
			Code:             f.Code,
			ElementID:        f.ElementID,
			Kind:             f.Kind,
			File:             f.File,
			Message:          f.Message,
			AtS:              f.AtS,
			Clips:            f.Clips,
			TruePeakDBTP:     f.TruePeakDBTP,
			LUFS:             f.LUFS,
			AgainstElementID: f.AgainstElementID,
			AgainstLUFS:      f.AgainstLUFS,
		})
	}

	if err := trendlymodels.SetDesignAudioFindings(ctx, brandID, designID, stored); err != nil {
		log.Printf("design audio: could not store %d finding(s) for %s/%s: %v",
			len(stored), brandID, designID, err)
		mysentry.Capture(err, map[string]string{
			"op": "design.audio.store", "brandId": brandID, "designId": designID,
		})
		return
	}

	// One line per run, naming the measurement rather than only the count.
	// A warning the user disputes is settled by comparing this with what the
	// verb said, and a gate whose log says "2 findings" cannot settle it.
	log.Printf("design audio: %s/%s — %d track(s), %d finding(s) in %s%s",
		brandID, designID, len(tracks), len(stored), time.Since(started).Round(time.Millisecond),
		describeAudio(tracks))
	for _, f := range stored {
		log.Printf("design audio: %s/%s %s #%s: %s", brandID, designID, f.Code, f.ElementID, f.Message)
	}
}

// kindByElement is what the FILM says each of its audio elements is, keyed by
// the element id the verb prints.
//
// The verb guesses a role from the signal and gets voiceovers wrong — on two
// real dev films every voice track came back labelled `sfx` — so the kind
// comes from the design's own clips, which were parsed out of the project when
// it was written. Element ids are the join: the verb prints `#score`, the clip
// says elementId "score", kind "music".
func kindByElement(d *trendlymodels.Design) map[string]string {
	kinds := make(map[string]string, len(d.Clips))
	for _, c := range d.Clips {
		if c.ElementID == "" {
			continue
		}
		switch c.Kind {
		case hfaudio.KindVoice, hfaudio.KindMusic, hfaudio.KindSound:
			kinds[c.ElementID] = c.Kind
		}
	}
	return kinds
}

// describeAudio renders every track's own numbers for the log, so a run can be
// checked against the verb's output without re-running it.
func describeAudio(tracks []hfaudio.Track) string {
	var b strings.Builder
	for _, t := range tracks {
		b.WriteString("\n  #" + t.ElementID + " " + t.File)
		if t.LUFS != nil {
			fmt.Fprintf(&b, " loudness %.1f LUFS", *t.LUFS)
		}
		if t.TruePeakDBTP != nil {
			fmt.Fprintf(&b, ", true peak %.1f dBTP", *t.TruePeakDBTP)
		}
		if t.Clips > 0 {
			fmt.Fprintf(&b, ", clips %d× from %.3f", t.Clips, t.ClipsFromS)
		}
	}
	return b.String()
}

// firstLine keeps a CLI's stderr to one log line. The rest is a stack.
func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
