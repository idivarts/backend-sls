package design

import (
	"log"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

// DeleteDesign removes a design, and says what to do with the post it is on.
//
//	DELETE /api/design/brands/:brandId/designs/:designId?linkedContent=keep|delete
//
// ── Why the caller has to answer ────────────────────────────────────────────
// A design and a content are independent documents joined by two optional
// fields. Either answer is defensible — a film made for a post being
// abandoned usually goes with it, a film reused across posts must not — so
// the person is asked and their answer arrives here. Absent means `keep`,
// which is the one that cannot lose something nobody named.
//
// ⚠️ `keep` still has work to do. Unlinking is TWO writes: the design goes,
// and the content's `designV3Ref` has to be cleared or the post screen opens
// a design that is not there. Deleting one end of a link is not breaking it.
func DeleteDesign(c *gin.Context) {
	brandID, designID, ok := guard(c, true)
	if !ok {
		return
	}

	choice, err := trendlymodels.ParseLinkDelete(c.Query("linkedContent"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	ctx := c.Request.Context()
	d, err := trendlymodels.GetDesign(ctx, brandID, designID)
	if err != nil {
		log.Printf("delete design %s/%s: reading the design: %v", brandID, designID, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not read the design"})
		return
	}
	/*
	 * ⚠️ A MISSING design is (nil, nil) from GetDesign, not an error.
	 *
	 * Without this the next line read ContentID off a nil pointer and the
	 * whole call panicked — answering 500 with an empty body for the one
	 * request most likely to be a retry. Seen on dev as a recovered panic
	 * at this file's own line 47.
	 *
	 * It matters most to a caller that is already cleaning up: Studio's
	 * handover deletes the design it made when a step fails, and a second
	 * attempt — or a cleanup racing a person pressing Delete — lands here
	 * with the design already gone. "It is not there" is the outcome that
	 * caller wanted, and 404 is how it reads that.
	 */
	if d == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "that design does not exist"})
		return
	}

	// Read the link BEFORE the delete: afterwards there is nothing left to
	// read it off, and a failure here must not leave a content pointing at a
	// design that has gone.
	contentID := d.ContentID

	if contentID != "" && choice.DeletesTheOtherSide() {
		// The post goes too. Its own guards still apply — a scheduled or
		// already-published post is not deletable just because its design is,
		// and taking the design while refusing the post would leave the post
		// with no film and no explanation.
		ct, cerr := trendlymodels.GetContent(brandID, contentID)
		if cerr == nil && ct != nil {
			if why := trendlymodels.ContentDeleteRefusal(ct); why != "" {
				c.JSON(http.StatusConflict, gin.H{
					"error":  why,
					"reason": "content_protected",
				})
				return
			}
		}
	}

	if err := trendlymodels.DeleteDesignDoc(ctx, brandID, designID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	out := gin.H{"deleted": designID, "linkedContent": string(choice)}

	if contentID != "" {
		if choice.DeletesTheOtherSide() {
			swept, derr := trendlymodels.DeleteContentTree(ctx, brandID, contentID)
			if derr != nil {
				// The design is already gone, so this is a partial outcome and
				// is reported as one rather than as a failure of the whole
				// call — answering 500 would invite a retry that 404s on a
				// design that no longer exists.
				out["contentError"] = derr.Error()
			} else {
				out["deletedContent"] = contentID
				out["sweptSubdocuments"] = swept
			}
		} else if cerr := trendlymodels.ClearContentDesignV3Ref(ctx, brandID, contentID); cerr != nil {
			out["contentError"] = cerr.Error()
		} else {
			out["unlinkedContent"] = contentID
		}
	}

	c.JSON(http.StatusOK, out)
}
