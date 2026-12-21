package studio

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// A gateway is only worth having if it does three things the plain key would
// not: keeps our credential off the wire, refuses an org that cannot pay, and
// charges what HeyGen charges. Each is tested against a real upstream server.

type capture struct {
	method, path, query, apiKey, auth string
	body                              string
}

// upstream stands in for api.heygen.com and records exactly what arrived.
func upstream(t *testing.T, status int, reply string) (*capture, func()) {
	t.Helper()
	got := &capture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.method, got.path, got.query = r.Method, r.URL.Path, r.URL.RawQuery
		got.apiKey, got.auth, got.body = r.Header.Get("x-api-key"), r.Header.Get("Authorization"), string(b)
		w.Header().Set("X-Upstream", "yes")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	}))
	old := heygenUpstream
	heygenUpstream = srv.URL
	return got, func() { heygenUpstream = old; srv.Close() }
}

// withStubs points every outside-this-process seam at something a test owns.
func withStubs(t *testing.T) (deducted, refunded *int64) {
	t.Helper()
	var d, r int64
	oOrg, oHas, oDed, oRef, oPrice, oKey := orgLookup, hasTokens, deduct, refundFn, priceCall, readAPIKey
	orgLookup = func(string) (string, bool) { return "org1", true }
	hasTokens = func(string) (bool, error) { return true, nil }
	deduct = func(_ string, n int64) (int64, error) { d += n; return 0, nil }
	refundFn = func(_ string, n int64) (int64, error) { r += n; return 0, nil }
	priceCall = func(*gin.Context, string, any) (float64, error) { return 0, errors.New("not priced") }
	readAPIKey = func() string { return "REAL-HEYGEN-KEY" }
	t.Cleanup(func() {
		orgLookup, hasTokens, deduct, refundFn, priceCall, readAPIKey = oOrg, oHas, oDed, oRef, oPrice, oKey
	})
	return &d, &r
}

func call(method, url string, body string, hdr map[string]string) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Any("/studio/heygen/:brandId/*path", HeyGenProxy)
	req := httptest.NewRequest(method, url, bytes.NewReader([]byte(body)))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestTheTrendlyTokenIsNeverForwardedToHeyGen(t *testing.T) {
	// The whole point: the CLI authenticates to us with a Trendly session
	// token in x-api-key. If that header were copied through, we would be
	// handing a Trendly credential to a third party — and HeyGen would reject
	// the call anyway, making the leak look like a bug in the CLI.
	got, done := upstream(t, 200, `{"data":[]}`)
	defer done()
	withStubs(t)

	w := call("GET", "/studio/heygen/b1/v3/audio/sounds?query=calm&limit=5", "",
		map[string]string{"x-api-key": "TRENDLY-SESSION-TOKEN", "Authorization": "Bearer TRENDLY-SESSION-TOKEN"})

	if w.Code != 200 {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if got.apiKey != "REAL-HEYGEN-KEY" {
		t.Errorf("upstream x-api-key = %q, want the real HeyGen key", got.apiKey)
	}
	if got.auth != "" {
		t.Errorf("Authorization leaked to HeyGen: %q", got.auth)
	}
	if got.path != "/v3/audio/sounds" {
		t.Errorf("path = %q, want /v3/audio/sounds", got.path)
	}
	if got.query != "query=calm&limit=5" {
		t.Errorf("query = %q, want it preserved", got.query)
	}
}

func TestAnOrgOutOfTokensIsRefusedBeforeHeyGenIsCalled(t *testing.T) {
	// A 402 after the generation has run is a bill with an apology attached.
	got, done := upstream(t, 200, `{}`)
	defer done()
	withStubs(t)
	hasTokens = func(string) (bool, error) { return false, nil }

	w := call("POST", "/studio/heygen/b1/v3/video/generate", `{"x":1}`, nil)

	if w.Code != http.StatusPaymentRequired {
		t.Fatalf("status = %d, want 402", w.Code)
	}
	if got.method != "" {
		t.Error("HeyGen was called for an org that cannot pay")
	}
}

func TestAnOrgWithNoWalletIsNotBlocked(t *testing.T) {
	// Same rule as the AI meter: shipping this must not lock out an org whose
	// wallet has not been provisioned yet.
	_, done := upstream(t, 200, `{}`)
	defer done()
	withStubs(t)
	hasTokens = func(string) (bool, error) { return false, errors.New("no wallet") }

	if w := call("GET", "/studio/heygen/b1/v3/voices", "", nil); w.Code != 200 {
		t.Fatalf("status = %d, want the call to go through", w.Code)
	}
}

func TestAFreeSearchIsNotCharged(t *testing.T) {
	// Sound and voice search is the planner's default path and costs nothing.
	// Charging for it would meter the one thing we told the model to prefer.
	_, done := upstream(t, 200, `{"data":[]}`)
	defer done()
	d, _ := withStubs(t)

	call("GET", "/studio/heygen/b1/v3/audio/sounds?query=calm", "", nil)

	if *d != 0 {
		t.Errorf("charged %d tokens for a search", *d)
	}
}

func TestAPricedCallIsChargedBeforeItRuns(t *testing.T) {
	_, done := upstream(t, 200, `{"ok":true}`)
	defer done()
	d, r := withStubs(t)
	priceCall = func(*gin.Context, string, any) (float64, error) { return 1.0, nil }

	call("POST", "/studio/heygen/b1/v3/video/generate", `{"prompt":"a dog"}`, nil)

	if *d == 0 {
		t.Fatal("a priced generation was not charged")
	}
	if *r != 0 {
		t.Errorf("refunded %d tokens on a successful call", *r)
	}
}

func TestACallHeyGenRefusesIsRefunded(t *testing.T) {
	// Charging up-front is right — a generation cannot be un-run — but it
	// means a rejection must hand the tokens back, or a bad prompt costs the
	// user real money for nothing.
	_, done := upstream(t, 400, `{"error":"bad prompt"}`)
	defer done()
	d, r := withStubs(t)
	priceCall = func(*gin.Context, string, any) (float64, error) { return 1.0, nil }

	w := call("POST", "/studio/heygen/b1/v3/video/generate", `{"prompt":""}`, nil)

	if w.Code != 400 {
		t.Fatalf("status = %d, want HeyGen's own 400 passed through", w.Code)
	}
	if *d == 0 || *r != *d {
		t.Errorf("charged %d, refunded %d — want them equal", *d, *r)
	}
}

func TestAnUnpriceableCallIsForwardedRatherThanGuessed(t *testing.T) {
	// A missed charge is visible in the log and fixable; a guessed one is a
	// wrong number on somebody's bill.
	got, done := upstream(t, 200, `{}`)
	defer done()
	d, _ := withStubs(t) // priceCall errors by default

	call("POST", "/studio/heygen/b1/v3/something/new", `{"a":1}`, nil)

	if got.method != "POST" {
		t.Error("the call was not forwarded")
	}
	if *d != 0 {
		t.Errorf("charged %d tokens with no price", *d)
	}
}

func TestAMissingHeyGenKeyIsReportedAsOurs(t *testing.T) {
	// Forwarding an unauthenticated call would surface HeyGen's 401 as though
	// the user's request were at fault.
	got, done := upstream(t, 200, `{}`)
	defer done()
	withStubs(t)
	readAPIKey = func() string { return "" }

	w := call("GET", "/studio/heygen/b1/v3/voices", "", nil)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", w.Code)
	}
	if got.method != "" {
		t.Error("called HeyGen with no key")
	}
}

