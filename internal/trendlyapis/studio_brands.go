package trendlyapis

import (
	"log"
	"net/http"
	"sort"

	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/middlewares"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

// ListMyBrands answers "which brands can I work in".
// GET /api/v2/managers/me/brands
//
// The brand app reads this from Firestore on the client. The desktop app
// cannot: it holds no Firebase client and signs in over OAuth, so it needs the
// same answer over HTTP. Everything else it does is already an HTTP call
// against a brand id, and this is the one thing it could not get.
func ListMyBrands(c *gin.Context) {
	// Through the middleware's own accessor, never a raw context key.
	//
	// This read the key "user"+"Id", which NOTHING in this repo ever sets, so
	// it came back empty for every caller and the endpoint answered 401 to a
	// perfectly good token. The middleware files the uid under "firebaseUID",
	// and GetUserId is the accessor it uses itself.
	//
	// The 401 was indistinguishable from the unauthenticated one, which is
	// how a smoke test that only checked "no token → 401" passed over it.
	uid, ok := middlewares.GetUserId(c)
	if !ok || uid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "not signed in"})
		return
	}

	brands, err := trendlymodels.ListMyBrands(c.Request.Context(), uid)
	if err != nil {
		log.Printf("studio: listing brands for %s failed: %v", uid, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not read your brands"})
		return
	}

	// A stable order, so the picker does not reshuffle between launches.
	sort.Slice(brands, func(i, j int) bool { return brands[i].Name < brands[j].Name })

	// The manager's own theme, so the desktop can match the brand app instead
	// of framing a light page in a dark window.
	//
	// It rides this call rather than getting a route of its own because this is
	// the one request the window already makes at boot and again after
	// onboarding — so the theme is there before the first paint, instead of
	// arriving a frame later and repainting the whole shell in front of the
	// person. A manager that cannot be read is not an error here: the window
	// falls back to the system scheme, which is what it did before any of this.
	var theme string
	manager := &trendlymodels.Manager{}
	if err := manager.Get(uid); err != nil {
		log.Printf("studio: reading manager %s for theme failed: %v", uid, err)
	} else if manager.Settings != nil {
		theme = manager.Settings.Theme
	}

	c.JSON(http.StatusOK, gin.H{"brands": brands, "theme": theme})
}
