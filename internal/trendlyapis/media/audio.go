package media

import (
	"context"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/elevenlabs"
	"github.com/idivarts/backend-sls/pkg/heygen"
	"github.com/idivarts/backend-sls/pkg/mediastore"
)

// ── What a generation costs ─────────────────────────────────────────────────
//
// These were invented numbers — "$0.02 + $0.002 a second" for music, "$0.00018
// a character" for speech — and the music one was WRONG in the direction that
// matters: measured against the live API, a second of music costs 15 credits
// ($0.0033), so the old formula under-charged every track over ~20 seconds and
// sold a 60-second bed at roughly 80% of what it cost us.
//
// They now come from pkg/elevenlabs, which prices in the credits ElevenLabs
// actually bills and converts once. Kept as wrappers here because the AI tools
// and the HTTP handlers both call them by these names.
func MusicCostUSD(lengthMs int) float64 { return elevenlabs.MusicCostUSD(lengthMs) }

func TTSCostUSD(text string) float64 { return elevenlabs.TTSCostUSD(text) }

// STTCostUSD prices a transcription. New: footage ingest transcribes every
// uploaded video and nothing was charging for it.
func STTCostUSD(durationMs int) float64 { return elevenlabs.STTCostUSD(durationMs) }

type musicReq struct {
	Prompt       string `json:"prompt" binding:"required"`
	LengthMs     int    `json:"lengthMs"`
	Instrumental bool   `json:"instrumental"`
	// Title is a short name for the clip. The caller knows what it asked for;
	// deriving one from the prompt here would just reproduce the truncation
	// the picker already suffered from.
	Title string `json:"title"`
}

// ElevenLabs Music accepts 3s-10min. A caller asking for the length of its
// video can legitimately be outside that on both ends, and the cost scales
// with duration, so this clamps rather than letting a bad request through.
const (
	minMusicMs     = 3000
	maxMusicMs     = 600000
	defaultMusicMs = 20000
)

func ClampMusicMs(ms int) int {
	if ms <= 0 {
		return defaultMusicMs
	}
	if ms < minMusicMs {
		return minMusicMs
	}
	if ms > maxMusicMs {
		return maxMusicMs
	}
	return ms
}

type voiceoverReq struct {
	Text     string `json:"text" binding:"required"`
	VoiceID  string `json:"voiceId" binding:"required"`
	Language string `json:"language"`
	Model    string `json:"model"` // "multilingual" | "flash"
}

// GenerateMusic proxies ElevenLabs Music, stores the bytes, records a
// generatedAudio doc, and meters the org wallet.
func GenerateMusic(c *gin.Context) {
	brandID, ok := guardBrand(c)
	if !ok {
		return
	}
	var req musicReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	orgID, _ := trendlymodels.OrgIDForBrand(brandID)
	if trendlymodels.TokensExhausted(orgID) {
		c.JSON(http.StatusPaymentRequired, gin.H{"error": "upgrade_required", "reason": "tokens_exhausted", "task": "music"})
		return
	}

	lengthMs := ClampMusicMs(req.LengthMs)
	// Read ONCE. The registry is cached with a one-minute TTL, so reading it
	// again for the origin stamp could cross a refresh and file the track
	// against a different model than the one that actually made it.
	musicModel := trendlymodels.EnabledModelIDFor(c.Request.Context(), "music", "elevenlabs")
	audio, err := elevenlabs.GenerateMusic(elevenlabs.MusicRequest{
		Prompt:            req.Prompt,
		LengthMs:          lengthMs,
		ForceInstrumental: req.Instrumental,
		ModelID:           musicModel,
	})
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "audio generation failed", "detail": err.Error()})
		return
	}

	mediaID, url, err := UploadAudioMedia(c.Request.Context(), audio, brandID, &trendlymodels.AssetOrigin{
		Kind:     trendlymodels.AssetOriginGenerated,
		Provider: "elevenlabs",
		Model:    musicModel,
		Prompt:   req.Prompt,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not store audio"})
		return
	}

	id, _ := trendlymodels.CreateGeneratedAudio(&trendlymodels.GeneratedAudio{
		BrandID:    brandID,
		Kind:       "music",
		Provider:   "elevenlabs",
		Prompt:     req.Prompt,
		Title:      strings.TrimSpace(req.Title),
		URL:        url,
		DurationMs: int64(lengthMs),
		Status:     "ready",
	})

	trendlymodels.MeterUSD(orgID, MusicCostUSD(lengthMs))

	// `mediaId` is the library row, which is what a lane or a narration must
	// reference; `id` stays the generated-audio document, which the audio list
	// is keyed by. They are different documents and conflating them is the bug
	// UploadAudioMedia exists to end.
	c.JSON(http.StatusOK, gin.H{"id": id, "mediaId": mediaID, "url": url, "kind": "music", "durationMs": lengthMs, "title": strings.TrimSpace(req.Title)})
}

