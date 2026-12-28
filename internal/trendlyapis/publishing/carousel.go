package publishing

// What a carousel is made of, per platform.
//
// ── The bug this file exists to close ───────────────────────────────────────
// `publishToInstagram`'s carousel case collected its children from
// `imageURLs(ct)`, which selects on `ImageURL != ""`. A video attachment has
// no ImageURL — its URL is in PlayURL — so a motion slide was simply NOT
// THERE. Three things followed, all silent:
//
//   - a mixed carousel published with its photographs only, in an order with
//     holes in it, and nothing anywhere said a slide had been dropped;
//   - a two-slide carousel with one motion slide failed `len(urls) < 2`
//     reporting "carousel needs at least 2 images" — about a carousel that had
//     two;
//   - an eleventh slide was sent to an API that takes ten children and ignores
//     the rest without comment.
//
// ── Why the rules are pure functions here ──────────────────────────────────
// Every one of them is only observable on a real social account. Publishing to
// one to find out is not a test, so the decisions — which attachments become
// children, in what order, of what kind, and what the refusal says when there
// are not enough — are separated from the Graph calls that act on them.
//
// ── Why LinkedIn has its own answer ────────────────────────────────────────
// LinkedIn has no mixed carousel. Organic multi-image posts take images only;
// video is a different post type entirely, and documented organic carousels
// are sponsored-only. So the same carousel reaches LinkedIn as its IMAGE
// SUBSET — and that has to be decided deliberately, because the publisher's
// existing order of tests (`if video := firstVideoURL(ct); video != ""`) would
// otherwise see the motion slide first and publish the whole carousel as a
// single video post of slide 3.

