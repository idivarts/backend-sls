package ai

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/hfverbs"
	"github.com/idivarts/backend-sls/pkg/openrouter"
)

// The three tools that let the model ask Hyperframes about Hyperframes.
//
// ── Why these exist at all ────────────────────────────────────────────────
// Until now everything the model knew about the CLI came from a Go string we
// maintain by hand (pkg/hfproject/contract.go). That paraphrase has shipped
// wrong twice: it omits `avatar` from the declarable media types, and it never
// said that `data-track-index` is display-only — a fact the CLI documents in
// `docs data-attributes` and that cost a dev authoring run plus real HeyGen
// credit to rediscover.
//
// The CLI describes itself, for free, offline, always in step with the version
// that is installed, because it IS the version that is installed. hf_help and
// hf_docs are how the model reads that. hf_run is how it asks questions about a
// specific film that the backend cannot answer.
//
// ── Why hf_run takes no per-verb schema ───────────────────────────────────
// Deliberately. A new Hyperframes capability should cost one line in the
// service's allowlist, not a new tool definition here, a new argument struct, a
// new prompt paragraph and a deploy. The price of that is that the allowlist in
// services/render-worker/src/verbs.ts is the security boundary, which is why it
// is tested there rather than described here.
const (
	toolHFHelp = "hf_help"
	toolHFDocs = "hf_docs"
	toolHFRun  = "hf_run"
)

// hyperframesVerbTools are appended to the studio chat's tools.
func hyperframesVerbTools() []openrouter.Tool {
	return []openrouter.Tool{hfHelpTool(), hfDocsTool(), hfRunTool(false)}
}

// VerbToolsForFilm is the same three tools for a caller that already knows
// which film they run against — the async authoring job, which IS one film's
// worth of work from its first message to its last.
//
// ⚠️ The difference is not cosmetic. In the chat the model names the design,
// because the user can change the subject mid-conversation. In the authoring
// job the design is the job, so a designId argument would be one more thing
// for a model to get wrong — and getting it wrong means reading a DIFFERENT
// film of the same brand and repairing this one against what it found there.
func VerbToolsForFilm() []openrouter.Tool {
	return []openrouter.Tool{hfHelpTool(), hfDocsTool(), hfRunTool(true)}
}

// The three descriptions are consts because there are now two builders each,
// and a description that says "pass the design id" to one caller and not the
// other is the kind of drift this phase exists to stop.
const hfHelpDescription = "Read the real help text for a Hyperframes command, from the exact " +
	"version this backend runs.\n\n" +
	"Use it BEFORE guessing at a flag, and whenever you are about to " +
	"tell the user something is not possible. The renderer can do a " +
	"great deal that nobody has written into these instructions — " +
	"trimming media, nesting one composition inside another, ducking " +
	"music under a voiceover, generating a shot from a first frame — " +
	"and the help text is the only description of it that cannot be " +
	"out of date.\n\n" +
	"Pass no command to list every command there is. Asking about a " +
	"command works even when you are not allowed to RUN it: that is " +
	"how you find out which of them happen as background jobs " +
	"instead."

const hfDocsDescription = "Read a Hyperframes documentation topic, from the exact version this " +
	"backend runs.\n\n" +
	"\"data-attributes\" is the one that matters most: it is the " +
	"authoritative list of every attribute a film can carry — timing, " +
	"media, volume and fades, automation lanes, nested compositions — " +
	"and it is more complete than the instructions you were given. " +
	"Read it before writing a project if you are unsure what an " +
	"attribute does.\n\n" +
	"Pass no topic to list the topics.\n\n" +
	"Three topics are not doc pages but the renderer's own SKILL files, at " +
	"the same pinned version: \"hyperframes\" is its twelve-rule render " +
	"contract, \"hyperframes-cli\" its commands, \"media-use\" what media " +
	"costs and what is free. They are written for someone driving the CLI by " +
	"hand, so they name commands you have no tool for and a desktop app that " +
	"is not this one — read them for the RULES, and where they disagree with " +
	"your instructions about this deployment, your instructions win."

const hfRunDescription = "Run one read-only Hyperframes command against a film and read what " +
	"it says.\n\n" +
	"This is how you find out what is TRUE about a film rather than " +
	"what you intended. `check` runs the renderer's own gate — the " +
	"same gate a render has to pass — and reports hidden text, " +
	"unreadable contrast, silent audio and missing media. `timeline` " +
	"prints the clips as they will actually play, which is how you " +
	"confirm a caption track or a voiceover really landed instead of " +
	"telling the user it did. `audio`, `info`, `compositions`, " +
	"`measure` and `lint` answer the rest.\n\n" +
	"⚠️ Run `check` after any substantial rewrite, before telling the " +
	"user the film is ready. A non-zero exit code is not a failure of " +
	"this tool — it means the command has findings, and the findings " +
	"are the answer.\n\n" +
	"Call hf_help first if you do not know a command's arguments. " +
	"Commands that render or cost money are refused here and run as " +
	"background jobs instead; the refusal says which."

