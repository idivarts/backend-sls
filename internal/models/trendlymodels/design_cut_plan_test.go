package trendlymodels

import "testing"

/*
The offer is the one piece of this feature the user actually presses, and both
of its failure modes are quiet. Offering a cut on a single-platform post
charges a second render to produce a file identical to the master's; offering
one on a standalone design asks a question that has no answer. So the rules are
a pure function over the design and its post, and these are its tests.
*/

func filmFor(contentID string, cuts ...DesignCut) *Design {
	return &Design{
		ContentID: contentID,
		Kind:      DesignKindFilm,
		Format:    DesignFormat{Width: 1080, Height: 1920, FPS: 30},
		Cuts:      cuts,
	}
}

func planKeys(ps []DesignCutPlan) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.Key)
	}
	return out
}

func samePlan(t *testing.T, got []DesignCutPlan, want ...string) {
	t.Helper()
	g := planKeys(got)
	if len(g) != len(want) {
		t.Fatalf("plan = %v, want %v", g, want)
	}
	for i := range want {
		if g[i] != want[i] {
			t.Fatalf("plan = %v, want %v", g, want)
		}
	}
}

// ─── When no offer is made at all ────────────────────────────────────────────

// §7.9.3, settled: a standalone design cuts for nothing, and no offer is made.
// Link or create a post first and the offer appears from then on.
func TestNoOfferWithoutAPost(t *testing.T) {
	got := OfferDesignCuts(filmFor(""), []Platform{PlatformInstagram, PlatformYouTube}, false)
	if got.Offer || got.Reason != CutOfferNoPost {
		t.Fatalf("offer = %+v, want no offer because %q", got, CutOfferNoPost)
	}
	if len(got.Plan) != 0 {
		t.Errorf("plan = %v, want nothing to offer", planKeys(got.Plan))
	}
}

// A design can point at a post that is gone — deleting a content clears the
// link, but a crash between the two writes does not.
func TestNoOfferWhenThePostIsGone(t *testing.T) {
	got := OfferDesignCuts(filmFor("c1"), nil, true)
	if got.Offer || got.Reason != CutOfferPostMissing {
		t.Fatalf("offer = %+v, want no offer because %q", got, CutOfferPostMissing)
	}
}

func TestNoOfferWhenThePostTargetsNowhere(t *testing.T) {
	got := OfferDesignCuts(filmFor("c1"), nil, false)
	if got.Offer || got.Reason != CutOfferNoPlatforms {
		t.Fatalf("offer = %+v, want no offer because %q", got, CutOfferNoPlatforms)
	}
}

// "A single-platform post behaves exactly as it does today: no chips worth
// showing, no variation document, no extra render." The master IS the cut.
func TestNoOfferForASinglePlatformPost(t *testing.T) {
	got := OfferDesignCuts(filmFor("c1"), []Platform{PlatformInstagram}, false)
	if got.Offer || got.Reason != CutOfferSinglePlatform {
		t.Fatalf("offer = %+v, want no offer because %q", got, CutOfferSinglePlatform)
	}
}

// ⚠️ Counted AFTER grouping. A post going to a personal LinkedIn and a LinkedIn
// page targets two platforms and needs ONE cut, which the master already is —
// offering a cut there would charge a render to produce the identical file.
func TestTheLinkedInPairIsStillOneCutAndSoNoOffer(t *testing.T) {
	got := OfferDesignCuts(filmFor("c1"),
		[]Platform{PlatformLinkedIn, PlatformLinkedInPage}, false)
	if got.Offer || got.Reason != CutOfferSinglePlatform {
		t.Fatalf("offer = %+v, want no offer because %q", got, CutOfferSinglePlatform)
	}
	samePlan(t, got.Plan, PlatformLinkedIn)
	if len(got.Plan[0].Platforms) != 2 {
		t.Errorf("the one cut serves %v, want both LinkedIn destinations", got.Plan[0].Platforms)
	}
}

