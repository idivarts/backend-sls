package hfaudio

import (
	"strings"
	"testing"
)

// The clip kinds these two films actually carry, read off their design
// documents on dev. The element ids are the join: the verb prints `#score` and
// the document's clip says elementId "score", kind "music".
var (
	persistKinds = map[string]string{"score": KindMusic, "vo": KindVoice}
	coffeeKinds  = map[string]string{
		"score": KindMusic, "vo": KindVoice, "vo2": KindVoice, "pour-sfx": KindSound,
	}
)

func TestFindings(t *testing.T) {
	cases := []struct {
		name   string
		stdout string
		kinds  map[string]string
		// want is one entry per expected finding, in order.
		want []struct {
			code      string
			elementID string
			// contains are fragments the message must carry: the numbers a
			// user needs in order to act, which is the whole point of
			// storing findings rather than a status.
			contains []string
		}
	}{
		{
			name:   "the film that prompted this: a clipping voiceover under a louder bed",
			stdout: persistFilm,
			kinds:  persistKinds,
			want: []struct {
				code      string
				elementID string
				contains  []string
			}{
				{FindingClipping, "vo", []string{"voiceover", "“vo”", "26 times", "6.7s", "0.1 dBTP", "-15.3 LUFS"}},
				{FindingMixInverted, "vo", []string{"quieter than the music", "-15.3 LUFS", "-12.8"}},
			},
		},
		{
			name:   "a peak exactly at the ceiling is clipping, and -14 prints as -14",
			stdout: coffeeFilm,
			kinds:  coffeeKinds,
			want: []struct {
				code      string
				elementID string
				contains  []string
			}{
				// #vo clips 38× from 0.775 and peaks at 0 dBTP.
				{FindingClipping, "vo", []string{"38 times", "0.8s", "0 dBTP", "-14 LUFS"}},
				// #vo (-14) under #score (-13.5): inverted.
				{FindingMixInverted, "vo", []string{"quieter than the music", "-14 LUFS", "-13.5"}},
				// #vo2 is -12.6 against a -13.5 bed: 0.9 LU of headroom,
				// which is above the bed but not meaningfully.
				{FindingMixInverted, "vo2", []string{"barely above the music", "-12.6 LUFS", "-13.5"}},
			},
		},
		{
			name: "a clean film says nothing",
			stdout: "a.wav #score  film 0.000–10.000  music (0.9)\n" +
				"  loudness -18.0 LUFS, true peak -3.0 dBTP\n" +
				"\n" +
				"b.wav #vo  film 1.000–9.000  sfx (0.6)\n" +
				"  loudness -12.0 LUFS, true peak -1.5 dBTP\n",
			kinds: map[string]string{"score": KindMusic, "vo": KindVoice},
			want:  nil,
		},
		{
			// 2.0 LU is the bar. Exactly on it passes — the threshold is
			// stated as "at least this much headroom", and a warning that
			// fires on the number it names would be unfixable.
			name: "exactly the headroom threshold passes",
			stdout: "a.wav #score  film 0.000–10.000  music (0.9)\n" +
				"  loudness -16.0 LUFS, true peak -3.0 dBTP\n" +
				"\n" +
				"b.wav #vo  film 1.000–9.000  sfx (0.6)\n" +
				"  loudness -14.0 LUFS, true peak -1.5 dBTP\n",
			kinds: map[string]string{"score": KindMusic, "vo": KindVoice},
			want:  nil,
		},
		{
			name: "just under the threshold fires",
			stdout: "a.wav #score  film 0.000–10.000  music (0.9)\n" +
				"  loudness -16.0 LUFS, true peak -3.0 dBTP\n" +
				"\n" +
				"b.wav #vo  film 1.000–9.000  sfx (0.6)\n" +
				"  loudness -14.1 LUFS, true peak -1.5 dBTP\n",
			kinds: map[string]string{"score": KindMusic, "vo": KindVoice},
			want: []struct {
				code      string
				elementID string
				contains  []string
			}{
				{FindingMixInverted, "vo", []string{"barely above the music"}},
			},
		},
		{
			// A voiceover with no bed playing under it is just a voiceover.
			// The music here stops before the words start.
			name: "a bed that does not overlap is not under anything",
			stdout: "a.wav #score  film 0.000–1.000  music (0.9)\n" +
				"  loudness -8.0 LUFS, true peak -3.0 dBTP\n" +
				"\n" +
				"b.wav #vo  film 2.000–9.000  sfx (0.6)\n" +
				"  loudness -20.0 LUFS, true peak -1.5 dBTP\n",
			kinds: map[string]string{"score": KindMusic, "vo": KindVoice},
			want:  nil,
		},
		{
			// A film can have two beds. A voice that clears the quiet one
			// and is buried by the loud one is buried, so the comparison is
			// against the LOUDEST overlapping bed.
			name: "the loudest overlapping bed wins the comparison",
			stdout: "quiet.wav #bed1  film 0.000–10.000  music (0.9)\n" +
				"  loudness -24.0 LUFS, true peak -3.0 dBTP\n" +
				"\n" +
				"loud.wav #bed2  film 0.000–10.000  music (0.9)\n" +
				"  loudness -10.0 LUFS, true peak -3.0 dBTP\n" +
				"\n" +
				"v.wav #vo  film 1.000–9.000  sfx (0.6)\n" +
				"  loudness -14.0 LUFS, true peak -1.5 dBTP\n",
			kinds: map[string]string{"bed1": KindMusic, "bed2": KindMusic, "vo": KindVoice},
			want: []struct {
				code      string
				elementID string
				contains  []string
			}{
				{FindingMixInverted, "vo", []string{"quieter than the music", "-14 LUFS", "-10"}},
			},
		},
		{
			// A music bed sitting under ANOTHER music bed is not an
			// inverted mix — the rule is about words being buried.
			name: "music under music is not a mix finding",
			stdout: "a.wav #bedA  film 0.000–10.000  music (0.9)\n" +
				"  loudness -20.0 LUFS, true peak -3.0 dBTP\n" +
				"\n" +
				"b.wav #bedB  film 0.000–10.000  music (0.9)\n" +
				"  loudness -10.0 LUFS, true peak -3.0 dBTP\n",
			kinds: map[string]string{"bedA": KindMusic, "bedB": KindMusic},
			want:  nil,
		},
		{
			// Clipping needs no kind, so a track the film has no clip for is
			// still checked — but it is described generically, because
			// nothing knows what it is.
			name:   "a track with no known kind still reports clipping",
			stdout: "x.wav #mystery  film 0.000–3.000  sfx (0.5)\n  loudness -6.0 LUFS, true peak 0.4 dBTP, clips 7× from 1.250\n",
			kinds:  map[string]string{},
			want: []struct {
				code      string
				elementID string
				contains  []string
			}{
				{FindingClipping, "mystery", []string{"audio track", "“mystery”", "7 times", "1.2s"}},
			},
		},
		{
			// No clipped samples counted yet, but no headroom left either.
			// The render's own encode will take the rest.
			name:   "a peak at the ceiling with no clip count is still a finding",
			stdout: "y.wav #score  film 0.000–3.000  music (0.9)\n  loudness -9.0 LUFS, true peak 0 dBTP\n",
			kinds:  map[string]string{"score": KindMusic},
			want: []struct {
				code      string
				elementID string
				contains  []string
			}{
				{FindingClipping, "score", []string{"music", "no headroom left", "0 dBTP"}},
			},
		},
		{
			// The regression guard for the pointer fields. A track whose
			// loudness the verb did not report must not read as one sitting
			// at 0, which would be a clipping finding on a clean film.
			name:   "an unmeasured track raises nothing",
			stdout: "z.wav #score  film 0.000–3.000  music (0.9)\n  onset 0.1  steepest 0.2  peak 0.3  tail end 3.0\n",
			kinds:  map[string]string{"score": KindMusic},
			want:   nil,
		},
		{
			// Clipping is audible on any device and comes first; the mix is
			// a judgement and follows. Within a code, by film time.
			name: "clipping is ordered before the mix, each by film time",
			stdout: "a.wav #score  film 0.000–10.000  music (0.9)\n" +
				"  loudness -10.0 LUFS, true peak -3.0 dBTP\n" +
				"\n" +
				"late.wav #voLate  film 6.000–9.000  sfx (0.6)\n" +
				"  loudness -14.0 LUFS, true peak 0.2 dBTP, clips 3× from 7.000\n" +
				"\n" +
				"early.wav #voEarly  film 1.000–4.000  sfx (0.6)\n" +
				"  loudness -14.0 LUFS, true peak 0.2 dBTP, clips 3× from 2.000\n",
			kinds: map[string]string{"score": KindMusic, "voLate": KindVoice, "voEarly": KindVoice},
			want: []struct {
				code      string
				elementID string
				contains  []string
			}{
				{FindingClipping, "voEarly", nil},
				{FindingClipping, "voLate", nil},
				{FindingMixInverted, "voEarly", nil},
				{FindingMixInverted, "voLate", nil},
			},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Findings(Parse(c.stdout), c.kinds)
			if len(got) != len(c.want) {
				t.Fatalf("got %d finding(s), want %d:\n%s", len(got), len(c.want), dump(got))
			}
			for i, w := range c.want {
				if got[i].Code != w.code || got[i].ElementID != w.elementID {
					t.Errorf("finding %d = %s/%s, want %s/%s",
						i, got[i].Code, got[i].ElementID, w.code, w.elementID)
					continue
				}
				for _, frag := range w.contains {
					if !strings.Contains(got[i].Message, frag) {
						t.Errorf("finding %d message %q does not carry %q", i, got[i].Message, frag)
					}
				}
			}
		})
	}
}

