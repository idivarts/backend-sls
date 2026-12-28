package ai

import (
	"fmt"
	"sort"
	"strings"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

// playbookPriority decides which playbooks survive the cap.
//
// Sorting the keys alphabetically would be deterministic, which is what the
// cap needs, and also wrong: facebook/instagram/linkedin/reddit would win on
// spelling and a piece targeting YouTube would get Reddit's rules instead of
// the ones about its own ranking gate. Ordering is therefore explicit, roughly
// by how much the platform's own documented behaviour differs from the generic
// craft contract — a surface whose rules are already covered by L0 loses least
// by being dropped.
var playbookPriority = map[trendlymodels.Platform]int{
	trendlymodels.PlatformInstagram: 0,
	trendlymodels.PlatformYouTube:   1,
	trendlymodels.PlatformLinkedIn:  2,
	trendlymodels.PlatformTwitter:   3,
	trendlymodels.PlatformReddit:    4,
	trendlymodels.PlatformFacebook:  5, // closest to Instagram's, so cheapest to lose
}

// Per-platform distribution playbooks — the L1 layer.
//
// The craft contract (virality_craft.go) is platform-agnostic on purpose. This
// file is where a surface's own rules live: what it ranks on, which ask maps to
// the signal it actually rewards, and the format facts that decide whether a
// piece is eligible for distribution at all.
//
// Injected ONLY for the platforms a piece actually targets. That is not a
// micro-optimisation: the whole set runs to well over a thousand tokens and it
// rides every message in the content/calendar/strategy modules, so sending
// Reddit's rules to someone writing a Reel costs real money for nothing.
//
// SOURCING, per the rule in virality_craft.go: a line that states what a
// platform ranks on is from that platform's own documentation unless it is
// marked "reported, unverified". Twitter and LinkedIn publish nothing
// comparable, so their blocks lean on format facts, which are checkable, and
// flag the rest. When refreshing this file, keep that distinction — it is the
// only thing stopping marketing-blog folklore from becoming a rule the model
// treats as fact. Last reviewed against the sources: 2026-10-29.
var platformPlaybooks = map[trendlymodels.Platform]string{
	trendlymodels.PlatformInstagram: "INSTAGRAM\n" +
		"- Reels are ranked on four predictions, in Instagram's own stated order: " +
		"reshare, watch-through, like, tap the audio. Write for the reshare.\n" +
		"- Explore ranks on likes, SAVES and shares, and raw popularity counts for much " +
		"more there than in Feed. Reference-style pieces earn Explore; jokes do not.\n" +
		"- Feed is a different surface again: it predicts a few seconds of dwell, then " +
		"comment, like, share, profile tap.\n" +
		"- Best ask: 'send this to someone who…'. Second best: 'save this for…'. Not " +
		"'follow for more'.\n" +
		"- Six things that make a Reel LESS visible: low resolution, a visible " +
		"watermark, no audio, borders or letterboxing, mostly text, or already posted. " +
		"A re-upload of something that already ran here is explicitly demoted.\n" +
		"- The caption's first line is the only part shown before 'more'. Extra hashtags " +
		"belong in the first comment, not the caption.\n",

	trendlymodels.PlatformFacebook: "FACEBOOK\n" +
		"- Reels behave as they do on Instagram — same company, same mechanics. Feed " +
		"predicts dwell, comment, like and share.\n" +
		"- Engagement bait ('like if', 'tag someone who', 'comment YES') has been " +
		"demoted since 2017, with harsher treatment for repeat offenders. Never use it.\n" +
		"- Best ask: a share, or a genuine question that a real person would answer " +
		"without being prompted to.\n" +
		"- Native video only. Link-outs in the post body suppress reach (reported, " +
		"unverified).\n",

	trendlymodels.PlatformYouTube: "YOUTUBE (Shorts and video)\n" +
		"- Studio's own Shorts metric is 'Viewed (vs. swiped away)' — the swipe decision " +
		"in the opening seconds IS the ranking gate, named by the platform.\n" +
		"- Since March 2025 a Shorts view counts on any start or replay, with no minimum " +
		"watch time. View count is therefore not a quality signal; retention is. Do not " +
		"optimise for views.\n" +
		"- The TITLE does real work here, unlike on Instagram: it is searchable and it " +
		"shows in the feed. Write it as a hook, never as a label. 'How we cut onboarding " +
		"to 4 minutes' beats 'Onboarding update'.\n" +
		"- Best ask: a specific next watch, or a comment that genuinely continues the " +
		"topic. Subscribe prompts mid-video cost retention.\n" +
		"- Shorts are vertical and under 3 minutes. The description and tags aid " +
		"retrieval, not ranking.\n",

	trendlymodels.PlatformLinkedIn: "LINKEDIN\n" +
		"- Dwell time is the signal most consistently reported for video, and early " +
		"engagement in the first hour gates wider distribution (reported, unverified — " +
		"LinkedIn publishes no ranking documentation).\n" +
		"- The first line before 'see more' is the whole hook. Nothing else is visible " +
		"until someone chooses to expand.\n" +
		"- A specific outcome, a real number, or a genuinely contrarian claim " +
		"outperforms general professional advice, which the feed is saturated with.\n" +
		"- Engagement-pod prompts and 'comment YES if you agree' are actively suppressed " +
		"as of 2026 (reported). Ask for a view or an opinion, not a reaction.\n" +
		"- Native upload. External links in the post body reduce reach (reported, " +
		"unverified) — put the link in the first comment.\n" +
		"- 30-90 seconds for reaching beyond followers; longer only for an audience that " +
		"already knows the brand.\n",

	trendlymodels.PlatformTwitter: "TWITTER / X\n" +
		"- The first post carries everything: no setup, no 'a thread 🧵' preamble before " +
		"the point. Front-load.\n" +
		"- In a thread every entry has to stand alone, because entries are seen out of " +
		"order and quoted individually.\n" +
		"- Native video autoplays MUTED and most viewers never unmute. Burned-in " +
		"captions are not optional here.\n" +
		"- The share mechanic is the quote-post: write a line someone can add their own " +
		"take to. That is a different target from a line people merely agree with.\n" +
		"- Short. A post that needs 'see more' has already lost the scroll.\n",

	trendlymodels.PlatformReddit: "REDDIT\n" +
		"- The TITLE is the entire post for ranking purposes, and it cannot be edited " +
		"after submission. It carries the whole hook.\n" +
		"- Subreddit norms outrank every general rule here. Anything that reads as " +
		"promotional is removed by moderators regardless of quality.\n" +
		"- Value first, brand second or not at all. A brand voice that works on " +
		"Instagram is actively penalised on Reddit.\n" +
		"- No engagement bait of any kind, and no asking for upvotes — both are against " +
		"sitewide rules, not merely ineffective.\n",
}

// platformPlaybookBlock returns the L1 block for the platforms a piece targets,
// or "" when none of them is a platform we have a playbook for.
//
// Unknown values are skipped rather than guessed at: a playbook invented for a
// surface nobody verified is worse than no playbook, because the model cannot
// tell the difference. linkedin_page shares LinkedIn's rules, so it folds into
// the same entry instead of duplicating it.
//
// The cap exists because a piece targeting every platform at once would
// otherwise push ~1,500 tokens of playbook into every message of the
// conversation. Beyond four surfaces the per-platform advice is mostly
// redundant with the craft contract anyway.
const maxPlatformPlaybooks = 4

func platformPlaybookBlock(platforms []trendlymodels.Platform) string {
	// Stable order so the same content produces the same prompt every time — an
	// unstable system prompt would make the Phase 2 scorer's run-to-run variance
	// impossible to attribute — and priority order so the cap drops the playbook
	// that costs least, not the one latest in the alphabet. Shared with the
	// format-facts block below so the two always describe the same surfaces.
	keys := platformsInPlaybookOrder(platforms)
	if len(keys) == 0 {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("\n--- THIS PIECE'S PLATFORMS ---\n")
	sb.WriteString("Where a platform below contradicts the general rules above, the " +
		"platform wins for that platform's version of the piece.\n\n")
	for i, k := range keys {
		if i > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(platformPlaybooks[k])
	}
	return sb.String()
}

// ─── The format-facts half, for the Design Studio ────────────────────────────
//
// The content chat gets the playbooks above — what a surface RANKS on — and has
// needed nothing else, because a caption has no geometry. A film does. The
// studio chat is the one surface where "this goes to Reels and Shorts" implies
// a resolution, a safe band and a duration cap, and until now it was told none
// of them: a model laying a caption at the bottom of a 1080x1920 frame had no
// way to know the bottom 672px is under the platform's own furniture.
//
// Built from PlatformFormats rather than written out again. Two hand-maintained
// copies of "how long may a Reel be" disagree eventually, and the one being
// read is always the wrong one.

// platformFormatFactsBlock is the per-platform geometry for a design of this
// kind: where a cut for each surface is laid out and what band it must hold to.
//
// Capped by the same rule as the playbooks and in the same order, so a piece
// going everywhere does not push the whole table into every message.
//
// ⚠️ It says NOTHING about caption limits, and that is not an oversight. This
// chat writes a FILM; the caption is the content chat's, which already carries
// the same table's limits and the field registry behind them. A limit stated
// here is both dead weight on every turn and a second place to read it from.
//
// `oneFilmForAll` is whether a single film is currently serving all of these at
// once — true for a design with no cuts. Only then does the intersection band
// apply; once a cut exists per platform, each gets its own and the narrower
// shared band is a number that would make the model lay out to the wrong one.
func platformFormatFactsBlock(kind string, platforms []trendlymodels.Platform, oneFilmForAll bool) string {
	keys := platformsInPlaybookOrder(platforms)
	if len(keys) == 0 {
		return ""
	}
	film := trendlymodels.NormalizeDesignKind(kind) == trendlymodels.DesignKindFilm

	var sb strings.Builder
	sb.WriteString("\n--- WHERE THIS FILM IS GOING ---\n")
	for _, p := range keys {
		f, ok := trendlymodels.FormatFactsForPlatform(p)
		if !ok {
			continue
		}
		fmt.Fprintf(&sb, "- %s: ", trendlymodels.DesignCutName(kind, []trendlymodels.Platform{p}))
		if film && f.CutWidth > 0 && f.CutHeight > 0 {
			fmt.Fprintf(&sb, "cut at %dx%d, ", f.CutWidth, f.CutHeight)
		}
		fmt.Fprintf(&sb, "safe-zone preset %q", f.SafeZonePreset)
		if film && f.MaxVideoSeconds > 0 {
			fmt.Fprintf(&sb, ", up to %ds", f.MaxVideoSeconds)
		}
		sb.WriteString("\n")
	}
	if film && oneFilmForAll {
		fmt.Fprintf(&sb,
			"This design is ONE film for all of them, so on a %dx%d vertical frame it "+
				"must hold to what they ALL leave clear: %d-%dpx down, %d-%dpx across, "+
				"narrowing to %dpx across below %dpx down where TikTok's rail widens, "+
				"with burned-in captions stopping %dpx above the bottom. That is the "+
				"INTERSECTION; a cut made for ONE platform gets that platform's own, "+
				"wider band, which is the whole reason a cut is worth making.\n",
			trendlymodels.Portrait916Width, trendlymodels.Portrait916Height,
			trendlymodels.SafeBandTop, trendlymodels.SafeBandBottom,
			trendlymodels.SafeBandLeft, trendlymodels.SafeBandRight,
			trendlymodels.SafeBandRightNarrow, trendlymodels.SafeBandNarrowsBelow,
			trendlymodels.BurnedCaptionFloorFromBottom)
	}
	return sb.String()
}

// platformsInPlaybookOrder is the shared selection the two blocks above make:
// deduplicated, LinkedIn's page folded into LinkedIn, sorted by priority and
// capped — so the facts and the playbooks always describe the SAME surfaces.
//
// They used to be one function and the selection was inlined; splitting it is
// what stops a design being told Instagram's geometry beside Reddit's craft
// rules because the two halves capped differently.
func platformsInPlaybookOrder(platforms []trendlymodels.Platform) []trendlymodels.Platform {
	if len(platforms) == 0 {
		return nil
	}
	seen := make(map[trendlymodels.Platform]bool, len(platforms))
	var keys []trendlymodels.Platform
	for _, p := range platforms {
		key := trendlymodels.Platform(strings.ToLower(strings.TrimSpace(string(p))))
		if key == trendlymodels.PlatformLinkedInPage {
			key = trendlymodels.PlatformLinkedIn
		}
		if _, ok := platformPlaybooks[key]; !ok || seen[key] {
			continue
		}
		seen[key] = true
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		return playbookPriority[keys[i]] < playbookPriority[keys[j]]
	})
	if len(keys) > maxPlatformPlaybooks {
		keys = keys[:maxPlatformPlaybooks]
	}
	return keys
}
