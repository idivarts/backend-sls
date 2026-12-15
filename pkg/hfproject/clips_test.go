package hfproject

import (
	"strconv"
	"strings"
	"testing"
)

// A reel exactly like the ones dev is making: two scenes, a photograph,
// music, two voiceovers and two caption tracks. Before this, its timeline
// drew two rows and hid the other six things.
const reel = `<!doctype html>
<html><body>
  <div id="root" data-composition-id="main" data-duration="9">
    <audio id="bgm" data-media="bgm" data-media-intent="warm lo-fi beats"
           data-media-resolved=".media/audio/bgm/bgm_001.wav" src=".media/audio/bgm/bgm_001.wav"
           data-start="0" data-duration="9"></audio>
    <audio id="vo-1" data-media="voice" data-media-intent="Hit the 2 PM wall? Not any more."
           src="assets/voice/a.wav" data-start="0.2" data-duration="4"></audio>
    <section id="scene-hook" data-scene="hook" data-start="0" data-duration="5">
      <h1 id="hook-title" class="clip" data-start="0.2" data-duration="4">Hit the 2 PM wall?</h1>
      <p id="hook-sub" class="clip" data-start="1" data-duration="3">Cold brew, no sugar</p>
      <img id="shot" class="clip" src=".media/images/image_001.jpg" data-start="0" data-duration="5" />
    </section>
    <div id="captions-1" class="caption-track" data-captions="vo-1" data-start="0.2" data-duration="4"><span
      class="clip" data-start="0.2" data-duration="0.3">Hit</span></div>
    <section id="scene-outro" data-scene="outro" data-start="5" data-duration="4">
      <h1 id="outro-title" class="clip" data-start="5" data-duration="4">Fuel your focus</h1>
    </section>
  </div>
  <script>gsap.timeline();</script>
</body></html>`

func byID(cs []Clip, id string) (Clip, bool) {
	for _, c := range cs {
		if c.ElementID == id {
			return c, true
		}
	}
	return Clip{}, false
}

func TestClipsFindsEverythingOnTheTimeline(t *testing.T) {
	cs := Clips(reel)
	want := map[string]string{
		"scene-hook":  ClipScene,
		"scene-outro": ClipScene,
		"shot":        ClipImage,
		"bgm":         ClipMusic,
		"vo-1":        ClipVoice,
		"captions-1":  ClipCaptions,
	}
	for id, kind := range want {
		c, ok := byID(cs, id)
		if !ok {
			t.Fatalf("%s is not on the timeline", id)
		}
		if c.Kind != kind {
			t.Fatalf("%s reads as %q, want %q", id, c.Kind, kind)
		}
	}
	if len(cs) != len(want) {
		t.Fatalf("got %d clips, want %d: %+v", len(cs), len(want), cs)
	}
}

// Headlines are timed and addressable and still not clips: a three-scene
// reel would otherwise have thirty rows. The layer tree shows them.
func TestTextInsideASceneIsNotAClip(t *testing.T) {
	for _, id := range []string{"hook-title", "hook-sub", "outro-title", "root"} {
		if _, ok := byID(Clips(reel), id); ok {
			t.Fatalf("%s is on the timeline", id)
		}
	}
}

// The read-time fallback: a film that never declared a track still draws
// sensibly, because a kind implies a row.
func TestTracksAreInferredWhenTheFilmDoesNotSay(t *testing.T) {
	cs := Clips(reel)
	for id, track := range map[string]int{
		"scene-hook": 0, "scene-outro": 0,
		"shot": 1, "vo-1": 2, "bgm": 3, "captions-1": 4,
	} {
		c, _ := byID(cs, id)
		if c.TrackIndex != track {
			t.Fatalf("%s is on row %d, want %d", id, c.TrackIndex, track)
		}
		if c.Authored {
			t.Fatalf("%s claims the film declared its row", id)
		}
	}
}

