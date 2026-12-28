package design

// The authoring conversation.
//
// ── What replaced the single completion ───────────────────────────────────
// Until this, authoring was one model call: a prompt in, a document out, and
// the first thing that ever looked at the film was the gate in the render
// worker — minutes later, after the media had been paid for, with the user
// watching. Half the designs written against a real brief came back refused,
// and the two worst failures were both things the model could have seen for
// itself:
//
//   • "Text is hidden beneath an opaque element." A z-index the model could
//     have measured in ten free seconds reached the user as a broken film.
//   • "I added captions" over a container nothing will ever fill. `timeline`
//     prints the clips as they will really play; nothing was reading it.
//
// So the job hands the model the loop the chat has had all along: write the
// project, run the renderer's own commands against it, read what they say,
// write it again. The expensive part of authoring is the media and the
// render, and both happen AFTER this; a repair inside the conversation costs
// one completion and nothing else.
//
// ── Why the gate is also run by us, not only by the model ─────────────────
// A model told to check its work sometimes says it did. The loop therefore
// runs `check` itself when the model stops, and pushes the findings back as
// another turn — so a lazy run is repaired exactly like a diligent one, and
// "the film is ready" is a measurement rather than a claim.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/internal/trendlyapis/ai"
	"github.com/idivarts/backend-sls/pkg/hfproject"
	"github.com/idivarts/backend-sls/pkg/mysentry"
	"github.com/idivarts/backend-sls/pkg/openrouter"
)

const (
	// maxAuthorSteps caps the model calls ONE attempt may make.
	//
	// Not a cost limit — the budget is, and at roughly 90 seconds a draft it
	// bites first: twelve minutes of run, minus a preparation and its poll,
	// is about six steps. This is the belt for a model that calls hf_help in
	// a circle.
	//
	// Ten rather than eight because a diligent run spends a step on each of
	// its own answers: write, check, "done", repair, check, "done", repair,
	// check, "done" is nine before the loop has refused anything twice.
	maxAuthorSteps = 10

	// maxAuthorRepairs is how many times this job pushes the gate's findings
	// back at the model inside one attempt.
	//
	// Two, because of what the whole run has to fit inside. A draft is around
	// 90 seconds of frontier model, a check is ten free seconds, and the outer
	// loop still needs a preparation (70s) and its poll (up to 4 minutes)
	// inside authorLoopBudget. Three repairs plus a second attempt does not
	// fit, and a run killed by the Lambda leaves the design at "writing" with
	// nobody working on it.
	maxAuthorRepairs = 2
)

// gateWait caps one call to the verb service.
//
// The service's own Lambda timeout is 60s and `check --json` measured 8.9s on
// a real dev revision, so this is the outer bound rather than the expected
// cost: it exists so a service that never answers costs this run ninety
// seconds instead of the whole budget.
const gateWait = 90 * time.Second

const toolWriteProject = "write_hyperframes_project"

// authorTools is the authoring job's toolset: the project writer, plus the
// three self-describing Hyperframes tools scoped to this one film.
//
// Deliberately the SAME tool name and shape the studio chat uses, so a model
// that has written a project in a chat writes one here the same way — but
// without designId, because the design is the job (see ai.VerbToolsForFilm).
func authorTools() []openrouter.Tool {
	return append([]openrouter.Tool{writeProjectTool()}, ai.VerbToolsForFilm()...)
}

// writeProjectTool's description is deliberately SHORT.
//
// ⚠️ The contract (hfproject.AuthoringContract) is 20-odd KB and it is already
// in this run's system prompt. The chat's copy of this tool carries it in the
// description because a chat has no authoring system prompt; carrying it in
// both here would put the whole contract in the window twice, on every step of
// a loop that can run eight of them.
func writeProjectTool() openrouter.Tool {
	return openrouter.NewFunctionTool(
		toolWriteProject,
		"Write the film: every file of the Hyperframes project, against the "+
			"contract in your instructions. Call it again to replace what you "+
			"wrote — each call is a revision, and the answer tells you what the "+
			"project it stored actually contains.",
		openrouter.ObjectSchema(map[string]any{
			"files": map[string]any{
				"type":        "array",
				"description": "Every file of the project. Must include index.html.",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path": map[string]any{
							"type":        "string",
							"description": "Relative path, e.g. index.html or compositions/hook.html.",
						},
						"content": map[string]any{"type": "string"},
					},
					"required": []string{"path", "content"},
				},
			},
		}, []string{"files"}),
	)
}

