package hfaudio

import (
	"math"
	"testing"
)

// ── The fixtures are REAL output ─────────────────────────────────────────
// Both blocks below were captured verbatim from trendly-be-dev-design_verbs
// (`mode: run`, `verb: audio`) against two dev films in brand
// i1ka6wFxRBNCowqo1r4N on 2026-12-09, with the Hyperframes CLI at v0.9.39.
// They are not typed from the documentation: the en dashes, the multiplication
// sign, the "-14 LUFS" with no decimal and the "0 dBTP" at the ceiling are all
// things a hand-written fixture gets wrong, and all four appear here.

// persistFilm: design v21e-persist-mxfahgyx, revision 3. A music bed and one
// voiceover. Both defects at once — the voice clips 26× AND sits 2.5 LU under
// the bed it is supposed to be heard over.
const persistFilm = ".media/audio/bgm/bgm_001.wav #score  film 0.000–12.000, file from 0.000  music (0.9)\n" +
	"  onset 0.006  steepest 3.900  peak 5.378  tail end 12.000\n" +
	"  hits 0.020(0.26) 0.341(0.58) 0.486(0.35) 0.526(0.26) 0.581(0.40) 0.667(0.79) 0.827(0.28) 0.902(0.27) 1.012(0.63) 1.133(0.33) 1.183(0.37) 1.223(0.40) +87\n" +
	"  loudness -12.8 LUFS, true peak -0.1 dBTP\n" +
	"  ▇▂▆▂▂▅▄▇▄▂█▇▇▆▂▇▄▇▇▄▃█▃▇▁▁▃▃▁▆▁█▇▇▆▂▇▄█▆▂▂▇▂▆▄▂▂\n" +
	"\n" +
	"assets/voice/7d21fe46983b8e61.wav #vo  film 4.300–8.500, file from 0.000  sfx (0.65)\n" +
	"  onset 4.709  steepest 7.865  peak 7.872  tail end 8.458\n" +
	"  hits 4.571(0.38) 4.641(0.25) 4.746(0.28) 4.896(0.48) 5.052(1.00) 5.297(0.33) 5.357(0.80) 5.653(0.33) 5.763(0.20) 5.864(0.24) 6.179(0.19) 6.224(0.18) +14\n" +
	"  loudness -15.3 LUFS, true peak 0.1 dBTP, clips 26× from 6.720\n" +
	"  silent 4.300–4.566 7.332–7.683\n" +
	"  ▂▁▃▆██▇▆▇▇▇▆▅▂▅▆▇██▇▇▄▃▇▇▆███▇█▇▇▅▁▁▁▅▆██▇▇▇▇▆▄\n"