import (
	"fmt"
	"strings"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

// Carousel child-count limits.
//
// ⚠️ TEN IS INSTAGRAM'S and it is the binding one: every other surface that
// takes a carousel takes more (LinkedIn 20), so a design that exports eleven
// slides can only ever publish ten of them. Enforced here as well as at export
// time (design.MaxCarouselSlides) because a carousel can also be built by hand
// in the Media Stage, which never goes near an export plan.
const (
	MinCarouselChildren   = 2
	MaxInstagramCarousel  = 10
	MaxLinkedInMultiImage = 20
)

// CarouselChild is one slide, as a publisher needs it.
type CarouselChild struct {
	URL     string
	IsVideo bool
}

// carouselChildren is every attachment that can be a carousel slide, in the
// order the content holds them.
//
// ⚠️ ORDER IS THE ATTACHMENTS ARRAY'S ORDER and nothing re-sorts it here. The
// array was already written in publish order — by the export resolver, which
// sorts on DesignExport.Index, or by the Media Stage, where the user dragged
// them — and a second opinion about order in the publisher would be a second
// place for the carousel to come out wrong.
//
// An attachment with neither URL is skipped rather than published as a hole:
// an empty-string URL is a container the Graph API refuses halfway through a
// carousel, which fails the whole post after some children already exist.
func carouselChildren(ct *trendlymodels.Content) []CarouselChild {
	out := make([]CarouselChild, 0, len(ct.Attachments))
	for _, a := range ct.Attachments {
		switch {
		case a.ImageURL != "":
			out = append(out, CarouselChild{URL: a.ImageURL})
		case a.PlayURL != "":
			out = append(out, CarouselChild{URL: a.PlayURL, IsVideo: true})
		case a.AppleURL != "":
			// The same fallback firstVideoURL makes. A HLS/Apple URL is still
			// a video as far as the child container is concerned.
			out = append(out, CarouselChild{URL: a.AppleURL, IsVideo: true})
		}
	}
	return out
}

// instagramCarousel is the children Instagram will publish, and what to say
// when it cannot.
//
// ⚠️ The CAP TRUNCATES rather than refusing. Instagram itself takes the first
// ten children and ignores the rest in silence, so sending eleven is not an
// error the user can act on — it is a post that quietly loses a slide. Keeping
// the first ten and reporting the drop at least makes it sayable. The REFUSAL
// is reserved for a carousel that cannot publish at all: fewer than two slides
// is not a carousel.
func instagramCarousel(ct *trendlymodels.Content) (children []CarouselChild, dropped int, err error) {
	all := carouselChildren(ct)
	if len(all) < MinCarouselChildren {
		return nil, 0, fmt.Errorf("a carousel needs at least %d slides; this post has %d",
			MinCarouselChildren, len(all))
	}
	if len(all) > MaxInstagramCarousel {
		return all[:MaxInstagramCarousel], len(all) - MaxInstagramCarousel, nil
	}
	return all, 0, nil
}

// LinkedInSubset is the carousel LinkedIn gets, and everything the caller
// must be able to say about what did not make it.
//
// ⚠️ BOTH COUNTS MATTER, and only one of them used to. Reporting dropped
// videos alone made a 25-photograph carousel publish 20 slides, report
// `published`, and say nothing anywhere about the 5 that went missing — a
// silent loss newly introduced by truncating here, because before this the
// whole list went to CreateMemberPost and LinkedIn's own limit surfaced as a
// visible failure.
type LinkedInSubset struct {
	URLs          []string
	DroppedVideos int
	DroppedImages int
}

// Dropped says whether anything was left out at all.
func (s LinkedInSubset) Dropped() bool { return s.DroppedVideos > 0 || s.DroppedImages > 0 }

// Note is the sentence to log, or "" when the whole carousel went.
//
// It names the platform and the counts because "2 slides were dropped" is a
// bug report, while "LinkedIn does not take video inside a carousel, so 2
// motion slides were left out" is something a person can decide about.
func (s LinkedInSubset) Note() string {
	switch {
	case s.DroppedVideos > 0 && s.DroppedImages > 0:
		return fmt.Sprintf("%d motion slide(s) left out (LinkedIn takes images only) and %d photograph(s) past LinkedIn's %d-image limit",
			s.DroppedVideos, s.DroppedImages, MaxLinkedInMultiImage)
	case s.DroppedVideos > 0:
		return fmt.Sprintf("%d motion slide(s) left out — LinkedIn takes images only", s.DroppedVideos)
	case s.DroppedImages > 0:
		return fmt.Sprintf("%d photograph(s) past LinkedIn's %d-image limit were not published",
			s.DroppedImages, MaxLinkedInMultiImage)
	}
	return ""
}

// linkedInImageSubset is the carousel LinkedIn gets: the photographs, in
// order, with the videos left out.
//
// ⚠️ THE REFUSAL MUST NAME THE CAUSE IT ACTUALLY HAS. Writing it as if video
// were always to blame produced "only 1 image slide(s) left after 0 video
// slide(s) were set aside" for a one-image carousel — a sentence naming a
// cause that does not exist. Worse, that case USED TO PUBLISH: before the
// carousel test moved ahead of the video test, a carousel-format content with
// a single image fell through to the single-image path. So a carousel too
// small for LinkedIn is reported as exactly that, and separately from the
// video case.
//
// ⚠️ EVERY REFUSAL HERE MUST CARRY A WORD classifyPublishError READS AS
// VALIDATION — "needs", "at least", "does not support" and the rest. A
// refusal it cannot classify falls through to "transient", and the app offers
// the user a retry on something that will fail identically forever.
func linkedInImageSubset(ct *trendlymodels.Content) (LinkedInSubset, error) {
	var out LinkedInSubset
	for _, child := range carouselChildren(ct) {
		if child.IsVideo {
			out.DroppedVideos++
			continue
		}
		out.URLs = append(out.URLs, child.URL)
	}
	if len(out.URLs) > MaxLinkedInMultiImage {
		out.DroppedImages = len(out.URLs) - MaxLinkedInMultiImage
		out.URLs = out.URLs[:MaxLinkedInMultiImage]
	}
	if len(out.URLs) < MinCarouselChildren {
		if out.DroppedVideos > 0 {
			return out, fmt.Errorf(
				"LinkedIn does not support video inside a carousel, and this one needs at least %d photographs: %d of its %d slides are motion",
				MinCarouselChildren, out.DroppedVideos, out.DroppedVideos+len(out.URLs))
		}
		return out, fmt.Errorf("a carousel needs at least %d slides for LinkedIn; this one has %d",
			MinCarouselChildren, len(out.URLs))
	}
	return out, nil
}

// isCarousel says whether a content publishes as a carousel.
//
// One definition rather than `strings.ToLower(ct.ContentFormat) == "carousel"`
// repeated per platform: the format decides which branch EVERY publisher
// takes, and a platform that spelled the test differently would publish a
// carousel as something else for that platform only.
func isCarousel(ct *trendlymodels.Content) bool {
	return strings.ToLower(strings.TrimSpace(ct.ContentFormat)) == trendlymodels.ContentFormatCarousel
}
