package openrouter

import (
	"errors"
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
	priceUsage("anthropic/claude-opus-4.8", u)
	want := 200000*0.000005 + 20000*0.000025 // $1.50
	if u.Cost != want {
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
	priceUsage("anthropic/claude-opus-4.8", u)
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
	priceUsage("anthropic/claude-opus-4.8", u)
	if u.Cost != 0 {
		t.Fatalf("a cost was invented with no price list: %v", u.Cost)
	}

	withPrices(t, list())
	v := &Usage{PromptTokens: 1000, CompletionTokens: 100}
	priceUsage("some/model-we-have-never-seen", v)
	if v.Cost != 0 {
		t.Fatalf("a cost was invented for an unknown model: %v", v.Cost)
	}

	// A genuinely free model prices at zero and must stay free rather than
	// falling through to some default.
	w := &Usage{PromptTokens: 1000, CompletionTokens: 100}
	priceUsage("x/free", w)
	if w.Cost != 0 {
		t.Fatalf("a free model was charged: %v", w.Cost)
	}

	// No usage at all, and usage with no tokens, are both silent.
	priceUsage("anthropic/claude-opus-4.8", nil)
	z := &Usage{}
	priceUsage("anthropic/claude-opus-4.8", z)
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
