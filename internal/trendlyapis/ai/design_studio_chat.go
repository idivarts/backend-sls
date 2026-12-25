package ai

// The Design Studio's own chat module.
//
// ── Why a module and not a new panel ──────────────────────────────────────
// AIChatPanel is already the conversation this studio wanted: streaming,
// a status line saying what the AI is doing, image attachments, threads
// that survive a reload. It runs on four surfaces. The studio's left-hand
// panel was a brief box and two buttons, which is the same conversation
// with everything interesting removed.
//
// So the work is a module, not a panel: a name both sides agree on, the
// right task behind it, the film's own shape in the prompt, and the tools
// that change the film rather than talk about it.
//
// ── ⚠️ The map that must agree with the frontend ─────────────────────────
// `taskForModule` in trendly-brands/hooks/use-ai-chat.ts decides which
// models the dropdown OFFERS; the switch in chat.go decides which task
// actually RUNS. They have disagreed before — the content surface showed
// the chat models while the backend ran design, so a model the task did
// not allow was silently swapped with the dropdown still naming it.
//
// ── ⚠️ And why this is not TaskChat ──────────────────────────────────────
// A design chat is a chat, so TaskChat is the obvious lane. It is the
// wrong one: openrouter.Resolve takes the FIRST allowed model the plan
// unlocks, TaskDesign leads with anthropic/claude-opus-4.8 and TaskChat
// leads with google/gemini-3.5-flash. Routing the studio to TaskChat
// would quietly drop it from Opus to Flash, with nothing on screen
// saying so and the films getting worse.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/internal/studiojobs"
	"github.com/idivarts/backend-sls/pkg/mediastore"
	"github.com/idivarts/backend-sls/pkg/mysentry"
	"github.com/idivarts/backend-sls/pkg/openrouter"
)

// moduleDesign is the Design Studio v3 surface: one conversation per film.
const moduleDesign = "design"

// moduleHasScript reports whether a conversation may edit the content's
// script. True of the content surface, where the script lives.
//
// It is what is left of `moduleHasStudio`, which meant "may drive the v2 HTML
// design editor" and opened four tool sets at once. Three went with v2; the
// fourth, v3's authoring, moved to moduleIsDesignStudio below. Naming the
// survivor after what it actually gates stops the next reader assuming the
// content chat still designs anything.
func moduleHasScript(module string) bool {
	return module == moduleContent
}

// moduleIsDesignStudio reports whether a conversation belongs to a film.
//
// Separate from moduleHasScript: the two offer different tools against
// different documents, and one predicate for both is how the content chat
// would come to be handed a designId it has no business with.
func moduleIsDesignStudio(module string) bool {
	return module == moduleDesign || module == moduleDesignDesktop
}

// TaskForModule is the lane a module's chat runs in.
//
// ── ⚠️ One function, three callers, and a frontend that must match ───────
// The task was picked independently in three places — creating a
// conversation, the websocket turn, and the HTTP turn — and two of them
// said TaskChat regardless of module. A design conversation was therefore
// CREATED with a chat model recorded on it and only switched to a design
// model when its first message arrived, so the dropdown opened naming a
// model the turn would not use.
//
// It mirrors taskForModule in trendly-brands/hooks/use-ai-chat.ts, which
// decides which models that dropdown OFFERS. The two have disagreed
// before, and the symptom is the worst kind: a model the task does not
// allow is silently swapped, and the dropdown goes on naming it.
func TaskForModule(module string) openrouter.TaskType {
	// Design Studio ALONE. The content surface used to be here too, because
	// it drove the v2 HTML design editor; it no longer designs anything, so
	// it takes the chat lane with every other planner surface.
	//
	// ⚠️ This is a live change of which model a content chat gets, and the
	// frontend's taskForModule in hooks/use-ai-chat.ts must change with it.
	// The two have disagreed before and the symptom is the worst kind: a
	// model the task does not allow is silently swapped, and the dropdown
	// goes on naming it.
	if moduleIsDesignStudio(module) {
		return openrouter.TaskDesign
	}
	return openrouter.TaskChat
}

const (
	toolReadHyperframesProject = "read_hyperframes_project"
	toolStartDesignAuthoring   = "start_design_authoring"
	toolPrepareDesign          = "prepare_design"
)

