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

	// The brand's Design System, which until now only the backend read.
	// The brand app edits the Firestore document straight from the client;
	// Trendly Studio has no Firestore client, so without these it could not
	// show a Design System at all.
	g.GET("/brands/:brandId/system", GetBrandDesignSystem)
	g.PUT("/brands/:brandId/system", PutBrandDesignSystem)

	// Renaming. A PATCH on the design itself, and the ONLY route that
	// writes a field a person typed — everything else here is written by
	// the pipeline. Without it every film in the list stayed "Untitled
	// design", because firestore.rules denies client writes outright and
	// there was nowhere else to set it.
	g.PATCH(base+"/:designId", RenameDesign)

	// Deleting a design asks what happens to the post it is on:
	// ?linkedContent=keep (default) unlinks, ?linkedContent=delete takes the
	// post too. Absent means keep, so no caller can cascade by omission.
	g.DELETE(base+"/:designId", DeleteDesign)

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

	// ── Design sync: the design on someone's own computer ────────────────
	// Checking out takes the design onto one machine and answers with a
	// manifest of its files; pushing makes what came back the next
	// revision; checking in gives the web its editor back. The files
	// themselves never pass through here — the manifest names public URLs,
	// because a project is mostly media and a Lambda is a poor CDN.
	g.POST(base+"/:designId/checkout", CheckOutDesign)
	g.POST(base+"/:designId/push", PushDesign)
	g.POST(base+"/:designId/checkin", CheckInDesign)

	// A render made on someone's own machine, landed where the post can show
	// it. Two calls because the file is tens of megabytes and goes device →
	// bucket directly; see studio_render.go for why Studio uploads what it
	// already rendered instead of paying for a second render in the cloud.
	// A design made on somebody's computer, handed to the cloud for the
	// first time. Its MEDIA has to arrive before the first push, because a
	// push carries source only and commitProject brings media forward by
	// copying from projectPrefix — which a local-first design does not have.
	// Two calls for the same reason the render upload is two: the bytes go
	// device → bucket directly. See assets.go.
	g.POST(base+"/:designId/assets/upload-url", DesignAssetUploadURL)
	g.POST(base+"/:designId/assets/commit", DesignAssetsCommit)

	g.POST(base+"/:designId/studio-render/upload-url", StudioRenderUploadURL)
	g.POST(base+"/:designId/studio-render/done", StudioRenderDone)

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

	// The post this design belongs to, made and linked in one transaction.
	// A design has carried contentId as an optional field since v3 and
	// nothing could ever SET it, so a film made in the Playground was
	// watchable and nothing else — posting it meant redoing the work under a
	// content created by hand.
	g.POST(base+"/:designId/content", CreateContentForDesign)

	// Per-platform cuts. Four routes because creating cuts is NOT rendering
	// them: Export asks first, and only a person's press makes a cut. The
	// list is assembled here rather than in each studio so that "is this cut
	// stale" has one implementation, not two that can disagree.
	g.GET(base+"/:designId/cuts", ListDesignCuts)
	g.POST(base+"/:designId/cuts", CreateDesignCuts)
	g.PATCH(base+"/:designId/cuts/:cutKey", PatchDesignCut)
	g.DELETE(base+"/:designId/cuts/:cutKey", DeleteDesignCut)

	// A multi-file export hands in ONCE, when every file has landed.
	// The per-file done path cannot do this: it would declare a six-slide
	// carousel finished on slide 1, while slides 2-6 are still uploading.
	g.POST(base+"/:designId/studio-render/complete", StudioExportComplete)

	// An export that finished SHORT of its plan: it lands what landed, says
	// which slides did not, and gives back the part of the charge that
	// belongs to film nobody ever encoded. Separate from /complete because
	// the two assert opposite things — /complete makes the publish gate
	// green, and this one must never do that: publishing three slides of a
	// six-slide carousel is the exact failure /complete exists to prevent.
	g.POST(base+"/:designId/studio-render/partial", StudioExportPartial)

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
}
