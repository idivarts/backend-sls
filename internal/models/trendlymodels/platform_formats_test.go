package trendlymodels

import (
	"context"
	"testing"

	"cloud.google.com/go/firestore"
)

// ─── the facts table ─────────────────────────────────────────────────────────

// Every platform the pipeline can normalise to must have facts. A platform with
// none gets CaptionLimitFor == 0, and the variation tool reads 0 as "no limit"
// — so a missing entry does not fail loudly, it silently stops enforcing the
// one rule that keeps a publish from being refused at post time.
func TestPlatformFormatFactsCoverEveryPublishablePlatform(t *testing.T) {
	for _, raw := range []string{"instagram", "facebook", "linkedin", "twitter", "youtube", "reddit", "linkedin_page"} {
		p, ok := NormalizePlatform(raw)
		if !ok {
			// linkedin_page normalises to nothing while it is gated. Its facts
			// are still asserted below, so flipping the flag needs no change
			// here.
			p = raw
		}
		f, found := FormatFactsForPlatform(p)
		if !found {
			t.Errorf("%s has no entry in PlatformFormats", raw)
			continue
		}
		if f.CaptionMaxLen <= 0 {
			t.Errorf("%s has no caption limit, so nothing enforces one", raw)
		}
		if f.CaptionLabel == "" {
			t.Errorf("%s has no caption label — a model told to write 'the caption' for YouTube writes the wrong field", raw)
		}
		if f.SafeZonePreset == "" {
			t.Errorf("%s has no safe-zone preset", raw)
		}
	}
}

// The three 9:16 surfaces have three different bands, which is why a cut is
// keyed by platform. Collapsing them to one preset would throw away the width
// TikTok's rail takes and Reels' does not.
func TestPlatformFormatPresetsDifferPerPlatform(t *testing.T) {
	if SafeZonePresetFor(PlatformInstagram) == SafeZonePresetFor(PlatformYouTube) {
		t.Error("Instagram and YouTube share a preset; Reels and Shorts have different furniture")
	}
	if got := SafeZonePresetFor(PlatformInstagram); got != SafeZoneReels {
		t.Errorf("instagram preset = %q, want %q", got, SafeZoneReels)
	}
	if got := SafeZonePresetFor(PlatformYouTube); got != SafeZoneShorts {
		t.Errorf("youtube preset = %q, want %q", got, SafeZoneShorts)
	}
	// An unknown surface falls back to the preset that assumes no furniture.
	if got := SafeZonePresetFor("pinterest"); got != SafeZoneStandard {
		t.Errorf("unknown platform preset = %q, want %q", got, SafeZoneStandard)
	}
}

// The band is a rectangle inside the canvas that narrows lower down. A sign
// error anywhere in it puts burned-in captions under the platform's own UI,
// which only shows up once somebody watches the export.
func TestPlatformFormatSafeBandGeometry(t *testing.T) {
	if SafeBandTop >= SafeBandBottom || SafeBandBottom > Portrait916Height {
		t.Errorf("vertical band %d→%d does not fit a %dpx canvas", SafeBandTop, SafeBandBottom, Portrait916Height)
	}
	if SafeBandLeft >= SafeBandRight || SafeBandRight > Portrait916Width {
		t.Errorf("horizontal band %d→%d does not fit a %dpx canvas", SafeBandLeft, SafeBandRight, Portrait916Width)
	}
	if SafeBandRightNarrow >= SafeBandRight {
		t.Error("the narrowed band is not narrower than the wide one")
	}
	if SafeBandNarrowsBelow <= SafeBandTop || SafeBandNarrowsBelow >= SafeBandBottom {
		t.Errorf("the band narrows at y=%d, outside the band itself", SafeBandNarrowsBelow)
	}
	if got := BurnedCaptionFloorFromBottom; got != 672 {
		t.Errorf("burned-in caption floor = %dpx from the bottom, want 672 (y ≤ %d)", got, SafeBandBottom)
	}
}

// Derived from FormatPlatformSupport, never restated beside it.
func TestPlatformFormatVideoIsDerivedFromTheFormatMatrix(t *testing.T) {
	if !PlatformTakesVideo(PlatformInstagram) {
		t.Error("Instagram takes video")
	}
	if PlatformTakesVideo(PlatformReddit) {
		t.Error("Reddit supports neither reel nor video in FormatPlatformSupport, so this must say no")
	}
	if PlatformTakesVideo("pinterest") {
		t.Error("an unknown platform must not be reported as taking video")
	}
}