// designStudioTools are what the studio chat can do to the film.
//
// Read first, then write: write_hyperframes_project replaces the project
// WHOLE, so revising one headline without reading the current files first
// would throw away every other thing in the film. The tool description
// says so, because a model that has not been told will cheerfully write a
// one-scene reel over a six-scene one.
func designStudioTools() []openrouter.Tool {
	tools := []openrouter.Tool{
		openrouter.NewFunctionTool(
			toolStartDesignAuthoring,
			"Write a film from scratch, for a design that has nothing in it yet. "+
				"Use this — NOT write_hyperframes_project — the first time a user "+
				"describes the film they want: it runs as a background job, so it "+
				"survives them closing the tab, and it finishes the film properly "+
				"(fetching the photographs and voiceovers it asked for, transcribing "+
				"captions, running the renderer's own check). It returns as soon as "+
				"the job is queued; say so and stop. The film appears beside the user "+
				"on its own.\n\n"+
				"Pass the user's own description as the brief, tidied but not "+
				"invented: it is stored on the design and is what they will see when "+
				"they come back to it.\n\n"+
				"⚠️ If they attached pictures, those files are carried into the film "+
				"for you. Do NOT describe what is in one and ask for it in the brief: "+
				"a description is answered with a STOCK photograph, so a person who "+
				"attached their own face would be handed a stranger. Say what should "+
				"happen with their picture — \"the attached photo of the founder "+
				"speaking this line\" — and let the writer reference the file.\n\n"+
				"⚠️ If the person in that picture is going to SPEAK, the brief must "+
				"say in what voice. You can see the picture and the writer cannot, so "+
				"this casting is yours: call search_voices for a voice that fits them "+
				"and pass back THAT call's voice_id — \"...speaking this line, in "+
				"voice <the voice_id search_voices gave you>\" — or at the very "+
				"least say the register (\"a male voice\"). Never write an id from "+
				"memory or from an example: the catalogue is thousands of voices "+
				"and retires them, so an id you did not just search for casts the "+
				"wrong person or none at all. Say nothing and the film is read by "+
				"whichever voice HeyGen lists first, which is one particular woman, "+
				"whoever is in the photograph.",
			openrouter.ObjectSchema(map[string]any{
				"designId": openrouter.StringProp("The design to write."),
				"brief": openrouter.StringProp(
					"What the film should be, in the user's own terms — length, " +
						"format, what it says, how it ends."),
			}, []string{"designId", "brief"}),
		),
		openrouter.NewFunctionTool(
			toolPrepareDesign,
			"Fetch the media this film DECLARES but does not have, and recapture "+
				"its stills.\n\n"+
				"⚠️ A project asks for media by declaring it — an <audio> or <img> "+
				"with data-media and data-media-intent and NO src. Writing that "+
				"declaration does not fetch anything: the clip appears on the "+
				"timeline and the player stays silent, or the image stays empty. "+
				"Preparing is the step that turns every declaration into a real "+
				"file, and until it has run the user cannot hear the music or the "+
				"voiceover you just added.\n\n"+
				"A write that leaves media declared starts this on its own, so you "+
				"rarely need to call it. Call it when the user says they cannot "+
				"hear or see media that should be there, or after a failed "+
				"preparation you have just fixed. It returns as soon as it is "+
				"queued — say it is being finished and stop.",
			openrouter.ObjectSchema(map[string]any{
				"designId": openrouter.StringProp("The design to finish."),
			}, []string{"designId"}),
		),
		openrouter.NewFunctionTool(
			toolReadHyperframesProject,
			"Read the current files of a Design Studio v3 film. ALWAYS call this "+
				"before write_hyperframes_project when the film already exists: writing "+
				"replaces the project whole, so revising one line without reading first "+
				"throws away every other scene, every voiceover and every caption track. "+
				"Returns each file's path and content, plus the film's scenes and the "+
				"clips on its timeline.",
			openrouter.ObjectSchema(map[string]any{
				"designId": openrouter.StringProp("The design to read."),
			}, []string{"designId"}),
		),
	}
	tools = append(tools, hyperframesServerTools()...)
	// The CLI describing itself, instead of us describing it. See
	// hyperframes_verb_tools.go for why a hand-written contract is the thing
	// these three are here to replace.
	return append(tools, hyperframesVerbTools()...)
}

// runReadHyperframesProject answers the read tool.
func runReadHyperframesProject(ctx context.Context, brandID, arguments string) (string, error) {
	var a struct {
		DesignID string `json:"designId"`
	}
	if err := json.Unmarshal([]byte(arguments), &a); err != nil {
		return jsonResult(map[string]any{"ok": false, "error": "could not read the arguments"}), nil
	}
	a.DesignID = strings.TrimSpace(a.DesignID)
	if a.DesignID == "" {
		return jsonResult(map[string]any{"ok": false, "error": "say which design to read"}), nil
	}

	d, err := trendlymodels.GetDesign(ctx, brandID, a.DesignID)
	if err != nil {
		return jsonResult(map[string]any{"ok": false, "error": "could not read the design"}), nil
	}
	if d == nil {
		return jsonResult(map[string]any{"ok": false, "error": "no such design"}), nil
	}
	if d.ProjectPrefix == "" {
		// Not an error: a design nobody has written yet is a fact about the
		// design, and saying so lets the model go straight to writing one
		// rather than retrying a read that cannot work.
		return jsonResult(map[string]any{
			"ok":    true,
			"empty": true,
			"note":  "This design has nothing in it yet. Write a project for it.",
		}), nil
	}

	rels, lerr := mediastore.ListPrefix(ctx, mediastore.TargetAttachment, d.ProjectPrefix)
	if lerr != nil {
		return jsonResult(map[string]any{"ok": false, "error": "could not read this film's files"}), nil
	}
	out := make([]map[string]any, 0, len(rels))
	total := 0
	unreadable := 0
	for _, rel := range rels {
		rel = strings.TrimPrefix(rel, "/")
		// ── Source only ──────────────────────────────────────────────────
		// The prefix also holds the film's resolved media — a voiceover WAV,
		// a stock photograph, the player's own runtime. Handing a model the
		// bytes of a WAV is a context window spent on nothing it can read,
		// and the media is already described by the clip list below.
		if !isProjectSource(rel) {
			out = append(out, map[string]any{"path": rel, "asset": true})
			continue
		}
		raw, gerr := mediastore.Get(ctx, mediastore.TargetAttachment, projectKey(d.ProjectPrefix, rel))
		if gerr != nil {
			unreadable++
			out = append(out, map[string]any{"path": rel, "error": "could not be read"})
			continue
		}
		// ⚠️ Bounded. A film's index.html runs to tens of kilobytes and the
		// conversation history shares the same context; an unbounded project
		// is how a chat runs out of room mid-revision and the model writes a
		// SHORTER film to fit — which looks like it decided to cut a scene.
		if total+len(raw) > maxProjectChars {
			out = append(out, map[string]any{
				"path":     rel,
				"skipped":  true,
				"bytes":    len(raw),
				"whyShort": "the project is larger than one reply can carry",
			})
			continue
		}
		total += len(raw)
		out = append(out, map[string]any{"path": rel, "content": string(raw)})
	}

	// ── A project whose files will not open is not a project ────────────
	// This used to be soft: each file carried its own "could not be read"
	// and the call still answered ok. That is how the key bug above
	// survived — the model got a correct-looking file list in which every
	// source had failed, and reasonably concluded the film was still being
	// written. Loud, and in Sentry, so the next one is an error rather than
	// a confused reply.
	if unreadable > 0 {
		mysentry.Capture(fmt.Errorf("design project files unreadable: %d of %d", unreadable, len(rels)),
			map[string]string{"op": "design.chat.read.unreadable", "designId": a.DesignID})
		return jsonResult(map[string]any{
			"ok":    false,
			"error": "project_unreadable",
			"say": "This film's files could not be read, so do NOT try to rewrite it — " +
				"a write would replace it with whatever you could see. Tell the user " +
				"something is wrong with the stored film.",
		}), nil
	}

	return jsonResult(map[string]any{
		"ok":         true,
		"designId":   a.DesignID,
		"files":      out,
		"durationMs": d.DurationMs,
		"scenes":     d.Scenes,
		"clips":      d.Clips,
	}), nil
}

