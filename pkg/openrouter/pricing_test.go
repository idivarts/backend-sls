package openrouter

import (
	"errors"
	"math"
	"testing"
	"time"
)

var errFetchFailed = errors.New("no network in a unit test")

// Prices are injected rather than fetched: these are about the rule, not the
// network. withPrices installs a list and restores whatever was cached.
func withPrices(t *testing.T, p *priceList) {
	t.Helper()
	pricesMu.Lock()
	old := prices
	prices = p
	pricesMu.Unlock()
	t.Cleanup(func() {
		pricesMu.Lock()
		prices = old
		pricesMu.Unlock()
	})
}

func list() *priceList {
	return &priceList{
		prompt:     map[string]float64{"anthropic/claude-opus-4.8": 0.000005, "x/free": 0},
		completion: map[string]float64{"anthropic/claude-opus-4.8": 0.000025, "x/free": 0},
		fetchedAt:  time.Now(),
	}
}

// The dev failure: an Anthropic model served through our own provider key
// reports cost 0 with real token counts, and every meter bails on cost <= 0.
func TestAModelThatReportsNoCostIsStillCharged(t *testing.T) {
	withPrices(t, list())
	u := &Usage{PromptTokens: 200000, CompletionTokens: 20000, TotalTokens: 220000}
	priceUsage(u, "anthropic/claude-opus-4.8")
	want := 200000*0.000005 + 20000*0.000025 // $1.50
	if math.Abs(u.Cost-want) > 1e-9 {
		t.Fatalf("cost = %v, want %v", u.Cost, want)
	}
	if u.Cost <= 0 {
		t.Fatal("a 220k-token call on a frontier model must not meter as free")
	}
}

// A real figure from OpenRouter is the invoice. A list price must never
// overwrite it, in either direction.
func TestAReportedCostIsNeverOverwritten(t *testing.T) {
	withPrices(t, list())
	u := &Usage{PromptTokens: 200000, CompletionTokens: 20000, Cost: 0.00019}
	priceUsage(u, "anthropic/claude-opus-4.8")
	if u.Cost != 0.00019 {
		t.Fatalf("a reported cost was overwritten: %v", u.Cost)
	}
}

// Fail open, both ways. No price list and an unknown model both leave the cost
// exactly where it was — which is the behaviour that shipped before this, so a
// broken price list can only ever under-charge, never block a call or invent a
// number.
func TestNoPriceMeansNoCharge(t *testing.T) {
	withPrices(t, nil)
	// …and no way to get one, or the real /models answers and prices it.
	real := fetchPrices
	fetchPrices = func() (*priceList, error) { return nil, errFetchFailed }
	t.Cleanup(func() { fetchPrices = real })
	u := &Usage{PromptTokens: 1000, CompletionTokens: 100}
	priceUsage(u, "anthropic/claude-opus-4.8")
	if u.Cost != 0 {
		t.Fatalf("a cost was invented with no price list: %v", u.Cost)
	}

	withPrices(t, list())
	v := &Usage{PromptTokens: 1000, CompletionTokens: 100}
	priceUsage(v, "some/model-we-have-never-seen")
	if v.Cost != 0 {
		t.Fatalf("a cost was invented for an unknown model: %v", v.Cost)
	}

	// A genuinely free model prices at zero and must stay free rather than
	// falling through to some default.
	w := &Usage{PromptTokens: 1000, CompletionTokens: 100}
	priceUsage(w, "x/free")
	if w.Cost != 0 {
		t.Fatalf("a free model was charged: %v", w.Cost)
	}

	// No usage at all, and usage with no tokens, are both silent.
	priceUsage(nil, "anthropic/claude-opus-4.8")
	z := &Usage{}
	priceUsage(z, "anthropic/claude-opus-4.8")
	if z.Cost != 0 {
		t.Fatalf("a call with no tokens was charged: %v", z.Cost)
	}
}

// A stale list is kept and reused when the fetch fails, because a six-hour-old
// price is right far more often than zero is.
func TestAStaleListIsBetterThanNothing(t *testing.T) {
	old := list()
	old.fetchedAt = time.Now().Add(-24 * time.Hour)
	withPrices(t, old)

	// Make the fetch fail, then ask.
	real := fetchPrices
	fetchPrices = func() (*priceList, error) { return nil, errFetchFailed }
	t.Cleanup(func() { fetchPrices = real })

	got := loadPrices()
	if got == nil {
		t.Fatal("a failed fetch threw away the cached prices")
	}
	if got.prompt["anthropic/claude-opus-4.8"] != 0.000005 {
		t.Fatalf("the cached price was lost: %#v", got.prompt)
	}
}

// A failing /models must cost ONE fetch per cooldown window, not one per
// completion. loadPrices holds pricesMu across the fetch, so without the
// cooldown every call during an outage pays the 3s timeout, serialized behind
// every other call — twenty chat completions would add a minute between them
// to learn the same thing twenty times.
func TestAFailingPriceListIsNotRefetchedPerCall(t *testing.T) {
	withPrices(t, nil)
	pricesMu.Lock()
	oldNext := nextFetch
	nextFetch = time.Time{}
	pricesMu.Unlock()
	t.Cleanup(func() {
		pricesMu.Lock()
		nextFetch = oldNext
		pricesMu.Unlock()
	})

	calls := 0
	real := fetchPrices
	fetchPrices = func() (*priceList, error) { calls++; return nil, errFetchFailed }
	t.Cleanup(func() { fetchPrices = real })

	for i := 0; i < 5; i++ {
		loadPrices()
	}
	if calls != 1 {
		t.Fatalf("a failing fetch was retried %d times for 5 calls; the cooldown is not holding", calls)
	}
}

// The request's own id is used when the resolved one is not priced, so an
// alias OpenRouter resolves to an unlisted variant still charges.
func TestTheRequestedModelIsATheFallback(t *testing.T) {
	withPrices(t, list())
	u := &Usage{PromptTokens: 1000, CompletionTokens: 100}
	priceUsage(u, "anthropic/claude-opus-4.8:some-unlisted-variant", "anthropic/claude-opus-4.8")
	want := 1000*0.000005 + 100*0.000025
	if math.Abs(u.Cost-want) > 1e-12 {
		t.Fatalf("cost = %v, want %v — the requested id did not price the call", u.Cost, want)
	}
}
