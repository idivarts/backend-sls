package hfproject

import "testing"

// Every rule here fails SILENTLY in production: a slide parsed as a still when
// it moves publishes a frozen frame, and a slide parsed as motion when it does
// not costs a render nobody asked for. Neither raises an error anywhere.

func TestSlideKindReadsTheAttribute(t *testing.T) {
	cases := []struct {
		name string
		tag  string
		want string
	}{
		{"motion", `<section data-scene="s2" data-slide="motion">`, SlideMotion},
		{"still", `<section data-scene="s1" data-slide="still">`, SlideStill},
		{"absent stays empty", `<section data-scene="s1">`, ""},
		{"empty value stays empty", `<section data-scene="s1" data-slide="">`, ""},
		// Cased and padded values come out of hand-written HTML and out of
		// models. Reading `MOTION` as a still would quietly freeze a slide
		// the film animates.
		{"upper case", `<section data-scene="s1" data-slide="MOTION">`, SlideMotion},
		{"padded", `<section data-scene="s1" data-slide=" motion ">`, SlideMotion},
		// Anything unrecognised is a photograph, which is the cheaper of the
		// two wrong answers: a still costs nothing to export.
		{"unknown value", `<section data-scene="s1" data-slide="animated">`, SlideStill},
		{"single quotes", `<section data-scene='s1' data-slide='motion'>`, SlideMotion},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := slideKind(tc.tag); got != tc.want {
				t.Fatalf("slideKind(%q) = %q, want %q", tc.tag, got, tc.want)
			}
		})
	}
}

func TestParseScenesCarriesTheSlideKind(t *testing.T) {
	// ⚠️ data-start and data-duration are SECONDS. The build brief says
	// milliseconds; secondsToMs multiplies by 1000, so taking the brief
	// literally makes a 4-second slide 4,000 seconds long. The assertions
	// below are the thing that would catch that.
	index := `
<div data-composition-id="root" data-duration="12">
  <section class="clip" data-scene="slide-1" data-start="0" data-duration="4"></section>
  <section class="clip" data-scene="slide-2" data-start="4" data-duration="4" data-slide="motion"></section>
  <section class="clip" data-scene="slide-3" data-start="8" data-duration="4" data-slide="still"></section>
</div>`

	scenes := parseScenes(index)
	if len(scenes) != 3 {
		t.Fatalf("parsed %d scenes, want 3", len(scenes))
	}
	want := []struct {
		id      string
		startMs int
		durMs   int
		slide   string
	}{
		{"slide-1", 0, 4000, ""},
		{"slide-2", 4000, 4000, SlideMotion},
		{"slide-3", 8000, 4000, SlideStill},
	}
	for i, w := range want {
		s := scenes[i]
		if s.ID != w.id || s.StartMs != w.startMs || s.DurationMs != w.durMs || s.Slide != w.slide {
			t.Fatalf("scene %d = %+v, want id=%s start=%d dur=%d slide=%q",
				i, s, w.id, w.startMs, w.durMs, w.slide)
		}
	}
}

// A scene with no data-slide must not come back as "still" from the PARSER.
// The distinction is load-bearing one level up: hfdoc copies this value onto
// every design, films included, and "still" on a film's scene is a statement
// about a film that is not true of it.
func TestParseScenesLeavesAFilmsScenesWithoutASlideKind(t *testing.T) {
	index := `
<div data-composition-id="root" data-duration="6">
  <section data-scene="hook" data-start="0" data-duration="3"></section>
  <section data-scene="payoff" data-start="3" data-duration="3"></section>
</div>`
	for _, s := range parseScenes(index) {
		if s.Slide != "" {
			t.Fatalf("scene %s carries slide=%q; a film's scenes must carry none", s.ID, s.Slide)
		}
	}
}