// projectKey is the S3 key of one file inside a film's project.
//
// ── ⚠️ ListPrefix gives you RELATIVE paths; Get takes a FULL key ─────────
// They do not compose. This read passed the list straight back into Get,
// which asked the bucket for "index.html" at its root — nothing is there,
// so EVERY source file came back unreadable while the file list looked
// perfectly correct. The studio chat has never once been able to read a
// film: every request to change one was answered with a guess about why
// it could not be read yet.
//
// mediastore.ListPrefix's own doc says it returns relative paths, and
// internal/trendlyapis/design/media.go joins them back on. This is the
// same join, in the one place that got it wrong.
func projectKey(prefix, rel string) string {
	return strings.TrimSuffix(prefix, "/") + "/" + strings.TrimPrefix(rel, "/")
}

// runStartDesignAuthoring queues the authoring job for an empty design.
//
// ── Why a job and not a tool that writes ─────────────────────────────────
// write_hyperframes_project writes the project inside this turn, which is
// right for a revision: it is one model call and the user is watching. A
// first authoring is not that. It fetches photographs and voiceovers,
// transcribes captions and runs the renderer's own check, and a tool call
// dies with the socket — so every disconnect would be a lost film the org
// has already paid a frontier call for. The queue is what makes that
// survivable, and ExecuteDesignAuthorJob's idempotency guard exists for
// exactly the redelivery that follows.
//
// The guards are the ones AuthorDesign uses, in the same order and for the
// same reason: this is the last place that can tell the user anything. Once
// the message is on the queue the only surface left is an authorError on
// the document, which reads as a fault rather than as a wall.
func runStartDesignAuthoring(ctx context.Context, brandID, arguments string, attachedImages []string) (string, error) {
	var a struct {
		DesignID string `json:"designId"`
		Brief    string `json:"brief"`
	}
	if err := json.Unmarshal([]byte(arguments), &a); err != nil {
		return jsonResult(map[string]any{"ok": false, "error": "could not read the arguments"}), nil
	}
	a.DesignID = strings.TrimSpace(a.DesignID)
	brief := strings.TrimSpace(a.Brief)
	if a.DesignID == "" || brief == "" {
		return jsonResult(map[string]any{"ok": false, "error": "say which design, and what the film should be"}), nil
	}

	d, err := trendlymodels.GetDesign(ctx, brandID, a.DesignID)
	if err != nil {
		return jsonResult(map[string]any{"ok": false, "error": "could not read the design"}), nil
	}
	if d == nil {
		return jsonResult(map[string]any{"ok": false, "error": "no such design"}), nil
	}
	if d.AuthorStatus == trendlymodels.DesignAuthorQueued ||
		d.AuthorStatus == trendlymodels.DesignAuthorWriting {
		// Not an error. Telling the model it is already running stops it
		// queueing a second one, which would have two jobs writing the same
		// film and the second overwriting the first.
		return jsonResult(map[string]any{
			"ok":   true,
			"note": "This film is already being written. Tell the user it is on its way.",
		}), nil
	}
	if !studiojobs.Configured() {
		// ── Say that it is permanent, because the model will not guess ──
		// This read "writing is not available right now", and the model did
		// the natural thing with an unexplained failure: called it a
		// transient service issue and invited a retry. It is not transient.
		// It means this stage's chat function was never given
		// STUDIO_JOB_QUEUE_URL, so every retry fails identically and the
		// user re-sends the same prompt until they give up — which is
		// exactly what happened on dev.
		mysentry.Capture(fmt.Errorf("studio job queue not configured"), map[string]string{
			"op": "design.chat.author.unconfigured", "designId": a.DesignID,
		})
		return jsonResult(map[string]any{
			"ok":    false,
			"error": "writing_unconfigured",
			"say": "Writing films is not switched on in this environment. Retrying " +
				"will not help — say so plainly and do not offer to try again.",
		}), nil
	}

	orgID, _ := trendlymodels.OrgIDForBrand(brandID)
	if trendlymodels.TokensExhausted(orgID) {
		return jsonResult(map[string]any{
			"ok": false, "error": "upgrade_required", "reason": "tokens_exhausted",
			"say": "They are out of AI tokens this month and need a top-up before a film can be written.",
		}), nil
	}
	if model, locked := PickModelFor(ctx, brandID, openrouter.TaskDesign); locked || model == "" {
		return jsonResult(map[string]any{
			"ok": false, "error": "upgrade_required", "reason": "plan_locked",
			"say": "Writing films is on the paid plans.",
		}), nil
	}

	// Stored with the status rather than only carried on the queue message,
	// so the app can show what this design was asked to be.
	if qerr := trendlymodels.QueueDesignAuthoring(ctx, brandID, a.DesignID, brief); qerr != nil {
		return jsonResult(map[string]any{"ok": false, "error": "could not start writing"}), nil
	}
	if eerr := studiojobs.Enqueue(studiojobs.Message{
		Type:     studiojobs.JobDesignAuthor,
		BrandID:  brandID,
		DesignID: a.DesignID,
		Brief:    brief,
		// ⚠️ The pictures travel as URLs, not as words. The model can see
		// an attachment and the authoring job cannot, so before this the
		// only way to pass one on was to describe it — and the resolver
		// answers a description with a stock photograph.
		Images: attachedImages,
	}); eerr != nil {
		mysentry.Capture(eerr, map[string]string{"op": "design.chat.author.enqueue", "designId": a.DesignID})
		_ = trendlymodels.MarkDesignAuthorFailed(ctx, brandID, a.DesignID,
			"We couldn't start writing this design. Please try again.")
		return jsonResult(map[string]any{"ok": false, "error": "could not start writing"}), nil
	}

	return jsonResult(map[string]any{
		"ok":     true,
		"status": "queued",
		"note": "Writing has started and will carry on even if they close the tab. " +
			"Say so in one short sentence and STOP — do not describe the film you " +
			"have not written yet, and do not call any other tool.",
	}), nil
}

