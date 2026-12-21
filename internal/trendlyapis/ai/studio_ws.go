package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/openrouter"
)

// ── One model step, for a loop that runs somewhere else ─────────────────────
//
// Every other handler in this package owns the whole turn: it calls the model,
// runs whatever tools the model asks for, and loops until there is an answer.
// This one deliberately does not. It performs exactly ONE model call and hands
// the result back — either the final text, or the tool calls the model wants
// run — and the caller decides what happens next.
//
// That is because of where the desktop's tools live. A trendly-studio project
// is a directory on the user's own machine, and the twelve `studio_*` tools
// that read and change the open composition execute in that renderer. The
// backend cannot reach any of it. If the loop ran here, every tool call would
// have to travel out over the socket and its result come back on a DIFFERENT
// Lambda invocation than the one waiting for it — the same cross-invocation
// problem the Stop button had to solve with a Firestore marker, except once
// per tool call instead of once per turn.
//
// So the renderer runs the loop, beside its tools, and asks us for one step at
// a time. What stays here is what must: the API key, the plan gate, the model
// choice, the brand's own system prompt, and the metering.
//
// ── Why a socket and not an HTTP endpoint ───────────────────────────────────
// The AI routes are mapped with `- http: ANY /api/ai/{proxy+}`, an API Gateway
// REST API, which buffers the entire response and caps the integration at 29
// seconds. Response streaming needs a Function URL or an ALB and there is
// neither in front of this. An HTTP proxy could not stream, so the desktop's
// replies would land in one block where the brand app's arrive word by word.
// This socket already streams, and it already knows who is connected:
// `$connect` verifies the `?token=` Firebase ID token and records the uid.
//
// It does NOT reject on a bad one — the handshake succeeds either way and the
// connection is simply left with no uid, so the refusal happens at message
// dispatch, where `lookupUserID` fails and the socket answers
// `{"type":"error","message":"unauthenticated"}`. Verified against the
// deployed dev socket. Worth being exact about: reading "$connect
// authenticates" and concluding an open connection is a trusted one would be
// the wrong lesson to take from this file.

const (
	// maxStudioMessages bounds one request's history. API Gateway refuses a
	// frame over 128 KiB, and a renderer that grows its history without limit
	// would hit that as a flat "message too large" with no clue why. Trimming
	// is the renderer's job; this is the backstop that names the problem.
	//
	// BYTES are the real constraint, and count is a poor stand-in for them: a
	// film built through the media tools runs to dozens of steps, each adding
	// a frame plus one message per tool it called, and most of those messages
	// are tiny. At 120 a legitimate talking-photo workflow — resolve a voice,
	// generate it, generate the avatar, check, place, inspect — was refused
	// outright partway through, while a handful of large `studio_look`
	// results could sit comfortably under the same number and still blow the
	// frame limit.
	//
	// So this is set where it still catches a flood and no longer catches
	// work. The renderer trims to 360 and to 96 KiB before sending, which is
	// what actually keeps us inside API Gateway's limit.
	maxStudioMessages = 400
	// maxStudioTools bounds the tool schemas. The studio registers twelve;
	// anything near this is a bug or an attempt to flood the context.
	maxStudioTools = 64
)

// studioTurnIn is what the renderer sends for one step.
type studioTurnIn struct {
	// Messages is the conversation so far, in OpenAI's shape: role plus
	// content, and for a tool result, tool_call_id.
	Messages []studioMessage `json:"messages"`
	// Tools are the schemas the renderer can execute. Passed through to the
	// model untouched — the renderer knows what it has registered and the
	// backend has no business second-guessing it.
	Tools []json.RawMessage `json:"tools"`
	// DesignID scopes the turn to one film, and becomes the conversation's
	// contextId. Reused rather than invented: module "design" with a contextId
	// already routes to the right model, gets the film brief, and is covered
	// by an existing composite index.
	DesignID string `json:"designId"`
}

type studioMessage struct {
	Role       string `json:"role"`
	Content    string `json:"content"`
	Name       string `json:"name,omitempty"`
	ToolCallID string `json:"tool_call_id,omitempty"`
	// ToolCalls echoes back an assistant turn that asked for tools, so the
	// model can see what it previously requested.
	ToolCalls []openrouter.ToolCall `json:"tool_calls,omitempty"`
	// Images are URLs the user attached to this message, for a user role.
	//
	// They must be URLs the MODEL can fetch, which is why the desktop uploads
	// through /s3/v1/images rather than inlining the bytes: the websocket
	// frame caps at 128 KiB and a photo does not fit. They are carried per
	// message, not per request, so a reply three turns later still sees the
	// picture the question was about.
	Images []string `json:"images,omitempty"`
}

