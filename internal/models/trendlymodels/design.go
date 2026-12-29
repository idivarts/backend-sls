package trendlymodels

// A design, as Design Studio v3 understands it.
//
// ── Why this is a top-level collection ──────────────────────────────────────
// v1 and v2 stored a design under the content that owned it:
//
//	brands/{brandId}/contents/{contentId}/studios/{studioId}
//
// The content id was in the PATH, so a design could not exist without a
// content, could not be opened from the drawer, and could not outlive the
// content it was made for. v3 inverts that: a design is its own document and
// the link to a content is an optional FIELD.
//
//	brands/{brandId}/designs/{designId}   + ContentID "" | "<id>"
//
// That one change is what lets Design Studio sit in the Playground section of
// the drawer as a thing you open, rather than a mode you enter from a content.
//
// ⚠️ The delete path is where "independent" is easiest to break. Deleting a
// content must CLEAR ContentID on its designs, never delete them — see
// UnlinkDesignsFromContent. A cascade here would quietly restore the v2
// behaviour while the schema still claimed otherwise.
//
// ── Why the project lives in S3, not here ───────────────────────────────────
// A Hyperframes project is a directory — index.html, compositions/*.html and
// assets/ — not a document. Firestore holds the metadata, the render state and
// the pointer; the files live under ProjectPrefix in the render bucket. The
// worker materialises them into /project and runs the CLI there.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/iterator"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	firestoredb "github.com/idivarts/backend-sls/pkg/firebase/firestore"
)

// NOTE: the exported helpers are named Design* because content_design.go
// already owns Design* for the v2 content-scoped revisions. Both collections
// are alive until Phase 6 retires v2; the rename back to Design* belongs in
// that change, not before.
// ⚠️ THE COLLECTION ID `designs` IS SHARED WITH v2.
//
// v2 stores content-scoped revisions at
// brands/{brandId}/contents/{contentId}/designs/{revisionId} — the same
// collection id as this one. content_design.go ListStuckRenders runs a
// COLLECTION-GROUP query over `designs`, so it sees both kinds of document.
//
// Today that is harmless, by one detail: the sweep filters on
// `renderStartedAt < cutoff`, a v3 design has no such field, and a Firestore
// inequality skips documents where the field is absent. The path guard in
// that loop would skip them anyway.
//
// So do NOT add a `renderStartedAt` field here without giving v3 its own
// sweep. The moment it exists, v3 designs enter that query, get dropped by
// the path guard, and a stranded v3 render is invisible to the only thing
// that closes stranded renders — while the sweep still looks healthy.
// design_test.go asserts the field's absence so this cannot happen quietly.
const designsSubcollection = "designs"

// Render lifecycle values. Mirrored in shared-libs design.ts
// (DesignRenderStatus) — change both together.
//
// They lived in content_design.go, which is gone: the statuses outlived the
// v2 revision they were written for, because they describe a render and not
// a document.
const (
	DesignRenderQueued    = "queued"
	DesignRenderRendering = "rendering"
	DesignRenderDone      = "done"
	DesignRenderFailed    = "failed"
)

// Authoring lifecycle values, mirrored in the app.
const (
	// DesignPreviewFailureCheck marks a preparation that failed Hyperframes'
	// own gate — a defect in the film, which a rewrite can fix.
	DesignPreviewFailureCheck = "check"

	// DesignPreviewFailureMedia marks a film the gate was happy with whose
	// media could not be made: a voiceover the provider refused for credit,
	// a picture that would not fetch.
	//
	// ── Why it is a failure at all ──────────────────────────────────────
	// It used to be a warning, and warnings were never written anywhere. A
	// film whose voiceover was refused with 402 insufficient_credit
	// finished "successfully" and played in silence, with nothing on the
	// screen or in the chat saying why. That is the difference between a
	// tool that is broken and one that tells you what it could not do.
	//
	// ── And why it is NOT "check" ───────────────────────────────────────
	// awaitGateFindings rewrites the film on a check failure. Rewriting it
	// over an empty wallet would spend a frontier-model call on a fault the
	// film did not cause and cannot fix.
	DesignPreviewFailureMedia = "media"

	DesignAuthorQueued  = "queued"
	DesignAuthorWriting = "writing"
	DesignAuthorDone    = "done"
	DesignAuthorFailed  = "failed"
)

// Preview lifecycle values. The same four words as the other two lifecycles,
// so the app's status rules read the same way whichever is in flight.
const (
	DesignPreviewQueued  = "queued"
	DesignPreviewRunning = "running"
	DesignPreviewDone    = "done"
	DesignPreviewFailed  = "failed"
)

// Where a design is edited. See Design.Locality.
const (
	DesignLocalityWeb     = "web"
	DesignLocalityDesktop = "desktop"
)

// EditsLocked says whether the web may still change this design's PROJECT.
//
// The one test every project-mutating endpoint makes, in one place because
// the answer has to be the same in all of them: an edit the inspector
// refuses but the AI allows would let the two sides write the same film from
// opposite ends, and the loser's work would vanish into a revision nobody
// asked for.
//
// Deliberately NOT a test of who is asking. The person at the desktop is
// usually the same person at the browser, and letting them edit from both
// would not make the two copies agree — it is the SIDE that is locked, not
// the user. They take it back with a check-in, which is one click and says
// what it does.
func (d *Design) EditsLocked() bool {
	return d != nil && d.Locality == DesignLocalityDesktop
}

// BusyWith names the job that is still going and would rewrite this
// design's project, or returns empty when none is.
//
// ── Why a checkout waits for it ──────────────────────────────────────────
// These jobs do not only write status. MEDIA RESOLUTION REWRITES index.html
// IN THE WORKER — see hfproject/player.go, where that fact already caused
// one bug — so a preview or render that was queued before a checkout lands
// minutes later, in a Lambda with no idea a laptop now holds the film, and
// overwrites the very file the desktop pulled. The user would see their
// edits disappear with nothing to tell them why.
//
// The lock cannot fix this after the fact: the job is already running and
// nothing cancels it. So the checkout waits, and says what for.
func (d *Design) BusyWith() string {
	if d == nil {
		return ""
	}
	switch {
	case d.AuthorStatus == DesignAuthorQueued || d.AuthorStatus == DesignAuthorWriting:
		return "being written with AI"
	case d.PreviewStatus == DesignPreviewQueued || d.PreviewStatus == DesignPreviewRunning:
		return "being prepared"
	case d.RenderStatus == DesignRenderQueued || d.RenderStatus == DesignRenderRendering:
		return "rendering"
	}
	return ""
}

// CheckedOutLabel is the sentence the other side shows, or empty when the
// design is not checked out.
func (d *Design) CheckedOutLabel() string {
	if d == nil || !d.EditsLocked() {
		return ""
	}
	who := d.CheckedOutName
	if who == "" {
		who = "Someone"
	}
	where := d.CheckedOutDevice
	if where == "" {
		return who + " is editing this in Trendly Studio"
	}
	return who + " is editing this in Trendly Studio on " + where
}

