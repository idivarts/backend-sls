package heygen

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// A reply shaped as the reference documents one: the list under `data`, with
// has_more and an opaque next_token beside it.
const lofiReply = `{"data":[{"id":"rev_abc123","name":"Upbeat Lofi Loop",
 "description":"Jazz, happy, jazzy, upbeat, rhythmic",
 "audio_url":"https://files.heygen.ai/audio/music_abc123.mp3",
 "duration":128.5,"score":0.91,"type":"music"}],
 "has_more":true,"next_token":"cursor-2"}`

const sfxReply = `{"data":[{"id":"sfx_1","name":"Tense Riser","description":"riser",
 "audio_url":"https://files.heygen.ai/audio/sfx_1.wav","duration":3.2,
 "peak_offset":2.8,"placement":"riser","score":0.88,"type":"sound_effects"}],
 "has_more":false,"next_token":null}`

// serveSounds records every query string the endpoint is asked, so a test can
// assert on the SECOND request as well as the first.
func serveSounds(t *testing.T, bodies ...string) *[]string {
	t.Helper()
	var seen []string
	i := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.RawQuery)
		if r.URL.Path != "/v3/audio/sounds" {
			t.Errorf("asked %s, want /v3/audio/sounds", r.URL.Path)
		}
		body := bodies[len(bodies)-1]
		if i < len(bodies) {
			body = bodies[i]
		}
		i++
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)

	oldBase := baseURL
	baseURL = srv.URL
	t.Cleanup(func() { baseURL = oldBase })
	t.Setenv("HEYGEN_API_KEY", "test-key")
	return &seen
}

// The parameter names are the whole point of this test. They were GUESSED as
// `q` and a `sounds` list when this was first written, and both guesses were
// wrong — a wrong search parameter does not fail, it silently returns the
// unfiltered catalogue, which is the kind of bug that ships.
func TestSearchSoundsSendsTheDocumentedParameters(t *testing.T) {
	seen := serveSounds(t, lofiReply)

	_, err := SearchSounds(context.Background(), SoundSearch{
		Query: "upbeat lofi", Kind: SoundKindEffects, Limit: 5, Token: "cursor-1",
	})
	if err != nil {
		t.Fatalf("SearchSounds: %v", err)
	}

	q, err := url.ParseQuery((*seen)[0])
	if err != nil {
		t.Fatalf("unparseable query %q", (*seen)[0])
	}
	for key, want := range map[string]string{
		"query": "upbeat lofi",
		"type":  "sound_effects",
		"limit": "5",
		"token": "cursor-1",
	} {
		if got := q.Get(key); got != want {
			t.Errorf("%s = %q, want %q (query was %q)", key, got, want, (*seen)[0])
		}
	}
	// The names we would have invented must NOT be sent.
	for _, wrong := range []string{"q", "search", "keyword", "page", "page_size", "offset"} {
		if q.Has(wrong) {
			t.Errorf("sent %q, which the endpoint does not define", wrong)
		}
	}
}

func TestSearchSoundsReadsTheDocumentedEnvelope(t *testing.T) {
	serveSounds(t, lofiReply)

	res, err := SearchSounds(context.Background(), SoundSearch{Query: "lofi"})
	if err != nil {
		t.Fatalf("SearchSounds: %v", err)
	}
	if len(res.Sounds) != 1 {
		t.Fatalf("got %d sounds, want 1", len(res.Sounds))
	}
	s := res.Sounds[0]
	if s.ID != "rev_abc123" || s.Name != "Upbeat Lofi Loop" {
		t.Errorf("id/name = %q/%q", s.ID, s.Name)
	}
	// Seconds, under `duration` — NOT duration_ms. Reading it as milliseconds
	// would put a 128-second track on the timeline as a tenth of a second.
	if s.DurationS != 128.5 {
		t.Errorf("durationS = %v, want 128.5", s.DurationS)
	}
	if !res.HasMore || res.NextToken != "cursor-2" {
		t.Errorf("hasMore/nextToken = %v/%q", res.HasMore, res.NextToken)
	}
	if res.Broadened {
		t.Error("a search that found something should not report being broadened")
	}
}

