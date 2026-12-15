// Package rendering starts server-side renders of a content's HTML design.
//
// A design is HTML until something renders it. That something used to be the
// user's own browser (html2canvas + WebCodecs), which meant renders were
// impossible on native, impossible without a tab open, and painted by a CSS
// reimplementation rather than by Chromium. The render now happens on our
// infrastructure; this package is the door to it.
//
// Two lanes, because the two jobs bill differently:
//
//	image / carousel → SQS → a Lambda running the worker container
//	video            → AWS Batch → a Fargate Spot task, which exits when done
//
// Both are fire-and-forget: the handler returns 202 and the app watches the
// revision document it is already subscribed to.
package rendering

import (
	"encoding/json"
	"errors"
	"os"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/session"
	"github.com/aws/aws-sdk-go/service/batch"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	sqshandler "github.com/idivarts/backend-sls/pkg/sqs_handler"
)

// RenderJob is the worker's input. Keep in sync with the worker's types.ts.
//
// RevisionID identifies both the revision to render and the document the worker
// reports into; DocType says which subcollection that is ("composition" means
// compositions/, anything else means designs/). One id rather than two, because
// no job ever needs both.
type RenderJob struct {
	BrandID    string `json:"brandId"`
	ContentID  string `json:"contentId"`
	RevisionID string `json:"revisionId"`
	DocType    string `json:"docType"`
	Force      bool   `json:"force,omitempty"`
	// SourceURL carries the video for an ingest or frame job, where RevisionID
	// is the media id rather than a revision.
	SourceURL string `json:"sourceUrl,omitempty"`
	// AtMs is how far into the source a `frame` job should cut. -1 means the
	// LAST frame, which is the one chaining actually wants and the one a
	// caller cannot compute without knowing the clip's exact length — the
	// worker has ffprobe and we do not.
	AtMs int `json:"atMs,omitempty"`
	// StudioID targets a Design Studio render. The worker reads the studio and
	// its scenes, converts them into a composition and renders that, so
	// `revisionId` carries the studio id for the status writers.
	StudioID string `json:"studioId,omitempty"`
	// DesignID targets a Design Studio v3 design at
	// brands/{brandId}/designs/{designId}. There is no contentId: a v3 design
	// is a first-class object, and the worker dispatches this docType before
	// anything that assumes a content-scoped path.
	DesignID string `json:"designId,omitempty"`
	// Quality is the v3 cost lever: draft while someone iterates, delivery
	// for the file they publish.
	Quality string `json:"quality,omitempty"`
	// CreditCeiling is what this design may spend resolving media, in
	// HeyGen credits. The worker writes it into the project as
	// Hyperframes' own `.hyperframes/credit-limit.json`, so the CLI itself
	// refuses a call that would exceed it.
	//
	// Set here because the worker has no wallet and no way to ask for one.
	CreditCeiling int `json:"creditCeiling,omitempty"`
}

type startRenderRequest struct {
	// RevisionID defaults to the content's current designRef revision.
	RevisionID string `json:"revisionId"`
	// Force re-renders a revision that already has a renderUrl, and charges
	// again — it is a deliberate new request, not a retry.
	Force bool `json:"force"`
}

// dispatch sends the job to the lane that fits its output.
func dispatch(job RenderJob) error {
	body, err := json.Marshal(job)
	if err != nil {
		return err
	}
	// A composition is a video encode with more steps, so it takes the video
	// lane: Fargate, not the image Lambda, whose ceiling an encode would hit.
	// Ingest joins the video lane: it downloads a whole file and writes a
	// dozen frames to disk, which the image Lambda's 512MB /tmp cannot take.
	// So does a frame extract, for the plainer reason that ffmpeg is in the
	// worker's container and nowhere else. A studio render IS a composition
	// render with one more resolution step in front of it, so it takes the
	// same lane for the same reason.
	// ⚠️ The test is "is this the IMAGE lane", not "is this one of the video
	// kinds", and the inversion is deliberate.
	//
	// It used to be an allowlist of video kinds with the image Lambda as the
	// fallthrough, which meant any docType nobody remembered to add landed in
	// the CONSTRAINED lane by default: 512MB of /tmp, a Lambda timeout, and
	// no ffmpeg worth the name. "hfdesign" did exactly that — it fell through
	// to a queue the studio function does not even have a URL for, so every
	// v3 render answered 502 `could not start the render` with nothing in the
	// logs to say which lane it had tried.
	//
	// Defaulting the other way is strictly safer: a new kind goes to Fargate,
	// which can run anything the image lane can and more. The only thing that
	// belongs on the image Lambda is the thing it was sized for.
	if job.DocType == "image" {
		queueURL := os.Getenv("IMAGE_RENDER_QUEUE_URL")
		if queueURL == "" {
			return errNoQueue
		}
		return sqshandler.SendToQueue(queueURL, string(body), 0)
	}
	return submitBatchJob(job, string(body))
}

