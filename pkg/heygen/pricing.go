package heygen

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"
)

// ── What HeyGen charges, and why this asks rather than assumes ──────────────
//
// HeyGen does NOT publish a per-call price for TTS. The reference says only
// that the cost "depends on the model and the length of the text"; the table
// of actual figures lives behind a sign-in on platform.heygen.com. So unlike
// pkg/elevenlabs/pricing.go — whose numbers were measured once against the
// live API and written down — there is no constant here worth trusting.
//
// There is something better: POST /v3/pricing/estimate takes the exact request
// you are about to make and returns what it will cost, for YOUR account, and
// charges nothing to ask. A number from the vendor beats a number we measured
// in October and a guess beats neither, so metering asks.
//
// The fallback below exists only for when asking fails.
const (
	// USDPerAPICredit — "One credit is $1" (pricing-estimate reference).
	USDPerAPICredit = 1.0

	// FallbackTTSUSDPerRune prices speech ONLY when the estimate call fails.
	//
	// ⚠️ This is NOT a HeyGen figure. It is ElevenLabs' own TTS rate
	// (1 credit per character at $0.00022), used as a stand-in because the two
	// are the same kind of product at a similar scale. It is a guess about a
	// different vendor and is expected to be wrong.
	//
	// It errs HIGH deliberately, on the house rule that an over-charge is a
	// product decision we can refund and an under-charge is revenue that never
	// existed. Every use of it is logged, so the logs say how often we are
	// pricing blind.
	FallbackTTSUSDPerRune = 0.00022

	// estimateTimeout bounds what pricing may add to a request. See Estimate.
	estimateTimeout = 3 * time.Second
)

// CostEstimate is what the estimate endpoint answers.
type CostEstimate struct {
	Cost float64
	// Unit is "api_credit" ($1 each), "usd" (Enterprise) or "plan_credit".
	Unit string
}

// USD converts an estimate to dollars.
//
// An unrecognised unit returns ok=false rather than a number: metering a
// plan_credit as if it were a dollar would be wrong by whatever that plan
// charges, and silently. The caller falls back instead.
func (e CostEstimate) USD() (float64, bool) {
	switch e.Unit {
	case "usd":
		return e.Cost, true
	case "api_credit":
		return e.Cost * USDPerAPICredit, true
	default:
		return 0, false
	}
}

type estimateResponse struct {
	Data struct {
		EstimatedCost float64 `json:"estimated_cost"`
		CostUnit      string  `json:"cost_unit"`
	} `json:"data"`
}

// Estimate asks what an operation will cost before it is run.
//
// opType is the operation as the endpoint names it, e.g.
// "POST /v3/models/audio/tts". Enterprise accounts may answer 422
// not_estimable, which is an ordinary error here, not a failure.
func Estimate(ctx context.Context, opType string, body any) (*CostEstimate, error) {
	key := APIKey()
	if key == "" {
		return nil, fmt.Errorf("HEYGEN_API_KEY is not set")
	}
	payload, err := json.Marshal(map[string]any{"type": opType, "body": body})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v3/pricing/estimate", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-api-key", key)
	req.Header.Set("Content-Type", "application/json")

	// Its own short deadline. This call runs AFTER the audio is generated and
	// downloaded, on the path of a request that has already succeeded — so a
	// degraded pricing endpoint must cost the user a moment, not the twenty
	// seconds the shared client would allow before falling back anyway.
	ctxTimeout, cancel := context.WithTimeout(ctx, estimateTimeout)
	defer cancel()
	resp, err := httpClient.Do(req.WithContext(ctxTimeout))
	if err != nil {
		return nil, fmt.Errorf("heygen estimate: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("heygen estimate: status %d: %s", resp.StatusCode, truncate(string(raw), 200))
	}
	var parsed estimateResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("heygen estimate: could not read response: %w", err)
	}
	return &CostEstimate{Cost: parsed.Data.EstimatedCost, Unit: parsed.Data.CostUnit}, nil
}

// TTSCostUSD prices one voiceover, asking HeyGen first.
//
// Never returns an error: metering must not be able to fail a request the user
// has already been served. When the estimate cannot be had, it falls back and
// logs that it did.
func TTSCostUSD(ctx context.Context, req TTSRequest) float64 {
	model := req.ModelID
	if model == "" {
		model = TTSVoice1
	}
	est, err := Estimate(ctx, "POST /v3/models/audio/tts", map[string]any{
		"text":     req.Text,
		"voice_id": req.VoiceID,
		"model":    model,
	})
	if err == nil {
		if usd, ok := est.USD(); ok {
			return usd
		}
		log.Printf("heygen pricing: estimate returned unit %q, which is not convertible — falling back", est.Unit)
	} else {
		log.Printf("heygen pricing: could not estimate TTS cost (%v) — falling back", err)
	}
	// Counted in runes, for the same reason the request is validated in runes:
	// a Devanagari character is several bytes and billing by byte would
	// over-charge non-Latin scripts threefold.
	return FallbackTTSUSDPerRune * float64(len([]rune(req.Text)))
}