// handleStudioTurnWS runs one model step for the desktop studio.
func handleStudioTurnWS(req WSRequest) {
	ctx := context.Background()
	if req.ConversationID == "" {
		wsErrorTo(req.ConnectionID, "conversationId is required")
		return
	}
	conv, err := openrouter.GetConversation(ctx, req.ConversationID)
	if err != nil {
		wsErrorTo(req.ConnectionID, "conversation not found")
		return
	}
	if conv.UserID != req.UserID {
		wsErrorTo(req.ConnectionID, "forbidden")
		return
	}
	brand, err := loadBrand(conv.BrandID)
	if err != nil {
		wsErrorTo(req.ConnectionID, "brand not found")
		return
	}

	var in studioTurnIn
	if len(req.StudioTurn) > 0 {
		if err := json.Unmarshal(req.StudioTurn, &in); err != nil {
			wsErrorTo(req.ConnectionID, "could not read the turn")
			return
		}
	}
	if len(in.Messages) == 0 {
		wsErrorTo(req.ConnectionID, "the turn carried no messages")
		return
	}
	if len(in.Messages) > maxStudioMessages {
		wsErrorTo(req.ConnectionID, fmt.Sprintf("too many messages (%d); trim the history to %d or fewer", len(in.Messages), maxStudioMessages))
		return
	}
	if len(in.Tools) > maxStudioTools {
		wsErrorTo(req.ConnectionID, fmt.Sprintf("too many tools (%d)", len(in.Tools)))
		return
	}

	// The studio chat authors HTML layouts and animation timings and has to be
	// able to SEE its own render, so it takes the design lane — reasoning-grade
	// and vision-capable. Routing a "chat" to TaskChat would silently drop it
	// from Opus to Flash, which is the trap chat.go documents.
	task := openrouter.TaskDesign
	model, locked := pickModel(ctx, conv.BrandID, task, req.Model)
	if locked {
		wsSend(req.ConnectionID, map[string]any{
			"type": "upgrade_required", "conversationId": conv.ID,
			"task": string(task), "reason": "plan_locked",
		})
		return
	}
	orgID, _ := orgIDForBrand(conv.BrandID)
	if aiTokensExhausted(orgID) {
		wsSend(req.ConnectionID, map[string]any{
			"type": "upgrade_required", "reason": "tokens_exhausted",
			"conversationId": conv.ID, "task": string(task),
		})
		return
	}

	// ── Persisting the thread ───────────────────────────────────────────────
	//
	// Only on the first step of a turn, and only the final reply at the end.
	// A step that comes back with tool calls is the middle of one exchange,
	// not a message anybody should read later.
	//
	// This has to happen HERE even though the renderer drives the loop:
	// Firestore's rules make ai_conversations unwritable from a client
	// (`write: if false`), which is what lets the brand app and the desktop
	// trust the same thread. Without it the chat works for exactly one
	// exchange and then has no memory — the panel waits for a message that
	// never arrives, and the next turn sends the model an empty history.
	firstStep := isFirstStep(in.Messages)
	if firstStep {
		if last := lastUserTurn(in.Messages); last != nil && (last.Content != "" || len(last.Images) > 0) {
			if _, err := openrouter.AppendMessage(ctx, conv.ID, trendlymodels.AIMessage{
				Role: "user", Content: last.Content, Images: last.Images,
				UserID: conv.UserID, BrandID: conv.BrandID,
				Timestamp: time.Now().UnixMilli(),
			}); err != nil {
				log.Printf("ai studio: could not save the user message: %v", err)
			}
		}
	}

	messages := studioMessages(brand, conv, in)
	tools, err := studioTools(in.Tools)
	if err != nil {
		wsErrorTo(req.ConnectionID, "could not read the tool schemas")
		return
	}

	var text strings.Builder
	var calls []openrouter.ToolCall
	var usage *openrouter.Usage
	var streamErr error

	err = openrouter.ChatCompletionStream(ctx, openrouter.ChatRequest{
		Model:     model,
		Messages:  messages,
		Tools:     tools,
		Reasoning: reasoningFor(task),
		MaxTokens: maxTokensFor(task),
	}, openrouter.StreamCallbacks{
		OnDelta: func(delta string) {
			text.WriteString(delta)
			wsSend(req.ConnectionID, map[string]any{
				"type": "token", "conversationId": conv.ID, "delta": delta,
			})
		},
		OnToolCall: func(call openrouter.ToolCall) { calls = append(calls, call) },
		OnDone:     func(u *openrouter.Usage) { usage = u },
		OnError:    func(e error) { streamErr = e },
	})
	if err == nil && streamErr != nil {
		err = streamErr
	}

	// Metered whatever happened. A turn that errored halfway still consumed the
	// tokens it produced, and not billing those is revenue that never existed.
	if usage != nil {
		meterAIUsage(orgID, usage)
	}
	if err != nil {
		wsErrorTo(req.ConnectionID, userFacingStreamError(err))
		return
	}

	// A step with no tool calls is the end of the exchange, so this is the
	// reply worth keeping. A step WITH tool calls is the middle of one and is
	// deliberately not written: a thread full of "calling studio_inspect" is
	// not a conversation anyone wants to reread.
	if len(calls) == 0 && strings.TrimSpace(text.String()) != "" {
		if _, err := openrouter.AppendMessage(ctx, conv.ID, trendlymodels.AIMessage{
			Role: "assistant", Content: text.String(), Model: model,
			UserID: conv.UserID, BrandID: conv.BrandID,
			Timestamp: time.Now().UnixMilli(),
		}); err != nil {
			log.Printf("ai studio: could not save the reply: %v", err)
		}
		if model != conv.CurrentModel {
			_ = openrouter.UpdateConversationModel(ctx, conv.ID, model)
		}
	}

	// One step, answered. `toolCalls` empty means the model is done and the
	// text is the reply; non-empty means the renderer runs them and sends the
	// results back as the next step.
	wsSend(req.ConnectionID, map[string]any{
		"type":           "studio_step",
		"conversationId": conv.ID,
		"model":          model,
		"content":        text.String(),
		"toolCalls":      calls,
		"usage":          usage,
	})
}