func TestAnAuthoredTrackWins(t *testing.T) {
	film := `<div id="root" data-composition-id="main" data-duration="3">
	  <audio id="bgm" data-media="bgm" data-track-index="7" src="a.wav" data-start="0" data-duration="3"></audio>
	  <audio id="old" data-media="sfx" data-layer="5" src="b.wav" data-start="0" data-duration="1"></audio>
	</div>`
	cs := Clips(film)
	c, _ := byID(cs, "bgm")
	if c.TrackIndex != 7 || !c.Authored {
		t.Fatalf("authored track ignored: %+v", c)
	}
	// data-layer is the older spelling of the same thing.
	o, _ := byID(cs, "old")
	if o.TrackIndex != 5 || !o.Authored {
		t.Fatalf("legacy data-layer ignored: %+v", o)
	}
}

func TestClipsCarryTimingAndAReadableLabel(t *testing.T) {
	cs := Clips(reel)
	vo, _ := byID(cs, "vo-1")
	if vo.StartMs != 200 || vo.DurationMs != 4000 {
		t.Fatalf("voice timing is %d/%d", vo.StartMs, vo.DurationMs)
	}
	// A voiceover is known by what it says — the only way to tell two of
	// them apart at a glance.
	if vo.Label != "Hit the 2 PM wall? Not any more." {
		t.Fatalf("voice label is %q", vo.Label)
	}
	scene, _ := byID(cs, "scene-hook")
	if scene.Label != "hook" {
		t.Fatalf("scene label is %q", scene.Label)
	}
	// Music has no words, so its file is the next most honest thing.
	music, _ := byID(cs, "bgm")
	if music.Label != "warm lo-fi beats" {
		t.Fatalf("music label is %q", music.Label)
	}
	shot, _ := byID(cs, "shot")
	if shot.Label != "image_001.jpg" {
		t.Fatalf("image label is %q", shot.Label)
	}
}

func TestClipsComeBackByTrackThenTime(t *testing.T) {
	cs := Clips(reel)
	for i := 1; i < len(cs); i++ {
		a, b := cs[i-1], cs[i]
		if a.TrackIndex > b.TrackIndex {
			t.Fatalf("row %d came after row %d", b.TrackIndex, a.TrackIndex)
		}
		if a.TrackIndex == b.TrackIndex && a.StartMs > b.StartMs {
			t.Fatalf("on row %d, %dms came after %dms", a.TrackIndex, b.StartMs, a.StartMs)
		}
	}
}

// An element with no id cannot be addressed by an edit, so offering it on
// a timeline someone drags things around on would be a lie.
func TestAClipWithoutAnIdIsNotReported(t *testing.T) {
	film := `<div id="root" data-composition-id="main" data-duration="3">
	  <audio data-media="bgm" src="a.wav" data-start="0" data-duration="3"></audio>
	</div>`
	if cs := Clips(film); len(cs) != 0 {
		t.Fatalf("reported %+v", cs)
	}
}

func TestAProjectCarriesItsClips(t *testing.T) {
	p, err := Build([]File{{Path: "index.html", Content: reel}})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Clips) != 6 {
		t.Fatalf("project carries %d clips", len(p.Clips))
	}
	if len(p.Scenes) != 2 {
		t.Fatalf("scenes changed: %d", len(p.Scenes))
	}
}

// A clip timed with data-end rather than data-duration still has a length.
//
// Both spellings are in the composition contract. A clip reported as
// zero-length draws as a bar with no width, which reads as a broken
// timeline rather than as a film that chose the other attribute.
func TestClipsReadDataEnd(t *testing.T) {
	const doc = `<div id="root" data-composition-id="reel">
       <section id="s1" class="clip" data-scene="hook" data-start="0" data-end="3"></section>
       <audio id="score" class="clip" src="a.wav" data-start="1" data-end="0.5"></audio>
     </div>`

	byID := map[string]Clip{}
	for _, c := range Clips(doc) {
		byID[c.ElementID] = c
	}
	if got := byID["s1"].DurationMs; got != 3000 {
		t.Fatalf("data-end should give the scene a length: got %d, want 3000", got)
	}
	// An end BEFORE the start is not a length. Reported as zero rather than
	// as a negative, which would draw a bar running backwards.
	if got := byID["score"].DurationMs; got != 0 {
		t.Fatalf("an end before the start is no length: got %d, want 0", got)
	}
}

