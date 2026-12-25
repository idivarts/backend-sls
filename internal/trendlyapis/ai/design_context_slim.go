package ai

import (
	"fmt"
	"strings"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

/*
 * The standing context, after the agent learned to ask.
 *
 * ── What it replaced ────────────────────────────────────────────────────
 * Every turn used to open with the whole world pasted in: the complete
 * timeline clip by clip, the post's script and caption in full, the brand
 * kit in prose and CSS. About 2,900 tokens for a short film, more for a
 * long one, sent again on every message of the conversation — and still
 * silent about everything that did not fit, because a block of text can
 * only hold what someone decided in advance to put in it.
 *
 * Now the agent has tools (Phases 2 and 3), so the context says what it is
 * sitting in and how to go and look. Ids, a sentence of facts, and the
 * names to call.
 *
 * ── What stays inline, and why ──────────────────────────────────────────
 * Two things, deliberately:
 *
 *   The VOICE, because it shapes every sentence rather than answering a
 *   question. A model that must remember to fetch it writes the first line
 *   in its own voice and the rest in the brand's.
 *
 *   The hard NEVERs — banned words, the claims it may not exceed — because
 *   a word already written cannot be un-written by a later lookup. The
 *   positive half of the rules is reference and stays fetchable.
 *
 * Everything else is a lookup: it is wanted sometimes, it is large, and
 * being a turn stale is worse than being one call away.
 */

// slimFilmBlock is what the film is, not what is in it.
func slimFilmBlock(d *trendlymodels.Design, designID string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "designId: %s\n", designID)
	if n := strings.TrimSpace(d.Name); n != "" {
		fmt.Fprintf(&sb, "name: %s\n", n)
	}
	if d.ProjectPrefix == "" {
		sb.WriteString("This design has NOTHING IN IT YET — the user's first message is the brief.\n")
		return sb.String()
	}
	if d.DurationMs > 0 {
		fmt.Fprintf(&sb, "length: %.1fs\n", float64(d.DurationMs)/1000)
	}
	if f := d.Format; f.Width > 0 && f.Height > 0 {
		fmt.Fprintf(&sb, "frame: %dx%d", f.Width, f.Height)
		if f.FPS > 0 {
			fmt.Fprintf(&sb, " at %dfps", f.FPS)
		}
		sb.WriteString("\n")
	}
	sb.WriteString("Call get_design_brief for the timeline — every clip, when it starts, " +
		"what media it uses. Do that before you change anything.\n")
	return sb.String()
}

/*
 * slimContentBlock is the post, or the fact that there is not one.
 *
 * The unlinked case is half of everything that happens here and used to
 * produce no block at all — so the agent could not tell "this film is for
 * nothing in particular" from "nobody told me". Now it is told which, and
 * what to call if the user starts talking about a post.
 */
func slimContentBlock(brandID, contentID string) string {
	if strings.TrimSpace(contentID) == "" {
		return "This design is NOT linked to a post — the user's own words are the whole brief.\n" +
			"If they mention one, find it with get_content_in_timeframe and say which you " +
			"found; let them confirm before writing the film around it.\n"
	}
	/*
	 * Read before it is announced — a link can outlive the post.
	 *
	 * Deleting a content CLEARS the link, but a crash between the two
	 * writes does not, so a design pointing at nothing is a real state and
	 * not a corruption worth reporting. The first live run of this phase
	 * hit one: the context said "this film is a deliverable of that post",
	 * the agent called get_content_details, and got "not found". It
	 * recovered by inventing a brief from the brand's pitch, which is the
	 * exact behaviour the phase exists to stop.
	 *
	 * So a dangling link reads as no link, with the reason — otherwise the
	 * agent spends a turn chasing an id that will never resolve.
	 */
	ct, err := trendlymodels.GetContent(brandID, contentID)
	if err != nil || ct == nil {
		return "This design POINTS AT A POST THAT NO LONGER EXISTS (" + contentID + "). " +
			"Do not try to fetch it. Treat the user's own words as the whole brief, and " +
			"say the link is broken if they refer to the post.\n"
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "contentId: %s\n", contentID)
	// The title only — enough to know what this is without the whole post.
	if t := strings.TrimSpace(ct.Title); t != "" {
		fmt.Fprintf(&sb, "title: %s\n", t)
	}
	sb.WriteString("This film is a deliverable of that post. Call get_content_details for its " +
		"script, caption, platforms and schedule, and treat that as the brief.\n")
	return sb.String()
}

// slimBrandBlock keeps the voice and the prohibitions, and makes the rest
// something to fetch.
func slimBrandBlock(brandID string) string {
	ds := loadDesignSystem(brandID)
	var parts []string
	if v := designSystemVoiceBlock(ds); v != "" {
		parts = append(parts, v)
	}
	if r := designSystemHardRules(ds); r != "" {
		parts = append(parts, r)
	}
	parts = append(parts,
		"Call get_brand_kit_css before any styling — the brand's colours, type and every "+
			"logo as CSS custom properties. Never invent a palette.\n"+
			"Call get_design_system for the rest: imagery, platform overrides, preferred terms.")
	return strings.Join(parts, "\n\n")
}
