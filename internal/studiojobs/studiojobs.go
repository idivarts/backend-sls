// Package studiojobs is the async pipe for Design Studio work that cannot fit
// in an HTTP request.
//
// ── Why this exists ─────────────────────────────────────────────────────────
//
// API Gateway's integration timeout is 29 seconds and is NOT configurable. A
// director plan is one or two calls to a frontier reasoning model, each
// producing a whole storyboard as JSON, and it reliably takes longer: measured
// against the deployed dev stack it returned 504 at 30s on both a cold and a
// warm call, with no run stored, because the write happens after the planner
// answers.
//
// Raising the Lambda timeout cannot fix that — the gateway gives up first. So
// the request has to stop waiting. The pieces for that were already in place:
// a run is STORED rather than returned and forgotten, precisely so a person can
// read a storyboard and approve it later, and GET …/runs/:runId already exists
// to read one back.
//
// One queue with a discriminated `type`, not a queue per operation — the same
// shape as internal/socialsync, for the same reason: a new kind of studio job
// should be a new JobType and a worker case, not new infrastructure.
package studiojobs

import (
	"encoding/json"
	"os"
	"time"

	sqshandler "github.com/idivarts/backend-sls/pkg/sqs_handler"
)

// QueueEnv holds the studio job queue URL. Set on trendly_studio_apis in
// serverless.trendly.yml.
//
// ⚠️ Env vars there are PER FUNCTION. A missing URL here does not fail a
// deploy and does not raise an error at runtime — Enqueue returns
// queued=false — so the symptom would be a plan that sits in "planning"
// forever. JobQueued() exists so the caller can refuse up front instead.
const QueueEnv = "STUDIO_JOB_QUEUE_URL"

// JobType discriminates what the worker runs.
type JobType = string

const (
	// JobDirectorPlan asks the director for a plan and stores it on the run.
	JobDirectorPlan JobType = "director_plan"

	// JobSceneDesign writes ONE scene's HTML.
	//
	// It moved here for exactly the reason the package exists. A design is a
	// frontier model emitting a whole HTML document, and on dev it reliably
	// took 25–40s against a Lambda capped at 30 — three of five scenes in a
	// real run died at precisely 29.999s. Worse, the request context carries
	// that deadline, so the write that records the failure used an expired
	// context and was dropped: the scenes could not even say they had failed,
	// and sat at "Making…" indefinitely.
	//
	// No synchronous HTTP path can hold this work. The queue's worker has 900
	// seconds, which is an order of magnitude more than a design needs.
	JobSceneDesign JobType = "scene_design"

	// JobDesignAuthor writes a whole Design Studio v3 project: index.html and
	// one file per scene, as a Hyperframes project.
	//
	// Here for the same measured reason as the two above, only more so. A
	// scene design is one HTML document and took 25-40s; a v3 project is
	// several, and the first attempt against the 30s HTTP route returned 504
	// with nothing written. The queue's worker has 900 seconds.
	JobDesignAuthor JobType = "design_author"

	// JobDesignPrepare finishes a design that was edited rather than
	// authored: it resolves the media the project DECLARES but does not
	// have, and recaptures the stills.
	//
	// ── Why an edit needs this at all ────────────────────────────────────
	// A project asks for media by declaring it — `<audio data-media="bgm"
	// data-media-intent="warm, minimal, no vocals">` with no src — and a
	// later step fetches the real file and fills the src in. Authoring runs
	// that step. The AI chat's write did not, so a user who asked for music
	// got an <audio> element with nothing behind it: the model truthfully
	// said it had added the track, the file never existed, and the film
	// played in silence.
	//
	// Queued rather than done inline for the usual reason — fetching a
	// soundtrack is a provider call, and the turn should not hold the
	// socket open for it.
	JobDesignPrepare JobType = "design_prepare"

	// JobDesignClips re-derives a design's stored timeline from the project
	// in the bucket, once the preparation has finished rewriting it.
	//
	// ── Why it is a job and not a line of code somewhere ─────────────────
	// The clips are derived when the project is WRITTEN, and at that moment
	// the film only DECLARES its media — `<audio data-media="bgm">` with no
	// src — so the voiceover and the music are correctly read as pending.
	// The preparation then fetches the real files and writes the srcs into
	// index.html, in the worker, minutes later. Nothing re-derived the
	// clips, so a film sitting beside its own soundtrack kept a timeline
	// that said the media had never arrived.
	//
	// The parser lives in Go and the preparation lives in a TypeScript
	// worker, so the re-derivation cannot simply happen where the rewrite
	// does without a second copy of the rule that decides what "pending"
	// means — and a second copy of a rule in another language is how the
	// first version of this bug got written. Instead the backend comes back
	// for the finished project: this job waits for the preparation to
	// report, re-reads index.html and writes the timeline the film now has.
	//
	// It carries no spend and writes nothing when the film has not changed,
	// which is the normal case for a film with no declared media.
	JobDesignClips JobType = "design_clips"
)