// coffeeFilm: design YhRhWvbF74nfEUB8zB5z, revision 2. Four tracks — a bed,
// two voiceovers and a sound effect. Note "loudness -14 LUFS" with no decimal
// and "true peak 0 dBTP" exactly at the ceiling on #vo.
const coffeeFilm = ".media/audio/bgm/bgm_001.wav #score  film 0.000–15.000, file from 0.000  music (0.6595)\n" +
	"  onset 0.044  steepest 12.109  peak 12.120  tail end 15.000\n" +
	"  hits 0.020(0.45) 0.175(0.23) +157\n" +
	"  loudness -13.5 LUFS, true peak -0.4 dBTP\n" +
	"  ▇▇▅▄▃▂▂▁▁▇▆▅▄▃▃▂▁▁▅▇▆▅▄▄▃▂▂▅▆▆▅▄▄▃▂▂▁██▇▆█▆█▇▄▆\n" +
	"\n" +
	"assets/voice/4c7888176c27502b.wav #vo  film 0.400–3.800, file from 0.000  sfx (0.65)\n" +
	"  onset 0.733  steepest 0.758  peak 0.775  tail end 3.009\n" +
	"  hits 0.731(0.56) 0.911(0.33)\n" +
	"  loudness -14 LUFS, true peak 0 dBTP, clips 38× from 0.775\n" +
	"  silent 0.400–0.701 3.021–3.265\n" +
	"  ▂▁▁▁▂██████▇▇▅▅▇█▇▇▇▇▃▇███▇▇▇▅▇▇▇▇▇▇▅▅▇▇▇▇▆▅▁▁▁▁\n" +
	"\n" +
	".media/audio/sfx/sfx_001.mp3 #pour-sfx  film 4.000–5.500, file from 0.000  sfx (0.85)\n" +
	"  onset 4.067  steepest 4.136  peak 4.575  tail end 5.499\n" +
	"  hits 4.020(1.00) 4.135(0.56)\n" +
	"  loudness -13.8 LUFS, true peak -1.1 dBTP\n" +
	"  ▁▅▇▇██▇▆▄▆▆▆▄▄▇▆█▆▆▆▆▆▆▆▆▅▆▆▆▆▆▅▅▆▅▅▅▆▆▆▆▅▅\n" +
	"\n" +
	"assets/voice/c565b6095b8c9f5a.wav #vo2  film 10.100–11.900, file from 0.000  sfx (0.85)\n" +
	"  onset 10.277  steepest 10.315  peak 10.328  tail end 11.392\n" +
	"  hits 10.140(0.44) 10.240(0.49)\n" +
	"  loudness -12.6 LUFS, true peak -0.1 dBTP\n" +
	"  silent 11.398–11.660\n" +
	"  ▃▄▄▄▆█████▇▇▇▇▇▇█▇▆▄▅██▇▇▄▆▆▆▆▅▅▅▅▅▄▄▂▁▁▁▁▁▁▁\n"

func f(v float64) *float64 { return &v }

func eqp(got *float64, want *float64) bool {
	if got == nil || want == nil {
		return got == nil && want == nil
	}
	return math.Abs(*got-*want) < 1e-9
}