// DesignScene is one clip of the film: a mounted composition with a place on
// the timeline. Mirrors hfproject.Scene, which parses it.
type DesignScene struct {
	ID         string `json:"id" firestore:"id"`
	Src        string `json:"src" firestore:"src"`
	StartMs    int    `json:"startMs" firestore:"startMs"`
	DurationMs int    `json:"durationMs" firestore:"durationMs"`
	TrackIndex int    `json:"trackIndex" firestore:"trackIndex"`
	TrackKind  string `json:"trackKind,omitempty" firestore:"trackKind,omitempty"`

	// Slide is how this scene exports on a SLIDES design: "still" (a PNG,
	// snapshotted at the END of the scene) or "motion" (an MP4 of its own time
	// range). Read from data-slide on the scene element; absent means still.
	//
	// ⚠️ It must be on the DOCUMENT before the export is queued, not computed
	// when the worker opens the project — the wallet charges a carousel the sum
	// of its motion slides' durations, and a charge that can only be computed
	// after the work has started is not a gate. See design_shape.go.
	//
	// Meaningless on a film or a still, and left empty there rather than
	// defaulted: "every scene of this film is a still slide" is not a fact
	// about a film.
	Slide string `json:"slide,omitempty" firestore:"slide,omitempty"`
}

// DesignClip is one thing on the timeline: a scene, a photograph, a
// voiceover, a music track, a caption track.
//
// Beside Scenes rather than replacing them. Scenes are the film's spine and
// a lot already reads them — the layer tree, the structure endpoint, the
// scene panel; clips are the timeline's own view, which needs the media and
// the captions too. See pkg/hfproject/clips.go.
type DesignClip struct {
	ElementID  string `json:"elementId" firestore:"elementId"`
	Kind       string `json:"kind" firestore:"kind"`
	TrackIndex int    `json:"trackIndex" firestore:"trackIndex"`
	// Authored is true when the FILM said which row this is on, rather
	// than the row being inferred from the kind.
	Authored   bool   `json:"authored,omitempty" firestore:"authored,omitempty"`
	StartMs    int    `json:"startMs" firestore:"startMs"`
	DurationMs int    `json:"durationMs" firestore:"durationMs"`
	Label      string `json:"label,omitempty" firestore:"label,omitempty"`
	Src        string `json:"src,omitempty" firestore:"src,omitempty"`
	// Pending is true when the film cannot play this clip yet — media asked
	// for and not fetched, or a caption track with no words. Mirrors
	// hfproject.Clip.Pending, which is where the rule is decided.
	Pending bool `json:"pending,omitempty" firestore:"pending,omitempty"`

	// ── The rest of the composition contract ────────────────────────────
	// Every field below mirrors hfproject.Clip, which is where each one is
	// explained. Do not add one here without adding it to hfdoc.Clips:
	// this struct is copied from that one FIELD BY FIELD, and a field added
	// to the parser and not to the copy is parsed, tested and then dropped
	// on the floor on its way to the document — which is exactly what
	// happened to all six of these the first time round.

	// MediaStartMs is the trim point INTO the file, not a position on the
	// timeline.
	MediaStartMs int `json:"mediaStartMs,omitempty" firestore:"mediaStartMs,omitempty"`
	// Volume is the gain; nil means the film did not say, which reads as 1,
	// while a present 0 is a deliberate silence.
	Volume *float64 `json:"volume,omitempty" firestore:"volume,omitempty"`
	// FadeInMs and FadeOutMs are anchored to this clip's own ends.
	FadeInMs  int `json:"fadeInMs,omitempty" firestore:"fadeInMs,omitempty"`
	FadeOutMs int `json:"fadeOutMs,omitempty" firestore:"fadeOutMs,omitempty"`
	// VolumeLane is the automation envelope that ducks a bed under a
	// voiceover. Capped by the parser; a summary, not the authority.
	VolumeLane []DesignVolumePoint `json:"volumeLane,omitempty" firestore:"volumeLane,omitempty"`
	// CompositionSrc is the nested composition a "composition" clip plays.
	CompositionSrc string `json:"compositionSrc,omitempty" firestore:"compositionSrc,omitempty"`
}

// DesignVolumePoint is one point on a clip's volume envelope. Ms is from the
// start of the CLIP, not of the film.
type DesignVolumePoint struct {
	Ms    int     `json:"ms" firestore:"ms"`
	Value float64 `json:"v" firestore:"v"`
}

// PreviewFrame is one still from the film, with where in it the frame is.
//
// TimeMs and not seconds: every other time on this document is milliseconds,
// and a filmstrip in a mixed unit sorts into the wrong order.
type PreviewFrame struct {
	URL    string `json:"url" firestore:"url"`
	TimeMs int    `json:"timeMs" firestore:"timeMs"`
}

// The render lifecycle strings are the ones content_design.go already owns
// (DesignRenderQueued / Rendering / Done / Failed), mirrored in shared-libs
// design.ts. They are reused rather than redeclared so v2 and v3 can never
// drift apart while both are alive.

// DesignFormat is the canvas. Hyperframes reads these off the root composition
// as data-width / data-height, and the render is produced at exactly this size
// — Phase 0 confirmed that changing them and re-rendering is all a reframe
// takes, because the scenes lay out in CSS rather than in fixed slots.
type DesignFormat struct {
	Width  int `json:"width" firestore:"width"`
	Height int `json:"height" firestore:"height"`
	FPS    int `json:"fps" firestore:"fps"`
}

