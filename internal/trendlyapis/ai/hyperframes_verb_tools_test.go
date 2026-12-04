package ai

import (
	"context"
	"strings"
	"testing"
)

// The three verb tools reach the studio chat, and reach the SAME dispatch that
// executes them.
//
// A tool offered but not dispatched is the quiet failure here: the model calls
// it, the default branch hands it to the read-only fetch registry, and the
// answer is "unknown tool" — in the middle of a turn, after the model has
// already told the user it would go and look.
func TestVerbToolsAreOfferedToTheStudio(t *testing.T) {
	have := map[string]bool{}
	for _, tool := range designStudioTools() {
		have[tool.Function.Name] = true
	}
	for _, want := range []string{toolHFHelp, toolHFDocs, toolHFRun} {
		if !have[want] {
			t.Fatalf("the studio chat cannot %s", want)
		}
	}
}

// hf_run must take a designId, like every other tool on this surface, and must
// NOT take a per-verb argument schema — the open `args` array is the whole
// point of the phase, since a new Hyperframes capability is meant to cost one
// line in the service's allowlist rather than a new tool definition here.
func TestHFRunTakesADesignAndAnOpenArgumentList(t *testing.T) {
	var params map[string]any
	for _, tool := range hyperframesVerbTools() {
		if tool.Function.Name == toolHFRun {
			params = tool.Function.Parameters
		}
	}
	if params == nil {
		t.Fatal("hf_run is not defined")
	}
	props, ok := params["properties"].(map[string]any)
	if !ok {
		t.Fatalf("hf_run has no properties: %v", params)
	}
	for _, want := range []string{"designId", "command", "args"} {
		if _, ok := props[want]; !ok {
			t.Fatalf("hf_run takes no %s", want)
		}
	}
	args, ok := props["args"].(map[string]any)
	if !ok {
		t.Fatalf("hf_run's args is not a schema: %v", props["args"])
	}
	if args["type"] != "array" {
		t.Fatalf("hf_run's args must stay an open array of strings, got %v", args["type"])
	}
}

// hf_help must work for a verb the service will not run, because that is how
// the model discovers that the thing it wants is a background job. A help tool
// described as only covering the allowed verbs would stop it asking.
func TestHelpIsNotLimitedToTheAllowlist(t *testing.T) {
	var desc string
	for _, tool := range hyperframesVerbTools() {
		if tool.Function.Name == toolHFHelp {
			desc = strings.ToLower(tool.Function.Description)
		}
	}
	if desc == "" {
		t.Fatal("hf_help is not defined")
	}
	if !strings.Contains(desc, "not allowed to run") {
		t.Fatal("hf_help does not tell the model it can ask about a verb it may not run")
	}
}

// The point of hf_run is that the model checks instead of asserting. If its
// description stops saying so, the tool is still there and the behaviour it
// exists to produce is gone.
func TestRunToolTellsTheModelToCheckBeforeClaimingTheFilmIsReady(t *testing.T) {
	var desc string
	for _, tool := range hyperframesVerbTools() {
		if tool.Function.Name == toolHFRun {
			desc = strings.ToLower(tool.Function.Description)
		}
	}
	if !strings.Contains(desc, "check") {
		t.Fatal("hf_run never mentions the gate")
	}
	// A non-zero exit from `check` is findings, not breakage. A model not told
	// that retries the call instead of reading the answer it already has.
	if !strings.Contains(desc, "non-zero exit code is not a failure") {
		t.Fatal("hf_run does not explain that a non-zero exit code carries the findings")
	}
}

// Dispatch, not just definition: every verb tool must be routed by name.
//
// This asserts the wiring without calling AWS — a dispatch that returns
// handled=false is a tool that fell through to the fetch registry.
func TestVerbToolsAreRouted(t *testing.T) {
	for _, name := range []string{toolHFHelp, toolHFDocs, toolHFRun} {
		res, _, err := dispatchHyperframesVerbTool(context.Background(), "brand-that-does-not-exist", name, `{"bad json`)
		if err != nil {
			t.Fatalf("%s returned an error rather than content: %v", name, err)
		}
		if res == "" {
			t.Fatalf("%s is not routed by dispatchHyperframesVerbTool", name)
		}
	}
}
