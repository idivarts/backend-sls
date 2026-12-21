// Package studio holds the HTTP surface the desktop app needs and the brand
// app does not.
package studio

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/heygen"
)

// The HeyGen gateway: how the desktop app spends HeyGen without holding the
// HeyGen key.
//
// ── Why this exists ───────────────────────────────────────────────────────
// Trendly Studio runs the Hyperframes CLI as a subprocess, and `media-use`
// talks to HeyGen directly. The obvious way to make that work is to ship
// HEYGEN_API_KEY to the desktop and let the CLI use it. That is the one thing
// we must not do:
//
//   - A desktop app's files are readable by anyone running as that user, so
//     the key is extractable. It is the ORG-WIDE key — the same one every
//     brand's backend calls use — so one extracted copy is unmetered spend on
//     Trendly's own HeyGen account, by anyone who installs the app, revocable
//     only by rotating it for everybody.
//   - It bypasses the token wallet entirely. No 402, no per-org attribution,
//     no cap. Billing would never see it.
//
// serverless.trendly.yml already makes this argument for the verb service,
// where the key is deliberately absent. The desktop is that argument plus a
// laptop.
//
// ── How the CLI cooperates ────────────────────────────────────────────────
// Hyperframes designed for exactly this. From `hyperframes auth --help`:
//
//	HEYGEN_API_BASE   "A host app's gateway; with HEYGEN_API_KEY set, every
//	                   HeyGen call goes there with that key."
//
// Gateway mode turns on when HEYGEN_API_BASE names a host that is NOT
// heygen.com and HEYGEN_API_KEY is set. The CLI then sends every HeyGen call
// here, authenticating with `x-api-key: <that key>` — so the key the desktop
// holds is a TRENDLY session token, and the HeyGen key never leaves this
// process.
//
// ── What it charges ───────────────────────────────────────────────────────
// Nothing needs a path-to-operation map, which would rot: HeyGen's own pricing
// endpoint is keyed by "<METHOD> <path>", the exact shape we are proxying, so
// the op type is the request itself. TTSCostUSD already prices this way
// ("POST /v3/models/audio/tts").
//
// A call HeyGen will not price (every GET — searching sounds or voices is
// free) costs nothing and is forwarded. A call it prices is charged BEFORE it
// is forwarded and refunded if HeyGen then refuses it, because a generation
// that has run cannot be un-run and an estimate taken afterwards is an
// estimate of a bill already incurred.

// The three things here that reach outside this process, named once so a test
// can stand in for them. Production wiring is immediately below; nothing but a
// test ever reassigns these.
var (
	orgLookup  = orgForBrand
	hasTokens  = trendlymodels.HasTokens
	deduct     = trendlymodels.DeductTokens
	refundFn   = trendlymodels.RefundTokens
	priceCall  = defaultPrice
	readAPIKey = heygen.APIKey
)

// defaultPrice asks HeyGen what this exact call costs. The op type is the
// request's own "<METHOD> <path>", which is how HeyGen's pricing endpoint is
// keyed — so there is no map here to fall out of date.
func defaultPrice(c *gin.Context, opType string, payload any) (float64, error) {
	est, err := heygen.Estimate(c.Request.Context(), opType, payload)
	if err != nil {
		return 0, err
	}
	usd, ok := est.USD()
	if !ok {
		return 0, fmt.Errorf("estimate returned unit %q, which is not convertible", est.Unit)
	}
	return usd, nil
}

// GatewayPrefix is where the gateway is mounted, and it MUST stay under
// /api/v2.
//
// That is the only path API Gateway maps to this function ("ANY
// /api/v2/{proxy+}" in serverless.trendly.yml). A route registered outside it
// deploys green and then answers 403 "Missing Authentication Token" — API
// Gateway's reply for a path it has never heard of, indistinguishable from a
// broken credential, which is the wrong place to go looking.
const GatewayPrefix = "/api/v2/studio/heygen"

// heygenUpstream is the real HeyGen API. Overridable so a test can point it at
// a local server; never read from the request.
var heygenUpstream = "https://api.heygen.com"

// gatewayClient's timeout sits just UNDER API Gateway's own.
//
// REST API Gateway cuts an integration at 29 seconds, whatever the Lambda's
// timeout says. If HeyGen were still being waited on at that point this
// handler would be killed where it stands — after the wallet was charged and
// before anything could hand the tokens back. So we give up first, at 25s,
// which turns a hang into a refunded 502 instead of a silent charge for a
// result nobody ever saw.
//
// It follows that anything genuinely long-running has to be a job HeyGen
// accepts quickly and we poll, not a call we hold open. That is how its
// generation endpoints work; a future one that does not would need its own
// route off this function.
var gatewayClient = &http.Client{Timeout: 25 * time.Second}

// hopByHop headers must not be copied through a proxy (RFC 7230 §6.1).
var hopByHop = map[string]bool{
	"connection": true, "keep-alive": true, "proxy-authenticate": true,
	"proxy-authorization": true, "te": true, "trailer": true,
	"transfer-encoding": true, "upgrade": true,
}

