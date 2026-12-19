package studio_oauth

import (
	"log"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/middlewares"
	"github.com/idivarts/backend-sls/pkg/firebase/fauth"
)

// WebSession hands the desktop app what it needs to sign the person into a
// brand-app page it embeds.
//
// POST /api/v2/managers/me/web-session
//
// The desktop app holds an OAuth session, which is an ID token it sends as a
// bearer. A page it embeds from the brand app holds none: the brand app signs
// in with the Firebase client SDK and keeps the result in that origin's own
// storage, which nothing in the desktop app has ever written. So Brand
// Profile, Billing and the rest opened at the brand app's login screen, with
// the person already signed in two inches to the left.
//
// A custom token is the bridge Firebase provides for exactly this: minted
// here for the uid the caller has already proven, redeemed by the client SDK
// on the brand app's own origin. The web config travels with it so the
// desktop app does not carry a second copy of the project's identity that can
// drift from this one.
//
// No escalation: the caller must already hold a valid session for that uid,
// and what comes back signs in as nobody else.
func WebSession(c *gin.Context) {
	uid, ok := middlewares.GetUserId(c)
	if !ok || uid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "not signed in"})
		return
	}

	key := webAPIKey()
	if key == "" {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error":             "not_configured",
			"error_description": ErrNoWebAPIKey.Error(),
		})
		return
	}

	token, err := fauth.Client.CustomToken(c.Request.Context(), uid)
	if err != nil {
		log.Printf("studio: minting a web session for %s failed: %v", uid, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not start a web session"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"custom_token": token,
		"api_key":      key,
		"auth_domain":  authDomain(),
		"project_id":   projectID(),
	})
}