// authorDraft is a project this attempt has written and stored.
//
// prefix is what the verb service reads to check it. It is carried here rather
// than read back off the design document because the two are not the same
// thing at the moment it matters: a draft is uploaded and checked BEFORE
// anyone decides it is the film, and pointing the document at an unchecked
// draft is how a broken film becomes the one the user sees.
type authorDraft struct {
	indexHTML string
	prefix    string
	rev       int
	files     int
	// paths are the project's own file paths, needed to tell an assets/ ref
	// the project supplies itself from one only the brand kit could supply.
	paths []string
	// scenes and clips are what the parser made of this draft — the same two
	// lists that went onto the design document. A carousel's slides ARE its
	// top-level scenes, and whether a thing crosses a slide boundary is a
	// question about the clips, so both travel with the draft rather than
	// being re-derived from indexHTML. See author_kinds.go.
	scenes     []trendlymodels.DesignScene
	clips      []trendlymodels.DesignClip
	durationMs int
}

// converse runs one attempt: a bounded tool loop that ends with a project
// this job is willing to prepare.
//
// Returns the model's own index.html, before the brand kit's CSS was injected
// into it — the same contract the single completion had, because that is what
// a rewrite is fed on the next attempt.
func (a *authorRun) converse(ctx context.Context) (string, error) {
	html, err := a.conversation(ctx)
	if err != nil || html == "" {
		return html, err
	}
	// ── The run is over, so the design is authored ───────────────────────
	// persist puts the status back to "writing" after every draft (see the
	// note there), which means SOMETHING has to say when the writing stopped.
	// Without this the app would show "Writing…" over a finished film for
	// ever, since nothing else clears it.
	if merr := trendlymodels.MarkDesignAuthoring(ctx, a.brandID, a.designID, trendlymodels.DesignAuthorDone); merr != nil {
		log.Printf("design %s/%s: could not mark the authoring done: %v", a.brandID, a.designID, merr)
		mysentry.Capture(merr, map[string]string{"op": "design.author.done", "brandId": a.brandID, "designId": a.designID})
	}
	return html, nil
}