// voiceResult is one generated line, whoever produced it.
type voiceResult struct {
	Audio    *elevenlabs.Audio
	Provider string
	Model    string
	// DurationMs is the real length when the provider reports one, and 0 when
	// it does not. HeyGen reports it; ElevenLabs does not.
	DurationMs int64
	CostUSD    float64
	// LanguageApplied reports whether the requested language was actually
	// honoured. HeyGen's TTS endpoint documents no language parameter — the
	// voice carries it — so a language asked for on that path is dropped.
	// Recording it anyway would file a row labelled Hindi that speaks English.
	LanguageApplied bool
}

// generateVoice picks a provider from the registry and synthesises the line.
//
// ── How the provider is chosen, and why there is no env flag ────────────────
// The enabled `voice` row in the mediaModels registry decides. That row is the
// flag: flipping a brand's voice provider is a Firestore write, takes effect on
// the next cache read, and needs no deploy — which is the property we wanted
// from a flag in the first place. An env var would have needed a release to
// turn off a provider that had started failing.
//
// A row whose provider we do not speak falls through to ElevenLabs rather than
// failing, because an unrecognised provider is a configuration mistake and a
// silent voiceover is a worse answer to it than a working one.
func generateVoice(ctx context.Context, req voiceoverReq) (*voiceResult, error) {
	row := trendlymodels.EnabledModel(ctx, "voice")
	provider, modelID := pickVoice(row, req.Model)

	if provider == "heygen" {
		hgReq := heygen.TTSRequest{
			VoiceID: req.VoiceID,
			Text:    req.Text,
			ModelID: modelID,
		}
		audio, err := heygen.GenerateVoiceover(ctx, hgReq)
		if err != nil {
			return nil, err
		}
		return &voiceResult{
			// Wrapped in an elevenlabs.Audio, which reads oddly: these are
			// HeyGen's bytes. UploadAudioMedia takes that type and it is
			// really just {bytes, content-type, extension} — a provider-neutral
			// shape with a provider's name on it. Changing its signature would
			// touch every caller, so the type is reused and the provenance is
			// carried by Provider below, which is what gets stamped.
			Audio:      &elevenlabs.Audio{Data: audio.Data, ContentType: audio.ContentType, Ext: audio.Ext},
			Provider:   "heygen",
			Model:      modelID,
			DurationMs: audio.DurationMs,
			CostUSD:    heygen.TTSCostUSD(ctx, hgReq),
			// Deliberately false: see the field comment.
			LanguageApplied: false,
		}, nil
	}

	audio, err := elevenlabs.GenerateVoiceover(elevenlabs.TTSRequest{
		VoiceID:  req.VoiceID,
		Text:     req.Text,
		ModelID:  modelID,
		Language: req.Language,
	})
	if err != nil {
		return nil, err
	}
	return &voiceResult{
		Audio:           audio,
		Provider:        "elevenlabs",
		Model:           modelID,
		CostUSD:         elevenlabs.TTSCostUSD(req.Text),
		LanguageApplied: true,
	}, nil
}

