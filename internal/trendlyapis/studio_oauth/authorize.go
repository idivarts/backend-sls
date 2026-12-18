package studio_oauth

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

// requestTTL is how long the person has to finish signing in. Long enough to
// find a password or approve on a phone, short enough that an abandoned
// attempt cannot be resumed later from a browser left open.
const requestTTL = 10 * time.Minute

// Authorize starts a sign-in. The desktop app opens this in the system
// browser — never in a webview, which is both what Google refuses and what
// would let the app read the person's credentials.
//
// GET /oauth/authorize
//
//	client_id, redirect_uri, code_challenge, code_challenge_method=S256,
//	state, scope?, provider? (google|apple|email: which button was pressed)
//
// Errors here are rendered as a page, not JSON: a person is looking at this
// in their browser. Only errors that pass the redirect check are sent back to
// the client, per RFC 6749 §4.1.2.1 — otherwise an attacker could use this
// endpoint to bounce arbitrary traffic at a URI of their choosing.
func Authorize(c *gin.Context) {
	clientID := c.Query("client_id")
	redirectURI := c.Query("redirect_uri")
	challenge := c.Query("code_challenge")
	method := c.DefaultQuery("code_challenge_method", "S256")
	state := c.Query("state")
	scope := c.Query("scope")

	if !IsKnownClient(clientID) {
		renderError(c, http.StatusBadRequest, "Unknown application",
			"This sign-in link came from an application Trendly does not recognise.")
		return
	}
	if !IsLoopbackRedirect(redirectURI) {
		// Deliberately not redirected: we have not established that this URI
		// belongs to the app, so sending anything to it is the attack.
		renderError(c, http.StatusBadRequest, "Invalid redirect",
			"Trendly Studio must receive sign-in on your own computer. This link asks for somewhere else.")
		return
	}
	if !ValidChallenge(challenge, method) {
		redirectErr(c, redirectURI, state, "invalid_request", "code_challenge must be a base64url S256 hash")
		return
	}
	if webAPIKey() == "" {
		// Fail loudly here rather than after the person has typed a password.
		renderError(c, http.StatusServiceUnavailable, "Sign-in is not configured",
			"This Trendly deployment has no FIREBASE_WEB_API_KEY set, so the sign-in page cannot start. Nothing is wrong with your account.")
		return
	}

	requestID, err := RandomToken(32)
	if err != nil {
		renderError(c, http.StatusInternalServerError, "Could not start sign-in", "Please try again.")
		return
	}

	now := trendlymodels.NowMillis()
	req := &trendlymodels.OAuthRequest{
		ClientID:      clientID,
		RedirectURI:   redirectURI,
		CodeChallenge: challenge,
		State:         state,
		Scope:         scope,
		CreatedAt:     now,
		ExpiresAt:     now + requestTTL.Milliseconds(),
	}
	if err := trendlymodels.InsertOAuthRequest(c.Request.Context(), requestID, req); err != nil {
		renderError(c, http.StatusInternalServerError, "Could not start sign-in", "Please try again.")
		return
	}

	renderSignIn(c, signInView{
		RequestID:  requestID,
		Provider:   SanitizeProviderHint(c.Query("provider")),
		APIKey:     webAPIKey(),
		AuthDomain: authDomain(),
		ProjectID:  projectID(),
	})
}

// redirectErr sends an OAuth error back to the client, which is only safe once
// the redirect URI has been checked.
func redirectErr(c *gin.Context, redirectURI, state, code, desc string) {
	c.Redirect(http.StatusFound, AppendQuery(redirectURI, map[string]string{
		"error":             code,
		"error_description": desc,
		"state":             state,
	}))
}