// conversation is the loop itself. converse wraps it with the one write that
// says the writing has stopped.
func (a *authorRun) conversation(ctx context.Context) (string, error) {
	msgs := []openrouter.Message{
		{Role: "system", Content: hyperframesAuthoringSystemPrompt(ctx, a.design, a.kit, a.uploads)},
		{Role: "user", Content: a.userMessage()},
	}

	var draft *authorDraft
	repairs := 0
	// Set once per attempt, for the message that ends the run empty-handed.
	stopped := ""

	// ⚠️ Each repair buys back the step that answers it, which is why this is
	// not a plain `step <= maxAuthorSteps`.
	//
	// Measured on dev: a run spent its ten steps writing three drafts of its
	// own accord, the gate then refused the third, the repair turn went into
	// the history — and the loop had no step left to answer it. The film that
	// shipped was the one the gate had just refused, after a run that did
	// everything this phase added and threw the result away at the last line.
	// The free steps are the model's to spend however it likes; a repair is
	// the loop's own turn, and the whole point of the phase is that it lands.
	for step := 1; step <= maxAuthorSteps+repairs; step++ {
		a.remaining = a.left()
		if a.remaining < minGenerationTime {
			stopped = fmt.Sprintf("%s left of the budget at step %d, not enough for another call",
				a.remaining.Round(time.Second), step)
			break
		}
		// ⚠️ Priced per CALL, and this loop makes several. The request gated
		// the first one; nothing has gated the fourth. A wallet emptied by the
		// draft that just ran must not be overdrawn by its repair, so the
		// balance is read before every step rather than once per attempt.
		if a.orgID != "" && trendlymodels.TokensExhausted(a.orgID) {
			stopped = fmt.Sprintf("the wallet ran out at step %d", step)
			break
		}

		resp, err := a.step(ctx, msgs)
		if err != nil {
			if draft != nil {
				// A film in hand beats a sentence. The call that failed was a
				// repair or a question, not the draft.
				log.Printf("design %s/%s: step %d failed with a draft already written (%v); keeping it",
					a.brandID, a.designID, step, err)
				return draft.indexHTML, nil
			}
			reason := "The model did not answer."
			if errors.Is(err, context.DeadlineExceeded) {
				reason = "Writing this design took too long. Try again, or shorten the brief."
			}
			return "", trendlymodels.MarkDesignAuthorFailed(ctx, a.brandID, a.designID, reason)
		}

		text := firstContent(resp)
		calls := toolCallsOf(resp)

		// ── The model answered with the document itself ──────────────────
		// Tolerated, not an error. A tool call's arguments are a JSON string,
		// and a project is 9 KB of HTML, CSS and JavaScript that has to be
		// escaped into one — which is exactly the failure that got the JSON
		// wrapper removed from this job in the first place. A model that
		// cannot escape it, or that was never going to call the tool, still
		// delivers a film this way.
		//
		// ⚠️ At ANY step, not only the first. A repair answered as a bare
		// document after a draft already existed used to be DROPPED — read as
		// "I am done", verdicted against the draft it was replacing, and
		// refused with the findings it had just fixed until the repairs ran
		// out. The film the model wrote never left the window.
		if len(calls) == 0 {
			// ⚠️ The model's own turn goes into the history FIRST, before
			// anything is decided about it. Without this a repair arrived as
			// system + brief + findings, with the document the findings are
			// about missing — so the model could not see what it had written
			// and rewrote the film from the brief instead of fixing it, which
			// is the dice roll this whole phase replaces.
			if strings.TrimSpace(text) != "" {
				msgs = append(msgs, openrouter.Message{Role: "assistant", Content: text})
			}
			html, perr := parseAuthoredIndex(text)
			switch {
			case perr == nil:
				d, why, stop, markErr := a.persist(ctx, []hfproject.File{{Path: "index.html", Content: html}}, html)
				if stop {
					if draft != nil {
						// Same as the tool path: an earlier draft is stored
						// and pointed at, and finishing with it clears the
						// failure persist just wrote.
						log.Printf("design %s/%s: a later document could not be stored; keeping draft %d",
							a.brandID, a.designID, a.drafts)
						return draft.indexHTML, nil
					}
					return "", markErr
				}
				if why != "" {
					// There is no tool result to hand the validator's message
					// back on, so this one goes in as a turn of its own.
					if draft != nil {
						log.Printf("design %s/%s: a plain-document answer did not validate (%s); keeping the previous draft",
							a.brandID, a.designID, why)
					} else {
						return "", trendlymodels.MarkDesignAuthorFailed(ctx, a.brandID, a.designID, why)
					}
				} else {
					draft = d
				}
			case draft == nil && finishReason(resp) == "length":
				log.Printf("design author truncated for %s/%s on attempt %d step %d: %d completion tokens",
					a.brandID, a.designID, a.attempt, step, completionTokens(resp))
				return "", trendlymodels.MarkDesignAuthorFailed(ctx, a.brandID, a.designID,
					"This design was too long to write in one go. Try a shorter film, or fewer scenes.")
			case draft == nil:
				log.Printf("design author: attempt %d step %d produced neither a tool call nor a document for %s/%s (%d chars, finish=%q): head=%q",
					a.attempt, step, a.brandID, a.designID, len(text), finishReason(resp), snippet(text, 240))
				return "", trendlymodels.MarkDesignAuthorFailed(ctx, a.brandID, a.designID, perr.Error())
			}
		}

		// ── The model used its tools ─────────────────────────────────────
		if len(calls) > 0 {
			msgs = append(msgs, openrouter.Message{Role: "assistant", Content: text, ToolCalls: calls})
			for _, call := range calls {
				result, d := a.answer(ctx, call, draft)
				if d != nil {
					draft = d
				}
				msgs = append(msgs, openrouter.Message{
					Role:       "tool",
					ToolCallID: call.ID,
					Name:       call.Function.Name,
					Content:    result,
				})
			}
			// ⚠️ S3 or Firestore refused the project. Another lap would
			// spend a frontier-model call on a film that cannot be stored.
			if a.storeFailed {
				if draft != nil {
					// An earlier draft IS stored and is what the design
					// points at. Handing it on is both better than nothing
					// and what clears the failure persist just wrote: the
					// run finishes, and converse marks it done.
					log.Printf("design %s/%s: a later draft could not be stored; keeping draft %d",
						a.brandID, a.designID, a.drafts)
					return draft.indexHTML, nil
				}
				log.Printf("design %s/%s: the draft could not be stored; ending the conversation",
					a.brandID, a.designID)
				return "", nil
			}
			continue
		}

		// ── The model says it is done ────────────────────────────────────
		// Checked rather than believed. The verdict is free and takes ten
		// seconds; a film handed over unchecked costs the media, the render
		// and the user's trust.
		if draft == nil {
			// Unreachable through the branches above, which either store a
			// draft or return. Kept because the alternative — verdicting nil
			// — pushes a repair turn listing no findings at all, and a model
			// asked to fix nothing writes a different film.
			return "", trendlymodels.MarkDesignAuthorFailed(ctx, a.brandID, a.designID,
				"We could not write this design. Please try again, or shorten the brief.")
		}
		v := a.verdict(ctx, draft)
		if v.ok {
			if v.ran {
				log.Printf("design %s/%s: the gate passed the draft at step %d (%d declaration(s) still to fetch)",
					a.brandID, a.designID, step, v.unresolved)
			}
			return draft.indexHTML, nil
		}
		if repairs >= maxAuthorRepairs {
			log.Printf("design %s/%s: the gate still refuses the draft after %d repair(s); handing it on with %d finding(s)",
				a.brandID, a.designID, repairs, len(v.problems))
			return draft.indexHTML, nil
		}
		repairs++
		log.Printf("design %s/%s: the gate refused the draft inside the job (%d finding(s)); repair %d",
			a.brandID, a.designID, len(v.problems), repairs)
		// The assistant turn is already in the history (above); only the
		// findings are new.
		msgs = append(msgs, openrouter.Message{Role: "user", Content: v.message()})
	}

	if draft != nil {
		if stopped != "" {
			log.Printf("design %s/%s: stopped the conversation (%s) with a draft written; keeping it",
				a.brandID, a.designID, stopped)
		}
		return draft.indexHTML, nil
	}
	if stopped == "" {
		stopped = fmt.Sprintf("the model used all %d steps without writing a project", maxAuthorSteps)
	}
	log.Printf("design %s/%s: attempt %d wrote nothing — %s", a.brandID, a.designID, a.attempt, stopped)
	return "", trendlymodels.MarkDesignAuthorFailed(ctx, a.brandID, a.designID,
		"We could not write this design. Please try again, or shorten the brief.")
}

