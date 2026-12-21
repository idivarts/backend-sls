package ai

import (
	"encoding/json"
	"testing"

	"github.com/idivarts/backend-sls/pkg/openrouter"
)

func TestStudioToolsPassesSchemasThrough(t *testing.T) {
	raw := []json.RawMessage{
		json.RawMessage(`{"type":"function","function":{"name":"studio_set_text","description":"Set text","parameters":{"type":"object"}}}`),
		// No "type": the studio's own builder omits it, and OpenRouter requires
		// it. Defaulted rather than refused.
		json.RawMessage(`{"function":{"name":"studio_seek","description":"Move the playhead"}}`),
	}
	tools, err := studioTools(raw)
	if err != nil {
		t.Fatalf("studioTools: %v", err)
	}
	if len(tools) != 2 {
		t.Fatalf("got %d tools, want 2", len(tools))
	}
	if tools[0].Function.Name != "studio_set_text" {
		t.Errorf("name = %q", tools[0].Function.Name)
	}
	if tools[1].Type != "function" {
		t.Errorf("a schema with no type should default to function, got %q", tools[1].Type)
	}
}

// A nameless tool would be sent to OpenRouter and rejected there, failing the
// whole step. Caught here, where the error can say which half was wrong.
func TestStudioToolsRefusesANamelessFunction(t *testing.T) {
	_, err := studioTools([]json.RawMessage{json.RawMessage(`{"type":"function","function":{"description":"nameless"}}`)})
	if err == nil {
		t.Fatal("a tool with no function name was accepted")
	}
}

func TestStudioToolsRefusesUnparseableSchema(t *testing.T) {
	if _, err := studioTools([]json.RawMessage{json.RawMessage(`{not json`)}); err == nil {
		t.Fatal("unparseable schema was accepted")
	}
}

// ── The rule this protects ──────────────────────────────────────────────────
// The renderer supplies the conversation; the backend supplies the brand. If
// the client could omit the brand's system prompt, a stale desktop build would
// quietly stop applying the Design System — the voice, palette and rules — and
// nothing would look broken. The films would just drift off-brand.
//
// So ours is always present and always first, and the renderer's own system
// message (local skill docs, the state of the open composition) is kept beside
// it rather than instead of it.
func TestStudioMessagesKeepsBothSystemPrompts(t *testing.T) {
	in := studioTurnIn{Messages: []studioMessage{
		{Role: "system", Content: "LOCAL CONTEXT: skills and the open composition"},
		{Role: "user", Content: "make the title bigger"},
	}}
	got := studioHistory(in.Messages)

	// studioMessages puts the brand prompt in front of exactly this list, so
	// what matters here is that the client's own system message SURVIVES and
	// keeps its place relative to the turn it belongs with.
	if len(got) != 2 {
		t.Fatalf("got %d messages, want 2", len(got))
	}
	if got[0].Role != "system" || got[0].Content == "" {
		t.Errorf("the client's system message was dropped: %+v", got[0])
	}
	if got[1].Role != "user" {
		t.Errorf("order changed: %q then %q", got[0].Role, got[1].Role)
	}
}

// An unknown role makes OpenRouter reject the whole request, so one malformed
// entry would fail a step that is otherwise fine. Dropped and logged instead.
func TestStudioMessagesDropsUnknownRoles(t *testing.T) {
	in := studioTurnIn{Messages: []studioMessage{
		{Role: "user", Content: "hello"},
		{Role: "developer", Content: "not a role OpenRouter accepts"},
		{Role: "", Content: "no role at all"},
		{Role: "TOOL", Content: "uppercase is still a tool result", ToolCallID: "call_1"},
	}}
	got := studioHistory(in.Messages)

	if len(got) != 2 {
		t.Fatalf("got %d messages, want the user turn and the tool result", len(got))
	}
	if got[0].Role != "user" {
		t.Errorf("first surviving role = %q", got[0].Role)
	}
	if got[1].Role != "tool" {
		t.Errorf("an uppercase role should normalise to lowercase, got %q", got[1].Role)
	}
}

// Tool results have to carry their call id back, or the model cannot tell which
// request each answer belongs to and the step fails.
func TestStudioMessagesPreservesToolWiring(t *testing.T) {
	call := openrouter.ToolCall{ID: "call_7", Type: "function"}
	call.Function.Name = "studio_seek"
	in := studioTurnIn{Messages: []studioMessage{
		{Role: "assistant", ToolCalls: []openrouter.ToolCall{call}},
		{Role: "tool", ToolCallID: "call_7", Content: `{"ok":true}`},
	}}
	msgs := studioHistory(in.Messages)

	if len(msgs[0].ToolCalls) != 1 || msgs[0].ToolCalls[0].ID != "call_7" {
		t.Errorf("the assistant's tool call was lost: %+v", msgs[0].ToolCalls)
	}
	if msgs[0].ToolCalls[0].Function.Name != "studio_seek" {
		t.Errorf("the tool name was lost: %+v", msgs[0].ToolCalls[0])
	}
	if msgs[1].ToolCallID != "call_7" {
		t.Errorf("tool_call_id = %q, want call_7 — the model cannot match the answer to its request without it", msgs[1].ToolCallID)
	}
}