func hfHelpTool() openrouter.Tool {
	return openrouter.NewFunctionTool(
		toolHFHelp,
		hfHelpDescription,
		openrouter.ObjectSchema(map[string]any{
			"command": openrouter.StringProp(
				"The command to describe, e.g. \"timeline\", \"media-use\", " +
					"\"transcribe\" — or a command and its subcommand, which is where " +
					"the flags actually are: \"media-use generate\" lists every " +
					"argument for making media, and the parent on its own lists only " +
					"the subcommands. Omit to list every command there is."),
		}, nil),
	)
}

func hfDocsTool() openrouter.Tool {
	return openrouter.NewFunctionTool(
		toolHFDocs,
		hfDocsDescription,
		openrouter.ObjectSchema(map[string]any{
			"topic": openrouter.StringProp(
				"The topic, one word, e.g. \"data-attributes\" — or a skill name: " +
					"\"hyperframes\", \"hyperframes-cli\", \"media-use\". " +
					"A skill's own reference file is the skill, a slash and the path it " +
					"gives, e.g. \"media-use/references/mixing.md\" for ducking, gain " +
					"envelopes and fades. Omit to list the doc topics."),
		}, nil),
	)
}

// hfRunTool builds hf_run. scoped drops the designId argument for a caller
// that has already fixed which film this is.
func hfRunTool(scoped bool) openrouter.Tool {
	props := map[string]any{
		"command": openrouter.StringProp(
			"The command, one word, e.g. \"check\", \"timeline\", \"audio\"."),
		"args": openrouter.ArrayProp(
			"The command's arguments, one per entry, exactly as hf_help "+
				"spells them — e.g. [\"--json\"], or [\"candidates\", "+
				"\"--type\", \"bgm\"] for media-use. Omit for none.",
			map[string]any{"type": "string"}),
	}
	required := []string{"command"}
	description := hfRunDescription
	if scoped {
		description += "\n\nIt runs against the film you are writing. You do not name " +
			"the film and cannot reach another one."
	} else {
		props["designId"] = openrouter.StringProp("The film to run it against.")
		required = []string{"designId", "command"}
	}
	return openrouter.NewFunctionTool(toolHFRun, description, openrouter.ObjectSchema(props, required))
}

// FilmRef is one film, already resolved by the caller: the design it is, and
// the S3 prefix its current project lives under.
//
// ⚠️ The prefix is passed rather than read from the design document, because
// the authoring job checks a draft it has JUST uploaded — and pointing the
// document at a draft before the gate has looked at it is how a broken film
// becomes the film the user sees.
type FilmRef struct {
	DesignID      string
	ProjectPrefix string
}

// RunVerbToolForFilm answers hf_help, hf_docs and hf_run for a caller holding
// a FilmRef. handled is false for any other tool name, so the caller can keep
// its own tools in the same switch.
func RunVerbToolForFilm(ctx context.Context, name, arguments string, film FilmRef) (string, bool) {
	switch name {
	case toolHFHelp:
		return describeOrSay(ctx, hfverbs.ModeHelp, arguments), true
	case toolHFDocs:
		return describeOrSay(ctx, hfverbs.ModeDocs, arguments), true
	case toolHFRun:
		return runHFRunOn(ctx, film, arguments), true
	}
	return "", false
}

// describeOrSay is runHFSelfDescribe with its error turned into something the
// model can read.
//
// ⚠️ The error is always nil today — both calls answer a failure as content,
// on purpose — but dropping it would mean a future non-nil error reaching the
// model as an EMPTY tool result, which reads as "the command printed nothing"
// rather than as a failure.
func describeOrSay(ctx context.Context, mode hfverbs.Mode, arguments string) string {
	out, err := runHFSelfDescribe(ctx, mode, arguments)
	if err != nil {
		return hfErrorResult(err)
	}
	return out
}

