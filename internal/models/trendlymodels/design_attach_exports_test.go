package trendlymodels

import (
	"reflect"
	"testing"
)

/*
The attach path got GENERALISED from one film to an ordered list. The thing
that must not have changed is the single-film case: it is what every design
today goes through, what the Node worker writes in parallel
(services/render-worker → setDesignV3Result), and what the publish pipeline
has been reading all along.
*/

// Byte-for-byte, the old single-film write and the new builder with one video
// export must produce the same updates. This is the test that makes the whole
// generalisation safe to merge ahead of the features that need it.
func TestAttachingOneVideoExportMatchesTheOldRenderPath(t *testing.T) {
	old := pathsOf(attachRenderUpdates("d1", "https://cdn/x.mp4", 11000, 1080, 1920, 7))
	via := pathsOf(attachExportsUpdates("d1",
		[]DesignExport{{Type: DesignExportVideo, URL: "https://cdn/x.mp4"}},
		DesignContentMirror{DesignID: "d1", DurationMs: 11000, Width: 1080, Height: 1920},
		7))
	if !reflect.DeepEqual(old, via) {
		t.Fatalf("the single-film case diverged:\n old = %#v\n new = %#v", old, via)
	}
}

// What a carousel publishes: one attachment per slide, in Index order, each
// carrying the URL field ITS type publishes from.
func TestAttachingExportsBuildsTheOrderedAttachmentArray(t *testing.T) {
	// Deliberately out of order — slide 1 of 3 can be retried after slide 2
	// has landed, so the order renders finish in is not publish order.
	got := pathsOf(attachExportsUpdates("d1", []DesignExport{
		{Index: 2, Type: DesignExportImage, URL: "c.png"},
		{Index: 0, Type: DesignExportImage, URL: "a.png"},
		{Index: 1, Type: DesignExportVideo, URL: "b.mp4", PosterURL: "b.png"},
	}, DesignContentMirror{DesignID: "d1"}, 7))

	att, ok := got["attachments"].([]map[string]any)
	if !ok || len(att) != 3 {
		t.Fatalf("attachments = %#v, want three", got["attachments"])
	}
	if att[0]["imageUrl"] != "a.png" || att[1]["playUrl"] != "b.mp4" || att[2]["imageUrl"] != "c.png" {
		t.Fatalf("published out of order, which nobody sees until they look at the post: %#v", att)
	}
	// A video's poster becomes the thumb the strips draw — the same thing the
	// Node worker writes for a render with a poster.
	if att[1]["thumbUrl"] != "b.png" {
		t.Errorf("the video slide lost its poster: %#v", att[1])
	}
}

/*
ContentAttachment's url fields carry no `omitempty`, so writing the struct
would stamp imageUrl:"" onto every video and playUrl:"" onto every photo. An
empty-string URL is not an absent one to the app — it draws a broken thumbnail
from it.
*/
func TestAttachingExportsWritesNoEmptyUrlFields(t *testing.T) {
	got := pathsOf(attachExportsUpdates("d1", []DesignExport{
		{Index: 0, Type: DesignExportImage, URL: "a.png"},
		{Index: 1, Type: DesignExportVideo, URL: "b.mp4"},
	}, DesignContentMirror{DesignID: "d1"}, 7))
	att := got["attachments"].([]map[string]any)
	for i, a := range att {
		for k, v := range a {
			if s, isStr := v.(string); isStr && s == "" {
				t.Errorf("attachment %d writes %s as an empty string", i, k)
			}
		}
	}
	if _, ok := att[0]["playUrl"]; ok {
		t.Errorf("an image attachment carries a playUrl: %#v", att[0])
	}
	if _, ok := att[1]["imageUrl"]; ok {
		t.Errorf("a video attachment carries an imageUrl: %#v", att[1])
	}
}

/*
designV3Ref.renderUrl is what the content screen's "this post has a film" test
reads. A carousel has no single film, so leaving it empty would read as "a
design with nothing rendered" next to six finished slides.
*/
func TestAttachingExportsNamesAFilmTheScreenCanOpen(t *testing.T) {
	mixed := pathsOf(attachExportsUpdates("d1", []DesignExport{
		{Index: 0, Type: DesignExportImage, URL: "a.png"},
		{Index: 1, Type: DesignExportVideo, URL: "b.mp4"},
	}, DesignContentMirror{DesignID: "d1"}, 7))
	if mixed["designV3Ref.renderUrl"] != "b.mp4" {
		t.Errorf("renderUrl = %v, want the video a player can open", mixed["designV3Ref.renderUrl"])
	}

	photos := pathsOf(attachExportsUpdates("d1", []DesignExport{
		{Index: 1, Type: DesignExportImage, URL: "b.png"},
		{Index: 0, Type: DesignExportImage, URL: "a.png"},
	}, DesignContentMirror{DesignID: "d1"}, 7))
	if photos["designV3Ref.renderUrl"] != "a.png" {
		t.Errorf("renderUrl = %v, want the first slide of an all-photo carousel",
			photos["designV3Ref.renderUrl"])
	}
}