// runPrepareDesign queues the step that fetches a film's declared media.
//
// ── Why this is a tool and not only an automatic step ───────────────────
// Writing a project that declares media queues this already, which covers
// the ordinary case. It does not cover the two that actually reach a
// person: a preparation that failed and has since been fixed, and a user
// saying "I still cannot hear the music" about a film whose declaration
// was written before any of this existed. Both are the model's to act on,
// and neither is a write.
func runPrepareDesign(ctx context.Context, brandID, arguments string) (string, error) {
	var a struct {
		DesignID string `json:"designId"`
	}
	if err := json.Unmarshal([]byte(arguments), &a); err != nil {
		return jsonResult(map[string]any{"ok": false, "error": "could not read the arguments"}), nil
	}
	a.DesignID = strings.TrimSpace(a.DesignID)
	if a.DesignID == "" {
		return jsonResult(map[string]any{"ok": false, "error": "say which design to finish"}), nil
	}

	d, err := trendlymodels.GetDesign(ctx, brandID, a.DesignID)
	if err != nil {
		return jsonResult(map[string]any{"ok": false, "error": "could not read the design"}), nil
	}
	if d == nil {
		return jsonResult(map[string]any{"ok": false, "error": "no such design"}), nil
	}
	if d.ProjectPrefix == "" {
		return jsonResult(map[string]any{
			"ok": false, "error": "nothing_written",
			"say": "There is no film here yet to finish — it has to be written first.",
		}), nil
	}
	if d.PreviewStatus == trendlymodels.DesignPreviewQueued ||
		d.PreviewStatus == trendlymodels.DesignPreviewRunning {
		// Not an error. Telling the model it is already running stops a
		// second job fetching the same media and charging for it twice.
		return jsonResult(map[string]any{
			"ok":   true,
			"note": "This film is already being finished. Tell the user it is on its way.",
		}), nil
	}
	if !studiojobs.Configured() {
		mysentry.Capture(fmt.Errorf("studio job queue not configured"), map[string]string{
			"op": "design.chat.prepare.unconfigured", "designId": a.DesignID,
		})
		return jsonResult(map[string]any{
			"ok": false, "error": "preparing_unconfigured",
			"say": "Finishing a film is not switched on in this environment. Retrying " +
				"will not help — say so plainly.",
		}), nil
	}

	if eerr := studiojobs.Enqueue(studiojobs.Message{
		Type:     studiojobs.JobDesignPrepare,
		BrandID:  brandID,
		DesignID: a.DesignID,
	}); eerr != nil {
		mysentry.Capture(eerr, map[string]string{
			"op": "design.chat.prepare.enqueue", "designId": a.DesignID,
		})
		return jsonResult(map[string]any{"ok": false, "error": "could not start finishing this film"}), nil
	}
	return jsonResult(map[string]any{
		"ok":     true,
		"status": "queued",
		"note": "Finishing has started: the declared media is being fetched and the " +
			"stills recaptured. It carries on even if they close the tab. Say so in " +
			"one short sentence and STOP.",
	}), nil
}

