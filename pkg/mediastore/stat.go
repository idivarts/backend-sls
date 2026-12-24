package mediastore

// Asking whether one object is actually there.
//
// Everything else in this package works a PREFIX: a design's project, its
// revisions, a brand's library. That is the right shape for files that come
// in sets, and the listing helpers guard their argument against the design
// project pattern so a caller cannot walk the bucket with one.
//
// A render is not a set. It is one object at one key, written by someone's
// own machine straight to the bucket, and the only question worth asking
// about it is "did the bytes land". Routing that through a prefix listing
// was a mistake that cost a release: the guard refused the key, the check
// errored, and every Studio render came back 502 — an answer indisputably
// about the object, produced without ever looking at it.

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/awserr"
	"github.com/aws/aws-sdk-go/service/s3"
	"github.com/idivarts/backend-sls/pkg/mys3"
)

// Stat measures one object.
//
// `found` false means the key is not in the bucket, which is a normal
// answer and NOT an error: an upload that was never started, was cancelled,
// or died mid-PUT all look like this, and every caller wants to say
// something useful about it rather than return a 502.
//
// An error is reserved for not being able to ask — a bad target, or S3
// itself refusing. The two must stay apart: a caller that treats "cannot
// ask" as "not there" will quietly discard work.
func Stat(ctx context.Context, t Target, key string) (size int64, found bool, err error) {
	if key == "" {
		return 0, false, fmt.Errorf("mediastore.Stat: no key")
	}
	bucket, _, _, rerr := resolveTarget(t)
	if rerr != nil {
		return 0, false, rerr
	}
	head, herr := mys3.Client.HeadObjectWithContext(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	if herr != nil {
		// S3 answers a missing key with 404/NotFound, and a key the role
		// may not read with 403/Forbidden. Both mean "no object here" to a
		// caller that just signed the upload for it; anything else is a
		// failure to ask.
		if ae, ok := herr.(awserr.Error); ok {
			switch ae.Code() {
			case s3.ErrCodeNoSuchKey, "NotFound", "Forbidden":
				return 0, false, nil
			}
		}
		return 0, false, fmt.Errorf("mediastore.Stat: %s: %w", key, herr)
	}
	if head.ContentLength == nil {
		return 0, true, nil
	}
	return *head.ContentLength, true, nil
}