// A placed voiceover file is a voiceover, not music.
//
// The one pair the tag cannot tell apart, which is why media.go writes
// data-media alongside the file it resolved.
func TestClipsPlacedVoiceIsNotMusic(t *testing.T) {
	const doc = `<div id="root" data-composition-id="reel">
       <section id="s1" class="clip" data-scene="hook" data-start="0" data-duration="3">
         <audio id="vo" class="clip" data-media="voice" src="v.wav"
                data-media-resolved="v.wav" data-track-index="2"
                data-start="0" data-duration="3"></audio>
       </section>
     </div>`

	for _, c := range Clips(doc) {
		if c.ElementID != "vo" {
			continue
		}
		if c.Kind != ClipVoice {
			t.Fatalf("a placed voiceover is %q, want %q", c.Kind, ClipVoice)
		}
		if c.TrackIndex != 2 || !c.Authored {
			t.Fatalf("it keeps its authored row: track %d authored %v", c.TrackIndex, c.Authored)
		}
		return
	}
	t.Fatal("the voiceover was not reported as a clip at all")
}

// ── Phase 21b: a film that carries its own command ───────────────────────

// A sound effect is not a soundtrack, and the tag cannot tell them apart.
//
// Before this, a declaration's row came from `data-media`. A film written
// with `data-media-args` has no such attribute, so every <audio> fell through
// to the tag fallback and drew on the MUSIC row — a sound effect filed as the
// score, and a voiceover with it.
func TestClipKindReadsTheWrittenCommand(t *testing.T) {
	cases := []struct {
		name string
		html string
		want string
	}{
		{"a sound effect", `["resolve","--type","sfx","--intent","a soft whoosh"]`, ClipSound},
		{"a voiceover", `["generate","--type","voice","--script","Hello"]`, ClipVoice},
		{"generated music", `["generate","--type","music","--prompt","warm"]`, ClipMusic},
		{"the command-line form", `resolve --type sfx --intent 'a whoosh'`, ClipSound},
		{"the equals form", `resolve --type=sfx --intent=whoosh`, ClipSound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			index := `<div id="root" data-composition-id="main" data-duration="10">` +
				`<audio id="m" class="clip" data-start="0" data-duration="2" data-media-args='` + c.html + `'></audio>` +
				`</div>`
			clips := Clips(index)
			var got string
			for _, cl := range clips {
				if cl.ElementID == "m" {
					got = cl.Kind
				}
			}
			if got != c.want {
				t.Fatalf("kind = %q, want %q", got, c.want)
			}
		})
	}
}

// The generate vocabulary had no mapping here at all.
func TestClipKindCoversTheGenerateTypes(t *testing.T) {
	for _, c := range []struct{ mediaType, want string }{
		{"lipsync", ClipVideo},
		{"cutout", ClipVideo},
		{"video", ClipVideo},
		{"music", ClipMusic},
		{"image", ClipImage},
		{"avatar", ClipVideo},
		{"hologram", ""},
		{"", ""},
	} {
		if got := kindForMediaType(c.mediaType); got != c.want {
			t.Fatalf("kindForMediaType(%q) = %q, want %q", c.mediaType, got, c.want)
		}
	}
}

func TestMediaArgTypeFindsTheFlagHoweverItIsSpelled(t *testing.T) {
	for _, c := range []struct{ args, want string }{
		{`["generate","--type","avatar","--photo","p.jpg"]`, "avatar"},
		{`generate --type avatar`, "avatar"},
		{`generate --type=avatar`, "avatar"},
		{`generate --type 'avatar'`, "avatar"},
		{`["resolve","--type","bgm"]`, "bgm"},
		// A prompt mentioning the words must not be mistaken for the flag.
		{`["generate","--type","image","--prompt","a type specimen"]`, "image"},
		// `--type` with nothing after it, then the real one.
		{`["generate","--type","--json","--type","music"]`, "music"},
		{`["resolve","--intent","x"]`, ""},
		{``, ""},
	} {
		if got := mediaArgType(c.args); got != c.want {
			t.Fatalf("mediaArgType(%q) = %q, want %q", c.args, got, c.want)
		}
	}
}