func TestParse(t *testing.T) {
	cases := []struct {
		name   string
		stdout string
		want   []Track
	}{
		{
			name:   "a bed and a voiceover, both defects present",
			stdout: persistFilm,
			want: []Track{
				{
					File: ".media/audio/bgm/bgm_001.wav", ElementID: "score",
					FilmStartS: 0, FilmEndS: 12,
					Role: "music", RoleConfidence: 0.9,
					LUFS: f(-12.8), TruePeakDBTP: f(-0.1),
				},
				{
					File: "assets/voice/7d21fe46983b8e61.wav", ElementID: "vo",
					FilmStartS: 4.3, FilmEndS: 8.5,
					Role: "sfx", RoleConfidence: 0.65,
					LUFS: f(-15.3), TruePeakDBTP: f(0.1),
					Clips: 26, ClipsFromS: 6.72,
					Silent: []Range{{4.3, 4.566}, {7.332, 7.683}},
				},
			},
		},
		{
			name:   "four tracks, a whole-number LUFS and a peak at the ceiling",
			stdout: coffeeFilm,
			want: []Track{
				{
					File: ".media/audio/bgm/bgm_001.wav", ElementID: "score",
					FilmStartS: 0, FilmEndS: 15,
					Role: "music", RoleConfidence: 0.6595,
					LUFS: f(-13.5), TruePeakDBTP: f(-0.4),
				},
				{
					File: "assets/voice/4c7888176c27502b.wav", ElementID: "vo",
					FilmStartS: 0.4, FilmEndS: 3.8,
					Role: "sfx", RoleConfidence: 0.65,
					LUFS: f(-14), TruePeakDBTP: f(0),
					Clips: 38, ClipsFromS: 0.775,
					Silent: []Range{{0.4, 0.701}, {3.021, 3.265}},
				},
				{
					File: ".media/audio/sfx/sfx_001.mp3", ElementID: "pour-sfx",
					FilmStartS: 4, FilmEndS: 5.5,
					Role: "sfx", RoleConfidence: 0.85,
					LUFS: f(-13.8), TruePeakDBTP: f(-1.1),
				},
				{
					File: "assets/voice/c565b6095b8c9f5a.wav", ElementID: "vo2",
					FilmStartS: 10.1, FilmEndS: 11.9,
					Role: "sfx", RoleConfidence: 0.85,
					LUFS: f(-12.6), TruePeakDBTP: f(-0.1),
					Silent: []Range{{11.398, 11.66}},
				},
			},
		},
		{
			name:   "a film with no audio at all says nothing",
			stdout: "",
			want:   nil,
		},
		{
			// The verb prints a sentence rather than blocks when there is
			// nothing to measure. It must not be read as a track.
			name:   "a prose line is not a track",
			stdout: "No audio in this project.\n",
			want:   nil,
		},
		{
			// A header with no element id cannot be joined to the film's
			// clips, so a finding about it could not name anything.
			name:   "a header with no id is skipped",
			stdout: "assets/voice/x.wav  film 0.000–1.000  sfx (0.5)\n  loudness -9 LUFS, true peak -1 dBTP\n",
			want:   nil,
		},
		{
			// Only the header, the loudness line and the silent line are
			// read. A new diagnostic line in a future CLI version must not
			// take the gate offline.
			name: "unknown indented lines are ignored, not fatal",
			stdout: "a.wav #t  film 1.000–2.000  music (0.5)\n" +
				"  brand-new-capability 1 2 3\n" +
				"  loudness -8.25 LUFS, true peak -2 dBTP\n",
			want: []Track{{
				File: "a.wav", ElementID: "t",
				FilmStartS: 1, FilmEndS: 2,
				Role: "music", RoleConfidence: 0.5,
				LUFS: f(-8.25), TruePeakDBTP: f(-2),
			}},
		},
		{
			// Minimum viable header: a path and an id. Reported with a zero
			// window rather than dropped — "the verb saw this and could not
			// place it" is itself worth carrying.
			name:   "a header with no placement still names a track",
			stdout: "b.wav #only\n",
			want:   []Track{{File: "b.wav", ElementID: "only"}},
		},
		{
			// Belt and braces for a future version that prints ASCII.
			name:   "a hyphen separates a range as well as an en dash",
			stdout: "c.wav #h  film 0.500-2.500  sfx (0.4)\n  silent 1.000-1.250\n",
			want: []Track{{
				File: "c.wav", ElementID: "h",
				FilmStartS: 0.5, FilmEndS: 2.5,
				Role: "sfx", RoleConfidence: 0.4,
				Silent: []Range{{1, 1.25}},
			}},
		},
		{
			name:   "a clip count with no 'from' still counts",
			stdout: "d.wav #c  film 0.000–1.000  sfx (0.4)\n  loudness -3 LUFS, true peak 0.5 dBTP, clips 4×\n",
			want: []Track{{
				File: "d.wav", ElementID: "c",
				FilmStartS: 0, FilmEndS: 1,
				Role: "sfx", RoleConfidence: 0.4,
				LUFS: f(-3), TruePeakDBTP: f(0.5), Clips: 4,
			}},
		},
		{
			// A track the verb could not measure carries no loudness — it
			// must NOT read as a track sitting at 0, which would be a
			// clipping finding on a film with no defect.
			name:   "a missing loudness line is absent, not zero",
			stdout: "e.wav #m  film 0.000–1.000  music (0.9)\n  onset 0.1  steepest 0.2  peak 0.3  tail end 1.0\n",
			want: []Track{{
				File: "e.wav", ElementID: "m",
				FilmStartS: 0, FilmEndS: 1,
				Role: "music", RoleConfidence: 0.9,
			}},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Parse(c.stdout)
			if len(got) != len(c.want) {
				t.Fatalf("parsed %d track(s), want %d: %+v", len(got), len(c.want), got)
			}
			for i := range c.want {
				w, g := c.want[i], got[i]
				if g.File != w.File || g.ElementID != w.ElementID {
					t.Errorf("track %d: file/id = %q/%q, want %q/%q", i, g.File, g.ElementID, w.File, w.ElementID)
				}
				if math.Abs(g.FilmStartS-w.FilmStartS) > 1e-9 || math.Abs(g.FilmEndS-w.FilmEndS) > 1e-9 {
					t.Errorf("track %d: film %v–%v, want %v–%v", i, g.FilmStartS, g.FilmEndS, w.FilmStartS, w.FilmEndS)
				}
				if g.Role != w.Role || math.Abs(g.RoleConfidence-w.RoleConfidence) > 1e-9 {
					t.Errorf("track %d: role %q (%v), want %q (%v)", i, g.Role, g.RoleConfidence, w.Role, w.RoleConfidence)
				}
				if !eqp(g.LUFS, w.LUFS) {
					t.Errorf("track %d: LUFS = %v, want %v", i, show(g.LUFS), show(w.LUFS))
				}
				if !eqp(g.TruePeakDBTP, w.TruePeakDBTP) {
					t.Errorf("track %d: true peak = %v, want %v", i, show(g.TruePeakDBTP), show(w.TruePeakDBTP))
				}
				if g.Clips != w.Clips || math.Abs(g.ClipsFromS-w.ClipsFromS) > 1e-9 {
					t.Errorf("track %d: clips %d from %v, want %d from %v", i, g.Clips, g.ClipsFromS, w.Clips, w.ClipsFromS)
				}
				if len(g.Silent) != len(w.Silent) {
					t.Errorf("track %d: %d silent range(s), want %d: %+v", i, len(g.Silent), len(w.Silent), g.Silent)
					continue
				}
				for j := range w.Silent {
					if math.Abs(g.Silent[j].FromS-w.Silent[j].FromS) > 1e-9 ||
						math.Abs(g.Silent[j].ToS-w.Silent[j].ToS) > 1e-9 {
						t.Errorf("track %d silent %d = %+v, want %+v", i, j, g.Silent[j], w.Silent[j])
					}
				}
			}
		})
	}
}

