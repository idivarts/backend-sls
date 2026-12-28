package ai

import (
	"strings"
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

/*
What the studio chat is told about where a film is going. The halves that read
a Firestore are tested on dev; everything below is the text, which is the part
that can be wrong in a way nobody notices until a film comes back laid out for
the wrong band.
*/

func cutOf(key string, state string, prefix string) trendlymodels.DesignCut {
	return trendlymodels.DesignCut{
		Key:            key,
		Src:            trendlymodels.CutSrcForKey(key),
		Platforms:      []trendlymodels.Platform{key},
		Width:          1080,
		Height:         1920,
		RenderStatus:   state,
		RenderedPrefix: prefix,
	}
}

// ⚠️ THE LINE THIS FEATURE DRAWS. Creating cuts is a person's press on Export
// and nothing else (§7.5, settled) — so the block may say a cut list exists and
// must never say how to add to it. A model handed "create a cut for TikTok" as
// an affordance would cut on its own initiative, which is the one behaviour the
// two-action design exists to prevent.
func TestTheCutBlockNamesNoWayToMakeACut(t *testing.T) {
	d := &trendlymodels.Design{
		Kind:          trendlymodels.DesignKindFilm,
		ProjectPrefix: "design-projects/b/d/4",
		Cuts:          []trendlymodels.DesignCut{cutOf("instagram", trendlymodels.DesignCutPending, "")},
	}
	got := strings.ToLower(designCutsBlock(d))
	for _, forbidden := range []string{"create a cut", "create the cuts", "add a cut", "create_cut", "new cut for"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("the cut block offers %q:\n%s", forbidden, got)
		}
	}
	// It does say what the model MAY do with one.
	if !strings.Contains(got, "ordinary project write") {
		t.Errorf("the block does not say a cut is edited like any other file:\n%s", got)
	}
}

func TestTheCutBlockIsEmptyWithoutCuts(t *testing.T) {
	if got := designCutsBlock(&trendlymodels.Design{}); got != "" {
		t.Fatalf("block = %q, want nothing for a design with no cuts", got)
	}
}

// "stale" means nothing to a model; the consequence does.
func TestAStaleCutIsDescribedByItsConsequence(t *testing.T) {
	d := &trendlymodels.Design{
		Kind:          trendlymodels.DesignKindFilm,
		ProjectPrefix: "design-projects/b/d/4",
		Cuts: []trendlymodels.DesignCut{
			cutOf("instagram", trendlymodels.DesignCutRendered, "design-projects/b/d/3"),
		},
	}
	got := designCutsBlock(d)
	if !strings.Contains(got, "older revision") {
		t.Fatalf("a stale cut is not described as out of date:\n%s", got)
	}
	if strings.Contains(got, "stale") {
		t.Errorf("the block uses the chip's word rather than the consequence:\n%s", got)
	}
}

// A failing safe-zone check is NAMED and never a blocker (§7.9.4, settled).
func TestTheGatesWarningsAreNamedOnTheCut(t *testing.T) {
	c := cutOf("instagram", trendlymodels.DesignCutPending, "")
	c.CheckWarnings = []string{"the CTA leaves the band at 5.2s"}
	got := designCutsBlock(&trendlymodels.Design{Cuts: []trendlymodels.DesignCut{c}})
	if !strings.Contains(got, "the CTA leaves the band at 5.2s") {
		t.Fatalf("the warning is not named:\n%s", got)
	}
	for _, forbidden := range []string{"cannot export", "blocked", "refuse"} {
		if strings.Contains(strings.ToLower(got), forbidden) {
			t.Errorf("a warning reads as a blocker (%q):\n%s", forbidden, got)
		}
	}
}

// ─── The format facts ────────────────────────────────────────────────────────

// The numbers come from PlatformFormats, which is the reviewed table. A model
// that guesses lays a caption under the platform's own furniture.
func TestTheFormatFactsCarryEachSurfacesGeometry(t *testing.T) {
	got := platformFormatFactsBlock(trendlymodels.DesignKindFilm,
		[]trendlymodels.Platform{trendlymodels.PlatformInstagram, trendlymodels.PlatformYouTube})
	for _, want := range []string{"Instagram Reels", "YouTube Shorts", "1080x1920", "reels", "shorts"} {
		if !strings.Contains(got, want) {
			t.Errorf("the facts block is missing %q:\n%s", want, got)
		}
	}
	// And the intersection band, with the warning that a per-platform cut gets
	// a wider one — which is the reason a cut is worth making at all.
	if !strings.Contains(got, "288-1248px") || !strings.Contains(got, "672px") {
		t.Errorf("the safe band is not stated:\n%s", got)
	}
	if !strings.Contains(got, "INTERSECTION") {
		t.Errorf("the band is not marked as the intersection:\n%s", got)
	}
}

// A still has no duration cap and no video canvas to state, and saying
// "cut at 1080x1920, up to 90s" over a photograph is a fact about something
// else.
func TestAStillIsNotToldAboutVideo(t *testing.T) {
	got := platformFormatFactsBlock(trendlymodels.DesignKindStill,
		[]trendlymodels.Platform{trendlymodels.PlatformInstagram})
	if strings.Contains(got, "up to 90s") || strings.Contains(got, "cut at") {
		t.Errorf("a still is told about video:\n%s", got)
	}
	if strings.Contains(got, "Instagram Reels") {
		t.Errorf("a still's chip names the Reels surface:\n%s", got)
	}
	if !strings.Contains(got, "2200") {
		t.Errorf("the caption cap is missing:\n%s", got)
	}
}

func TestTheFormatFactsAreEmptyWithoutPlatforms(t *testing.T) {
	if got := platformFormatFactsBlock(trendlymodels.DesignKindFilm, nil); got != "" {
		t.Fatalf("block = %q, want nothing", got)
	}
}

// ⚠️ The facts and the playbooks must describe the SAME surfaces. They cap
// independently otherwise, and a design gets Instagram's geometry beside
// Reddit's craft rules — two true halves that are about different films.
func TestTheFactsAndThePlaybooksSelectTheSameSurfaces(t *testing.T) {
	all := []trendlymodels.Platform{
		trendlymodels.PlatformReddit, trendlymodels.PlatformFacebook,
		trendlymodels.PlatformTwitter, trendlymodels.PlatformLinkedIn,
		trendlymodels.PlatformLinkedInPage, trendlymodels.PlatformYouTube,
		trendlymodels.PlatformInstagram,
	}
	keys := platformsInPlaybookOrder(all)
	if len(keys) != maxPlatformPlaybooks {
		t.Fatalf("selected %d surfaces, want the cap of %d", len(keys), maxPlatformPlaybooks)
	}
	facts := platformFormatFactsBlock(trendlymodels.DesignKindFilm, all)
	play := platformPlaybookBlock(all)
	for _, p := range keys {
		if !strings.Contains(play, strings.ToUpper(string(p))) &&
			!strings.Contains(strings.ToUpper(play), strings.ToUpper(trendlymodels.PlatformLabel(p))) {
			t.Errorf("%s is selected but has no playbook block", p)
		}
		if !strings.Contains(facts, trendlymodels.PlatformLabel(p)) {
			t.Errorf("%s is selected but has no facts line:\n%s", p, facts)
		}
	}
	// linkedin_page folds into linkedin on both sides rather than taking a slot.
	if strings.Contains(facts, "LinkedIn page") {
		t.Errorf("linkedin_page took its own facts line:\n%s", facts)
	}
}
