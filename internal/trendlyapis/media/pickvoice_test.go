package media

import (
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/elevenlabs"
)

func TestPickVoice(t *testing.T) {
	heygenRow := &trendlymodels.MediaModel{ID: "heygen-voice-1-turbo", Provider: "heygen"}
	elevenRow := &trendlymodels.MediaModel{ID: "eleven_multilingual_v2", Provider: "elevenlabs"}
	legacyRow := &trendlymodels.MediaModel{ID: "legacy-id"}
	alienRow := &trendlymodels.MediaModel{ID: "some-id", Provider: "a-provider-we-do-not-speak"}

	cases := []struct {
		name         string
		row          *trendlymodels.MediaModel
		requested    string
		wantProvider string
		wantModel    string
		why          string
	}{
		{"heygen row", heygenRow, "", "heygen", "heygen-voice-1-turbo",
			"an enabled HeyGen row is the switch; this is the whole feature"},
		{"elevenlabs row", elevenRow, "", "elevenlabs", "eleven_multilingual_v2",
			"the existing behaviour must be unchanged when the row is ElevenLabs"},
		{"flash beats a heygen row", heygenRow, "flash", "elevenlabs", elevenlabs.TTSFlashV2_5,
			"'flash' names an ElevenLabs model; honouring it against a HeyGen row would send a flash id to HeyGen"},
		{"flash with no row", nil, "flash", "elevenlabs", elevenlabs.TTSFlashV2_5,
			"flash works without a registry"},
		{"no row at all", nil, "", "elevenlabs", "",
			"an unseeded registry keeps working on the client's own default"},
		{"legacy row with no provider", legacyRow, "", "elevenlabs", "legacy-id",
			"rows predate the Provider field; reading those as nobody's would drop every existing row"},
		{"unknown provider", alienRow, "", "elevenlabs", "",
			"a provider we cannot speak must not have its id forwarded to a client that will misread it"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			provider, model := pickVoice(c.row, c.requested)
			if provider != c.wantProvider {
				t.Errorf("provider = %q, want %q — %s", provider, c.wantProvider, c.why)
			}
			if model != c.wantModel {
				t.Errorf("model = %q, want %q — %s", model, c.wantModel, c.why)
			}
		})
	}
}

// The pairing is the hazard, not either string alone: a HeyGen model id with
// "elevenlabs" as the provider is two valid strings that together are a bug.
func TestPickVoiceNeverCrossesProviderAndModel(t *testing.T) {
	rows := []*trendlymodels.MediaModel{
		{ID: "heygen-voice-1", Provider: "heygen"},
		{ID: "heygen-voice-1-turbo", Provider: "heygen"},
		{ID: "eleven_multilingual_v2", Provider: "elevenlabs"},
		{ID: "eleven_flash_v2_5", Provider: "elevenlabs"},
		nil,
	}
	for _, row := range rows {
		for _, requested := range []string{"", "flash", "multilingual", "nonsense"} {
			provider, model := pickVoice(row, requested)
			if provider == "elevenlabs" && len(model) >= 6 && model[:6] == "heygen" {
				t.Errorf("row=%v requested=%q produced ElevenLabs + HeyGen model %q", row, requested, model)
			}
			if provider == "heygen" && len(model) >= 6 && model[:6] == "eleven" {
				t.Errorf("row=%v requested=%q produced HeyGen + ElevenLabs model %q", row, requested, model)
			}
		}
	}
}

// Duration: the provider's own measurement wins, and the estimate is only a
// fallback. The estimate is counted in runes for the same reason the price is.
func TestVoiceoverDurationCountsRunes(t *testing.T) {
	latin := VoiceoverDurationMs("fifteen chars..")  // 15 runes → ~1000ms
	hindi := VoiceoverDurationMs("नमस्ते दुनिया के") // 16 runes, 44 bytes

	if latin < 900 || latin > 1100 {
		t.Errorf("15 characters = %dms, want ~1000", latin)
	}
	// Measured in bytes this would read as ~2900ms — nearly three times its
	// real length, and the timeline would leave a gap after every Hindi line.
	if hindi > 1300 {
		t.Errorf("a 16-rune Devanagari line = %dms; it was measured in bytes", hindi)
	}
}
