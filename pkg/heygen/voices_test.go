package heygen

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A reply shaped exactly as the live endpoint sent one, measured on the dev
// key on 4 December 2026.
const raghavan = `{"data":[{"created_at":1792626944,"gender":"male","language":"en",
 "locale":"en-IN","mode":"instant","name":"Raghavan - Scholarly & Calm",
 "preview_audio_url":"https://resource2.heygen.ai/voice_preview/SP4ChDQKyzpX4SD1oYwl.mp3",
 "status":"ACTIVE","tags":["Old","Crisp","Deep","Warm"],
 "voice_id":"910d15fbaf0c43edb2df86d64c4dfeff"}],"has_more":false}`

// serve points the package at a test server and returns the query string of
// the last request it saw.
func serve(t *testing.T, status int, body string) *string {
	t.Helper()
	var last string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		last = r.URL.RawQuery
		if r.Header.Get("x-api-key") == "" {
			t.Error("the request carried no x-api-key header")
		}
		if r.URL.Path != "/v3/models/audio/voices" {
			t.Errorf("asked %s, want /v3/models/audio/voices", r.URL.Path)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)

	oldBase := baseURL
	baseURL = srv.URL
	t.Cleanup(func() { baseURL = oldBase })

	t.Setenv("HEYGEN_API_KEY", "test-key")
	return &last
}

func TestSearchVoicesReadsTheLiveEnvelope(t *testing.T) {
	serve(t, http.StatusOK, raghavan)

	voices, err := SearchVoices(context.Background(), VoiceSearch{Query: "warm deep indian", Gender: "male"})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(voices) != 1 {
		t.Fatalf("got %d voices, want 1", len(voices))
	}
	v := voices[0]
	if v.VoiceID != "910d15fbaf0c43edb2df86d64c4dfeff" || v.Locale != "en-IN" || v.Gender != "male" {
		t.Fatalf("voice read wrong: %+v", v)
	}
	if len(v.Tags) != 4 || v.PreviewURL == "" || v.Status != "ACTIVE" {
		t.Fatalf("voice read wrong: %+v", v)
	}
}

// ── Why this one is pinned ──────────────────────────────────────────────
// The endpoint rejects a language it does not recognise with a 400, and an
// empty string counts as given — so sending every filter whether or not it
// was asked for would break the common case (no language at all).
func TestSearchVoicesSendsOnlyTheFiltersItWasGiven(t *testing.T) {
	last := serve(t, http.StatusOK, raghavan)

	if _, err := SearchVoices(context.Background(), VoiceSearch{Query: "calm", Gender: "male", Limit: 3}); err != nil {
		t.Fatalf("search: %v", err)
	}
	q := *last
	for _, want := range []string{"type=public", "limit=3", "gender=male", "query=calm"} {
		if !strings.Contains(q, want) {
			t.Fatalf("query %q is missing %q", q, want)
		}
	}
	for _, unwanted := range []string{"language=", "locale=", "age=", "tags="} {
		if strings.Contains(q, unwanted) {
			t.Fatalf("query %q sent an empty %q", q, unwanted)
		}
	}
}

func TestSearchVoicesNormalisesWhatTheEndpointEnumerates(t *testing.T) {
	last := serve(t, http.StatusOK, raghavan)

	// "man" is what a model writes; "male" is what the endpoint accepts.
	if _, err := SearchVoices(context.Background(), VoiceSearch{Gender: "man"}); err != nil {
		t.Fatalf("search: %v", err)
	}
	if !strings.Contains(*last, "gender=male") {
		t.Fatalf("query %q did not normalise the register", *last)
	}

	// Anything it does not enumerate is DROPPED, not sent: a 400 would read
	// to the user as a broken tool, where a wider search still answers.
	if _, err := SearchVoices(context.Background(), VoiceSearch{Gender: "non-binary", Query: "soft"}); err != nil {
		t.Fatalf("search: %v", err)
	}
	if strings.Contains(*last, "gender=") {
		t.Fatalf("query %q sent a register the endpoint does not take", *last)
	}
}

func TestSearchVoicesClampsTheLimitTheCatalogueAllows(t *testing.T) {
	last := serve(t, http.StatusOK, raghavan)
	for n, want := range map[int]string{0: "limit=10", 200: "limit=50", 7: "limit=7"} {
		if _, err := SearchVoices(context.Background(), VoiceSearch{Limit: n}); err != nil {
			t.Fatalf("search: %v", err)
		}
		if !strings.Contains(*last, want) {
			t.Fatalf("limit %d produced %q, want %q", n, *last, want)
		}
	}
}

// A query matching nothing is a 200 with an empty list — measured. It must
// not look like a failure, because the answer is "search with fewer words".
func TestAQueryThatMatchesNothingIsNotAnError(t *testing.T) {
	serve(t, http.StatusOK, `{"data":[],"has_more":false}`)
	voices, err := SearchVoices(context.Background(), VoiceSearch{Query: "klingon nonsense"})
	if err != nil {
		t.Fatalf("an empty result came back as an error: %v", err)
	}
	if len(voices) != 0 {
		t.Fatalf("got %d voices, want none", len(voices))
	}
}

func TestARefusalCarriesWhatHeyGenSaid(t *testing.T) {
	serve(t, http.StatusBadRequest,
		`{"error":{"code":"invalid_parameter","message":"Value error, Unsupported language code","param":"language"}}`)
	_, err := SearchVoices(context.Background(), VoiceSearch{Language: "English"})
	if err == nil {
		t.Fatal("a 400 came back as success")
	}
	if !strings.Contains(err.Error(), "Unsupported language code") {
		t.Fatalf("the error lost HeyGen's reason: %v", err)
	}
}

func TestNoKeyIsSaidPlainlyRatherThanCalled(t *testing.T) {
	t.Setenv("HEYGEN_API_KEY", "")
	if _, err := SearchVoices(context.Background(), VoiceSearch{Gender: "male"}); err == nil ||
		!strings.Contains(err.Error(), "HEYGEN_API_KEY") {
		t.Fatalf("want a missing-key error, got %v", err)
	}
}

// A locale with no language is a 400 from HeyGen, and a model that writes
// "en-IN" has no reason to think it also owes the API "en".
func TestALocaleCarriesItsOwnLanguage(t *testing.T) {
	last := serve(t, http.StatusOK, raghavan)
	if _, err := SearchVoices(context.Background(), VoiceSearch{Locale: "en-IN"}); err != nil {
		t.Fatalf("search: %v", err)
	}
	for _, want := range []string{"locale=en-IN", "language=en"} {
		if !strings.Contains(*last, want) {
			t.Fatalf("query %q is missing %q", *last, want)
		}
	}

	// An explicit language is never overwritten by the locale's prefix.
	if _, err := SearchVoices(context.Background(), VoiceSearch{Locale: "es-MX", Language: "es"}); err != nil {
		t.Fatalf("search: %v", err)
	}
	if !strings.Contains(*last, "language=es") {
		t.Fatalf("query %q lost the language it was given", *last)
	}
}