// Every number the verb reported is on the struct, not only inside the
// sentence. A finding the app can only print is one it cannot sort, group or
// re-threshold later — and the ticket asks for which track, how many clips and
// the LUFS of each track to be STORED.
func TestAFindingCarriesItsNumbers(t *testing.T) {
	got := Findings(Parse(persistFilm), persistKinds)
	if len(got) != 2 {
		t.Fatalf("want 2 findings, got %d", len(got))
	}

	clip := got[0]
	if clip.Clips != 26 {
		t.Errorf("clips = %d, want 26", clip.Clips)
	}
	if clip.TruePeakDBTP == nil || *clip.TruePeakDBTP != 0.1 {
		t.Errorf("true peak = %v, want 0.1", show(clip.TruePeakDBTP))
	}
	if clip.LUFS == nil || *clip.LUFS != -15.3 {
		t.Errorf("LUFS = %v, want -15.3", show(clip.LUFS))
	}
	if clip.AtS != 6.72 {
		t.Errorf("atS = %v, want 6.72 (the first clipped sample)", clip.AtS)
	}
	if clip.File != "assets/voice/7d21fe46983b8e61.wav" {
		t.Errorf("file = %q, want the voiceover's own path", clip.File)
	}

	mix := got[1]
	if mix.LUFS == nil || *mix.LUFS != -15.3 {
		t.Errorf("voice LUFS = %v, want -15.3", show(mix.LUFS))
	}
	if mix.AgainstElementID != "score" {
		t.Errorf("against = %q, want score", mix.AgainstElementID)
	}
	if mix.AgainstLUFS == nil || *mix.AgainstLUFS != -12.8 {
		t.Errorf("bed LUFS = %v, want -12.8", show(mix.AgainstLUFS))
	}
	if mix.AtS != 4.3 {
		t.Errorf("atS = %v, want 4.3 (where the overlap starts)", mix.AtS)
	}
}

func dump(fs []Finding) string {
	var b strings.Builder
	for _, f := range fs {
		b.WriteString("  " + f.Code + " " + f.ElementID + ": " + f.Message + "\n")
	}
	return b.String()
}
