package openrouter

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Pricing fills in what a completion cost when OpenRouter does not say.
//
// ⚠️ This is the token wallet's only source of truth for Anthropic models, and
// without it the product charges nothing for them.
//
// OpenRouter puts a real USD `cost` on the usage object for models it bills us
// for. It reports `cost: 0` and `is_byok: true` for a model served through our
// OWN provider key — which is how Anthropic is configured on this account, so
// every call to an `anthropic/*` model came back free. Measured on dev
// 2026-12-08: one design-authoring run of 17 completions and 272,765 tokens on
// anthropic/claude-opus-4.8 reported $0.0000, and since every meter in this
// codebase bails on `usage.Cost <= 0`, it deducted nothing from the wallet.
// The same call to openai/gpt-5.5 reported $0.00019. Nothing about the response
// looks wrong; the charge is simply absent.
//
// Token counts cannot stand in for money — the wallet is priced in USD across
// models that differ by 20x — so the cost is computed from OpenRouter's own
// published per-token prices, which it serves for every model including the
// BYOK ones. That is a list price rather than our invoice, and for a BYOK model
// our invoice comes from the provider directly; charging the user the list
// price of the model they used is the intended behaviour of the wallet, and it
// is what every non-BYOK model already does.
//
// It fails OPEN in both directions: a price list that cannot be fetched or a
// model that is not in it leaves the cost at whatever OpenRouter said, which is
// exactly today's behaviour. A `:free` model prices at zero and stays free.

// priceList is the cached answer from /models. Prices are USD per token.
type priceList struct {
	prompt     map[string]float64
	completion map[string]float64
	fetchedAt  time.Time
}

var (
	pricesMu sync.Mutex
	prices   *priceList
	// nextFetch is when a failed fetch may be retried. Without it a /models
	// outage makes EVERY completion pay the fetch timeout, serialized behind
	// pricesMu — twenty chat completions during an outage would add a minute
	// of latency between them, to learn the same thing twenty times.
	nextFetch time.Time
	// failCooldown is how long a failure is believed. Short enough that a
	// blip costs one window of charges, long enough that an outage costs one
	// fetch per window rather than one per call.
	failCooldown = 2 * time.Minute
	// Long enough that a warm container asks once a shift, short enough that a
	// price change reaches us the same day. Nothing depends on it being fresh:
	// a stale price is a slightly wrong charge, a missing one is no charge.
	priceTTL = 6 * time.Hour
	// Bounded hard. This runs inline on the path that just finished a
	// completion the user is waiting for, so it may never be the reason a
	// response is slow. Failing costs the charge, not the answer.
	priceFetchTimeout = 3 * time.Second
)

// costOf returns what this completion cost, in USD.
//
// It prefers what OpenRouter charged us. It falls back to the model's published
// price only when OpenRouter reported nothing — never to override a real figure.
func costOf(u *Usage, models ...string) float64 {
	if u == nil {
		return 0
	}
	if u.Cost > 0 {
		return u.Cost
	}
	if u.PromptTokens == 0 && u.CompletionTokens == 0 {
		return 0
	}
	p := loadPrices()
	if p == nil {
		return 0
	}
	// ⚠️ Every id the call could be known by, in order of confidence.
	// OpenRouter resolves aliases, so the response may name a variant that is
	// not itself listed in /models — and a priced request id is a better
	// answer than no charge at all.
	for _, model := range models {
		if model == "" {
			continue
		}
		pp, okP := p.prompt[model]
		cp, okC := p.completion[model]
		if !okP && !okC {
			continue
		}
		return float64(u.PromptTokens)*pp + float64(u.CompletionTokens)*cp
	}
	return 0
}

// loadPrices returns the cached price list, fetching it if it is missing or
// stale. A failed fetch returns whatever is cached, including nil.
func loadPrices() *priceList {
	pricesMu.Lock()
	defer pricesMu.Unlock()
	if prices != nil && time.Since(prices.fetchedAt) < priceTTL {
		return prices
	}
	// A recent failure is believed rather than re-tested. Stale prices beat
	// nothing: a six-hour-old price is right to the cent far more often than
	// zero is, and the alternative is paying the timeout on every call.
	if time.Now().Before(nextFetch) {
		return prices
	}
	fresh, err := fetchPrices()
	if err != nil {
		nextFetch = time.Now().Add(failCooldown)
		// Worth a line: it means AI calls whose cost the API does not report
		// go unbilled until it recovers.
		log.Printf("openrouter pricing: could not fetch the model price list (%v); "+
			"retrying in %s, and until then calls whose cost the API does not "+
			"report will not be charged", err, failCooldown)
		return prices
	}
	prices = fresh
	nextFetch = time.Time{}
	return prices
}

// fetchPrices is a var so a test can make it fail without a network. The real
// implementation is fetchPricesFromAPI.
var fetchPrices = fetchPricesFromAPI

func fetchPricesFromAPI() (*priceList, error) {
	ctx, cancel := context.WithTimeout(context.Background(), priceFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/models", nil)
	if err != nil {
		return nil, err
	}
	// No Authorization header: /models is public, and this must keep working
	// for a caller that has no key in hand.
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &APIError{Status: resp.StatusCode, Body: "GET /models"}
	}
	var body struct {
		Data []struct {
			ID      string `json:"id"`
			Pricing struct {
				// ⚠️ Strings in the API, not numbers, and small enough to be
				// written in scientific notation ("0.000005"). Decoding them
				// as float64 works only because ParseFloat accepts both.
				Prompt     string `json:"prompt"`
				Completion string `json:"completion"`
			} `json:"pricing"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, err
	}
	out := &priceList{
		prompt:     make(map[string]float64, len(body.Data)),
		completion: make(map[string]float64, len(body.Data)),
		fetchedAt:  time.Now(),
	}
	for _, m := range body.Data {
		if m.ID == "" {
			continue
		}
		if v, err := strconv.ParseFloat(m.Pricing.Prompt, 64); err == nil {
			out.prompt[m.ID] = v
		}
		if v, err := strconv.ParseFloat(m.Pricing.Completion, 64); err == nil {
			out.completion[m.ID] = v
		}
	}
	if len(out.prompt) == 0 {
		return nil, &APIError{Status: resp.StatusCode, Body: "GET /models returned no priced models"}
	}
	return out, nil
}

// priceUsage fills a response's cost in place, so that every one of the twenty
// call sites that reads usage.Cost sees a charge without knowing any of this.
func priceUsage(u *Usage, models ...string) {
	if u == nil || u.Cost > 0 {
		return
	}
	if c := costOf(u, models...); c > 0 {
		u.Cost = c
	}
}
