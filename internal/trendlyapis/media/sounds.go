package media

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/elevenlabs"
	"github.com/idivarts/backend-sls/pkg/heygen"
)

// SearchSounds searches HeyGen's music or sound-effect catalogue.
//
// ── Why this is not metered and not gated on the wallet ─────────────────────
// Searching is browsing. A brand with an exhausted wallet can still look
// through a library — blocking that would stop them discovering what they
// would be buying, which is the opposite of what an upgrade prompt is for. The
// charge, if any, lands when a track is SAVED, which does cost a download and
// storage.
//
// Whether HeyGen bills the search itself is UNDOCUMENTED rather than known to
// be free: the endpoint is absent from their pricing-estimate list of billable
// operations, which is suggestive and not a statement. Worth re-checking
// against a credit balance before this carries real traffic.
func SearchSounds(c *gin.Context) {
	query := strings.TrimSpace(c.Query("query"))
	if query == "" {
		// The upstream endpoint 400s without one and there is no "list all"
		// call, so a picker cannot open on a default shelf — it has to ask for
		// something. Saying so plainly beats relaying a vendor error.
		c.JSON(http.StatusBadRequest, gin.H{"error": "query is required", "detail": "the sound catalogue has no browse-all; search for something"})
		return
	}

	kind := heygen.SoundKindMusic
	if c.Query("type") == heygen.SoundKindEffects {
		kind = heygen.SoundKindEffects
	}
	limit, _ := strconv.Atoi(c.Query("limit"))

	res, err := heygen.SearchSounds(c.Request.Context(), heygen.SoundSearch{
		Query: query,
		Kind:  kind,
		Limit: limit,
		Token: c.Query("token"),
	})
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not search sounds", "detail": err.Error()})
		return
	}
	c.JSON(http.StatusOK, res)
}

type saveSoundReq struct {
	// SoundID is the catalogue id to keep.
	SoundID string `json:"soundId" binding:"required"`
	// Query and Type repeat the search that found it. See the note below on
	// why the URL is not accepted from the caller.
	Query string `json:"query" binding:"required"`
	Type  string `json:"type"`
	Title string `json:"title"`
}

// SaveSound downloads a catalogue track and files it in the brand's library.
//
// ── Why the caller sends an id and a query, not the URL it already has ──────
// The obvious design is for the client to post back the `audioUrl` the search
// gave it. That would make this an open proxy: a handler that downloads any
// URL a caller names and stores the bytes in our bucket under their brand.
// The guard in pkg/heygen stops it reaching a private address, which is the
// dangerous case, but it would still fetch and host arbitrary public files on
// our infrastructure and our bandwidth.
//
// So the URL is never taken from the caller. The search is re-run server-side
// — it is a cheap call against a vendor we already trust — and the id is
// matched in ITS results, so the URL being fetched always came from HeyGen.
//
// This also fixes a second problem for free: those URLs are pre-signed and
// expire, and the docs say not to cache them. A client that sat on a search
// result for an hour would be posting back a dead link; re-searching gets a
// fresh one.
func SaveSound(c *gin.Context) {
	brandID := c.Param("brandId")
	var req saveSoundReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	kind := heygen.SoundKindMusic
	if req.Type == heygen.SoundKindEffects {
		kind = heygen.SoundKindEffects
	}

	// Looked up with the threshold wide open: the caller is naming one exact
	// id it has already seen, so relevance ranking is not the question here,
	// and the default 0.7 could easily exclude the very track being saved.
	res, err := heygen.SearchSounds(c.Request.Context(), heygen.SoundSearch{
		Query: req.Query, Kind: kind, Limit: 50, MinScore: 0.01,
	})
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not look up sound", "detail": err.Error()})
		return
	}
	var found *heygen.Sound
	for i := range res.Sounds {
		if res.Sounds[i].ID == req.SoundID {
			found = &res.Sounds[i]
			break
		}
	}
	if found == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "sound not found for that search", "detail": "the catalogue link may have expired; search again and retry"})
		return
	}

	audio, err := heygen.FetchSound(c.Request.Context(), found.AudioURL)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not download sound", "detail": err.Error()})
		return
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = found.Name
	}
	mediaID, url, err := UploadAudioMedia(c.Request.Context(), &elevenlabs.Audio{
		Data: audio.Data, ContentType: audio.ContentType, Ext: audio.Ext,
	}, brandID, &trendlymodels.AssetOrigin{
		// Stock, not generated: this track existed before the brand asked for
		// it and nothing was synthesised. Filing it as "generated" would claim
		// a provenance it does not have.
		Kind:     trendlymodels.AssetOriginStock,
		Provider: "heygen",
		Prompt:   req.Query,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not store sound"})
		return
	}

	audioKind := "music"
	if kind == heygen.SoundKindEffects {
		audioKind = "sfx"
	}
	id, _ := trendlymodels.CreateGeneratedAudio(&trendlymodels.GeneratedAudio{
		BrandID:    brandID,
		Kind:       audioKind,
		Provider:   "heygen",
		Prompt:     req.Query,
		Title:      title,
		URL:        url,
		DurationMs: int64(found.DurationS * 1000),
		Status:     "ready",
	})

	c.JSON(http.StatusOK, gin.H{
		"id": id, "mediaId": mediaID, "url": url, "kind": audioKind,
		"durationMs": int64(found.DurationS * 1000), "title": title,
		"peakOffsetMs": int64(found.PeakOffsetS * 1000), "placement": found.Placement,
	})
}
