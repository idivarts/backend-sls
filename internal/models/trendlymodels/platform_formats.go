package trendlymodels

// Per-platform publishing FACTS: how long a caption may be, what the field is
// called there, what a cut for that surface is laid out at, which safe-zone
// preset the renderer applies to it, how long its video may run, and which
// option keys of ContentPlatformOptions belong to it.
//
// ── Why this is here and not in the caller ──────────────────────────────────
// Three places need the same numbers and each one had its own copy or none at
// all: the variation editor (frontend), the publish resolver, and now the AI
// tool that writes variations. The AI one is the reason this file exists —
// a model that guesses a limit writes a 2,600-character Instagram caption, the
// platform refuses the whole publish at post time, and the user finds out from
// a failed scheduled post hours later. The tool refuses it at write time
// instead, which it can only do if the limit is a fact it can look up.
//
// ── Relationship to content_format.go ───────────────────────────────────────
// This EXTENDS that file; it does not restate it. FormatPlatformSupport stays
// the single source of truth for which platforms accept which formats, and
// PlatformTakesVideo below is DERIVED from it rather than written out again —
// two hand-maintained lists of "does Instagram do video" disagree eventually,
// and the one that is wrong is always the one being read.
//
// ── Keeping it in step with the frontend ────────────────────────────────────
// The caption limits mirror PLATFORM_FIELD_REGISTRY in
// trendly-brands/shared-libs/firestore/trendly-pro/constants/platform-fields.ts,
// which is what the editor validates against. Where the two disagree the user
// sees the frontend's number, so THAT is the one to copy here — a backend that
// refuses a caption the editor accepted is a bug the user cannot act on.
// Platforms retune these often; retune both sides together.

import "strings"

// ─── The 9:16 safe band ──────────────────────────────────────────────────────

// Portrait canvas and the band every 9:16 surface leaves clear, from the
// renderer vendor's own reference.
//
// ⚠️ These are the INTERSECTION — the area TikTok, Reels and Shorts ALL leave
// clear. They apply to a single vertical film serving more than one of those
// surfaces. They are deliberately NOT the per-platform band: each of the three
// has its own, wider one, which is the entire reason a cut is keyed by platform
// rather than by aspect ratio (see DesignCut in design_shape.go). Laying every
// vertical film out to the intersection wastes the width TikTok's rail does not
// actually take on Reels.
const (
	Portrait916Width  = 1080
	Portrait916Height = 1920

	// Vertical extent of the clear band, in px from the top.
	SafeBandTop    = 288
	SafeBandBottom = 1248

	// Horizontal extent, in px from the left. The band NARROWS below
	// SafeBandNarrowsBelowY, where TikTok's action rail widens — so a shape
	// that is inside the band at y=800 can be under the rail at y=900.
	SafeBandLeft         = 120
	SafeBandRight        = 888
	SafeBandRightNarrow  = 780
	SafeBandNarrowsBelow = 840

	// BurnedCaptionFloorFromBottom is how far above the bottom edge burned-in
	// captions must stop on a portrait cut — the same line as SafeBandBottom,
	// stated from the bottom because that is how a caption is positioned.
	// Captions below it sit under the platform's own caption and CTA furniture,
	// where they are unreadable in exactly the frames people read them in.
	BurnedCaptionFloorFromBottom = Portrait916Height - SafeBandBottom // 672
)

// Safe-zone preset names the renderer ships. A cut names its OWN platform's
// preset — see the warning on the band constants above.
const (
	SafeZoneTikTok   = "tiktok"
	SafeZoneReels    = "reels"
	SafeZoneShorts   = "shorts"
	SafeZoneStandard = "standard"
)

// ─── Per-platform facts ──────────────────────────────────────────────────────

