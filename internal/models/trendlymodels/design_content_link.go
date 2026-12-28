package trendlymodels

// Making a post out of a design.
//
// ── What was missing ────────────────────────────────────────────────────────
// A design has carried ContentID as an OPTIONAL field since v3 — see design.go
// — precisely so a design could be opened from the drawer rather than only
// from a post. Nothing could ever SET that field after the fact. So a design
// made in Trendly Studio was watchable and nothing else: posting it meant
// creating a content by hand, creating a second design under it, and doing the
// whole job twice.
//
// ── Why ONE transaction and not two writes ──────────────────────────────────
// The content document and the link on the design have to land together, and
// each half-way state is a real failure somebody hits:
//
//   - content first, link second → a failure between them leaves an ORPHAN
//     post: a draft carrying a film with nothing pointing back at the design.
//     Nobody goes looking for it and nothing cleans it up.
//   - no re-read of contentId inside the transaction → a double-click makes
//     TWO posts for one design, the second quietly stealing the link from the
//     first, so the post the user is looking at is not the one the design
//     points at.
//
// Re-reading inside the transaction turns the second press into a no-op that
// answers with the FIRST post's id — which is what the UI wants anyway, since
// it can simply open it. That is what alreadyLinked reports.
//
// ── Why the document is a map and not a *Content ────────────────────────────
// Content's firestore tags carry no omitempty, so encoding the struct would
// stamp postingTimeStamp:0 and destinations:null onto every post made here —
// a scheduled time of the epoch and an empty destination list, neither of
// which the web's own create path writes. A map writes the keys we mean and
// leaves the rest genuinely unset, which is what "chosen when scheduling"
// has to look like in the document.

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	firestoredb "github.com/idivarts/backend-sls/pkg/firebase/firestore"
)

// ErrDesignNotFound is returned when the design vanished between the handler's
// read and the transaction's. Rare, and separated from a transport failure
// because the two want different answers: a 404 and a 502.
var ErrDesignNotFound = errors.New("no such design")

// NewContentFromDesign is what the caller may say about the post to be made.
// Every field is optional; the design answers for the rest.
type NewContentFromDesign struct {
	// ManagerID is the session's manager, from middlewares.GetUserId. ⚠️ The
	// uid lives under "firebaseUID"; the "userId" key nothing in this repo
	// sets is why every design made before that was fixed carries an empty
	// managerId (see middlewares/uid_key_test.go).
	ManagerID string

	// Title overrides the design's name. Empty takes the name as-is,
	// "Untitled design" included — see seedContentFromDesign.
	Title string

	// ContentFormat overrides what the design's kind and canvas imply. An
	// unrecognised value is ignored here; the handler is where a client hears
	// that it sent one.
	ContentFormat ContentFormat

	// Platforms is a POINTER because nil and []string{} mean different
	// things, and the difference is the user's. nil is "the caller did not
	// say", which takes every platform the format supports. An explicit empty
	// list is a brand planning a post before deciding — or before connecting
	// — where it goes, and replacing that with the default would be
	// overruling a choice they made.
	Platforms *[]string

	// Script is the film as words, best-effort. Empty when the design has no
	// project yet or the read failed — never a reason to refuse the post.
	Script string
}

// LinkDesignToNewContent creates the post a design belongs to and links the
// two, atomically.
//
// Answers with the id of the post the design now points at. alreadyLinked says
// that post is one that already existed, in which case NOTHING was written.
func LinkDesignToNewContent(
	ctx context.Context,
	brandID, designID string,
	req NewContentFromDesign,
) (contentID string, alreadyLinked bool, err error) {
	if brandID == "" || designID == "" {
		return "", false, fmt.Errorf("LinkDesignToNewContent: empty brandID or designID")
	}
	designRef := designDoc(brandID, designID)

	terr := firestoredb.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		// Reset on every attempt. The closure runs again on contention, and
		// carrying the previous attempt's id into this one's answer would hand
		// the caller a post that was never committed.
		contentID, alreadyLinked = "", false

		snap, gerr := tx.Get(designRef)
		if gerr != nil {
			if status.Code(gerr) == codes.NotFound {
				return ErrDesignNotFound
			}
			return gerr
		}
		var d Design
		if derr := snap.DataTo(&d); derr != nil {
			return derr
		}
		// DataTo cannot fill ID — it is firestore:"-" — and designV3Ref.designId
		// is written from it. Without this the post points at "" and the
		// content screen can never find the film it was made from.
		d.ID = snap.Ref.ID

		now := nowMs()
		fields := seedContentFromDesign(&d, req, now)
		if fields == nil {
			// This design already has a post. The second press of a
			// double-click lands here and answers with the FIRST one's id
			// rather than making a second post for one design.
			contentID, alreadyLinked = d.ContentID, true
			return nil
		}

		// Every read is done; the writes start here. Firestore requires that
		// order inside a transaction — a read after a write fails the whole
		// thing at commit.
		contentRef := contentsCollection(brandID).NewDoc()
		if cerr := tx.Create(contentRef, fields); cerr != nil {
			return cerr
		}
		if uerr := tx.Update(designRef, []firestore.Update{
			{Path: "contentId", Value: contentRef.ID},
			{Path: "updatedAt", Value: now},
		}); uerr != nil {
			return uerr
		}
		contentID = contentRef.ID
		return nil
	})
	if terr != nil {
		if errors.Is(terr, ErrDesignNotFound) {
			return "", false, terr
		}
		return "", false, fmt.Errorf("LinkDesignToNewContent: %w", terr)
	}
	return contentID, alreadyLinked, nil
}