// step is one model call, clamped to what is left of the run.
func (a *authorRun) step(ctx context.Context, msgs []openrouter.Message) (*openrouter.ChatResponse, error) {
	stepCtx, cancel := context.WithTimeout(ctx, a.generationTimeout())
	defer cancel()

	resp, err := openrouter.ChatCompletion(stepCtx, openrouter.ChatRequest{
		Model:    a.model,
		Messages: msgs,
		Tools:    authorTools(),
	})
	if err != nil {
		return nil, err
	}
	// ⚠️ Metered per STEP, not once per run. The wallet prices a call, and
	// this loop makes up to eight of them carrying a whole film in context —
	// billing only the last would make the expensive ones free.
	ai.MeterBrandUsage(a.brandID, resp.Usage)
	a.spent++
	if resp.Usage != nil {
		a.cost += resp.Usage.Cost
		a.tokens += resp.Usage.TotalTokens
		// What the user is actually charged, accumulated here so the run's
		// price log reports the wallet figure rather than leaving whoever
		// reads it to convert dollars in their head. The wallet is what the
		// plan's allotment is denominated in, and a free plan's whole month
		// is 200,000 of these.
		a.wallet += trendlymodels.TokensForCost(resp.Usage.Cost)
	}
	return resp, nil
}

// answer runs one tool call. It returns the content for the tool message and,
// for a write, the draft it stored.
func (a *authorRun) answer(ctx context.Context, call openrouter.ToolCall, draft *authorDraft) (string, *authorDraft) {
	name := call.Function.Name
	if name == toolWriteProject {
		return a.answerWrite(ctx, call.Function.Arguments)
	}
	// hf_help, hf_docs, hf_run — pinned to this film and to the draft the
	// model has actually written, so `check` reads the bytes it just sent us
	// rather than whatever the document happens to point at.
	prefix := ""
	if draft != nil {
		prefix = draft.prefix
	}
	// Bounded, because hfverbs reads the deadline off the context to tell the
	// service how long it may take — and this job's context is the Lambda's,
	// which is fifteen minutes. One question about a film is not allowed to
	// eat the budget the film itself needs.
	verbCtx, cancel := context.WithTimeout(ctx, gateWait)
	defer cancel()
	if out, handled := ai.RunVerbToolForFilm(verbCtx, name, call.Function.Arguments,
		ai.FilmRef{DesignID: a.designID, ProjectPrefix: prefix}); handled {
		return out, nil
	}
	log.Printf("design author: attempt %d called an unknown tool %q for %s/%s", a.attempt, name, a.brandID, a.designID)
	return `{"ok":false,"error":"there is no such tool here"}`, nil
}

// answerWrite stores a project the model sent through the tool.
func (a *authorRun) answerWrite(ctx context.Context, arguments string) (string, *authorDraft) {
	var args struct {
		Files []struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		} `json:"files"`
	}
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		// ⚠️ Nearly always the escaping, not the model's intent: a project is
		// 9 KB of HTML with quotes, backslashes and newlines in it, and the
		// tool-call arguments are a JSON string. Said plainly, with the way
		// out, because the plain-document path above still works.
		log.Printf("design author: attempt %d sent arguments that are not JSON for %s/%s (%d chars)",
			a.attempt, a.brandID, a.designID, len(arguments))
		return `{"ok":false,"error":"Your arguments could not be read as JSON — most likely the HTML's quotes or backslashes. Answer with the complete index.html as plain text instead: no tool call, no code fence."}`, nil
	}
	if len(args.Files) == 0 {
		return `{"ok":false,"error":"no files — the project needs at least index.html"}`, nil
	}

	files := make([]hfproject.File, 0, len(args.Files))
	index := ""
	for _, f := range args.Files {
		files = append(files, hfproject.File{Path: f.Path, Content: f.Content})
		if f.Path == "index.html" {
			index = f.Content
		}
	}
	if strings.TrimSpace(index) == "" {
		return `{"ok":false,"error":"the project has no index.html"}`, nil
	}

	d, why, stop, _ := a.persist(ctx, files, index)
	if stop {
		// Storage, not the film. Neither the loop nor the model can recover
		// from it; the design already carries the sentence, and the run ends
		// when the conversation next looks at its budget.
		a.storeFailed = true
		return `{"ok":false,"error":"the project could not be stored"}`, nil
	}
	if why != "" {
		// A validator message, written to be read by a model. Handed back
		// whole so the next turn is a correction rather than a guess.
		return jsonTool(map[string]any{"ok": false, "error": why}), nil
	}
	// ⚠️ `d` is returned, and that is the whole loop working or not.
	//
	// This line used to end `, nil` — the stored draft was thrown away at the
	// moment it was stored. Measured on dev before the fix: a run whose model
	// used the tool wrote six projects, and the gate never ran ONCE on any of
	// them, because every hf_run saw an empty prefix and was told "nothing has
	// been written for this film yet", and the verdict was never reached with
	// a draft to verdict. The model's last turn was a complaint that its own
	// writes could not be read back, and the job failed with a film in S3.
	// The plain-document path kept working, which is why half the runs looked
	// fine. A tool that stores a thing has to hand the thing back.
	return jsonTool(map[string]any{
		"ok":         true,
		"files":      d.files,
		"durationMs": d.durationMs,
		"revision":   d.rev,
		"note": "Stored. Run `check` on it now — that is the gate this film has to pass. " +
			"Media you declared has no file yet, so media_missing_src findings are expected and not yours to fix.",
	}), d
}