// PlatformFormatFacts are one surface's publishing limits and geometry.
type PlatformFormatFacts struct {
	// CaptionMaxLen is the hard character cap on the shared caption/body. 0
	// means "no cap we enforce" and is never written for a known platform.
	CaptionMaxLen int
	// CaptionLabel is what the field is CALLED on that surface. It is not
	// decoration: a model told "write the caption" for YouTube writes a caption
	// when the field is a description, and the title — the part that does the
	// work on YouTube — goes unwritten.
	CaptionLabel string

	// Label is the platform's own name, as a person writes it: "Instagram",
	// "X / Twitter", "LinkedIn page".
	Label string
	// CutName is what a per-platform cut's chip says when the design is a FILM,
	// and it names the video SURFACE rather than the platform: "Instagram
	// Reels", "YouTube Shorts". The distinction is the point of a cut — Reels
	// and Shorts are two different safe bands on the same canvas — so a chip
	// that said only "Instagram" would hide what makes the cut worth having.
	//
	// A still or a carousel uses Label instead: "Instagram Reels" over a
	// photograph is simply wrong. See DesignCutName.
	CutName string
	// HashtagMax is the recommended cap, 0 where hashtags are meaningless
	// (Reddit) or uncapped in practice. Soft: surfaced as guidance, never
	// enforced as a refusal.
	HashtagMax int

	// CutWidth/CutHeight is the canvas a cut for this surface is laid out at by
	// default — the platform's PRIMARY video surface (Reels/Shorts vertical for
	// the 9:16-first platforms, 16:9 for the feed-video ones). It is a default,
	// not a truth: a design's own DesignCut carries the width and height read
	// off its document, and that is what renders. 0 where the surface takes no
	// video at all.
	CutWidth, CutHeight int

	// SafeZonePreset is this platform's OWN preset, not the intersection.
	SafeZonePreset string

	// MaxVideoSeconds is the practical ceiling on a video published to this
	// surface. 0 where it takes no video.
	//
	// ⚠️ These are reviewed numbers, not values read back from each platform's
	// API, and several platforms allow longer uploads than the figure here for
	// accounts with the right tier (X Premium) or outside the short-form
	// surface (a 15-minute Instagram video that is no longer distributed as a
	// Reel). Treat them as the cap we PLAN against. Reviewed 2026-12-28.
	MaxVideoSeconds int
}

