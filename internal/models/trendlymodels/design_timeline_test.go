package trendlymodels

import "testing"

// RefreshDesignTimeline writes only when the re-read film disagrees with the
// document, and sameTimeline is what decides that. A false "equal" is the
// dangerous direction: it leaves the film and its timeline disagreeing for
// ever with nothing to show that a refresh ran at all.

func TestANilTimelineAndAnEmptyOneAreTheSame(t *testing.T) {
	// Firestore reads an absent field back as nil, and a film with no
	// scenes parses to an empty slice. Treating those as different would
	// make every refresh of a film with nothing in it write.
	if !sameTimeline(nil, nil, []DesignScene{}, []DesignClip{}) {
		t.Fatal("nil and empty describe the same film")
	}
}

func TestAResolvedSoundtrackCountsAsAChange(t *testing.T) {
	// The exact shape of the bug: the stored clip was derived before the
	// music existed, the re-read one has the file.
	before := []DesignClip{{ElementID: "score", Kind: "music", Pending: true}}
	after := []DesignClip{{ElementID: "score", Kind: "music", Src: "assets/media/score.wav"}}
	if sameTimeline(nil, before, nil, after) {
		t.Fatal("a clip that gained its src and lost `pending` is a change")
	}
}

func TestADeliberateSilenceIsNotTheSameAsNoGainAtAll(t *testing.T) {
	// Volume is a pointer precisely because absent and 0 differ, and a
	// comparison that flattened them would refuse to store a mute.
	silent := 0.0
	muted := []DesignClip{{ElementID: "score", Volume: &silent}}
	unsaid := []DesignClip{{ElementID: "score"}}
	if sameTimeline(nil, unsaid, nil, muted) {
		t.Fatal("a film that asked for silence differs from one that said nothing about gain")
	}
}

func TestAnUnchangedFilmIsRecognisedAsUnchanged(t *testing.T) {
	gain := 0.8
	clips := func() []DesignClip {
		return []DesignClip{{
			ElementID: "score", Kind: "music", TrackIndex: 3,
			StartMs: 0, DurationMs: 12000, Volume: &gain, FadeInMs: 1000,
			VolumeLane: []DesignVolumePoint{{Ms: 0, Value: 1}, {Ms: 4300, Value: 0.33}},
		}}
	}
	scenes := func() []DesignScene {
		return []DesignScene{{ID: "hook", Src: "index.html", DurationMs: 4000}}
	}
	if !sameTimeline(scenes(), clips(), scenes(), clips()) {
		t.Fatal("the same film read twice must compare equal, or every refresh writes")
	}
}

// ⚠️ The drift guard. sameTimeline uses reflect.DeepEqual rather than a
// hand-written field comparison for the reason 21e paid for: a comparator
// that lists fields goes stale the moment the struct grows one, and the
// symptom is a refresh that reports "nothing changed" about a change. This
// asserts the comparison is sensitive to a field NOT listed in any test
// above, so a field added to DesignClip is covered the day it is added.
func TestTheComparisonSeesAFieldNoTestHereNames(t *testing.T) {
	a := []DesignClip{{ElementID: "vo", MediaStartMs: 0}}
	b := []DesignClip{{ElementID: "vo", MediaStartMs: 2500}}
	if sameTimeline(nil, a, nil, b) {
		t.Fatal("a trim point that moved is a change")
	}
}
