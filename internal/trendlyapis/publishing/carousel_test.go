package publishing

import (
	"strings"
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

// Every rule in carousel.go is only observable on a real social account, and
// publishing to one to find out is not a test. These stand in for that.

func carousel(attachments ...trendlymodels.ContentAttachment) *trendlymodels.Content {
	return &trendlymodels.Content{ContentFormat: "carousel", Attachments: attachments}
}

func image(url string) trendlymodels.ContentAttachment {
	return trendlymodels.ContentAttachment{Type: "image", ImageURL: url}
}

func video(url string) trendlymodels.ContentAttachment {
	return trendlymodels.ContentAttachment{Type: "video", PlayURL: url}
}

// ⚠️ THE BUG THIS WHOLE PHASE CLOSES. `imageURLs` selects on ImageURL != "",
// so a motion slide — whose URL lives in PlayURL — was not in the child list
// at all. It published silently without that slide.
func TestInstagramCarouselKeepsVideoSlides(t *testing.T) {
	children, dropped, err := instagramCarousel(carousel(
		image("1.png"), video("2.mp4"), image("3.png"), video("4.mp4"), image("5.png"),
	))
	if err != nil {
		t.Fatalf("a 5-slide mixed carousel was refused: %v", err)
	}
	if dropped != 0 {
		t.Fatalf("dropped %d of 5 slides", dropped)
	}
	if len(children) != 5 {
		t.Fatalf("built %d children from 5 slides", len(children))
	}
	wantURLs := []string{"1.png", "2.mp4", "3.png", "4.mp4", "5.png"}
	wantVideo := []bool{false, true, false, true, false}
	for i, c := range children {
		if c.URL != wantURLs[i] {
			t.Fatalf("child %d is %q, want %q — order is the attachments array's order", i, c.URL, wantURLs[i])
		}
		if c.IsVideo != wantVideo[i] {
			t.Fatalf("child %d (%s) IsVideo=%v, want %v", i, c.URL, c.IsVideo, wantVideo[i])
		}
	}
}

// ⚠️ A two-slide carousel with ONE motion slide used to fail the minimum
// complaining it needed "at least 2 images" — about a carousel that had two.
// The message a user reads was as wrong as the behaviour.
func TestInstagramCarouselOfTwoWithOneVideoPublishes(t *testing.T) {
	children, _, err := instagramCarousel(carousel(image("1.png"), video("2.mp4")))
	if err != nil {
		t.Fatalf("refused: %v", err)
	}
	if len(children) != 2 {
		t.Fatalf("built %d children", len(children))
	}
}

// An all-video carousel is legal on Instagram and had no path at all before:
// every child came from imageURLs, so the list was empty and the post failed
// the minimum.
func TestInstagramCarouselOfVideosOnly(t *testing.T) {
	children, _, err := instagramCarousel(carousel(video("1.mp4"), video("2.mp4")))
	if err != nil {
		t.Fatalf("refused: %v", err)
	}
	if len(children) != 2 || !children[0].IsVideo || !children[1].IsVideo {
		t.Fatalf("built %+v", children)
	}
}

// Fewer than two slides is not a carousel, and the refusal must say what it
// actually counted rather than what kind it expected.
func TestInstagramCarouselRefusesFewerThanTwoSlides(t *testing.T) {
	_, _, err := instagramCarousel(carousel(image("1.png")))
	if err == nil {
		t.Fatal("a one-slide carousel was accepted")
	}
	if !strings.Contains(err.Error(), "at least 2 slides") {
		t.Fatalf("refusal reads %q; it must talk about SLIDES, not images", err)
	}
	if !strings.Contains(err.Error(), "has 1") {
		t.Fatalf("refusal %q does not say how many it counted", err)
	}
}

// ⚠️ TRUNCATE, do not refuse. Instagram takes the first ten children and
// ignores the rest in silence, so an eleventh slide is not an error a user can
// act on — reporting the drop is the only way it becomes sayable at all.
func TestInstagramCarouselTruncatesPastTenAndSaysHowMany(t *testing.T) {
	var attachments []trendlymodels.ContentAttachment
	for i := 0; i < 13; i++ {
		attachments = append(attachments, image("slide.png"))
	}
	children, dropped, err := instagramCarousel(carousel(attachments...))
	if err != nil {
		t.Fatalf("a 13-slide carousel was refused rather than truncated: %v", err)
	}
	if len(children) != MaxInstagramCarousel {
		t.Fatalf("published %d children, want %d", len(children), MaxInstagramCarousel)
	}
	if dropped != 3 {
		t.Fatalf("reported %d dropped, want 3", dropped)
	}
}

// An attachment with neither URL is a container the Graph API refuses halfway
// through a carousel — which fails the whole post after some children already
// exist, so the retry starts from a partial state.
func TestInstagramCarouselSkipsAnAttachmentWithNoUrl(t *testing.T) {
	children, _, err := instagramCarousel(carousel(
		image("1.png"),
		trendlymodels.ContentAttachment{Type: "image"},
		image("3.png"),
	))
	if err != nil {
		t.Fatalf("refused: %v", err)
	}
	if len(children) != 2 || children[1].URL != "3.png" {
		t.Fatalf("built %+v", children)
	}
}

// ⚠️ LinkedIn has no mixed carousel: organic multi-image takes images only.
// The subset keeps the photographs IN ORDER and reports how many video slides
// it set aside, so the message can name the platform and the slides.
func TestLinkedInImageSubsetDropsTheVideoSlides(t *testing.T) {
	got, err := linkedInImageSubset(carousel(
		image("1.png"), video("2.mp4"), image("3.png"), video("4.mp4"), image("5.png"),
	))
	if err != nil {
		t.Fatalf("refused: %v", err)
	}
	if got.DroppedVideos != 2 {
		t.Fatalf("reported %d dropped video slides, want 2", got.DroppedVideos)
	}
	urls := got.URLs
	want := []string{"1.png", "3.png", "5.png"}
	if len(urls) != len(want) {
		t.Fatalf("kept %v, want %v", urls, want)
	}
	for i := range want {
		if urls[i] != want[i] {
			t.Fatalf("kept %v, want %v", urls, want)
		}
	}
}

// Nothing to make a multi-image post out of. Publishing the one photograph as
// a single-image post would silently turn a carousel into something else.
func TestLinkedInImageSubsetRefusesWhenTooFewImagesRemain(t *testing.T) {
	got, err := linkedInImageSubset(carousel(image("1.png"), video("2.mp4"), video("3.mp4")))
	if err == nil {
		t.Fatal("a carousel with one image left was accepted")
	}
	if got.DroppedVideos != 2 {
		t.Fatalf("reported %d dropped, want 2", got.DroppedVideos)
	}
	// ⚠️ The message must NAME THE PLATFORM. "2 slides were dropped" is a bug
	// report; naming LinkedIn is something a person can decide about.
	if !strings.Contains(err.Error(), "LinkedIn") {
		t.Fatalf("refusal %q does not name the platform", err)
	}
}

func TestLinkedInImageSubsetCapsAtTwenty(t *testing.T) {
	var attachments []trendlymodels.ContentAttachment
	for i := 0; i < 25; i++ {
		attachments = append(attachments, image("slide.png"))
	}
	got, err := linkedInImageSubset(carousel(attachments...))
	if err != nil {
		t.Fatalf("refused: %v", err)
	}
	if len(got.URLs) != MaxLinkedInMultiImage {
		t.Fatalf("kept %d, want %d", len(got.URLs), MaxLinkedInMultiImage)
	}
	// ⚠️ The five that did not fit must be REPORTED, not merely absent.
	// Reporting only dropped videos is what made a 25-photograph carousel
	// publish 20 slides, say "published", and mention the loss nowhere.
	if got.DroppedImages != 5 {
		t.Fatalf("reported %d dropped photographs, want 5", got.DroppedImages)
	}
	if !strings.Contains(got.Note(), "20-image limit") {
		t.Fatalf("note %q does not say why five slides are missing", got.Note())
	}
}

// ⚠️ A refusal classifyPublishError cannot read as VALIDATION falls through
// to "transient", and the app offers a retry on something that will fail
// identically forever. Every refusal from this file must carry one of its
// words.
func TestEveryLinkedInRefusalReadsAsValidationNotTransient(t *testing.T) {
	for _, tc := range []struct {
		name string
		ct   *trendlymodels.Content
	}{
		{"one image and two videos", carousel(image("1.png"), video("2.mp4"), video("3.mp4"))},
		{"a single image, no video at all", carousel(image("1.png"))},
		{"nothing usable", carousel()},
	} {
		_, err := linkedInImageSubset(tc.ct)
		if err == nil {
			t.Fatalf("%s: accepted", tc.name)
		}
		if got := classifyPublishError(err); got != "validation" {
			t.Fatalf("%s: %q classified %q, want validation", tc.name, err, got)
		}
	}
}

// ⚠️ A carousel too small for LinkedIn with NO video in it must not be
// blamed on video. This case also USED TO PUBLISH — before the carousel test
// moved ahead of the video test, a one-image carousel fell through to the
// single-image path — so the refusal has to be accurate about what happened.
func TestASmallCarouselWithNoVideoIsNotBlamedOnVideo(t *testing.T) {
	_, err := linkedInImageSubset(carousel(image("1.png")))
	if err == nil {
		t.Fatal("accepted")
	}
	if strings.Contains(err.Error(), "video") || strings.Contains(err.Error(), "motion") {
		t.Fatalf("refusal %q blames video on a carousel that has none", err)
	}
}

// ⚠️ One definition of "is this a carousel", because the format decides which
// branch EVERY publisher takes. A platform that spelled the test differently
// would publish a carousel as something else for that platform only — and on
// LinkedIn specifically, as a single video post of one slide.
func TestIsCarouselIsToleranceOfCaseAndPadding(t *testing.T) {
	for _, format := range []string{"carousel", "Carousel", "CAROUSEL", " carousel "} {
		if !isCarousel(&trendlymodels.Content{ContentFormat: format}) {
			t.Fatalf("%q did not read as a carousel", format)
		}
	}
	for _, format := range []string{"post", "reel", "video", "story", ""} {
		if isCarousel(&trendlymodels.Content{ContentFormat: format}) {
			t.Fatalf("%q read as a carousel", format)
		}
	}
}

// ── Publishing only the destinations that are ready ──────────────────────────
//
// A post ready on Instagram and not on YouTube must be able to go out to
// Instagram. The app used to achieve that by REMOVING YouTube from the post,
// which is a persisted field — so the account was gone for good and there was
// nothing left to publish to when its cut finally rendered.
//
// The subset is unvalidated by design; these pin why that is safe.

func TestASubsetOnlySelectsAmongThePostsOwnDestinations(t *testing.T) {
	ct := &trendlymodels.Content{
		Destinations: []trendlymodels.ContentDestination{
			{SocialAccountID: "ig-1", Platform: "instagram"},
			{SocialAccountID: "yt-1", Platform: "youtube"},
		},
	}
	// Naming an account that is not on this post adds nothing.
	got := buildSeedResults(ct, map[string]bool{"someone-elses-account": true})
	if len(got) != 2 {
		t.Fatalf("seeded %d results for a 2-destination post", len(got))
	}
	for _, r := range got {
		if r.SocialAccountID == "someone-elses-account" {
			t.Fatal("a foreign account id reached the publish state")
		}
	}
}

func TestASubsetCarriesTheOthersForwardRatherThanDroppingThem(t *testing.T) {
	ct := &trendlymodels.Content{
		Destinations: []trendlymodels.ContentDestination{
			{SocialAccountID: "ig-1", Platform: "instagram"},
			{SocialAccountID: "yt-1", Platform: "youtube"},
		},
	}
	got := buildSeedResults(ct, map[string]bool{"ig-1": true})
	if len(got) != 2 {
		t.Fatalf("the post still has 2 destinations; got %d results", len(got))
	}
	var yt *trendlymodels.ContentPublishResult
	for i := range got {
		if got[i].SocialAccountID == "yt-1" {
			yt = &got[i]
		}
	}
	if yt == nil {
		t.Fatal("YouTube fell out of the post's publish state entirely — the very bug this replaces")
	}
	if yt.Status == pubStatusPublishing {
		t.Fatalf("YouTube was not in the subset, so it must not read as publishing; got %q", yt.Status)
	}
	// ⚠️ And it must say WHY, or it is a one-way door: Retry sweeps on this
	// reason, so a bare "skipped" leaves the account invisible to the only
	// path that could still publish it.
	if yt.Error != PubSkipHeldBack {
		t.Fatalf("a held-back destination reads %q; Retry keys on %q", yt.Error, PubSkipHeldBack)
	}
}

func TestTheTwoSkipReasonsAreNotInterchangeable(t *testing.T) {
	// A platform the content does not target must NEVER be retried — doing so
	// publishes somewhere nobody asked for. A held-back one must.
	ct := &trendlymodels.Content{
		Platforms: []string{"instagram"},
		Destinations: []trendlymodels.ContentDestination{
			{SocialAccountID: "ig-1", Platform: "instagram"},
			{SocialAccountID: "yt-1", Platform: "youtube"},
		},
	}
	got := buildSeedResults(ct, map[string]bool{"ig-1": true})
	for _, r := range got {
		if r.SocialAccountID == "yt-1" {
			if r.Error != PubSkipNotTargeted {
				t.Fatalf("an untargeted platform reads %q, want %q", r.Error, PubSkipNotTargeted)
			}
			if r.Error == PubSkipHeldBack {
				t.Fatal("an untargeted platform must not look retryable")
			}
		}
	}
	if PubSkipNotTargeted == PubSkipHeldBack {
		t.Fatal("the two reasons collapsed into one; Retry can no longer tell them apart")
	}
}

func TestAnEmptySubsetIsEveryDestination(t *testing.T) {
	ct := &trendlymodels.Content{
		Destinations: []trendlymodels.ContentDestination{
			{SocialAccountID: "ig-1", Platform: "instagram"},
			{SocialAccountID: "yt-1", Platform: "youtube"},
		},
	}
	got := buildSeedResults(ct, map[string]bool{})
	if len(got) != 2 {
		t.Fatalf("got %d results", len(got))
	}
	for _, r := range got {
		if r.Status != pubStatusPublishing {
			t.Fatalf("%s reads %q; an empty subset must publish everything", r.SocialAccountID, r.Status)
		}
	}
}