// A caption track declared with no words is work nobody had counted.
//
// This is the gap Phase 21b names: a caption-only edit queued no preparation
// at all, so the words were never built, and the model reported the captions
// added over a film that showed none. A caption track has no src to be empty,
// so only its CONTENT can say.
func TestPendingCoversAnEmptyCaptionTrack(t *testing.T) {
	index := `<div id="root" data-composition-id="main" data-duration="10">` +
		`<div id="cc-empty" class="clip caption-track" data-captions="vo-1" data-start="0" data-duration="4"></div>` +
		`<div id="cc-full" class="clip caption-track" data-captions="vo-2" data-start="4" data-duration="4">` +
		`<span>Hit the 2 PM wall</span></div>` +
		`<audio id="vo-1" class="clip" data-start="0" data-duration="4" src=".media/audio/v.mp3"></audio>` +
		`</div>`
	byID := map[string]Clip{}
	for _, c := range Clips(index) {
		byID[c.ElementID] = c
	}
	if !byID["cc-empty"].Pending {
		t.Fatal("a caption track with no words is still waiting for them")
	}
	if byID["cc-full"].Pending {
		t.Fatal("a caption track that has its words is done")
	}
	if byID["vo-1"].Pending {
		t.Fatal("a voiceover with a file is not pending")
	}
}

// ── Phase 21e: the attributes the timeline never read ───────────────────

// A film using the half of the composition contract we had been ignoring:
// a trimmed music bed that ducks under a voiceover, a nested composition
// played as one clip, and — the defect this phase was handed — icons
// inside a scene that state no timing at all.
const mixed = `<!doctype html>
<html><body>
  <div id="root" data-composition-id="main" data-duration="12">
    <audio id="bed" data-media="bgm" src=".media/audio/bgm/b.wav"
           data-start="0" data-duration="12" data-media-start="2.5"
           data-volume="0.8" data-fade-in="0.5" data-fade-out="1"
           data-automation='{"version":1,"lanes":[{"target":"rate","points":[{"t":0,"v":1}]},{"target":"volume","points":[{"t":0,"v":1},{"t":2.5,"v":0.35},{"t":6,"v":1}]}]}'></audio>
    <div id="intro-comp" data-composition-src="./intro.html" data-start="0" data-duration="3"></div>
    <section id="scene-a" data-scene="a" data-start="3" data-duration="6">
      <img id="icon-1" src=".media/images/i1.svg" />
      <img id="icon-2" src=".media/images/i2.svg" data-start="4" />
      <img id="icon-3" src=".media/images/i3.svg" data-start="5" data-duration="1" />
    </section>
    <img id="loose" src=".media/images/l.jpg" />
  </div>
</body></html>`

func TestATrimmedDuckingBedReportsItsMixing(t *testing.T) {
	c, ok := byID(Clips(mixed), "bed")
	if !ok {
		t.Fatal("the music bed is not on the timeline")
	}
	if c.MediaStartMs != 2500 {
		t.Errorf("trim point: want 2500ms, got %d", c.MediaStartMs)
	}
	if c.Volume == nil || *c.Volume != 0.8 {
		t.Errorf("gain: want 0.8, got %v", c.Volume)
	}
	if c.FadeInMs != 500 || c.FadeOutMs != 1000 {
		t.Errorf("fades: want 500/1000, got %d/%d", c.FadeInMs, c.FadeOutMs)
	}
	// The rate lane is real and is deliberately not reported: nothing draws
	// a speed ramp on a timeline row, and every point costs eleven copies.
	want := []VolumePoint{{Ms: 0, Value: 1}, {Ms: 2500, Value: 0.35}, {Ms: 6000, Value: 1}}
	if len(c.VolumeLane) != len(want) {
		t.Fatalf("volume lane: want %d points, got %#v", len(want), c.VolumeLane)
	}
	for i, p := range want {
		if c.VolumeLane[i] != p {
			t.Errorf("volume point %d: want %+v, got %+v", i, p, c.VolumeLane[i])
		}
	}
}