// PlatformFormats is the table. Keyed by the canonical Platform values from
// social_v2.go.
//
// TikTok is absent because there is no PlatformTikTok to key it by — Trendly
// cannot connect or publish there yet. Its preset name is kept in
// SafeZoneTikTok because the renderer ships it and because TikTok's rail is the
// widest of the three, which is what makes the intersection band narrow.
var PlatformFormats = map[Platform]PlatformFormatFacts{
	PlatformInstagram: {
		CaptionMaxLen:   2200,
		CaptionLabel:    "Caption",
		Label:           "Instagram",
		CutName:         "Instagram Reels",
		HashtagMax:      30,
		CutWidth:        Portrait916Width,
		CutHeight:       Portrait916Height,
		SafeZonePreset:  SafeZoneReels,
		MaxVideoSeconds: 90,
	},
	PlatformFacebook: {
		// Facebook's cap is the outlier by three orders of magnitude. It is
		// real, and it is why nothing here enforces a "sensible" limit of its
		// own: the rule is what the field will refuse, not what we think is
		// good writing. The playbooks handle good writing.
		CaptionMaxLen:   63206,
		CaptionLabel:    "Post text",
		Label:           "Facebook",
		CutName:         "Facebook Reels",
		CutWidth:        Portrait916Width,
		CutHeight:       Portrait916Height,
		SafeZonePreset:  SafeZoneReels, // same company, same reel furniture
		MaxVideoSeconds: 90,
	},
	PlatformLinkedIn: {
		CaptionMaxLen:   3000,
		CaptionLabel:    "Post",
		Label:           "LinkedIn",
		CutName:         "LinkedIn",
		CutWidth:        1920,
		CutHeight:       1080,
		SafeZonePreset:  SafeZoneStandard,
		MaxVideoSeconds: 600,
	},
	PlatformLinkedInPage: {
		// Identical to personal LinkedIn — same posting surface, different
		// OAuth app. Kept as its own entry rather than aliased so that flipping
		// constants.LinkedInPageEnabled needs no change here.
		CaptionMaxLen:   3000,
		CaptionLabel:    "Post",
		Label:           "LinkedIn page",
		CutName:         "LinkedIn page",
		CutWidth:        1920,
		CutHeight:       1080,
		SafeZonePreset:  SafeZoneStandard,
		MaxVideoSeconds: 600,
	},
	PlatformTwitter: {
		// 25,000 is the cap on the BODY, not on a post. A caption longer than
		// TwitterPerPostMaxLen is legal and splits into a thread — which is why
		// this is not 280. Refusing at 280 would refuse the thread feature.
		CaptionMaxLen:   25000,
		CaptionLabel:    "Post",
		Label:           "X / Twitter",
		CutName:         "X / Twitter",
		CutWidth:        1920,
		CutHeight:       1080,
		SafeZonePreset:  SafeZoneStandard,
		MaxVideoSeconds: 140,
	},
	PlatformYouTube: {
		// The caption field on YouTube is the DESCRIPTION. The title is a
		// separate, required, 100-character field — see PlatformOptionFields.
		CaptionMaxLen:   5000,
		CaptionLabel:    "Description",
		Label:           "YouTube",
		CutName:         "YouTube Shorts",
		CutWidth:        Portrait916Width,
		CutHeight:       Portrait916Height,
		SafeZonePreset:  SafeZoneShorts,
		MaxVideoSeconds: 180, // Shorts; long-form video is a different surface
	},
	PlatformReddit: {
		// The body cap is generous and almost never the binding constraint; the
		// 300-character TITLE is, and it is required. Reddit has no hashtags.
		CaptionMaxLen:  40000,
		CaptionLabel:   "Body",
		Label:          "Reddit",
		CutName:        "Reddit",
		SafeZonePreset: SafeZoneStandard,
	},
}

// TwitterPerPostMaxLen is the per-post character cap on X. Distinct from the
// caption cap above: the caption is the whole body and auto-splits, this is
// what one entry of twitterThread may hold.
const TwitterPerPostMaxLen = 280

// FormatFactsForPlatform returns a surface's facts. The bool reports whether
// the platform is known — callers must not treat a zero-valued struct as "no
// limits", which would let an unknown platform through with a caption of any
// length.
func FormatFactsForPlatform(p Platform) (PlatformFormatFacts, bool) {
	f, ok := PlatformFormats[p]
	return f, ok
}

// CaptionLimitFor returns the caption cap for a platform, or 0 when the
// platform is unknown.
func CaptionLimitFor(p Platform) int {
	return PlatformFormats[p].CaptionMaxLen
}

// SafeZonePresetFor returns the platform's own safe-zone preset, falling back
// to "standard" for anything not in the table — the preset that assumes no
// platform furniture, which is the safe thing to assume about a surface we know
// nothing about.
func SafeZonePresetFor(p Platform) string {
	if f, ok := PlatformFormats[p]; ok && f.SafeZonePreset != "" {
		return f.SafeZonePreset
	}
	return SafeZoneStandard
}

// PlatformTakesVideo reports whether a surface accepts video at all.
//
// DERIVED from FormatPlatformSupport rather than stored as a field, so there is
// exactly one list of which platforms take a reel or a video. Note that it
// therefore inherits that file's gating: while constants.LinkedInPageEnabled is
// false, linkedin_page takes no video here either — which is correct, because
// nothing can be published there at all.
func PlatformTakesVideo(p Platform) bool {
	return IsFormatPlatformCompatible(ContentFormatReel, p) ||
		IsFormatPlatformCompatible(ContentFormatVideo, p)
}

// ─── ContentPlatformOptions: which key belongs to which platform ─────────────

