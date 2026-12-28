package design

import (
	"strings"
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

/*
studio-render/done grew from "one film landed" to "one file of a list landed".
The thing that must not have changed is the call every desktop in the field
already makes — which carries none of the new fields at all.
*/

// The old request, byte for byte, must still take the old path: set the
// render result, attach the one film. Nothing else about this endpoint
// distinguishes them.
func TestStudioRenderDoneTreatsTheOldRequestAsASingleFilm(t *testing.T) {
	old := studioRenderDoneRequest{
		Key:        "design-renders/b1/d1/1-a.mp4",
		DurationMs: 11000,
		Width:      1080,
		Height:     1920,
	}
	if !old.isSingleFilm() {
		t.Fatal("the request every shipped desktop sends was routed down the new path")
	}
	// And one with nothing at all in it, which is what a client that measured
	// nothing sends.
	if !(studioRenderDoneRequest{Key: "k"}).isSingleFilm() {
		t.Error("an unmeasured render was routed down the new path")
	}
}

/*
ANY of the new fields takes the new path — the poster on its own included. The
old path hardcodes an empty poster into SetDesignRenderResult, so accepting a
posterKey there would take the upload and silently drop it, and a dropped
thumbnail looks to the user like a render that produced a broken file.
*/
func TestStudioRenderDoneTakesTheExportPathForAnyNewField(t *testing.T) {
	for name, req := range map[string]studioRenderDoneRequest{
		"a cut":       {Key: "k", Cut: "tiktok"},
		"a slide":     {Key: "k", Index: 3},
		"a type":      {Key: "k", Type: "image"},
		"a poster":    {Key: "k", PosterKey: "design-renders/b1/d1/1-a.png"},
		"a scene":     {Key: "k", SceneID: "scene-2"},
		"all of them": {Key: "k", Cut: "tiktok", Index: 3, Type: "image", SceneID: "s2"},
	} {
		if req.isSingleFilm() {
			t.Errorf("%s was treated as the single-film case", name)
		}
	}
}

// What the entry carries decides where the file publishes and in what order.
// Every way of getting it wrong is invisible until someone looks at the post.
func TestExportFromDoneRequestCarriesTheWholeFile(t *testing.T) {
	got := exportFromDoneRequest(studioRenderDoneRequest{
		Cut:        "tiktok",
		Index:      3,
		Type:       trendlymodels.DesignExportImage,
		Width:      1080,
		Height:     1920,
		DurationMs: 4000,
		SceneID:    "scene-3",
	}, "https://cdn/x.png", "https://cdn/x-poster.png", 4242)

	if got.CutKey != "tiktok" || got.Index != 3 || got.SceneID != "scene-3" {
		t.Errorf("the entry lost which file it is: %#v", got)
	}
	if got.Type != trendlymodels.DesignExportImage {
		t.Errorf("type = %q, want the image it was uploaded as", got.Type)
	}
	if got.URL != "https://cdn/x.png" || got.PosterURL != "https://cdn/x-poster.png" {
		t.Errorf("the entry lost its files: %#v", got)
	}
	if got.Bytes != 4242 {
		t.Errorf("bytes = %d, want the size that was measured on the object", got.Bytes)
	}

	// An untyped export is a video, which is what every export before this
	// field existed was — an attachment with type "" publishes nothing and
	// reports no error.
	if v := exportFromDoneRequest(studioRenderDoneRequest{}, "u", "", 1); v.Type != trendlymodels.DesignExportVideo {
		t.Errorf("an untyped export is %q, want a video", v.Type)
	}
}

/*
The extension is part of a key we SIGN, and it comes out of a request. The
table is what keeps it from being a path: a content type nobody recognises is
an mp4, never whatever the client wrote.
*/
func TestExportKeysCarryTheRightExtensionAndNothingElse(t *testing.T) {
	for contentType, wantExt := range map[string]string{
		"image/png":                  ".png",
		"IMAGE/PNG":                  ".png",
		"image/jpeg":                 ".jpg",
		"image/webp":                 ".webp",
		"video/mp4":                  ".mp4",
		"":                           ".mp4",
		"video/quicktime":            ".mp4",
		"image/svg+xml":              ".mp4",
		"x/x; name=../../index.html": ".mp4",
	} {
		if got := renderExtForContentType(contentType); got != wantExt {
			t.Errorf("content type %q signed a %s key, want %s", contentType, got, wantExt)
		}
	}

	// Whatever reaches the key builder, the key stays inside this design's own
	// render prefix — the write-side half of ownsStudioRenderKey.
	for _, ext := range []string{".png", "png", "", "..", "../../index.html", ".PNG", "/etc/passwd", ".toolongext"} {
		key := newStudioRenderKeyExt("b1", "d1", ext)
		if !ownsStudioRenderKey("b1", "d1", key) {
			t.Errorf("extension %q produced a key outside this design's renders: %s", ext, key)
		}
		if strings.Count(key, "/") != 3 {
			t.Errorf("extension %q produced a key with a path in it: %s", ext, key)
		}
	}

	// And the mp4 one still names an mp4 — the single-film case is unchanged.
	if !strings.HasSuffix(newStudioRenderKey("b1", "d1"), ".mp4") {
		t.Error("the film key stopped naming an mp4")
	}
}