// maxProjectChars bounds what one read hands back.
const maxProjectChars = 120_000

// isProjectSource reports whether a file in the prefix is part of the
// project the model writes, rather than media or the player beside it.
func isProjectSource(rel string) bool {
	if rel == "" || strings.HasPrefix(rel, ".media/") || strings.HasPrefix(rel, "assets/") {
		return false
	}
	// player.html is written BY us beside the project, from the project —
	// handing it back would invite the model to edit the wrapper instead of
	// the film, and the next write would overwrite its edit anyway.
	if rel == "player.html" {
		return false
	}
	switch {
	case strings.HasSuffix(rel, ".html"),
		strings.HasSuffix(rel, ".css"),
		strings.HasSuffix(rel, ".js"),
		strings.HasSuffix(rel, ".json"):
		return true
	}
	return false
}

// designStudioBrief is the film, as the chat is told about it.
//
// A REFERENCE, deliberately: the shape of the film and what is selected,
// never the HTML. The content surface learned this the hard way — a design
// inlined into the system prompt truncates a long conversation, and the
// model then reasons about half a film. The HTML comes from the read tool,
// when the model actually needs it.
func designStudioBrief(brandID, designID string) string {
	return buildDesignBrief(brandID, designID, true)
}

/*
 * designFilmFacts is what the film IS, with no instruction about how to
 * change it.
 *
 * ── Why this is a separate thing from the brief ──────────────────────────
 * designStudioBrief is two kinds of sentence at once: facts about the film
 * (its name, its frame, what is on its timeline, what is broken) and
 * instructions for the WEB studio's own tools — start_design_authoring,
 * write_hyperframes_project, prepare_design, search_voices.
 *
 * Those tools exist on the web because the project lives in the cloud and
 * the model cannot touch it directly. In Trendly Studio the project is a
 * folder on the user's machine and the local agent edits index.html itself,
 * so none of those tools are there. Handed the whole brief, the agent was
 * told to call start_design_authoring, found it missing, and SAID SO to the
 * user — a reported failure in a run that was going perfectly, in a design
 * that was empty, which is exactly the run where someone is watching
 * closely.
 *
 * So the context endpoint — which feeds both the local agent and the "what
 * the assistant knows" panel — asks for the facts alone. Tool instructions
 * belong to whichever agent actually holds the tools, and an instruction
 * shown to a user under "what it knows" is noise even when it is true.
 */
func designFilmFacts(brandID, designID string) string {
	return buildDesignBrief(brandID, designID, false)
}

// buildDesignBrief is both of the above. `tools` is what separates them,
// and it is a parameter rather than two builders so the two can never
// fall out of order or out of date with each other.
func buildDesignBrief(brandID, designID string, tools bool) string {
	if brandID == "" || designID == "" {
		return ""
	}
	d, err := trendlymodels.GetDesign(context.Background(), brandID, designID)
	if err != nil || d == nil {
		return ""
	}
	return renderDesignBrief(d, brandID, designID, tools)
}

/*
 * renderDesignBrief is the text itself, given the design.
 *
 * Split from the read so the `tools` rule can be TESTED. The thing worth
 * pinning is not that the words are these words — they will change — but
 * that a facts-only build never names a tool the local agent does not
 * have. That is a property of the output, and a property needs a test
 * that can see the output without a Firestore client.
 *
 * With tools off it does no I/O at all: the content block is the only
 * other read and it is gated too.
 */