// runHFRunOn is hf_run against a prefix the caller already holds. The model's
// own designId, if it sent one anyway, is ignored.
func runHFRunOn(ctx context.Context, film FilmRef, arguments string) string {
	var a struct {
		Command string   `json:"command"`
		Verb    string   `json:"verb"`
		Args    []string `json:"args"`
	}
	if err := json.Unmarshal([]byte(arguments), &a); err != nil {
		return jsonResult(map[string]any{"ok": false, "error": "could not read the arguments"})
	}
	command := strings.TrimSpace(a.Command)
	if command == "" {
		command = strings.TrimSpace(a.Verb)
	}
	if command == "" {
		return jsonResult(map[string]any{"ok": false, "error": "say which command to run"})
	}
	if film.ProjectPrefix == "" {
		return jsonResult(map[string]any{
			"ok":   true,
			"note": "Nothing has been written for this film yet, so there is nothing to run a command against. Write the project first.",
		})
	}
	res, err := hfverbs.Invoke(ctx, hfverbs.Request{
		Mode:          hfverbs.ModeRun,
		Verb:          command,
		Args:          a.Args,
		ProjectPrefix: film.ProjectPrefix,
		DesignID:      film.DesignID,
	})
	if err != nil {
		return hfErrorResult(err)
	}
	return hfResult(res)
}

// dispatchHyperframesVerbTool answers the three verb tools.
//
// Everything is returned as result content, never as an error: a refusal, a
// missing design and a command with findings are all things the model should
// read and act on, and an error would reach it as a dead tool call.
func dispatchHyperframesVerbTool(ctx context.Context, brandID, name, arguments string) (string, bool, error) {
	switch name {
	case toolHFHelp:
		r, err := runHFSelfDescribe(ctx, hfverbs.ModeHelp, arguments)
		return r, false, err
	case toolHFDocs:
		r, err := runHFSelfDescribe(ctx, hfverbs.ModeDocs, arguments)
		return r, false, err
	case toolHFRun:
		r, err := runHFRun(ctx, brandID, arguments)
		return r, false, err
	}
	return "", false, nil
}

// runHFSelfDescribe answers hf_help and hf_docs — the two calls that need no
// project, no S3 read and no allowlist, because both only ever print.
func runHFSelfDescribe(ctx context.Context, mode hfverbs.Mode, arguments string) (string, error) {
	var a struct {
		Command string `json:"command"`
		Topic   string `json:"topic"`
		// Tolerated because a model that has just used hf_run reaches for the
		// same key name. Answering it is kinder than a schema error.
		Verb string `json:"verb"`
	}
	// Bad arguments are not fatal here: both calls are meaningful with none at
	// all, so an unparseable blob lists the commands rather than refusing.
	_ = json.Unmarshal([]byte(arguments), &a)

	subject := strings.TrimSpace(a.Command)
	if subject == "" {
		subject = strings.TrimSpace(a.Topic)
	}
	if subject == "" {
		subject = strings.TrimSpace(a.Verb)
	}

	// ── A skill name reaches the skill, not a doc page ───────────────────
	// Folded into hf_docs rather than given a fourth tool. The model is
	// asking the same question either way — "what does this version say?" —
	// and a tool per answer shape is how a tool list stops being read. The
	// worker refuses an unknown name in either mode with a sentence, so a
	// guess costs one turn and teaches the model the real list.
	var docPath string
	if mode == hfverbs.ModeDocs {
		mode, subject, docPath = docsTarget(subject)
	}

	req := hfverbs.Request{Mode: mode, Verb: subject}
	if docPath != "" {
		req.Args = []string{docPath}
	}
	res, err := hfverbs.Invoke(ctx, req)
	if err != nil {
		return hfErrorResult(err), nil
	}
	return hfResult(res), nil
}

// docsTarget decides what a doc subject actually asks for.
//
// Three answers, and the third is why this is a function:
//
//   - a doc topic ("data-attributes") → the docs mode, unchanged;
//   - a skill name ("media-use") → that skill's SKILL.md;
//   - a skill AND one of its documents ("media-use/references/mixing.md")
//     → that file.
//
// The reference files are where the detail lives. The data-attributes page
// names the automation lane and then sends the reader to
// references/mixing.md for its shape — so a model that can reach the first
// and not the second has been told an answer exists and cannot read it,
// which is worse than not mentioning it.
//
// A slash with an unknown prefix is left alone rather than guessed at: the
// worker refuses it with a sentence naming the real list, which costs one
// turn and teaches the model more than a silent rewrite would.
func docsTarget(subject string) (hfverbs.Mode, string, string) {
	if name, doc, hasDoc := strings.Cut(subject, "/"); hasDoc && hyperframesSkills[name] {
		return hfverbs.ModeSkill, name, doc
	}
	if hyperframesSkills[subject] {
		return hfverbs.ModeSkill, subject, ""
	}
	return hfverbs.ModeDocs, subject, ""
}

