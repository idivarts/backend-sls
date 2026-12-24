package design

import (
	"strings"
	"testing"
)

/*
The key check is the whole safety of the second call: the client echoes back
a key, and nothing else stops it echoing someone else's. Every case here is
one a caller could actually send.
*/
func TestOnlyThisDesignsOwnRenderKeyIsAccepted(t *testing.T) {
	mine := newStudioRenderKey("b1", "d1")
	if !ownsStudioRenderKey("b1", "d1", mine) {
		t.Fatalf("a key this design just issued was refused: %s", mine)
	}

	for _, tc := range []struct{ name, key string }{
		{"another design in the same brand", newStudioRenderKey("b1", "d2")},
		{"another brand entirely", newStudioRenderKey("b2", "d1")},
		{"the design's own source, not a render",
			"design-projects/b1/d1/index.html"},
		{"a sibling design whose id starts the same way",
			"design-projects/b1/d1x/studio-renders/1-a.mp4"},
		{"a traversal out of the prefix",
			"design-projects/b1/d1/studio-renders/../../../secrets.mp4"},
		{"nothing at all", ""},
	} {
		if ownsStudioRenderKey("b1", "d1", tc.key) {
			t.Errorf("%s was accepted as this design's render: %s", tc.name, tc.key)
		}
	}
}

// The prefix must end at a slash. Without one, "d1x" passes as "d1" — the
// sibling case above — and a brand with sequential design ids would have
// posts quietly showing each other's films.
func TestTheRenderPrefixIsClosedBySlash(t *testing.T) {
	p := studioRenderPrefix("b1", "d1")
	if strings.HasSuffix(p, "/") {
		t.Errorf("the prefix ends in a slash, so the check adds a second one: %q", p)
	}
	if !ownsStudioRenderKey("b1", "d1", p+"/x.mp4") {
		t.Errorf("a key directly under the prefix was refused")
	}
	if ownsStudioRenderKey("b1", "d1", p+"x/x.mp4") {
		t.Errorf("a sibling prefix was accepted")
	}
}

/*
A render is immutable and the CDN caches it hard, so two renders of one
design must never share a key: the edge would serve the first film while S3
held the second — the exact failure the project files carry a no-cache
header to avoid.
*/
func TestTwoRendersOfOneDesignDoNotShareAKey(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		k := newStudioRenderKey("b1", "d1")
		if seen[k] {
			t.Fatalf("a render key repeated within 50: %s", k)
		}
		seen[k] = true
		if !strings.HasSuffix(k, ".mp4") {
			t.Errorf("a render key does not name an mp4: %s", k)
		}
	}
}
