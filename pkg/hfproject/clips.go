package hfproject

// What is on the timeline.
//
// ── Why this exists when Scene already did ───────────────────────────────
// `Scene` reads elements carrying `data-scene`, which is the spine of a film
// and nothing else. A reel with music, two voiceovers, a photograph and two
// caption tracks has one scene row and five invisible things, which is
// exactly how the timeline came to be "completely useless": it was drawing
// everything it had ever been given.
//
// ── The contract is theirs, not ours ─────────────────────────────────────
// Hyperframes' composition contract already names the attributes:
//
//	data-start         when it begins
//	data-duration      how long it lasts
//	data-track-index   WHICH ROW it sits on   ← we never wrote this
//	data-end           derived
//	data-layer         the older spelling of the track
//
// Their `timeline` command reads and mutates exactly that, and `Scene` has
// parsed `data-track-index` into `TrackIndex` since Phase 1. Every value is
// zero because no film we write sets it. So this is not a new model; it is
// finally reading the one that was always there, over every timed element
// rather than over scenes alone.
//
// ── Why a parser and not another regex ───────────────────────────────────
// Scene's regex scans start tags, which is survivable for one attribute on
// one kind of element. A clip needs the tag name, several attributes and the
// element's own words, and `pkg/hfedit` already tokenises the document
// properly for the inspector. Phase 13 settled this argument once: regex
// over HTML works for a month and then quietly corrupts someone's design.

import (
	"encoding/json"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/idivarts/backend-sls/pkg/hfedit"
)

// Clip is one thing on the timeline.
type Clip struct {
	// ElementID is how an edit addresses it. A clip without one cannot be
	// moved, so it is not reported.
	ElementID string `json:"elementId" firestore:"elementId"`

	// Kind is what it is, in the user's terms: scene, voice, music, sound,
	// image, video, captions.
	Kind string `json:"kind" firestore:"kind"`

	// TrackIndex is the row. Authored where the film says so, inferred from
	// the kind where it does not — see trackFor.
	TrackIndex int `json:"trackIndex" firestore:"trackIndex"`

	// Authored records whether the film SAID which row this is on, so the
	// app can tell a deliberate layout from a guess, and so a later pass
	// can stamp the guesses in rather than re-deriving them for ever.
	Authored bool `json:"authored,omitempty" firestore:"authored,omitempty"`

	StartMs    int `json:"startMs" firestore:"startMs"`
	DurationMs int `json:"durationMs" firestore:"durationMs"`

	// Label is what the row shows: a scene's name, a file's basename, the
	// first few words of a line.
	Label string `json:"label,omitempty" firestore:"label,omitempty"`

	// Src is the file behind it, where it has one.
	Src string `json:"src,omitempty" firestore:"src,omitempty"`

	// MediaStartMs is how far INTO the source file this clip begins — the
	// trim point, `data-media-start`. Not a position on the timeline: a
	// clip at StartMs 4000 with MediaStartMs 2000 appears four seconds in
	// and plays the file from its second second.
	MediaStartMs int `json:"mediaStartMs,omitempty" firestore:"mediaStartMs,omitempty"`

	// Volume is `data-volume`: the clip's gain, where 1 is 0 dB, 0 is
	// silence and the renderer boosts to 3.98 (+12 dB).
	//
	// ⚠️ A POINTER because 0 is a real answer. The contract says plainly
	// that `data-volume="0"` is silence, so a plain float64 would store an
	// explicitly muted bed and a bed that never set a gain as the same
	// zero — and `omitempty` would then drop both, leaving the app to read
	// the deliberate mute as "unsaid" and draw it at full level. nil means
	// the film did not say, which readers take as 1.
	Volume *float64 `json:"volume,omitempty" firestore:"volume,omitempty"`

	// FadeInMs and FadeOutMs are the clip-edge fades, `data-fade-in` and
	// `data-fade-out`. Linear ramps anchored to this clip's own ends, which
	// is why they are durations and not positions.
	FadeInMs  int `json:"fadeInMs,omitempty" firestore:"fadeInMs,omitempty"`
	FadeOutMs int `json:"fadeOutMs,omitempty" firestore:"fadeOutMs,omitempty"`

	// VolumeLane is the `data-automation` volume envelope, in the order it
	// plays — what makes a music bed duck under a voiceover. Empty when the
	// film has no lane on this clip.
	//
	// ⚠️ A SUMMARY, not the authority. The renderer allows 512 points a
	// lane; this keeps at most maxLanePointsPerClip of them, and
	// maxLanePointsPerFilm across the film (see why at each), so a
	// hand-drawn envelope is drawn approximately. Anything that needs the
	// true shape reads the document.
	VolumeLane []VolumePoint `json:"volumeLane,omitempty" firestore:"volumeLane,omitempty"`

	// CompositionSrc is the nested composition this clip plays, for a clip
	// whose kind is ClipComposition.
	CompositionSrc string `json:"compositionSrc,omitempty" firestore:"compositionSrc,omitempty"`

	// Pending is true when this clip is on the timeline and the film cannot
	// play it yet: media that was asked for and not fetched, or a caption
	// track declared with no words in it.
	//
	// ⚠️ Written here so the rule lives in ONE place. It was spelled out
	// three times — unresolvedMedia in hyperframes_tools.go, pendingMedia in
	// design_studio_chat.go, and the worker's own detection — and the copies
	// did not agree: none of them counted a caption track, so a caption-only
	// edit queued no preparation at all and the words were never built. The
	// model reported the captions added, truthfully as far as it could tell,
	// over a film that showed none.
	Pending bool `json:"pending,omitempty" firestore:"pending,omitempty"`
}

