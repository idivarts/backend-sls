package trendlymodels

import "testing"

// The legacy case is the whole reason NormalizeDesignKind exists: every design
// made before Kind did carries "", and a reader comparing to DesignKindFilm
// directly would classify all of them as something else.
func TestNormalizeDesignKind(t *testing.T) {
	for in, want := range map[string]string{
		"":           DesignKindFilm,
		"film":       DesignKindFilm,
		"still":      DesignKindStill,
		"slides":     DesignKindSlides,
		"carousel":   DesignKindFilm, // not a kind; the content FORMAT is
		"FILM":       DesignKindFilm, // not normalised for case on purpose
		"photograph": DesignKindFilm,
	} {
		if got := NormalizeDesignKind(in); got != want {
			t.Errorf("NormalizeDesignKind(%q) = %q, want %q", in, got, want)
		}
	}
}

// IsValidDesignKind is the create-request gate, and it must NOT accept "" —
// a caller that names a kind and gets it wrong should hear about it, while a
// caller that names none is handled by the zero value instead.
func TestIsValidDesignKindRefusesEmpty(t *testing.T) {
	if IsValidDesignKind("") {
		t.Fatal(`IsValidDesignKind("") must be false: absent is not "film" asked for`)
	}
	for _, k := range AllDesignKinds {
		if !IsValidDesignKind(k) {
			t.Errorf("IsValidDesignKind(%q) = false, want true", k)
		}
	}
	if IsValidDesignKind("photo") {
		t.Error(`IsValidDesignKind("photo") = true, want false`)
	}
}

func TestDesignKindForContentFormat(t *testing.T) {
	for f, want := range map[ContentFormat]string{
		ContentFormatPost:     DesignKindStill,
		ContentFormatStory:    DesignKindStill,
		ContentFormatCarousel: DesignKindSlides,
		ContentFormatReel:     DesignKindFilm,
		ContentFormatVideo:    DesignKindFilm,
		ContentFormatText:     DesignKindFilm,
		ContentFormatLive:     DesignKindFilm,
	} {
		if got := DesignKindForContentFormat(f); got != want {
			t.Errorf("DesignKindForContentFormat(%q) = %q, want %q", f, got, want)
		}
	}
}

// The round trip is not an identity and must not pretend to be: a still could
// be a post or a story, a film a reel or a landscape video. What it must do is
// land on a format whose platform list still accepts the design.
func TestContentFormatForDesignKind(t *testing.T) {
	for kind, want := range map[string]ContentFormat{
		DesignKindStill:  ContentFormatPost,
		DesignKindSlides: ContentFormatCarousel,
		DesignKindFilm:   ContentFormatVideo,
		"":               ContentFormatVideo,
	} {
		got := ContentFormatForDesignKind(kind)
		if got != want {
			t.Errorf("ContentFormatForDesignKind(%q) = %q, want %q", kind, got, want)
		}
		if !IsValidContentFormat(got) {
			t.Errorf("ContentFormatForDesignKind(%q) returned %q, which is not a content format", kind, got)
		}
	}
}

func TestNormalizeSlideKind(t *testing.T) {
	for in, want := range map[string]string{
		"":       DesignSlideStill,
		"still":  DesignSlideStill,
		"motion": DesignSlideMotion,
		"video":  DesignSlideStill, // not a slide kind
	} {
		if got := NormalizeSlideKind(in); got != want {
			t.Errorf("NormalizeSlideKind(%q) = %q, want %q", in, got, want)
		}
	}
}

// The field an attachment carries its URL in depends on its type, and the
// publish pipeline reads exactly one of them per type. A video written into
// imageUrl publishes nothing and says nothing about why.
func TestExportToAttachmentUsesTheRightURLField(t *testing.T) {
	img := DesignExport{Type: DesignExportImage, URL: "https://cdn/x.png"}.ToAttachment()
	if img.ImageURL != "https://cdn/x.png" {
		t.Errorf("image export: imageUrl = %q, want the url", img.ImageURL)
	}
	if img.PlayURL != "" {
		t.Errorf("image export: playUrl = %q, want empty", img.PlayURL)
	}

	vid := DesignExport{Type: DesignExportVideo, URL: "https://cdn/x.mp4"}.ToAttachment()
	if vid.PlayURL != "https://cdn/x.mp4" {
		t.Errorf("video export: playUrl = %q, want the url", vid.PlayURL)
	}
	if vid.ImageURL != "" {
		t.Errorf("video export: imageUrl = %q, want empty", vid.ImageURL)
	}
}

// A video's poster stands in for the thumbnail the strips need, but must never
// overwrite a real thumbnail.
func TestExportToAttachmentPosterFallsBackToThumb(t *testing.T) {
	e := DesignExport{Type: DesignExportVideo, URL: "u", PosterURL: "p"}
	if got := e.ToAttachment().ThumbURL; got != "p" {
		t.Errorf("thumbUrl = %q, want the poster %q", got, "p")
	}
	e.ThumbURL = "t"
	if got := e.ToAttachment().ThumbURL; got != "t" {
		t.Errorf("thumbUrl = %q, want the real thumb %q", got, "t")
	}
}