// A key on the wrong platform is the mistake the filter exists to catch, and
// the lookup has to answer "not here" rather than "unknown".
func TestPlatformFormatOptionKeysBelongToOnePlatform(t *testing.T) {
	if _, ok := PlatformOptionFieldFor(PlatformInstagram, "youtubeTitle"); ok {
		t.Error("youtubeTitle was accepted as an Instagram option")
	}
	f, ok := PlatformOptionFieldFor(PlatformYouTube, "youtubeTitle")
	if !ok {
		t.Fatal("youtubeTitle is not a YouTube option")
	}
	if f.MaxLen != 100 || !f.Required {
		t.Errorf("youtubeTitle = %+v, want a required 100-character field", f)
	}
	if keys := PlatformOptionKeysFor(PlatformReddit); len(keys) == 0 || keys[0] != "redditSubreddit" {
		t.Errorf("reddit option keys = %v, want the required subreddit first", keys)
	}
}

// ─── the variation write path ────────────────────────────────────────────────

// Replacing the list instead of merging it drops a caption the user overrode by
// hand, and the post then goes out with the generic copy — which reads as the
// app having thrown their edit away.
func TestVariationOverriddenFieldsAreMergedNotReplaced(t *testing.T) {
	got := withVariationOverrides([]string{VariationFieldCaption}, []string{VariationFieldHashtags})
	if len(got) != 2 || got[0] != VariationFieldCaption || got[1] != VariationFieldHashtags {
		t.Errorf("merge = %v, want the existing caption flag kept and hashtags added", got)
	}

	// Writing the same field twice must not list it twice.
	twice := withVariationOverrides([]string{VariationFieldCaption}, []string{VariationFieldCaption})
	if len(twice) != 1 {
		t.Errorf("merge = %v, want no duplicate", twice)
	}

	// Never nil: a nil overriddenFields written to Firestore reads back as an
	// absent field, and an absent field is indistinguishable from an older
	// document that predates overrides.
	if got := withVariationOverrides(nil, nil); got == nil {
		t.Error("withVariationOverrides(nil, nil) = nil, want an empty slice")
	}
}

// The rule that keeps platformOptions a merge: an update whose path is
// "platformOptions" replaces the whole bag, so writing a youtubeTitle would
// silently drop the privacy and playlist the user picked in the editor.
func TestVariationUpdatePathsMergePlatformOptionsKeyByKey(t *testing.T) {
	updates := variationUpdatePaths(map[string]any{
		"caption":         "hello",
		"platformOptions": map[string]any{"youtubeTitle": "T", "youtubePrivacy": "public"},
	})

	paths := map[string]any{}
	for _, u := range updates {
		paths[u.Path] = u.Value
	}
	if _, whole := paths["platformOptions"]; whole {
		t.Error("platformOptions was written whole — it would replace the user's other options")
	}
	if paths["platformOptions.youtubeTitle"] != "T" || paths["platformOptions.youtubePrivacy"] != "public" {
		t.Errorf("option paths = %v, want one dotted path per key", paths)
	}
	if paths["caption"] != "hello" {
		t.Errorf("caption = %v, want it written as a plain path", paths["caption"])
	}

	// Sorted, so two runs of the same write produce the same update list.
	if len(updates) != 3 || updates[0].Path != "caption" {
		t.Errorf("updates = %v, want them sorted by path", updates)
	}
	var _ []firestore.Update = updates
}

// Guards that run BEFORE the Firestore client is touched, so a malformed call
// from a tool is an error rather than a panic inside a Lambda.
func TestUpsertContentVariationRefusesIncompleteCalls(t *testing.T) {
	ctx := context.Background()
	fields := map[string]any{"caption": "hi"}

	if err := UpsertContentVariation(ctx, "", "c1", "instagram", fields, nil, nil); err == nil {
		t.Error("an empty brandID was accepted")
	}
	if err := UpsertContentVariation(ctx, "b1", "", "instagram", fields, nil, nil); err == nil {
		t.Error("an empty contentID was accepted")
	}
	if err := UpsertContentVariation(ctx, "b1", "c1", "", fields, nil, nil); err == nil {
		t.Error("an empty platform was accepted — the platform IS the document id")
	}
	// A write with nothing in it would still bump updatedAt, which is what the
	// app renders "edited just now" from.
	if err := UpsertContentVariation(ctx, "b1", "c1", "instagram", nil, nil, nil); err == nil {
		t.Error("a write with no fields and no overrides was accepted")
	}
}
