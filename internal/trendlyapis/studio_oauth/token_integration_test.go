package studio_oauth_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/internal/trendlyapis/studio_oauth"
)

// The checks that only mean something against real Firestore: an
// authorization code is single-use, and "single" has to hold when two token
// requests race. A fake would prove the handler reads a map.
//
// Opt-in, because it needs credentials and a database:
//
//	STUDIO_OAUTH_IT=1 FIREBASE_CONFIG_PATH=.../service-account.json \
//	  go test ./internal/trendlyapis/studio_oauth/ -run Integration -v
//
// It only seeds and deletes its own documents in oauthCodes, and every case
// here is a rejection — nothing in this file mints a session, so it creates
// no Firebase user and touches no real account.
func requireIntegration(t *testing.T) {
	t.Helper()
	if os.Getenv("STUDIO_OAUTH_IT") == "" {
		t.Skip("set STUDIO_OAUTH_IT=1 (and FIREBASE_CONFIG_PATH) to run against Firestore")
	}
}

const verifier = "ZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZ-test-verifier"

func challenge() string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func router() *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/oauth/token", studio_oauth.Token)
	return r
}

func seedCode(t *testing.T, code string, mutate func(*trendlymodels.OAuthCode)) {
	t.Helper()
	now := trendlymodels.NowMillis()
	rec := &trendlymodels.OAuthCode{
		ClientID:      studio_oauth.ClientIDStudio,
		UID:           "integration-test-uid-never-minted",
		RedirectURI:   "http://127.0.0.1:9123/cb",
		CodeChallenge: challenge(),
		CreatedAt:     now,
		ExpiresAt:     now + 60_000,
	}
	if mutate != nil {
		mutate(rec)
	}
	if err := trendlymodels.InsertOAuthCode(context.Background(), code, rec); err != nil {
		t.Fatalf("seeding the code failed: %v", err)
	}
	t.Cleanup(func() { trendlymodels.DeleteOAuthCode(context.Background(), code) })
}

func postToken(t *testing.T, form url.Values) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	router().ServeHTTP(rec, req)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body
}

func codeForm(code, verif, redirect string) url.Values {
	return url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"code_verifier": {verif},
		"client_id":     {studio_oauth.ClientIDStudio},
		"redirect_uri":  {redirect},
	}
}

func TestIntegrationWrongVerifierIsRejectedAndBurnsTheCode(t *testing.T) {
	requireIntegration(t)
	code, _ := studio_oauth.RandomToken(32)
	seedCode(t, code, nil)

	// The attack: the code was lifted off the loopback redirect, but the
	// verifier never left the app that started the sign-in.
	status, body := postToken(t, codeForm(code, strings.Repeat("q", 64), "http://127.0.0.1:9123/cb"))
	if status != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Fatalf("a wrong verifier was not rejected: %d %v", status, body)
	}

	// And the code is spent even though the attempt failed, so the real
	// holder cannot be raced and an attacker gets no second guess.
	status, body = postToken(t, codeForm(code, verifier, "http://127.0.0.1:9123/cb"))
	if status != http.StatusBadRequest {
		t.Fatalf("a burnt code was accepted afterwards: %d %v", status, body)
	}
}

func TestIntegrationCodeIsSingleUse(t *testing.T) {
	requireIntegration(t)
	code, _ := studio_oauth.RandomToken(32)
	// Mismatched redirect, so the first call is rejected after redemption and
	// never reaches Firebase — the point here is that the second call sees a
	// spent code, not what a successful exchange returns.
	seedCode(t, code, nil)

	first, _ := postToken(t, codeForm(code, verifier, "http://127.0.0.1:9999/other"))
	if first != http.StatusBadRequest {
		t.Fatalf("a mismatched redirect was accepted: %d", first)
	}
	_, body := postToken(t, codeForm(code, verifier, "http://127.0.0.1:9123/cb"))
	if body["error"] != "invalid_grant" {
		t.Fatalf("the code survived its first redemption: %v", body)
	}
}

func TestIntegrationExpiredCodeIsRejected(t *testing.T) {
	requireIntegration(t)
	code, _ := studio_oauth.RandomToken(32)
	seedCode(t, code, func(r *trendlymodels.OAuthCode) {
		r.ExpiresAt = trendlymodels.NowMillis() - 1
	})
	status, body := postToken(t, codeForm(code, verifier, "http://127.0.0.1:9123/cb"))
	if status != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Fatalf("an expired code was accepted: %d %v", status, body)
	}
}

func TestIntegrationUnknownCodeIsRejected(t *testing.T) {
	requireIntegration(t)
	status, body := postToken(t, codeForm("no-such-code-at-all", verifier, "http://127.0.0.1:9123/cb"))
	if status != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Fatalf("an unknown code was accepted: %d %v", status, body)
	}
}

func TestIntegrationUnsupportedGrantIsRejected(t *testing.T) {
	requireIntegration(t)
	status, body := postToken(t, url.Values{"grant_type": {"password"}, "client_id": {studio_oauth.ClientIDStudio}})
	if status != http.StatusBadRequest || body["error"] != "unsupported_grant_type" {
		t.Fatalf("the password grant was not refused: %d %v", status, body)
	}
}

func TestIntegrationUnknownClientIsRejected(t *testing.T) {
	requireIntegration(t)
	form := codeForm("whatever", verifier, "http://127.0.0.1:9123/cb")
	form.Set("client_id", "some-other-app")
	status, body := postToken(t, form)
	if status != http.StatusBadRequest || body["error"] != "invalid_client" {
		t.Fatalf("an unregistered client was accepted: %d %v", status, body)
	}
}
