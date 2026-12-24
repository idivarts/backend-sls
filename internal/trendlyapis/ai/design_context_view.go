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
	 * The film block is the brief MINUS the content block, so the two are
	 * not shown twice. Splitting on the heading rather than rebuilding the
	 * film half keeps one source: if the brief gains a section tomorrow it
	 * appears here without anyone remembering to add it.
	 */
	brief := designStudioBrief(brandID, designID)
	content := designContentBlock(brandID, d.ContentID)
	film := filmHalf(brief, content)
	if t := strings.TrimSpace(film); t != "" {
		blocks = append(blocks, contextBlock{Key: "film", Title: "The film on screen", Body: t})
	}
	if t := strings.TrimSpace(content); t != "" {
		blocks = append(blocks, contextBlock{
			Key:   "content",
			Title: "The content this film is for",
			Body:  t,
		})
	}

	c.JSON(http.StatusOK, gin.H{
		"designId": designID,
		// Named so the panel can say WHICH content without parsing the body.
		"contentId": d.ContentID,
		"blocks":    blocks,
	})
}

/*
filmHalf is the brief with the content block taken off the end.

Pure, and tested, for a failure that is quiet: designStudioBrief appends
the content block LAST, so trimming it off leaves the film half — but if
anything is ever appended after it, the trim stops matching and the
content is shown TWICE in the panel, once under each heading. That reads
as the assistant having been told the same thing twice, which is the one
thing a panel built to be trusted must not imply. A test pins the
assumption so the day it stops holding is a red build.
*/
func filmHalf(brief, content string) string {
	if content == "" {
		return brief
	}
	return strings.TrimSuffix(brief, content)
}
