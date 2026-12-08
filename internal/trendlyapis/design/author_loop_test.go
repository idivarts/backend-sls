package design

import (
	"encoding/json"
	"strings"
	"testing"
)

// The toolset is the phase: a writer and the three ways to ask Hyperframes
// about Hyperframes. A model that cannot run `check` cannot repair its own
// film, which is the whole reason this job stopped being one completion.
func TestTheAuthoringRunHasTheFourTools(t *testing.T) {
	have := map[string]bool{}
	for _, tool := range authorTools() {
		have[tool.Function.Name] = true
	}
	for _, want := range []string{"write_hyperframes_project", "hf_help", "hf_docs", "hf_run"} {
		if !have[want] {
			t.Fatalf("the authoring run cannot %s", want)
		}
	}
}

// hf_run must NOT take a designId here.
//
// ⚠️ This is a scoping guarantee, not tidiness. The authoring job IS one
// film's worth of work; a designId argument is one more thing for a model to
// get wrong, and getting it wrong means checking a DIFFERENT film of the same
// brand and repairing this one against what it found there.
func TestTheAuthoringRunsHfRunCannotNameAnotherFilm(t *testing.T) {
	for _, tool := range authorTools() {
		if tool.Function.Name != "hf_run" {
			continue
		}
		props, _ := tool.Function.Parameters["properties"].(map[string]any)
		if _, ok := props["designId"]; ok {
			t.Fatal("hf_run offers a designId inside the authoring job, where the film is the job")
		}
		if _, ok := props["command"]; !ok {
			t.Fatal("hf_run has no command")
		}
		return
	}
	t.Fatal("hf_run is not in the authoring toolset")
}

// ⚠️ The contract is ~20 KB and it is already in this run's system prompt.
// The chat's copy of the write tool carries it in the description because a
// chat has no authoring prompt; carrying it in both would put the whole
// contract in the window twice, on every step of a loop that runs up to eight.
func TestTheWriteToolDoesNotCarryTheContractASecondTime(t *testing.T) {
	for _, tool := range authorTools() {
		if tool.Function.Name != "write_hyperframes_project" {
			continue
		}
		if len(tool.Function.Description) > 600 {
			t.Fatalf("the write tool's description is %d characters — the contract is in the system prompt",
				len(tool.Function.Description))
		}
		return
	}
	t.Fatal("the write tool is not in the authoring toolset")
}

// Findings are nested at different depths under lint / runtime / layout /
// contrast / craft / audio, and the shape has changed between releases. The
// render worker's own gate walks the tree for anything carrying a severity and
// a message; this has to agree with it, or the loop tells the model a film is
// clean and the gate then refuses it.
func TestTheVerdictFindsErrorsAtAnyDepth(t *testing.T) {
	report := []byte(`{
		"ok": false,
		"lint": {"findings": [
			{"severity": "error", "code": "text_occluded", "message": "Text is hidden beneath an opaque element.", "sourceFile": "index.html"}
		]},
		"craft": {"passes": [{"findings": [
			{"severity": "error", "code": "dead_stretch", "message": "2.4s of nothing between 4s and 6.4s."}
		]}]},
		"contrast": {"findings": [
			{"severity": "warning", "code": "contrast_low", "message": "Contrast is 3.1:1."}
		]}
	}`)
	v := digestCheck(report)
	if !v.ran {
		t.Fatal("the report was read but the verdict says it was not")
	}
	if len(v.problems) != 2 {
		t.Fatalf("found %d problem(s), want 2: %v", len(v.problems), v.problems)
	}
	// The file the gate named survives: a project is several documents, and a
	// repair told "text is hidden" without being told where has to guess.
	if v.problems[0] != "index.html: Text is hidden beneath an opaque element." {
		t.Fatalf("the finding lost the file the gate named: %q", v.problems[0])
	}
	if !strings.Contains(v.problems[1], "2.4s of nothing") {
		t.Fatalf("a nested finding was missed: %v", v.problems)
	}
	// Warnings do not refuse a film. The gate the render has to pass fails on
	// errors only, so a loop that repaired warnings would spend frontier-model
	// calls on findings nothing is going to stop.
	for _, p := range v.problems {
		if strings.Contains(p, "Contrast is 3.1:1") {
			t.Fatal("a warning was treated as a problem to repair")
		}
	}
}

// ⚠️ Every draft this loop looks at has media that is not fetched yet —
// resolution runs after authoring — so `check` reports media_missing_src for
// each declaration and the report's own `ok` is false. Reading either
// directly would refuse every draft for ever.
func TestADraftIsNotRefusedForMediaThatIsFetchedLater(t *testing.T) {
	report := []byte(`{
		"ok": false,
		"lint": {"errorCount": 2, "findings": [
			{"severity": "error", "code": "media_missing_src", "message": "<video id=\"founder-talk\"> has data-start but no src.", "sourceFile": "index.html"},
			{"severity": "error", "code": "media_missing_src", "message": "<audio id=\"score\"> has data-start but no src.", "sourceFile": "index.html"}
		]}
	}`)
	v := digestCheck(report)
	if !v.ok {
		t.Fatalf("a draft was refused for media the job fetches afterwards: %v", v.problems)
	}
	if v.unresolved != 2 {
		t.Fatalf("counted %d unresolved declaration(s), want 2", v.unresolved)
	}
	// Suppressed, not explained. A model handed those errors and told to
	// ignore them makes them go away the only two ways it can: inventing a
	// src, or deleting the declaration — and deleting it removes the
	// photograph the brief asked for, which is a worse film that passes.
	if len(v.problems) != 0 {
		t.Fatalf("media_missing_src reached the model: %v", v.problems)
	}
}

