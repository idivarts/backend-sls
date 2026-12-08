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

// ⚠️ The guard that would have caught 21e. The two structs are separate
// types and the copy is field by field, so a field added to the parser and
// not to this converter is parsed, tested and then dropped. Names are
// compared rather than values because that is the thing that silently
// drifts: nothing else in the build fails when one side grows a field.
func TestTheParserAndTheDocumentDescribeTheSameClip(t *testing.T) {
	names := func(v any) map[string]bool {
		t.Helper()
		out := map[string]bool{}
		rt := reflect.TypeOf(v)
		for i := 0; i < rt.NumField(); i++ {
			out[rt.Field(i).Name] = true
		}
		return out
	}
	parsed := names(hfproject.Clip{})
	stored := names(trendlymodels.DesignClip{})
	for f := range parsed {
		if !stored[f] {
			t.Errorf("hfproject.Clip.%s has no counterpart on trendlymodels.DesignClip — "+
				"add the field there AND to Clips() in this package, or the parser reads it "+
				"and the document never sees it", f)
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