// isFirstStep says whether this is the opening step of an exchange.
//
// A continuation always ends in a tool result, because that is the only reason
// the renderer comes back. So the last message being anything else means the
// user has just typed — which is also true of the very first message in a
// thread, and that is the case this most needs to get right.
func isFirstStep(messages []studioMessage) bool {
	for i := len(messages) - 1; i >= 0; i-- {
		switch strings.ToLower(strings.TrimSpace(messages[i].Role)) {
		case "tool", "assistant":
			return false
		case "user":
			return true
		}
	}
	return true
}

// lastUserMessage is the text the user actually typed this turn.
func lastUserMessage(messages []studioMessage) string {
	m := lastUserTurn(messages)
	if m == nil {
		return ""
	}
	return m.Content
}

// lastUserTurn is the newest user message, images included, or nil.
func lastUserTurn(messages []studioMessage) *studioMessage {
	for i := len(messages) - 1; i >= 0; i-- {
		if strings.EqualFold(strings.TrimSpace(messages[i].Role), "user") {
			return &messages[i]
		}
	}
	return nil
}

// studioMessages assembles what the model sees.
//
// ── Why the brand's system prompt is prepended here, not sent by the client ─
// The renderer supplies the conversation, but NOT the brand context. If it
// did, a stale desktop build would quietly stop applying the brand's Design
// System — its voice, palette and rules — and nothing would look wrong; the
// films would just drift off-brand. So the brand prompt is built server-side
// every step, from the live document.
//
// The renderer may still send its own `system` message, and it is kept: that
// is how locally-read skill docs and the state of the open composition reach
// the model, which is the whole reason the loop runs out there. Both are
// present; ours is first.
func studioMessages(brand *trendlymodels.Brand, conv *trendlymodels.AIConversation, in studioTurnIn) []openrouter.Message {
	contextID := conv.ContextID
	if contextID == "" {
		contextID = in.DesignID
	}
	out := []openrouter.Message{{
		Role: "system",
		// moduleDesignDesktop, NOT conv.Module. The conversation is stored as
		// "design" so the brand app and the desktop share one thread; the
		// prompt has to say which of the two is actually driving it.
		Content: buildSystemPrompt(brand, moduleDesignDesktop, conv.BrandID, contextID),
	}}
	return append(out, studioHistory(in.Messages)...)
}

// studioHistory normalises the renderer's messages for the model.
//
// Separated from studioMessages, which has to read the brand's Design System
// out of Firestore, so the filtering below can be tested on its own. The
// filtering is where the quiet failures live: one entry with a role OpenRouter
// does not accept makes it reject the ENTIRE request, so a single malformed
// message would fail a step that is otherwise perfectly good.
func studioHistory(in []studioMessage) []openrouter.Message {
	out := make([]openrouter.Message, 0, len(in))
	for _, m := range in {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		switch role {
		case "user", "assistant", "tool", "system":
		default:
			log.Printf("ai studio: dropping message with role %q", m.Role)
			continue
		}
		// A user turn carrying pictures becomes a multi-part message, which
		// is the only shape OpenRouter reads an image in. Any other role is
		// left alone: an image part on a tool result is not a thing, and the
		// whole request is rejected if one slips through.
		if role == "user" && len(m.Images) > 0 {
			out = append(out, openrouter.UserMessageWithImages(m.Content, m.Images))
			continue
		}
		out = append(out, openrouter.Message{
			Role:       role,
			Content:    m.Content,
			Name:       m.Name,
			ToolCallID: m.ToolCallID,
			ToolCalls:  m.ToolCalls,
		})
	}
	return out
}

// studioTools passes the renderer's schemas through, having checked only that
// each one parses and names a function.
//
// Not validated further on purpose. The studio registers its twelve tools in
// the renderer and their schemas are the vendor's; a backend that kept its own
// copy would be a second source of truth that goes stale the first time
// @hyperframes/studio updates.
func studioTools(raw []json.RawMessage) ([]openrouter.Tool, error) {
	tools := make([]openrouter.Tool, 0, len(raw))
	for _, r := range raw {
		var t openrouter.Tool
		if err := json.Unmarshal(r, &t); err != nil {
			return nil, err
		}
		if t.Function.Name == "" {
			return nil, fmt.Errorf("a tool carried no function name")
		}
		if t.Type == "" {
			t.Type = "function"
		}
		tools = append(tools, t)
	}
	return tools, nil
}
