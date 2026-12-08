package design

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idivarts/backend-sls/pkg/hfproject"
)

// readSource reads a file of this package, for the handful of assertions that
// are about the code rather than its behaviour — the ones where reaching the
// behaviour would need S3, Firestore and a frontier model.
func readSource(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(".", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(b)
}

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
	//
	// Asserted on the set rather than on problems[0]: the walk visits the
	// report's sections in sorted key order, so "craft" comes before "lint"
	// and the order is stable but arbitrary. It used to be Go's random map
	// order, and this assertion passed or failed by luck.
	all := strings.Join(v.problems, "\n")
	if !strings.Contains(all, "index.html: Text is hidden beneath an opaque element.") {
		t.Fatalf("the finding lost the file the gate named: %v", v.problems)
	}
	if !strings.Contains(all, "2.4s of nothing") {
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

// ─────────────────────────────────────────────────────────────────────────
// Regressions from the first real looping run on dev (2026-12-08).
// ─────────────────────────────────────────────────────────────────────────

// The one that mattered. answerWrite's success path returned the tool JSON
// and a nil draft, so the project it had just stored was dropped on the floor:
// every later hf_run saw no prefix, the verdict was never reached with a draft
// and the gate this whole phase exists to run NEVER RAN on a tool-written
// film. The plain-document path kept working, which is what hid it.
//
// There is no network in a unit test, so this asserts the shape rather than a
// stored draft: the success branch is the only one that reports ok, and the
// only one that must hand a draft back. A nil draft with ok:true is the bug.
func TestTheWriteToolHandsTheStoredDraftBack(t *testing.T) {
	// Every refusal answerWrite can produce without touching storage. Each
	// one must report ok:false — if any of them said ok:true while returning
	// no draft, the loop would believe a draft existed and never check one.
	a := &authorRun{brandID: "b", designID: "d"}
	for _, args := range []string{
		`not json at all`,
		`{"files":[]}`,
		`{"files":[{"path":"scene.html","content":"<div/>"}]}`,
		`{"files":[{"path":"index.html","content":"   "}]}`,
	} {
		out, draft := a.answerWrite(nil, args)
		if draft != nil {
			t.Fatalf("a refusal returned a draft for %q", args)
		}
		var res struct {
			OK bool `json:"ok"`
		}
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatalf("refusal is not JSON for %q: %v", args, err)
		}
		if res.OK {
			t.Fatalf("a refusal reported ok:true for %q — the loop would then\n"+
				"believe a draft was stored and hand the model an empty prefix", args)
		}
	}
	// And the source itself: the success return is `}), d`, not `}), nil`.
	// Asserted on the text because reaching it needs S3 and Firestore, and a
	// future edit that drops the draft again is exactly this bug returning.
	src := readSource(t, "author_loop.go")
	i := strings.Index(src, `"ok":         true,`)
	if i < 0 {
		t.Fatal("could not find the write tool's success result")
	}
	tail := src[i:]
	if j := strings.Index(tail, "\n}"); j > 0 {
		tail = tail[:j]
	}
	if !strings.Contains(tail, "}), d") {
		t.Fatalf("the write tool's success path does not return the draft:\n%s", tail)
	}
}

// prepare refuses a film that names a file nothing supplies, and the
// Hyperframes check cannot see it — the kit's files are copied in after
// authoring. So this has to be ours, computed where a fix costs one repair
// instead of a whole second attempt.
func TestAnAssetNobodySuppliesIsAFindingOfOurs(t *testing.T) {
	kit := &brandKit{Files: []hfproject.File{{Path: "assets/logo.svg", Content: "<svg/>"}}}
	up := &uploadSet{Files: []hfproject.File{{Path: "assets/upload-1.jpg", Content: "x"}}}

	// The dev failure, exactly: a presenter invented as a filename.
	d := &authorDraft{
		indexHTML: `<img src="assets/presenter.png"><img src="assets/logo.svg">`,
		paths:     []string{"index.html"},
	}
	got := unreachableAssets(d, kit, up)
	// The accusation is the first clause; the rest of the message lists what
	// IS available, so logo.svg is expected later in the text and must not be
	// expected in the clause that says what is missing.
	accusation, _, _ := strings.Cut(got, " — ")
	if !strings.Contains(accusation, "assets/presenter.png") {
		t.Fatalf("the unsuppliable asset was not named: %q", got)
	}
	if strings.Contains(accusation, "assets/logo.svg") {
		t.Fatalf("a file the brand kit supplies was reported missing: %q", accusation)
	}
	// It has to say what IS available, or the repair is a guess — and name
	// the one way to get a picture that is not a file: declare it as media.
	for _, want := range []string{"assets/upload-1.jpg", "data-media"} {
		if !strings.Contains(got, want) {
			t.Fatalf("the finding does not mention %q: %q", want, got)
		}
	}

	// Everything reachable — the kit's, the user's, and a file the project
	// writes itself — is silence.
	ok := &authorDraft{
		indexHTML: `<img src="assets/logo.svg"><img src="assets/upload-1.jpg"><img src="assets/own.png">`,
		paths:     []string{"index.html", "assets/own.png"},
	}
	if got := unreachableAssets(ok, kit, up); got != "" {
		t.Fatalf("a film referencing only files it has was refused: %q", got)
	}
	// No kit and no uploads is the common case for a brand with no design
	// system; a film that references nothing must still pass.
	if got := unreachableAssets(&authorDraft{indexHTML: "<div>no assets</div>"}, nil, nil); got != "" {
		t.Fatalf("a film with no asset references was refused: %q", got)
	}
}

// authorAttempt is one field and the app renders it as "attempt N of 2". The
// first version of the status write passed the draft count into it, so a run
// still on its first attempt reported attempt 6 of 2.
func TestTheStatusWriteCarriesTheAttemptNotTheDraftCount(t *testing.T) {
	src := readSource(t, "author.go")
	if strings.Contains(src, "MarkDesignRewriting(ctx, brandID, designID, a.drafts)") {
		t.Fatal("the draft count is being written into authorAttempt, which the app\n" +
			"shows as 'attempt N of 2' — a first attempt would read as attempt 6 of 2")
	}
	if !strings.Contains(src, "MarkDesignRewriting(ctx, brandID, designID, a.attempt)") {
		t.Fatal("the mid-run status write no longer carries the attempt number")
	}
}

// A repair has to be answerable, or the phase buys nothing.
//
// Measured on dev: a run spent all ten of its steps writing three drafts of
// its own accord, the gate refused the third, the repair turn went into the
// history — and the loop had no step left to answer it. The film handed on was
// the one the gate had just refused. Each repair now buys back the step that
// answers it.
func TestARepairBuysBackTheStepThatAnswersIt(t *testing.T) {
	src := readSource(t, "author_loop.go")
	if strings.Contains(src, "for step := 1; step <= maxAuthorSteps; step++ {") {
		t.Fatal("the step cap does not account for repairs: a run that spends every\n" +
			"free step on its own drafts cannot answer the gate's findings, and the\n" +
			"film it hands on is the one the gate refused")
	}
	if !strings.Contains(src, "for step := 1; step <= maxAuthorSteps+repairs; step++ {") {
		t.Fatal("the loop's step cap is no longer maxAuthorSteps plus the repairs taken")
	}
	// The allowance is still bounded — maxAuthorRepairs caps how many extra
	// steps can ever be bought, so this cannot run away.
	if maxAuthorRepairs > 3 {
		t.Fatalf("maxAuthorRepairs = %d buys that many extra frontier-model calls "+
			"on top of maxAuthorSteps; the run's price was measured at roughly "+
			"$0.14 a call", maxAuthorRepairs)
	}
}

// The contract's avatar example carries a filename, and a model with no
// photograph of its own copied it verbatim — the film was then refused after
// it was written, for a file nobody could supply. The contract has to say
// both that the example's name is not theirs and what to do with no photo.
func TestTheContractSaysWhatToDoWithNoPhotograph(t *testing.T) {
	c := hfproject.AuthoringContract
	if !strings.Contains(c, "assets/upload-1.jpg") {
		t.Skip("the avatar example no longer carries a filename")
	}
	for _, want := range []string{
		"THE EXAMPLE'S filename",
		"NO PHOTOGRAPH OF A PERSON",
		"Do not invent a filename",
	} {
		if !strings.Contains(c, want) {
			t.Fatalf("the contract shows a --photo filename but never says %q, so a\n"+
				"model with no photograph of its own copies the example and the film\n"+
				"is refused after it is written", want)
		}
	}
}

// The producer makes the file, then compares the tag to it, then fail-closes
// the film — after the media is paid for. Measured on dev: a draft the in-job
// gate PASSED and prepare found complete still died on `--type image` written
// on a <video>.
func TestAnElementThatCannotHoldItsMediaIsAFindingOfOurs(t *testing.T) {
	// The dev failure, verbatim in shape.
	got := mismatchedMediaKind(`<video data-media-args='["resolve","--type","image","--intent","cold brew over ice"]' ` +
		`id="bg-footage" class="clip" muted data-start="0" data-duration="17"></video>`)
	if !strings.Contains(got, "--type image") || !strings.Contains(got, "<img>") {
		t.Fatalf("the mismatch was not named with the element that can hold it: %q", got)
	}
	// It must say which way to fix it, or the model swaps the type and loses
	// the photograph the brief asked for.
	if !strings.Contains(got, "Change the element to match") {
		t.Fatalf("the finding does not say which side to change: %q", got)
	}

	// Every pairing the contract allows is silence.
	for _, ok := range []string{
		`<img data-media-args='["resolve","--type","image"]'/>`,
		`<img data-media-args='["resolve","--type","logo","--entity","Trendly"]'/>`,
		`<img data-media-args='["generate","--type","cutout"]'/>`,
		`<video data-media-args='["generate","--type","video"]'></video>`,
		`<video data-media-args='["generate","--type","avatar","--photo","assets/a.jpg"]'></video>`,
		`<video data-media-args='["generate","--type","lipsync"]'></video>`,
		`<audio data-media-args='["resolve","--type","sfx"]'></audio>`,
		`<audio data-media-args='["generate","--type","music"]'></audio>`,
		`<audio data-media-args='["resolve","--type","voice"]'></audio>`,
		// No declaration at all, and an element with a plain src, are not ours.
		`<img src="assets/logo.svg"/><video src=".media/x.mp4"></video>`,
		// An unknown type is the CLI's to refuse, not ours to guess at.
		`<video data-media-args='["generate","--type","hologram"]'></video>`,
	} {
		if got := mismatchedMediaKind(ok); got != "" {
			t.Fatalf("a valid declaration was refused: %s\n%s", ok, got)
		}
	}

	// Two different mismatches are both named, and a repeated one is named once.
	both := mismatchedMediaKind(
		`<video data-media-args='["resolve","--type","image"]'></video>` +
			`<video data-media-args='["resolve","--type","image"]'></video>` +
			`<img data-media-args='["generate","--type","avatar"]'/>`)
	// Counted in the clause that lists the mismatches — the explanation after
	// it names every type by design.
	listed, _, _ := strings.Cut(both, ". The file is made first")
	if strings.Count(listed, "--type image") != 1 {
		t.Fatalf("the same mismatch was reported twice: %q", listed)
	}
	if !strings.Contains(listed, "--type avatar") {
		t.Fatalf("the second mismatch was not reported: %q", listed)
	}
}

// And the contract states the rule, since the finding only catches a model
// that already got it wrong once.
func TestTheContractSaysTheElementMustMatchTheType(t *testing.T) {
	c := hfproject.AuthoringContract
	if !strings.Contains(c, "THE ELEMENT MUST MATCH THE --type") {
		t.Fatal("the contract lists the media types but never says which element holds which")
	}
	if !strings.Contains(c, `<img class="clip">`) {
		t.Fatal("the contract does not say a still can be timed, which is the reason\n" +
			"a model reaches for <video> and then fills it with an image")
	}
}
