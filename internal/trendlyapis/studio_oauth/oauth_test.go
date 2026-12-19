package studio_oauth

import (
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
)

func challengeFor(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

const goodVerifier = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~"

func TestVerifyChallengeAcceptsTheMatchingVerifier(t *testing.T) {
	if !VerifyChallenge(challengeFor(goodVerifier), goodVerifier) {
		t.Fatal("the verifier that produced the challenge was rejected")
	}
}

func TestVerifyChallengeRejectsAWrongVerifier(t *testing.T) {
	// The attack this is here for: someone intercepted the code on the
	// loopback redirect and is trying to redeem it without the verifier.
	if VerifyChallenge(challengeFor(goodVerifier), strings.Repeat("a", 43)) {
		t.Fatal("a verifier that does not hash to the challenge was accepted")
	}
}

func TestVerifyChallengeRejectsAShortVerifier(t *testing.T) {
	// Short enough to brute force is the whole failure mode, so the length
	// floor is checked before the hash — a 4-char verifier that happens to
	// match must still lose.
	short := "abc"
	if VerifyChallenge(challengeFor(short), short) {
		t.Fatal("a 3-character verifier was accepted")
	}
}

func TestVerifyChallengeRejectsVerifierOutsideTheAlphabet(t *testing.T) {
	v := strings.Repeat("a", 42) + "!"
	if VerifyChallenge(challengeFor(v), v) {
		t.Fatal("a verifier with a character outside RFC 7636's alphabet was accepted")
	}
}

func TestValidChallengeRejectsPlain(t *testing.T) {
	c := challengeFor(goodVerifier)
	if ValidChallenge(c, "plain") {
		t.Fatal("the plain method was accepted; it puts the secret in the authorize request")
	}
	if !ValidChallenge(c, "S256") || !ValidChallenge(c, "s256") {
		t.Fatal("S256 should be accepted, case-insensitively")
	}
}

func TestValidChallengeRejectsAMalformedChallenge(t *testing.T) {
	for _, bad := range []string{"", "not base64url!!", base64.RawURLEncoding.EncodeToString([]byte("too short"))} {
		if ValidChallenge(bad, "S256") {
			t.Fatalf("accepted a malformed challenge: %q", bad)
		}
	}
}

func TestIsLoopbackRedirectAcceptsAnyPortOnTheLoopbackAddress(t *testing.T) {
	// Any port is required: the app takes whatever the OS gives it.
	for _, ok := range []string{
		"http://127.0.0.1:1/callback",
		"http://127.0.0.1:65535/callback",
		"http://127.0.0.1:49152/cb?x=1",
		"http://[::1]:7777/callback",
	} {
		if !IsLoopbackRedirect(ok) {
			t.Fatalf("rejected a valid loopback redirect: %q", ok)
		}
	}
}

func TestIsLoopbackRedirectRejectsEverythingElse(t *testing.T) {
	for _, bad := range []string{
		"https://evil.example.com/callback",  // not loopback
		"http://evil.example.com/callback",   // not loopback
		"http://localhost:8080/callback",     // name lookup can be pointed elsewhere
		"http://127.0.0.1.evil.com/callback", // prefix trick
		"http://user:pass@127.0.0.1:8080/cb", // credentials ride along
		"http://127.0.0.1:8080/cb#frag",      // fragment rides along
		"file:///etc/passwd",                 // not http
		"",                                   // empty
	} {
		if IsLoopbackRedirect(bad) {
			t.Fatalf("accepted a redirect it should refuse: %q", bad)
		}
	}
}

func TestSameRedirectIsExact(t *testing.T) {
	if SameRedirect("http://127.0.0.1:1234/cb", "http://127.0.0.1:1234/cb/") {
		t.Fatal("a trailing slash was treated as the same redirect")
	}
	if SameRedirect("", "") {
		t.Fatal("two empty redirects were treated as a match")
	}
	if !SameRedirect("http://127.0.0.1:1234/cb", "http://127.0.0.1:1234/cb") {
		t.Fatal("identical redirects were not a match")
	}
}

func TestAppendQueryKeepsTheClientsOwnQuery(t *testing.T) {
	got := AppendQuery("http://127.0.0.1:9/cb?keep=1", map[string]string{"code": "abc", "state": "xyz", "empty": ""})
	for _, want := range []string{"keep=1", "code=abc", "state=xyz"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
	if strings.Contains(got, "empty=") {
		t.Fatalf("an empty parameter was written: %q", got)
	}
}

func TestSanitizeProviderHintWhitelists(t *testing.T) {
	// The value is reflected into the sign-in page, so anything unrecognised
	// must become the empty string rather than be escaped and passed through.
	if SanitizeProviderHint("<script>alert(1)</script>") != "" {
		t.Fatal("an unknown provider hint was not dropped")
	}
	if SanitizeProviderHint("GOOGLE") != "google" {
		t.Fatal("a known provider was not normalised")
	}
}

func TestIsKnownClient(t *testing.T) {
	if !IsKnownClient(ClientIDStudio) {
		t.Fatal("the desktop app is not a known client")
	}
	if IsKnownClient("some-other-app") {
		t.Fatal("an unregistered client id was accepted")
	}
}

func TestRandomUserCodeIsReadable(t *testing.T) {
	code, err := RandomUserCode()
	if err != nil {
		t.Fatal(err)
	}
	if len(code) != 9 || code[4] != '-' {
		t.Fatalf("expected XXXX-XXXX, got %q", code)
	}
	// The point of the alphabet is that a person can read it off one screen
	// and type it on another without hitting 0/O or 1/I.
	for _, r := range strings.ReplaceAll(code, "-", "") {
		if !strings.ContainsRune(userCodeAlphabet, r) {
			t.Fatalf("character %q is outside the readable alphabet", r)
		}
	}
}

func TestRandomTokenIsDistinct(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		tok, err := RandomToken(32)
		if err != nil {
			t.Fatal(err)
		}
		if seen[tok] {
			t.Fatal("RandomToken repeated a value")
		}
		seen[tok] = true
	}
}

func TestStagePathPrefixMatchesWhatTheProxyStrips(t *testing.T) {
	// The dev stage is served under /dev and the proxy strips it before Gin
	// sees the path (api_handler.StartLambda). Any URL we hand to a browser
	// has to put it back, or the device flow's link 404s on dev and only on
	// dev — the kind of bug that passes every local test.
	t.Setenv("STAGE", "dev")
	if StagePathPrefix() != "/dev" {
		t.Fatalf("expected /dev on the dev stage, got %q", StagePathPrefix())
	}
	t.Setenv("STAGE", "prod")
	if StagePathPrefix() != "" {
		t.Fatalf("expected no prefix on prod, got %q", StagePathPrefix())
	}
}

// The browser must keep the stage prefix on every call back to us.
//
// This is the failure that reaches production-shaped environments and not
// local ones: served at /dev/oauth/authorize, a root-relative
// fetch("/oauth/complete") resolves to the *prod* stage, which answers
// 403 "Missing Authentication Token" with no error_description — so the page
// falls back to its generic message and nothing ever arrives in the dev
// lambda's logs. It cost a sign-in that looked broken for no visible reason.
func TestSignInPageKeepsTheStagePrefixOnItsCallback(t *testing.T) {
	t.Setenv("STAGE", "dev")
	if got := StagePathPrefix(); got != "/dev" {
		t.Fatalf("StagePathPrefix() = %q on the dev stage, want /dev", got)
	}
	if strings.Contains(signInHTML, `fetch("/oauth/complete"`) {
		t.Error("the sign-in page fetches a root-relative /oauth/complete, which drops the stage prefix")
	}
	if !strings.Contains(signInHTML, `fetch(BASE + "/oauth/complete"`) {
		t.Error("the sign-in page should call BASE + /oauth/complete so the stage prefix survives")
	}
	if !strings.Contains(signInHTML, "const BASE =") {
		t.Error("BASE is used but never declared in the page")
	}
	if strings.Contains(devicePromptHTML, `action="/oauth/device"`) {
		t.Error("the device form posts to a root-relative path, which drops the stage prefix")
	}
	if !strings.Contains(devicePromptHTML, "__BASE__/oauth/device") {
		t.Error("the device form should carry the stage prefix placeholder")
	}
}

// Coming back from a provider must not start another round trip.
//
// The flag that marks the return was read twice: the handler consumed it, and
// then the auto-start at the foot of the module read it again, found it gone,
// and redirected afresh. Against a real provider that is an endless loop —
// seen as three identical /oauth/authorize hits, same state, 8 seconds apart.
func TestReturningFromARedirectDoesNotStartAnother(t *testing.T) {
	if !strings.Contains(signInHTML, "const RETURNING =") {
		t.Fatal("the page should latch the redirect-return flag once, into a constant")
	}
	if strings.Contains(signInHTML, `if (!sessionStorage.getItem("hf-redirecting"))`) {
		t.Error("the auto-start re-reads a flag the handler above already consumed, so it loops")
	}
	if !strings.Contains(signInHTML, "if (!RETURNING) {") {
		t.Error("the auto-start should be guarded by the latched constant")
	}
}

// A provider hint must not start a redirect by itself.
//
// This page is served from be.trendly.now while the Firebase authDomain is a
// firebaseapp.com subdomain. Since Chrome partitioned third-party storage,
// getRedirectResult on a cross-domain return comes back empty, so the
// automatic redirect could never finish: sign in at Google, land back here,
// "that sign-in did not complete". A click opens a popup, and the popup works.
// The dev log caught both in one session — the same person failing on the
// automatic path at 15:05 and completing on the button at 15:07.
func TestTheProviderHintLeadsButDoesNotSignIn(t *testing.T) {
	if strings.Contains(signInHTML, "social(HINT") {
		t.Error("the hint still starts sign-in itself; it must only lead the eye to a button")
	}
	if !strings.Contains(signInHTML, "signInWithPopup(auth, providerFor(providerName))") {
		t.Error("provider sign-in should go through a popup, which a click can open")
	}
	if !strings.Contains(signInHTML, `e?.code === "auth/popup-blocked"`) {
		t.Error("a blocked popup should still have a fallback")
	}
	// The old dead end was "Please try again", which sends the person around
	// the same failing path. A message should say what to do differently.
	if strings.Contains(signInHTML, "That sign-in did not complete. Please try again.") {
		t.Error("the failure message should not tell the person to repeat what just failed")
	}
}