func TestABrandWithNoOrgCannotSpend(t *testing.T) {
	got, done := upstream(t, 200, `{}`)
	defer done()
	withStubs(t)
	orgLookup = func(string) (string, bool) { return "", false }

	w := call("POST", "/studio/heygen/b1/v3/video/generate", `{"a":1}`, nil)

	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", w.Code)
	}
	if got.method != "" {
		t.Error("spent on a brand whose org is unknown, so nothing could be metered")
	}
}

func TestKeyAsBearerTranslatesForTheSessionMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(KeyAsBearer())
	var seen string
	r.GET("/x", func(c *gin.Context) { seen = c.GetHeader("Authorization"); c.Status(200) })

	req := httptest.NewRequest("GET", "/x", nil)
	req.Header.Set("x-api-key", "tok")
	r.ServeHTTP(httptest.NewRecorder(), req)

	if seen != "Bearer tok" {
		t.Errorf("Authorization = %q, want the key translated", seen)
	}
}

func TestKeyAsBearerDoesNotOverwriteARealAuthorization(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(KeyAsBearer())
	var seen string
	r.GET("/x", func(c *gin.Context) { seen = c.GetHeader("Authorization"); c.Status(200) })

	req := httptest.NewRequest("GET", "/x", nil)
	req.Header.Set("x-api-key", "tok")
	req.Header.Set("Authorization", "Bearer real")
	r.ServeHTTP(httptest.NewRecorder(), req)

	if seen != "Bearer real" {
		t.Errorf("Authorization = %q, want the caller's own left alone", seen)
	}
}

func TestTheURLTheRealCLIProducesIsRouted(t *testing.T) {
	// Not a hypothetical path. This is the request captured from the actual
	// Hyperframes CLI, run with the environment the desktop builds:
	//
	//   HEYGEN_API_BASE=.../studio/heygen/brand-abc
	//   HEYGEN_API_KEY=<a Trendly session token>
	//   $ hyperframes media-use resolve --type bgm --intent "calm piano"
	//
	// Pinned here because the two ends are in different repositories and
	// nothing else would notice them drifting apart: change the route and
	// media stops working, with the CLI reporting only that no provider
	// could resolve the request.
	got, done := upstream(t, 200, `{"data":[]}`)
	defer done()
	withStubs(t)

	w := call("GET",
		"/studio/heygen/brand-abc/v3/audio/sounds?query=calm+piano&type=music&limit=5", "",
		map[string]string{"x-api-key": "eyJ-TRENDLY-SESSION-TOKEN"})

	if w.Code != 200 {
		t.Fatalf("status = %d — the route did not match the CLI's URL", w.Code)
	}
	if got.path != "/v3/audio/sounds" {
		t.Errorf("upstream path = %q, want the brand prefix stripped", got.path)
	}
	if got.query != "query=calm+piano&type=music&limit=5" {
		t.Errorf("query = %q, want it carried through intact", got.query)
	}
	if got.apiKey != "REAL-HEYGEN-KEY" {
		t.Errorf("upstream key = %q — the Trendly token reached HeyGen", got.apiKey)
	}
}

func TestTheGatewayIsMountedWhereAPIGatewayCanReachIt(t *testing.T) {
	// The first deploy of this route failed exactly here. It was registered
	// at /studio/heygen, the function is mapped as "ANY /api/v2/{proxy+}",
	// and the result was not a 404: API Gateway answered 403 "Missing
	// Authentication Token" — the same reply a bogus credential gets, and the
	// same reply a path that was never deployed gets, so the live check read
	// as an auth problem rather than a routing one.
	//
	// Cheap to assert, and it fails at the one moment someone moves the
	// prefix without touching serverless.trendly.yml.
	if !strings.HasPrefix(GatewayPrefix, "/api/v2/") {
		t.Fatalf("GatewayPrefix = %q — API Gateway only forwards /api/v2/* to this function", GatewayPrefix)
	}
}