// PlatformOptionKind is the shape a ContentPlatformOptions field holds.
//
// The kind is checked before anything is written because the failure it
// prevents is silent and late: a string written where the struct declares
// []string makes DataTo fail for the WHOLE variation document on read, so the
// publish resolver sees no variation at all and quietly publishes the generic
// post to that platform. Nothing errors; the user just gets the wrong post.
type PlatformOptionKind string

const (
	PlatformOptionString  PlatformOptionKind = "string"
	PlatformOptionStrings PlatformOptionKind = "strings"
	PlatformOptionBool    PlatformOptionKind = "bool"
)

// PlatformOptionField describes one key of ContentPlatformOptions.
type PlatformOptionField struct {
	// Key is the field's JSON/Firestore name inside the flat, prefix-namespaced
	// platformOptions bag — e.g. "youtubeTitle".
	Key  string
	Kind PlatformOptionKind
	// MaxLen caps a string field (characters), or each entry of a strings
	// field. 0 means uncapped.
	MaxLen int
	// Required marks a field without which a publish to that platform fails.
	Required bool
}

// PlatformOptionFieldsByPlatform maps a platform to the option keys that belong
// to it. The prefix on each key already says which platform it is for, which is
// exactly why the mapping has to be written down: a model that knows
// "youtubeTitle" is a valid key has no reason to think it is invalid on an
// Instagram variation, and a YouTube title stamped on the Instagram document is
// a field nothing will ever read.
//
// Mirrors PLATFORM_FIELD_REGISTRY (frontend) and ContentPlatformOptions
// (content.go). Adding a key means all three.
var PlatformOptionFieldsByPlatform = map[Platform][]PlatformOptionField{
	PlatformInstagram: {
		{Key: "instagramLocation", Kind: PlatformOptionString},
		{Key: "instagramAltText", Kind: PlatformOptionString, MaxLen: 1000},
		{Key: "instagramFirstComment", Kind: PlatformOptionString, MaxLen: 2200},
	},
	PlatformFacebook: {
		{Key: "facebookFirstComment", Kind: PlatformOptionString, MaxLen: 8000},
	},
	PlatformLinkedIn: {
		{Key: "linkedinVisibility", Kind: PlatformOptionString},
		{Key: "linkedinAltText", Kind: PlatformOptionString, MaxLen: 1000},
		{Key: "linkedinFirstComment", Kind: PlatformOptionString, MaxLen: 1250},
	},
	PlatformLinkedInPage: {
		{Key: "linkedinVisibility", Kind: PlatformOptionString},
		{Key: "linkedinAltText", Kind: PlatformOptionString, MaxLen: 1000},
		{Key: "linkedinFirstComment", Kind: PlatformOptionString, MaxLen: 1250},
	},
	PlatformTwitter: {
		{Key: "twitterThread", Kind: PlatformOptionStrings, MaxLen: TwitterPerPostMaxLen},
		{Key: "twitterReplySettings", Kind: PlatformOptionString},
		{Key: "twitterQuoteTweetId", Kind: PlatformOptionString},
		{Key: "twitterAltText", Kind: PlatformOptionString, MaxLen: 1000},
	},
	PlatformYouTube: {
		{Key: "youtubeTitle", Kind: PlatformOptionString, MaxLen: 100, Required: true},
		{Key: "youtubeDescription", Kind: PlatformOptionString, MaxLen: 5000},
		{Key: "youtubeTags", Kind: PlatformOptionStrings},
		{Key: "youtubeCategoryId", Kind: PlatformOptionString},
		{Key: "youtubePrivacy", Kind: PlatformOptionString},
		{Key: "youtubeMadeForKids", Kind: PlatformOptionBool},
		{Key: "youtubePlaylistId", Kind: PlatformOptionString},
	},
	PlatformReddit: {
		{Key: "redditSubreddit", Kind: PlatformOptionString, Required: true},
		{Key: "redditTitle", Kind: PlatformOptionString, MaxLen: 300, Required: true},
		{Key: "redditFlairId", Kind: PlatformOptionString},
		{Key: "redditFlairText", Kind: PlatformOptionString},
		{Key: "redditNsfw", Kind: PlatformOptionBool},
		{Key: "redditSpoiler", Kind: PlatformOptionBool},
		{Key: "redditSendReplies", Kind: PlatformOptionBool},
	},
}

