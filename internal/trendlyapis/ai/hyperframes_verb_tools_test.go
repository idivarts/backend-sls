package ai

import (
	"context"
	"strings"
	"testing"

	"github.com/idivarts/backend-sls/pkg/hfverbs"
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

// The film-scoped variant is the authoring job's: same three tools, same
// descriptions, but hf_run no longer asks which film.
//
// ⚠️ A designId in the authoring job is a scoping hole, not a spare argument:
// the job IS one film's worth of work, and a model that names another design
// of the same brand would check THAT film and repair this one against what it
// found there.
func TestTheFilmScopedVerbToolsCannotNameAnotherFilm(t *testing.T) {
	var scoped, chat map[string]any
	for _, tool := range VerbToolsForFilm() {
		if tool.Function.Name == toolHFRun {
			scoped = tool.Function.Parameters
		}
	}
	for _, tool := range hyperframesVerbTools() {
		if tool.Function.Name == toolHFRun {
			chat = tool.Function.Parameters
		}
	}
	if scoped == nil || chat == nil {
		t.Fatal("hf_run is missing from one of the two variants")
	}

	scopedProps, _ := scoped["properties"].(map[string]any)
	if _, ok := scopedProps["designId"]; ok {
		t.Fatal("the film-scoped hf_run still asks which film")
	}
	chatProps, _ := chat["properties"].(map[string]any)
	if _, ok := chatProps["designId"]; !ok {
		t.Fatal("the chat's hf_run stopped asking which film, and the chat can change the subject")
	}

	// The open `args` array is the point of the whole phase: a new Hyperframes
	// capability costs one line in the worker's allowlist, not a new argument
	// schema here. Both variants keep it.
	for name, props := range map[string]map[string]any{"scoped": scopedProps, "chat": chatProps} {
		if _, ok := props["args"]; !ok {
			t.Fatalf("the %s hf_run lost its open args array", name)
		}
	}

	// And the three tools are all there.
	names := map[string]bool{}
	for _, tool := range VerbToolsForFilm() {
		names[tool.Function.Name] = true
	}
	for _, want := range []string{toolHFHelp, toolHFDocs, toolHFRun} {
		if !names[want] {
			t.Fatalf("the film-scoped toolset is missing %s", want)
		}
	}
}

// One description, two callers. The descriptions are what the model actually
// reads, and a hf_run that tells the chat about `timeline` and does not tell
// the authoring job is a loop that never looks at its own timeline.
func TestBothVariantsShareTheSameDescription(t *testing.T) {
	var scoped, chat string
	for _, tool := range VerbToolsForFilm() {
		if tool.Function.Name == toolHFRun {
			scoped = tool.Function.Description
		}
	}
	for _, tool := range hyperframesVerbTools() {
		if tool.Function.Name == toolHFRun {
			chat = tool.Function.Description
		}
	}
	if !strings.HasPrefix(scoped, chat) {
		t.Fatal("the two hf_run descriptions have drifted apart")
	}
	if scoped == chat {
		t.Fatal("the scoped variant does not say that the film is already chosen")
	}
	if !strings.Contains(scoped, "cannot reach another one") {
		t.Fatalf("the scoped variant does not say the film is fixed:\n%s", scoped[len(chat):])
	}
}

// ── Phase 21e: reaching a skill's reference files ───────────────────────
func TestDocsTargetRoutesTopicsSkillsAndReferenceFiles(t *testing.T) {
	for _, tc := range []struct {
		subject string
		mode    hfverbs.Mode
		verb    string
		doc     string
	}{
		// An ordinary doc topic is still a doc topic.
		{"data-attributes", hfverbs.ModeDocs, "data-attributes", ""},
		// A skill name is that skill's SKILL.md.
		{"media-use", hfverbs.ModeSkill, "media-use", ""},
		{"hyperframes", hfverbs.ModeSkill, "hyperframes", ""},
		// A skill and one of its documents — the case this phase needed,
		// because the automation-lane spec is in no other file.
		{"media-use/references/mixing.md", hfverbs.ModeSkill, "media-use", "references/mixing.md"},
		{"hyperframes-cli/references/a.md", hfverbs.ModeSkill, "hyperframes-cli", "references/a.md"},
		// ⚠️ An unknown prefix is NOT rewritten into a skill read. It goes
		// through as a topic, and the worker answers with the real list —
		// a guess here would turn a typo into a confusing empty answer.
		{"nope/references/x.md", hfverbs.ModeDocs, "nope/references/x.md", ""},
		{"", hfverbs.ModeDocs, "", ""},
	} {
		mode, verb, doc := docsTarget(tc.subject)
		if mode != tc.mode || verb != tc.verb || doc != tc.doc {
			t.Errorf("%q: want (%s, %q, %q), got (%s, %q, %q)",
				tc.subject, tc.mode, tc.verb, tc.doc, mode, verb, doc)
		}
	}
}
