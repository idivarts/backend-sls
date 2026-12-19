package media

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func ctxWith(t *testing.T, brandID, uid string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	if brandID != "" {
		c.Params = gin.Params{{Key: "brandId", Value: brandID}}
	}
	if uid != "" {
		c.Set("firebaseUID", uid)
	}
	return c, rec
}

// The uid key is "firebaseUID". Reading the wrong key would make managerID
// empty for every caller — which, before the early return below, would have
// meant the guard refused everyone, and after a careless "fall open" fix would
// have meant it let everyone through. Both have shipped in this codebase
// before, so the key is asserted rather than assumed.
func TestGuardRefusesWhenTheSessionHasNoUID(t *testing.T) {
	c, rec := ctxWith(t, "brand-1", "")
	if _, ok := guardBrand(c); ok {
		t.Fatal("a request with no uid in context was allowed through")
	}
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}

func TestGuardRefusesWhenThereIsNoBrandInThePath(t *testing.T) {
	c, rec := ctxWith(t, "", "manager-1")
	if _, ok := guardBrand(c); ok {
		t.Fatal("a request with no brandId was allowed through")
	}
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}

// Language is recorded only when the provider honoured it.
func TestLanguageIsRecordedOnlyWhenApplied(t *testing.T) {
	cases := []struct {
		name      string
		requested string
		applied   bool
		want      string
		why       string
	}{
		{"elevenlabs honours it", "hi", true, "hi",
			"the existing path must keep recording what it was given"},
		{"heygen drops it", "hi", false, "",
			"HeyGen documents no language parameter; filing 'hi' would label English audio as Hindi"},
		{"nothing requested", "", false, "", "nothing to record"},
		{"nothing requested, provider capable", "", true, "", "nothing to record"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := recordedLanguage(tc.requested, tc.applied); got != tc.want {
				t.Errorf("recordedLanguage(%q, %v) = %q, want %q — %s",
					tc.requested, tc.applied, got, tc.want, tc.why)
			}
		})
	}
}
