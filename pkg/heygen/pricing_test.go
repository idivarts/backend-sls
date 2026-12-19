package heygen

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCostEstimateUnits(t *testing.T) {
	if usd, ok := (CostEstimate{Cost: 12, Unit: "usd"}).USD(); !ok || usd != 12 {
		t.Errorf("usd = %v/%v, want 12/true", usd, ok)
	}
	// "One credit is $1", per the pricing-estimate reference.
	if usd, ok := (CostEstimate{Cost: 0.25, Unit: "api_credit"}).USD(); !ok || usd != 0.25 {
		t.Errorf("api_credit = %v/%v, want 0.25/true", usd, ok)
	}
	// plan_credit is a plan's own unit and we do not know its rate. Treating
	// it as a dollar would mis-bill by whatever that plan charges, silently —
	// so it is refused and the caller falls back instead.
	if _, ok := (CostEstimate{Cost: 5, Unit: "plan_credit"}).USD(); ok {
		t.Error("plan_credit was converted; its rate is unknown to us")
	}
	if _, ok := (CostEstimate{Cost: 5, Unit: ""}).USD(); ok {
		t.Error("a missing unit was converted")
	}
}

func estimateServer(t *testing.T, status int, body string) *map[string]any {
	t.Helper()
	var sent map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v3/pricing/estimate" {
			t.Errorf("asked %s, want /v3/pricing/estimate", r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &sent)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	oldBase := baseURL
	baseURL = srv.URL
	t.Cleanup(func() { baseURL = oldBase })
	t.Setenv("HEYGEN_API_KEY", "test-key")
	return &sent
}

// The estimate is the real price, from the vendor, for this account — which is
// the whole reason this package has no measured TTS constant.
func TestTTSCostUsesTheLiveEstimate(t *testing.T) {
	sent := estimateServer(t, 200, `{"data":{"estimated_cost":0.042,"cost_unit":"api_credit"}}`)

	got := TTSCostUSD(context.Background(), TTSRequest{Text: "hello", VoiceID: "v", ModelID: TTSTurbo})
	if got != 0.042 {
		t.Errorf("cost = %v, want the estimate 0.042", got)
	}
	// It must price the request actually being made, not a generic one.
	body, _ := (*sent)["body"].(map[string]any)
	if (*sent)["type"] != "POST /v3/models/audio/tts" {
		t.Errorf("type = %v", (*sent)["type"])
	}
	if body["model"] != TTSTurbo || body["voice_id"] != "v" {
		t.Errorf("estimated a different request: %v", body)
	}
}

// Metering must never be able to fail a request the user has already been
// served, so an unreachable or unhappy estimate endpoint falls back silently
// to the caller and loudly to the logs.
func TestTTSCostFallsBackWhenEstimateFails(t *testing.T) {
	estimateServer(t, 500, `{"error":{"code":"server_error"}}`)

	text := "hello there"
	got := TTSCostUSD(context.Background(), TTSRequest{Text: text, VoiceID: "v"})
	want := FallbackTTSUSDPerRune * float64(len([]rune(text)))
	if got != want {
		t.Errorf("cost = %v, want the fallback %v", got, want)
	}
	if got <= 0 {
		t.Error("the fallback must not be zero — a free voiceover is an under-charge, not a safe default")
	}
}

// A unit we cannot convert is the same situation as a failed call: fall back
// rather than invent a conversion.
func TestTTSCostFallsBackOnAnUnknownUnit(t *testing.T) {
	estimateServer(t, 200, `{"data":{"estimated_cost":99,"cost_unit":"plan_credit"}}`)

	got := TTSCostUSD(context.Background(), TTSRequest{Text: "hi", VoiceID: "v"})
	if got == 99 {
		t.Fatal("a plan_credit figure was billed as 99 dollars")
	}
	if want := FallbackTTSUSDPerRune * 2; got != want {
		t.Errorf("cost = %v, want the fallback %v", got, want)
	}
}

// Runes again: the fallback prices a Devanagari line by its characters, not
// its bytes, or non-Latin scripts are over-charged threefold.
func TestFallbackPricesRunesNotBytes(t *testing.T) {
	estimateServer(t, 500, `{}`)
	ctx := context.Background()

	latin := TTSCostUSD(ctx, TTSRequest{Text: "abcde", VoiceID: "v"})
	hindi := TTSCostUSD(ctx, TTSRequest{Text: "नमस्ते", VoiceID: "v"})
	if hindi > latin*2 {
		t.Errorf("a 6-rune Devanagari line cost %v against %v for 5 Latin — billed by byte", hindi, latin)
	}
}

func TestEstimateSurfacesNotEstimable(t *testing.T) {
	estimateServer(t, 422, `{"error":{"code":"not_estimable"}}`)
	if _, err := Estimate(context.Background(), "POST /v3/videos", map[string]any{}); err == nil {
		t.Fatal("a 422 not_estimable must be returned as an error for the caller to fall back on")
	}
}
