// Package hfverbs runs one read-only Hyperframes verb and hands back what it
// said.
//
// It is the door to the verb service — a container Lambda on the render-worker
// image, which is the only place in our infrastructure that has the CLI, its
// Chromium and its pinned version. See services/render-worker/src/verbs.ts for
// why the service lives there and why its allowlist is where it is.
//
// ── Synchronous, unlike every other call to that image ────────────────────
// Renders and preparations are fire-and-forget: the handler answers 202 and the
// app watches the document. A verb is the opposite — a chat turn is blocked on
// it, so this is a RequestResponse invoke and the function has a short timeout.
// A verb that cannot answer inside a minute should tell the model so rather
// than hold the turn open.
//
// ── Why the backend resolves the prefix, not the worker ───────────────────
// The caller looks the design up for ITS OWN brand and passes the prefix it
// found. A model that invents a design id therefore reaches nothing, and the
// worker needs no Firestore access for this path at all. The worker re-checks
// the prefix's shape anyway, because a path only one layer validates is a path
// that stops being validated the moment someone adds a second caller.
package hfverbs

import (
	"context"
	"encoding/json"
	"errors"
	"os"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/session"
	"github.com/aws/aws-sdk-go/service/lambda"
)

// Mode says which of the three things the service does is wanted.
//
// help and docs need no project and no S3 read — they ask the installed CLI to
// describe itself, which is the cheapest and most useful call here: it is what
// replaces the hand-written contract that has already shipped wrong twice.
type Mode string

const (
	ModeRun  Mode = "run"
	ModeHelp Mode = "help"
	ModeDocs Mode = "docs"
)

// Request is the worker's VerbRequest. Keep in sync with verbs.ts.
type Request struct {
	Kind          string   `json:"kind"`
	Mode          Mode     `json:"mode"`
	Verb          string   `json:"verb,omitempty"`
	Args          []string `json:"args,omitempty"`
	ProjectPrefix string   `json:"projectPrefix,omitempty"`
	DesignID      string   `json:"designId,omitempty"`
}

// Response is the worker's VerbResponse. Keep in sync with verbs.ts.
//
// Ok true with a non-zero ExitCode is the normal, useful case: `check` exits 1
// when it has findings, and a caller that treated that as a failure would make
// the model retry instead of reading what it was just told.
type Response struct {
	Ok         bool            `json:"ok"`
	ExitCode   int             `json:"exitCode,omitempty"`
	Stdout     string          `json:"stdout,omitempty"`
	Stderr     string          `json:"stderr,omitempty"`
	JSON       json.RawMessage `json:"json,omitempty"`
	Truncated  bool            `json:"truncated,omitempty"`
	Files      int             `json:"files,omitempty"`
	DurationMs int             `json:"durationMs,omitempty"`
	Refused    string          `json:"refused,omitempty"`
	Error      string          `json:"error,omitempty"`
}

// ErrNotConfigured means the stage has no verb service wired. Surfaced rather
// than silently answering "nothing to report": a model told a film has no
// findings when the gate never ran would publish it.
var ErrNotConfigured = errors.New("the Hyperframes verb service is not configured for this stage")

// FunctionName is the deployed verb service, from the per-function environment.
//
// ⚠️ serverless.trendly.yml's env vars are PER FUNCTION and nothing fails at
// deploy when one is missing — the symptom is a capability that silently
// refuses, which has already cost this project four debugging sessions. If
// these tools report "not configured", this variable is missing from the
// function that is calling them, not from the service.
func FunctionName() string {
	return os.Getenv("DESIGN_VERBS_FUNCTION")
}

// Invoke runs one verb and returns what the service said.
//
// A refusal and a CLI failure both come back as a *Response with the reason in
// it; an error is returned only when the service could not be reached at all.
// That split matters: the first two are things the model should read and act
// on, the third is ours to fix.
func Invoke(ctx context.Context, req Request) (*Response, error) {
	fn := FunctionName()
	if fn == "" {
		return nil, ErrNotConfigured
	}
	req.Kind = "verbs"
	if req.Mode == "" {
		req.Mode = ModeRun
	}

	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	sess, err := session.NewSession()
	if err != nil {
		return nil, err
	}
	out, err := lambda.New(sess).InvokeWithContext(ctx, &lambda.InvokeInput{
		FunctionName: aws.String(fn),
		// RequestResponse, not Event: the whole point is the answer.
		InvocationType: aws.String(lambda.InvocationTypeRequestResponse),
		Payload:        payload,
	})
	if err != nil {
		return nil, err
	}
	// FunctionError is set when the handler threw. runVerbs is written never to
	// throw, so this is a bug in the worker rather than a refusal — report the
	// payload, which carries the stack, instead of an empty answer.
	if out.FunctionError != nil && *out.FunctionError != "" {
		return nil, errors.New("the verb service failed: " + string(out.Payload))
	}

	var res Response
	if err := json.Unmarshal(out.Payload, &res); err != nil {
		return nil, err
	}
	return &res, nil
}
