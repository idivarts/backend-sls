package media

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/middlewares"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

// ── Why these endpoints needed a guard of their own ─────────────────────────
//
// Every route in this package takes the brand from the URL path and trusts it.
// The middleware in front of them, TrendlyMiddleware("managers"), establishes
// only that the caller is A manager — not that they manage THIS brand. So any
// authenticated manager could post to another organisation's brand id and have
// audio generated into their library, their S3 prefix and against their token
// wallet.
//
// The ai package has carried verifyBrandAccess for exactly this since it
// shipped, and consults it on conversation create. This package had no
// equivalent; the check was simply absent rather than deliberately skipped.
//
// Checked by reading the brand's own membership document, which is the same
// question the ai package asks, through the model that owns that collection.
func guardBrand(c *gin.Context) (brandID string, ok bool) {
	brandID = c.Param("brandId")
	managerID, _ := middlewares.GetUserId(c)
	if brandID == "" || managerID == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthenticated"})
		return "", false
	}
	var member trendlymodels.BrandMember
	if err := member.Get(brandID, managerID); err != nil {
		// 404, not 403: a manager has no business learning which brand ids
		// exist by which ones answer "forbidden".
		c.JSON(http.StatusNotFound, gin.H{"error": "brand not found"})
		return "", false
	}
	return brandID, true
}
