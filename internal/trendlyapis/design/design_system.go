package design

import (
	"log"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/middlewares"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

// The brand's Design System over HTTP.
//
// The model has been here since the Design System shipped, but only backend
// callers used it: the AI reads it for prompt context and the design pipeline
// turns it into a brand kit. The editor is in the brand app, which writes the
// Firestore document directly from the client.
//
// Trendly Studio cannot do that. It has no Firestore client — it is an
// Electron app holding a Firebase ID token and talking to this API — so
// without these two routes the desktop app can only link out to the web
// editor, which is what it was doing. Two routes are cheaper than a Firestore
// client in the main process, and they keep the single rule that backend
// Firestore access goes through a model.

type designSystemBody struct {
	DesignSystem *trendlymodels.BrandDesignSystem `json:"designSystem" binding:"required"`

	// BaseUpdatedAt is the updatedAt the client last read, or 0 when it read
	// no document at all.
	//
	// A save here replaces the whole document, because that is the only way
	// a cleared field — a removed colour, an emptied section — actually goes
	// away. Full replacement and two editors is how one of them silently
	// loses work: the desktop opens the page, the web app saves, the desktop
	// saves twenty minutes later and the web app's edit is gone with nothing
	// to show it ever existed. So the client says what it was editing, and a
	// save against a document that has moved on is refused rather than
	// applied.
	BaseUpdatedAt int64 `json:"baseUpdatedAt"`
}

// GetBrandDesignSystem returns a brand's Design System.
//
// GET /api/design/brands/:brandId/system
//
// A brand that has never made one is not an error: it gets an empty document,
// the same way the AI treats a missing Design System as simply having no
// design-system context.
func GetBrandDesignSystem(c *gin.Context) {
	brandID, _, ok := guard(c, false)
	if !ok {
		return
	}
	ds, err := trendlymodels.GetDesignSystem(c.Request.Context(), brandID)
	if err != nil {
		log.Printf("design system read failed for %s: %v", brandID, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not read the design system"})
		return
	}
	if ds == nil {
		c.JSON(http.StatusOK, gin.H{"designSystem": trendlymodels.BrandDesignSystem{}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"designSystem": ds})
}

// PutBrandDesignSystem replaces a brand's Design System.
//
// PUT /api/design/brands/:brandId/system
//
// 409 with the current document when someone else has saved since the client
// read it, so the caller can show what changed instead of overwriting it.
func PutBrandDesignSystem(c *gin.Context) {
	brandID, _, ok := guard(c, true)
	if !ok {
		return
	}

	var body designSystemBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	ctx := c.Request.Context()
	current, err := trendlymodels.GetDesignSystem(ctx, brandID)
	if err != nil {
		log.Printf("design system read-before-write failed for %s: %v", brandID, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not read the design system"})
		return
	}
	var currentUpdatedAt int64
	if current != nil {
		currentUpdatedAt = current.UpdatedAt
	}
	if currentUpdatedAt != body.BaseUpdatedAt {
		c.JSON(http.StatusConflict, gin.H{
			"error":        "the design system changed since you opened it",
			"designSystem": current,
		})
		return
	}

	ds := body.DesignSystem
	// The id is the document's name and is always "main"; it is not content,
	// and writing it back would store it as a field.
	ds.ID = ""
	ds.UpdatedAt = time.Now().UnixMilli()
	if uid, found := middlewares.GetUserId(c); found {
		ds.UpdatedBy = uid
	}

	if err := trendlymodels.UpsertDesignSystem(ctx, brandID, ds); err != nil {
		log.Printf("design system write failed for %s: %v", brandID, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not save the design system"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"designSystem": ds})
}
