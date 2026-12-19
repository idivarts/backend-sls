// Package heygen is a thin server-side client for the parts of HeyGen's API
// the backend itself has to read. The API key comes from HEYGEN_API_KEY and
// never leaves the backend.
//
// VIDEO generation (talking photos, lipsync, images) is NOT here: it runs in
// the render worker through Hyperframes' own `media-use`, which keeps the job
// ledger and enforces the project's credit limit.
//
// SPEECH generation IS here, as of Dec 2026 (tts.go), and so is catalogue
// search for music and sound effects (sounds.go). Both are here rather than in
// the render worker for the same reason: they answer a request the app makes
// directly, metered on the org wallet, where the worker's path is metered on a
// per-design credit ceiling instead. Keeping them apart is deliberate — the
// two meters draw on the SAME HeyGen workspace credits and cannot see each
// other, so putting a user-facing voiceover behind the worker's ceiling would
// let one film's renders exhaust another's narration.
//
// The rest of this package stays what it was: the read-only questions the
// planner and the chat need answered — "which voice should this person speak
// in".
package heygen

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// The documented catalogue endpoint.
//
// ── Why v3, and why this path ───────────────────────────────────────────
// /v1 and /v2 passed their sunset on 31 October 2026 and HeyGen's own
// version page says their endpoints are being removed and "may fail
// intermittently until removal is complete". /v3/models/audio/voices is the
// current one, and the only one documented with a free-text search.
//
// Overridable so a test can point it at a local server.
var (
	baseURL    = "https://api.heygen.com"
	httpClient = &http.Client{Timeout: 20 * time.Second}
)

// APIKey is the credential, read once. Empty means this environment has no
// HeyGen access, which callers must degrade on rather than fail: a brand that
// cannot search voices can still make a film.
func APIKey() string { return os.Getenv("HEYGEN_API_KEY") }

// VoiceSearch is the subset of the endpoint's filters we expose.
//
// Every field is optional and an empty one is NOT sent. That matters: the
// endpoint rejects a language it does not recognise with a 400
// ("Unsupported language code"), and an empty string counts as given.
type VoiceSearch struct {
	// Query is free text over names and descriptions — "warm deep indian",
	// "bright upbeat narrator". Results come back by relevance.
	Query string
	// Gender is "male" or "female". Anything else is dropped rather than
	// sent, because the endpoint enumerates this one.
	Gender string
	// Age is any of young, middle_aged, old, comma-separated.
	Age string
	// Tags are the catalogue's own descriptors — "Calm,Deep" — matched
	// case-insensitively, any one of them counting.
	Tags string
	// Language is a CODE ("en", "hi"), never a name: "English" is a 400.
	Language string
	// Locale is BCP-47 with a region ("en-IN") and needs Language set.
	Locale string
	// Limit is 1..50 on the public catalogue. Zero means 10.
	Limit int
}

// Voice is one public voice.
type Voice struct {
	VoiceID    string   `json:"voice_id"`
	Name       string   `json:"name"`
	Gender     string   `json:"gender"`
	Language   string   `json:"language"`
	Locale     string   `json:"locale"`
	Tags       []string `json:"tags"`
	PreviewURL string   `json:"preview_audio_url"`
	Status     string   `json:"status"`
	Mode       string   `json:"mode"`
}

// SearchVoices returns public voices matching the search, most relevant
// first.
//
// An empty result is not an error — it is what a query that matches nothing
// returns (measured: HTTP 200 with an empty list), and it is the signal to
// search with fewer words.
func SearchVoices(ctx context.Context, s VoiceSearch) ([]Voice, error) {
	key := APIKey()
	if key == "" {
		return nil, fmt.Errorf("HEYGEN_API_KEY is not set")
	}

	q := url.Values{}
	q.Set("type", "public")
	q.Set("limit", strconv.Itoa(clampLimit(s.Limit)))
	language := strings.TrimSpace(s.Language)
	locale := strings.TrimSpace(s.Locale)
	// The endpoint refuses a locale with no language, and a model reading
	// "en-IN" has no reason to think it owes the API "en" as well. Inferred
	// from the locale rather than sent as a 400 the user has to see.
	if locale != "" && language == "" {
		if code, _, found := strings.Cut(locale, "-"); found {
			language = code
		}
	}
	for name, value := range map[string]string{
		"query":    strings.TrimSpace(s.Query),
		"gender":   normalGender(s.Gender),
		"age":      strings.TrimSpace(s.Age),
		"tags":     strings.TrimSpace(s.Tags),
		"language": language,
		"locale":   locale,
	} {
		if value != "" {
			q.Set(name, value)
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		baseURL+"/v3/models/audio/voices?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-api-key", key)
	req.Header.Set("accept", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("heygen search voices: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<10))
		// The body carries error.message, which names the offending
		// parameter — far more useful to whoever reads the log than the
		// status on its own.
		return nil, fmt.Errorf("heygen voices returned %s: %s", resp.Status, strings.TrimSpace(string(b)))
	}

	var out struct {
		Data      []Voice `json:"data"`
		HasMore   bool    `json:"has_more"`
		NextToken string  `json:"next_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("heygen decode voices: %w", err)
	}
	return out.Data, nil
}

// clampLimit keeps the request inside what the public catalogue allows: a
// page holds at most 50, and asking for more is a 400 rather than a shorter
// page.
func clampLimit(n int) int {
	switch {
	case n <= 0:
		return 10
	case n > 50:
		return 50
	default:
		return n
	}
}

// normalGender passes through only what the endpoint enumerates.
//
// A model asked for a voice will happily write "man", "masculine" or
// "non-binary"; sending any of those is a 400 that reads to the user as a
// broken tool. An unrecognised register is dropped, so the search still
// answers — just without that filter.
func normalGender(g string) string {
	switch strings.ToLower(strings.TrimSpace(g)) {
	case "male", "man", "masculine", "m":
		return "male"
	case "female", "woman", "feminine", "f":
		return "female"
	default:
		return ""
	}
}