// verdict runs the gate on a draft and reads what it says.
//
// ⚠️ `ok` here is NOT the report's own `ok`. The report says false for a film
// whose media has not been fetched, which is EVERY draft this loop looks at —
// resolution happens after authoring. Reading it directly would refuse every
// draft for ever. See digestCheck.
func (a *authorRun) verdict(ctx context.Context, d *authorDraft) gateVerdict {
	if d == nil {
		return gateVerdict{}
	}
	// The pictures the user attached are checked here too, where a miss costs
	// one completion. The outer loop still has its own check as the belt, but
	// by then a fix costs a whole second attempt.
	var ours []string
	if miss := unusedUploads(d.indexHTML, a.uploads); miss != "" {
		ours = append(ours, miss)
	}
	// Cheaper than the gate and invisible to it — see unreachableAssets.
	if miss := unreachableAssets(d, a.kit, a.uploads); miss != "" {
		ours = append(ours, miss)
	}
	// Same again: the producer compares the tag to the file it just made, and
	// by then the media is paid for — see mismatchedMediaKind.
	if miss := mismatchedMediaKind(d.indexHTML); miss != "" {
		ours = append(ours, miss)
	}
	// ── What a carousel is wrong about and a film is not ─────────────────
	// Invisible to the gate by construction: `check` sees ONE timeline and
	// cannot know it is about to be cut into cards, so a score across the
	// whole thing and a tween spanning two scenes are perfectly good films to
	// it. Empty for a film, so this changes nothing on the path that works.
	ours = append(ours, slideShapeFindings(a.kind(), d.scenes, d.clips, d.durationMs)...)
	if len(ours) > 0 {
		// Named, because "the gate refused the draft" reads identically
		// whether Hyperframes measured something or we did, and the two are
		// fixed in completely different places.
		log.Printf("design %s/%s: %d finding(s) of our own on draft %d, before the gate ran",
			a.brandID, a.designID, len(ours), a.drafts)
	}

	v, err := a.check(ctx, d)
	// ── Once more, because the first call of the day is the cold one ─────
	// Measured on the deployed service: a check on a draft with nothing
	// fetched yet takes 7.1s warm, while a cold container spends most of a
	// minute on Chromium's first launch, the font scan and the SDK's first S3
	// round trip — long enough that the CLI's own --budget expires and the
	// answer is `check_budget_reached` with no findings in it. Authoring runs
	// minutes apart, so cold is the NORMAL case here, and the first attempt
	// is also what warms the container. A second call then costs seven
	// seconds and is the one that actually examines the film.
	if err != nil || (v.ran && len(v.problems) == 0 && len(v.incomplete) > 0) {
		log.Printf("design %s/%s: the gate did not examine the draft (%v / %s); asking once more",
			a.brandID, a.designID, err, strings.Join(v.incomplete, "; "))
		if again, aerr := a.check(ctx, d); aerr == nil {
			v, err = again, nil
		}
	}
	if err != nil {
		// The gate could not be reached. Nothing learned, so nothing is
		// claimed: the draft goes on to the preparation, which runs the same
		// gate again where a failure is reported to the user.
		log.Printf("design %s/%s: could not check the draft inside the job: %v", a.brandID, a.designID, err)
		return gateVerdict{ok: len(ours) == 0, problems: ours}
	}
	if len(v.incomplete) > 0 {
		log.Printf("design %s/%s: the gate did not finish (%s); %d finding(s) of the film's own to go on",
			a.brandID, a.designID, strings.Join(v.incomplete, "; "), len(v.problems))
	}
	if !v.ran {
		// The service answered and the report still could not be read. Worth
		// a line of its own: it is indistinguishable from a clean film in
		// everything except this log, and it is what a silently skipped gate
		// looks like.
		log.Printf("design %s/%s: the gate answered with no readable report; the draft was not examined here",
			a.brandID, a.designID)
	}
	v.problems = append(ours, v.problems...)
	v.ok = len(v.problems) == 0
	return v
}

