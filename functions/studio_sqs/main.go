package main

import (
	"context"
	"encoding/json"
	"log"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"
	"github.com/idivarts/backend-sls/internal/studiojobs"
	"github.com/idivarts/backend-sls/internal/trendlyapis/design"
	"github.com/idivarts/backend-sls/pkg/mysentry"
)

// handler is the worker for Design Studio work that cannot fit in an HTTP
// request.
//
// Three jobs: writing a design's whole project, preparing it, and reading the
// prepared project back to reconcile the timeline. API Gateway's
// integration timeout is 29 seconds and is not configurable, while authoring
// is a frontier model emitting several HTML documents — the first attempt at
// doing it inline returned 504 with nothing stored.
//
// ⚠️ THE FUNCTION KEEPS ITS NAME, and so does StudioJobQueue. Both were named
// for the content-scoped v2 studio whose director plans and scene designs ran
// here; those two job types are gone with it. Renaming either would mean
// CloudFormation replacing a live queue and the function that drains it, to
// fix a word.
//
// ⚠️ Errors are swallowed per record rather than returned. Returning an error
// makes SQS replay the WHOLE batch, and a replayed plan is a second call to a
// frontier model — real money for a job whose own failure has already been
// written onto the run row where the user can see it and retry deliberately.
// ExecutePlanJob always records an outcome, so a swallowed error is never a
// silent one.
func handler(ctx context.Context, sqsEvent events.SQSEvent) error {
	for _, record := range sqsEvent.Records {
		var msg studiojobs.Message
		if err := json.Unmarshal([]byte(record.Body), &msg); err != nil {
			log.Println("studio_sqs: bad message:", err, record.Body)
			mysentry.Capture(err, map[string]string{"lambda": "studio_sqs", "op": "unmarshal"})
			continue
		}
		// Per type — a scene design names a scene, not a run, and the old
		// blanket "RunID must be set" would have dropped every one of them.
		if !msg.Target() {
			log.Println("studio_sqs: incomplete message, skipping:", record.Body)
			continue
		}

		switch msg.Type {
		case studiojobs.JobDesignAuthor:
			if err := design.ExecuteDesignAuthorJob(ctx, msg); err != nil {
				log.Printf("studio_sqs: design author failed for %s/%s: %v",
					msg.BrandID, msg.DesignID, err)
				mysentry.Capture(err, map[string]string{
					"lambda":   "studio_sqs",
					"op":       "design_author",
					"brandId":  msg.BrandID,
					"designId": msg.DesignID,
				})
			}
		case studiojobs.JobDesignPrepare:
			if err := design.ExecuteDesignPrepareJob(ctx, msg); err != nil {
				log.Printf("studio_sqs: design prepare failed for %s/%s: %v",
					msg.BrandID, msg.DesignID, err)
				mysentry.Capture(err, map[string]string{
					"lambda":   "studio_sqs",
					"op":       "design_prepare",
					"brandId":  msg.BrandID,
					"designId": msg.DesignID,
				})
			}
		case studiojobs.JobDesignClips:
			if err := design.ExecuteDesignClipsJob(ctx, msg); err != nil {
				log.Printf("studio_sqs: design clips failed for %s/%s: %v",
					msg.BrandID, msg.DesignID, err)
				mysentry.Capture(err, map[string]string{
					"lambda":   "studio_sqs",
					"op":       "design_clips",
					"brandId":  msg.BrandID,
					"designId": msg.DesignID,
				})
			}
		default:
			// Not a default-to-something: an unknown type is a deploy skew
			// (a newer producer, an older worker), and guessing which job was
			// meant would spend money on the wrong one.
			log.Println("studio_sqs: unknown job type, skipping:", msg.Type)
		}
	}
	return nil
}

func main() {
	// Non-Gin entry point, so it never passes through the Sentry middleware on
	// the shared Gin engine. Wrap captures errors and panics and — the part
	// that matters — flushes before Lambda freezes the environment.
	mysentry.Init()
	lambda.Start(mysentry.Wrap(handler))
}
