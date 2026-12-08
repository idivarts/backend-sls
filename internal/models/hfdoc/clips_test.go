package hfdoc

import (
	"reflect"
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/hfproject"
)

func gain(v float64) *float64 { return &v }

// The defect this package was extracted for: the parser read the mixing, the
// stored clip had nowhere to put it, and the timeline drew a bed with no
// ducking. Everything the parser can say about a clip has to come out the
// other side.
func TestEveryFieldOfAParsedClipReachesTheDocument(t *testing.T) {
	p := &hfproject.Project{Clips: []hfproject.Clip{{
		ElementID:      "score",
		Kind:           hfproject.ClipMusic,
		TrackIndex:     3,
		Authored:       true,
		StartMs:        0,
		DurationMs:     12000,
		Label:          "Bed",
		Src:            "https://cdn.example/score.mp3",
		MediaStartMs:   2500,
		Volume:         gain(0.8),
		FadeInMs:       1000,
		FadeOutMs:      1500,
		VolumeLane:     []hfproject.VolumePoint{{Ms: 0, Value: 1}, {Ms: 4000, Value: 0.32}},
		CompositionSrc: "",
		Pending:        false,
	}}}

	got := Clips(p)
	if len(got) != 1 {
		t.Fatalf("want 1 clip, got %d", len(got))
	}
	c := got[0]
	if c.MediaStartMs != 2500 {
		t.Errorf("mediaStartMs: want 2500, got %d", c.MediaStartMs)
	}
	if c.Volume == nil || *c.Volume != 0.8 {
		t.Errorf("volume: want 0.8, got %v", c.Volume)
	}
	if c.FadeInMs != 1000 || c.FadeOutMs != 1500 {
		t.Errorf("fades: want 1000/1500, got %d/%d", c.FadeInMs, c.FadeOutMs)
	}
	want := []trendlymodels.DesignVolumePoint{{Ms: 0, Value: 1}, {Ms: 4000, Value: 0.32}}
	if !reflect.DeepEqual(c.VolumeLane, want) {
		t.Errorf("lane: want %v, got %v", want, c.VolumeLane)
	}
}

// An absent gain is not a silent one. nil has to stay nil all the way to the
// document, because the renderer reads `volume ?? 1` and a zero written in
// its place mutes the clip.
func TestAnAbsentGainStaysAbsentOnTheDocument(t *testing.T) {
	p := &hfproject.Project{Clips: []hfproject.Clip{
		{ElementID: "vo", Kind: hfproject.ClipVoice},
		{ElementID: "hush", Kind: hfproject.ClipMusic, Volume: gain(0)},
	}}
	got := Clips(p)
	if got[0].Volume != nil {
		t.Errorf("no gain at all should stay nil, got %v", *got[0].Volume)
	}
	if got[1].Volume == nil || *got[1].Volume != 0 {
		t.Errorf("a deliberate silence should stay 0, got %v", got[1].Volume)
	}
}

// The lane is copied point by point, so the document must not share the
// parser's backing array.
func TestTheDocumentDoesNotShareTheParsersLane(t *testing.T) {
	lane := []hfproject.VolumePoint{{Ms: 0, Value: 1}}
	p := &hfproject.Project{Clips: []hfproject.Clip{{ElementID: "score", VolumeLane: lane}}}
	got := Clips(p)
	lane[0].Value = 0.1
	if got[0].VolumeLane[0].Value != 1 {
		t.Error("mutating the parsed lane changed the document's")
	}
}

// ⚠️ The guard that would have caught 21e, and the one that catches the
// version of it this package does not otherwise protect against.
//
// Comparing field NAMES on the two structs was the first attempt. It catches
// only half the drift: the half where the document struct is missing a field.
// A field added to hfproject.Clip AND to DesignClip and then forgotten in the
// loop below passes a name check, compiles, and is dropped on every film.
//
// So this fills EVERY field of the parser's clip with a non-zero value and
// asserts the same-named field on the document is non-zero afterwards. A
// field missing from the document fails by name; a field the loop forgot
// fails because it arrived as its zero value. Nothing else in the build
// fails in either case.
func TestEveryParsedFieldIsActuallyCarriedOver(t *testing.T) {
	var clip hfproject.Clip
	fillEveryField(t, reflect.ValueOf(&clip).Elem())

	got := Clips(&hfproject.Project{Clips: []hfproject.Clip{clip}})
	assertNothingWasDropped(t, reflect.ValueOf(clip), reflect.ValueOf(got[0]), "hfproject.Clip", "trendlymodels.DesignClip")
}

// The scenes are the same copy across the same boundary, and had the same two
// duplicated loops. They agree today; this is what keeps them agreeing.
func TestEveryParsedSceneFieldIsActuallyCarriedOver(t *testing.T) {
	var scene hfproject.Scene
	fillEveryField(t, reflect.ValueOf(&scene).Elem())

	got := Scenes(&hfproject.Project{Scenes: []hfproject.Scene{scene}})
	assertNothingWasDropped(t, reflect.ValueOf(scene), reflect.ValueOf(got[0]), "hfproject.Scene", "trendlymodels.DesignScene")
}

// fillEveryField puts a non-zero value in every exported field, recursively.
//
// It fails rather than skipping a kind it does not know: a field whose type
// cannot be filled is a field this guard would silently stop covering, which
// is the whole failure it exists to prevent. Extend the switch instead.
func fillEveryField(t *testing.T, v reflect.Value) {
	t.Helper()
	switch v.Kind() {
	case reflect.String:
		v.SetString("set")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(7)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(0.5)
	case reflect.Ptr:
		v.Set(reflect.New(v.Type().Elem()))
		fillEveryField(t, v.Elem())
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fillEveryField(t, v.Index(0))
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if v.Field(i).CanSet() {
				fillEveryField(t, v.Field(i))
			}
		}
	default:
		t.Fatalf("fillEveryField does not know how to fill a %s — extend the switch, "+
			"or this guard stops covering that field", v.Kind())
	}
}

// assertNothingWasDropped checks that each field of the filled source has a
// same-named, non-zero field on the result.
func assertNothingWasDropped(t *testing.T, src, dst reflect.Value, srcName, dstName string) {
	t.Helper()
	st := src.Type()
	for i := 0; i < st.NumField(); i++ {
		name := st.Field(i).Name
		if st.Field(i).PkgPath != "" {
			continue // unexported: not part of the contract
		}
		out := dst.FieldByName(name)
		if !out.IsValid() {
			t.Errorf("%s.%s has no counterpart on %s — add the field there AND to the "+
				"loop in this package, or the parser reads it and the document never sees it",
				srcName, name, dstName)
			continue
		}
		if out.IsZero() {
			t.Errorf("%s.%s exists on %s but arrived as its zero value — the loop in this "+
				"package does not copy it, so every film loses it on the way to Firestore",
				srcName, name, dstName)
		}
	}
}

// The scenes had the same two copies, for the same reason.
func TestScenesSurviveTheCopy(t *testing.T) {
	p := &hfproject.Project{Scenes: []hfproject.Scene{{
		ID: "scene-hook", Src: "hook.html", StartMs: 0, DurationMs: 4000,
		TrackIndex: 0, TrackKind: "scene",
	}}}
	got := Scenes(p)
	if len(got) != 1 || got[0].ID != "scene-hook" || got[0].DurationMs != 4000 {
		t.Fatalf("scene did not survive: %+v", got)
	}
}
