package hfproject

import "testing"

// A row's name is the one thing on a timeline a person reads before anything
// else, and the resolver quietly changes what the element says about itself:
// it REPLACES data-media/data-media-intent with the command it ran. Deriving
// a timeline from a resolved film therefore lost the intent — the voiceover
// row came back as a hash filename — and this locks the recovery in.

const resolvedFilm = `<!doctype html><html><head></head><body>
<div data-composition-id="root" data-duration="12">
<audio id="vo" data-start="4.3" data-duration="4.2" data-track-index="2"
  src="assets/voice/7d21fe46983b8e61.wav"
  data-media-resolved="assets/voice/7d21fe46983b8e61.wav"
  data-media-args='["resolve","--type","voice","--intent","Slow-steeped, smooth, and never bitter."]'></audio>
<audio id="score" data-start="0" data-duration="12" data-track-index="3"
  src=".media/audio/bgm/bgm_001.wav"
  data-media-args-used='["resolve","--type","bgm","--intent","warm lo-fi instrumental, no vocals"]'
  data-media-args='["resolve","--type","bgm","--intent","warm lo-fi instrumental, no vocals"]'></audio>
</div></body></html>`

func clipByID(t *testing.T, html, id string) Clip {
	t.Helper()
	for _, c := range Clips(html) {
		if c.ElementID == id {
			return c
		}
	}
	t.Fatalf("no clip %q", id)
	return Clip{}
}

func TestAResolvedVoiceoverIsStillNamedByWhatItSays(t *testing.T) {
	got := clipByID(t, resolvedFilm, "vo").Label
	if got != "Slow-steeped, smooth, and never bitter." {
		t.Fatalf("a resolved voiceover should keep its intent as its label, got %q", got)
	}
}

func TestTheIntentIsReadFromTheCommandTheResolverActuallyRan(t *testing.T) {
	got := clipByID(t, resolvedFilm, "score").Label
	if got != "warm lo-fi instrumental, no vocals" {
		t.Fatalf("data-media-args-used should name the row, got %q", got)
	}
}

// The declaration still wins where it is present: a film the resolver has
// not been through must read exactly as it did before this change.
func TestAnUnresolvedDeclarationStillNamesTheRow(t *testing.T) {
	const declared = `<!doctype html><html><body><div data-composition-id="root" data-duration="5">
<audio id="vo" data-start="0" data-duration="5" data-media="voice"
  data-media-intent="the line as written"></audio>
</div></body></html>`
	if got := clipByID(t, declared, "vo").Label; got != "the line as written" {
		t.Fatalf("got %q", got)
	}
}

// A file the USER picked carries the command with no --intent at all (see
// mediaDeclaration: there is no intent, nobody searched). That must still
// fall through to the basename rather than to the element id.
func TestAnUploadedFileIsNamedByItsFile(t *testing.T) {
	const uploaded = `<!doctype html><html><body><div data-composition-id="root" data-duration="5">
<audio id="vo" data-start="0" data-duration="5" src="assets/voice/my-take.wav"
  data-media-resolved="assets/voice/my-take.wav"
  data-media-args='["resolve","--type","voice"]'></audio>
</div></body></html>`
	if got := clipByID(t, uploaded, "vo").Label; got != "my-take.wav" {
		t.Fatalf("got %q", got)
	}
}

func TestAMalformedCommandCostsALabelAndNothingMore(t *testing.T) {
	const broken = `<!doctype html><html><body><div data-composition-id="root" data-duration="5">
<audio id="vo" data-start="0" data-duration="5" src="assets/voice/x.wav"
  data-media-args='not json at all'></audio>
</div></body></html>`
	if got := clipByID(t, broken, "vo").Label; got != "x.wav" {
		t.Fatalf("a film with a broken command should still get the file's name, got %q", got)
	}
}

func TestTheEqualsSpellingIsReadToo(t *testing.T) {
	if got := intentFromArgs(`["resolve","--type","voice","--intent=said with an equals"]`); got != "said with an equals" {
		t.Fatalf("got %q", got)
	}
}