type Design struct {
	ID   string `json:"id,omitempty" firestore:"-"`
	Name string `json:"name" firestore:"name"`

	// ContentID links this design to a content, or is empty when it stands on
	// its own. It decides where an export lands: set, the file is attached to
	// that content; empty, the design keeps its own media and is shared by
	// link. Nothing else about the design depends on it.
	ContentID string `json:"contentId,omitempty" firestore:"contentId,omitempty"`

	ManagerID string       `json:"managerId,omitempty" firestore:"managerId,omitempty"`
	Format    DesignFormat `json:"format" firestore:"format"`

	// Kind is what this design IS: a film, a still, or a carousel of slides.
	// See design_shape.go, which owns the three values and the derivations.
	//
	// ⚠️ EMPTY READS AS FILM. Every design made before this field existed is a
	// film and the zero value already says so, which is why there is no
	// backfill: NormalizeDesignKind is the only correct way to read it, and
	// comparing to DesignKindFilm directly gets the legacy case wrong.
	//
	// It is on the design rather than derived from the linked content because a
	// standalone design has no content to derive from, and because changing a
	// post's format must not silently change what its film is.
	Kind string `json:"kind,omitempty" firestore:"kind,omitempty"`

	// Exports is every file this design has produced, in publish order within
	// its cut. See DesignExport in design_shape.go for the contract.
	//
	// ⚠️ RenderURL below is still authoritative for the master cut's single
	// film, and stays so. Readers that know only about RenderURL — the publish
	// gate, the content page's film key, the v2 paths — keep working untouched;
	// this list is what the carousel and per-platform paths resolve through.
	Exports []DesignExport `json:"exports,omitempty" firestore:"exports,omitempty"`

	// Cuts is one root document per platform, each laid out to that platform's
	// own safe band at its own resolution. Format stays the MASTER cut.
	//
	// Bounded at five or six in practice and read on every read of the design,
	// so a list on the document rather than a subcollection. A design with no
	// linked post has none and is never offered any — see design_shape.go.
	Cuts []DesignCut `json:"cuts,omitempty" firestore:"cuts,omitempty"`

	// DurationMs is the film's length, read off the root composition's
	// data-duration when the project is written. It is here rather than
	// derived at render time because the WALLET needs it before the worker
	// ever opens the project — a charge that can only be computed after the
	// render has started is not a gate.
	DurationMs int `json:"durationMs,omitempty" firestore:"durationMs,omitempty"`

	// ProjectPrefix is the S3 key prefix holding the Hyperframes project
	// directory. Empty until the director has written one.
	//
	// It is also the REVISION POINTER: it names one of the entries in
	// Revisions, and moving it is what a restore does. See
	// design_revision.go.
	ProjectPrefix string `json:"projectPrefix,omitempty" firestore:"projectPrefix,omitempty"`

	// Revisions is the way back — every state this design's project has
	// been in, newest last, capped at MaxDesignRevisions.
	//
	// On the document rather than in a subcollection because the app
	// already subscribes to the document to draw the studio, so the list
	// arrives with everything else and needs no second read.
	Revisions []DesignRevision `json:"revisions,omitempty" firestore:"revisions,omitempty"`

	// RevisionCounter is how many revisions have ever been allocated. Not
	// len(Revisions), which is pruned — see AllocateDesignRevision for why
	// reusing a number would be worse than leaving a gap. Internal: the app
	// has no use for it.
	RevisionCounter int `json:"-" firestore:"revisionCounter,omitempty"`

	// Variables are the project's declared variables and their current values,
	// keyed by the id in data-composition-variables. This is the only part of
	// a design a phone is expected to edit, which is why it is a flat map here
	// rather than buried in the project files.
	Variables map[string]any `json:"variables,omitempty" firestore:"variables,omitempty"`

	// Authoring state, written by the async design_author job.
	//
	// Separate from the render lifecycle because they are different things
	// happening at different times: a design can be re-authored while its
	// last render is still the current file, and a user watching "writing"
	// needs to know which of the two is in flight.
	AuthorStatus string `json:"authorStatus,omitempty" firestore:"authorStatus,omitempty"`
	AuthorError  string `json:"authorError,omitempty" firestore:"authorError,omitempty"`

	// AuthorAttempt counts how many times this design has been written in the
	// current job, including the first.
	//
	// It exists because the job rewrites a film the gate refused, and a user
	// watching "writing" for the third time deserves to know that it is being
	// FIXED rather than that the first attempt is slow. It is also the only
	// record that an org's tokens went on more than one call.
	AuthorAttempt int `json:"authorAttempt,omitempty" firestore:"authorAttempt,omitempty"`

	// Scenes are the clips the root composition mounts, in timeline order,
	// as parsed from index.html when the project was written.
	//
	// Stored so the APP can draw a timeline and a layer tree. The project
	// itself is HTML in S3; without this the app would have to fetch and
	// parse several documents to know what the film is made of, and would
	// become a second implementation of that parsing — one free to disagree
	// with the renderer's.
	Scenes []DesignScene `json:"scenes,omitempty" firestore:"scenes,omitempty"`

	// Clips is the timeline: every timed thing in the film, on its row.
	Clips []DesignClip `json:"clips,omitempty" firestore:"clips,omitempty"`

	// PreviewURL is a page that PLAYS this design live, before any render:
	// Hyperframes' own player over the project's own HTML. Written when the
	// project is written, because it is a function of the project.
	PreviewURL string `json:"previewUrl,omitempty" firestore:"previewUrl,omitempty"`

	// Brief is what the user asked for, in their own words, kept so the app
	// can show it back to them.
	//
	// Without it, reopening a design offers "Rewrite with AI" over an empty
	// box: the user cannot see what this film was asked to be, and a rewrite
	// starts from nothing while looking like it starts from something. The
	// brief is also the only record of the user's intent once the model's
	// output has replaced it, which is what makes a revision possible at all.
	Brief string `json:"brief,omitempty" firestore:"brief,omitempty"`

	// Preview state: still frames across the film, so the user can SEE their
	// design before paying to render it.
	//
	// Separate from the render lifecycle on purpose. A preview is cheap and
	// repeatable, a render is neither, and the whole point of this pair is
	// that one comes before the other: Hyperframes' own loop snapshots at
	// step 3 and renders at step 5, because "passing checks alone is not a
	// reason to render". Without this the first time anyone sees their film is
	// after the tokens are gone.
	PreviewStatus   string  `json:"previewStatus,omitempty" firestore:"previewStatus,omitempty"`
	PreviewProgress float64 `json:"previewProgress,omitempty" firestore:"previewProgress,omitempty"`
	PreviewError    string  `json:"previewError,omitempty" firestore:"previewError,omitempty"`

	// PreviewFailure says what KIND of failure PreviewError describes, and
	// PreviewFindings carries every finding behind it.
	//
	// Written by the worker, read by the authoring job. PreviewError is a
	// sentence for a person; this pair is the part a program can act on. Only
	// DesignPreviewFailureCheck means the gate measured a defect in the film
	// itself — anything else is infrastructure, and rewriting the film would
	// spend the org's tokens on a fault the film did not cause.
	PreviewFailure  string         `json:"previewFailure,omitempty" firestore:"previewFailure,omitempty"`
	PreviewFindings []string       `json:"previewFindings,omitempty" firestore:"previewFindings,omitempty"`
	PreviewFrames   []PreviewFrame `json:"previewFrames,omitempty" firestore:"previewFrames,omitempty"`
	PreviewedAt     int64          `json:"previewedAt,omitempty" firestore:"previewedAt,omitempty"`

	// CheckWarnings is what Hyperframes' gate said about a film it did NOT
	// refuse, and CheckedPrefix is the revision those sentences describe.
	//
	// The gate raises errors and warnings. An error stops the render and is
	// written as RenderError, so the user reads it. The warnings were only
	// ever logged — so "the avatar clip is 4.08s in a 6s slot", which means
	// the last two seconds of a talking head are a frozen frame, reached
	// CloudWatch and not the person who would have fixed it.
	//
	// ⚠️ CheckedPrefix is load-bearing, not provenance. These sentences
	// describe ONE revision, every edit allocates a new one (design_revision.go),
	// and the gate has not run on it yet — so the app shows them only while
	// this equals ProjectPrefix. It also separates "checked, nothing to say"
	// (equal, no warnings) from "never checked" (empty, or another revision's),
	// which a timestamp could not tell apart across an edit.
	//
	// Written by the render worker on BOTH success paths: the preview runs the
	// same gate on the same revision, and its warnings arrive before the user
	// has paid for anything.
	CheckWarnings []string `json:"checkWarnings,omitempty" firestore:"checkWarnings,omitempty"`
	CheckedPrefix string   `json:"checkedPrefix,omitempty" firestore:"checkedPrefix,omitempty"`

	// Score is the judged quality of the film, as the shared rubric produces
	// it. Written by the scorer, read by the app; opaque here on purpose, so
	// this package does not depend on the AI package that owns the shape.
	Score    map[string]any `json:"score,omitempty" firestore:"score,omitempty"`
	ScoredAt int64          `json:"scoredAt,omitempty" firestore:"scoredAt,omitempty"`

	// Render state. Progress and failure live on the document rather than in
	// the request, so a render survives a page reload or a locked phone — the
	// worker keeps going and the app re-reads this.
	RenderStatus   string  `json:"renderStatus,omitempty" firestore:"renderStatus,omitempty"`
	RenderProgress float64 `json:"renderProgress,omitempty" firestore:"renderProgress,omitempty"`
	RenderError    string  `json:"renderError,omitempty" firestore:"renderError,omitempty"`

	// ChargedTokens is what the wallet paid for the render currently recorded
	// here, and it is the ONLY record of that debt.
	//
	// The charge happens in the API before the work is queued, so the wallet
	// cannot be raced. The failure happens in the worker, minutes later, in a
	// TypeScript process with no access to the Go wallet code. Without this
	// field there is nothing linking the two: a render that dies in the worker
	// has taken the user's tokens and left no trace of how many. That is not
	// hypothetical — a GSAP bug of ours burned 1981 tokens on dev and produced
	// nothing.
	//
	// It is cleared by ClaimDesignRefund when the debt is repaid, and WRITTEN
	// DOWN by ClaimDesignPartialRefund when only part of it is, so a non-zero
	// value here means "still owed", not "was once charged".
	ChargedTokens int64 `json:"chargedTokens,omitempty" firestore:"chargedTokens,omitempty"`

	// ChargedBillableMs is the film that charge was computed from: the summed
	// duration of the export plan's MOTION items, which for a plain film is
	// the whole timeline and for a photograph is nothing at all.
	//
	// It exists so a PARTIAL failure can be apportioned. Slide 4 of 6 failing
	// has to give back slides 4-6 and keep the charge for 1-3, and "what
	// fraction of this charge was slides 4-6" is unanswerable from a token
	// total alone. Recorded with the charge rather than re-derived at refund
	// time, because the document can be edited in between and the denominator
	// must be the one the user was actually charged against.
	//
	// Zero with a non-zero charge means "no denominator": a design charged
	// before this field existed, or one priced at the film curve's floor
	// because nobody could measure it. PlanDesignRefund treats that as
	// unapportionable and gives back what is left, which is the only reading
	// that cannot short-change the user.
	ChargedBillableMs int `json:"chargedBillableMs,omitempty" firestore:"chargedBillableMs,omitempty"`

	// RefundedBillableMs is how much of ChargedBillableMs has already been
	// repaid, and it is what makes the refund path idempotent.
	//
	// ⚠️ A refund claim must be repeatable without paying twice. A desktop
	// that reports a partial failure, loses the response and reports it again
	// is ordinary; so is two retries racing. The claim transaction pays only
	// for film not already counted here, so the second report pays nothing
	// and a LATER, larger failure pays only the difference.
	RefundedBillableMs int `json:"refundedBillableMs,omitempty" firestore:"refundedBillableMs,omitempty"`

	RenderURL  string `json:"renderUrl,omitempty" firestore:"renderUrl,omitempty"`
	PosterURL  string `json:"posterUrl,omitempty" firestore:"posterUrl,omitempty"`
	RenderedAt int64  `json:"renderedAt,omitempty" firestore:"renderedAt,omitempty"`
	// RenderStartedAt is when the render was queued, and it exists for one
	// reader: the stuck-render sweep.
	//
	// ⚠️ It was deliberately ABSENT until v2 was retired, and a test enforced
	// that. v2 stored its revisions under the same collection id —
	// brands/{b}/contents/{c}/designs/{r} — and swept them with a
	// COLLECTION-GROUP query filtered on exactly this field. A Firestore
	// inequality skips documents where the field is missing, so its absence
	// was the only thing keeping v3 documents out of a sweep that would have
	// dropped them on its path guard, leaving a stranded v3 render invisible
	// while the sweep reported healthy.
	//
	// v2 is gone, the collection id is v3's alone, and ListStuckDesignRenders
	// below is the sweep that answers for these documents.
	RenderStartedAt int64 `json:"renderStartedAt,omitempty" firestore:"renderStartedAt,omitempty"`

	// ── Where this design is edited right now ────────────────────────────
	//
	// Locality says which side may WRITE the project. Empty or
	// DesignLocalityWeb is the default and what every design made before
	// design sync is: the web and mobile apps own it. DesignLocalityDesktop
	// means someone has checked it out onto their own computer, where the
	// files are edited directly and the web copy is a snapshot of the last
	// push.
	//
	// ⚠️ It governs the PROJECT, not the render lifecycle. A checked-out
	// design still renders, still scores, and is still swept by
	// ListStuckDesignRenders — those read and write render state, which the
	// desktop never touches. Locking them too would mean a render queued
	// before a checkout could never be marked failed, and the design would
	// read as "rendering" for as long as the laptop stayed shut. See
	// EditsLocked, which is the test every project-mutating endpoint makes.
	Locality string `json:"locality,omitempty" firestore:"locality,omitempty"`

	// CheckedOutBy is the manager who holds it, CheckedOutName what to call
	// them on the other side, and CheckedOutAt when they took it.
	//
	// The name is stored rather than looked up because the sentence the web
	// shows — "Rahul is editing this on their computer" — has to render from
	// the design document alone, which is all the studio subscribes to.
	// Reading a second document to draw a banner would make every design
	// screen wait on a lookup that is almost always for themselves.
	CheckedOutBy     string `json:"checkedOutBy,omitempty" firestore:"checkedOutBy,omitempty"`
	CheckedOutName   string `json:"checkedOutName,omitempty" firestore:"checkedOutName,omitempty"`
	CheckedOutDevice string `json:"checkedOutDevice,omitempty" firestore:"checkedOutDevice,omitempty"`
	CheckedOutAt     int64  `json:"checkedOutAt,omitempty" firestore:"checkedOutAt,omitempty"`

	CreatedAt int64 `json:"createdAt,omitempty" firestore:"createdAt,omitempty"`
	UpdatedAt int64 `json:"updatedAt,omitempty" firestore:"updatedAt,omitempty"`
}