// VolumePoint is one point on a clip's volume envelope.
//
// `t` in the renderer's JSON is seconds from the start of the CLIP, not of
// the composition, and is kept that way here: an envelope that moved when
// the clip moved would have to be rewritten on every drag.
type VolumePoint struct {
	Ms    int     `json:"ms" firestore:"ms"`
	Value float64 `json:"v" firestore:"v"`
}

// Track kinds, in the order they are drawn. The order is the point: the
// spine on top, then what you see, then what you hear, then the words over
// the top.
const (
	ClipScene    = "scene"
	ClipVideo    = "video"
	ClipImage    = "image"
	ClipVoice    = "voice"
	ClipMusic    = "music"
	ClipSound    = "sound"
	ClipCaptions = "captions"

	// ClipComposition is another composition played as one clip — the
	// "a design is one clip" primitive, `data-composition-src`. It draws on
	// the picture row because that is what it is: a rectangle of film.
	ClipComposition = "composition"
)

// defaultTrack is the row a clip sits on when the film does not say.
//
// ── The read-time fallback the plan asked for ────────────────────────────
// Authoring will set data-track-index from now on, but every film written
// before today has none, and a timeline that drew all of them on row 0
// would be the same useless timeline with extra steps. So a kind implies a
// row, and an authored value overrides it.
var defaultTrack = map[string]int{
	ClipScene:       0,
	ClipVideo:       1,
	ClipImage:       1,
	ClipComposition: 1,
	ClipVoice:       2,
	ClipMusic:       3,
	ClipSound:       3,
	ClipCaptions:    4,
}

// DefaultTrackFor is the row a kind of media belongs on.
//
// Exported because whatever WRITES media into a film should put it on the
// same row this would have inferred for it — otherwise the attribute and
// the fallback disagree, and a clip jumps rows the first time someone
// edits the film.
//
// The argument is a media-use type (image, icon, logo, bgm, sfx, voice) or
// a clip kind; anything unknown lands on the media row, which is the one a
// person expects a new picture on.
func DefaultTrackFor(kind string) int {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "voice":
		return defaultTrack[ClipVoice]
	case "bgm", "music":
		return defaultTrack[ClipMusic]
	case "sfx", "sound":
		return defaultTrack[ClipSound]
	case ClipScene:
		return defaultTrack[ClipScene]
	case ClipCaptions:
		return defaultTrack[ClipCaptions]
	}
	return defaultTrack[ClipImage]
}