// ── What this protects ──────────────────────────────────────────────────────
// The renderer drives the loop, so the backend sees a turn as a series of
// steps and has to tell the FIRST one — the user has just typed — from a
// continuation, which is the renderer coming back with tool results.
//
// Getting it wrong is expensive in both directions. Treating every step as
// first writes the user's message once per tool round, so one question appears
// four times in the thread. Treating none as first writes nothing at all,
// which is the bug this whole change exists to fix: the chat works for exactly
// one exchange and then has no memory.
func TestIsFirstStep(t *testing.T) {
	cases := []struct {
		name string
		msgs []studioMessage
		want bool
	}{
		{
			"the very first message in a thread",
			[]studioMessage{{Role: "user", Content: "make the title bigger"}},
			true,
		},
		{
			"a new question later in a thread",
			[]studioMessage{
				{Role: "user", Content: "first"},
				{Role: "assistant", Content: "done"},
				{Role: "user", Content: "now the colour"},
			},
			true,
		},
		{
			"the renderer coming back with a tool result",
			[]studioMessage{
				{Role: "user", Content: "make the title bigger"},
				{Role: "assistant", ToolCalls: nil},
				{Role: "tool", ToolCallID: "call_1", Content: `{"ok":true}`},
			},
			false,
		},
		{
			"a step after the model answered without tools",
			[]studioMessage{
				{Role: "user", Content: "hi"},
				{Role: "assistant", Content: "hello"},
			},
			false,
		},
		{
			"a client's own system message does not hide the user turn",
			[]studioMessage{
				{Role: "system", Content: "local context"},
				{Role: "user", Content: "make it shorter"},
			},
			true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isFirstStep(tc.msgs); got != tc.want {
				t.Errorf("isFirstStep = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLastUserMessageIsWhatWasJustTyped(t *testing.T) {
	msgs := []studioMessage{
		{Role: "user", Content: "first question"},
		{Role: "assistant", Content: "an answer"},
		{Role: "user", Content: "second question"},
	}
	if got := lastUserMessage(msgs); got != "second question" {
		t.Errorf("lastUserMessage = %q, want the most recent one", got)
	}
	if got := lastUserMessage(nil); got != "" {
		t.Errorf("lastUserMessage(nil) = %q, want empty", got)
	}
}

// ── attachments ────────────────────────────────────────────────────────────

func TestStudioHistoryUserImagesBecomeParts(t *testing.T) {
	out := studioHistory([]studioMessage{
		{Role: "user", Content: "match this palette", Images: []string{"https://cdn/x.jpg"}},
	})
	if len(out) != 1 {
		t.Fatalf("want 1 message, got %d", len(out))
	}
	if len(out[0].ContentParts) != 2 {
		t.Fatalf("want text + image parts, got %+v", out[0].ContentParts)
	}
	if out[0].ContentParts[1].Type != "image_url" ||
		out[0].ContentParts[1].ImageURL == nil ||
		out[0].ContentParts[1].ImageURL.URL != "https://cdn/x.jpg" {
		t.Fatalf("image part wrong: %+v", out[0].ContentParts[1])
	}
	// The plain string stays filled: a model that ignores parts still reads it.
	if out[0].Content != "match this palette" {
		t.Fatalf("content lost: %q", out[0].Content)
	}
}

// An image part on anything but a user turn makes OpenRouter reject the WHOLE
// request, so one stray tool result would kill the turn rather than itself.
func TestStudioHistoryImagesIgnoredOffUserTurns(t *testing.T) {
	for _, role := range []string{"assistant", "tool", "system"} {
		out := studioHistory([]studioMessage{
			{Role: role, Content: "x", ToolCallID: "c1", Images: []string{"https://cdn/x.jpg"}},
		})
		if len(out) != 1 {
			t.Fatalf("%s: want 1 message, got %d", role, len(out))
		}
		if out[0].ContentParts != nil {
			t.Fatalf("%s: images must not become parts: %+v", role, out[0].ContentParts)
		}
	}
}

func TestStudioHistoryUserWithoutImagesIsPlain(t *testing.T) {
	out := studioHistory([]studioMessage{{Role: "user", Content: "hello"}})
	if out[0].ContentParts != nil {
		t.Fatalf("a plain ask must stay plain: %+v", out[0].ContentParts)
	}
}

// A picture with no words is a real ask ("what's wrong with this?"), and the
// empty-content check used to drop it before it was ever saved.
func TestLastUserTurnKeepsAnImageOnlyMessage(t *testing.T) {
	m := lastUserTurn([]studioMessage{
		{Role: "user", Content: "first"},
		{Role: "assistant", Content: "ok"},
		{Role: "user", Content: "", Images: []string{"https://cdn/a.png"}},
	})
	if m == nil || len(m.Images) != 1 || m.Content != "" {
		t.Fatalf("wrong turn: %+v", m)
	}
}

func TestTheMessageCapLeavesRoomForARealMediaTurn(t *testing.T) {
	// The renderer trims to 360 before sending. If this ever drops to or
	// below that, a turn the renderer considers well-formed is refused by
	// the server, and the failure arrives as "too many messages" in the
	// middle of a film the user is watching being built.
	//
	// The two numbers live in different repositories, which is the whole
	// reason to assert the relationship rather than trust it.
	const rendererTrimsTo = 360
	if maxStudioMessages <= rendererTrimsTo {
		t.Fatalf("maxStudioMessages = %d, but the renderer sends up to %d",
			maxStudioMessages, rendererTrimsTo)
	}
}