func designsCollection(brandID string) *firestore.CollectionRef {
	return firestoredb.Client.Collection("brands").Doc(brandID).Collection(designsSubcollection)
}

func designDoc(brandID, designID string) *firestore.DocumentRef {
	return designsCollection(brandID).Doc(designID)
}

func nowMs() int64 { return time.Now().UnixMilli() }

// CreateDesign writes a new design and returns its generated id. contentID may
// be empty: that is a standalone design, not an error.
func CreateDesign(ctx context.Context, brandID string, d *Design) (string, error) {
	if brandID == "" {
		return "", fmt.Errorf("CreateDesign: empty brandID")
	}
	if d == nil {
		return "", fmt.Errorf("CreateDesign: nil design")
	}
	if d.Format.Width <= 0 || d.Format.Height <= 0 {
		return "", fmt.Errorf("CreateDesign: format must have a positive width and height")
	}
	if d.Format.FPS <= 0 {
		d.Format.FPS = 30
	}
	if d.CreatedAt == 0 {
		d.CreatedAt = nowMs()
	}
	d.UpdatedAt = nowMs()

	ref, _, err := designsCollection(brandID).Add(ctx, d)
	if err != nil {
		return "", fmt.Errorf("CreateDesign: %w", err)
	}
	d.ID = ref.ID
	return ref.ID, nil
}

// GetDesign reads one design. A missing document returns a nil Design and a
// nil error, so callers can tell "not there" from "the read failed".
func GetDesign(ctx context.Context, brandID, designID string) (*Design, error) {
	if brandID == "" || designID == "" {
		return nil, fmt.Errorf("GetDesign: empty brandID or designID")
	}
	snap, err := designDoc(brandID, designID).Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, nil
		}
		return nil, fmt.Errorf("GetDesign: %w", err)
	}
	var d Design
	if err := snap.DataTo(&d); err != nil {
		return nil, fmt.Errorf("GetDesign: decode: %w", err)
	}
	d.ID = snap.Ref.ID
	return &d, nil
}

// ListDesignsForContent returns the designs linked to one content, newest
// first.
//
// ⚠️ This is the query behind the composite index on (contentId, updatedAt
// desc) in BOTH firestore.indexes.json and firestore.indexes.enterprise.json.
// Indexed in only one of them, it hard-errors on dev or silently full-scans on
// prod Enterprise.
func ListDesignsForContent(ctx context.Context, brandID, contentID string, limit int) ([]Design, error) {
	if brandID == "" || contentID == "" {
		return nil, fmt.Errorf("ListDesignsForContent: empty brandID or contentID")
	}
	if limit <= 0 {
		limit = 50
	}
	snaps, err := designsCollection(brandID).
		Where("contentId", "==", contentID).
		OrderBy("updatedAt", firestore.Desc).
		Limit(limit).
		Documents(ctx).GetAll()
	if err != nil {
		return nil, fmt.Errorf("ListDesignsForContent: %w", err)
	}
	return decodeDesigns(snaps)
}

