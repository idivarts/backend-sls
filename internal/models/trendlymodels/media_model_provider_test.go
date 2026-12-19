package trendlymodels

import (
	"context"
	"testing"
	"time"
)

// seedRegistry puts rows in the cache so these tests never reach Firestore.
func seedRegistry(t *testing.T, rows ...MediaModel) {
	t.Helper()
	mmMu.Lock()
	oldCache, oldLoaded := mmCache, mmLoaded
	mmCache, mmLoaded = rows, time.Now()
	mmMu.Unlock()
	t.Cleanup(func() {
		mmMu.Lock()
		mmCache, mmLoaded = oldCache, oldLoaded
		mmMu.Unlock()
	})
}

// ── The bug this replaced ───────────────────────────────────────────────────
// EnabledModelID returned a bare model id, and all three callers paired it
// with a hardcoded "elevenlabs". Enabling a HeyGen row for `voice` therefore
// sent a HeyGen model id to the ElevenLabs client — a cross-provider mix-up
// that no type and no test would have caught, because both halves were
// individually valid strings.
//
// EnabledModelIDFor takes the provider the caller actually speaks, so the
// mismatch answers "" (fall back to your own default) instead of a foreign id.
func TestEnabledModelIDForRefusesAnotherProvidersModel(t *testing.T) {
	seedRegistry(t, MediaModel{
		ID: "heygen-voice-1-turbo", Kind: "voice", Provider: "heygen", Enabled: true,
	})
	ctx := context.Background()

	if got := EnabledModelIDFor(ctx, "voice", "elevenlabs"); got != "" {
		t.Errorf("an ElevenLabs caller was handed %q, a HeyGen model id", got)
	}
	if got := EnabledModelIDFor(ctx, "voice", "heygen"); got != "heygen-voice-1-turbo" {
		t.Errorf("the HeyGen caller got %q, want its own row", got)
	}
}

func TestEnabledModelCarriesItsProvider(t *testing.T) {
	seedRegistry(t,
		MediaModel{ID: "eleven_multilingual_v2", Kind: "voice", Provider: "elevenlabs", Enabled: true},
		MediaModel{ID: "music-model", Kind: "music", Provider: "elevenlabs", Enabled: true},
	)
	m := EnabledModel(context.Background(), "voice")
	if m == nil {
		t.Fatal("EnabledModel returned nil for a kind that has an enabled row")
	}
	if m.Provider != "elevenlabs" || m.ID != "eleven_multilingual_v2" {
		t.Errorf("got %q/%q", m.Provider, m.ID)
	}
}

// Disabled rows are not candidates, and a kind with no row answers nil — which
// every caller treats as "use your own default" rather than as a failure.
func TestEnabledModelIgnoresDisabledAndMissing(t *testing.T) {
	seedRegistry(t, MediaModel{ID: "off", Kind: "voice", Provider: "heygen", Enabled: false})
	ctx := context.Background()

	if m := EnabledModel(ctx, "voice"); m != nil {
		t.Errorf("a disabled row was selected: %q", m.ID)
	}
	if m := EnabledModel(ctx, "stt"); m != nil {
		t.Errorf("a kind with no row returned %q", m.ID)
	}
	if got := EnabledModelIDFor(ctx, "stt", "elevenlabs"); got != "" {
		t.Errorf("want empty for a missing kind, got %q", got)
	}
}

// A row with no provider recorded is treated as the caller's own. The registry
// predates the Provider field and old documents have it empty; reading those
// as "belongs to nobody" would silently stop honouring every existing row.
func TestRowWithNoProviderIsAcceptedByAnyCaller(t *testing.T) {
	seedRegistry(t, MediaModel{ID: "legacy-model", Kind: "music", Enabled: true})
	if got := EnabledModelIDFor(context.Background(), "music", "elevenlabs"); got != "legacy-model" {
		t.Errorf("a provider-less legacy row was dropped: got %q", got)
	}
}

// EnabledModel hands back a copy. A caller mutating what it got must not be
// able to rewrite the shared cache every other request reads.
func TestEnabledModelReturnsACopy(t *testing.T) {
	seedRegistry(t, MediaModel{ID: "real", Kind: "voice", Provider: "heygen", Enabled: true})
	ctx := context.Background()

	got := EnabledModel(ctx, "voice")
	got.ID = "tampered"
	if again := EnabledModel(ctx, "voice"); again.ID != "real" {
		t.Errorf("the cached row was mutated through the returned pointer: %q", again.ID)
	}
}
