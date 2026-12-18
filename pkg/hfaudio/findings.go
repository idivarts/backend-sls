package hfaudio

import (
	"fmt"
	"sort"
	"strings"
)

// Kinds of track, as the design document's clips name them. The film's own
// word for what a track IS, which the verb's signal-based guess does not know
// — see Track.ElementID.
const (
	KindVoice = "voice"
	KindMusic = "music"
	KindSound = "sound"
)

// Finding codes. Stored on the design and read by the app, so they are part of
// the contract with trendly-brands/components/designs/design-audio.ts.
const (
	// FindingClipping is a track whose samples clipped, or whose true peak
	// reached or passed 0 dBTP. Either way the file is louder than the format
	// can carry and the result is audible distortion.
	FindingClipping = "clipping"

	// FindingMixInverted is a voiceover that is not meaningfully louder than
	// a music bed playing under it. The words are the point of the film and
	// the bed is behind them; when the bed is as loud, the film is mixed
	// backwards.
	FindingMixInverted = "mix_inverted"
)

// Thresholds.
//
// ⚠️ These are the numbers the gate judges on, and they are the one part of
// this that is a JUDGEMENT rather than a measurement. They are deliberately
// conservative — a warning the user disagrees with teaches them to ignore the
// strip, which costs more than the warning was worth.
const (
	// TruePeakCeilingDBTP is the peak a track must stay under. Zero dBFS is
	// where a sample runs out of room, and a true peak AT 0 means it already
	// did: the captured dev films report "true peak 0 dBTP" and "0.1 dBTP" on
	// voiceovers that also clipped 38 and 26 times respectively, so the two
	// signals agree.
	TruePeakCeilingDBTP = 0.0

	// VoiceHeadroomLU is how far above the bed a voiceover has to sit before
	// the mix counts as right side up.
	//
	// Broadcast practice puts dialogue several LU above a music bed; 2.0 is
	// under the low end of that on purpose, so this fires on mixes that are
	// level or inverted rather than on ones that are merely tight. The dev
	// film that prompted this reads -15.3 LUFS of voice against -12.8 of
	// music: the voice is 2.5 LU QUIETER than the thing it sits over.
	VoiceHeadroomLU = 2.0
)

// Finding is one thing wrong with a film's sound.
//
// Code is for a program, Message for a person, and every number the verb
// reported is on the struct rather than only inside the sentence — a finding
// the app can only print is a finding the app cannot sort, group or threshold
// later.
type Finding struct {
	Code string `json:"code"`
	// ElementID is the track the finding is about, as the film names it.
	ElementID string `json:"elementId"`
	// Kind is that track's kind from the film's clips, when known.
	Kind string `json:"kind,omitempty"`
	// File is the asset path the verb measured.
	File string `json:"file,omitempty"`
	// Message is one sentence, in the user's terms.
	Message string `json:"message"`

	// AtS is where in the film to listen: the first clipped sample for a
	// clipping finding, the start of the overlap for an inverted mix.
	AtS float64 `json:"atS,omitempty"`

	// Clips and TruePeakDBTP carry the clipping measurement.
	Clips        int      `json:"clips,omitempty"`
	TruePeakDBTP *float64 `json:"truePeakDbtp,omitempty"`

	// LUFS is this track's loudness; AgainstElementID and AgainstLUFS name
	// the track it was compared with, for an inverted mix.
	LUFS             *float64 `json:"lufs,omitempty"`
	AgainstElementID string   `json:"againstElementId,omitempty"`
	AgainstLUFS      *float64 `json:"againstLufs,omitempty"`
}

