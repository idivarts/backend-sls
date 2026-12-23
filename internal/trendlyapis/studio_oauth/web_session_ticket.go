package studio_oauth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/middlewares"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/firebase/fauth"
)

// How long a hand-off ticket is good for.
//
// The budget this has to cover is a cold page load: the brand app's bundle,
// its Firebase client booting, and only then the redeem. A minute is the
// number that reads well in a design document and the one that turns a slow
// first load into a sign-in failure, so this is two. The exposure barely
// moves — the page strips the ticket from the address as soon as it has
// redeemed it, and a ticket already used is dead whatever the clock says.
const studioTicketTTL = 120 * time.Second

// Why a ticket exists at all, when WebSession already mints a custom token.
//
// A custom token IS a session: whoever holds it becomes that manager. Handing
// one to a page means either putting it in the address — where it lands in
// history, in logs and in a referrer — or executing script inside the page to
// plant it, which is the desktop app acting on a document it did not render.
//
// So the direction is inverted. The desktop asks for a ticket, which is worth
// nothing on its own, and puts that in the address. The page posts it back
// here over its own connection and receives the token directly, then strips
// the ticket from its URL. The credential never travels where the ticket does.
//
// This is the shape of a session transfer anywhere it is done properly: a
// short-lived, single-use code redeemed over a back channel, as in RFC 8252's
// guidance for native apps.
//
// Two rules the caller has to keep, because this end cannot enforce either and
// both turn the ticket back into a leaked credential:
//
//   - It travels in the URL **fragment**, never the query string. A fragment
//     is not sent to a server and does not appear in a Referer header, so it
//     stays out of CloudFront and API Gateway access logs. A query parameter
//     is in both, for every same-origin request the page makes while it is
//     still in the address.
//   - The page redeems and clears it BEFORE product analytics initialise.
//     PostHog's first pageview sends the whole current URL, fragment and all,
//     which would put a live ticket in a third-party store for as long as it
//     has left to live.

// WebSessionTicket mints a hand-off ticket for the signed-in manager.
//
// POST /api/v2/managers/me/web-session/ticket
func WebSessionTicket(c *gin.Context) {
	uid, ok := middlewares.GetUserId(c)
	if !ok || uid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "not signed in"})
		return
	}

	// Fail here rather than at redeem. A ticket minted against a backend with
	// no web key is a ticket that can only ever fail, and it fails on the far
	// side of a page load, where the reason is much harder to see.
	if webAPIKey() == "" {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error":             "not_configured",
			"error_description": ErrNoWebAPIKey.Error(),
		})
		return
	}

	// The brand is a hint for the page, not a grant: it decides which brand the
	// embedded screen opens on, and is NOT checked against this manager's
	// memberships here. It does not need to be. What comes back from a redeem
	// signs in as this manager and nobody else, and the brand app's own rules
	// decide what that manager may read — naming a brand they are not in buys
	// a screen that refuses to load, which is what it should do.
	var body struct {
		BrandID string `json:"brandId"`
	}
	// A missing or malformed body only means no brand was named, which is the
	// onboarding case. It is not worth a 400.
	_ = c.ShouldBindJSON(&body)

	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		log.Printf("studio: could not generate a hand-off ticket for %s: %v", uid, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not start a web session"})
		return
	}
	ticket := base64.RawURLEncoding.EncodeToString(secret)

	now := time.Now()
	expires := now.Add(studioTicketTTL)
	row := &trendlymodels.StudioWebTicket{
		ManagerID: uid,
		BrandID:   body.BrandID,
		CreatedAt: now.UnixMilli(),
		ExpiresAt: expires,
	}
	if err := row.Set(ticketHash(ticket)); err != nil {
		log.Printf("studio: could not store a hand-off ticket for %s: %v", uid, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not start a web session"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"ticket":     ticket,
		"expires_at": expires.UnixMilli(),
	})
}

// RedeemWebSession trades a hand-off ticket for a web session.
//
// POST /api/v2/web-session/redeem
//
// Deliberately unauthenticated: the caller is a page that has no session yet,
// and acquiring one is the entire point. The ticket is the credential, which
// is why it is single-use, expires in under a minute, and is stored only as a
// hash.
func RedeemWebSession(c *gin.Context) {
	var body struct {
		Ticket string `json:"ticket"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Ticket == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "no ticket"})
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

	claimed, err := trendlymodels.RedeemStudioWebTicket(ticketHash(body.Ticket), time.Now())
	if err != nil {
		switch {
		case errors.Is(err, trendlymodels.ErrTicketUnknown),
			errors.Is(err, trendlymodels.ErrTicketUsed),
			errors.Is(err, trendlymodels.ErrTicketExpired):
			// One answer for all three. Which of them it was tells a caller
			// whether a ticket it is guessing at ever existed, and tells a
			// legitimate page nothing it can act on: in every case it needs a
			// fresh ticket from the app.
			c.JSON(http.StatusUnauthorized, gin.H{"error": "ticket not valid"})
		default:
			log.Printf("studio: redeeming a hand-off ticket failed: %v", err)
			c.JSON(http.StatusBadGateway, gin.H{"error": "could not start a web session"})
		}
		return
	}

	token, err := fauth.Client.CustomToken(c.Request.Context(), claimed.ManagerID)
	if err != nil {
		log.Printf("studio: minting a web session for %s failed: %v", claimed.ManagerID, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not start a web session"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"custom_token": token,
		"api_key":      key,
		"auth_domain":  authDomain(),
		"project_id":   projectID(),
		"brand_id":     claimed.BrandID,
	})
}

// ticketHash is what gets stored and looked up. The ticket itself never
// reaches Firestore.
func ticketHash(ticket string) string {
	sum := sha256.Sum256([]byte(ticket))
	return hex.EncodeToString(sum[:])
}