// maxClips bounds what one film reports.
//
// ── Why this number and not a round 200 ──────────────────────────────────
// The clip list is stored on the design document AND on each of the ten
// kept revisions, so the real cost is eleven copies. At roughly 200 bytes a
// clip, 200 clips would be some 440KB of a document with a hard 1MB ceiling
// — shared with the scenes, the preview frames and everything else on it,
// and a document over the ceiling fails EVERY write to the design rather
// than merely drawing a wrong timeline. 80 is well past any film a person
// reads as rows and leaves the document an order of magnitude of headroom.
const maxClips = 80

// maxLabel keeps a row's name to something that fits on it.
const maxLabel = 48

// Clips reads every timed thing in the film, in the order it plays.
//
// ── What is deliberately NOT a clip ──────────────────────────────────────
// The headlines and paragraphs inside a scene. They are timed, they are
// addressable, and putting each on the timeline would give a three-scene
// reel thirty rows. The layer tree already shows them, which is the right
// place for structure inside a scene; the timeline is for the things a
// person drags around — the scenes, the media and the captions.
func Clips(index string) []Clip {
	out := make([]Clip, 0, 8)
	scenes := sceneWindows(index)
	laneBudget := maxLanePointsPerFilm

	for _, el := range hfedit.FindAll(index, func(e hfedit.Element) bool {
		if e.Attrs["id"] == "" {
			return false
		}
		if _, isScene := e.Attrs["data-scene"]; isScene {
			return true
		}
		// ⚠️ Before the wrapper skip, not after. The ROOT carries
		// data-composition-id and is the film itself rather than a clip in
		// it; a NESTED composition carries data-composition-src and is a
		// clip. An element can hold both — a nested composition with its own
		// id — and testing the wrapper first would drop exactly the clip
		// this phase exists to draw.
		if strings.TrimSpace(e.Attrs["data-composition-src"]) != "" {
			return true
		}
		if _, isRoot := e.Attrs["data-composition-id"]; isRoot {
			return false
		}
		return clipKind(e) != ""
	}) {
		kind := clipKind(el)
		if kind == "" {
			continue
		}
		track, authored := trackFor(el, kind)
		c := Clip{
			ElementID:      el.Attrs["id"],
			Kind:           kind,
			TrackIndex:     track,
			Authored:       authored,
			StartMs:        msOf(el.Attrs["data-start"]),
			DurationMs:     durationOf(el),
			Src:            strings.TrimSpace(el.Attrs["src"]),
			MediaStartMs:   msOf(el.Attrs["data-media-start"]),
			Volume:         gainOf(el.Attrs["data-volume"]),
			FadeInMs:       msOf(el.Attrs["data-fade-in"]),
			FadeOutMs:      msOf(el.Attrs["data-fade-out"]),
			VolumeLane:     volumeLane(el.Attrs["data-automation"], &laneBudget),
			CompositionSrc: strings.TrimSpace(el.Attrs["data-composition-src"]),
			Pending:        pendingClip(index, el, kind),
		}
		inherit(&c, el, scenes)
		c.Label = labelFor(index, el, kind, c.Src)
		out = append(out, c)
		if len(out) >= maxClips {
			break
		}
	}

	// By track, then by time: the order a row is drawn in, so the app can
	// walk the list once.
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].TrackIndex != out[j].TrackIndex {
			return out[i].TrackIndex < out[j].TrackIndex
		}
		return out[i].StartMs < out[j].StartMs
	})
	return out
}