// check runs the gate once and reads the report.
//
// ⚠️ --max-issues, and not for the model's sake. The verb service clips
// anything over 32 KB of output and then sends NO parsed JSON at all — so the
// worse the film, the likelier its report is dropped and the draft waved
// through unexamined. The CLI's own default is 80 findings; twenty is more
// than any repair can use and keeps a bad film's report inside the cap.
//
// ⚠️ And --at, for a still or a carousel only. The gate's own grid is nine
// midpoints spread across the duration, which on a six-slide carousel need not
// land on ANY of the six frames that get published — so the one frame a slide
// is judged on would be the only one nothing measured. See checkArgsForKind.
func (a *authorRun) check(ctx context.Context, d *authorDraft) (gateVerdict, error) {
	checkCtx, cancel := context.WithTimeout(ctx, gateWait)
	defer cancel()
	kind := a.kind()
	args := checkArgsForKind(kind, d.scenes, d.durationMs)
	res, err := hfverbsRun(checkCtx, a.designID, d.prefix, "check", args)
	if err != nil {
		return gateVerdict{}, err
	}
	v := digestCheck(res)
	// ⚠️ A warning that is not a warning. The CLI calls a contrast failure an
	// error only when it saw it twice, and a published card is sampled ONCE by
	// construction — so on a carousel the one measurement that matters comes
	// back below the bar digestCheck reads. Measured, with the numbers, in
	// frozenLegibilityFindings. Nothing is added for a film, which has no
	// frozen frames.
	if promoted := frozenLegibilityFindings(res, frozenFrames(kind, d.scenes, d.durationMs)); len(promoted) > 0 {
		v.problems = append(v.problems, promoted...)
		v.ok = len(v.problems) == 0
	}
	return v, nil
}

// gateVerdict is what `check` said about a draft whose media is not fetched
// yet.
type gateVerdict struct {
	// ran is false when the gate could not be read at all, which is different
	// from a clean film: a run that never checked must not log that it passed.
	ran bool
	ok  bool
	// problems are the findings the model has to fix, each already carrying
	// the file the gate named.
	problems []string
	// unresolved counts the media declarations with no file yet — reported to
	// the model as a number so it knows they were seen and skipped, rather
	// than silently dropped.
	unresolved int
	// incomplete holds the errors that are about the check rather than the
	// film. They never reach the model; they are logged, because a gate that
	// did not finish looks exactly like a clean film from everywhere else.
	incomplete []string
}

// message is the turn that goes back to the model.
//
// Worded like the rewrite prompt the outer loop uses, for the same reason: a
// measurement is not an opinion, and a repair that re-rolls the film instead
// of fixing it spends a call and loses the parts that were right.
func (v gateVerdict) message() string {
	var b strings.Builder
	b.WriteString("THE CHECK REFUSED THIS DRAFT.\n\n")
	b.WriteString("Hyperframes' own gate ran on the project you just stored — the same gate\n")
	b.WriteString("this film has to pass to render — and reported:\n\n")
	for i, p := range v.problems {
		fmt.Fprintf(&b, "  %d. %s\n", i+1, p)
	}
	b.WriteString("\nEvery line above is a measurement, not an opinion.\n")
	if v.unresolved > 0 {
		fmt.Fprintf(&b, "\n%d media declaration(s) have no file yet. Those findings are NOT listed\n"+
			"above and are not yours to fix — the files are fetched after you finish.\n", v.unresolved)
	}
	b.WriteString("\nKeep the film it already is: the same scenes, the same ids, the same\n")
	b.WriteString("timings, the same words, the same media declarations. Change only what\n")
	b.WriteString("these findings require, store it with write_hyperframes_project, and run\n")
	b.WriteString("`check` on the result before you answer.\n")
	return b.String()
}

// Codes the gate reports on every draft this loop sees, because authoring
// declares its media and the files are fetched afterwards.
//
// ⚠️ Suppressed rather than explained. A model handed eight errors and told to
// ignore them does one of two things to make them go away: invents a src, or
// deletes the declaration — and deleting it removes the photograph the brief
// asked for, which is a worse film that passes.
func expectedBeforeResolution(code string) bool {
	return code == "media_missing_src"
}

// gateDidNotFinish names the errors that are about the CHECK rather than the
// film: it ran out of its own budget, a pass threw, it could not tidy up, or
// the browser-playable copies were still being made.
//
// ⚠️ Measured, not guessed. A `check` through the verb service on a
// media-heavy revision came back exit 1 with exactly two errors —
// `check_budget_reached` and `check_cleanup_failure` — and nothing wrong with
// the film at all. Read as findings, those would have sent a frontier model
// to repair a timeout: it would change something, the next check would report
// the timeout again, and two repairs later the film would be worse and still
// "refused". The CLI groups three of them in its own STOP_CODES for the same
// reason.
//
// They are not a pass either. A draft whose gate did not finish goes on to the
// preparation, which runs the same check with five minutes and no budget flag,
// and THAT verdict is the one the user is shown.
func gateDidNotFinish(code string) bool {
	switch code {
	case "check_budget_reached",
		"check_runtime_failure",
		"check_lint_failure",
		"check_cleanup_failure",
		"media_copies_unfinished":
		return true
	}
	return false
}

