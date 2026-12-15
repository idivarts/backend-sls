package trendlymodels

import (
	"strings"
	"testing"
)

// A video the user attached is described so the model knows what to do
// with it.
//
// ── Why the wording is the feature ───────────────────────────────────────
// Handed "a video", a model asks the user to describe their own upload —
// it has no eyes on the file and no reason to think anything knows what is
// in it. The id plus the verb is what turns an attachment into something
// it can read, so both are asserted here: a future tidy-up that shortens
// this description would take the capability with it.
func TestFootageFocusNamesTheToolAndTheId(t *testing.T) {
	got := AIFocusArea{Type: "footage", AssetID: "asset_123", Text: "cold-brew-reel.mp4"}.Describe()
	for _, want := range []string{"cold-brew-reel.mp4", "asset_123", "get_footage", "transcript", "shot list"} {
		if !strings.Contains(got, want) {
			t.Fatalf("the footage focus does not mention %q:\n%s", want, got)
		}
	}
	// Unnamed is still usable: the id is what the tool takes.
	if bare := (AIFocusArea{Type: "footage", AssetID: "asset_9"}).Describe(); !strings.Contains(bare, "asset_9") {
		t.Fatalf("an unnamed attachment lost its id: %s", bare)
	}
}