// clipKind says what an element is, or "" when it is not a clip.
func clipKind(el hfedit.Element) string {
	if _, isScene := el.Attrs["data-scene"]; isScene {
		return ClipScene
	}
	for _, c := range strings.Fields(el.Attrs["class"]) {
		if c == "caption-track" {
			return ClipCaptions
		}
	}
	if _, isCaptions := el.Attrs["data-captions"]; isCaptions {
		return ClipCaptions
	}

	if strings.TrimSpace(el.Attrs["data-composition-src"]) != "" {
		return ClipComposition
	}

	// A media element says what it is twice: by tag, and — while it is
	// still a declaration — by data-media. The declaration is the better
	// answer, because an <audio> is music or a voiceover and the tag
	// cannot tell you which.
	if kind := kindForMediaType(strings.TrimSpace(el.Attrs["data-media"])); kind != "" {
		return kind
	}
	// ── A film that carries its own command says its type inside it ─────
	// Phase 21b: `data-media-args` replaced `data-media`, so the `--type` in
	// the command is where the answer is now. Without this an <audio> asking
	// for a sound effect drew on the MUSIC row, because the tag fallback
	// below cannot tell a sound from a soundtrack.
	if kind := kindForMediaType(mediaArgType(el.Attrs["data-media-args"])); kind != "" {
		return kind
	}

	switch strings.ToLower(el.TagName) {
	case "audio":
		// A resolved voiceover keeps data-media="voice", so anything left
		// here is a track rather than a line. Checked after the
		// declaration above for exactly that reason.
		return ClipMusic
	case "video":
		return ClipVideo
	case "img":
		return ClipImage
	}
	return ""
}

// durationOf is how long a clip lasts.
//
// data-duration where the film gives one, and data-end minus data-start
// where it gives that instead — both are in the composition contract, and a
// clip reported as zero-length draws as a bar with no width, which looks
// like a bug in the timeline rather than in the film.
func durationOf(el hfedit.Element) int {
	if d := msOf(el.Attrs["data-duration"]); d > 0 {
		return d
	}
	if end := msOf(el.Attrs["data-end"]); end > 0 {
		if d := end - msOf(el.Attrs["data-start"]); d > 0 {
			return d
		}
	}
	return 0
}

// trackFor returns the row and whether the film said so.
func trackFor(el hfedit.Element, kind string) (int, bool) {
	for _, name := range []string{"data-track-index", "data-layer"} {
		raw := strings.TrimSpace(el.Attrs[name])
		if raw == "" {
			continue
		}
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			return n, true
		}
	}
	return defaultTrack[kind], false
}

// labelFor is what the clip's row shows.
func labelFor(index string, el hfedit.Element, kind, src string) string {
	// A scene is known by the name its author gave it.
	if kind == ClipScene {
		if n := strings.TrimSpace(el.Attrs["data-scene"]); n != "" {
			return shorten(n)
		}
		return shorten(el.Attrs["id"])
	}
	// A nested composition is known by the file it plays. Its path is in
	// data-composition-src, not src, so without this it fell through to
	// the element id — and "intro-comp" on a row says less than
	// "intro.html", which is a thing the user can go and open.
	if kind == ClipComposition {
		if nested := strings.TrimSpace(el.Attrs["data-composition-src"]); nested != "" {
			return shorten(path.Base(nested))
		}
	}
	// A voiceover is known by what it says, which is the one label a
	// person can tell two of them apart by.
	if words := strings.TrimSpace(el.Attrs["data-media-intent"]); words != "" {
		return shorten(words)
	}
	// ⚠️ And by what it says AFTER the resolver has been through it. The
	// resolver does not leave the declaration in place: it replaces
	// data-media/data-media-intent with what it ran (data-media-args) and
	// what it got (src, data-media-resolved). So a resolved element has no
	// data-media-intent at all, and the intent has to be read back out of
	// the command.
	//
	// Without this, re-deriving a timeline after resolution labelled a
	// voiceover by its hash filename: the row that had said "Slow-steeped,
	// smooth, and never bitter" came back as 7d21fe46983b8e61.wav. That is
	// a worse label than the one above it on every count, and it is the
	// label the user sees on a finished film rather than a half-made one.
	if words := intentFromArgs(el.Attrs["data-media-args-used"], el.Attrs["data-media-args"]); words != "" {
		return shorten(words)
	}
	// Then the file, which is at least real.
	if src != "" {
		return shorten(path.Base(src))
	}
	// A caption track is known by its words.
	if kind == ClipCaptions {
		if text := strings.TrimSpace(collapse(innerTextOf(index, el))); text != "" {
			return shorten(text)
		}
	}
	return shorten(el.Attrs["id"])
}