// submitBatchJob hands a video render to AWS Batch. Batch IS the queue here —
// it already provides ordering, retries and Spot-interruption handling, so
// putting SQS in front of it would be a second queue doing nothing.
func submitBatchJob(job RenderJob, body string) error {
	queue := os.Getenv("VIDEO_RENDER_JOB_QUEUE")
	definition := os.Getenv("VIDEO_RENDER_JOB_DEFINITION")
	if queue == "" || definition == "" {
		return errNoQueue
	}
	sess, err := session.NewSession()
	if err != nil {
		return err
	}
	_, err = batch.New(sess).SubmitJob(&batch.SubmitJobInput{
		JobName:       aws.String("render-" + job.RevisionID),
		JobQueue:      aws.String(queue),
		JobDefinition: aws.String(definition),
		// The job travels as an environment variable, NOT a command override.
		// Batch's `command` is Docker CMD, which Docker appends as ARGUMENTS to
		// the image's ENTRYPOINT — and that entrypoint is already
		// `node .../cli.js`. Passing the full command here produced
		//     node cli.js node cli.js {"brandId":...}
		// so cli.js read argv[2] as the literal string "node" and died on
		// JSON.parse. RENDER_JOB is the other input cli.ts accepts and it is
		// immune to the entrypoint ever changing shape again.
		ContainerOverrides: &batch.ContainerOverrides{
			Environment: []*batch.KeyValuePair{
				{Name: aws.String("RENDER_JOB"), Value: aws.String(body)},
			},
		},
	})
	return err
}

// orgIDForBrand resolves a brand's parent organization. An empty result means
// the brand predates organizations — those are never metered and never blocked,
// exactly as the AI token meter treats them.
func orgIDForBrand(brandID string) string {
	var b trendlymodels.Brand
	if err := b.Get(brandID); err != nil || b.OrganizationID == nil {
		return ""
	}
	return *b.OrganizationID
}

// tokensExhausted blocks only an org that HAS a wallet and has drained it.
// An org without a provisioned wallet is never locked out.
func tokensExhausted(orgID string) bool {
	if orgID == "" {
		return false
	}
	w, err := trendlymodels.GetTokenWallet(orgID)
	if err != nil || w == nil {
		return false
	}
	return (w.Balance + w.TopupBalance) <= 0
}

// errNoQueue means the stage has no render infrastructure wired yet. Surfaced
// rather than silently no-oping: a render that never happens must not look like
// a render in progress.
var errNoQueue = errors.New("render queue is not configured for this stage")

// SubmitDesignV3Render hands a Design Studio v3 design to the worker.
//
// ⚠️ `force` travels, and the comment above SubmitStudioRender explains what
// happens when it does not: the handler honours force for its own gates and
// charges the wallet, the job goes out with Force false, the worker skips a
// design that already has a renderUrl, exits successfully, and the design
// sits on `queued` for ever while the user watches a spinner they paid for.
// It is the same trap here, so it is wired the same way.
func SubmitDesignV3Render(brandID, designID, quality string, force bool, creditCeiling int) error {
	return dispatch(RenderJob{
		BrandID: brandID,
		// RevisionID carries the design id as well, so the worker's logging
		// and the Batch job name keep their existing shape.
		RevisionID:    designID,
		DesignID:      designID,
		DocType:       "hfdesign",
		Quality:       quality,
		Force:         force,
		CreditCeiling: creditCeiling,
	})
}

// SubmitDesignV3Preview asks the worker for still frames across the film, so
// the user can see it before paying to render it.
//
// A separate docType rather than a flag on the render job: the two have
// different outputs (PNGs against an MP4), write different fields, and must
// be able to be in flight at once — a user looking at a filmstrip and then
// pressing Render should not have the preview cancel it.
func SubmitDesignV3Preview(brandID, designID string, creditCeiling int) error {
	return dispatch(RenderJob{
		BrandID:       brandID,
		RevisionID:    designID,
		DesignID:      designID,
		DocType:       "hfpreview",
		CreditCeiling: creditCeiling,
	})
}

// SubmitFrameExtract asks the worker to cut one frame out of a video and file
// it as its own piece of media.
//
// This is what makes chaining possible. A chained generation needs the LAST
// frame of the previous clip as its start frame, and `atMs: -1` says so rather
// than making the caller guess a duration — the worker has ffprobe, the backend
// does not, and a guess that lands past the end produces a black frame that
// then becomes the next clip's opening image.
//
// It is also how an anchor still gets made from a clip, and how "use the frame
// where she picks up the cup" becomes a real asset instead of a description.
func SubmitFrameExtract(brandID, sourceMediaID, url string, atMs int) error {
	return dispatch(RenderJob{
		BrandID:    brandID,
		ContentID:  "-",
		RevisionID: sourceMediaID,
		DocType:    "frame",
		SourceURL:  url,
		AtMs:       atMs,
	})
}

func SubmitIngest(brandID, assetID, url string) error {
	return dispatch(RenderJob{
		BrandID:    brandID,
		ContentID:  "-",
		RevisionID: assetID,
		DocType:    "ingest",
		SourceURL:  url,
	})
}