func show(p *float64) any {
	if p == nil {
		return "<absent>"
	}
	return *p
}

// The verb's own role guess is not the film's kind. On both captured films
// every VOICEOVER came back labelled `sfx`, which is why Findings is handed
// the kinds from the design document's clips instead. If this ever starts
// passing with "voice", the CLI learned something and the join could be
// revisited — until then it is the reason the join exists.
func TestTheVerbMislabelsVoiceovers(t *testing.T) {
	for _, tr := range Parse(persistFilm) {
		if tr.ElementID == "vo" && tr.Role == KindVoice {
			t.Fatal("the verb now labels a voiceover `voice`; revisit the kind join")
		}
	}
}

func TestOverlaps(t *testing.T) {
	bed := Track{FilmStartS: 0, FilmEndS: 12}
	cases := []struct {
		name string
		t    Track
		want bool
	}{
		{"inside the bed", Track{FilmStartS: 4.3, FilmEndS: 8.5}, true},
		{"starts before it ends", Track{FilmStartS: 11.9, FilmEndS: 20}, true},
		{"butts up against the end", Track{FilmStartS: 12, FilmEndS: 20}, false},
		{"entirely after", Track{FilmStartS: 13, FilmEndS: 20}, false},
		{"entirely before", Track{FilmStartS: -5, FilmEndS: 0}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.t.Overlaps(bed); got != c.want {
				t.Errorf("Overlaps = %v, want %v", got, c.want)
			}
			if got := bed.Overlaps(c.t); got != c.want {
				t.Errorf("Overlaps (reversed) = %v, want %v", got, c.want)
			}
		})
	}
}
