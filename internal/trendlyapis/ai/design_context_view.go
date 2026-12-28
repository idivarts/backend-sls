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

	/*
	 * Three slim blocks: what this film IS, what post it is for, and the
	 * voice to write it in — plus the names to call for everything else.
	 *
	 * It used to be the whole world pasted in: the timeline clip by clip,
	 * the post in full, the brand kit twice over, ~2,900 tokens resent on
	 * every message. The agent can ask now, so what it needs up front is
	 * the ids and a sentence. See design_context_slim.go for what stays
	 * inline and why.
	 *
	 * This endpoint is also what the "what the assistant knows" panel
	 * draws, and that is the point: there is one answer to "what was it
	 * told", so the panel cannot drift from the prompt.
	 */
	blocks := make([]contextBlock, 0, 4)
	if t := strings.TrimSpace(slimFilmBlock(d, designID)); t != "" {
		blocks = append(blocks, newContextBlock("film", "The film on screen", t))
	}
	if t := strings.TrimSpace(slimContentBlock(brandID, d.ContentID)); t != "" {
		blocks = append(blocks, newContextBlock("content", "The content this film is for", t))
	}
	if t := strings.TrimSpace(slimBrandBlock(brandID)); t != "" {
		blocks = append(blocks, newContextBlock("designSystem", "Your brand's voice", t))
	}
	// A fourth block, and the panel's whole premise is why it is here: these
	// bytes come from the same function the system prompt is built from, so a
	// block that reaches the model reaches the panel. Adding the cut and
	// platform context to the prompt without adding it here would make the
	// panel quietly describe something smaller than the truth.
	if t := strings.TrimSpace(designCutContextBlock(brandID, d)); t != "" {
		blocks = append(blocks, newContextBlock("platforms", "Where this film is going", t))
	}

	c.JSON(http.StatusOK, gin.H{
		"designId": designID,
		// Named so the panel can say WHICH content without parsing the body.
		"contentId": d.ContentID,
		"blocks":    blocks,
		/*
		 * What it was HANDED is `blocks`; what it can go and GET is this.
		 *
		 * Both halves matter now. Phase 4 made the handed half small on
		 * purpose, and a panel showing only that half describes something
		 * smaller than the truth — which is how a user ends up pasting
		 * their own palette into a prompt beside an agent that could have
		 * fetched it. See context_reach.go for why it is derived.
		 */
		"reach": buildReach(),
	})
}
