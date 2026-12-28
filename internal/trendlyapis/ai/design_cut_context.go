package ai

// What the Design Studio chat is told about where this film is going.
//
// ── The gap ─────────────────────────────────────────────────────────────────
// The content chat has had the per-platform playbooks since they were written,
// injected only for the platforms a piece targets. The studio chat — the one
// working on the actual film — got NONE of it. It knew the canvas and the
// timeline and had no idea whether the piece was for Reels, for a LinkedIn
// feed, or for both, so it laid type wherever the frame allowed and the gate
// found out afterwards.
//
// This is that injection, plus the two things only the studio needs: the
// geometry each surface holds a film to, and the cuts the design already has.
//
// ── Why it is a block and not a tool ────────────────────────────────────────
// Phase 4 took ~2,900 tokens out of this prompt by replacing pasted context
// with ids and tool names, and the right default now is to make the model ask.
// This stays inline because it is the kind of fact the model does not know it
// is missing: it will not call get_platform_facts before laying type at the
// bottom of a frame, any more than it called get_brand_kit_css before inventing
// a palette.
//
// ⚠️ IT REACHES BOTH SURFACES AND IT IS NOT FREE. The web chat gets it through
// renderStudioBrief; the DESKTOP agent gets it too, because its standing
// instruction is contextAsInstruction(getDesignAiContext(…)) over the /context
// endpoint — the same blocks the panel draws. Measured on a five-platform post
// with five cuts: ~4,500 characters, ~1,130 tokens, of which the craft
// playbooks are ~715. That is real weight on a prompt Phase 4 deliberately cut
// to ~266 tokens on the desktop, and the honest follow-up is to make the
// playbooks a tool the way the timeline and the brand kit already are. The
// geometry below should stay inline whatever happens to them.

import (
	"fmt"
	"strings"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

// designCutContextBlock is the whole of it: the cuts this design holds, the
// format facts for the platforms its post targets, and the craft playbooks for
// the same surfaces.
//
// Empty for a design with no post, which is most of them — a standalone design
// is for nowhere in particular, has no cuts and is offered none, and a block
// saying so would be a paragraph of nothing on every turn.
func designCutContextBlock(brandID string, d *trendlymodels.Design) string {
	if d == nil || strings.TrimSpace(d.ContentID) == "" {
		return ""
	}
	// One extra read per turn, and only for a design that HAS a post. The brief
	// is assembled once per turn rather than per message, and the alternative —
	// threading the content through every block that wants it — means changing
	// the signature of every one of them.
	ct, err := trendlymodels.GetContent(brandID, d.ContentID)
	if err != nil || ct == nil {
		// A design can point at a post that is gone; slimContentBlock already
		// says so in its own words. Nothing to add here.
		return ""
	}

	var sb strings.Builder
	if cuts := designCutsBlock(d); cuts != "" {
		sb.WriteString(cuts)
	}
	// A design with no cuts is one film for every destination, so the shared
	// (narrower) band applies; once cuts exist each has its own.
	sb.WriteString(platformFormatFactsBlock(d.Kind, ct.Platforms, len(d.Cuts) == 0))
	sb.WriteString(platformPlaybookBlock(ct.Platforms))
	return sb.String()
}

// designCutsBlock names the cuts a design holds, what each is for and what
// state it is in.
//
// ⚠️ IT NAMES NO WAY TO MAKE ONE, and that is deliberate rather than an
// omission. Creating cuts is a person's press on Export and nothing else
// (§7.5, settled) — the assistant never cuts on its own initiative and never
// silently. Telling the model a cut list exists without telling it how to add
// to that list is exactly the line this feature draws.
//
// What the model MAY do is edit a cut's document, which is an ordinary project
// write it already knows how to make.
func designCutsBlock(d *trendlymodels.Design) string {
	if len(d.Cuts) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("\n--- THIS DESIGN'S CUTS ---\n")
	fmt.Fprintf(&sb, "index.html is the MASTER cut, laid out for no platform in particular. "+
		"Beside it this design holds %d platform cut(s), each its own root document at its "+
		"own canvas:\n", len(d.Cuts))
	for _, c := range d.Cuts {
		name := strings.TrimSpace(c.Name)
		if name == "" {
			name = trendlymodels.DesignCutName(d.Kind, c.Platforms)
		}
		fmt.Fprintf(&sb, "- %s — %s", c.Src, name)
		if c.Width > 0 && c.Height > 0 {
			fmt.Fprintf(&sb, ", %dx%d", c.Width, c.Height)
		}
		fmt.Fprintf(&sb, ", %s", cutStateWords(trendlymodels.CutRenderState(c, d.ProjectPrefix)))
		if len(c.CheckWarnings) > 0 {
			// Named, never a blocker. The renderer treats a shape in the band as
			// a warning and so do we; a decorative element there is no reason to
			// refuse somebody's export (§7.9.4, settled).
			fmt.Fprintf(&sb, ". The safe-zone gate said: %s", strings.Join(c.CheckWarnings, "; "))
		}
		sb.WriteString("\n")
	}
	sb.WriteString("A cut is a SIBLING ROOT of index.html, not a sub-composition: the renderer " +
		"enters the named document and reads ITS data-width and data-height. Editing one is an " +
		"ordinary project write — read the project, rewrite that one file, pass the rest back " +
		"unchanged. The user's message names which cut is open when it is not the master; when " +
		"it does not, the master is what a change lands in.\n")
	return sb.String()
}

// cutStateWords turns a cut state into the sentence a model should act on.
//
// The four-word vocabulary is for a chip. A prompt wants the consequence —
// "stale" means nothing to a model, "the film is from an older revision" means
// re-export.
func cutStateWords(state string) string {
	switch state {
	case trendlymodels.DesignCutRendering:
		return "a render is in flight for it"
	case trendlymodels.DesignCutRendered:
		return "rendered and current"
	case trendlymodels.DesignCutStale:
		return "rendered, then edited — its film is from an older revision"
	case trendlymodels.DesignCutFailed:
		return "its last render produced no file"
	default:
		return "no film yet"
	}
}
