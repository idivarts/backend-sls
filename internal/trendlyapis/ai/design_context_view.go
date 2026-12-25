package ai

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/middlewares"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

// contextBlock is one named part of what the assistant was told.
type contextBlock struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	Body  string `json:"body"`
}

/*
HTTPDesignContext reports what the design chat is told about the user's work.

── Why an endpoint and not a frontend reconstruction ────────────────────
The point of showing this is that the user can trust it. A panel that
re-derives "what the AI knows" from the design and content documents it
also holds would be a SECOND opinion, right until the day the prompt
changes and nobody updates the panel — and the failure is invisible,
because a confident list of the wrong things looks exactly like a
confident list of the right ones. So the bytes come from the same
functions the system prompt is built from, and a block that stops being
sent stops being shown.

── What it deliberately leaves out ──────────────────────────────────────
The craft standards, the tool instructions, the brand kit CSS and the
voice rules are all in the system prompt too, and none of them is here.
They are how the assistant works, not what it knows about this film, and
a user opening this wants the second. Brand-level context (memory, design
system) is left out for the same reason and may be worth adding later —
it is the brand's standing material rather than this design's.
*/
/*
 * One block, with its own heading taken off the front of it.
 *
 * These bodies were written as prompt text, so each opens by announcing
 * itself — "THE FILM ON SCREEN", "THE CONTENT THIS FILM IS FOR". That is
 * right in a prompt, where nothing else says where one section ends. Here
 * the heading is already drawn above the body, on both the web sheet and
 * the desktop one, so the user reads it twice:
 *
 *     THE FILM ON SCREEN          ← the heading
 *     THE FILM ON SCREEN          ← the body's first line
 *     designId: rRvfT7id7YNDWRtKDDYQ
 *
 * Stripped here rather than in either client, because there are two
 * clients and the fix has to be the same on both.
 */
func newContextBlock(key, title, body string) contextBlock {
	return contextBlock{Key: key, Title: title, Body: stripLeadingHeading(body, title)}
}

// stripLeadingHeading drops the body's first line when it is the title said
// again, in any casing, with a trailing colon allowed. Anything else is left
// exactly as it was: a body that happens to BEGIN with a sentence about the
// film is content, not a heading.
func stripLeadingHeading(body, title string) string {
	line, rest, found := strings.Cut(body, "\n")
	if !found {
		return body
	}
	norm := func(s string) string {
		return strings.ToLower(strings.TrimRight(strings.TrimSpace(s), ":"))
	}
	if norm(line) != norm(title) {
		return body
	}
	return strings.TrimLeft(rest, "\n")
}