// ListDesigns returns the brand's designs, newest first — what the Design
// Studio index screen shows, linked or not.
func ListDesigns(ctx context.Context, brandID string, limit int) ([]Design, error) {
	if brandID == "" {
		return nil, fmt.Errorf("ListDesigns: empty brandID")
	}
	if limit <= 0 {
		limit = 50
	}
	snaps, err := designsCollection(brandID).
		OrderBy("updatedAt", firestore.Desc).
		Limit(limit).
		Documents(ctx).GetAll()
	if err != nil {
		return nil, fmt.Errorf("ListDesigns: %w", err)
	}
	return decodeDesigns(snaps)
}

func decodeDesigns(snaps []*firestore.DocumentSnapshot) ([]Design, error) {
	out := make([]Design, 0, len(snaps))
	for _, snap := range snaps {
		var d Design
		if err := snap.DataTo(&d); err != nil {
			return nil, fmt.Errorf("decodeDesigns: %s: %w", snap.Ref.ID, err)
		}
		d.ID = snap.Ref.ID
		out = append(out, d)
	}
	return out, nil
}

// UpdateDesign applies a partial update. Callers pass firestore.Update values
// so a field nobody touched is never rewritten; updatedAt is always stamped.
func UpdateDesign(ctx context.Context, brandID, designID string, updates []firestore.Update) error {
	if brandID == "" || designID == "" {
		return fmt.Errorf("UpdateDesign: empty brandID or designID")
	}
	updates = append(updates, firestore.Update{Path: "updatedAt", Value: nowMs()})
	if _, err := designDoc(brandID, designID).Update(ctx, updates); err != nil {
		return fmt.Errorf("UpdateDesign: %w", err)
	}
	return nil
}

// UnlinkDesignsFromContent clears contentId on every design that pointed at a
// content, and is what a content delete calls INSTEAD of deleting them.
//
// This function is the whole of "a design is independent" as far as the data
// is concerned. If a future content-delete path stops calling it, designs
// start disappearing with their content again and nothing will fail loudly.
func UnlinkDesignsFromContent(ctx context.Context, brandID, contentID string) (int, error) {
	if brandID == "" || contentID == "" {
		return 0, fmt.Errorf("UnlinkDesignsFromContent: empty brandID or contentID")
	}
	snaps, err := designsCollection(brandID).
		Where("contentId", "==", contentID).
		Documents(ctx).GetAll()
	if err != nil {
		return 0, fmt.Errorf("UnlinkDesignsFromContent: %w", err)
	}
	unlinked := 0
	for _, snap := range snaps {
		_, err := snap.Ref.Update(ctx, []firestore.Update{
			{Path: "contentId", Value: firestore.Delete},
			{Path: "updatedAt", Value: nowMs()},
		})
		if err != nil {
			return unlinked, fmt.Errorf("UnlinkDesignsFromContent: %s: %w", snap.Ref.ID, err)
		}
		unlinked++
	}
	return unlinked, nil
}

// MarkDesignRenderQueued moves a design into the render lifecycle and clears
// the previous attempt's error, so a retry does not show the old failure while
// the new one runs.
func MarkDesignRenderQueued(ctx context.Context, brandID, designID string) error {
	return UpdateDesign(ctx, brandID, designID, []firestore.Update{
		{Path: "renderStatus", Value: DesignRenderQueued},
		{Path: "renderProgress", Value: 0},
		{Path: "renderError", Value: firestore.Delete},
		// Stamped HERE, at queue time, not when a worker picks the job up.
		// The second way a render strands is that it never starts at all — a
		// container that dies before it can parse its input has nothing to
		// report with and has not written to this document — so the only
		// clock the sweep can trust is the one set by the thing doing the
		// queueing.
		{Path: "renderStartedAt", Value: nowMs()},
	})
}

// ListStuckDesignRenders finds designs sitting in `status` since before
// `cutoffMs`, so the reconcile cron can close them.
//
// Both unfinished statuses can strand a design, for different reasons:
//
//	"rendering" — a worker picked the job up and then vanished: killed after
//	              its last Spot retry, OOM, a timeout.
//	"queued"    — the job never started at all. Nothing in the pipeline has
//	              written to the document, so only this sweep can close it.
//
// Without it such a design stays unfinished for ever: the studio shows a
// spinner nobody can cancel, and the publish gate waits for a job that is
// never coming back.
//
// A collection-group query over `designs`, which is now v3's alone — the
// reason this function could not exist while v2 shared the id.
func ListStuckDesignRenders(ctx context.Context, status string, cutoffMs int64, limit int) ([]StuckDesignRender, error) {
	q := firestoredb.Client.CollectionGroup(designsSubcollection).
		Where("renderStatus", "==", status).
		Where("renderStartedAt", "<", cutoffMs)
	if limit > 0 {
		q = q.Limit(limit)
	}
	iter := q.Documents(ctx)
	defer iter.Stop()

	out := []StuckDesignRender{}
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return out, err
		}
		// brands/{brandId}/designs/{designId} — anything else sharing this
		// collection id is not ours to close.
		parts := strings.Split(doc.Ref.Path, "/documents/")
		if len(parts) != 2 {
			continue
		}
		seg := strings.Split(parts[1], "/")
		if len(seg) != 4 || seg[0] != "brands" || seg[2] != designsSubcollection {
			continue
		}
		out = append(out, StuckDesignRender{BrandID: seg[1], DesignID: seg[3]})
	}
	return out, nil
}

// StuckDesignRender identifies a design whose render never reported back.
type StuckDesignRender struct {
	BrandID  string
	DesignID string
}

// SetDesignCharge records what the wallet just paid for this render, and the
// film that price was computed from, so a failure in the worker — total or
// partial — can be repaid later.
//
// `billableMs` is the export plan's summed motion, zero for a photograph.
// Stored beside the token figure because a partial refund needs a denominator
// (see Design.ChargedBillableMs) and the document may be edited before the
// failure arrives.
//
// ⚠️ The previous attempt's repayment record is CLEARED with it. Without that
// a design refunded once would carry its old RefundedBillableMs into the next
// charge, and the next partial failure would pay out against a figure from a
// render that is already settled.
//
// Bypasses UpdateDesign for the same reason the progress writer does:
// this is render bookkeeping, not an edit, and it must not reorder the list
// someone is reading.
func SetDesignCharge(ctx context.Context, brandID, designID string, tokens int64, billableMs int) error {
	if brandID == "" || designID == "" {
		return fmt.Errorf("SetDesignCharge: empty brandID or designID")
	}
	var billable any = billableMs
	if billableMs <= 0 {
		billable = firestore.Delete
	}
	_, err := designDoc(brandID, designID).Update(ctx, []firestore.Update{
		{Path: "chargedTokens", Value: tokens},
		{Path: "chargedBillableMs", Value: billable},
		{Path: "refundedBillableMs", Value: firestore.Delete},
	})
	if err != nil {
		return fmt.Errorf("SetDesignCharge: %w", err)
	}
	return nil
}