// Message is the payload shape. BrandID, ContentID and StudioID are always
// required; the rest identifies the row the worker writes its answer to, and
// which one that is depends on the type — RunID for a plan, SceneID for a
// scene design. `Target` reports whether a message has the one it needs, so a
// malformed job is dropped rather than retried against nothing.
type Message struct {
	Type      JobType `json:"type"`
	BrandID   string  `json:"brandId"`
	ContentID string  `json:"contentId"`
	StudioID  string  `json:"studioId"`
	RunID     string  `json:"runId,omitempty"`
	SceneID   string  `json:"sceneId,omitempty"`

	// DesignID targets a Design Studio v3 design at
	// brands/{brandId}/designs/{designId}.
	//
	// ⚠️ A v3 design has NO contentId and NO studioId — that is the whole
	// point of v3 — so Target() cannot require them for this type. See the
	// note there.
	DesignID string `json:"designId,omitempty"`
	// Brief is what the user asked for, in their words.
	Brief string `json:"brief,omitempty"`

	// Images are the pictures the user attached to the message that asked
	// for the film, as URLs.
	//
	// ⚠️ They travel HERE rather than being described in the brief. A brief
	// is a string, so the only way a photograph could reach the authoring
	// job was for the model to write down what it saw — and a description
	// is what the media resolver answers with a stock search. Someone
	// uploaded their own face and got a stranger by the sea.
	Images []string `json:"images,omitempty"`

	// Attempt counts how many times this message has been re-queued while
	// waiting for something else to finish. Only JobDesignClips uses it.
	//
	// It rides on the message rather than being counted anywhere, because
	// SQS gives a delayed re-send and no state: the job that waits IS the
	// message, so what it knows has to travel with it. Bounded by the job
	// itself — a counter with no ceiling is a message that circles the
	// queue for ever.
	Attempt int `json:"attempt,omitempty"`
}

// Target reports whether the message names everything its type needs.
//
// ⚠️ Per type, deliberately. The first version required RunID for every
// message, which would have silently dropped every scene design: a regenerate
// of a hand-built scene has no run at all.
func (m Message) Target() bool {
	if m.BrandID == "" {
		return false
	}
	// ⚠️ The content/studio pair is checked PER TYPE, not up front.
	//
	// It used to be required for every message, which was already once the
	// cause of this comment: the first version required RunID for all of
	// them and would have dropped every scene design. A v3 design author job
	// has neither a contentId nor a studioId — a v3 design is a first-class
	// object — so hoisting that check back out would silently drop every one
	// of them, with the job vanishing into the queue and the design sitting
	// at "writing" for ever.
	switch m.Type {
	case JobDirectorPlan:
		return m.ContentID != "" && m.StudioID != "" && m.RunID != ""
	case JobSceneDesign:
		return m.ContentID != "" && m.StudioID != "" && m.SceneID != ""
	case JobDesignAuthor, JobDesignPrepare, JobDesignClips:
		return m.DesignID != ""
	default:
		return false
	}
}

// Configured reports whether a queue is available.
//
// Checked BEFORE the run row is written. Without it a missing env var would
// leave a row stuck in "planning" and a user watching a spinner that never
// resolves — the worst failure shape available, because it looks like slowness
// rather than breakage.
func Configured() bool { return os.Getenv(QueueEnv) != "" }

// Enqueue sends a job to the studio queue.
//
// Unlike socialsync.Enqueue there is no inline fallback: the whole point is
// that this work does not fit in the caller's request.
func Enqueue(msg Message) error { return EnqueueAfter(msg, 0) }

// EnqueueAfter sends a job the queue will not deliver for `delay`.
//
// For work that has to wait for something this process cannot watch — a
// preparation running in the render worker, which reports by writing the
// design document and talks to nothing here. Waiting in the handler would
// bill Lambda for sleeping and still lose the wait to a timeout; a delayed
// message costs nothing while it waits.
//
// ⚠️ SQS caps DelaySeconds at 900 (15 minutes), and a larger value is
// REJECTED rather than clamped. Clamped here so a caller asking for longer
// gets a late job instead of no job.
func EnqueueAfter(msg Message, delay time.Duration) error {
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	seconds := int64(delay.Seconds())
	if seconds < 0 {
		seconds = 0
	}
	if seconds > maxSQSDelaySeconds {
		seconds = maxSQSDelaySeconds
	}
	return sqshandler.SendToQueue(os.Getenv(QueueEnv), string(body), seconds)
}

// maxSQSDelaySeconds is the longest delay SQS accepts on a message.
const maxSQSDelaySeconds = 900
