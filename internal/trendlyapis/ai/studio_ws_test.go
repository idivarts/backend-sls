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
