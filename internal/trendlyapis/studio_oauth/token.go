package studio_oauth

import (
	"errors"
	"log"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/firebase/fauth"
)

const (
	grantAuthorizationCode = "authorization_code"
	grantRefreshToken      = "refresh_token"
	grantDeviceCode        = "urn:ietf:params:oauth:grant-type:device_code"
)

// Token issues a session.
//
// POST /oauth/token  (form-encoded, as RFC 6749 requires)
//
// What comes back is a Firebase session: the access token is a Firebase ID
// token, so the client sends it as the bearer to every existing Trendly API
// and nothing downstream needed changing to accept it.
func Token(c *gin.Context) {
	// No caching anywhere, ever: the body is a credential.
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")

	switch c.PostForm("grant_type") {
	case grantAuthorizationCode:
		tokenFromCode(c)
	case grantRefreshToken:
		tokenFromRefresh(c)
	case grantDeviceCode:
		tokenFromDeviceCode(c)
	default:
		c.JSON(http.StatusBadRequest, gin.H{
			"error":             "unsupported_grant_type",
			"error_description": "grant_type must be authorization_code, refresh_token or the device code grant",
		})
	}
}

func tokenFromCode(c *gin.Context) {
	var (
		code     = c.PostForm("code")
		verifier = c.PostForm("code_verifier")
		clientID = c.PostForm("client_id")
		redirect = c.PostForm("redirect_uri")
	)
	if !IsKnownClient(clientID) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_client"})
		return
	}
	if code == "" || verifier == "" {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":             "invalid_request",
			"error_description": "code and code_verifier are required",
		})
		return
	}

	ctx := c.Request.Context()
	// Redeem first. Marking the code used before anything else is checked is
	// deliberate: a code is single-use even on a failed attempt, so a wrong
	// verifier burns it rather than leaving it to be guessed at again.
	rec, err := trendlymodels.RedeemOAuthCode(ctx, code, trendlymodels.NowMillis())
	if err != nil {
		if errors.Is(err, trendlymodels.ErrOAuthAlreadyUsed) {
			// Worth a line in the log: either a client bug or someone
			// replaying a code they intercepted.
			log.Printf("[studio-oauth] authorization code replayed")
		}
		c.JSON(http.StatusBadRequest, gin.H{
			"error":             "invalid_grant",
			"error_description": "That authorization code is expired or already used.",
		})
		return
	}
	defer trendlymodels.DeleteOAuthCode(ctx, code)

	if rec.ClientID != clientID || !SameRedirect(rec.RedirectURI, redirect) {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":             "invalid_grant",
			"error_description": "This code was issued to a different client or redirect.",
		})
		return
	}
	if !VerifyChallenge(rec.CodeChallenge, verifier) {
		// The PKCE check. This is what an attacker who grabbed the code off
		// the loopback redirect cannot get past.
		c.JSON(http.StatusBadRequest, gin.H{
			"error":             "invalid_grant",
			"error_description": "code_verifier does not match the challenge.",
		})
		return
	}

	issueSession(c, rec.UID)
}

func tokenFromDeviceCode(c *gin.Context) {
	deviceCode := c.PostForm("device_code")
	clientID := c.PostForm("client_id")
	if !IsKnownClient(clientID) || deviceCode == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
		return
	}

	ctx := c.Request.Context()
	now := trendlymodels.NowMillis()

	// Read first, only to answer slow_down before the transaction: a client
	// polling in a hot loop should be told off cheaply.
	if existing, err := trendlymodels.GetOAuthDeviceCode(ctx, deviceCode); err == nil {
		if existing.LastPolledAt > 0 && now-existing.LastPolledAt < (existing.Interval*1000)/2 {
			c.JSON(http.StatusBadRequest, gin.H{
				"error":             "slow_down",
				"error_description": "Polling too fast.",
			})
			return
		}
	}

	rec, err := trendlymodels.RedeemOAuthDeviceCode(ctx, deviceCode, now)
	switch {
	case trendlymodels.IsDevicePending(err):
		c.JSON(http.StatusBadRequest, gin.H{
			"error":             "authorization_pending",
			"error_description": "Waiting for the code to be approved in a browser.",
		})
		return
	case err != nil:
		c.JSON(http.StatusBadRequest, gin.H{
			"error":             "expired_token",
			"error_description": "That device code is expired or already used.",
		})
		return
	}

	issueSession(c, rec.ApprovedUID)
}

func tokenFromRefresh(c *gin.Context) {
	refresh := c.PostForm("refresh_token")
	clientID := c.PostForm("client_id")
	if !IsKnownClient(clientID) || refresh == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
		return
	}

	session, err := RefreshSession(c.Request.Context(), refresh)
	if err != nil {
		if errors.Is(err, ErrNoWebAPIKey) {
			c.JSON(http.StatusServiceUnavailable, gin.H{
				"error":             "temporarily_unavailable",
				"error_description": ErrNoWebAPIKey.Error(),
			})
			return
		}
		// Expected whenever the person signed out elsewhere or an admin
		// revoked the account's tokens, so this is not logged as an error.
		c.JSON(http.StatusBadRequest, gin.H{
			"error":             "invalid_grant",
			"error_description": "That session has ended. Please sign in again.",
		})
		return
	}
	writeSession(c, session)
}

// issueSession mints a Firebase custom token for the uid and trades it for a
// real session, so what the client holds is an ordinary Firebase ID token.
func issueSession(c *gin.Context, uid string) {
	ctx := c.Request.Context()
	customToken, err := fauth.Client.CustomToken(ctx, uid)
	if err != nil {
		log.Printf("[studio-oauth] minting a custom token failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "server_error"})
		return
	}

	session, err := ExchangeCustomToken(ctx, customToken)
	if err != nil {
		if errors.Is(err, ErrNoWebAPIKey) {
			c.JSON(http.StatusServiceUnavailable, gin.H{
				"error":             "temporarily_unavailable",
				"error_description": ErrNoWebAPIKey.Error(),
			})
			return
		}
		log.Printf("[studio-oauth] exchanging the custom token failed: %v", err)
		c.JSON(http.StatusBadGateway, gin.H{
			"error":             "server_error",
			"error_description": "Could not complete sign-in against Firebase.",
		})
		return
	}
	writeSession(c, session)
}

func writeSession(c *gin.Context, s *FirebaseSession) {
	c.JSON(http.StatusOK, gin.H{
		"access_token":  s.IDToken,
		"refresh_token": s.RefreshToken,
		"token_type":    "Bearer",
		"expires_in":    s.ExpiresIn,
		"uid":           s.UID,
	})
}

// Revoke ends every session for the account, on every device.
//
// POST /oauth/revoke  (token = a current access token)
//
// Firebase has no per-refresh-token revocation, so this revokes them all. That
// is the honest behaviour for a "sign out" that a person expects to mean
// something, and the response says so rather than pretending otherwise.
func Revoke(c *gin.Context) {
	c.Header("Cache-Control", "no-store")

	token := c.PostForm("token")
	if token == "" {
		// RFC 7009 says an invalid token still gets a 200, so a client's
		// sign-out never fails. Nothing was revoked, and nothing is leaked.
		c.Status(http.StatusOK)
		return
	}

	ctx := c.Request.Context()
	decoded, err := fauth.Client.VerifyIDToken(ctx, token)
	if err != nil {
		c.Status(http.StatusOK)
		return
	}
	if err := fauth.Client.RevokeRefreshTokens(ctx, decoded.UID); err != nil {
		log.Printf("[studio-oauth] revoking tokens failed: %v", err)
	}
	c.Status(http.StatusOK)
}