// Once cuts exist, Export renders every one of them without asking again.
func TestNoOfferOnceCutsExist(t *testing.T) {
	d := filmFor("c1", cut("instagram"))
	got := OfferDesignCuts(d, []Platform{PlatformInstagram, PlatformYouTube}, false)
	if got.Offer || got.Reason != CutOfferCutsExist {
		t.Fatalf("offer = %+v, want no offer because %q", got, CutOfferCutsExist)
	}
	// The plan still comes back, so a chip row can see that YouTube — a platform
	// the post may have gained after the cuts were made — has no cut of its own.
	samePlan(t, got.Plan, PlatformInstagram, PlatformYouTube)
	if !got.Plan[0].Exists || got.Plan[1].Exists {
		t.Errorf("exists = %v/%v, want instagram true and youtube false",
			got.Plan[0].Exists, got.Plan[1].Exists)
	}
	if len(MissingCutPlans(got.Plan)) != 1 {
		t.Errorf("missing = %v, want only youtube", planKeys(MissingCutPlans(got.Plan)))
	}
}

// ─── When it is made ─────────────────────────────────────────────────────────

func TestOfferOneCutPerPlatform(t *testing.T) {
	got := OfferDesignCuts(filmFor("c1"),
		[]Platform{PlatformYouTube, PlatformInstagram, PlatformTwitter}, false)
	if !got.Offer || got.Reason != "" {
		t.Fatalf("offer = %+v, want an offer with no reason", got)
	}
	// Chip order, not the post's order: the platform people look for first is
	// the first chip.
	samePlan(t, got.Plan, PlatformInstagram, PlatformYouTube, PlatformTwitter)
}

// ⚠️ Reels and Shorts share a canvas and are STILL two cuts. The renderer ships
// a different safe-zone preset for each, which is the entire reason a cut is a
// platform and not an aspect ratio — folding them would undo the decision.
func TestTwoNineBySixteenPlatformsAreTwoCuts(t *testing.T) {
	got := OfferDesignCuts(filmFor("c1"),
		[]Platform{PlatformInstagram, PlatformYouTube}, false)
	samePlan(t, got.Plan, PlatformInstagram, PlatformYouTube)
	if got.Plan[0].Width != got.Plan[1].Width || got.Plan[0].Height != got.Plan[1].Height {
		t.Fatalf("canvases differ (%dx%d vs %dx%d) — the point of this test is that they do not",
			got.Plan[0].Width, got.Plan[0].Height, got.Plan[1].Width, got.Plan[1].Height)
	}
	if got.Plan[0].SafeZone == got.Plan[1].SafeZone {
		t.Errorf("both cuts use the %q preset; they are two cuts because the presets differ",
			got.Plan[0].SafeZone)
	}
	if got.Plan[0].SafeZone != SafeZoneReels || got.Plan[1].SafeZone != SafeZoneShorts {
		t.Errorf("presets = %q/%q, want %q/%q",
			got.Plan[0].SafeZone, got.Plan[1].SafeZone, SafeZoneReels, SafeZoneShorts)
	}
}

// A film takes the platform's own primary video canvas, which is what the facts
// table is for; a cut laid out at the master's size for every platform would be
// one render per platform of the same frame.
func TestAFilmCutTakesThePlatformsCanvas(t *testing.T) {
	d := filmFor("c1")
	got := PlanDesignCuts(d, []Platform{PlatformLinkedIn})
	if got[0].Width != 1920 || got[0].Height != 1080 {
		t.Fatalf("linkedin film cut = %dx%d, want 1920x1080 from the facts table",
			got[0].Width, got[0].Height)
	}
}

// A still or a carousel takes the DESIGN'S canvas: we have no reviewed
// per-platform image geometry, and inventing one is what platform_formats.go
// refuses to do. Instagram also crops every carousel child to the first item's
// aspect, so one canvas per design is the conservative answer anyway.
func TestAStillCutTakesTheDesignsOwnCanvas(t *testing.T) {
	d := filmFor("c1")
	d.Kind = DesignKindStill
	d.Format = DesignFormat{Width: 1080, Height: 1080}
	got := PlanDesignCuts(d, []Platform{PlatformLinkedIn})
	if got[0].Width != 1080 || got[0].Height != 1080 {
		t.Fatalf("still cut = %dx%d, want the design's own 1080x1080", got[0].Width, got[0].Height)
	}
}

// A surface with no video figure in the table — Reddit — falls back to the
// design's canvas rather than to 0x0, which would be a cut nothing can render.
func TestAPlatformWithNoVideoCanvasFallsBackToTheDesigns(t *testing.T) {
	got := PlanDesignCuts(filmFor("c1"), []Platform{PlatformReddit})
	if got[0].Width != 1080 || got[0].Height != 1920 {
		t.Fatalf("reddit cut = %dx%d, want the design's own canvas", got[0].Width, got[0].Height)
	}
}