// hyperframesSkills are the SKILL.md files the installed package ships.
//
// Kept in step with ALLOWED_SKILLS in services/render-worker/src/verbs.ts. A
// name missing here is not a security hole — the worker's own allowlist is the
// boundary — only a name that would be looked up as a doc topic and answered
// "no such topic".
var hyperframesSkills = map[string]bool{
	"hyperframes":     true,
	"hyperframes-cli": true,
	"media-use":       true,
}

// runHFRun answers hf_run.
func runHFRun(ctx context.Context, brandID, arguments string) (string, error) {
	var a struct {
		DesignID string   `json:"designId"`
		Command  string   `json:"command"`
		Verb     string   `json:"verb"`
		Args     []string `json:"args"`
	}
	if err := json.Unmarshal([]byte(arguments), &a); err != nil {
		return jsonResult(map[string]any{"ok": false, "error": "could not read the arguments"}), nil
	}
	designID := strings.TrimSpace(a.DesignID)
	if designID == "" {
		return jsonResult(map[string]any{"ok": false, "error": "say which design to run it against"}), nil
	}
	command := strings.TrimSpace(a.Command)
	if command == "" {
		command = strings.TrimSpace(a.Verb)
	}
	if command == "" {
		return jsonResult(map[string]any{"ok": false, "error": "say which command to run"}), nil
	}

	// The prefix is resolved HERE, for this brand's own design. A model that
	// invents a design id reaches nothing, and the worker is never handed a
	// path a prompt chose.
	d, err := trendlymodels.GetDesign(ctx, brandID, designID)
	if err != nil {
		return jsonResult(map[string]any{"ok": false, "error": "could not read the design"}), nil
	}
	if d == nil {
		return jsonResult(map[string]any{"ok": false, "error": "no such design"}), nil
	}
	if d.ProjectPrefix == "" {
		// A fact about the design, not an error — saying so lets the model go
		// straight to writing a film instead of retrying a call that cannot
		// work. Same shape as read_hyperframes_project.
		return jsonResult(map[string]any{
			"ok":   true,
			"note": "This design has nothing in it yet, so there is nothing to run a command against. Write a project for it first.",
		}), nil
	}

	res, err := hfverbs.Invoke(ctx, hfverbs.Request{
		Mode:          hfverbs.ModeRun,
		Verb:          command,
		Args:          a.Args,
		ProjectPrefix: d.ProjectPrefix,
		DesignID:      designID,
	})
	if err != nil {
		return hfErrorResult(err), nil
	}
	return hfResult(res), nil
}

// hfResult turns the service's answer into tool content.
//
// `exitCode` travels with a note, because a model shown a bare non-zero code
// from a tool call concludes the tool broke and retries it — where the whole
// value of `check` is in the findings that come WITH the non-zero code.
func hfResult(res *hfverbs.Response) string {
	if res.Refused != "" {
		return jsonResult(map[string]any{"ok": false, "refused": res.Refused})
	}
	if !res.Ok {
		msg := res.Error
		if msg == "" {
			msg = "the command could not be run"
		}
		return jsonResult(map[string]any{"ok": false, "error": msg})
	}

	out := map[string]any{
		"ok":       true,
		"exitCode": res.ExitCode,
	}
	// ⚠️ The parsed JSON and the text are the SAME BYTES. Sending both doubled
	// the largest payload on this surface — `check --json` is ~12 KB on a real
	// dev revision, so a single call spent ~24 KB of the window saying one
	// thing twice. The structured form is the more useful of the two when it
	// exists, so it travels alone.
	if len(res.JSON) > 0 {
		out["json"] = res.JSON
	} else {
		out["output"] = res.Stdout
	}
	if res.ExitCode != 0 {
		out["note"] = "A non-zero exit code means the command has something to report, not that it failed. Read the output."
	}
	if res.Stderr != "" {
		out["stderr"] = res.Stderr
	}
	if res.Truncated {
		out["truncated"] = true
	}
	if res.Files > 0 {
		out["filesMaterialised"] = res.Files
	}
	return jsonResult(out)
}

// hfErrorResult says what went wrong without putting infrastructure in front of
// the model. ErrNotConfigured is the one worth naming plainly: it means the
// stage is missing an environment variable, so the honest answer is that the
// capability is unavailable here rather than that the film is fine.
func hfErrorResult(err error) string {
	return jsonResult(map[string]any{
		"ok":    false,
		"error": "the renderer could not be reached: " + err.Error(),
	})
}
