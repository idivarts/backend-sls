package design

import (
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

// ⚠️ mergeExport treats (cut, index) as an identity and silently drops a later
// entry at the same pair. So two files claiming slide 3 publish one of them
// twice, the carousel comes out a slide short, and which one won depends on
// upload order — the same export lands differently on a retry, with no error
// anywhere. Refusing the call is the only way that is visible.
func TestDuplicateExportIndexIsFoundBeforeAnythingIsWritten(t *testing.T) {
	files := []studioExportFile{
		{Key: "a", Index: 0},
		{Key: "b", Index: 1},
		{Key: "c", Index: 1},
	}
	got, ok := duplicateExportIndex(files)
	if !ok || got != 1 {
		t.Fatalf("duplicateExportIndex = (%d, %v), want (1, true)", got, ok)
	}

	// A well-formed carousel reports none, whatever order the files arrive in
	// — the array's position is not the slide number, Index is.
	if _, ok := duplicateExportIndex([]studioExportFile{
		{Key: "c", Index: 2}, {Key: "a", Index: 0}, {Key: "b", Index: 1},
	}); ok {
		t.Fatal("a carousel with three distinct slides was reported as duplicated")
	}
	if _, ok := duplicateExportIndex(nil); ok {
		t.Fatal("an empty list was reported as duplicated")
	}
}

// ⚠️ The design header reads the design's own renderUrl and the content screen
// reads designV3Ref.renderUrl, which design_content.go's primaryExportURL
// fills. If the two chose differently, a carousel would read as rendered in
// one place and not the other.
func TestPrimaryStudioExportPicksTheFirstVideoInPublishOrder(t *testing.T) {
	// Deliberately out of order: a retried slide lands after its successors.
	exports := []trendlymodels.DesignExport{
		{Index: 3, Type: trendlymodels.DesignExportVideo, URL: "late.mp4"},
		{Index: 0, Type: trendlymodels.DesignExportImage, URL: "first.png"},
		{Index: 1, Type: trendlymodels.DesignExportVideo, URL: "early.mp4", PosterURL: "early.png"},
	}
	got := primaryStudioExportURL(exports)
	if got.URL != "early.mp4" {
		t.Fatalf("primary = %q, want early.mp4", got.URL)
	}
	if got.PosterURL != "early.png" {
		t.Fatalf("poster = %q, want early.png", got.PosterURL)
	}
}

func TestPrimaryStudioExportFallsBackToTheFirstPhotograph(t *testing.T) {
	got := primaryStudioExportURL([]trendlymodels.DesignExport{
		{Index: 1, Type: trendlymodels.DesignExportImage, URL: "b.png"},
		{Index: 0, Type: trendlymodels.DesignExportImage, URL: "a.png"},
	})
	if got.URL != "a.png" {
		t.Fatalf("primary = %q, want a.png", got.URL)
	}
	// ⚠️ No poster: a photograph IS its own poster, and SetDesignRenderResult
	// refuses an empty one because a thumbnail URL that 404s draws a broken
	// image. Writing the same URL twice would be the same file in two fields.
	if got.PosterURL != "" {
		t.Fatalf("an all-stills export carries poster %q", got.PosterURL)
	}
}

func TestPrimaryStudioExportOfNothingIsEmptyRatherThanAPanic(t *testing.T) {
	if got := primaryStudioExportURL(nil); got.URL != "" || got.PosterURL != "" {
		t.Fatalf("primaryStudioExportURL(nil) = %+v", got)
	}
}

// The caller is holding the slice it is about to write; sorting it in place
// would reorder a list the write path reads again.
func TestPrimaryStudioExportDoesNotReorderTheCallersList(t *testing.T) {
	exports := []trendlymodels.DesignExport{
		{Index: 1, Type: trendlymodels.DesignExportImage, URL: "b.png"},
		{Index: 0, Type: trendlymodels.DesignExportImage, URL: "a.png"},
	}
	primaryStudioExportURL(exports)
	if exports[0].URL != "b.png" {
		t.Fatal("the caller's slice was sorted in place")
	}
}

// The cap exists so a design whose editor has not been taught the carousel
// limit gets a named refusal rather than a truncated carousel. It must stay
// above the carousel cap or a legitimate ten-slide export would be refused.
func TestExportCallCapLeavesRoomForAFullCarousel(t *testing.T) {
	if maxExportFilesPerCall < MaxCarouselSlides {
		t.Fatalf("one call holds %d files but a carousel may have %d",
			maxExportFilesPerCall, MaxCarouselSlides)
	}
}