func TestANestedCompositionIsOneClipOnThePictureRow(t *testing.T) {
	c, ok := byID(Clips(mixed), "intro-comp")
	if !ok {
		t.Fatal("a nested composition is not on the timeline at all")
	}
	if c.Kind != ClipComposition {
		t.Errorf("kind: want %q, got %q", ClipComposition, c.Kind)
	}
	if c.CompositionSrc != "./intro.html" {
		t.Errorf("src: want ./intro.html, got %q", c.CompositionSrc)
	}
	if c.TrackIndex != defaultTrack[ClipImage] {
		t.Errorf("row: want the picture row %d, got %d", defaultTrack[ClipImage], c.TrackIndex)
	}
	if c.DurationMs != 3000 {
		t.Errorf("width: want 3000ms, got %d", c.DurationMs)
	}
	// Named after the film it plays, not after its element id: its path is
	// in data-composition-src rather than src, so the ordinary file label
	// does not see it.
	if c.Label != "intro.html" {
		t.Errorf("label: want intro.html, got %q", c.Label)
	}
}

// ⚠️ The regression this phase was handed. Three icons inside a scene came
// back `@0+0` and drew as bars with no width — in the data, ungrabbable on
// the screen.
func TestMediaInsideASceneInheritsTheSceneWindow(t *testing.T) {
	cs := Clips(mixed)

	// States nothing: the scene's whole window.
	if c, _ := byID(cs, "icon-1"); c.StartMs != 3000 || c.DurationMs != 6000 {
		t.Errorf("icon-1: want 3000+6000 from its scene, got %d+%d", c.StartMs, c.DurationMs)
	}
	// States when it starts: runs out with the scene rather than for the
	// scene's full length from a later beginning.
	if c, _ := byID(cs, "icon-2"); c.StartMs != 4000 || c.DurationMs != 5000 {
		t.Errorf("icon-2: want 4000+5000, got %d+%d", c.StartMs, c.DurationMs)
	}
	// States both: untouched.
	if c, _ := byID(cs, "icon-3"); c.StartMs != 5000 || c.DurationMs != 1000 {
		t.Errorf("icon-3: want its own 5000+1000, got %d+%d", c.StartMs, c.DurationMs)
	}
	// Outside every scene: there is nothing to inherit, and inventing a
	// window would be worse than a zero the app can recognise.
	if c, _ := byID(cs, "loose"); c.StartMs != 0 || c.DurationMs != 0 {
		t.Errorf("loose image: want 0+0, got %d+%d", c.StartMs, c.DurationMs)
	}
}

// A zero the film MEANT must survive. data-start="0" is an answer, and the
// fallback reads attributes rather than parsed values for exactly this.
func TestAnExplicitZeroStartIsNotTreatedAsUnset(t *testing.T) {
	const doc = `<div id="root" data-composition-id="m" data-duration="9">
	  <section id="s" data-scene="s" data-start="4" data-duration="5">
	    <img id="pic" src="a.jpg" data-start="0" data-duration="2" />
	  </section>
	</div>`
	c, _ := byID(Clips(doc), "pic")
	if c.StartMs != 0 {
		t.Errorf("an explicit data-start=0 was overwritten by the scene: got %d", c.StartMs)
	}
}