// intentFromArgs reads --intent out of a media command the film carries, in
// the order given, and answers with the first one that has it.
//
// The attributes hold the command as a JSON array of arguments —
// ["resolve","--type","voice","--intent","…"] — which is the form
// mediaArgsAttr writes precisely because an intent almost always contains a
// comma or a space and the array is the only form where neither is lost.
//
// data-media-args-used comes first because it is what the resolver ACTUALLY
// ran; data-media-args is what the film asked for, which is the same intent
// in every ordinary case and the right fallback for a film the resolver has
// not touched yet.
//
// Anything unparseable is skipped rather than reported. This feeds a label on
// a timeline row: a film whose command attribute is malformed should get a
// less useful name, not fail to parse.
func intentFromArgs(raws ...string) string {
	for _, raw := range raws {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		var args []string
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			continue
		}
		for i, a := range args {
			// Both spellings the CLI accepts. --intent=… is not what
			// mediaArgsAttr writes, but it is what a hand-written film or a
			// model following the contract loosely may carry, and reading
			// only one of the two would silently ignore the other.
			if a == "--intent" && i+1 < len(args) {
				if v := strings.TrimSpace(args[i+1]); v != "" {
					return v
				}
			}
			if v, ok := strings.CutPrefix(a, "--intent="); ok {
				if v = strings.TrimSpace(v); v != "" {
					return v
				}
			}
		}
	}
	return ""
}

// pendingClip is whether the film is still waiting for this clip's content.
//
// Two ways to be waiting, and the second is the one that was missing:
//
//   - MEDIA that was declared and not fetched. A kind that needs a file,
//     with no file behind it.
//   - A CAPTION TRACK with no words. It is declared by data-captions (or by
//     the caption-track class) and filled in by the prepare job from the
//     voiceover's transcript, so one with empty content has not been built.
//     Counted by its CONTENT and not by its label, because labelFor falls
//     back to the element id — which makes an empty track look identical to
//     a full one from the outside.
func pendingClip(index string, el hfedit.Element, kind string) bool {
	switch kind {
	case ClipVideo, ClipImage, ClipVoice, ClipMusic, ClipSound:
		return strings.TrimSpace(el.Attrs["src"]) == ""
	case ClipCaptions:
		return strings.TrimSpace(collapse(innerTextOf(index, el))) == ""
	}
	return false
}

// kindForMediaType is the timeline row a declared media type belongs on, or
// "" when the type says nothing.
//
// Both vocabularies, because both are real: the `resolve` types a film has
// always been able to ask for, and the `generate` types Phase 21b reaches —
// `lipsync`, `cutout` and `music` had no mapping here at all, so a film
// generating a music bed drew it as a voiceover.
func kindForMediaType(mediaType string) string {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "voice":
		return ClipVoice
	case "bgm", "music":
		return ClipMusic
	case "sfx":
		return ClipSound
	case "image", "icon", "logo":
		return ClipImage
	case "avatar", "video", "lipsync", "cutout":
		// A talking photograph is a video clip, on the video row: the
		// declaration produces an mp4, not a still.
		return ClipVideo
	}
	return ""
}

// mediaArgType is the --type a written command asks for, or "".
//
// Deliberately a SCAN of the attribute's value, not a parse of it, and not a
// regex: this file's header rules regex out, and it is right to — though the
// hazard there is regex over the DOCUMENT, and this only ever sees one
// attribute value that hfedit has already isolated.
//
// A scan is enough because of what the answer is used for. The worker is what
// validates and runs the command (media-command.ts); this is only choosing
// which ROW to draw the clip on. A row guessed wrong is cosmetic; a parser
// here that disagreed with the worker's would be a real fault, so this does
// not try to be one.
//
// Handles every spelling the attribute can hold — the JSON array
// ["generate","--type","avatar",…], the command line --type avatar, and
// --type=avatar — by finding the flag and taking the next run of name
// characters after it.
func mediaArgType(args string) string {
	rest := args
	for {
		i := strings.Index(rest, "--type")
		if i < 0 {
			return ""
		}
		rest = rest[i+len("--type"):]
		// Step over whatever separates the flag from its value: a quote, an
		// equals sign, a comma, whitespace, a colon.
		value := strings.TrimLeft(rest, "\"' \t\r\n,=:")
		// Then the value itself, which is a plain name or nothing. It must
		// START with a letter: otherwise `--type --json` reads `--json` as the
		// type, because a dash is legal inside a name but never begins one.
		end := 0
		if len(value) > 0 && isTypeLetter(value[0]) {
			for end < len(value) && isTypeChar(value[end]) {
				end++
			}
		}
		if end > 0 {
			return value[:end]
		}
		// `--type` with no value after it: keep looking, in case the command
		// says it twice and the second one is real.
	}
}

