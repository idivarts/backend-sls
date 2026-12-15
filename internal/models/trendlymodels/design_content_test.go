package trendlymodels

import (
	"strings"
	"testing"

	"cloud.google.com/go/firestore"
)

func pathsOf(updates []firestore.Update) map[string]any {
	out := map[string]any{}
	for _, u := range updates {
		out[u.Path] = u.Value
	}
	return out
}

// Every path must be dotted. A map value would replace designV3Ref whole and
// take the render worker's renderUrl with it — a post that loses its finished
// video the next time anyone edits the design.
func TestTheMirrorNeverReplacesTheWholeField(t *testing.T) {
	updates := designV3RefUpdates(DesignContentMirror{
		DesignID:   "d1",
		PreviewURL: "https://x/player.html",
		DurationMs: 4000,
		Width:      1080,
		Height:     1920,
	}, 123)
	if len(updates) == 0 {
		t.Fatal("no updates at all")
	}
	for _, u := range updates {
		if !strings.HasPrefix(u.Path, "designV3Ref.") {
			t.Errorf("path %q is not a dotted key under designV3Ref", u.Path)
		}
		if strings.Count(u.Path, ".") != 1 {
			t.Errorf("path %q is not one level deep", u.Path)
		}
	}
}

// An absent player means "nothing to play yet", never "play the last one".
func TestAnEmptyPlayerClearsTheOldOne(t *testing.T) {
	got := pathsOf(designV3RefUpdates(DesignContentMirror{DesignID: "d1"}, 1))
	if got["designV3Ref.previewUrl"] != firestore.Delete {
		t.Fatalf("previewUrl = %v, want a delete", got["designV3Ref.previewUrl"])
	}
	// And the pointer still lands, because the post is still that design's.
	if got["designV3Ref.designId"] != "d1" {
		t.Errorf("designId = %v, want d1", got["designV3Ref.designId"])
	}
}

func TestAPlayerIsWrittenAsItself(t *testing.T) {
	got := pathsOf(designV3RefUpdates(
		DesignContentMirror{DesignID: "d1", PreviewURL: "https://x/p.html"}, 1))
	if got["designV3Ref.previewUrl"] != "https://x/p.html" {
		t.Fatalf("previewUrl = %v", got["designV3Ref.previewUrl"])
	}
}

// Zero is "the project did not say", and the app lays out a preview box and a
// timeline from these numbers.
func TestUnknownDimensionsAndDurationAreNotWritten(t *testing.T) {
	for _, tc := range []struct {
		name   string
		m      DesignContentMirror
		absent []string
	}{
		{"nothing known", DesignContentMirror{DesignID: "d"}, []string{
			"designV3Ref.durationMs", "designV3Ref.width", "designV3Ref.height"}},
		{"a still image has no duration", DesignContentMirror{DesignID: "d", Width: 1080, Height: 1080},
			[]string{"designV3Ref.durationMs"}},
		// Half a canvas is not an aspect ratio, so neither half is written.
		{"height missing", DesignContentMirror{DesignID: "d", Width: 1080},
			[]string{"designV3Ref.width", "designV3Ref.height"}},
		{"width missing", DesignContentMirror{DesignID: "d", Height: 1920},
			[]string{"designV3Ref.width", "designV3Ref.height"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := pathsOf(designV3RefUpdates(tc.m, 1))
			for _, p := range tc.absent {
				if _, ok := got[p]; ok {
					t.Errorf("%s was written as %v, want absent", p, got[p])
				}
			}
		})
	}
}

// The worker's keys are the worker's. The mirror must never name them, or the
// two writers start overwriting each other's half of the same map.
func TestTheMirrorDoesNotWriteTheRendersKeys(t *testing.T) {
	got := pathsOf(designV3RefUpdates(DesignContentMirror{
		DesignID: "d", PreviewURL: "p", DurationMs: 1, Width: 1, Height: 2}, 1))
	for _, p := range []string{"designV3Ref.renderUrl", "designV3Ref.renderedAt"} {
		if _, ok := got[p]; ok {
			t.Errorf("%s was written; that key belongs to the render worker", p)
		}
	}
}

// A standalone design — the drawer case — has no post to mirror to, and that
// is not an error to report.
func TestAStandaloneDesignIsNotMirrored(t *testing.T) {
	// Nothing to assert but that it returns: the guard is the behaviour, and
	// a Firestore call here would panic with no client configured.
	mirrorToLinkedContent(nil, "b1", "d1", designContentLink{}, "p", 1000)
}
