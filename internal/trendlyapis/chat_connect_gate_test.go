package trendlyapis_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/trendlyapis"
)

// POST /api/v2/chat/connect refuses an account that has no chat. That refusal
// is CORRECT and PERMANENT — `isChatConnected` is set once, by CreateChannel,
// and it gates a Stream Chat billing event — but the client treated it as a
// retryable failure and produced 7,619 calls in 102 minutes against dev.
//
// These lock in the two things the fix depends on: the body says WHY, so a
// client can stop asking, and nothing expensive runs before the refusal.

func connectCtx(t *testing.T, manager map[string]interface{}) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v2/chat/connect", nil)
	c.Set("firebaseUID", "mgr-under-test")
	c.Set("userType", "manager")
	c.Set("manager", manager)
	trendlyapis.ChatConnect(c)
	return rec
}

func TestChatConnectRefusesWithAReason(t *testing.T) {
	// The shape every real manager document has had this field absent in:
	// Manager.IsChatConnected carries firestore:"...,omitempty", so a false
	// value is not written at all. 301 of 310 dev managers look like this.
	rec := connectCtx(t, map[string]interface{}{"name": "No Chat Yet"})

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}

	var body map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v (%s)", err, rec.Body.String())
	}

	// The machine-readable half. Without it a client can only pattern-match
	// the prose, which is what the legacy fallback in the app still does.
	if body["reason"] != "no_chat" {
		t.Errorf("reason = %v, want \"no_chat\"", body["reason"])
	}
	// The prose is part of the contract too: a bundle already on a device
	// matches on it, so changing it silently re-opens the storm there.
	if body["message"] != "Chat not connected" {
		t.Errorf("message = %v, want \"Chat not connected\"", body["message"])
	}
	// Nothing was minted. A token here would mean the account was made a
	// Stream monthly-active user, which is the thing the gate exists to stop.
	if _, ok := body["token"]; ok {
		t.Errorf("a refused connect must not carry a token, got %v", body["token"])
	}
}

func TestChatConnectRefusesAnExplicitFalse(t *testing.T) {
	// A document that does carry the field, set false — written by
	// trendlyapis.CreateBrand (IsChatConnected: false) before omitempty drops
	// it. `!= true` must cover both shapes.
	rec := connectCtx(t, map[string]interface{}{"isChatConnected": false})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
}

// TestChatConnectGateRunsBeforeTheCRMWrite reads the source.
//
// That is unusual, and deliberate: `updateContact` is unexported, takes no
// collaborator and is called for its side effect on SendGrid, so there is no
// seam to assert against at runtime. It used to be called ABOVE the gate — a
// ~1.3s network write performed before declining, on the call that is declined
// for 97% of accounts. Moving it back would restore the cost that made the
// retry loop expensive rather than merely noisy, and no behavioural test in
// this package would notice. Hence this one.
func TestChatConnectGateRunsBeforeTheCRMWrite(t *testing.T) {
	src, err := os.ReadFile("chat.go")
	if err != nil {
		t.Fatalf("read chat.go: %v", err)
	}
	body := string(src)

	start := strings.Index(body, "func ChatConnect(")
	if start < 0 {
		t.Fatal("ChatConnect not found in chat.go")
	}
	// Bound the search to this function, so ChatAuth's own updateContact call
	// (which is correct, and is what keeps the contact synced on every boot)
	// cannot satisfy it.
	rest := body[start:]
	if end := strings.Index(rest, "\nfunc "); end > 0 {
		rest = rest[:end]
	}

	gate := strings.Index(rest, `"isChatConnected"`)
	crm := strings.Index(rest, "updateContact(")
	if gate < 0 {
		t.Fatal("the isChatConnected gate is gone from ChatConnect")
	}
	if crm < 0 {
		t.Fatal("updateContact is no longer called from ChatConnect; the contact would stop syncing on this path")
	}
	if gate > crm {
		t.Errorf("updateContact runs BEFORE the isChatConnected gate — a refused call pays for a SendGrid write again (gate at %d, updateContact at %d)", gate, crm)
	}
}