// ClearDesignCharge forgets a debt that has been settled in the same request
// that incurred it.
//
// What a render charged and then failed to start calls. The charge is handed
// straight back by the caller, so leaving the record behind would have the
// next retry claim it a second time — paying the user twice for one render,
// which is the mirror of the under-payment this whole file exists to stop.
func ClearDesignCharge(ctx context.Context, brandID, designID string) error {
	if brandID == "" || designID == "" {
		return fmt.Errorf("ClearDesignCharge: empty brandID or designID")
	}
	_, err := designDoc(brandID, designID).Update(ctx, designChargeCleared())
	if err != nil {
		return fmt.Errorf("ClearDesignCharge: %w", err)
	}
	return nil
}

// designChargeCleared is the three-field erasure both the in-request refund
// and a fully-claimed debt write. One list, so the two cannot drift: a cleared
// token figure next to a surviving billable figure would apportion the NEXT
// charge against the last one's film.
func designChargeCleared() []firestore.Update {
	return []firestore.Update{
		{Path: "chargedTokens", Value: firestore.Delete},
		{Path: "chargedBillableMs", Value: firestore.Delete},
		{Path: "refundedBillableMs", Value: firestore.Delete},
	}
}

// ClaimDesignRefund takes ownership of a failed render's unpaid debt,
// returning how many tokens the caller must now give back.
//
// ⚠️ THE CLEAR AND THE READ ARE ONE TRANSACTION, and that is the whole point.
// The obvious version — read chargedTokens, refund, then clear — double-pays
// whenever two retries overlap, which is exactly what an impatient user does
// to a design that just failed. Here the transaction hands the debt to ONE
// caller: the second gets 0 and refunds nothing.
//
// So a caller must refund precisely what it is handed. Dropping the value on
// the floor loses the user their tokens for good, because the record is gone.
//
// Returns 0 when the design is missing, has no debt, or is not in a failed
// state — a render still in flight has not failed yet, and refunding it would
// pay for work that is about to succeed.
//
// This is the WHOLE remaining debt, which is right for the one caller it has:
// a retry. The attempt is being redone from scratch, every slide of it, so
// charging for the last attempt as well would have the user pay twice for the
// same carousel. For a failure that delivered PART of what was asked for, see
// ClaimDesignPartialRefund.
func ClaimDesignRefund(ctx context.Context, brandID, designID string) (int64, error) {
	return claimDesignRefund(ctx, brandID, designID, "ClaimDesignRefund", 0, true)
}

// ClaimDesignPartialRefund takes ownership of the part of a failed export's
// debt that belongs to film which never arrived.
//
// ⚠️ THE CASE THIS EXISTS FOR: slide 4 of 6 fails. Slides 1-3 are real files
// the renderer produced and the user has them; slides 4-6 do not exist. The
// refund is slides 4-6's share of the charge — not the whole carousel, which
// would give three finished slides away, and not nothing, which is what used
// to happen while the export threw its landed files on the floor.
//
// `unbilledMs` is the summed MOTION duration of the planned items that did not
// land, which the caller computes from the same plan the charge was computed
// from (design.UndeliveredBillableMs). A still that failed contributes zero,
// because a still was charged zero — the photograph is missing and the user
// paid nothing for it, so there is nothing to give back.
//
// Returns what the caller must now hand to the wallet, and like
// ClaimDesignRefund that value MUST be refunded: the transaction has already
// written the debt down, so dropping it loses the user their tokens for good.
//
// Safe to call twice with the same figure — the second call returns 0. See
// PlanDesignRefund for why, and for why a larger failure reported later pays
// only the difference.
func ClaimDesignPartialRefund(ctx context.Context, brandID, designID string, unbilledMs int) (int64, error) {
	if unbilledMs <= 0 {
		// Nothing of the film is missing, so nothing of the charge is owed.
		// Answered without a transaction: an all-stills carousel reports a
		// partial failure with nothing billable in it, and that must not cost
		// a document write.
		return 0, nil
	}
	return claimDesignRefund(ctx, brandID, designID, "ClaimDesignPartialRefund", unbilledMs, false)
}

// claimDesignRefund is the transaction both claims share.
//
// ⚠️ THE DECISION AND THE WRITE ARE ONE TRANSACTION, and that is the whole
// point. The obvious version — read the debt, refund, then write it down —
// double-pays whenever two claims overlap, which is exactly what an impatient
// user does to a design that just failed. Here the transaction hands each
// claim only what is left; the loser gets 0 and refunds nothing.
//
// What it pays out is decided by PlanDesignRefund, which is pure and tested
// against the cases that matter — a repeat claim, a growing failure, a design
// with no recorded denominator — none of which can be exercised through a
// Firestore in a unit test.
func claimDesignRefund(ctx context.Context, brandID, designID, caller string, unbilledMs int, whole bool) (int64, error) {
	if brandID == "" || designID == "" {
		return 0, nil
	}
	ref := designDoc(brandID, designID)
	var owed int64

	err := firestoredb.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		owed = 0
		snap, err := tx.Get(ref)
		if err != nil {
			if status.Code(err) == codes.NotFound {
				return nil
			}
			return err
		}
		var d Design
		if err := snap.DataTo(&d); err != nil {
			return err
		}
		claim := PlanDesignRefund(&d, unbilledMs, whole)
		if claim.Tokens <= 0 {
			return nil
		}
		owed = claim.Tokens
		if claim.OwedAfter <= 0 {
			// Settled in full: the three fields go together, because a
			// surviving billable figure would apportion the next charge
			// against this render's film.
			return tx.Update(ref, designChargeCleared())
		}
		return tx.Update(ref, []firestore.Update{
			{Path: "chargedTokens", Value: claim.OwedAfter},
			{Path: "refundedBillableMs", Value: claim.RefundedMsAfter},
		})
	})
	if err != nil {
		return 0, fmt.Errorf("%s: %w", caller, err)
	}
	return owed, nil
}

// MarkDesignPreviewQueued starts a preview run.
//
// The old frames are cleared with it. A filmstrip left over from the previous
// version of the design, sitting next to a spinner, is the user approving
// something that is no longer what would render.
func MarkDesignPreviewQueued(ctx context.Context, brandID, designID string) error {
	return UpdateDesign(ctx, brandID, designID, []firestore.Update{
		{Path: "previewStatus", Value: DesignPreviewQueued},
		{Path: "previewProgress", Value: 0},
		{Path: "previewError", Value: firestore.Delete},
		{Path: "previewFrames", Value: firestore.Delete},
		// With the error, not separately. A run that starts while the last
		// run's findings are still on the document is one the authoring job
		// could read as a fresh gate failure.
		{Path: "previewFailure", Value: firestore.Delete},
		{Path: "previewFindings", Value: firestore.Delete},
	})
}

// SetDesignPreviewProgress is the worker ticking as frames are captured.
// Like the render's, it bypasses UpdateDesign so a preview in flight does
// not keep rewriting updatedAt and reordering the list someone is reading.
func SetDesignPreviewProgress(ctx context.Context, brandID, designID string, fraction float64) error {
	if brandID == "" || designID == "" {
		return fmt.Errorf("SetDesignPreviewProgress: empty brandID or designID")
	}
	if fraction < 0 {
		fraction = 0
	}
	if fraction > 1 {
		fraction = 1
	}
	_, err := designDoc(brandID, designID).Update(ctx, []firestore.Update{
		{Path: "previewStatus", Value: DesignPreviewRunning},
		{Path: "previewProgress", Value: fraction},
	})
	if err != nil {
		return fmt.Errorf("SetDesignPreviewProgress: %w", err)
	}
	return nil
}

