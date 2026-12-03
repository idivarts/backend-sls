package rendering

import (
	"context"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

// ── What is this content's film, and has it been exported? ──────────────────
//
// One question, asked by the publish gate when a scheduled post comes due. A
// post publishes its ATTACHMENTS, and for a post made in Design Studio those
// attachments are written by the render worker when the MP4 lands — so a post
// whose film has never been rendered has nothing to publish, and one whose
// film changed after the last render would publish the previous cut.
//
// ── What used to be here ────────────────────────────────────────────────────
// A precedence rule between two v2 media kinds: a content could carry an HTML
// design revision AND a composition (a timeline) and they disagreed about what
// "the current media" was, so the rule lived here once rather than in both the
// Render button and the publish gate. Both of those documents are gone. A post
// has one film or no film, which is why this file is now a lookup.
type FilmTarget struct {
	// DesignID is the film: brands/{brandID}/designs/{designID}.
	DesignID string

	RenderURL     string
	RenderStatus  string
	ChargedTokens int64
}

// ResolveFilmTarget returns the content's film, or nil when it has none.
//
// nil is the common and correct answer: a post whose media is an upload has
// nothing to render, and the gate publishes it as it stands.
func ResolveFilmTarget(brandID string, ct *trendlymodels.Content) (*FilmTarget, error) {
	if ct == nil || ct.DesignV3Ref == nil || ct.DesignV3Ref.DesignID == "" {
		return nil, nil
	}
	// The DESIGN document, not the pointer on the content. The pointer caches
	// renderUrl for the app to read, and a cache is exactly what must not be
	// trusted by the thing deciding whether to spend money on a render.
	d, err := trendlymodels.GetBrandDesign(context.Background(), brandID, ct.DesignV3Ref.DesignID)
	if err != nil || d == nil {
		return nil, err
	}
	return &FilmTarget{
		DesignID:      d.ID,
		RenderURL:     d.RenderURL,
		RenderStatus:  d.RenderStatus,
		ChargedTokens: d.ChargedTokens,
	}, nil
}

// InFlight reports whether a render for this film is already running, so the
// gate waits rather than starting a second one.
func (t *FilmTarget) InFlight() bool {
	return t.RenderStatus == trendlymodels.DesignRenderQueued ||
		t.RenderStatus == trendlymodels.DesignRenderRendering
}
