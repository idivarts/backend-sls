package trendlymodels

import (
	"context"
	"fmt"
	"log"

	"cloud.google.com/go/firestore"
)

// The pointer a content carries to its Design Studio v3 film.
//
// ── Why the content needs one at all ────────────────────────────────────────
// The link already existed in the other direction: a Design carries ContentID,
// and ListDesignsForContent reads it. What was missing is the reverse —
// nothing on the CONTENT said it had a film, so the content detail page could
// not show one without a request of its own, and PreviewURL (the page that
// plays the film before any render, and so the only way an unrendered design
// is viewable) was not written anywhere a post could read it.
//
// ── Two writers, different keys ─────────────────────────────────────────────
// Deliberate, and the reason every write here uses DOTTED PATHS rather than
// replacing the map:
//
//	previewUrl / durationMs / width / height  ← MirrorDesignToContent, below
//	renderUrl / renderedAt                    ← the render worker
//	                                            (services/render-worker →
//	                                             setDesignV3Result)
//
// The worker's Node write merges; so must ours. Replacing the map from either
// side erases the other's work: a render would drop the player, and the next
// edit would drop the render.
//
// ⚠️ This field is BACKEND-WRITTEN AND CLIENT-READ, like the design document
// itself. A client able to write it could point its own post at another
// brand's film.
type ContentDesignV3Ref struct {
	DesignID   string `json:"designId" firestore:"designId"`
	PreviewURL string `json:"previewUrl,omitempty" firestore:"previewUrl,omitempty"`
	DurationMs int    `json:"durationMs,omitempty" firestore:"durationMs,omitempty"`
	Width      int    `json:"width,omitempty" firestore:"width,omitempty"`
	Height     int    `json:"height,omitempty" firestore:"height,omitempty"`
	// RenderURL and RenderedAt are the worker's. Declared so a read of a
	// content does not silently drop them.
	RenderURL  string `json:"renderUrl,omitempty" firestore:"renderUrl,omitempty"`
	RenderedAt int64  `json:"renderedAt,omitempty" firestore:"renderedAt,omitempty"`
	UpdatedAt  int64  `json:"updatedAt,omitempty" firestore:"updatedAt,omitempty"`
}

// DesignContentMirror is what a content needs to know about its film.
//
// A struct rather than six positional arguments because every field is a
// number or a string and three of them are dimensions: a call site that
// transposes width and height compiles and is wrong on screen.
type DesignContentMirror struct {
	DesignID   string
	PreviewURL string
	DurationMs int
	Width      int
	Height     int
}

// MirrorDesignToContent writes the viewable state of a design onto the content
// it is linked to.
//
// ── Why this is called from the revision writers ────────────────────────────
// Every path that changes what the film looks like — authoring it, editing an
// element by hand or by asking, restoring a revision, dropping in media,
// retiming a scene — commits a revision. So CommitDesignRevision and
// RestoreDesignRevision are the two places that cannot be bypassed, and a new
// write path gets the mirror for free rather than having to remember it. The
// alternative, mirroring at each handler, is five call sites today and a
// forgotten sixth tomorrow, with the symptom being a post that shows the film
// from before the user's last edit.
//
// ── Why it is best-effort, and OUTSIDE the transaction ──────────────────────
// The transaction's job is to keep the revision list and the pointer agreeing
// with each other. Pulling a second document into it would mean a content
// write failing rolls back a design edit that is already on S3 — losing work
// to keep a cache fresh. So the caller commits first and mirrors after: a
// failure here leaves the post showing the previous film, which the next edit
// corrects, and the design itself is intact either way.
//
// An EMPTY previewURL clears the key rather than leaving the old one, for the
// same reason SetDesignProject does: a rewrite whose player could not be
// written must not leave a post playing the film from before it.
func MirrorDesignToContent(ctx context.Context, brandID, contentID string, m DesignContentMirror) error {
	if brandID == "" || contentID == "" || m.DesignID == "" {
		return fmt.Errorf("MirrorDesignToContent: empty brandID, contentID or designID")
	}
	return UpdateContent(ctx, brandID, contentID, designV3RefUpdates(m, nowMs()))
}

// designV3RefUpdates is the write itself, as data.
//
// Split out so the two rules below can be tested without a Firestore: both
// are the kind that fail silently and look like a rendering bug.
//
// ⚠️ EVERY PATH IS DOTTED. A map value would replace the whole field and take
// the render worker's renderUrl with it — see the note at the top of this file.
func designV3RefUpdates(m DesignContentMirror, now int64) []firestore.Update {
	// An EMPTY previewURL clears the key rather than leaving the old one, for
	// the same reason SetDesignProject does: a rewrite whose player
	// could not be written must not leave a post playing the film from
	// before it.
	var preview any = m.PreviewURL
	if m.PreviewURL == "" {
		preview = firestore.Delete
	}
	updates := []firestore.Update{
		{Path: "designV3Ref.designId", Value: m.DesignID},
		{Path: "designV3Ref.previewUrl", Value: preview},
		{Path: "designV3Ref.updatedAt", Value: now},
	}
	// Zero is not a dimension or a duration — it is "the project did not say".
	// Writing it would tell the app a film is 0ms long and 0 wide, and the app
	// would lay out a timeline and a preview box from those numbers.
	if m.DurationMs > 0 {
		updates = append(updates, firestore.Update{Path: "designV3Ref.durationMs", Value: m.DurationMs})
	}
	// Both or neither: half a canvas is not an aspect ratio.
	if m.Width > 0 && m.Height > 0 {
		updates = append(updates,
			firestore.Update{Path: "designV3Ref.width", Value: m.Width},
			firestore.Update{Path: "designV3Ref.height", Value: m.Height},
		)
	}
	return updates
}