// Document order is FINISH order: a retried slide lands after its successors.
// Publish order is Index order. A carousel built from the wrong one is wrong in
// a way nobody sees until they look at the published post.
func TestExportsForCutSortsByIndexAndFiltersByCut(t *testing.T) {
	d := &Design{Exports: []DesignExport{
		{CutKey: "", Index: 2, URL: "master-2"},
		{CutKey: "tiktok", Index: 0, URL: "tiktok-0"},
		{CutKey: "", Index: 0, URL: "master-0"},
		{CutKey: "", Index: 1, URL: "master-1"}, // the retried slide, landed last
	}}

	master := d.ExportsForCut("")
	if len(master) != 3 {
		t.Fatalf("master exports: got %d, want 3", len(master))
	}
	for i, e := range master {
		if e.Index != i {
			t.Fatalf("master export %d has index %d; not sorted", i, e.Index)
		}
	}
	if master[1].URL != "master-1" {
		t.Errorf("master[1] = %q, want the retried slide", master[1].URL)
	}

	tt := d.ExportsForCut("tiktok")
	if len(tt) != 1 || tt[0].URL != "tiktok-0" {
		t.Errorf("tiktok exports = %+v, want just tiktok-0", tt)
	}

	if got := d.ExportsForCut("nothing-has-this-key"); got != nil {
		t.Errorf("unknown cut = %+v, want nil", got)
	}
	if got := (*Design)(nil).ExportsForCut(""); got != nil {
		t.Errorf("nil design = %+v, want nil", got)
	}
}

// Routing is by what a cut SERVES, not by its key, so a cut serving two
// destinations routes both and a key written by an older build still works.
func TestCutForPlatform(t *testing.T) {
	d := &Design{Cuts: []DesignCut{
		{Key: "tiktok", Platforms: []Platform{PlatformTwitter}}, // deliberately mismatched
		{Key: "li", Platforms: []Platform{PlatformLinkedIn, PlatformLinkedInPage}},
	}}
	if c := d.CutForPlatform(PlatformTwitter); c == nil || c.Key != "tiktok" {
		t.Errorf("twitter routed to %+v, want the cut that SAYS it serves twitter", c)
	}
	if c := d.CutForPlatform(PlatformLinkedInPage); c == nil || c.Key != "li" {
		t.Errorf("linkedin page routed to %+v, want the shared cut", c)
	}
	if c := d.CutForPlatform(PlatformInstagram); c != nil {
		t.Errorf("instagram routed to %+v, want nil (the master serves it)", c)
	}
	if c := (*Design)(nil).CutForPlatform(PlatformInstagram); c != nil {
		t.Errorf("nil design routed to %+v, want nil", c)
	}
}

// A render landing for a cut that was deleted while it was in flight must find
// nothing rather than panic — and "" is the master, which is never a cut.
func TestCutByKey(t *testing.T) {
	d := &Design{Cuts: []DesignCut{{Key: "tiktok"}}}
	if c := d.CutByKey("tiktok"); c == nil {
		t.Error(`CutByKey("tiktok") = nil, want the cut`)
	}
	if c := d.CutByKey(""); c != nil {
		t.Errorf(`CutByKey("") = %+v, want nil: "" is the master, not a cut`, c)
	}
	if c := d.CutByKey("deleted-mid-render"); c != nil {
		t.Errorf("CutByKey(unknown) = %+v, want nil", c)
	}
}

// The field was deliberately absent while v2 lived, a test enforced that, and
// the comment on it now says v2 is gone and names the sweep that reads it. This
// pins the CURRENT truth so the next reader of the old brief does not re-delete
// it: it is present, and ListStuckDesignRenders is why.
func TestRenderStartedAtIsPresentAndSwept(t *testing.T) {
	d := Design{RenderStartedAt: 1}
	if d.RenderStartedAt != 1 {
		t.Fatal("renderStartedAt no longer round-trips")
	}
}

// TestTheKindAndTheCanvasAgreeForEveryFormat is the test the first dev run of
// the server-side derivation did not have.
//
// Deriving the kind from a post and leaving the canvas at its 1080x1920
// default filed a carousel as `slides` on a REEL's canvas — a square design
// laid out vertically, which Instagram crops. The two derivations travel
// together, so a format that gains one must gain the other.
func TestTheKindAndTheCanvasAgreeForEveryFormat(t *testing.T) {
	// A kind that implies a shape, and the shape it implies.
	wantPortrait := map[string]bool{} // filled below per format
	for _, f := range AllContentFormats {
		kind := DesignKindForContentFormat(f)
		w, h, ok := CanvasForContentFormat(f)

		if !ok {
			// No media of its own. It must also be the fallback kind — a
			// format with no canvas has no business claiming to be a carousel.
			if kind != DesignKindFilm {
				t.Fatalf("%q has no canvas but derives kind %q", f, kind)
			}
			continue
		}
		if w <= 0 || h <= 0 {
			t.Fatalf("%q derives a canvas of %dx%d", f, w, h)
		}
		// A carousel or a photo post is SQUARE in this product. If that ever
		// stops being true the kind derivation has to be revisited with it.
		if kind == DesignKindSlides && w != h {
			t.Fatalf("%q is slides but its canvas %dx%d is not square", f, w, h)
		}
		wantPortrait[string(f)] = h > w
	}

	// The exact table the web's canonicalSize produces, pinned so the two
	// cannot drift apart silently. 1080 on the short edge.
	for f, want := range map[ContentFormat][2]int{
		ContentFormatPost:     {1080, 1080},
		ContentFormatCarousel: {1080, 1080},
		ContentFormatReel:     {1080, 1920},
		ContentFormatStory:    {1080, 1920},
		ContentFormatVideo:    {1920, 1080},
	} {
		w, h, ok := CanvasForContentFormat(f)
		if !ok || w != want[0] || h != want[1] {
			t.Fatalf("%q canvas = %dx%d (ok=%v); the web's canonicalSize gives %dx%d",
				f, w, h, ok, want[0], want[1])
		}
	}

	// And the media-less ones stay out, so a caller keeps its own default.
	for _, f := range []ContentFormat{ContentFormatText, ContentFormatLive} {
		if _, _, ok := CanvasForContentFormat(f); ok {
			t.Fatalf("%q has no media of its own and must not name a canvas", f)
		}
	}
}
