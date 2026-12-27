package trendlymodels

import (
	"reflect"
	"testing"
)

// filmDesign is a rendered 9:16 film, the common case by a distance.
func filmDesign() *Design {
	return &Design{
		ID:         "d1",
		Name:       "Launch teaser",
		Kind:       DesignKindFilm,
		Format:     DesignFormat{Width: 1080, Height: 1920, FPS: 30},
		DurationMs: 6000,
		PreviewURL: "https://cdn/player.html",
	}
}

// A post made here and a post made from the calendar have to be the same kind
// of thing. The reference is trendly-brands hooks/use-contents.ts (toIContent):
// title, managerId, description, platforms, contentFormat, status, isArchived,
// createdAt, updatedAt — and nothing else unless it has a real value.
func TestSeedingAPostFromADesignMatchesTheWebsOwnCreate(t *testing.T) {
	d := filmDesign()
	got := seedContentFromDesign(d, NewContentFromDesign{ManagerID: "m1"}, 1700)
	if got == nil {
		t.Fatal("nothing to create for a design with no post")
	}

	for field, want := range map[string]any{
		"title":         "Launch teaser",
		"managerId":     "m1",
		"contentFormat": ContentFormatReel,
		"status":        "draft",
		"isArchived":    false,
		"caption":       "",
		"hashtags":      "",
		"description":   "",
		"createdAt":     int64(1700),
		"updatedAt":     int64(1700),
	} {
		if got[field] != want {
			t.Errorf("%s = %#v, want %#v", field, got[field], want)
		}
	}

	// Chosen when scheduling, so genuinely unset rather than zero. A Firestore
	// range filter SKIPS a document missing the field, which is what keeps an
	// unscheduled draft out of the calendar's range query — written as 0 it
	// would land in 1970 instead.
	for _, absent := range []string{"postingTimeStamp", "destinations", "scheduledAt", "scheduleMode"} {
		if _, there := got[absent]; there {
			t.Errorf("%s was written; it is chosen when scheduling", absent)
		}
	}

	// No film yet, so no attachments key at all — an empty one would read as
	// "this post has no media" to a reader that cannot tell it from unset.
	if _, there := got["attachments"]; there {
		t.Error("attachments was written for a design that has not rendered")
	}
	// And no script, because none was read.
	if _, there := got["script"]; there {
		t.Error("an empty script was written as a field")
	}
}

// The design's name carries through as-is. Inventing a better title would mean
// a model call on a button that is otherwise free and instant.
func TestSeedCarriesAnUntitledDesignThrough(t *testing.T) {
	d := filmDesign()
	d.Name = "Untitled design"
	got := seedContentFromDesign(d, NewContentFromDesign{}, 1)
	if got["title"] != "Untitled design" {
		t.Errorf("title = %#v, want the design's own name", got["title"])
	}

	// And a caller's title wins over it, which is how a surface that asks the
	// user for one avoids a second rename request.
	got = seedContentFromDesign(d, NewContentFromDesign{Title: "  Spring sale  "}, 1)
	if got["title"] != "Spring sale" {
		t.Errorf("title = %#v, want the caller's, trimmed", got["title"])
	}
}