// A sound effect's peak offset is where the hit actually lands, which is what
// a timeline needs to align it to a cut. Dropping it would make every effect
// align on its silent lead-in instead.
func TestSearchSoundsKeepsEffectPlacement(t *testing.T) {
	serveSounds(t, sfxReply)

	res, err := SearchSounds(context.Background(), SoundSearch{Query: "riser", Kind: SoundKindEffects})
	if err != nil {
		t.Fatalf("SearchSounds: %v", err)
	}
	s := res.Sounds[0]
	if s.PeakOffsetS != 2.8 {
		t.Errorf("peakOffsetS = %v, want 2.8", s.PeakOffsetS)
	}
	if s.Placement != "riser" {
		t.Errorf("placement = %q, want riser", s.Placement)
	}
	if res.NextToken != "" {
		t.Errorf("a null next_token should read as empty, got %q", res.NextToken)
	}
}

// min_score defaults to 0.7 upstream, which is strict enough to answer an
// ordinary search with silence. Silence reads to the user as "no such music
// exists", which is a different and false claim — so an empty strict result
// retries loosely and SAYS it did.
func TestEmptySearchRetriesMoreLoosely(t *testing.T) {
	empty := `{"data":[],"has_more":false,"next_token":null}`
	seen := serveSounds(t, empty, lofiReply)

	res, err := SearchSounds(context.Background(), SoundSearch{Query: "sad piano"})
	if err != nil {
		t.Fatalf("SearchSounds: %v", err)
	}
	if len(res.Sounds) != 1 {
		t.Fatalf("expected the broadened retry to find one, got %d", len(res.Sounds))
	}
	if !res.Broadened {
		t.Error("Broadened must be set, or the UI presents loose matches as close ones")
	}
	if len(*seen) != 2 {
		t.Fatalf("expected 2 requests, saw %d", len(*seen))
	}
	// The first pass must not pin the threshold; the second must lower it.
	if first, _ := url.ParseQuery((*seen)[0]); first.Has("min_score") {
		t.Error("the strict pass should use HeyGen's own default, not send one")
	}
	second, _ := url.ParseQuery((*seen)[1])
	if second.Get("min_score") != "0.35" {
		t.Errorf("retry min_score = %q, want 0.35", second.Get("min_score"))
	}
}

// A caller paging through results has already had its strict answer; silently
// broadening page two would mix two different relevance sets into one list.
func TestPagingDoesNotBroaden(t *testing.T) {
	empty := `{"data":[],"has_more":false,"next_token":null}`
	seen := serveSounds(t, empty)

	res, err := SearchSounds(context.Background(), SoundSearch{Query: "lofi", Token: "cursor-2"})
	if err != nil {
		t.Fatalf("SearchSounds: %v", err)
	}
	if res.Broadened || len(*seen) != 1 {
		t.Errorf("a paged search broadened: %d requests, broadened=%v", len(*seen), res.Broadened)
	}
}

func TestSearchSoundsRequiresAQuery(t *testing.T) {
	serveSounds(t, lofiReply)
	if _, err := SearchSounds(context.Background(), SoundSearch{Query: "  "}); err == nil {
		t.Fatal("a blank query must be refused here, not relayed as a vendor 400")
	}
}

func TestSearchSoundsClampsLimit(t *testing.T) {
	seen := serveSounds(t, lofiReply)
	if _, err := SearchSounds(context.Background(), SoundSearch{Query: "x", Limit: 9999}); err != nil {
		t.Fatalf("SearchSounds: %v", err)
	}
	q, _ := url.ParseQuery((*seen)[0])
	if q.Get("limit") != "50" {
		t.Errorf("limit = %q, want it clamped to 50", q.Get("limit"))
	}
}

func TestSearchSoundsSurfacesUpstreamErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":"rate_limit_exceeded"}}`))
	}))
	t.Cleanup(srv.Close)
	oldBase := baseURL
	baseURL = srv.URL
	t.Cleanup(func() { baseURL = oldBase })
	t.Setenv("HEYGEN_API_KEY", "test-key")

	_, err := SearchSounds(context.Background(), SoundSearch{Query: "lofi"})
	if err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("want an error naming the status, got %v", err)
	}
}