// KeyAsBearer lets the CLI's `x-api-key` satisfy the normal session
// middleware.
//
// The CLI has one way to authenticate to a gateway and it is this header; our
// middleware has one way to read a session and it is Authorization: Bearer.
// Rather than teach either about the other, this translates at the door. It
// never overwrites a real Authorization header, so a caller that already has
// one is unaffected.
func KeyAsBearer() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetHeader("Authorization") == "" {
			if k := strings.TrimSpace(c.GetHeader("x-api-key")); k != "" {
				c.Request.Header.Set("Authorization", "Bearer "+k)
			}
		}
		c.Next()
	}
}

// HeyGenProxy forwards one HeyGen call for a brand, metered against its org.
func HeyGenProxy(c *gin.Context) {
	brandID := c.Param("brandId")
	path := c.Param("path")
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}

	key := readAPIKey()
	if key == "" {
		// Deployed without the key. Say so plainly rather than forwarding an
		// unauthenticated call and reporting HeyGen's 401 as if the user's
		// request were at fault.
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "HeyGen is not configured in this environment"})
		return
	}

	orgID, ok := orgLookup(brandID)
	if !ok {
		c.JSON(http.StatusForbidden, gin.H{"error": "that brand has no organization, so its spend cannot be metered"})
		return
	}

	// The pre-call gate. An org with no wallet yet is NOT blocked — same rule
	// as the AI meter, so shipping this cannot lock out an unmigrated org.
	if has, err := hasTokens(orgID); err == nil && !has {
		c.JSON(http.StatusPaymentRequired, gin.H{
			"error":  "This organization is out of tokens.",
			"reason": "tokens_exhausted",
		})
		return
	}

	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "could not read the request body"})
		return
	}

	charged := chargeFor(c, orgID, c.Request.Method, path, body)

	req, err := http.NewRequestWithContext(c.Request.Context(),
		c.Request.Method, heygenUpstream+path+rawQuery(c), bytes.NewReader(body))
	if err != nil {
		refund(orgID, charged)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not build the upstream request"})
		return
	}
	copyRequestHeaders(c, req)
	req.Header.Set("x-api-key", key)

	res, err := gatewayClient.Do(req)
	if err != nil {
		refund(orgID, charged)
		log.Printf("studio heygen gateway: %s %s failed: %v", c.Request.Method, path, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "HeyGen could not be reached"})
		return
	}
	defer res.Body.Close()

	// Anything HeyGen refused was not performed, so it must not be billed.
	if res.StatusCode >= 400 {
		refund(orgID, charged)
	}

	for k, vals := range res.Header {
		if hopByHop[strings.ToLower(k)] {
			continue
		}
		for _, v := range vals {
			c.Writer.Header().Add(k, v)
		}
	}
	c.Status(res.StatusCode)
	if _, err := io.Copy(c.Writer, res.Body); err != nil {
		log.Printf("studio heygen gateway: truncated response for %s %s: %v", c.Request.Method, path, err)
	}
}

// chargeFor prices the call the way HeyGen prices it and debits the wallet,
// returning what was taken so a failure can hand it back.
//
// Returns 0 whenever the call cannot be priced. That covers every read — the
// sound and voice searches the planner leans on are free — and it is also the
// safe direction for an endpoint HeyGen has not published a price for: a
// missed charge is a bug we can see in the log and fix, while a guessed one is
// a wrong number on a real bill.
func chargeFor(c *gin.Context, orgID, method, path string, body []byte) int64 {
	if len(body) == 0 {
		return 0
	}
	var payload any
	if err := json.Unmarshal(body, &payload); err != nil {
		return 0
	}

	opType := fmt.Sprintf("%s %s", method, path)
	usd, err := priceCall(c, opType, payload)
	if err != nil {
		log.Printf("studio heygen gateway: no price for %q (%v) — forwarding uncharged", opType, err)
		return 0
	}
	if usd <= 0 {
		return 0
	}

	tokens := trendlymodels.TokensForCost(usd)
	if tokens <= 0 {
		return 0
	}
	if _, err := deduct(orgID, tokens); err != nil {
		log.Printf("studio heygen gateway: could not charge org %s for %q: %v", orgID, opType, err)
		return 0
	}
	return tokens
}

func refund(orgID string, tokens int64) {
	if tokens <= 0 {
		return
	}
	if _, err := refundFn(orgID, tokens); err != nil {
		log.Printf("studio heygen gateway: could not refund %d tokens to org %s: %v", tokens, orgID, err)
	}
}

func orgForBrand(brandID string) (string, bool) {
	if brandID == "" {
		return "", false
	}
	var b trendlymodels.Brand
	if err := b.Get(brandID); err != nil {
		return "", false
	}
	if b.OrganizationID == nil || *b.OrganizationID == "" {
		return "", false
	}
	return *b.OrganizationID, true
}

func rawQuery(c *gin.Context) string {
	if q := c.Request.URL.RawQuery; q != "" {
		return "?" + q
	}
	return ""
}

// copyRequestHeaders forwards what the CLI sent, minus anything that would
// confuse the upstream or leak our own session.
//
// Authorization and x-api-key are dropped deliberately: the first carries the
// Trendly session this request was authenticated with, and the second is the
// same token under the name the CLI uses. Forwarding either would hand a
// Trendly credential to HeyGen.
func copyRequestHeaders(c *gin.Context, req *http.Request) {
	for k, vals := range c.Request.Header {
		lower := strings.ToLower(k)
		if hopByHop[lower] || lower == "authorization" || lower == "x-api-key" ||
			lower == "host" || lower == "content-length" {
			continue
		}
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
}
