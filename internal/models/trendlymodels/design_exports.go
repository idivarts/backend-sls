package trendlymodels

// Writing a design's export list.
//
// ── Why every write here is a TRANSACTION ───────────────────────────────────
// Design.Exports is ONE array field on ONE document, and a carousel is six
// files landing within a second or two of each other. A Firestore array has no
// index addressing — there is no `exports[3]` path — so appending an entry
// means reading the array, changing it in memory and writing the whole thing
// back. Two of those overlapping is a lost update: slide 4 reads the array
// before slide 3's write lands, and publishes an array with slide 3 missing.
// The post then goes out with five slides and nothing anywhere says why.
//
// A transaction is what makes the read-modify-write safe: Firestore retries the
// whole function when the document changed underneath it, so six concurrent
// slide writes serialise instead of overwriting one another.
//
// ── Why the merge logic is a pure function ──────────────────────────────────
// mergeExport and friends take and return a slice and touch nothing else, so
// the rules that actually matter — a re-render REPLACES rather than appends, a
// retried slide keeps its place, another cut's entries are never touched — are
// tested without a Firestore. Every one of those failures is silent: the write
// succeeds, the document looks plausible, and the wrong file publishes.

import (
	"context"
	"fmt"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	firestoredb "github.com/idivarts/backend-sls/pkg/firebase/firestore"
)

// NormalizeExportType coerces an export's media type.
//
// Empty means video, which is what every export before this field existed was
// and what the single-film path still sends. The fallback is not politeness:
// ContentAttachment.Type is read by the publish pipeline, and an attachment
// with type "" matches neither the image nor the video branch — it publishes
// NOTHING and reports no error, which looks to the user like a post that
// silently refused to go out.
func NormalizeExportType(v string) string {
	if v == DesignExportImage {
		return DesignExportImage
	}
	return DesignExportVideo
}

// stampedExport fills in what the caller left to us.
//
// CreatedAt is how "this cut has been re-exported since its document last
// changed" is decided (see DesignCut.RenderedAt), so an entry without one is
// an entry that reads as older than everything else forever.
func stampedExport(e DesignExport, now int64) DesignExport {
	e.Type = NormalizeExportType(e.Type)
	if e.CreatedAt == 0 {
		e.CreatedAt = now
	}
	return e
}

// mergeExport appends e, or replaces the entry already at its (CutKey, Index).
//
// ⚠️ REPLACE, NOT APPEND, and the pair is the identity. A slide is re-exported
// whenever its scene is edited, and a second entry at index 3 would publish
// slide 3 twice and push the rest of the carousel along by one. The pair is
// also why a per-platform carousel needs no third structure: index 3 of the
// TikTok cut and index 3 of the master are different entries.
//
// Position is preserved on a replacement rather than moving the entry to the
// end. Document order is not publish order — ExportsForCut sorts on Index —
// but a list that reshuffles itself on every re-render is one nobody can read
// while debugging.
//
// Any FURTHER entry at the same pair is dropped. Duplicates should not exist,
// but a design written before these writes were transactional can carry them,
// and silently publishing the file twice is worse than quietly healing the
// list on the next write that touches it.
func mergeExport(existing []DesignExport, e DesignExport) []DesignExport {
	out := make([]DesignExport, 0, len(existing)+1)
	replaced := false
	for _, x := range existing {
		if x.CutKey == e.CutKey && x.Index == e.Index {
			if !replaced {
				out = append(out, e)
				replaced = true
			}
			continue
		}
		out = append(out, x)
	}
	if !replaced {
		out = append(out, e)
	}
	return out
}

// replaceExportsForCut swaps one cut's entries out wholesale.
//
// The other cuts' entries keep their order and their contents — this is the
// function a per-platform re-export calls, and a TikTok re-export that
// dropped the Instagram cut's files would unpublish a post that was already
// scheduled.
//
// ⚠️ CutKey is FORCED onto every incoming entry. A caller that names a cut and
// hands over exports tagged with a different one (or with none, which is the
// master) would write entries this cut can never find again: ExportsForCut
// filters on exactly this field, so the files would exist, cost tokens, and be
// invisible.
func replaceExportsForCut(existing []DesignExport, cutKey string, exports []DesignExport, now int64) []DesignExport {
	out := make([]DesignExport, 0, len(existing)+len(exports))
	for _, x := range existing {
		if x.CutKey != cutKey {
			out = append(out, x)
		}
	}
	for _, e := range exports {
		e.CutKey = cutKey
		out = append(out, stampedExport(e, now))
	}
	return out
}