// SetDesignPreviewFrames records a finished filmstrip.
func SetDesignPreviewFrames(ctx context.Context, brandID, designID string, frames []PreviewFrame) error {
	if len(frames) == 0 {
		// An empty filmstrip marked done would read as "your design is blank".
		return MarkDesignPreviewFailed(ctx, brandID, designID,
			"We could not capture any frames from this design.")
	}
	return UpdateDesign(ctx, brandID, designID, []firestore.Update{
		{Path: "previewStatus", Value: DesignPreviewDone},
		{Path: "previewProgress", Value: 1},
		{Path: "previewFrames", Value: frames},
		{Path: "previewError", Value: firestore.Delete},
		{Path: "previewFailure", Value: firestore.Delete},
		{Path: "previewFindings", Value: firestore.Delete},
		{Path: "previewedAt", Value: nowMs()},
	})
}

// MarkDesignPreviewFailed records a failure with a sentence the user reads.
func MarkDesignPreviewFailed(ctx context.Context, brandID, designID, reason string) error {
	if reason == "" {
		reason = "We could not preview this design. Please try again."
	}
	return UpdateDesign(ctx, brandID, designID, []firestore.Update{
		{Path: "previewStatus", Value: DesignPreviewFailed},
		{Path: "previewError", Value: reason},
		// This path is only ever reached for OUR failures — a dispatch that
		// did not land, a filmstrip with no frames. None of them is a defect
		// in the film, so the gate marks come off: leaving them would have
		// the authoring job rewrite a film that was never refused.
		{Path: "previewFailure", Value: firestore.Delete},
		{Path: "previewFindings", Value: firestore.Delete},
	})
}

// SetDesignRenderProgress is called by the worker as frames land.
// ⚠️ This deliberately does NOT go through UpdateDesign, because that
// stamps updatedAt — and updatedAt is the key ListDesigns sorts on. A
// render reports progress many times over, so routing it through the normal
// update would make a rendering design climb to the top of the index list
// again and again while someone is reading it, and rewrite the sort key for
// every live subscriber on each tick. Progress is render state, not an edit.
func SetDesignRenderProgress(ctx context.Context, brandID, designID string, fraction float64) error {
	if brandID == "" || designID == "" {
		return fmt.Errorf("SetDesignRenderProgress: empty brandID or designID")
	}
	if fraction < 0 {
		fraction = 0
	}
	if fraction > 1 {
		fraction = 1
	}
	_, err := designDoc(brandID, designID).Update(ctx, []firestore.Update{
		{Path: "renderStatus", Value: DesignRenderRendering},
		{Path: "renderProgress", Value: fraction},
	})
	if err != nil {
		return fmt.Errorf("SetDesignRenderProgress: %w", err)
	}
	return nil
}

// SetDesignRenderResult records a finished render.
//
// An empty posterURL writes NOTHING, rather than an empty string. Not every
// renderer produces a poster — Trendly Studio renders on someone's own
// machine and has only the film — and `posterUrl: ""` is not "no poster",
// it is a poster at the empty address: the app reads it as a thumbnail and
// draws a broken one. Leaving the key alone also keeps a poster an earlier
// render did produce, which is what the Node worker does with the same
// field (services/render-worker → setDesignV3Result).
func SetDesignRenderResult(ctx context.Context, brandID, designID, url, posterURL string) error {
	updates := []firestore.Update{
		{Path: "renderStatus", Value: DesignRenderDone},
		{Path: "renderProgress", Value: 1},
		{Path: "renderUrl", Value: url},
		{Path: "renderedAt", Value: nowMs()},
		{Path: "renderError", Value: firestore.Delete},
		// ⚠️ THE DEBT IS SETTLED BY DELIVERY. A delivered render owes nothing,
		// so the record of its charge must not outlive it.
		//
		// It used to. `chargedTokens` was written when the wallet was deducted
		// and cleared only by a refund claim, so a design that rendered
		// SUCCESSFULLY kept a standing debt for ever — and anything that could
		// claim against it was handing back money for work the user already
		// has. That is how a short-export report could be pointed at a
		// finished film and refund the whole charge while the film, the post
		// and its attachments all stayed exactly where they were.
		//
		// Cleared here, on the one write that means "the work arrived".
		//
		// Safe against a double charge because nothing re-renders a delivered
		// design without being asked: the publish gate returns early on
		// `target.RenderURL != ""` (render_gate.go) and so never reaches the
		// charge, and RenderDesign only charges again under an explicit
		// `force`, which IS a new render. A FAILED render keeps its record —
		// only this done-write clears it — so the retry refund still works.
		{Path: "chargedTokens", Value: firestore.Delete},
		{Path: "chargedBillableMs", Value: firestore.Delete},
		{Path: "refundedBillableMs", Value: firestore.Delete},
	}
	if posterURL != "" {
		updates = append(updates, firestore.Update{Path: "posterUrl", Value: posterURL})
	}
	return UpdateDesign(ctx, brandID, designID, updates)
}

// MarkDesignRenderFailed records a failure with a reason the app can show.
func MarkDesignRenderFailed(ctx context.Context, brandID, designID, reason string) error {
	if reason == "" {
		reason = "The render failed."
	}
	return UpdateDesign(ctx, brandID, designID, []firestore.Update{
		{Path: "renderStatus", Value: DesignRenderFailed},
		{Path: "renderError", Value: reason},
	})
}

// DeleteDesign removes a design. The caller is responsible for its S3 project
// prefix; this only touches Firestore.
func DeleteDesign(ctx context.Context, brandID, designID string) error {
	if brandID == "" || designID == "" {
		return fmt.Errorf("DeleteDesign: empty brandID or designID")
	}
	if _, err := designDoc(brandID, designID).Delete(ctx); err != nil {
		return fmt.Errorf("DeleteDesign: %w", err)
	}
	return nil
}

// MarkDesignAuthoring moves a design into the authoring lifecycle and
// clears the previous attempt's error, so a retry does not show the old
// failure beside a job that is working.
// RenameDesign sets a design's name and nothing else.
//
// The name is the ONE field on a design a person owns. Everything else
// here — the prefix, the statuses, the revision pointer — is written by
// the backend and read by the client, which is why firestore.rules denies
// client writes outright (see internal/trendlyapis/design/init.go). So a
// rename needs a route, and the route needs this.
func RenameDesign(ctx context.Context, brandID, designID, name string) error {
	// Just the name. UpdateDesign stamps updatedAt itself, and
	// Firestore refuses an update that names the same field path twice:
	// "field path [updatedAt] cannot be used in the same update as
	// [updatedAt]". It fails the whole write, so a rename that looked
	// perfectly reasonable answered 502 every time.
	return UpdateDesign(ctx, brandID, designID, []firestore.Update{
		{Path: "name", Value: name},
	})
}

func MarkDesignAuthoring(ctx context.Context, brandID, designID, status string) error {
	return UpdateDesign(ctx, brandID, designID, []firestore.Update{
		{Path: "authorStatus", Value: status},
		{Path: "authorError", Value: firestore.Delete},
		// Reset here rather than left to the loop. This is where a run
		// BEGINS, so a design re-queued after an earlier run rewrote it
		// twice would otherwise still read "attempt 3" on its first pass.
		{Path: "authorAttempt", Value: 1},
	})
}