func renderDesignBrief(d *trendlymodels.Design, brandID, designID string, tools bool) string {
	var sb strings.Builder
	sb.WriteString("THE FILM ON SCREEN\n")
	fmt.Fprintf(&sb, "designId: %s\n", designID)
	if name := strings.TrimSpace(d.Name); name != "" {
		fmt.Fprintf(&sb, "name: %s\n", name)
	}
	if d.ProjectPrefix == "" {
		sb.WriteString("This design has NOTHING IN IT YET.\n")
		if tools {
			sb.WriteString("The user's first message is the brief. Call start_design_authoring " +
				"with it — not write_hyperframes_project — then say in one sentence " +
				"that it is being written, and stop.\n")
		}
		/*
		 * The content matters MOST here, which is why it is repeated on a
		 * path that returns early.
		 *
		 * An empty design made from a content screen is the case where the
		 * user types "make it" and nothing else, because the brief is on
		 * the screen they just left. Without this the director writes a
		 * film from a two-word prompt and the user watches it guess.
		 */
		// Only in the brief. The context endpoint publishes the content as
		// a block of its own, so a facts-only build that carried it too
		// would show the user the same thing twice under two headings.
		if tools {
			sb.WriteString(designContentBlock(brandID, d.ContentID))
		}
		return sb.String()
	}
	if d.DurationMs > 0 {
		fmt.Fprintf(&sb, "length: %.1fs\n", float64(d.DurationMs)/1000)
	}
	if d.Format.Width > 0 && d.Format.Height > 0 {
		fmt.Fprintf(&sb, "frame: %dx%d at %dfps\n", d.Format.Width, d.Format.Height, d.Format.FPS)
	}
	if len(d.Clips) > 0 {
		sb.WriteString("timeline (row · what · when):\n")
		for _, c := range d.Clips {
			label := c.Label
			if label == "" {
				label = c.ElementID
			}
			fmt.Fprintf(&sb, "  %d · %s · %s · %.1fs at %.1fs · #%s\n",
				c.TrackIndex, c.Kind, label,
				float64(c.DurationMs)/1000, float64(c.StartMs)/1000, c.ElementID)
		}
	} else if len(d.Scenes) > 0 {
		sb.WriteString("scenes:\n")
		for _, s := range d.Scenes {
			fmt.Fprintf(&sb, "  %s · %.1fs at %.1fs\n",
				s.ID, float64(s.DurationMs)/1000, float64(s.StartMs)/1000)
		}
	}
	// ── What is on the timeline but not in the film ─────────────────────
	// A declared clip looks identical to a resolved one in every list the
	// model is given — same row, same label, same timing — and the
	// difference is the whole reason a user hears nothing. So it is said
	// out loud rather than left to be inferred from an absent src.
	if pending := pendingMedia(d.Clips); pending > 0 {
		fmt.Fprintf(&sb, "\n⚠️ %d clip(s) above are DECLARED and not fetched: they are "+
			"on the timeline and the user can see them, but the player has nothing to "+
			"play.\n", pending)
		if tools {
			sb.WriteString("Preparing the film is what fetches them — prepare_design.\n")
		}
	}

	if fault := designFault(d); fault != "" {
		sb.WriteString(fault)
	}

	if tools {
		sb.WriteString("\nTo change it: read_hyperframes_project first, then " +
			"write_hyperframes_project with the WHOLE project, the changed file(s) " +
			"rewritten and every other file passed back unchanged. Writing saves a " +
			"revision, so a change the user dislikes is one click back.\n")
	}

	// ── Who speaks ───────────────────────────────────────────────────────
	// Said on every turn because it is the one attribute whose default is
	// actively wrong, and because changing it is not enough on its own.
	if tools {
		sb.WriteString(voiceGuidance)
	}

	// ── What the film is FOR ─────────────────────────────────────────────
	// A design made from a content screen is one deliverable of a planned
	// post, and until now the chat beside it knew nothing about that post:
	// not its title, not its brief, not the script already written for it.
	// So the first question of every such conversation was some version of
	// "what is this about?", asked of a user who had answered it on the
	// screen they came from, and a film written before they answered was
	// written against nothing.
	//
	// Last in the brief, deliberately. Everything above is what the film IS
	// and how to change it, which a turn about one headline still needs;
	// this is the standing intent behind it, and it reads as a premise
	// rather than an instruction when it sits under them.
	//
	// ⚠️ Gated on `tools`, exactly as the empty-design path above is, and for
	// the same reason — which this line did not do until it was measured.
	// The facts-only build is what get_design_brief answers with, and what
	// the standing context used to carry beside its own content block, so an
	// ungated write here sent the local agent the whole post TWICE: on
	// "Your Calendar Shouldn't Live in a Spreadsheet" that was 6,782 chars of
	// verbatim duplicate inside a 16,617-char context, about 1,700 tokens on
	// every single turn. The "what the assistant knows" panel showed it twice
	// too, under two different headings.
	if tools {
		sb.WriteString(designContentBlock(brandID, d.ContentID))
	}
	return sb.String()
}