// designContentLink is what a design document says about where its film
// should appear: the post it belongs to, and the canvas it was authored at.
type designContentLink struct {
	ContentID string
	Width     int
	Height    int
}

// readDesignContentLink pulls that off a snapshot, tolerating a design with
// no content and one with no format.
//
// Read INSIDE the revision transaction rather than fetched afterwards, so the
// mirror describes the design as it was when the revision landed. A second
// read after the commit could see a different document.
func readDesignContentLink(snap *firestore.DocumentSnapshot) designContentLink {
	var holder struct {
		ContentID string       `firestore:"contentId"`
		Format    DesignFormat `firestore:"format"`
	}
	if err := snap.DataTo(&holder); err != nil {
		return designContentLink{}
	}
	return designContentLink{
		ContentID: holder.ContentID,
		Width:     holder.Format.Width,
		Height:    holder.Format.Height,
	}
}

// mirrorToLinkedContent updates the post, when there is one, and never fails
// the caller.
//
// A standalone design — opened from the drawer rather than from a post, which
// is the normal case — has no content to mirror to, and that is not a problem
// to report. A mirror that fails IS worth a log: the design is intact and the
// post is showing the previous film, which is confusing in exactly the way a
// silent cache miss always is.
func mirrorToLinkedContent(
	ctx context.Context,
	brandID, designID string,
	link designContentLink,
	previewURL string,
	durationMs int,
) {
	if link.ContentID == "" {
		return
	}
	if err := MirrorDesignToContent(ctx, brandID, link.ContentID, DesignContentMirror{
		DesignID:   designID,
		PreviewURL: previewURL,
		DurationMs: durationMs,
		Width:      link.Width,
		Height:     link.Height,
	}); err != nil {
		log.Printf("design %s/%s: could not mirror onto content %s: %v",
			brandID, designID, link.ContentID, err)
	}
}

// AttachRenderToContent puts a finished film on the post it was made for.
//
// This is the Go half of what services/render-worker's setDesignV3Result
// does in Node, and it has to write the SAME two things, because the publish
// pipeline reads one of them and the content screen reads the other:
//
//	attachments      — what actually publishes. The pipeline knows nothing
//	                   about designs; a post with no video attachment has
//	                   nothing to schedule, however finished its film is.
//	designV3Ref.*    — what the content screen shows, and what says where
//	                   the video came from.
//
// ⚠️ DOTTED PATHS, for the reason at the top of this file: the previewUrl
// half of designV3Ref belongs to the other writer, and a map value would
// take it with it — leaving a post that plays the render but cannot be
// edited back into a film.
//
// attachments IS replaced whole, and deliberately: a design's render is the
// post's video, not one of several. The v2 pipeline writes the same shape,
// which is why a post rendered in Trendly Studio schedules through exactly
// the same path as one rendered on the web.
func AttachRenderToContent(
	ctx context.Context,
	brandID, contentID, designID, renderURL string,
	durationMs, width, height int,
) error {
	if brandID == "" || contentID == "" || designID == "" || renderURL == "" {
		return fmt.Errorf("AttachRenderToContent: brandID, contentID, designID and renderURL are required")
	}
	return UpdateContent(ctx, brandID, contentID,
		attachRenderUpdates(designID, renderURL, durationMs, width, height, nowMs()))
}

// attachRenderUpdates is that write as data, so the dotted-path rule and the
// zero rule can be tested without a Firestore. Both fail silently and look
// like a player bug.
func attachRenderUpdates(
	designID, renderURL string,
	durationMs, width, height int,
	now int64,
) []firestore.Update {
	updates := []firestore.Update{
		{Path: "attachments", Value: []map[string]any{
			{"type": "video", "playUrl": renderURL},
		}},
		{Path: "designV3Ref.designId", Value: designID},
		{Path: "designV3Ref.renderUrl", Value: renderURL},
		{Path: "designV3Ref.renderedAt", Value: now},
	}
	// Same rule as the mirror above: zero is "the renderer did not say", not
	// a duration. A render carries its real length, so when it is there it
	// is better than the project's — the film on disk is the film.
	if durationMs > 0 {
		updates = append(updates, firestore.Update{Path: "designV3Ref.durationMs", Value: durationMs})
	}
	if width > 0 && height > 0 {
		updates = append(updates,
			firestore.Update{Path: "designV3Ref.width", Value: width},
			firestore.Update{Path: "designV3Ref.height", Value: height},
		)
	}
	return updates
}