// digestCheck reads a `check --json` report the way the render worker's gate
// reads it: anything carrying a severity and a message, at any depth, because
// findings are nested differently under lint / runtime / layout / contrast /
// craft / audio and have moved between releases.
func digestCheck(report json.RawMessage) gateVerdict {
	var tree map[string]any
	// ⚠️ Unmarshalled into a map, not into `any`. A bare `null` decodes into
	// `any` without error, and a verdict that says the gate ran when it read
	// nothing is the one failure shape this whole loop exists to avoid: a
	// film reported as checked and clean that nobody looked at.
	if len(report) == 0 || json.Unmarshal(report, &tree) != nil || tree == nil {
		return gateVerdict{}
	}
	v := gateVerdict{ran: true}
	var walk func(node any)
	walk = func(node any) {
		switch n := node.(type) {
		case []any:
			for _, item := range n {
				walk(item)
			}
		case map[string]any:
			severity, _ := n["severity"].(string)
			message, _ := n["message"].(string)
			if severity == "error" && strings.TrimSpace(message) != "" {
				code, _ := n["code"].(string)
				switch {
				case expectedBeforeResolution(code):
					v.unresolved++
				case gateDidNotFinish(code):
					v.incomplete = append(v.incomplete, describeFinding(code, message))
				default:
					file, _ := n["sourceFile"].(string)
					v.problems = append(v.problems, describeFinding(file, message))
				}
			}
			// ⚠️ Keys in sorted order, not map order. Go randomises map
			// iteration, so the findings came out in a different order on
			// every run of the same report — which made the repair turn
			// non-reproducible, the log impossible to compare between runs,
			// and a test that pinned the first finding pass or fail by luck.
			keys := make([]string, 0, len(n))
			for key := range n {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				walk(n[key])
			}
		}
	}
	walk(map[string]any(tree))
	v.ok = len(v.problems) == 0
	return v
}

// describeFinding keeps the file when the gate names one: a project is several
// documents, and a repair told "contrast is 2.83:1" without being told where
// has to guess which scene.
func describeFinding(file, message string) string {
	file = strings.TrimSpace(file)
	message = strings.TrimSpace(message)
	if file == "" {
		return message
	}
	return file + ": " + message
}

func toolCallsOf(resp *openrouter.ChatResponse) []openrouter.ToolCall {
	if resp == nil || len(resp.Choices) == 0 {
		return nil
	}
	calls := resp.Choices[0].Message.ToolCalls
	out := make([]openrouter.ToolCall, 0, len(calls))
	for _, c := range calls {
		if strings.TrimSpace(c.Function.Name) == "" {
			continue
		}
		// The streaming-only index has no place in a message echoed back.
		out = append(out, openrouter.ToolCall{ID: c.ID, Type: c.Type, Function: c.Function})
	}
	return out
}

func jsonTool(v map[string]any) string {
	b, err := json.Marshal(v)
	if err != nil {
		mysentry.Capture(err, map[string]string{"op": "design.author.toolResult"})
		return `{"ok":false,"error":"could not encode the answer"}`
	}
	return string(b)
}

