// Package design is the Design Studio v3 API.
//
// ⚠️ A DESIGN IS NOT SCOPED TO A CONTENT. Every route here is
// /brands/:brandId/designs/… with no :contentId, which is the whole point of
// v3: a design lives at brands/{brandId}/designs/{designId} and carries the
// link to a content as an optional field. That is what lets Design Studio sit
// in the Playground section of the drawer as something you open, rather than
// a mode you can only enter from a post.
//
// Compare internal/trendlyapis/studio, whose every route is
// /brands/:brandId/contents/:contentId/… — that package is v1/v2 and stays
// alive until Phase 6.
//
// Designs are BACKEND-WRITTEN AND CLIENT-READ. The document carries the render
// lifecycle and the pointer to the project in S3; a client able to write
// renderStatus could mark an unrendered design done, and one able to write
// projectPrefix could point it at another brand's files. firestore.rules says
// `allow write: if false` for exactly that reason, so every mutation comes
// through here.
package design

import (
	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/middlewares"
)

// RegisterRoutes wires /api/design onto the engine. Manager session
// throughout: a design belongs to a brand, and only a brand's team authors in
// one.
func RegisterRoutes(engine *gin.Engine) {
	g := engine.Group("/api/design",
		middlewares.ValidateSessionMiddleware(),
		middlewares.TrendlyMiddleware("managers"),
	)

	base := "/brands/:brandId/designs"

	g.POST(base, CreateDesign)
	g.GET(base, ListDesigns)
	g.GET(base+"/:designId", GetDesign)

	// Renaming. A PATCH on the design itself, and the ONLY route that
	// writes a field a person typed — everything else here is written by
	// the pipeline. Without it every film in the list stayed "Untitled
	// design", because firestore.rules denies client writes outright and
	// there was nowhere else to set it.
	g.PATCH(base+"/:designId", RenameDesign)

	// Preview comes BEFORE render, and charges nothing. It captures stills
	// across the film so the user can approve what they are about to pay for
	// — Hyperframes' own loop snapshots at step 3 and renders at step 5
	// because "passing checks alone is not a reason to render".
	g.POST(base+"/:designId/preview", PreviewDesign)

	// Scoring is a frontier vision call over the preview's frames, so it is
	// its own POST rather than something previewing does for free.
	g.POST(base+"/:designId/score", ScoreDesign)

	// Rendering is a POST because it spends money: it charges the wallet and
	// queues real compute. The response says what state the design is in, not
	// what the render produced — the result arrives on the document, which is
	// what lets a render survive a page reload.
	g.POST(base+"/:designId/render", RenderDesign)

	// Authoring is a 202, not a 200 with the result. Writing a project is a
	// frontier model emitting several HTML documents and does not fit in API
	// Gateway's 29-second ceiling — the first attempt at doing it inline
	// returned 504 with nothing stored. The job runs on the studio queue and
	// reports on the design document, which the app already watches.
	g.POST(base+"/:designId/author", AuthorDesign)

	// Going back to a revision. A POST because it changes which bytes the
	// renderer, the preview and the player all read — and the list it acts
	// on needs no GET of its own, because revisions ride on the design
	// document the app already watches.
	g.POST(base+"/:designId/revisions/:n/restore", RestoreDesignRevision)

	// One element, changed directly — the edits that should never cost a
	// model call. A POST because it writes a revision, but it charges
	// nothing and there is no job: the answer carries the new player URL.
	g.POST(base+"/:designId/element", EditDesignElement)

	// The same element, changed by asking. A model call, so it charges the
	// wallet and is gated by the plan — but scoped to one element, which
	// is what makes it an edit rather than a re-roll of the whole film.
	g.POST(base+"/:designId/element/ai", EditDesignElementWithAI)

	// The film's shape: retime, reorder, duplicate, add, delete a scene.
	// Scenes play one after another, so every one of those ripples — the
	// rule is stated in structure.go and shown in the panel.
	g.POST(base+"/:designId/structure", EditDesignStructure)

	// The film as words. A GET because reading a script changes nothing;
	// editing a line goes back through /element, so there is one write
	// path rather than two.
	g.GET(base+"/:designId/script", GetDesignScript)

	// The media panel: what the project holds, and putting something into
	// a scene. Adding media writes a DECLARATION — this runs in a Lambda
	// with no media-use — so the next preview or render fetches it through
	// the Phase 9a path. One resolver, one ledger, one credit limit.
	g.GET(base+"/:designId/assets", ListDesignAssets)
	g.POST(base+"/:designId/media", PlaceDesignMedia)

	// The project directory itself — the manifest, and one file at a time.
	//
	// For the studio-server adapter, which is a Node service holding no
	// Firestore client and no bucket credentials: everything it knows about
	// a brand's film it learns here, under the same manager session and the
	// same calendar privilege as every other read in this group. See
	// project_files.go.
	//
	// Not covered by /assets, which answers the media panel and so lists
	// only files with an assetKind — never the HTML the film is made of.
	g.GET(base+"/:designId/project", ListDesignProjectFiles)
	g.GET(base+"/:designId/project/file", GetDesignProjectFile)

	// The write half: an edited composition becomes the next revision,
	// through the same commit helper the inspector and the AI edit use.
	// EDITOR privilege, where the two reads above are VIEW.
	g.PUT(base+"/:designId/project/document", PutDesignProjectDocument)
}