// MarkDesignRewriting puts a design back into authoring to fix what the
// gate refused.
//
// One write, because the three facts belong together. The status says a job is
// working, the attempt number says it is a REWRITE rather than a slow first
// pass, and the preview fields have to go: a design showing "writing" beside
// the last attempt's failure reads as two contradictory things at once, and
// the findings it is being rewritten FROM would otherwise still be sitting
// there when the next run reads them.
//
// authorError is cleared with them. A rewrite that follows a failed attempt
// must not show the old failure next to a job that is in flight.
func MarkDesignRewriting(ctx context.Context, brandID, designID string, attempt int) error {
	if attempt < 1 {
		return fmt.Errorf("MarkDesignRewriting: attempt must be at least 1, got %d", attempt)
	}
	return UpdateDesign(ctx, brandID, designID, []firestore.Update{
		{Path: "authorStatus", Value: DesignAuthorWriting},
		{Path: "authorError", Value: firestore.Delete},
		{Path: "authorAttempt", Value: attempt},
		{Path: "previewStatus", Value: firestore.Delete},
		{Path: "previewProgress", Value: firestore.Delete},
		{Path: "previewError", Value: firestore.Delete},
		{Path: "previewFailure", Value: firestore.Delete},
		{Path: "previewFindings", Value: firestore.Delete},
	})
}

// QueueDesignAuthoring marks a design as queued AND records the brief that
// queued it, in one write.
//
// One write rather than two because the brief and the status it belongs to must
// not be separable: a queued design whose brief failed to save would be written
// from a brief the user can no longer see, and a saved brief with no queued
// status would look like a design that was never asked for.
func QueueDesignAuthoring(ctx context.Context, brandID, designID, brief string) error {
	return UpdateDesign(ctx, brandID, designID, []firestore.Update{
		{Path: "authorStatus", Value: DesignAuthorQueued},
		{Path: "authorError", Value: firestore.Delete},
		{Path: "brief", Value: brief},
	})
}

// MarkDesignAuthorFailed records a failure with a reason the app can
// show. `reason` is read by the user verbatim, so it must be a sentence.
func MarkDesignAuthorFailed(ctx context.Context, brandID, designID, reason string) error {
	if reason == "" {
		reason = "Writing this design did not work. Please try again."
	}
	return UpdateDesign(ctx, brandID, designID, []firestore.Update{
		{Path: "authorStatus", Value: DesignAuthorFailed},
		{Path: "authorError", Value: reason},
	})
}

// SetDesignProject records a freshly authored project.
//
// Both fields together: a projectPrefix without a durationMs is a renderable
// design the wallet cannot price, and a durationMs without the prefix prices
// a design with nothing to render.
func SetDesignProject(
	ctx context.Context,
	brandID, designID, prefix string,
	durationMs int,
	scenes []DesignScene,
	clips []DesignClip,
	previewURL string,
) error {
	if scenes == nil {
		// An explicit empty list, not a missing field: a rewrite that
		// produced no scenes must CLEAR the previous project's, or the
		// timeline keeps drawing clips from a film that no longer exists.
		scenes = []DesignScene{}
	}
	if clips == nil {
		// Same reasoning as scenes: a rewrite that produced none must
		// CLEAR the previous film's, or the timeline keeps drawing rows
		// for media that is no longer there.
		clips = []DesignClip{}
	}
	// An empty previewUrl CLEARS the old one: a rewrite whose player could
	// not be written must not leave the app playing the previous film.
	var preview any = previewURL
	if previewURL == "" {
		preview = firestore.Delete
	}
	return UpdateDesign(ctx, brandID, designID, []firestore.Update{
		{Path: "projectPrefix", Value: prefix},
		{Path: "durationMs", Value: durationMs},
		{Path: "scenes", Value: scenes},
		{Path: "clips", Value: clips},
		{Path: "previewUrl", Value: preview},
		{Path: "authorStatus", Value: DesignAuthorDone},
		{Path: "authorError", Value: firestore.Delete},
	})
}

// SetDesignScore stores the judged quality of a design.
//
// Takes an already-encoded map rather than a struct: Firestore ignores `json:`
// tags and would otherwise store Go field names, and the score's own
// FirestoreMap is what produces the shape the app reads. Keeping the encoding
// at the caller also stops this package having to import the AI package, which
// imports this one.
func SetDesignScore(ctx context.Context, brandID, designID string, doc map[string]any) error {
	if brandID == "" || designID == "" {
		return fmt.Errorf("SetDesignScore: empty brandID or designID")
	}
	// Direct, like the progress writers: a score is a judgement ABOUT the
	// design, not an edit of it, and bumping updatedAt would reorder the list
	// someone is reading.
	_, err := designDoc(brandID, designID).Update(ctx, []firestore.Update{
		{Path: "score", Value: doc},
		{Path: "scoredAt", Value: nowMs()},
	})
	if err != nil {
		return fmt.Errorf("SetDesignScore: %w", err)
	}
	return nil
}

// DeleteDesignsForContent deletes every design that pointed at a content, and
// is the counterpart to UnlinkDesignsFromContent.
//
// ⚠️ Call this ONLY for a person who was shown the choice and picked it. The
// header of this file says a content delete must clear contentId rather than
// cascade; that rule is about a cascade nobody asked for, which is how v2's
// "a design cannot outlive its content" would come back without the schema
// saying so. This function exists so the answer can be the other one when
// somebody gives it, and it is never the default — see LinkDelete.
//
// Returns the ids it deleted, so the caller can say what went.
func DeleteDesignsForContent(ctx context.Context, brandID, contentID string) ([]string, error) {
	if brandID == "" || contentID == "" {
		return nil, fmt.Errorf("DeleteDesignsForContent: empty brandID or contentID")
	}
	snaps, err := designsCollection(brandID).
		Where("contentId", "==", contentID).
		Documents(ctx).GetAll()
	if err != nil {
		return nil, fmt.Errorf("DeleteDesignsForContent: %w", err)
	}
	gone := make([]string, 0, len(snaps))
	for _, snap := range snaps {
		if _, err := snap.Ref.Delete(ctx); err != nil {
			return gone, fmt.Errorf("DeleteDesignsForContent: %s: %w", snap.Ref.ID, err)
		}
		gone = append(gone, snap.Ref.ID)
	}
	return gone, nil
}

// DeleteDesignDoc removes one design document.
//
// ⚠️ The project's files under ProjectPrefix are NOT removed. They are in the
// render bucket, they are addressed by a prefix nothing else will reuse, and
// a delete that half-fails between Firestore and S3 is worse than a few
// orphaned objects — the bucket's lifecycle rules are the right place for
// that, not a request handler.
func DeleteDesignDoc(ctx context.Context, brandID, designID string) error {
	if brandID == "" || designID == "" {
		return fmt.Errorf("DeleteDesignDoc: empty brandID or designID")
	}
	if _, err := designsCollection(brandID).Doc(designID).Delete(ctx); err != nil {
		return fmt.Errorf("DeleteDesignDoc: %s: %w", designID, err)
	}
	return nil
}

// SetDesignProjectPrefix points a design at where its project lives.
//
// ── Why anything but a push writes this ────────────────────────────────────
// Normally a revision sets it, because a revision is how a project gets into
// the bucket. The exception is a design that was made on somebody's computer
// and is being handed to the cloud for the first time: its MEDIA has to be in
// the bucket BEFORE the first push, because a push carries only source and
// commitProject brings the media forward by copying from this prefix. With it
// unset there is nothing to copy from and the first revision would be source
// referencing files that are not there.
//
// So the asset upload writes the media to RevisionPrefix(brand, design, 0) —
// the design's own root — and then sets this, and the first push copies it
// forward like any other revision's media.
func SetDesignProjectPrefix(ctx context.Context, brandID, designID, prefix string) error {
	if brandID == "" || designID == "" || prefix == "" {
		return fmt.Errorf("SetDesignProjectPrefix: brandID, designID and prefix are required")
	}
	return UpdateDesign(ctx, brandID, designID, []firestore.Update{
		{Path: "projectPrefix", Value: prefix},
	})
}