// clearExportsForCut drops one cut's entries and leaves the rest alone.
func clearExportsForCut(existing []DesignExport, cutKey string) []DesignExport {
	out := make([]DesignExport, 0, len(existing))
	for _, x := range existing {
		if x.CutKey != cutKey {
			out = append(out, x)
		}
	}
	return out
}

// UpsertDesignExport records one file a design produced, replacing whatever
// was at its (cut, index) before.
//
// This is the one write a render completion makes, whichever shape of design
// it came from: a film calls it once with index 0, a six-slide carousel calls
// it six times, a per-platform cut calls it with its key.
func UpsertDesignExport(ctx context.Context, brandID, designID string, e DesignExport) error {
	if brandID == "" || designID == "" {
		return fmt.Errorf("UpsertDesignExport: empty brandID or designID")
	}
	if e.URL == "" {
		// An export is a FILE. An entry with no URL becomes an attachment with
		// no URL, which publishes nothing and says nothing about why.
		return fmt.Errorf("UpsertDesignExport: an export needs a URL")
	}
	if e.Index < 0 {
		return fmt.Errorf("UpsertDesignExport: negative index %d", e.Index)
	}
	return mutateDesignExports(ctx, brandID, designID, "UpsertDesignExport",
		func(existing []DesignExport, now int64) []DesignExport {
			return mergeExport(existing, stampedExport(e, now))
		})
}

// ReplaceDesignExportsForCut makes `exports` the complete list for one cut.
//
// For a re-export of a whole carousel, where the new run may produce FEWER
// slides than the old one: upserting each entry would leave slide 6 of the
// previous run behind, and the post would publish a slide the design no longer
// has.
func ReplaceDesignExportsForCut(ctx context.Context, brandID, designID, cutKey string, exports []DesignExport) error {
	if brandID == "" || designID == "" {
		return fmt.Errorf("ReplaceDesignExportsForCut: empty brandID or designID")
	}
	for i, e := range exports {
		if e.URL == "" {
			return fmt.Errorf("ReplaceDesignExportsForCut: export %d has no URL", i)
		}
	}
	return mutateDesignExports(ctx, brandID, designID, "ReplaceDesignExportsForCut",
		func(existing []DesignExport, now int64) []DesignExport {
			return replaceExportsForCut(existing, cutKey, exports, now)
		})
}

// ClearDesignExportsForCut forgets one cut's files.
//
// What a deleted cut calls. It does NOT touch the post: the files a cut
// produced may already be attached to a variation, and deciding whether to
// take a scheduled post's media away is the caller's call, not a side effect
// of tidying a list.
func ClearDesignExportsForCut(ctx context.Context, brandID, designID, cutKey string) error {
	if brandID == "" || designID == "" {
		return fmt.Errorf("ClearDesignExportsForCut: empty brandID or designID")
	}
	return mutateDesignExports(ctx, brandID, designID, "ClearDesignExportsForCut",
		func(existing []DesignExport, _ int64) []DesignExport {
			return clearExportsForCut(existing, cutKey)
		})
}

// mutateDesignExports is the transaction all three share.
//
// ⚠️ "exports" is written WHOLE and every other path stays dotted — the rule
// design_content.go opens with, for the same reason. The whole array is the
// smallest thing Firestore lets us address here; `updatedAt` is not, and a map
// value for it would replace fields this write knows nothing about.
func mutateDesignExports(
	ctx context.Context,
	brandID, designID, caller string,
	fn func(existing []DesignExport, now int64) []DesignExport,
) error {
	ref := designDoc(brandID, designID)
	err := firestoredb.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		snap, err := tx.Get(ref)
		if err != nil {
			if status.Code(err) == codes.NotFound {
				// Not silently ignored, unlike ClaimDesignRefund's missing
				// design: there the answer is "nothing is owed", here the
				// caller is holding a rendered file with nowhere to put it,
				// and dropping it would lose a render the user paid for.
				return fmt.Errorf("no such design %s/%s", brandID, designID)
			}
			return err
		}
		var d Design
		if err := snap.DataTo(&d); err != nil {
			return err
		}
		now := nowMs()
		next := fn(d.Exports, now)

		var value any = next
		if len(next) == 0 {
			// An absent field, not an empty array — the two mean the same
			// thing to every reader (ExportsForCut returns nil for both) and
			// absent is what every design predating this field carries.
			value = firestore.Delete
		}
		return tx.Update(ref, []firestore.Update{
			{Path: "exports", Value: value},
			{Path: "updatedAt", Value: now},
		})
	})
	if err != nil {
		return fmt.Errorf("%s: %w", caller, err)
	}
	return nil
}
