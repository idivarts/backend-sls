// Package hfaudio reads what the Hyperframes `audio` verb said about a film's
// sound, and turns it into findings a person can act on.
//
// ── Why a parser and not --json ───────────────────────────────────────────
// The verb takes `--json` and its JSON is richer than its text: placement,
// provenance, the whole onset list, the whole envelope. It is also unusable
// here. The verb service clips any output over MAX_OUTPUT = 32,768 characters
// and sets `truncated` (services/render-worker/src/verbs.ts), and on a TWO
// track, twelve-second dev film `audio --json` came back at 32,801 characters
// already truncated — the arrays scale with the length of the film, so the
// films this gate exists for are the ones whose JSON is least likely to
// arrive whole. The same call without `--json` was 839 characters.
//
// The text form is also already in the units this gate needs. Each track's
// header states its placement in FILM seconds, which is what makes a finding
// addressable ("the voiceover at 4.3s"), whereas the JSON reports a `timebase`
// of "file" with a separate `placement` block and leaves the arithmetic to the
// caller.
//
// ── What the verb prints ──────────────────────────────────────────────────
// One block per audio track, blank-line separated. Captured from
// trendly-be-dev-design_verbs against a real dev film:
//
//	.media/audio/bgm/bgm_001.wav #score  film 0.000–12.000, file from 0.000  music (0.9)
//	  onset 0.006  steepest 3.900  peak 5.378  tail end 12.000
//	  hits 0.020(0.26) 0.341(0.58) … +87
//	  loudness -12.8 LUFS, true peak -0.1 dBTP
//	  ▇▂▆▂▂▅▄▇▄▂█▇▇▆▂▇▄▇▇▄▃█▃▇▁▁▃▃▁▆▁█▇▇▆▂▇▄█▆▂▂▇▂▆▄▂▂
//
//	assets/voice/7d21fe46983b8e61.wav #vo  film 4.300–8.500, file from 0.000  sfx (0.65)
//	  …
//	  loudness -15.3 LUFS, true peak 0.1 dBTP, clips 26× from 6.720
//	  silent 4.300–4.566 7.332–7.683
//	  …
//
// Only the header, the `loudness` line and the `silent` line are read. The
// moments, the hit list and the sparkline are a diagnostic for a person and
// carry nothing this gate decides on, so they are skipped rather than parsed
// into fields nobody reads.
//
// ⚠️ The dashes in those ranges are EN DASHES (U+2013), not hyphens, and the
// clip count carries a MULTIPLICATION SIGN (U+00D7). A parser written against
// ASCII matches nothing at all — which is the whole failure mode a stdout
// parser has, and why this one is table-driven over captured output rather
// than over output somebody typed from memory.
package hfaudio

import (
	"strconv"
	"strings"
)

// Range is a span of film time, in seconds.
type Range struct {
	FromS float64 `json:"fromS"`
	ToS   float64 `json:"toS"`
}

// Track is one audio track of a film, as the verb measured it.
//
// The loudness numbers are pointers because "not reported" and "0" are
// different answers and this gate acts on both: a true peak of exactly 0 dBTP
// is a finding, and a track the verb could not measure must not be read as one
// sitting at 0.
type Track struct {
	// File is the path the verb printed, relative to the project.
	File string `json:"file"`
	// ElementID is the project's own id for this track, without the `#`.
	//
	// It is the join key to the design document's clips, which carry the
	// KIND of each element (voice, music, sound). The verb's own `music` /
	// `sfx` label is a guess from the signal and gets voiceovers wrong — on
	// two real dev films every voice track was labelled `sfx` — so the kind
	// is taken from the film and not from here.
	ElementID string `json:"elementId"`

	// FilmStartS and FilmEndS are where this track plays in the FILM.
	FilmStartS float64 `json:"filmStartS"`
	FilmEndS   float64 `json:"filmEndS"`

	// Role and RoleConfidence are the verb's signal-based guess. Kept for the
	// record, not acted on. See ElementID.
	Role           string  `json:"role,omitempty"`
	RoleConfidence float64 `json:"roleConfidence,omitempty"`

	// LUFS is integrated loudness; TruePeakDBTP is the true peak in dBTP.
	LUFS         *float64 `json:"lufs,omitempty"`
	TruePeakDBTP *float64 `json:"truePeakDbtp,omitempty"`

	// Clips is how many samples clipped, and ClipsFromS the film second of
	// the first one. Zero means the verb reported no clipping.
	Clips      int     `json:"clips,omitempty"`
	ClipsFromS float64 `json:"clipsFromS,omitempty"`

	// Silent are the stretches inside this track's own window that carry no
	// sound.
	Silent []Range `json:"silent,omitempty"`
}

// Overlaps reports whether two tracks are audible at the same time, which is
// what makes one "under" the other.
func (t Track) Overlaps(o Track) bool {
	return t.FilmStartS < o.FilmEndS && o.FilmStartS < t.FilmEndS
}

const (
	enDash = "–"
	times  = "×"
)