// isTypeLetter is what a media type name may BEGIN with.
func isTypeLetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// isTypeChar is what a media type name may contain.
func isTypeChar(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	case c == '-' || c == '_':
		return true
	}
	return false
}

// innerTextOf is the element's content with its tags removed.
func innerTextOf(index string, el hfedit.Element) string {
	if !el.HasChildren() || el.End > len(index) {
		return ""
	}
	inner := index[el.TagEnd : el.End-len("</"+el.TagName+">")]
	var b strings.Builder
	depth := 0
	for i := 0; i < len(inner); i++ {
		switch inner[i] {
		case '<':
			depth++
		case '>':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 {
				b.WriteByte(inner[i])
			}
		}
	}
	return b.String()
}

func collapse(s string) string { return strings.Join(strings.Fields(s), " ") }

func shorten(s string) string {
	s = collapse(s)
	if len(s) <= maxLabel {
		return s
	}
	return s[:maxLabel-1] + "…"
}

// msOf reads a seconds attribute as milliseconds.
func msOf(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0
	}
	return int(f*1000 + 0.5)
}

// ── Timing a nested element does not state ──────────────────────────────
//
// ⚠️ This is the fix for a real defect, not a nicety. A film whose scene
// holds an <img> with no timing of its own reported that image as
// `@0+0` — zero start, zero duration — and the timeline drew it as a bar
// with no width: present in the data, impossible to grab, select or
// retime. Found on a dev film with three icon clips, every one of them
// invisible on the row it was supposed to be on.
//
// The renderer's own rule is that an element inside a timed scene is
// visible for that scene unless it says otherwise, so the timeline must
// say the same thing. The scene's window is a FALLBACK: anything the
// element states for itself wins, and an element outside every scene is
// left exactly as it was.

// maxLanePointsPerClip is the shape kept for one clip's volume envelope.
//
// The renderer allows 512 points a lane. Keeping them would be the whole
// document: this list is stored on the design AND on each of the ten kept
// revisions (see maxClips), so a point costs eleven copies of itself. A
// dozen points draw a duck, a ramp and a hold, which is every envelope a
// person makes by asking for one.
const maxLanePointsPerClip = 12

// maxLanePointsPerFilm bounds the whole film, because the per-clip cap
// alone still allows eighty capped lanes.
const maxLanePointsPerFilm = 64

// sceneWindow is where a scene sits in the document and in time.
type sceneWindow struct {
	start, end int // byte offsets of the element
	startMs    int
	durationMs int
}

// sceneWindows is every scene in the film, for the fallback above.
func sceneWindows(index string) []sceneWindow {
	var out []sceneWindow
	for _, el := range hfedit.FindAll(index, func(e hfedit.Element) bool {
		_, isScene := e.Attrs["data-scene"]
		return isScene
	}) {
		out = append(out, sceneWindow{
			start:      el.Start,
			end:        el.End,
			startMs:    msOf(el.Attrs["data-start"]),
			durationMs: durationOf(el),
		})
	}
	return out
}

