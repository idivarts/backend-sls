package heygen

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ttsServer answers both halves of a generation: the synchronous TTS call and
// the download of the audio_url it returns.
//
// It also lifts the public-address guard, because the server is on loopback.
// See the note on isPublicIP: the alternative is leaving the download path
// with no test at all.
func ttsServer(t *testing.T, audio []byte, contentType string, duration float64) *map[string]any {
	t.Helper()
	var body map[string]any

	// A TLS server, because fetchAudio refuses anything but https and that
	// refusal is worth keeping real. The client is taught to trust this one
	// certificate; the scheme check and the dial guard both still run.
	mux := http.NewServeMux()
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)

	testTLS := srv.Client().Transport.(*http.Transport).TLSClientConfig
	tr := audioClient.Transport.(*http.Transport)
	oldTLS := tr.TLSClientConfig
	tr.TLSClientConfig = testTLS
	oldClient, oldTTS := httpClient, ttsHTTPClient
	httpClient = srv.Client()
	ttsHTTPClient = srv.Client()
	t.Cleanup(func() {
		tr.TLSClientConfig = oldTLS
		httpClient, ttsHTTPClient = oldClient, oldTTS
	})

	mux.HandleFunc("/v3/models/audio/tts", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.Header.Get("x-api-key") == "" {
			t.Error("the request carried no x-api-key header")
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		resp, _ := json.Marshal(map[string]any{
			"data": map[string]any{"audio_url": srv.URL + "/audio.bin", "duration": duration},
		})
		_, _ = w.Write(resp)
	})
	mux.HandleFunc("/audio.bin", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write(audio)
	})

	oldBase, oldGuard := baseURL, isPublicIP
	baseURL = srv.URL
	isPublicIP = func(net.IP) bool { return true }
	t.Cleanup(func() { baseURL, isPublicIP = oldBase, oldGuard })
	t.Setenv("HEYGEN_API_KEY", "test-key")
	return &body
}

func TestGenerateVoiceoverDownloadsTheAudio(t *testing.T) {
	want := []byte("ID3fake-mp3-bytes")
	sent := ttsServer(t, want, "audio/mpeg", 4.25)

	got, err := GenerateVoiceover(context.Background(), TTSRequest{
		Text: "Hello there", VoiceID: "voice-1", ModelID: TTSTurbo,
	})
	if err != nil {
		t.Fatalf("GenerateVoiceover: %v", err)
	}
	if string(got.Data) != string(want) {
		t.Errorf("data = %q, want %q", got.Data, want)
	}
	if got.Ext != "mp3" {
		t.Errorf("ext = %q, want mp3", got.Ext)
	}
	// The real measured length, in ms. Everything downstream uses this instead
	// of the 15-chars-a-second guess, which is wrong for any unusual voice.
	if got.DurationMs != 4250 {
		t.Errorf("durationMs = %d, want 4250", got.DurationMs)
	}

	if (*sent)["voice_id"] != "voice-1" || (*sent)["model"] != TTSTurbo {
		t.Errorf("request body carried voice_id=%v model=%v", (*sent)["voice_id"], (*sent)["model"])
	}
}

// Empty means the default paid model, NOT the free one: the free model allows
// three generations per workspace and then 402s, so defaulting to it would make
// the fourth voiceover a billing error instead of a voiceover.
func TestVoiceoverDefaultsToThePaidModel(t *testing.T) {
	sent := ttsServer(t, []byte("x"), "audio/mpeg", 1)
	if _, err := GenerateVoiceover(context.Background(), TTSRequest{Text: "hi", VoiceID: "v"}); err != nil {
		t.Fatalf("GenerateVoiceover: %v", err)
	}
	if (*sent)["model"] != TTSVoice1 {
		t.Errorf("default model = %v, want %q", (*sent)["model"], TTSVoice1)
	}
	if (*sent)["model"] == TTSTurboFree {
		t.Error("defaulted to the free model, which 402s after three calls")
	}
}

// Counted in runes. A 4,000-character Devanagari line is ~12,000 bytes; byte
// counting would refuse it as over the 10,000 limit when it is well inside.
func TestTextIsMeasuredInRunesNotBytes(t *testing.T) {
	ttsServer(t, []byte("x"), "audio/mpeg", 1)

	long := strings.Repeat("ह", 4000) // 4,000 runes, 12,000 bytes
	if _, err := GenerateVoiceover(context.Background(), TTSRequest{Text: long, VoiceID: "v"}); err != nil {
		t.Fatalf("a 4,000-rune line was refused: %v", err)
	}
	tooLong := strings.Repeat("a", maxTTSRunes+1)
	if _, err := GenerateVoiceover(context.Background(), TTSRequest{Text: tooLong, VoiceID: "v"}); err == nil {
		t.Error("a line over the documented limit should be refused here, not upstream")
	}
}

func TestVoiceoverRejectsMissingInputs(t *testing.T) {
	ttsServer(t, []byte("x"), "audio/mpeg", 1)
	if _, err := GenerateVoiceover(context.Background(), TTSRequest{Text: "hi"}); err == nil {
		t.Error("a missing voiceId must be refused")
	}
	if _, err := GenerateVoiceover(context.Background(), TTSRequest{VoiceID: "v", Text: "   "}); err == nil {
		t.Error("blank text must be refused")
	}
}

func TestVoiceoverSurfacesAnEmptyResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	t.Cleanup(srv.Close)
	oldBase := baseURL
	baseURL = srv.URL
	t.Cleanup(func() { baseURL = oldBase })
	t.Setenv("HEYGEN_API_KEY", "test-key")

	_, err := GenerateVoiceover(context.Background(), TTSRequest{Text: "hi", VoiceID: "v"})
	if err == nil || !strings.Contains(err.Error(), "audio_url") {
		t.Fatalf("want an error naming the missing field, got %v", err)
	}
}