// A chip for a film names the video SURFACE; one for a photograph names the
// platform. "Instagram Reels" over a still is simply wrong.
func TestTheChipNamesTheSurfaceForAFilmAndThePlatformForAStill(t *testing.T) {
	film := PlanDesignCuts(filmFor("c1"), []Platform{PlatformInstagram, PlatformYouTube})
	if film[0].Name != "Instagram Reels" || film[1].Name != "YouTube Shorts" {
		t.Errorf("film chips = %q/%q, want the surfaces", film[0].Name, film[1].Name)
	}
	d := filmFor("c1")
	d.Kind = DesignKindSlides
	still := PlanDesignCuts(d, []Platform{PlatformInstagram, PlatformYouTube})
	if still[0].Name != "Instagram" || still[1].Name != "YouTube" {
		t.Errorf("carousel chips = %q/%q, want the platforms", still[0].Name, still[1].Name)
	}
}

func TestTheLinkedInPairsChipNamesBoth(t *testing.T) {
	got := PlanDesignCuts(filmFor("c1"),
		[]Platform{PlatformLinkedIn, PlatformLinkedInPage, PlatformInstagram})
	samePlan(t, got, PlatformInstagram, PlatformLinkedIn)
	if got[1].Name != "LinkedIn + LinkedIn page" {
		t.Errorf("chip = %q, want both destinations named", got[1].Name)
	}
}

// A platform this build has no facts for still gets a cut, at the design's own
// canvas — one somebody can reframe. Dropping it would leave a destination with
// no film and nothing saying why.
func TestAnUnknownPlatformStillGetsACut(t *testing.T) {
	got := PlanDesignCuts(filmFor("c1"), []Platform{PlatformInstagram, "threads"})
	samePlan(t, got, PlatformInstagram, "threads")
	if got[1].Name != "threads" {
		t.Errorf("chip = %q, want the raw key so it is visibly unknown", got[1].Name)
	}
	if got[1].SafeZone != SafeZoneStandard {
		t.Errorf("preset = %q, want %q — the preset that assumes no furniture",
			got[1].SafeZone, SafeZoneStandard)
	}
}

func TestAPostListingAPlatformTwiceIsStillOneCut(t *testing.T) {
	got := PlanDesignCuts(filmFor("c1"),
		[]Platform{PlatformInstagram, PlatformInstagram})
	samePlan(t, got, PlatformInstagram)
	if len(got[0].Platforms) != 1 {
		t.Errorf("the cut serves %v, want instagram once", got[0].Platforms)
	}
}

// The src a plan hands to AddDesignCuts has to be one the writer accepts —
// otherwise the offer promises a cut the backend then refuses to create.
func TestEveryPlannedCutIsOneTheWriterAccepts(t *testing.T) {
	plan := PlanDesignCuts(filmFor("c1"), []Platform{
		PlatformInstagram, PlatformYouTube, PlatformFacebook,
		PlatformLinkedIn, PlatformLinkedInPage, PlatformTwitter, PlatformReddit,
	})
	cuts := make([]DesignCut, 0, len(plan))
	for _, p := range plan {
		cuts = append(cuts, p.ToDesignCut())
	}
	if _, err := upsertCuts(nil, cuts, false, 1); err != nil {
		t.Fatalf("the planner produced cuts the writer refuses: %v", err)
	}
	// And a plan for every platform at once stays under the cap, or the offer
	// would be one nobody can accept.
	if len(cuts) > MaxDesignCuts {
		t.Fatalf("every platform at once is %d cuts, over the cap of %d", len(cuts), MaxDesignCuts)
	}
}

// ToDesignCut carries identity and no history: a plan cannot claim a cut is
// already rendered.
func TestAPlanCarriesNoRenderHistory(t *testing.T) {
	c := DesignCutPlan{Key: "instagram", Src: "cuts/instagram.html"}.ToDesignCut()
	if c.RenderStatus != "" || c.RenderedAt != 0 || c.ThumbURL != "" || len(c.CheckWarnings) != 0 {
		t.Fatalf("plan produced history: %+v", c)
	}
}
