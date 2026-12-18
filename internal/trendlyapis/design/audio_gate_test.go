package design

import (
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/hfaudio"
)

// kindByElement is the join between what the verb MEASURED and what the film
// SAYS each track is. The verb's own role guess is a signal classifier and
// labels voiceovers `sfx` — on both dev films surveyed, every one of them — so
// if this map is wrong the mix rule silently stops firing and the gate reports
// a clean film. Hence a test on a two-line function.
func TestKindByElement(t *testing.T) {
	d := &trendlymodels.Design{Clips: []trendlymodels.DesignClip{
		// The audio ones, which is what the verb prints.
		{ElementID: "score", Kind: "music"},
		{ElementID: "vo", Kind: "voice"},
		{ElementID: "pour-sfx", Kind: "sound"},
		// Everything else on the timeline. The verb never mentions these, and
		// carrying them would let a scene called "vo" shadow a voiceover.
		{ElementID: "hook", Kind: "scene"},
		{ElementID: "hook-shot", Kind: "image"},
		{ElementID: "clip-1", Kind: "video"},
		{ElementID: "captions", Kind: "caption"},
		// A clip with no id cannot be joined to anything.
		{ElementID: "", Kind: "music"},
	}}

	got := kindByElement(d)
	want := map[string]string{
		"score":    hfaudio.KindMusic,
		"vo":       hfaudio.KindVoice,
		"pour-sfx": hfaudio.KindSound,
	}
	if len(got) != len(want) {
		t.Fatalf("got %d kind(s), want %d: %v", len(got), len(want), got)
	}
	for id, k := range want {
		if got[id] != k {
			t.Errorf("kind of %q = %q, want %q", id, got[id], k)
		}
	}
}

func TestKindByElementOnAFilmWithNoClips(t *testing.T) {
	if got := kindByElement(&trendlymodels.Design{}); len(got) != 0 {
		t.Fatalf("want no kinds, got %v", got)
	}
}

// The gate's whole output on the film that prompted it, end to end from the
// verb's own bytes through to what gets stored — minus the Lambda invoke and
// the Firestore write.
//
// This is the test that would have caught the feature being wired up wrong:
// the parser and the rule each pass in isolation while the element ids the
// film uses and the ids the verb prints fail to meet.
func TestTheDevFilmThatPromptedThis(t *testing.T) {
	// trendly-be-dev-design_verbs, `audio` on design v21e-persist-mxfahgyx
	// revision 3, brand i1ka6wFxRBNCowqo1r4N, 2026-12-09.
	const stdout = ".media/audio/bgm/bgm_001.wav #score  film 0.000–12.000, file from 0.000  music (0.9)\n" +
		"  onset 0.006  steepest 3.900  peak 5.378  tail end 12.000\n" +
		"  loudness -12.8 LUFS, true peak -0.1 dBTP\n" +
		"\n" +
		"assets/voice/7d21fe46983b8e61.wav #vo  film 4.300–8.500, file from 0.000  sfx (0.65)\n" +
		"  onset 4.709  steepest 7.865  peak 7.872  tail end 8.458\n" +
		"  loudness -15.3 LUFS, true peak 0.1 dBTP, clips 26× from 6.720\n" +
		"  silent 4.300–4.566 7.332–7.683\n"

	// That design's clips, as its document records them.
	d := &trendlymodels.Design{Clips: []trendlymodels.DesignClip{
		{ElementID: "hook", Kind: "scene"},
		{ElementID: "body", Kind: "scene"},
		{ElementID: "signoff", Kind: "scene"},
		{ElementID: "signoff-logo", Kind: "image"},
		{ElementID: "vo", Kind: "voice"},
		{ElementID: "score", Kind: "music"},
	}}

	findings := hfaudio.Findings(hfaudio.Parse(stdout), kindByElement(d))
	if len(findings) != 2 {
		t.Fatalf("want 2 findings on this film, got %d: %+v", len(findings), findings)
	}
	if findings[0].Code != hfaudio.FindingClipping || findings[0].ElementID != "vo" {
		t.Errorf("first finding = %s/#%s, want clipping on #vo", findings[0].Code, findings[0].ElementID)
	}
	if findings[0].Clips != 26 {
		t.Errorf("clips = %d, want the 26 the verb reported", findings[0].Clips)
	}
	if findings[1].Code != hfaudio.FindingMixInverted || findings[1].AgainstElementID != "score" {
		t.Errorf("second finding = %s against #%s, want mix_inverted against #score",
			findings[1].Code, findings[1].AgainstElementID)
	}
	if findings[1].LUFS == nil || *findings[1].LUFS != -15.3 ||
		findings[1].AgainstLUFS == nil || *findings[1].AgainstLUFS != -12.8 {
		t.Error("the inverted-mix finding must carry both tracks' LUFS")
	}
}