// pickVoice decides which provider speaks the line, and with which model.
//
// Pure, and separated from the generation it drives, because this is the part
// that is easy to get quietly wrong: every branch returns two valid-looking
// strings, and pairing the wrong two sends one provider's model id to the
// other's client. The provider it returns is also what gets STAMPED on the
// stored asset, so a wrong answer here mislabels the brand's library too.
//
// An empty model id means "let that provider use its own default", which is
// how an unseeded registry keeps working.
func pickVoice(row *trendlymodels.MediaModel, requested string) (provider, modelID string) {
	// "flash" names an ElevenLabs model specifically. A caller asking for it
	// is asking for that client, whatever the registry currently prefers.
	if requested == "flash" {
		return "elevenlabs", elevenlabs.TTSFlashV2_5
	}
	if row != nil && row.Provider == "heygen" {
		return "heygen", row.ID
	}
	// Everything else is ElevenLabs — including a row naming a provider we do
	// not speak, which is a configuration mistake. Falling back beats failing:
	// a misconfigured registry should not silence a brand's voiceovers.
	if row != nil && (row.Provider == "" || row.Provider == "elevenlabs") {
		return "elevenlabs", row.ID
	}
	return "elevenlabs", ""
}

// recordedLanguage is the language to FILE against a generated line, which is
// not always the one that was asked for.
//
// A row's language is read back by everything downstream as a fact about the
// audio — which voice spoke, which subtitles fit — not as a record of a
// request. HeyGen's TTS endpoint documents no language parameter (the voice
// carries it), so a language asked for on that path changes nothing about the
// bytes. Recording it anyway would file a row labelled Hindi that speaks
// English, and nothing later could tell the difference.
func recordedLanguage(requested string, applied bool) string {
	if !applied {
		return ""
	}
	return requested
}

// VoiceoverDurationMs is the fallback length of a spoken line.
//
// ~15 characters a second, in RUNES not bytes, for the same reason the price
// is: a Devanagari line measured in bytes would read as three times its length
// and produce a clip the timeline thinks is a minute long.
func VoiceoverDurationMs(text string) int64 {
	return int64(float64(len([]rune(text))) / 15.0 * 1000)
}

// GenerateVoiceover synthesises speech, stores the bytes, records the doc and
// meters the wallet.
func GenerateVoiceover(c *gin.Context) {
	brandID, ok := guardBrand(c)
	if !ok {
		return
	}
	var req voiceoverReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	orgID, _ := trendlymodels.OrgIDForBrand(brandID)
	if trendlymodels.TokensExhausted(orgID) {
		c.JSON(http.StatusPaymentRequired, gin.H{"error": "upgrade_required", "reason": "tokens_exhausted", "task": "voiceover"})
		return
	}

	res, err := generateVoice(c.Request.Context(), req)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "voiceover generation failed", "detail": err.Error()})
		return
	}

	// The library row carries the line and the voice, so a voiceover the brand
	// paid for can be reused in another scene instead of regenerated — which is
	// the whole reason generated media is filed at all.
	mediaID, url, err := UploadAudioMedia(c.Request.Context(), res.Audio, brandID, &trendlymodels.AssetOrigin{
		Kind:     trendlymodels.AssetOriginGenerated,
		Provider: res.Provider,
		Model:    res.Model,
		Prompt:   req.Text,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not store audio"})
		return
	}

	// Prefer the provider's own measurement. The 15-chars-a-second estimate is
	// a guess that gets the timeline wrong for a slow or a fast voice, and
	// HeyGen hands us the real figure for nothing.
	durMs := res.DurationMs
	if durMs <= 0 {
		durMs = VoiceoverDurationMs(req.Text)
	}
	id, _ := trendlymodels.CreateGeneratedAudio(&trendlymodels.GeneratedAudio{
		BrandID:    brandID,
		Kind:       "voiceover",
		Provider:   res.Provider,
		Prompt:     req.Text,
		VoiceID:    req.VoiceID,
		Language:   recordedLanguage(req.Language, res.LanguageApplied),
		URL:        url,
		DurationMs: durMs,
		Status:     "ready",
	})

	trendlymodels.MeterUSD(orgID, res.CostUSD)

	// `mediaId` is the library row the scene's narration points at. The app has
	// been reading this key since the studio shipped; it was never sent, so
	// every narration fell back to the generated-audio id.
	// languageApplied is surfaced so the picker can tell the user their
	// language choice was ignored, rather than leaving them to discover it by
	// listening to the result.
	c.JSON(http.StatusOK, gin.H{
		"id": id, "mediaId": mediaID, "url": url, "kind": "voiceover",
		"durationMs": durMs, "provider": res.Provider,
		"languageApplied": req.Language == "" || res.LanguageApplied,
	})
}