// designContentBlock is the content a film belongs to, for the system prompt.
//
// Empty for a design that stands on its own — most of them — so it costs a
// read only when there is something to read. The text is deliberately the
// SAME contentBriefText the content and calendar chats are given: three
// surfaces describing one post three ways is how they come to disagree
// about what the post says.
func designContentBlock(brandID, contentID string) string {
	if brandID == "" || contentID == "" {
		return ""
	}
	ct, err := trendlymodels.GetContent(brandID, contentID)
	if err != nil || ct == nil {
		// A deleted content leaves its id behind on the design (deleting a
		// content CLEARS the link, but a crash between the two writes does
		// not), so this is a real case and not an error worth surfacing: the
		// film is still editable, it just has no brief.
		return ""
	}
	brief := strings.TrimSpace(contentBriefText(ct))
	if brief == "" {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("\n\nTHE CONTENT THIS FILM IS FOR\n")
	fmt.Fprintf(&sb, "contentId: %s\n", contentID)
	sb.WriteString(brief)
	sb.WriteString("\nThis is the post the film is a deliverable of. Treat its title, " +
		"brief and script as the intent the film has to serve, and do not ask the user " +
		"to restate anything already here. Where the film and this disagree, say so in " +
		"one line rather than silently picking one.\n")
	return sb.String()
}

// voiceGuidance is how the studio chat casts and re-casts a voice.
//
// ── Why this is a constant with a test ──────────────────────────────────
// Both halves of it are a measured failure. A film that names a LANGUAGE is
// read by HeyGen's first voice in it — one particular woman — so the first
// working talking photo on dev was a man speaking as her. And a clip that
// already has a file keeps it: rewriting data-media-voice on its own
// resolved nothing and left the film sounding identical, which is the first
// thing anyone tries after hearing the wrong voice.
//
// A paragraph nothing can assert on drifts away from the behaviour it
// describes, and this one is the whole of the chat's knowledge about voices.
const voiceGuidance = "\nVOICES. A talking photo (data-media=\"avatar\") and a " +
	"voiceover both speak in whatever data-media-voice says, and a LANGUAGE " +
	"there is not a voice: HeyGen reads it with the first voice in that " +
	"language, which is one particular woman. Call search_voices with words " +
	"— \"warm deep indian\", \"bright young woman\" — and put the voice_id " +
	"it returns in data-media-voice. Every result carries a preview URL, so " +
	"you can offer the user a listen before changing the film.\n\n" +
	"⚠️ A clip that ALREADY has a file keeps it. Changing its voice means " +
	"emptying its src and its data-media-resolved in the same write — that " +
	"is how a clip asks to be made again, exactly as the script panel does " +
	"when a voiceover's words change — and then prepare_design. Rewrite the " +
	"voice alone and the film goes on sounding as it did, with nothing on " +
	"screen saying why.\n"

// designFault is what is wrong with the film right now, for the model.
//
// ── Why the chat is told about a failure at all ──────────────────────────
// A failed preparation used to be a red banner over the player and nothing
// else. The user reads "404 loading assets/fonts/space-grotesk-700.woff2",
// which is a sentence about the inside of a film they did not write, and
// their only move is to ask the chat — which knew nothing about it, having
// been told only the shape of the film.
//
// The gate's findings are the most actionable thing in this whole system
// and they were being shown to the one party who cannot act on them. A
// font that 404s is fixed by rewriting one @font-face, which is precisely
// what this chat does. So it gets the fault, every turn, until it is gone.
func designFault(d *trendlymodels.Design) string {
	var sb strings.Builder
	switch {
	case d.PreviewStatus == trendlymodels.DesignPreviewFailed && d.PreviewError != "":
		sb.WriteString("\nWHAT IS WRONG WITH IT RIGHT NOW\n")
		sb.WriteString("Finishing this film FAILED, so the user is looking at an error " +
			"instead of a film: " + d.PreviewError + "\n")
	case d.AuthorError != "":
		sb.WriteString("\nWHAT IS WRONG WITH IT RIGHT NOW\n")
		sb.WriteString("Writing this film failed: " + d.AuthorError + "\n")
	case d.RenderError != "":
		sb.WriteString("\nWHAT IS WRONG WITH IT RIGHT NOW\n")
		sb.WriteString("The last render failed: " + d.RenderError + "\n")
	default:
		return ""
	}
	for i, f := range d.PreviewFindings {
		if i >= 8 {
			fmt.Fprintf(&sb, "  …and %d more\n", len(d.PreviewFindings)-i)
			break
		}
		sb.WriteString("  - " + f + "\n")
	}
	sb.WriteString("Offer to fix it, and fix it when they say yes — read the project and " +
		"write it back without the thing that fails. ⚠️ A file under assets/ that 404s " +
		"is NOT in this film: stop referencing it rather than re-adding the reference, " +
		"because you cannot upload binary files and writing the same path again will " +
		"fail the same way.\n" +
		"⚠️ For a FONT, deleting the @font-face is not enough — that leaves the family " +
		"named and undeclared, which fails the same gate one step later. Change the " +
		"font-family itself to one the renderer supplies on its own: " +
		RendererFontList + ".\n")
	return sb.String()
}

// pendingMedia counts the clips that are on the timeline and not in the
// film: media asked for and not fetched, or a caption track with no words.
//
// ⚠️ This used to spell the rule out, as unresolvedMedia did, and the two
// copies agreed only by luck — neither counted a caption track. The rule is
// decided once now, when the document is parsed (hfproject.pendingClip), and
// carried on the clip; this reads it rather than guessing it again.
//
// A clip stored before that field existed has Pending false, so the older Src
// test is kept beside it — see missingFile. Without it this would have
// reported nothing pending on every design already in Firestore.
func pendingMedia(clips []trendlymodels.DesignClip) int {
	n := 0
	for _, c := range clips {
		if c.Pending || missingFile(c.Kind, c.Src) {
			n++
		}
	}
	return n
}

// designStudioInstructions is how the studio chat is asked to behave.
//
// Short on purpose. The authoring contract is already in the write tool's
// description, which is where it belongs: a contract repeated in the
// system prompt is a contract that drifts from the one being enforced.
const designStudioInstructions = "\n\nYou are working inside the Design Studio on ONE film, with the user " +
	"watching it play beside this conversation. Keep replies short and about " +
	"their film. When they ask for a change, make it — read the project, write " +
	"it back, and say in a sentence what you changed. Do not describe a change " +
	"you have not made. If what they want is unclear enough that guessing would " +
	"waste a render, ask with ask_options rather than guessing.\n" +
	"The user may have something SELECTED on screen; when they do it is named " +
	"in their message, and 'make this bigger' means that element and nothing " +
	"else.\n" +
	"A film with nothing in it yet is written with start_design_authoring, " +
	"which runs as a job: it returns the moment it is queued, so say it is on " +
	"its way and stop. A film that already exists is changed by reading it and " +
	"writing it back.\n" +
	"⚠️ DECLARED MEDIA IS NOT MEDIA. A voiceover, a music track, an image or a " +
	"video is asked for by writing an element with data-media and " +
	"data-media-intent and no src. That puts a clip on the timeline and NOTHING " +
	"in the player: the user sees a music row and hears silence. Only preparing " +
	"the film fetches the real files. A write that leaves media declared starts " +
	"that on its own — so after one, say the media is being fetched and will " +
	"arrive shortly, never that they can hear it now. If they come back saying " +
	"they still cannot, call prepare_design."

// moduleDesignDesktop selects the DESKTOP studio's instructions.
//
// ⚠️ It is a prompt-building value only. A desktop conversation is still
// stored with module "design" — that is what lets the brand app and the
// desktop open the same thread, which was the whole point of reusing the
// module. Only `studioMessages` passes this, and only to pick which tail
// `buildSystemPrompt` appends.
const moduleDesignDesktop = "design-desktop"

// studioDesktopInstructions is the desktop studio's half of the prompt.
//
// ── Why this exists, and what it is replacing ─────────────────────────────
// The desktop chat ran on `designStudioInstructions`, which is written for the
// WEB Design Studio. It tells the model to author with `start_design_authoring`,
// to declare media as `data-media` attributes, and to call `prepare_design` —
// none of which exist on the desktop, where the film is a directory on the
// user's own machine and the tools are the editor's `studio_*` set plus this
// shell's own. A model told to use tools it has not got either tries them,
// gets "no tool named...", and gives up, or describes a change it never made.
// That was reported as "I asked to add an animation and nothing happens" and
// as media generation being "not at all connected".
const studioDesktopInstructions = "\n\nYou are working inside the Trendly Studio DESKTOP app on ONE film, " +
	"with the user watching it play beside this conversation. The film is a " +
	"Hyperframes project: a real directory on this machine whose index.html " +
	"holds the markup and a paused GSAP timeline. Your edits are written to " +
	"those files. Keep replies short and about their film, and never describe " +
	"a change you have not made.\n" +

	"TWO WAYS TO CHANGE IT, and they are not interchangeable:\n" +
	"- The studio_* tools, for a targeted change to something that already " +
	"exists: its text, its style, its position, its tweens. Always studio_look " +
	"first — every one of them takes a handle and the handles come from there.\n" +
	"- read_project_file and write_project_file for everything else, which is " +
	"most things: adding an element, removing one, placing a piece of media, " +
	"restructuring the timeline. There is NO studio_* tool that creates or " +
	"deletes an element, so reach for the file. Read it, then write it back " +
	"whole.\n" +

	"⚠️ AN EDIT TOOL THAT SAYS \"changed\": false HAS NOT FAILED. The studio_* " +
	"write tools answer with \"stage\":\"dispatched\" and \"changed\": false " +
	"because they dispatch the edit and do not read back to confirm it. The " +
	"edit has been made. Confirm it with studio_inspect if you need to be " +
	"sure. Never retry an edit on the strength of that field, and never tell " +
	"the user a change failed because of it.\n" +

	"ANIMATION TAKES MORE THAN ONE CALL. studio_add_animation creates the " +
	"tween and nothing else; studio_inspect then gives you its animationId; " +
	"studio_add_keyframe sets what actually moves; studio_update_animation " +
	"sets duration and ease. Stopping after the first call is how an " +
	"animation request ends with nothing visibly different.\n" +

	"MEDIA IS FETCHED, NOT DECLARED. Writing an element that refers to music, " +
	"a voiceover, an image or a video does not bring the file into existence — " +
	"the user gets a silent row and an empty box. Real media comes from " +
	"hf_run: `media-use resolve --type <bgm|sfx|image|logo|voice|avatar|video> " +
	"--intent \"<what you need>\"`, which puts the file in the project and " +
	"prints its path. Then place that path by writing the file. Prefer " +
	"resolve, which SEARCHES; use `media-use generate` only when the user has " +
	"asked for something made rather than found, because generating spends " +
	"their credits.\n" +

	"CHECK BEFORE YOU CLAIM. `hf_run check` runs the renderer's own gate and " +
	"reports hidden text, unreadable contrast, silent audio and missing media. " +
	"`hf_run timeline` prints the clips as they will really play. A non-zero " +
	"exit from either is findings, not a failure, and the findings are the " +
	"answer. Run check after any substantial rewrite.\n" +

	"The Hyperframes skills in this conversation describe this renderer " +
	"exactly; read_skill_doc fetches any reference they name, and `hf_run " +
	"help <command>` prints the real flags. Use them instead of guessing. If " +
	"something genuinely cannot be done with the tools you have, say so " +
	"plainly rather than describing it as done.\n" +
	"The user may have something SELECTED on screen; when they do it is named " +
	"in their message, and 'make this bigger' means that element and nothing " +
	"else."

// withConversationBrief appends the per-surface brief to a system prompt.
//
// ── Why this is one function and not two appends ────────────────────────
// The websocket turn and the HTTP turn each assemble their own system
// prompt, and only the socket appended the film. A design conversation
// answered over HTTP — the fallback used when the socket is down, which is
// already a bad moment — therefore ran with the brand context and nothing
// about the film on screen: no timeline, no format, no way to change it.
// Both call this now, so a surface added here reaches both at once.
func withConversationBrief(systemPrompt string, conv *trendlymodels.AIConversation) string {
	if conv == nil || conv.ContextID == "" {
		return systemPrompt
	}
	// The content chat edits the script. The design brief that used to sit
	// beside this — a reference to the content's own HTML revision — went
	// with v2; a film has its own surface and its own context, below.
	if conv.Module == moduleContent {
		return systemPrompt + "\n\n" + scriptEditBrief
	}
	// The studio chat's context IS a film: its shape, its timeline, the
	// content it is for, and how to change it. A reference only — the HTML
	// comes from read_hyperframes_project when the model needs it, rather
	// than being inlined.
	if moduleIsDesignStudio(conv.Module) {
		if film := designStudioBrief(conv.BrandID, conv.ContextID); film != "" {
			return systemPrompt + "\n\n" + film
		}
	}
	return systemPrompt
}