func TestTheVolumeLaneCannotSpendTheWholeDocument(t *testing.T) {
	var b strings.Builder
	b.WriteString(`<div id="root" data-composition-id="m" data-duration="9">`)
	for i := 0; i < 8; i++ {
		b.WriteString(`<audio id="a`)
		b.WriteString(strconv.Itoa(i))
		b.WriteString(`" src="x.wav" data-start="0" data-duration="9" data-automation='{"lanes":[{"target":"volume","points":[`)
		for pt := 0; pt < 40; pt++ {
			if pt > 0 {
				b.WriteString(",")
			}
			b.WriteString(`{"t":`)
			b.WriteString(strconv.Itoa(pt))
			b.WriteString(`,"v":0.5}`)
		}
		b.WriteString(`]}]}'></audio>`)
	}
	b.WriteString(`</div>`)

	total := 0
	for _, c := range Clips(b.String()) {
		if len(c.VolumeLane) > maxLanePointsPerClip {
			t.Errorf("%s kept %d points, over the per-clip cap", c.ElementID, len(c.VolumeLane))
		}
		total += len(c.VolumeLane)
	}
	if total > maxLanePointsPerFilm {
		t.Errorf("the film kept %d points, over the %d budget", total, maxLanePointsPerFilm)
	}
	if total == 0 {
		t.Fatal("the budget swallowed every lane, so nothing is drawn at all")
	}
}

func TestMalformedAutomationLeavesTheClipOnTheTimeline(t *testing.T) {
	const doc = `<div id="root" data-composition-id="m" data-duration="9">
	  <audio id="bad" src="x.wav" data-start="0" data-duration="9" data-automation='{not json'></audio>
	</div>`
	c, ok := byID(Clips(doc), "bad")
	if !ok {
		t.Fatal("a clip disappeared because its automation would not parse")
	}
	if c.VolumeLane != nil {
		t.Errorf("want no lane, got %#v", c.VolumeLane)
	}
}

// The root wrapper is the film, not a clip in it — even though a nested
// composition is a clip and the two can look alike.
func TestTheRootCompositionIsStillNotAClip(t *testing.T) {
	for _, c := range Clips(mixed) {
		if c.ElementID == "root" {
			t.Fatal("the composition wrapper was drawn as a clip")
		}
	}
}

// ⚠️ data-end is absolute, so inheriting a START without re-measuring the
// length runs the clip past the end the film states. Caught in review of
// this phase: the bar drew 3s→8s for a clip the film ends at 5s.
func TestAnEndWithoutAStartKeepsTheEndTheFilmStates(t *testing.T) {
	const doc = `<div id="root" data-composition-id="m" data-duration="12">
	  <section id="s" data-scene="s" data-start="3" data-duration="6">
	    <img id="pic" src="a.jpg" data-end="5" />
	    <img id="daft" src="b.jpg" data-end="1" />
	  </section>
	</div>`
	cs := Clips(doc)
	if c, _ := byID(cs, "pic"); c.StartMs != 3000 || c.DurationMs != 2000 {
		t.Errorf("pic: want 3000+2000 (ending at the stated 5s), got %d+%d (ends %d)",
			c.StartMs, c.DurationMs, c.StartMs+c.DurationMs)
	}
	// Ends before the scene holding it begins. The film contradicts itself
	// and that is not ours to resolve, so it is left exactly as written.
	if c, _ := byID(cs, "daft"); c.StartMs != 0 || c.DurationMs != 1000 {
		t.Errorf("daft: want it left as written at 0+1000, got %d+%d", c.StartMs, c.DurationMs)
	}
}

// ⚠️ 0 is silence, not "unsaid". A float64 stored both as the same zero,
// omitempty dropped both, and the app read a deliberate mute as full gain.
func TestAnExplicitSilenceIsNotTheSameAsNoGainAtAll(t *testing.T) {
	const doc = `<div id="root" data-composition-id="m" data-duration="9">
	  <audio id="muted" src="a.wav" data-start="0" data-duration="9" data-volume="0"></audio>
	  <audio id="unsaid" src="b.wav" data-start="0" data-duration="9"></audio>
	</div>`
	cs := Clips(doc)
	muted, _ := byID(cs, "muted")
	if muted.Volume == nil {
		t.Error("an explicit data-volume=0 was reported as if the film said nothing")
	} else if *muted.Volume != 0 {
		t.Errorf("muted: want 0, got %v", *muted.Volume)
	}
	if unsaid, _ := byID(cs, "unsaid"); unsaid.Volume != nil {
		t.Errorf("a clip with no data-volume should report nil, got %v", *unsaid.Volume)
	}
}