// ListVoices proxies the ElevenLabs voice catalogue for the picker.
func ListVoices(c *gin.Context) {
	voices, err := elevenlabs.ListVoices()
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not load voices", "detail": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"voices": voices})
}

// ListGeneratedAudio returns a brand's generated audio (optionally filtered by
// ?kind=music|voiceover) for the audio library.
func ListGeneratedAudio(c *gin.Context) {
	brandID, ok := guardBrand(c)
	if !ok {
		return
	}
	items, err := trendlymodels.ListGeneratedAudio(brandID, c.Query("kind"), 50)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"audio": items})
}

// UploadAudio stores generated audio and files it in the brand's media library.
//
// The address convention is unchanged — the attachment bucket under `audio/`,
// fronted by the same CDN — because the apps play those URLs directly and they
// are already in saved compositions.
//
// Exported so the AI audio tools reuse it. The library row is what makes a
// voiceover the brand paid for reusable in another scene instead of regenerated.
func UploadAudio(a *elevenlabs.Audio, brandID string) (string, error) {
	return UploadAudioWithOrigin(context.Background(), a, brandID, nil)
}

// UploadAudioWithOrigin is UploadAudio with provenance — the model, the voice,
// and the line that was said.
//
// Returns the URL only, which is all its three remaining callers want. Anything
// that has to REFERENCE the clip afterwards wants UploadAudioMedia instead: see
// the warning there.
func UploadAudioWithOrigin(ctx context.Context, a *elevenlabs.Audio, brandID string, origin *trendlymodels.AssetOrigin) (string, error) {
	_, url, err := UploadAudioMedia(ctx, a, brandID, origin)
	return url, err
}

// UploadAudioMedia stores the bytes and returns the LIBRARY ROW'S id alongside
// the URL.
//
// ⚠️ The id matters more than it looks. A studio's audio lane and a scene's
// narration both point at audio by media id, and the registry is what makes a
// reference count — so a lane holding anything else is a lane whose bytes a
// sweep may archive while a render is using them.
//
// This exists because the id was being thrown away: both audio endpoints
// answered with the GeneratedAudio document's id under the key `id`, the app
// read `json.mediaId || json.id`, and `mediaId` was never present — so every
// generated voiceover has been referenced by an id the media library does not
// know. Returning the row's id is the fix; the generated-audio id stays in the
// response under its own key, because the audio list is keyed by it.
func UploadAudioMedia(ctx context.Context, a *elevenlabs.Audio, brandID string, origin *trendlymodels.AssetOrigin) (string, string, error) {
	if origin == nil {
		origin = &trendlymodels.AssetOrigin{
			Kind:     trendlymodels.AssetOriginGenerated,
			Provider: "elevenlabs",
		}
	}
	stored, err := mediastore.Put(ctx, mediastore.Spec{
		BrandID:     brandID,
		Target:      mediastore.TargetAttachment,
		Prefix:      "audio",
		Filename:    "audio." + a.Ext,
		ContentType: a.ContentType,
		Kind:        trendlymodels.AssetKindAudio,
		Source:      trendlymodels.AssetSourceGenerated,
		Origin:      origin,
		Title:       origin.Prompt,
	}, a.Data)
	if err != nil {
		return "", "", err
	}
	return stored.MediaID, stored.URL, nil
}