// unreachableAssets names the assets/… paths a draft references that nothing
// will ever put in the project directory.
//
// ⚠️ This is NOT something `check` can tell us, and that is the point. The
// Hyperframes check runs inside the project directory, and at authoring time
// the brand kit's files are not in it yet — prepare copies them in afterwards.
// So the check cannot distinguish "assets/logo.svg, which the kit supplies" from
// "assets/presenter.png, which nobody supplies", and it reports neither.
// prepare then refuses the film for the second one, minutes later, and the only
// way out is a whole second attempt at the full price of one.
//
// Measured on dev: the first real looping run wrote a presenter as
// <img src="assets/presenter.png">, passed the in-job gate, and was refused by
// prepare with "references assets/presenter.png and the brand kit has no such
// file". Four drafts of work thrown away over a filename. Computing it here
// costs nothing and turns that into one repair inside the same job.
//
// A reference is reachable when the project writes the file itself, the brand
// kit supplies it, or the user's attachments do. Anything else is a finding.
func unreachableAssets(d *authorDraft, kit *brandKit, up *uploadSet) string {
	if d == nil {
		return ""
	}
	have := map[string]bool{}
	for _, p := range d.paths {
		have[p] = true
	}
	if kit != nil {
		for _, f := range kit.Files {
			have[f.Path] = true
		}
	}
	if up != nil {
		for _, f := range up.Files {
			have[f.Path] = true
		}
	}
	var missing []string
	for _, ref := range assetRefsIn(d.indexHTML) {
		if !have[ref] {
			missing = append(missing, ref)
		}
	}
	if len(missing) == 0 {
		return ""
	}
	var supplies []string
	if kit != nil {
		for _, f := range kit.Files {
			supplies = append(supplies, f.Path)
		}
	}
	if up != nil {
		for _, f := range up.Files {
			supplies = append(supplies, f.Path)
		}
	}
	had := "nothing under assets/ is available to this film"
	if len(supplies) > 0 {
		had = "the only files under assets/ this film has are " + strings.Join(supplies, ", ")
	}
	return fmt.Sprintf(
		"This film references %s, and no such file exists or ever will — %s. "+
			"A reference to a file that is not there is refused before the film "+
			"renders, so this is not cosmetic, and naming a file is not how one "+
			"comes to exist. Use a path from the list above, or — for something "+
			"that has to be made rather than found — declare it as media and let "+
			"it be generated: a photograph is an <img data-media=\"image\" "+
			"data-media-intent=\"what it shows\">, footage is a <video "+
			"data-media=\"video\" data-media-intent=\"what happens\">. "+
			"⚠️ An avatar is the one thing you CANNOT generate your way out of: "+
			"its --photo must name a photograph the project already holds, and if "+
			"none of the files above is one, there is no avatar to make. Then make "+
			"the film without it — the line you wanted spoken as a voiceover over "+
			"footage or type. Fix the reference and keep everything else about the "+
			"film as it is.",
		strings.Join(missing, ", "), had)
}

// mediaKindOfType maps a media --type onto the HTML element that can hold what
// it produces. Taken from the contract's own two lists:
//
//	resolve  --type: image, icon, logo, bgm, sfx, voice
//	generate --type: image, video, lipsync, avatar, cutout, voice, music
var mediaKindOfType = map[string]string{
	"image":   "img",
	"icon":    "img",
	"logo":    "img",
	"cutout":  "img",
	"video":   "video",
	"lipsync": "video",
	"avatar":  "video",
	"bgm":     "audio",
	"sfx":     "audio",
	"voice":   "audio",
	"music":   "audio",
}

var mediaElement = regexp.MustCompile(`(?is)<(img|video|audio)\b[^>]*>`)
var mediaTypeArg = regexp.MustCompile(`(?i)"--type"\s*,\s*"([a-z]+)"`)

// mismatchedMediaKind names declarations whose element cannot hold what their
// --type produces.
//
// ⚠️ Another one the gate cannot see, for the same reason as unreachableAssets:
// at authoring time the file does not exist, so nothing can compare the tag
// against it. The producer compares them the moment the file lands, minutes
// later, and fail-closes the whole film:
//
//	<video id="bg-footage"> src is an image, not a video.
//	The producer fail-closes when the tag and file kind disagree.
//
// Measured on dev: a run wrote one draft, the in-job gate PASSED it, prepare
// found every asset present — and the film still died, because the model had
// asked for `--type image` on a <video>. It had a reason: the contract says a
// timed <video> goes under the root while an <img> may be nested, so a model
// placing a full-bleed background on the timeline reaches for <video> and then
// fills it with the content it actually wanted. The element and the type are
// two different decisions in the document and only one of them is checked.
//
// Comparing them here costs nothing and is exact: the type is written in the
// element's own attributes.
func mismatchedMediaKind(document string) string {
	var wrong []string
	seen := map[string]bool{}
	for _, tag := range mediaElement.FindAllString(document, -1) {
		el := strings.ToLower(mediaElement.FindStringSubmatch(tag)[1])
		m := mediaTypeArg.FindStringSubmatch(tag)
		if m == nil {
			continue
		}
		mediaType := strings.ToLower(m[1])
		want, known := mediaKindOfType[mediaType]
		if !known || want == el {
			continue
		}
		line := fmt.Sprintf("<%s> asking for --type %s (that makes a file only <%s> can hold)",
			el, mediaType, want)
		if seen[line] {
			continue
		}
		seen[line] = true
		wrong = append(wrong, line)
	}
	if len(wrong) == 0 {
		return ""
	}
	return fmt.Sprintf(
		"The element and the --type disagree on %s. The file is made first and "+
			"the tag is checked against it afterwards, so this does not fail now — "+
			"it fails after the media is paid for, and it takes the whole film with "+
			"it. Change the element to match what you asked for, not the type to "+
			"match the element: --type image, icon, logo and cutout make a still "+
			"and belong on an <img>; video, lipsync and avatar make moving footage "+
			"and belong on a <video>; bgm, sfx, voice and music make sound and "+
			"belong on an <audio>. An <img> can be timed exactly like a <video> — "+
			"class=\"clip\" with data-start and data-duration — so needing it on "+
			"the timeline is not a reason to make it a <video>.",
		strings.Join(wrong, ", "))
}
