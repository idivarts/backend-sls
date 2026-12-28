// Package contents holds the handlers for a content document itself, as
// opposed to publishing it (internal/trendlyapis/publishing) or designing for
// it (internal/trendlyapis/design).
package contents

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/idivarts/backend-sls/internal/middlewares"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

// DeleteContent removes a post, and says what to do with the design on it.
//
//	DELETE /api/v2/brands/:brandId/contents/:contentId?linkedDesign=keep|delete
//
// ── Why this exists at all ──────────────────────────────────────────────────
// The brand app deleted a post with a client-side `deleteDoc` on the content
// document. Three things that costs, every time:
//
//  1. Every design that pointed at the post kept its `contentId`, pointing at
//     an id with nothing behind it. The design model's own header calls this
//     out as the thing that must not happen, and names
//     UnlinkDesignsFromContent as the fix — which the client path never
//     called, because it could not: firestore.rules denies client writes to
//     `designs` outright.
//  2. A document delete in Firestore does NOT take its subcollections. The
//     post's `variations` survived it, reachable by collection-group query
//     for ever, and applicable again to any content that reused the id.
//  3. Nothing checked whether the post was scheduled or already out.
//
// So the delete moves here, where all three can be honoured and where the
// person's answer about the design can actually be carried out.
func DeleteContent(c *gin.Context) {
	brandID := c.Param("brandId")
	contentID := c.Param("contentId")

	if _, allowed := middlewares.RequireFeaturePrivilege(c, brandID,
		trendlymodels.FeatureContentCalendar, trendlymodels.PrivCalendarEditor); !allowed {
		return
	}

	choice, err := trendlymodels.ParseLinkDelete(c.Query("linkedDesign"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	ctx := c.Request.Context()
	ct, err := trendlymodels.GetContent(brandID, contentID)
	if err != nil || ct == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "that post does not exist"})
		return
	}
	if why := trendlymodels.ContentDeleteRefusal(ct); why != "" {
		c.JSON(http.StatusConflict, gin.H{"error": why, "reason": "content_protected"})
		return
	}

	out := gin.H{"deleted": contentID, "linkedDesign": string(choice)}

	// The designs go FIRST, whichever answer this is.
	//
	// Unlinking after the content is gone leaves a window where the designs
	// point at a dead id, and if this died in that window they would point at
	// it for ever — the same reasoning DeleteContentInRange gives, and the
	// reason a failure here stops the delete instead of orphaning them.
	if choice.DeletesTheOtherSide() {
		gone, derr := trendlymodels.DeleteDesignsForContent(ctx, brandID, contentID)
		if derr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": derr.Error()})
			return
		}
		out["deletedDesigns"] = gone
	} else {
		unlinked, uerr := trendlymodels.UnlinkDesignsFromContent(ctx, brandID, contentID)
		if uerr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": uerr.Error()})
			return
		}
		out["unlinkedDesigns"] = unlinked
	}

	swept, derr := trendlymodels.DeleteContentTree(ctx, brandID, contentID)
	if derr != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": derr.Error()})
		return
	}
	out["sweptSubdocuments"] = swept

	c.JSON(http.StatusOK, out)
}