// PlatformOptionFieldFor looks up one option key on one platform. The bool is
// false both for an unknown key and for a key that belongs to a DIFFERENT
// platform — the caller cannot tell those apart and does not need to: neither
// may be written here.
func PlatformOptionFieldFor(p Platform, key string) (PlatformOptionField, bool) {
	for _, f := range PlatformOptionFieldsByPlatform[p] {
		if f.Key == key {
			return f, true
		}
	}
	return PlatformOptionField{}, false
}

// PlatformOptionKeysFor returns the option keys a platform accepts, in display
// order, for telling a caller what it could have sent instead.
func PlatformOptionKeysFor(p Platform) []string {
	fields := PlatformOptionFieldsByPlatform[p]
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		out = append(out, f.Key)
	}
	return out
}

// ─── Naming and ordering a platform, for cuts and chips ──────────────────────

// PlatformLabel is the platform's own name as a person writes it, falling back
// to the raw key. The fallback is visible on purpose: a chip reading
// "threads" is a platform this build does not know about, which is more useful
// than a blank chip.
func PlatformLabel(p Platform) string {
	if f, ok := PlatformFormats[p]; ok && f.Label != "" {
		return f.Label
	}
	return string(p)
}

// DesignCutName is what a cut's chip says, for a design of this kind.
//
// A film names the video SURFACE ("Instagram Reels", "YouTube Shorts") because
// that is what distinguishes one 9:16 cut from another; a still or a carousel
// names the platform, because "Instagram Reels" over a photograph is wrong.
func DesignCutName(kind string, platforms []Platform) string {
	labels := make([]string, 0, len(platforms))
	for _, p := range platforms {
		if NormalizeDesignKind(kind) == DesignKindFilm {
			if f, ok := PlatformFormats[p]; ok && f.CutName != "" {
				labels = append(labels, f.CutName)
				continue
			}
		}
		labels = append(labels, PlatformLabel(p))
	}
	// " + " rather than " & ": a cut serving two destinations is two posts,
	// not one joint one, and the chip has to stay readable at chip width.
	return strings.Join(labels, " + ")
}

// platformCutOrder is the order cuts, chips and offers are listed in.
//
// Explicit rather than alphabetical, and roughly by how much of Trendly's
// volume each surface carries, so the first chip is the one most people are
// looking for. A platform missing from this list sorts last, in its own
// alphabetical order, rather than being dropped.
var platformCutOrder = []Platform{
	PlatformInstagram,
	PlatformYouTube,
	PlatformFacebook,
	PlatformLinkedIn,
	PlatformLinkedInPage,
	PlatformTwitter,
	PlatformReddit,
}

// platformCutRank is the sort key for the order above.
func platformCutRank(p Platform) int {
	for i, q := range platformCutOrder {
		if q == p {
			return i
		}
	}
	return len(platformCutOrder)
}

// CutGroupFor says which cut a platform belongs to.
//
// ⚠️ ALMOST ALWAYS ITSELF, and the exception is the only one there is.
// A cut is a PLATFORM, not an aspect ratio: the renderer ships three different
// safe-zone presets for the three 9:16 surfaces because TikTok's rail is wider
// and each app's furniture sits differently, so Reels, TikTok and Shorts are
// three cuts that merely share a shape. Grouping cuts by geometry would undo
// exactly the decision cuts exist to implement.
//
// linkedin_page is the one real pair: the same posting surface behind a
// different OAuth app, identical in every row of PlatformFormats. One cut
// serves both, which is why DesignCut.Platforms is a list at all.
func CutGroupFor(p Platform) Platform {
	if p == PlatformLinkedInPage {
		return PlatformLinkedIn
	}
	return p
}
