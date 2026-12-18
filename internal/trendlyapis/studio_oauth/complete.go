package studio_oauth

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/firebase/fauth"
)

// codeTTL is deliberately tiny. The code only has to survive one redirect from
// the browser to a listener on the same machine; a minute is already generous
// and nothing legitimate needs more.
const codeTTL = 60 * time.Second

type completeBody struct {
	RequestID string `json:"request_id"`
	IDToken   string `json:"id_token"`
	// DeviceCode is set instead of RequestID when the page is finishing a
	// device-flow approval rather than a desktop sign-in.
	DeviceCode string `json:"device_code"`
}

// Complete is called by the sign-in page once Firebase has authenticated the
// person. It turns a Firebase ID token into an authorization code bound to the
// PKCE challenge recorded at /authorize.
//
// POST /oauth/complete
//
// The page is on our origin and the ID token is verified here, so this
// endpoint cannot be used to mint a code for someone else: whoever calls it
// must already hold a valid Firebase session.
func Complete(c *gin.Context) {
	var body completeBody
	if err := c.ShouldBindJSON(&body); err != nil || body.IDToken == "" {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":             "invalid_request",
			"error_description": "request_id and id_token are required",
		})
		return
	}

	ctx := c.Request.Context()
	// AndCheckRevoked, not the plain verify. This is the one endpoint that
	// turns a short-lived token into a fresh long-lived session, so a token
	// minted before the account signed out everywhere must not pass here —
	// otherwise /oauth/revoke promises a guarantee this path quietly breaks
	// for the rest of that token's hour. Costs one lookup per sign-in.
	token, err := fauth.Client.VerifyIDTokenAndCheckRevoked(ctx, body.IDToken)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{
			"error":             "invalid_grant",
			"error_description": "That sign-in could not be verified. Please try again.",
		})
		return
	}

	// Trendly Studio is a brand-side product. An influencer account signs in
	// to Firebase perfectly well, so without this check they would reach the
	// editor and then fail confusingly on the first brand API call — the same
	// reason the brand app has a wrong-app screen.
	if !isManager(ctx, token.UID) {
		c.JSON(http.StatusForbidden, gin.H{
			"error":             "access_denied",
			"error_description": "This is a creator account. Trendly Studio is part of the brand app — sign in with your brand account.",
		})
		return
	}

	if body.DeviceCode != "" {
		completeDevice(c, body.DeviceCode, token.UID)
		return
	}

	now := trendlymodels.NowMillis()
	req, err := trendlymodels.ConsumeOAuthRequest(ctx, body.RequestID, now)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":             "invalid_request",
			"error_description": describeRequestErr(err),
		})
		return
	}

	code, err := RandomToken(32)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "server_error"})
		return
	}
	rec := &trendlymodels.OAuthCode{
		ClientID:      req.ClientID,
		UID:           token.UID,
		RedirectURI:   req.RedirectURI,
		CodeChallenge: req.CodeChallenge,
		CreatedAt:     now,
		ExpiresAt:     now + codeTTL.Milliseconds(),
	}
	if err := trendlymodels.InsertOAuthCode(ctx, code, rec); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "server_error"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"redirect_to": AppendQuery(req.RedirectURI, map[string]string{
			"code":  code,
			"state": req.State,
		}),
	})
}

func describeRequestErr(err error) string {
	switch {
	case errors.Is(err, trendlymodels.ErrOAuthAlreadyUsed):
		return "This sign-in was already completed. Start again from Trendly Studio."
	case errors.Is(err, trendlymodels.ErrOAuthNotFound):
		return "This sign-in link has expired. Start again from Trendly Studio."
	default:
		return "Could not complete sign-in. Please try again."
	}
}

// isManager reports whether the uid is a brand-side account.
//
// Through the model, not a raw collection read: every Firestore access in this
// repo goes through trendlymodels (see CLAUDE.md). Not through
// TrendlyMiddleware either, because this request carries no Authorization
// header — the ID token is in the body, having just been produced by the page.
func isManager(_ context.Context, uid string) bool {
	var m trendlymodels.Manager
	return m.Get(uid) == nil
}