// Parse reads the verb's stdout.
//
// Unknown lines are skipped rather than failing the parse. The verb grows
// capabilities (`--only` lists nine of them) and a new diagnostic line
// appearing in a future pinned version must not take the gate offline — the
// three lines this reads have been stable since the shape was captured, and a
// track whose loudness line is missing simply carries no loudness.
//
// A header with no `#id` is skipped: without an element id a finding cannot
// name what the user should look at, and the film cannot say what kind of
// track it is.
func Parse(stdout string) []Track {
	var tracks []Track
	var cur *Track

	flush := func() {
		if cur != nil {
			tracks = append(tracks, *cur)
			cur = nil
		}
	}

	for _, raw := range strings.Split(stdout, "\n") {
		line := strings.TrimRight(raw, " \t\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		// Indentation is what separates a track's own lines from the next
		// track's header, and it is the verb's own convention (two spaces).
		indented := strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
		body := strings.TrimSpace(line)

		if !indented {
			flush()
			if t, ok := parseHeader(body); ok {
				cur = &t
			}
			continue
		}
		if cur == nil {
			continue
		}
		switch {
		case strings.HasPrefix(body, "loudness "):
			parseLoudness(cur, body)
		case strings.HasPrefix(body, "silent "):
			cur.Silent = parseRanges(strings.TrimPrefix(body, "silent "))
		}
	}
	flush()
	return tracks
}

// parseHeader reads
//
//	<file> #<id>  film <start>–<end>, file from <x>  <role> (<confidence>)
//
// The file path may contain spaces in principle, so the split is on the `#`
// that introduces the id rather than on whitespace. Everything after the id is
// optional: a header that states only a path and an id still names a track,
// and a track with no placement is reported with a zero window rather than
// dropped, because "the verb saw this and could not place it" is itself worth
// carrying.
func parseHeader(body string) (Track, bool) {
	hash := strings.Index(body, " #")
	if hash < 0 {
		return Track{}, false
	}
	t := Track{File: strings.TrimSpace(body[:hash])}
	if t.File == "" {
		return Track{}, false
	}

	rest := strings.TrimSpace(body[hash+2:])
	// The id runs to the first space; the rest of the header follows.
	id, tail := rest, ""
	if sp := strings.IndexAny(rest, " \t"); sp >= 0 {
		id, tail = rest[:sp], strings.TrimSpace(rest[sp:])
	}
	if id == "" {
		return Track{}, false
	}
	t.ElementID = id

	// "film 0.000–12.000" — the `, file from …` that may follow is a trim
	// point into the file and says nothing about where the track plays.
	if i := strings.Index(tail, "film "); i >= 0 {
		window := tail[i+len("film "):]
		if c := strings.IndexAny(window, ", \t"); c >= 0 {
			window = window[:c]
		}
		if from, to, ok := parseRange(window); ok {
			t.FilmStartS, t.FilmEndS = from, to
		}
	}

	// "music (0.9)" / "sfx (0.65)" — the last parenthesised number on the
	// line, with the word before it.
	if open := strings.LastIndex(tail, "("); open >= 0 {
		if close := strings.LastIndex(tail, ")"); close > open {
			if v, err := strconv.ParseFloat(strings.TrimSpace(tail[open+1:close]), 64); err == nil {
				t.RoleConfidence = v
				if fields := strings.Fields(strings.TrimSpace(tail[:open])); len(fields) > 0 {
					t.Role = fields[len(fields)-1]
				}
			}
		}
	}
	return t, true
}

// parseLoudness reads
//
//	loudness -12.8 LUFS, true peak -0.1 dBTP[, clips 26× from 6.720]
//
// Comma-separated, each part self-describing, which is why each is matched by
// its own prefix rather than by position. The verb prints "-14 LUFS" with no
// decimal when the value is whole, and "0 dBTP" for a peak at the ceiling —
// both appear in the captured output and both are real numbers, so neither may
// be treated as absent.
func parseLoudness(t *Track, body string) {
	for _, part := range strings.Split(body, ",") {
		part = strings.TrimSpace(part)
		switch {
		case strings.HasPrefix(part, "loudness "):
			if v, ok := parseUnit(part, "loudness ", "LUFS"); ok {
				t.LUFS = &v
			}
		case strings.HasPrefix(part, "true peak "):
			if v, ok := parseUnit(part, "true peak ", "dBTP"); ok {
				t.TruePeakDBTP = &v
			}
		case strings.HasPrefix(part, "clips "):
			// "clips 26× from 6.720"
			fields := strings.Fields(part)
			if len(fields) < 2 {
				continue
			}
			if n, err := strconv.Atoi(strings.TrimSuffix(fields[1], times)); err == nil {
				t.Clips = n
			}
			for i := 2; i+1 < len(fields); i++ {
				if fields[i] == "from" {
					if v, err := strconv.ParseFloat(fields[i+1], 64); err == nil {
						t.ClipsFromS = v
					}
					break
				}
			}
		}
	}
}

// parseUnit pulls the number out of "<prefix><number> <unit>".
func parseUnit(part, prefix, unit string) (float64, bool) {
	s := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(strings.TrimPrefix(part, prefix)), unit))
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// parseRanges reads space-separated "a–b" spans.
func parseRanges(s string) []Range {
	var out []Range
	for _, f := range strings.Fields(s) {
		if from, to, ok := parseRange(f); ok {
			out = append(out, Range{FromS: from, ToS: to})
		}
	}
	return out
}

// parseRange reads one "a–b" span. The separator is an en dash; a hyphen is
// accepted too, because a number may be negative and a future version printing
// ASCII should not silently stop being understood.
func parseRange(s string) (float64, float64, bool) {
	s = strings.TrimSpace(s)
	i := strings.Index(s, enDash)
	width := len(enDash)
	if i < 0 {
		// Skip a leading sign when looking for a hyphen separator.
		if j := strings.IndexByte(s[1:], '-'); j >= 0 {
			i, width = j+1, 1
		}
	}
	if i <= 0 {
		return 0, 0, false
	}
	from, err1 := strconv.ParseFloat(strings.TrimSpace(s[:i]), 64)
	to, err2 := strconv.ParseFloat(strings.TrimSpace(s[i+width:]), 64)
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return from, to, true
}
