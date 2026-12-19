package heygen

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Audio is generated speech, already downloaded.
//
// Deliberately the same shape as elevenlabs.Audio so the handler that stores it
// does not care which provider produced it. DurationMs is the one addition:
// HeyGen reports the real length, where ElevenLabs does not and the caller has
// to estimate from a speaking rate.
type Audio struct {
	Data        []byte
	ContentType string
	Ext         string
	DurationMs  int64
}

// Voice models, as documented on /v3/models/audio/tts.
const (
	TTSVoice1     = "heygen-voice-1"
	TTSTurbo      = "heygen-voice-1-turbo"
	TTSTurboFree  = "heygen-voice-1-turbo-free"
	maxTTSRunes   = 10000
	maxAudioBytes = 64 << 20 // 64 MiB: far above any plausible voiceover

	// ttsTimeout covers synthesis of a full-length script. See ttsHTTPClient.
	ttsTimeout = 120 * time.Second
)

// TTSRequest is one line of speech.
type TTSRequest struct {
	Text    string
	VoiceID string
	// ModelID is one of the TTS* constants. Empty picks the default below.
	ModelID string
	// Speed is 0.5..1.5; 0 means leave it alone.
	Speed float64
}

// ttsHTTPClient is the generation client, and it is deliberately NOT the
// package's shared one.
//
// httpClient allows 20 seconds, which suits the catalogue reads it was written
// for. This endpoint is different: it SYNTHESISES before it replies, and it
// accepts up to 10,000 characters. A long script can take longer than twenty
// seconds, and the failure is expensive in both directions — the user sees
// "generation failed" and retries, while HeyGen has already done and billed the
// work. Retrying repeats the charge and fails identically, so long scripts
// would be permanently unusable rather than merely slow.
var ttsHTTPClient = &http.Client{Timeout: ttsTimeout}

type ttsResponse struct {
	Data struct {
		AudioURL string  `json:"audio_url"`
		Duration float64 `json:"duration"`
	} `json:"data"`
	// HeyGen returns its errors in the body, not only the status.
	Error   any    `json:"error"`
	Message string `json:"message"`
}

// GenerateVoiceover synthesises speech and returns the bytes.
//
// ── Why this downloads rather than hands back a URL ─────────────────────────
// The endpoint is SYNCHRONOUS — unusually for HeyGen, there is no job to poll —
// and answers with an `audio_url` on their CDN that STOPS WORKING after about
// a week. Handing that URL to a caller would file a library row that plays
// today and 404s next month, so the bytes are fetched here, while the URL is
// certainly good, and stored by the caller.
func GenerateVoiceover(ctx context.Context, req TTSRequest) (*Audio, error) {
	key := APIKey()
	if key == "" {
		return nil, fmt.Errorf("HEYGEN_API_KEY is not set")
	}
	if strings.TrimSpace(req.VoiceID) == "" {
		return nil, fmt.Errorf("heygen: voiceId is required")
	}

	// Counted in RUNES. The endpoint's 1..10000 limit is characters, and a
	// Devanagari or emoji character is several bytes — measuring in bytes
	// would refuse a legitimate Hindi script at a third of its real length.
	text := strings.TrimSpace(req.Text)
	if n := len([]rune(text)); n == 0 || n > maxTTSRunes {
		return nil, fmt.Errorf("heygen: text must be 1..%d characters, got %d", maxTTSRunes, n)
	}

	model := req.ModelID
	if model == "" {
		model = TTSVoice1
	}
	payload := map[string]any{
		"text":     text,
		"voice_id": req.VoiceID,
		"model":    model,
	}
	if req.Speed > 0 {
		payload["speed"] = req.Speed
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v3/models/audio/tts", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("x-api-key", key)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := ttsHTTPClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("heygen tts: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("heygen tts: status %d: %s", resp.StatusCode, truncate(string(raw), 300))
	}

	var parsed ttsResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("heygen tts: could not read response: %w", err)
	}
	if parsed.Data.AudioURL == "" {
		return nil, fmt.Errorf("heygen tts: no audio_url in response: %s", truncate(string(raw), 300))
	}

	data, contentType, err := fetchAudio(ctx, parsed.Data.AudioURL)
	if err != nil {
		return nil, err
	}
	return &Audio{
		Data:        data,
		ContentType: contentType,
		Ext:         extFor(contentType),
		DurationMs:  int64(parsed.Data.Duration * 1000),
	}, nil
}

func extFor(contentType string) string {
	switch {
	case strings.Contains(contentType, "wav"):
		return "wav"
	case strings.Contains(contentType, "ogg"):
		return "ogg"
	default:
		return "mp3"
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
