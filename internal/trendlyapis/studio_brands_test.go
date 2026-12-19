package trendlyapis

import (
	"os"
	"strings"
	"testing"
)

// The uid comes from the middleware's own accessor, never a raw key.
//
// This handler read c.GetString("userId"). Nothing in this repo sets
// "userId" — the middleware stores the uid under "firebaseUID" — so the read
// returned "" for every caller and the endpoint answered 401 to a valid
// token. The desktop app showed "No brand" for an account that has brands.
//
// It survived review because the only check anyone ran was "no token → 401",
// and this bug produces exactly that.
func TestBrandsHandlerTakesTheUidFromTheMiddleware(t *testing.T) {
	src, err := os.ReadFile("studio_brands.go")
	if err != nil {
		t.Fatalf("reading the handler: %v", err)
	}
	if strings.Contains(string(src), `c.GetString("userId")`) {
		t.Error(`reads "userId", a key nothing sets; use middlewares.GetUserId(c)`)
	}
	if !strings.Contains(string(src), "middlewares.GetUserId(c)") {
		t.Error("should take the uid from middlewares.GetUserId")
	}
}