// previewUrl is the editor's half of designV3Ref. The mirror struct is reused
// here for the canvas it carries, and a render write that passed its player
// through would clear the player of a design whose film is still editable.
func TestAttachingExportsIgnoresThePlayerUrl(t *testing.T) {
	got := pathsOf(attachExportsUpdates("d1",
		[]DesignExport{{Index: 0, Type: DesignExportVideo, URL: "x.mp4"}},
		DesignContentMirror{DesignID: "d1", PreviewURL: "https://x/player.html"},
		7))
	if v, ok := got["designV3Ref.previewUrl"]; ok {
		t.Errorf("an attach wrote previewUrl (%v), which belongs to the editor", v)
	}
}

/*
attachments is replaced WHOLE, so an empty list clears the post's media — and
no render has ever meant "take the media off this post". The way it happens is
a caller passing ExportsForCut's nil for a cut that has not rendered yet.

Both attach paths are checked: the guard lives in one function precisely so the
variation path cannot be the one that forgets it. Neither call reaches
Firestore — the refusal happens first, which is the behaviour under test.
*/
func TestAttachingNothingIsRefusedRatherThanClearingThePost(t *testing.T) {
	if err := AttachExportsToContent(nil, "b1", "c1", "d1", nil,
		DesignContentMirror{DesignID: "d1"}); err == nil {
		t.Error("an empty export list cleared a post's attachments")
	}
	if err := AttachExportsToVariation(nil, "b1", "c1", "tiktok", nil); err == nil {
		t.Error("an empty export list cleared a variation's attachments")
	}
	// An entry with no file is the same failure one layer down: an attachment
	// with no URL publishes nothing and says nothing.
	if err := AttachExportsToContent(nil, "b1", "c1", "d1",
		[]DesignExport{{Index: 0, Type: DesignExportVideo}},
		DesignContentMirror{DesignID: "d1"}); err == nil {
		t.Error("an export with no URL was attached")
	}
}

/*
EffectiveForPlatform takes `attachments` from a variation ONLY when
"attachments" is in overriddenFields. Writing the field without the flag is a
silent no-op: the document holds the TikTok cut's film and the publish reads
the generic post's.

And the list is MERGED: a user who overrode the caption by hand must keep it,
or their post goes out with the generic copy and the app looks like it threw
their edit away.
*/
func TestVariationOverrideIsMergedAndNeverReplaced(t *testing.T) {
	got := withVariationOverride([]string{VariationFieldCaption}, VariationFieldAttachments)
	if len(got) != 2 || got[0] != VariationFieldCaption || got[1] != VariationFieldAttachments {
		t.Fatalf("overriddenFields = %v, want the caption kept and attachments added", got)
	}
	// Twice is once: a second render of the same cut must not grow the list.
	twice := withVariationOverride(got, VariationFieldAttachments)
	if len(twice) != 2 {
		t.Errorf("overriddenFields = %v after a re-render", twice)
	}
	// From nothing, which is a variation this render is the first to need.
	if fresh := withVariationOverride(nil, VariationFieldAttachments); len(fresh) != 1 {
		t.Errorf("overriddenFields = %v, want just the flag", fresh)
	}
}

// The strings are the ones EffectiveForPlatform tests against. Two spellings is
// how a variation silently stops overriding anything.
func TestVariationFieldNamesMatchTheReader(t *testing.T) {
	ct := &Content{Caption: "generic", Attachments: []ContentAttachment{{Type: "video", PlayURL: "generic.mp4"}}}
	v := &ContentVariation{
		Platform:         "tiktok",
		Attachments:      []ContentAttachment{{Type: "video", PlayURL: "tiktok.mp4"}},
		OverriddenFields: withVariationOverride(nil, VariationFieldAttachments),
	}
	eff := ct.EffectiveForPlatform(v)
	if len(eff.Attachments) != 1 || eff.Attachments[0].PlayURL != "tiktok.mp4" {
		t.Fatalf("the cut's film did not reach the platform: %#v", eff.Attachments)
	}
	if eff.Caption != "generic" {
		t.Errorf("caption = %q; attaching a film must not override the copy", eff.Caption)
	}
}