// seedContentFromDesign builds the post's document, or returns NIL when there
// is nothing to create because the design already has one.
//
// ⚠️ Nil is the "already linked" answer, and it is the guard the whole
// transaction turns on — a double-click that creates a second post for one
// design is the failure this file exists to prevent. It is here, in the pure
// function, so the decision is testable without a Firestore.
//
// ── Why it must match the web's own create path, field for field ────────────
// A post made here and a post made from the calendar have to be the same kind
// of thing, or the content page behaves differently for one of them with
// nothing on screen to explain why. The reference is trendly-brands
// hooks/use-contents.ts (toIContent + the addDoc path); keep the two in step.
func seedContentFromDesign(d *Design, req NewContentFromDesign, now int64) map[string]any {
	if d == nil || d.ContentID != "" {
		return nil
	}

	format := contentFormatForDesign(d, req.ContentFormat)

	// What this design has produced, as the generic post takes it. Resolved
	// once because two fields are built from the same answer: `attachments`,
	// which publishes, and designV3Ref.renderUrl, which the content screen
	// reads to know there is a film at all. Two resolutions could disagree.
	exports := seedExportsFromDesign(d)

	// The design's name carries through AS-IS, "Untitled design" included.
	// Inventing a better one would mean a model call on a button that is
	// otherwise free and instant, and the user can rename the post in place.
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = strings.TrimSpace(d.Name)
	}
	if title == "" {
		// The same string CreateDesign stamps on a design nobody named, so a
		// design predating that default does not become a blank row in the
		// content list with nothing to click on.
		title = "Untitled design"
	}

	fields := map[string]any{
		"title":         title,
		"managerId":     req.ManagerID,
		"contentFormat": format,
		"platforms":     platformsForNewContent(format, req.Platforms),
		// The literal the rest of the repo writes (ai/calendar_tools.go,
		// ai/strategy_routes.go) and the value the apps treat a status-less
		// document as — see GetContentUsage.
		"status":     "draft",
		"isArchived": false,
		// Empty, not absent: the content page drafts these with AI and every
		// reader coalesces a missing one to "" anyway, so writing them keeps
		// the document the same shape as a post the web made.
		"caption":     "",
		"hashtags":    "",
		"description": "",
		"createdAt":   now,
		"updatedAt":   now,
		"designV3Ref": designV3RefForNewContent(d, exports, now),
	}

	// ⚠️ postingTimeStamp and destinations are absent from that map on
	// purpose — they are chosen when the post is scheduled. A post with no
	// date is not a post dated the epoch, and a Firestore range filter SKIPS a
	// document missing the field, which is what keeps an unscheduled draft out
	// of the calendar's range query rather than landing it in 1970.

	// The script, when one was read. Best-effort upstream, so a blank one is
	// no field at all rather than an empty string the editor has to clear.
	if script := strings.TrimSpace(req.Script); script != "" {
		fields["script"] = script
	}

	// The film — or the six slides — where there are any. THIS is the field
	// that publishes: the pipeline knows nothing about designs, so a post with
	// no attachment has nothing to schedule however finished its output is.
	//
	// ⚠️ Only written when there IS something, never as an empty array.
	// `attachments` is replaced whole by every writer that touches it (see
	// AttachExportsToContent), so an empty one reads as "take the media off
	// this post" — which no render has ever meant.
	if len(exports) > 0 {
		fields["attachments"] = attachmentDocs(exports)
	}
	return fields
}