// Findings reads the measured tracks against what the film says each one is.
//
// kindByElement maps an element id to the kind the design document's clips
// recorded for it (voice / music / sound). A track the film has no clip for
// gets an empty kind: it is still checked for clipping, which needs no kind,
// and left out of the mix comparison, which does.
//
// Pure, and takes the kinds as data rather than reading Firestore, so the rule
// can be pinned in a test without a database. Order is stable: clipping first
// (it is audible on any device), then the mix, each by film time.
func Findings(tracks []Track, kindByElement map[string]string) []Finding {
	var clipping, mix []Finding

	for _, t := range tracks {
		kind := kindByElement[t.ElementID]

		if msg, at, ok := clippingOf(t, kind); ok {
			clipping = append(clipping, Finding{
				Code:         FindingClipping,
				ElementID:    t.ElementID,
				Kind:         kind,
				File:         t.File,
				Message:      msg,
				AtS:          at,
				Clips:        t.Clips,
				TruePeakDBTP: t.TruePeakDBTP,
				LUFS:         t.LUFS,
			})
		}
	}

	// ── The mix, voice against the bed under it ─────────────────────────
	// Per voice track, against the LOUDEST music overlapping it. A film can
	// have more than one bed, and a voice that clears a quiet one while
	// being buried by a loud one is buried.
	for _, v := range tracks {
		if kindByElement[v.ElementID] != KindVoice || v.LUFS == nil {
			continue
		}
		var bed *Track
		for i := range tracks {
			m := tracks[i]
			if kindByElement[m.ElementID] != KindMusic || m.LUFS == nil || !v.Overlaps(m) {
				continue
			}
			if bed == nil || *m.LUFS > *bed.LUFS {
				bed = &tracks[i]
			}
		}
		if bed == nil {
			continue
		}
		headroom := *v.LUFS - *bed.LUFS
		if headroom >= VoiceHeadroomLU {
			continue
		}
		at := v.FilmStartS
		if bed.FilmStartS > at {
			at = bed.FilmStartS
		}
		mix = append(mix, Finding{
			Code:             FindingMixInverted,
			ElementID:        v.ElementID,
			Kind:             KindVoice,
			File:             v.File,
			Message:          mixMessage(v, *bed, headroom),
			AtS:              at,
			LUFS:             v.LUFS,
			AgainstElementID: bed.ElementID,
			AgainstLUFS:      bed.LUFS,
		})
	}

	sort.SliceStable(clipping, func(i, j int) bool { return clipping[i].AtS < clipping[j].AtS })
	sort.SliceStable(mix, func(i, j int) bool { return mix[i].AtS < mix[j].AtS })
	out := append(clipping, mix...)
	if len(out) == 0 {
		return nil
	}
	return out
}

// clippingOf decides whether a track is distorting, and says so in one
// sentence.
//
// Two signals, either of which is enough: a clip count the verb measured, and
// a true peak at or above the ceiling. They are reported together on the same
// line and usually agree, but a track can peak at exactly 0 dBTP with no
// clipped samples counted yet — which is a file with no headroom left, and the
// render's own encode will take the rest.
func clippingOf(t Track, kind string) (string, float64, bool) {
	peaked := t.TruePeakDBTP != nil && *t.TruePeakDBTP >= TruePeakCeilingDBTP
	if t.Clips <= 0 && !peaked {
		return "", 0, false
	}

	what := trackNoun(t.ElementID, kind)
	var b strings.Builder
	switch {
	case t.Clips > 0:
		b.WriteString(fmt.Sprintf("%s distorts — it clips %d time%s", what, t.Clips, plural(t.Clips)))
		if t.ClipsFromS > 0 {
			b.WriteString(fmt.Sprintf(", first at %s", seconds(t.ClipsFromS)))
		}
	default:
		b.WriteString(fmt.Sprintf("%s has no headroom left", what))
	}
	if t.TruePeakDBTP != nil {
		b.WriteString(fmt.Sprintf(" (true peak %s dBTP", number(*t.TruePeakDBTP)))
		if t.LUFS != nil {
			b.WriteString(fmt.Sprintf(", %s LUFS", number(*t.LUFS)))
		}
		b.WriteString(")")
	}
	b.WriteString(". Re-record it quieter or turn the clip down.")

	at := t.ClipsFromS
	if at == 0 {
		at = t.FilmStartS
	}
	return b.String(), at, true
}

func mixMessage(voice, bed Track, headroom float64) string {
	voiceNoun := trackNoun(voice.ElementID, KindVoice)
	switch {
	case headroom < 0:
		return fmt.Sprintf(
			"%s is quieter than the music under it (%s LUFS against %s). Turn the music down under the words, or the voice up.",
			voiceNoun, number(*voice.LUFS), number(*bed.LUFS))
	default:
		return fmt.Sprintf(
			"%s is barely above the music under it (%s LUFS against %s). It wants about %.0f LU more to sit on top.",
			voiceNoun, number(*voice.LUFS), number(*bed.LUFS), VoiceHeadroomLU)
	}
}

// trackNoun is how a person would refer to this track: by what it is when the
// film says, and by its own id as well, because a film with two voiceovers
// needs to know WHICH one.
func trackNoun(elementID, kind string) string {
	switch kind {
	case KindVoice:
		return fmt.Sprintf("The voiceover “%s”", elementID)
	case KindMusic:
		return fmt.Sprintf("The music “%s”", elementID)
	case KindSound:
		return fmt.Sprintf("The sound effect “%s”", elementID)
	default:
		return fmt.Sprintf("The audio track “%s”", elementID)
	}
}

// seconds prints a film time the way the studio's timeline does.
func seconds(v float64) string { return fmt.Sprintf("%.1fs", v) }

// number drops a trailing ".0" so "-14" stays "-14" rather than becoming
// "-14.0" — the verb's own rendering, which is what a user comparing the
// warning with the verb's output will expect.
func number(v float64) string {
	s := fmt.Sprintf("%.1f", v)
	return strings.TrimSuffix(s, ".0")
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