// The kind says what the design IS; the canvas finishes the film case. Getting
// this wrong gives a vertical short the landscape canvas of a feed video, or
// posts a carousel as a single image.
func TestSeedDerivesTheFormatFromTheKindAndTheCanvas(t *testing.T) {
	for _, tc := range []struct {
		name          string
		kind          string
		width, height int
		want          ContentFormat
	}{
		{"a vertical film is a reel", DesignKindFilm, 1080, 1920, ContentFormatReel},
		{"a landscape film is a video", DesignKindFilm, 1920, 1080, ContentFormatVideo},
		{"a square film is a feed video, not a reel", DesignKindFilm, 1080, 1080, ContentFormatVideo},
		{"a 4:5 film is still a vertical short", DesignKindFilm, 1080, 1350, ContentFormatReel},
		{"a still is a post", DesignKindStill, 1080, 1080, ContentFormatPost},
		{"slides are a carousel", DesignKindSlides, 1080, 1080, ContentFormatCarousel},
		// Every design made before Kind existed carries "", and the zero value
		// already means film — see NormalizeDesignKind.
		{"a design older than the kind field is a film", "", 1080, 1920, ContentFormatReel},
	} {
		d := &Design{Kind: tc.kind, Format: DesignFormat{Width: tc.width, Height: tc.height}}
		if got := seedContentFromDesign(d, NewContentFromDesign{}, 1)["contentFormat"]; got != tc.want {
			t.Errorf("%s: contentFormat = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A caller that names a format gets it; one that names nonsense is ignored
// here and told about it by the handler.
func TestSeedLetsTheCallerOverrideTheFormat(t *testing.T) {
	d := filmDesign() // would be a reel
	got := seedContentFromDesign(d, NewContentFromDesign{ContentFormat: ContentFormatStory}, 1)
	if got["contentFormat"] != ContentFormatStory {
		t.Errorf("contentFormat = %v, want the caller's story", got["contentFormat"])
	}

	got = seedContentFromDesign(d, NewContentFromDesign{ContentFormat: "banana"}, 1)
	if got["contentFormat"] != ContentFormatReel {
		t.Errorf("contentFormat = %v, want the derived reel for an unknown override", got["contentFormat"])
	}
}

// nil and [] are different answers, and the difference is the user's: one is
// "I did not say", the other is "I have not decided where this goes yet".
func TestSeedPlatformsDefaultButAnExplicitEmptyListIsAChoice(t *testing.T) {
	d := filmDesign()

	got := seedContentFromDesign(d, NewContentFromDesign{}, 1)["platforms"]
	want := PlatformsForFormat(ContentFormatReel)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("platforms = %v, want every platform a reel supports (%v)", got, want)
	}
	if len(want) == 0 {
		t.Fatal("a reel supports no platforms at all; the default is meaningless")
	}

	empty := []string{}
	got = seedContentFromDesign(d, NewContentFromDesign{Platforms: &empty}, 1)["platforms"]
	ps, ok := got.([]Platform)
	if !ok {
		t.Fatalf("platforms = %#v, want a []Platform", got)
	}
	if len(ps) != 0 {
		t.Errorf("platforms = %v, want the empty list the caller asked for", ps)
	}
	// Non-nil, because a nil slice encodes as Firestore null and a post whose
	// platforms field is null is not a post with no platforms.
	if ps == nil {
		t.Error("platforms is nil; it would be written as null rather than []")
	}
}

// Clamped to what the format supports, exactly as the web clamps it: YouTube
// cannot take a carousel, and a post that claims otherwise is a publish
// failure deferred to scheduling time.
func TestSeedDropsPlatformsTheFormatCannotReach(t *testing.T) {
	d := &Design{Kind: DesignKindSlides, Format: DesignFormat{Width: 1080, Height: 1080}}
	asked := []string{"instagram", "youtube"}
	got := seedContentFromDesign(d, NewContentFromDesign{Platforms: &asked}, 1)["platforms"]
	if !reflect.DeepEqual(got, []Platform{PlatformInstagram}) {
		t.Errorf("platforms = %v, want just instagram — youtube has no carousel", got)
	}
}

// A rendered film has to arrive as something the publish pipeline can read.
// It reads imageURLs for an image and firstVideoURL for a video, one per type:
// a film written into imageUrl publishes nothing and says nothing about why.
func TestSeedPutsAFinishedFilmInPlayUrl(t *testing.T) {
	d := filmDesign()
	d.RenderURL = "https://cdn/film.mp4"
	d.RenderedAt = 1690

	got := seedContentFromDesign(d, NewContentFromDesign{}, 1700)
	atts, ok := got["attachments"].([]map[string]any)
	if !ok {
		t.Fatalf("attachments = %#v, want one entry", got["attachments"])
	}
	if len(atts) != 1 {
		t.Fatalf("attachments has %d entries, want exactly one — a design's render is the post's video", len(atts))
	}
	if atts[0]["type"] != DesignExportVideo {
		t.Errorf("type = %v, want video", atts[0]["type"])
	}
	if atts[0]["playUrl"] != "https://cdn/film.mp4" {
		t.Errorf("playUrl = %v, want the render", atts[0]["playUrl"])
	}
	if _, wrong := atts[0]["imageUrl"]; wrong {
		t.Error("the render landed in imageUrl; the publish pipeline reads playUrl for a video")
	}

	// And the pointer the content screen reads carries the render too, with
	// the design's own timestamp — this post may be made from a film that
	// rendered days ago, and `now` would say it is new.
	ref, ok := got["designV3Ref"].(map[string]any)
	if !ok {
		t.Fatalf("designV3Ref = %#v, want a map", got["designV3Ref"])
	}
	if ref["renderUrl"] != "https://cdn/film.mp4" {
		t.Errorf("designV3Ref.renderUrl = %v", ref["renderUrl"])
	}
	if ref["renderedAt"] != int64(1690) {
		t.Errorf("designV3Ref.renderedAt = %v, want the design's own 1690", ref["renderedAt"])
	}
}

// The pointer is what lets the content screen find the film and play it before
// any render. Zero is "the project did not say", never a 0ms film on a 0-wide
// canvas — the app lays out a timeline and a preview box from these numbers.
func TestSeedWritesThePointerAndNoZeroes(t *testing.T) {
	ref := seedContentFromDesign(filmDesign(), NewContentFromDesign{}, 1700)["designV3Ref"].(map[string]any)
	for field, want := range map[string]any{
		"designId":   "d1",
		"previewUrl": "https://cdn/player.html",
		"durationMs": 6000,
		"width":      1080,
		"height":     1920,
		"updatedAt":  int64(1700),
	} {
		if ref[field] != want {
			t.Errorf("designV3Ref.%s = %#v, want %#v", field, ref[field], want)
		}
	}
	if _, there := ref["renderUrl"]; there {
		t.Error("designV3Ref.renderUrl was written for a design that has not rendered")
	}

	bare := seedContentFromDesign(&Design{ID: "d2"}, NewContentFromDesign{}, 1)["designV3Ref"].(map[string]any)
	for _, absent := range []string{"previewUrl", "durationMs", "width", "height"} {
		if _, there := bare[absent]; there {
			t.Errorf("designV3Ref.%s = %#v, want it absent — zero is not a measurement",
				absent, bare[absent])
		}
	}
	if bare["designId"] != "d2" {
		t.Errorf("designV3Ref.designId = %#v; the pointer must land either way", bare["designId"])
	}
}

// The guard the whole transaction turns on. A double-click would otherwise
// make TWO posts for one design, the second quietly stealing the link from the
// first — so the second press writes nothing and answers with the first id.
func TestSeedSaysThereIsNothingToCreateWhenTheDesignAlreadyHasAPost(t *testing.T) {
	d := filmDesign()
	d.ContentID = "c-first"
	if got := seedContentFromDesign(d, NewContentFromDesign{ManagerID: "m1"}, 1); got != nil {
		t.Errorf("seeded %v for a design that already has post %s", got, d.ContentID)
	}
	if got := seedContentFromDesign(nil, NewContentFromDesign{}, 1); got != nil {
		t.Errorf("seeded %v for no design at all", got)
	}
}

// A script that was read lands on the post; one that could not be is simply
// absent, because the content page drafts copy anyway.
func TestSeedCarriesTheScriptOnlyWhenThereIsOne(t *testing.T) {
	d := filmDesign()
	got := seedContentFromDesign(d, NewContentFromDesign{Script: "<p>Hook</p>"}, 1)
	if got["script"] != "<p>Hook</p>" {
		t.Errorf("script = %#v", got["script"])
	}
	if _, there := seedContentFromDesign(d, NewContentFromDesign{Script: "   "}, 1)["script"]; there {
		t.Error("a blank script was written as a field")
	}
}