// seedExportsFromDesign is a design's output as the GENERIC post takes it, in
// publish order.
//
// ── Why the master cut only ─────────────────────────────────────────────────
// ExportsForCut("") is the design's own index.html, laid out for nowhere in
// particular — which is what every design has and most only ever have, and
// what RouteExportsForCut calls generic. A per-platform cut's files belong on
// that platform's variation (AttachExportsToVariation), not on the post, and
// routing them is not this path's job.
//
// ── Why RenderURL is still a fallback and not dead ──────────────────────────
// Every design made before Exports existed has an empty list and a RenderURL,
// and that is the common case today. Dropping the fallback would make this
// endpoint produce an unpublishable post for almost every film in the
// collection.
//
// Returns NIL, never an empty slice, for a design that has produced nothing —
// the caller branches on that to leave `attachments` unwritten.
func seedExportsFromDesign(d *Design) []DesignExport {
	// ⚠️ NOT FROM A FAILED EXPORT. A short export now lands the slides it
	// managed and leaves the design `failed` WITH exports on it — a state
	// nothing used to draw. Seeding from that list puts three slides of a
	// six-slide carousel on a brand-new post, immediately schedulable, and
	// publishes half a carousel: the exact failure the complete hand-in
	// refuses an empty list to prevent. The user is told "the other 3 are
	// ready", presses "Create a post from this design", and ships it.
	//
	// A film is the same shape of wrong: a failed re-render leaves the
	// previous film's single export in place, so the post would carry a film
	// from a revision the design has moved off.
	if d.RenderStatus != DesignRenderFailed {
		// ⚠️ Sorted here even though ExportsForCut sorts too. A carousel
		// published in the wrong order is invisible until somebody looks at
		// the post, and making the guarantee local costs an insertion sort
		// over at most ten nearly-sorted entries.
		if master := d.ExportsForCut(""); len(master) > 0 {
			return exportsInPublishOrder(master)
		}
	}
	if d.RenderURL != "" {
		// The same single-film export attachRenderUpdates builds, so the one
		// film and the six slides go down the same road from here.
		return []DesignExport{{Type: DesignExportVideo, URL: d.RenderURL}}
	}
	return nil
}

// contentFormatForDesign decides what kind of post a design makes.
//
// ContentFormatForDesignKind (design_shape.go) gets it most of the way and
// cannot finish the job: a film is either a vertical short or a landscape
// video and only the CANVAS says which. The test is portrait, not exactly
// 9:16, because that is how content_format.go defines the two — "reel =
// portrait / short-form vertical video", "video = landscape / long-form 16:9"
// — and a 4:5 film is a vertical short by any reading.
func contentFormatForDesign(d *Design, override ContentFormat) ContentFormat {
	if override != "" && IsValidContentFormat(override) {
		return override
	}
	format := ContentFormatForDesignKind(d.Kind)
	if format == ContentFormatVideo && d.Format.Height > d.Format.Width {
		return ContentFormatReel
	}
	return format
}

// platformsForNewContent resolves where the post is planned for.
//
// The same two rules the web's toIContent applies, and the nil/empty
// distinction is the whole reason Platforms is a pointer — see the field.
// Always a non-nil slice: a nil one encodes as Firestore null, and a post
// whose platforms field is null is not a post with no platforms.
func platformsForNewContent(format ContentFormat, asked *[]string) []Platform {
	if asked == nil {
		out := PlatformsForFormat(format)
		if out == nil {
			return []Platform{}
		}
		return out
	}
	// Clamped to the platforms the format supports, exactly as the web clamps
	// it: a carousel cannot go to YouTube, and a post that claims it can is a
	// publish failure deferred to scheduling time.
	out := make([]Platform, 0, len(*asked))
	for _, p := range NormalizePlatforms(*asked) {
		if IsFormatPlatformCompatible(format, p) {
			out = append(out, p)
		}
	}
	return out
}

// designV3RefForNewContent is the pointer the content screen reads to know it
// has a film, and where that film came from.
//
// ⚠️ A NESTED MAP here, and ONLY here. design_content.go's header explains why
// every later write to this field must use dotted paths: previewUrl belongs to
// the mirror and renderUrl to the render worker, and a map value from either
// side erases the other's keys. That rule does not apply to this call — the
// document does not exist yet, so there is nothing to erase, and a create
// cannot be expressed as an update anyway. Everything AFTER this goes through
// MirrorDesignToContent or AttachRenderToContent, which are dotted.
//
// The zero rules are the mirror's: a 0 dimension or duration is "the project
// did not say", never a 0ms film on a 0-wide canvas, and the app lays out a
// timeline and a preview box from these numbers.
func designV3RefForNewContent(d *Design, exports []DesignExport, now int64) map[string]any {
	ref := map[string]any{
		"designId":  d.ID,
		"updatedAt": now,
	}
	if d.PreviewURL != "" {
		ref["previewUrl"] = d.PreviewURL
	}
	if d.DurationMs > 0 {
		ref["durationMs"] = d.DurationMs
	}
	// Both or neither: half a canvas is not an aspect ratio.
	if d.Format.Width > 0 && d.Format.Height > 0 {
		ref["width"] = d.Format.Width
		ref["height"] = d.Format.Height
	}
	// These two are the render worker's keys, and the create path is the one
	// moment it is right for anyone else to write them: without them a post
	// made from a film that rendered days ago would claim it had never
	// rendered. The attach call normally replaces renderedAt with its own
	// `now` straight afterwards — the value every other post carries — so what
	// is written here is the pair that survives if that best-effort stamp
	// fails, which is why it is the design's own timestamp and not a guess.
	//
	// primaryExportURL, not d.RenderURL: a carousel has no single film and its
	// RenderURL is empty, so reading that key would leave the content screen's
	// "this post has a film" test false next to six finished slides. It names
	// the first video, or the first slide — the same answer
	// attachExportsUpdates writes, so the two never disagree.
	if url := primaryExportURL(exports); url != "" {
		ref["renderUrl"] = url
		if d.RenderedAt > 0 {
			ref["renderedAt"] = d.RenderedAt
		}
	}
	return ref
}