func HTTPDesignContext(c *gin.Context) {
	managerID, _ := middlewares.GetUserId(c)
	brandID := c.Param("brandId")
	designID := c.Param("designId")
	if brandID == "" || designID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "brandId and designId are required"})
		return
	}
	if !verifyBrandAccess(brandID, managerID) {
		c.JSON(http.StatusForbidden, gin.H{"error": "not a member of this brand"})
		return
	}

	d, err := trendlymodels.GetDesign(c.Request.Context(), brandID, designID)
	if err != nil || d == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no such design"})
		return
	}

	blocks := make([]contextBlock, 0, 2)
	/*
	 * FACTS, not the whole brief.
	 *
	 * This used to take designStudioBrief and trim the content block off
	 * the end, which kept one source — and carried the web studio's tool
	 * instructions along with it. Two readers got them and neither could
	 * use them: the desktop's LOCAL agent, which edits index.html itself
	 * and has no start_design_authoring to call (it said so, to the user,
	 * mid-run, in a run that was otherwise going fine), and the "what the
	 * assistant knows" panel, where "call prepare_design" is not something
	 * a person wants to be told.
	 *
	 * designFilmFacts is the same builder with the instructions left out,
	 * so a section added to the film tomorrow still appears here — and it
	 * ends before the content block, so there is nothing left to trim.
	 */
	film := designFilmFacts(brandID, designID)
	content := designContentBlock(brandID, d.ContentID)
	if t := strings.TrimSpace(film); t != "" {
		blocks = append(blocks, newContextBlock("film", "The film on screen", t))
	}
	if t := strings.TrimSpace(content); t != "" {
		blocks = append(blocks, newContextBlock("content", "The content this film is for", t))
	}
	/*
	 * The brand kit, LAST and for a reader that did not have it.
	 *
	 * The web studio's agent has had this all along — buildSystemPrompt
	 * adds it for every module. The desktop's LOCAL agent never did: it
	 * gets its whole standing context from this endpoint, so Claude wrote
	 * films for a brand whose colours, type and voice rules it had never
	 * been shown, and invented a palette each time. The brand kit was the
	 * difference between a film that looks like the brand and a film that
	 * looks like a stock template.
	 *
	 * Last because it is the least specific thing here: when the whole
	 * context is trimmed, the film and the post it is for should be the
	 * parts that survive.
	 */
	if t := strings.TrimSpace(designSystemContextBlock(brandID)); t != "" {
		blocks = append(blocks, newContextBlock("designSystem", "Your brand's design system", t))
	}

	c.JSON(http.StatusOK, gin.H{
		"designId": designID,
		// Named so the panel can say WHICH content without parsing the body.
		"contentId": d.ContentID,
		"blocks":    blocks,
	})
}

/*
 * designSystemContextBlock is the brand kit as the panel and the local
 * agent want it.
 *
 * The same text the web studio's system prompt carries, with its own
 * heading line taken off: the block already has a title, and "Your
 * brand's design system / Brand Design System (…)" reads as a stutter
 * in a panel someone opened to read. The imperative in that heading is
 * the part that does the work, so it is kept and said once.
 *
 * Falls back to the whole string if the heading ever changes — a block
 * with one redundant line is a great deal better than no brand kit.
 */
func designSystemContextBlock(brandID string) string {
	ds := loadDesignSystem(brandID)
	out := designSystemPromptBlock(ds)

	/*
	 * ── The kit the agent can actually USE ───────────────────────────────
	 *
	 * designSystemPromptBlock is prose: identity, voice, rules, imagery,
	 * and the colours and fonts written out as English. Useful to read,
	 * impossible to paste into a film — and it mentions no logo at all,
	 * because the Logos array never had a sentence written for it.
	 *
	 * So the LOCAL agent, whose entire brand knowledge comes from this
	 * endpoint, had three logo URLs sitting in Firestore and no way to
	 * learn any of them. It drew its own wordmark. Meanwhile the web
	 * studio had had the URLs all along: buildSystemPrompt appends
	 * brandKitCSS for every design module. One reader got custom
	 * properties it could drop straight into CSS; the other got an
	 * adjective.
	 *
	 * Both now, in one block: the prose first because it is what a person
	 * reads in the "what the assistant knows" panel, the variables after
	 * it because they are what the model types.
	 */
	// Error dropped on purpose: the brand is wanted only for the avatar
	// brandKitCSS falls back to when no logo has been uploaded, and
	// brandLogoURL takes nil. A missing fallback costs one CSS variable and
	// is not worth failing the whole context over.
	brand, _ := loadBrand(brandID)
	css := brandKitCSS(ds, brandLogoURL(brand))

	const head = "Brand Design System (the brand's declared standard — every piece you create must follow it):\n"
	if rest, ok := strings.CutPrefix(out, head); ok {
		out = "The brand's declared standard. Every piece you make for it must follow it.\n" + rest
	}
	if css == "" {
		return out
	}
	kit := "Brand kit CSS variables — use these custom properties in any film you " +
		"write so colours, type and logo match the brand:\n" + css
	if strings.TrimSpace(out) == "" {
		return kit
	}
	return out + "\n\n" + kit
}
