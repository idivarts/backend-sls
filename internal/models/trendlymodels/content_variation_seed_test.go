package trendlymodels

import "testing"

// The failure these pin, in one sentence: EffectiveForPlatform REPLACES a
// content's platform options with the variation's whenever the variation has
// any, so a variation written with one key silently drops every other option
// for that platform. A required one — Reddit's subreddit — publishes wrong.

func TestSeedingIsSkippedWhenNoOptionsAreBeingWritten(t *testing.T) {
	seed := map[string]any{"redditSubreddit": "startups"}
	// A caption-only write. Writing options here would turn a variation that
	// inherits the whole bag into one that replaces it.
	if got := seedVariationOptions(seed, nil, nil); got != nil {
		t.Fatalf("a write touching no options carried %v; want nothing", got)
	}
}

func TestSeedingCarriesTheKeysNothingElseAnswers(t *testing.T) {
	seed := map[string]any{
		"redditSubreddit": "startups",
		"redditTitle":     "the generic title",
		"redditNsfw":      false,
	}
	writing := map[string]any{"redditTitle": "the tailored title"}

	got := seedVariationOptions(seed, nil, writing)

	if got["redditSubreddit"] != "startups" {
		t.Fatalf("the required subreddit was not carried over: %v", got)
	}
	if _, set := got["redditTitle"]; set {
		t.Fatal("carried a key this write is setting; the write is the newer answer")
	}
	if _, set := got["redditNsfw"]; !set {
		t.Fatal("a false bool is a SET option and has to be carried; omitempty already dropped the unset ones")
	}
}

func TestTheVariationsOwnValueWins(t *testing.T) {
	seed := map[string]any{"youtubePrivacy": "public"}
	existing := map[string]any{"youtubePrivacy": "unlisted"}

	got := seedVariationOptions(seed, existing, map[string]any{"youtubeTitle": "x"})

	if _, set := got["youtubePrivacy"]; set {
		t.Fatal("overwrote a value the user set on this variation with the generic one")
	}
}

func TestOptionsBeingWrittenSurvivesAnythingACallerPasses(t *testing.T) {
	if got := optionsBeingWritten(nil); got != nil {
		t.Fatalf("nil fields gave %v", got)
	}
	if got := optionsBeingWritten(map[string]any{"caption": "hi"}); got != nil {
		t.Fatalf("a write with no options gave %v", got)
	}
	// Not a map. Must not panic inside the transaction.
	if got := optionsBeingWritten(map[string]any{"platformOptions": "nope"}); got != nil {
		t.Fatalf("a non-map options value gave %v", got)
	}
	in := map[string]any{"youtubeTitle": "t"}
	if got := optionsBeingWritten(map[string]any{"platformOptions": in}); got["youtubeTitle"] != "t" {
		t.Fatalf("did not read the bag back: %v", got)
	}
}

func TestMergeOptionMapsPutsTheWriteOnTop(t *testing.T) {
	carried := map[string]any{"redditSubreddit": "startups", "redditTitle": "old"}
	writing := map[string]any{"redditTitle": "new"}

	got := mergeOptionMaps(carried, writing)

	if got["redditTitle"] != "new" {
		t.Fatalf("the write did not win: %v", got)
	}
	if got["redditSubreddit"] != "startups" {
		t.Fatalf("the carried value was lost: %v", got)
	}
	if carried["redditTitle"] != "old" {
		t.Fatal("mutated the caller's map")
	}
}

func TestPlatformOptionsToMapUsesTheRegistrysKeys(t *testing.T) {
	if got := PlatformOptionsToMap(nil); got != nil {
		t.Fatalf("nil options gave %v; a content with none is not a content with empty ones", got)
	}
	if got := PlatformOptionsToMap(&ContentPlatformOptions{}); got != nil {
		t.Fatalf("an all-unset struct gave %v; omitempty should leave nothing", got)
	}

	got := PlatformOptionsToMap(&ContentPlatformOptions{
		RedditSubreddit: "startups",
		YouTubeTitle:    "a title",
		YouTubeTags:     []string{"one", "two"},
	})

	// The keys have to be the ones PlatformOptionFields and the AI tool use,
	// or the carry-over writes fields nothing reads.
	for _, key := range []string{"redditSubreddit", "youtubeTitle", "youtubeTags"} {
		if _, ok := got[key]; !ok {
			t.Fatalf("%q is missing from %v", key, got)
		}
		if _, known := PlatformOptionFieldFor(PlatformReddit, key); !known {
			if _, known := PlatformOptionFieldFor(PlatformYouTube, key); !known {
				t.Fatalf("%q is not a key any platform declares", key)
			}
		}
	}
	if len(got) != 3 {
		t.Fatalf("unset options came through: %v", got)
	}
}

func TestTheRedditRegressionItself(t *testing.T) {
	// The exact sequence: a subreddit set on the post, no variation yet, and
	// the chat writing only a tailored title.
	content := &Content{
		Platforms:       []Platform{PlatformReddit},
		PlatformOptions: &ContentPlatformOptions{RedditSubreddit: "startups", RedditTitle: "generic"},
	}
	fields := map[string]any{"platformOptions": map[string]any{"redditTitle": "tailored"}}

	carried := seedVariationOptions(
		PlatformOptionsToMap(content.PlatformOptions), nil, optionsBeingWritten(fields))
	written := mergeOptionMaps(carried, optionsBeingWritten(fields))

	v := &ContentVariation{Platform: PlatformReddit, PlatformOptions: &ContentPlatformOptions{
		RedditSubreddit: written["redditSubreddit"].(string),
		RedditTitle:     written["redditTitle"].(string),
	}}

	eff := content.EffectiveForPlatform(v)
	if eff.PlatformOptions.RedditSubreddit != "startups" {
		t.Fatalf("the subreddit was dropped at publish: %+v", eff.PlatformOptions)
	}
	if eff.PlatformOptions.RedditTitle != "tailored" {
		t.Fatalf("the tailored title did not reach publish: %+v", eff.PlatformOptions)
	}
}