// enclosing is the INNERMOST scene containing the element, or nil.
//
// Innermost rather than first, because scenes can nest and the nearest one
// is the one whose window actually governs what is drawn.
func enclosing(scenes []sceneWindow, el hfedit.Element) *sceneWindow {
	var best *sceneWindow
	for i := range scenes {
		s := &scenes[i]
		if el.Start <= s.start || el.Start >= s.end {
			continue
		}
		if best == nil || s.start > best.start {
			best = s
		}
	}
	return best
}

// inherit fills in timing the element did not state from its scene.
func inherit(c *Clip, el hfedit.Element, scenes []sceneWindow) {
	if c.Kind == ClipScene {
		return
	}
	// Stated for itself: nothing to inherit. Checked on the ATTRIBUTES and
	// not on the parsed values, because `data-start="0"` is a real answer
	// and a zero that means "the film said zero" must not be overwritten.
	saysStart := strings.TrimSpace(el.Attrs["data-start"]) != ""
	saysDuration := strings.TrimSpace(el.Attrs["data-duration"]) != ""
	saysEnd := strings.TrimSpace(el.Attrs["data-end"]) != ""
	if saysStart && (saysDuration || saysEnd) {
		return
	}
	scene := enclosing(scenes, el)
	if scene == nil || scene.durationMs <= 0 {
		return
	}

	// ⚠️ data-end is ABSOLUTE, so a clip that states its end and not its
	// start has already had its length measured from zero by durationOf.
	// Moving the start without re-measuring runs the bar past the end the
	// film states — a scene at 3s holding `data-end="5"` drew 3s→8s.
	if !saysStart && saysEnd && !saysDuration {
		end := msOf(el.Attrs["data-end"])
		if end <= scene.startMs {
			// The film ends this clip before the scene holding it begins.
			// Contradictory, and not ours to resolve: leave it as written
			// rather than invent a window for it.
			return
		}
		c.StartMs = scene.startMs
		c.DurationMs = end - scene.startMs
		return
	}

	if !saysStart {
		c.StartMs = scene.startMs
	}
	if !saysDuration && !saysEnd {
		// To the end of the scene, so a clip that states only its start
		// still runs out with the scene rather than for the scene's whole
		// length from a later beginning.
		if d := scene.startMs + scene.durationMs - c.StartMs; d > 0 {
			c.DurationMs = d
		}
	}
}

// gainOf reads data-volume, or nil where the film does not say.
//
// nil rather than 0 because 0 is silence and the two must stay apart — see
// Clip.Volume. A negative value is nonsense and reads as unsaid; the
// renderer's ceiling is 3.98, and a number above it is kept as written
// rather than clamped here, because this reports what the film says and
// the renderer is what decides what to do with it.
func gainOf(raw string) *float64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || f < 0 {
		return nil
	}
	return &f
}

// automation is the shape of data-automation, as the renderer documents it.
type automation struct {
	Lanes []struct {
		Target string `json:"target"`
		Points []struct {
			T float64 `json:"t"`
			V float64 `json:"v"`
		} `json:"points"`
	} `json:"lanes"`
}

// volumeLane is the clip's volume envelope, capped, or nil.
//
// Only the `volume` target: `rate` and `fx.*` lanes are real and are not
// drawn on a timeline, so reporting them would cost document bytes for
// something nothing reads. budget is decremented in place so one film
// cannot spend the document on envelopes.
func volumeLane(raw string, budget *int) []VolumePoint {
	raw = strings.TrimSpace(raw)
	if raw == "" || *budget <= 0 {
		return nil
	}
	var a automation
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		// Malformed automation is the renderer's problem to report, not a
		// reason to drop the clip off the timeline.
		return nil
	}
	var out []VolumePoint
	for _, lane := range a.Lanes {
		if !strings.EqualFold(strings.TrimSpace(lane.Target), "volume") {
			continue
		}
		for _, pt := range lane.Points {
			if len(out) >= maxLanePointsPerClip || *budget <= 0 {
				break
			}
			out = append(out, VolumePoint{Ms: int(pt.T*1000 + 0.5), Value: pt.V})
			*budget--
		}
		// One volume lane is what the contract describes; a second would be
		// two envelopes on one parameter, which the renderer does not mix.
		break
	}
	return out
}