// A report that cannot be read is not a clean film. It is nothing learned —
// and a run that never checked must not log that the gate passed.
func TestAnUnreadableReportIsNotAPass(t *testing.T) {
	for _, raw := range []string{"", "not json", "null"} {
		v := digestCheck(json.RawMessage(raw))
		if v.ran {
			t.Fatalf("an unreadable report (%q) was reported as a gate that ran", raw)
		}
		if len(v.problems) != 0 {
			t.Fatalf("an unreadable report (%q) invented problems: %v", raw, v.problems)
		}
	}
}

// The repair turn carries every finding, says the measurement is not an
// opinion, and asks for a minimal change — the same wording the outer loop's
// rewrite uses, because a repair that re-rolls the film loses the parts that
// were right.
func TestTheRepairTurnCarriesEveryFindingAndTheCountItSkipped(t *testing.T) {
	v := gateVerdict{
		ran:        true,
		problems:   []string{"index.html: Text is hidden beneath an opaque element.", "index.html: 2.4s of nothing."},
		unresolved: 3,
	}
	got := v.message()
	for _, want := range []string{
		"1. index.html: Text is hidden beneath an opaque element.",
		"2. index.html: 2.4s of nothing.",
		"measurement, not an opinion",
		"Keep the film it already is",
		"write_hyperframes_project",
		"3 media declaration(s) have no file yet",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("the repair turn is missing %q:\n%s", want, got)
		}
	}
}

// A draft with nothing left to fetch must not be told about declarations it
// does not have.
func TestTheRepairTurnStaysQuietAboutMediaWhenThereIsNone(t *testing.T) {
	v := gateVerdict{ran: true, problems: []string{"index.html: Two text blocks overlap."}}
	if strings.Contains(v.message(), "have no file yet") {
		t.Fatalf("the repair turn talks about media the film does not declare:\n%s", v.message())
	}
}

// The revision label counts drafts, so a repair inside one attempt is visible
// in the list. Locked here as well as in author_test.go because persist counts
// the draft BEFORE it asks for the label, and swapping those two lines would
// label the first draft "Draft 1".
func TestTheFirstDraftIsLabelledWithTheBriefAlone(t *testing.T) {
	a := &authorRun{brief: "a 9s reel about cold brew", drafts: 1}
	if got := a.revisionNote(); strings.HasPrefix(got, "Draft") {
		t.Fatalf("the first draft is labelled as a repair: %q", got)
	}
}

// ⚠️ Measured on the deployed verb service, not imagined. A check on a
// media-heavy revision answered exit 1 with exactly two errors —
// check_budget_reached and check_cleanup_failure — and nothing wrong with the
// film. Read as findings, those send a frontier model to repair a timeout.
func TestAGateThatRanOutOfTimeIsNotTheFilmsFault(t *testing.T) {
	report := []byte(`{
		"ok": false,
		"runtime": {"findings": [
			{"severity": "error", "code": "check_budget_reached", "message": "The check stopped after 57s."},
			{"severity": "error", "code": "check_cleanup_failure", "message": "Could not remove the browser profile."}
		]}
	}`)
	v := digestCheck(report)
	if len(v.problems) != 0 {
		t.Fatalf("the check's own failure was handed to the model as a film problem: %v", v.problems)
	}
	if len(v.incomplete) != 2 {
		t.Fatalf("the check's own failures were not recorded: %v", v.incomplete)
	}
	// Not claimed as a pass either — the preparation runs the same gate with
	// five minutes, and that verdict is the one the user is shown. ok here
	// only means "nothing of the film's own to repair".
	if !v.ok {
		t.Fatal("a draft was refused for the check running out of time")
	}
}

// A partial report still carries real findings, and those are still the
// film's. The incomplete marker must not suppress them.
func TestAPartialReportStillRepairsWhatItDidFind(t *testing.T) {
	report := []byte(`{
		"ok": false,
		"lint": {"findings": [
			{"severity": "error", "code": "text_occluded", "message": "Text is hidden beneath an opaque element.", "sourceFile": "index.html"}
		]},
		"runtime": {"findings": [
			{"severity": "error", "code": "check_budget_reached", "message": "The check stopped after 57s."}
		]}
	}`)
	v := digestCheck(report)
	if v.ok || len(v.problems) != 1 {
		t.Fatalf("a partial report lost the finding it did make: ok=%v problems=%v", v.ok, v.problems)
	}
	if !strings.Contains(v.problems[0], "opaque element") {
		t.Fatalf("the wrong finding survived: %v", v.problems)
	}
}
