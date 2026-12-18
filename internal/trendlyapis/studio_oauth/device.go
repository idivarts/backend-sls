package studio_oauth

import (
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/myutil"
)

// The device flow, RFC 8628, for a client with no browser of its own — the
// hyperframes CLI, a headless build box, a terminal over ssh. The person reads
// a short code off that screen and types it into a browser anywhere.
//
// Unlike the desktop flow there is no loopback to redirect to, so the client
// polls instead. PKCE does not apply: there is no redirect to intercept.

const (
	deviceTTL = 15 * time.Minute
	// pollInterval is what a client is told to wait, and what slow_down
	// enforces. Five seconds over fifteen minutes is at most 180 polls.
	pollInterval = 5
)

// DeviceAuthorization starts a device flow.
//
// POST /oauth/device/code  (client_id)
func DeviceAuthorization(c *gin.Context) {
	clientID := c.PostForm("client_id")
	if clientID == "" {
		clientID = c.Query("client_id")
	}
	if !IsKnownClient(clientID) {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":             "invalid_client",
			"error_description": "unknown client_id",
		})
		return
	}

	deviceCode, err := RandomToken(32)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "server_error"})
		return
	}
	userCode, err := RandomUserCode()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "server_error"})
		return
	}

	ctx := c.Request.Context()
	now := trendlymodels.NowMillis()
	expires := now + deviceTTL.Milliseconds()

	rec := &trendlymodels.OAuthDeviceCode{
		ClientID:  clientID,
		UserCode:  userCode,
		CreatedAt: now,
		ExpiresAt: expires,
		Interval:  pollInterval,
	}
	if err := trendlymodels.InsertOAuthDeviceCode(ctx, deviceCode, rec); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "server_error"})
		return
	}
	// The pointer is what makes the typed code resolvable without a query,
	// and so without an index in either index file.
	if err := trendlymodels.InsertOAuthUserCodePointer(ctx, userCode, deviceCode, expires); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "server_error"})
		return
	}

	base := publicBaseURL(c)
	c.JSON(http.StatusOK, gin.H{
		"device_code":               deviceCode,
		"user_code":                 userCode,
		"verification_uri":          base + "/oauth/device",
		"verification_uri_complete": base + "/oauth/device?user_code=" + userCode,
		"expires_in":                int64(deviceTTL.Seconds()),
		"interval":                  pollInterval,
	})
}

// DeviceVerify is the page the person opens. With a user_code already in the
// query it goes straight to sign-in; without one it asks for the code first.
//
// GET /oauth/device
func DeviceVerify(c *gin.Context) {
	userCode := c.Query("user_code")
	if userCode == "" {
		renderDevicePrompt(c)
		return
	}

	deviceCode, err := trendlymodels.FindOAuthDeviceCodeByUserCode(c.Request.Context(), userCode)
	if err != nil {
		renderError(c, http.StatusBadRequest, "That code is not valid",
			"Check the code shown on your other device, or start again there.")
		return
	}
	rec, err := trendlymodels.GetOAuthDeviceCode(c.Request.Context(), deviceCode)
	if err != nil || rec.ExpiresAt <= trendlymodels.NowMillis() {
		renderError(c, http.StatusBadRequest, "That code has expired",
			"Start again on your other device to get a new one.")
		return
	}
	if webAPIKey() == "" {
		renderError(c, http.StatusServiceUnavailable, "Sign-in is not configured",
			"This Trendly deployment has no FIREBASE_WEB_API_KEY set.")
		return
	}

	renderSignIn(c, signInView{
		// The device code rides in place of a request id; the page posts it
		// back as device_code and /oauth/complete approves rather than mints.
		DeviceCode: deviceCode,
		APIKey:     webAPIKey(),
		AuthDomain: authDomain(),
		ProjectID:  projectID(),
	})
}

// completeDevice marks a device code approved, from /oauth/complete.
func completeDevice(c *gin.Context, deviceCode, uid string) {
	err := trendlymodels.ApproveOAuthDeviceCode(c.Request.Context(), deviceCode, uid, trendlymodels.NowMillis())
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":             "invalid_request",
			"error_description": describeRequestErr(err),
		})
		return
	}
	// No redirect: the device that asked is somewhere else entirely, and it
	// is polling. The page just says it can be closed.
	c.JSON(http.StatusOK, gin.H{"redirect_to": publicBaseURL(c) + "/oauth/device/done"})
}

// DeviceDone is where the browser lands once approval is recorded.
func DeviceDone(c *gin.Context) {
	renderError(c, http.StatusOK, "You're signed in",
		"You can close this tab and return to the app that showed you the code.")
}

// publicBaseURL is the address a browser must use to reach us.
//
// From configuration first, and only from the request as a fallback. The
// request's Host is whatever header the caller sent: API Gateway normally
// pins it, but this function's entire output is a link a person is told to
// open, so it should not rest on that. SELF_BASE_URL is already a
// provider-level variable for exactly this.
//
// The /dev suffix is not decoration. The dev stage is served under a /dev
// base path that the proxy strips before Gin sees it (StartLambda's
// StripBasePath), so the path Gin knows is not the path a browser must use,
// and a link built from the request alone 404s on dev and only on dev.
func publicBaseURL(c *gin.Context) string {
	if base := strings.TrimRight(os.Getenv("SELF_BASE_URL"), "/"); base != "" {
		return base + StagePathPrefix()
	}

	// Local development, where SELF_BASE_URL is unset. API Gateway terminates
	// TLS, so a deployed request always looks like plain http here and the
	// scheme has to come from the forwarded header.
	scheme := c.GetHeader("X-Forwarded-Proto")
	if scheme == "" {
		if c.Request.TLS != nil {
			scheme = "https"
		} else {
			scheme = "http"
		}
	}
	return scheme + "://" + c.Request.Host + StagePathPrefix()
}

// StagePathPrefix is the base path the proxy strips from incoming requests and
// which therefore has to be put back into any URL we hand out.
func StagePathPrefix() string {
	if myutil.IsDevEnvironment() {
		return "/dev"
	}
	return ""
}

func renderDevicePrompt(c *gin.Context) {
	c.Header("Content-Type", "text/html; charset=utf-8")
	c.Header("Cache-Control", "no-store, max-age=0")
	c.Status(http.StatusOK)
	// The form's action must carry the stage prefix. Root-relative, it posts
	// to the prod stage from a page served by dev — the same way the sign-in
	// page's fetch did, which is how this was found.
	_, _ = c.Writer.WriteString(strings.ReplaceAll(devicePromptHTML, "__BASE__", StagePathPrefix()))
}

const devicePromptHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Connect a device · Trendly</title><style>` + brandCSS + `</style></head>
<body><main class="card">
  <div class="mark">` + markSVG + `</div>
  <h1>Connect a device</h1>
  <p class="sub">Enter the code shown on your other device.</p>
  <form method="GET" action="__BASE__/oauth/device">
    <input name="user_code" placeholder="XXXX-XXXX" autocapitalize="characters"
           autocomplete="off" spellcheck="false" required>
    <button class="primary" type="submit">Continue</button>
  </form>
</main></body></html>`
