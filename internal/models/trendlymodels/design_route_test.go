package trendlymodels

import "testing"

/*
Where a finished file lands. Three of the four cases below answer "the post",
and the two that do so by FALLBACK are the ones worth a test: a render that
cannot be routed must land somewhere rather than fail, because the file is
real, already in the bucket, and already paid for.
*/

func designWithCuts(cuts ...DesignCut) *Design { return &Design{Cuts: cuts} }

// The master cut — the design's own index.html — is every design that existed
// before cuts did, and most designs after.
func TestRouteExportsForTheMasterCutGoesToThePost(t *testing.T) {
	for _, d := range []*Design{
		nil,
		{},
		designWithCuts(DesignCut{Key: "tiktok", Platforms: []Platform{PlatformInstagram}}),
	} {
		platforms, generic := RouteExportsForCut(d, "")
		if !generic || len(platforms) != 0 {
			t.Errorf("master cut routed to %v (generic=%v), want the post", platforms, generic)
		}
	}
}

func TestRouteExportsForACutGoesToItsPlatforms(t *testing.T) {
	d := designWithCuts(
		DesignCut{Key: "instagram", Platforms: []Platform{PlatformInstagram}},
		// A cut may serve two destinations — a personal LinkedIn and a page
		// genuinely share a layout.
		DesignCut{Key: "linkedin", Platforms: []Platform{PlatformLinkedIn, PlatformLinkedInPage}},
	)

	platforms, generic := RouteExportsForCut(d, "linkedin")
	if generic {
		t.Fatal("a cut with platforms was routed to the post, which would overwrite the generic media")
	}
	if len(platforms) != 2 || platforms[0] != PlatformLinkedIn || platforms[1] != PlatformLinkedInPage {
		t.Fatalf("platforms = %v, want both LinkedIn destinations", platforms)
	}

	if p, g := RouteExportsForCut(d, "instagram"); g || len(p) != 1 || p[0] != PlatformInstagram {
		t.Errorf("instagram cut routed to %v (generic=%v)", p, g)
	}
}

/*
A studio-render/done naming a cut that is no longer on the design is a real
sequence: the user deleted the TikTok cut while its render was still uploading.
The file finished anyway. Refusing it would turn a tidy-up into a 500 and lose
a render the org was charged for; landing it on the post is wrong in a way the
user can see and undo.
*/
func TestRouteExportsForAnUnknownCutFallsBackToThePost(t *testing.T) {
	d := designWithCuts(DesignCut{Key: "instagram", Platforms: []Platform{PlatformInstagram}})
	platforms, generic := RouteExportsForCut(d, "tiktok")
	if !generic || len(platforms) != 0 {
		t.Errorf("a deleted cut routed to %v (generic=%v), want the post", platforms, generic)
	}
}

// A cut that serves no destination has nowhere of its own to land. It is a
// half-made cut — created, never pointed at a platform — and its render is
// still a file somebody asked for.
func TestRouteExportsForACutWithNoPlatformsFallsBackToThePost(t *testing.T) {
	d := designWithCuts(DesignCut{Key: "tiktok", Src: "cuts/tiktok.html"})
	platforms, generic := RouteExportsForCut(d, "tiktok")
	if !generic || len(platforms) != 0 {
		t.Errorf("a platformless cut routed to %v (generic=%v), want the post", platforms, generic)
	}
}
