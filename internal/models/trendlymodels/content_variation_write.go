package trendlymodels

// Writing a per-platform variation from the backend.
//
// A separate file from content_variation.go, which is read-only and owns the
// struct, the collection helper and EffectiveForPlatform. The variations
// collection grew write paths from two directions at once (per-platform design
// cuts, and the app's own override editor) and splitting them keeps the merge
// of the two from being a merge of one 300-line file.

import (
	"context"
	"fmt"
	"sort"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	firestoredb "github.com/idivarts/backend-sls/pkg/firebase/firestore"
)

// The names EffectiveForPlatform tests OverriddenFields against. Strings in
// two places is how a variation silently stops overriding anything: the write
// says "attachment", the read looks for "attachments", and the only symptom is
// a platform publishing the generic post's media.
const (
	VariationFieldCaption     = "caption"
	VariationFieldHashtags    = "hashtags"
	VariationFieldAttachments = "attachments"
)

// AttachExportsToVariation puts one cut's output on one platform's variation.
//
// ⚠️ THE FLAG IS THE WHOLE POINT. EffectiveForPlatform takes `attachments`
// from a variation ONLY when "attachments" is in OverriddenFields — so writing
// the field without the flag is a silent no-op: the document holds the TikTok
// cut's film, the publish reads the generic post's, and nothing anywhere says
// the cut was ignored. That is the failure this function exists to make
// impossible, and TestVariationFieldNamesMatchTheReader pins it.
//
// ⚠️ OverriddenFields is MERGED, never replaced. A user who overrode the
// caption for LinkedIn by hand and then renders a LinkedIn cut must keep their
// caption: replacing the list would drop "caption" and the post would go out
// with the generic copy, which reads as the app having thrown their edit away.
//
// The variation document is CREATED when there is none. A design cut is
// usually the first thing that ever needs one — nobody hand-overrides a
// platform before there is anything platform-specific to put on it.
func AttachExportsToVariation(
	ctx context.Context,
	brandID, contentID, platform string,
	exports []DesignExport,
) error {
	if brandID == "" || contentID == "" || platform == "" {
		return fmt.Errorf("AttachExportsToVariation: brandID, contentID and platform are required")
	}
	if err := validateExportsToAttach("AttachExportsToVariation", exports); err != nil {
		return err
	}
	docs := attachmentDocs(exportsInPublishOrder(exports))

	ref := variationsCollection(brandID, contentID).Doc(platform)
	err := firestoredb.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		// Read-modify-write on an array again, and a transaction for the same
		// reason as the exports list: the app writes this very document from
		// the override editor, and Firestore retries the whole function when
		// the document changed under the read — so a hand edit landing
		// mid-render costs a retry instead of costing the user their caption.
		snap, err := tx.Get(ref)
		if err != nil && status.Code(err) != codes.NotFound {
			return err
		}
		now := nowMs()

		if err != nil || !snap.Exists() {
			return tx.Set(ref, map[string]any{
				"platform":         platform,
				"attachments":      docs,
				"overriddenFields": []string{VariationFieldAttachments},
				"createdAt":        now,
				"updatedAt":        now,
			})
		}

		var v ContentVariation
		if derr := snap.DataTo(&v); derr != nil {
			return derr
		}
		// Dotted paths, so platformOptions and a hand-written caption on this
		// document are left exactly as they are.
		return tx.Update(ref, []firestore.Update{
			{Path: "attachments", Value: docs},
			{Path: "overriddenFields", Value: withVariationOverride(v.OverriddenFields, VariationFieldAttachments)},
			{Path: "updatedAt", Value: now},
		})
	})
	if err != nil {
		return fmt.Errorf("AttachExportsToVariation: %w", err)
	}
	return nil
}

// withVariationOverride adds a field name to an override list, once.
//
// Pure so the merge rule is tested without a Firestore. Order is preserved and
// the input is not mutated — the caller is holding a decoded document it may
// still read.
func withVariationOverride(existing []string, field string) []string {
	for _, f := range existing {
		if f == field {
			return existing
		}
	}
	out := make([]string, 0, len(existing)+1)
	out = append(out, existing...)
	return append(out, field)
}

// ─── Field-level upsert (the AI variation writer's path) ─────────────────────

// UpsertContentVariation writes SOME of one platform's variation fields,
// creating the document when there is none.
//
// Separate from AttachExportsToVariation above, which writes one known field
// from a render. This one is handed whatever a caller decided to write —
// currently the write_variations AI tool, which fills a whole content's
// platforms in one turn — and its contract is the one that makes a variation an
// OVERRIDE instead of a snapshot:
//
//   - Only the fields in `fields` are written. A field left out keeps
//     inheriting from the generic content, which is the entire reason a model
//     may write a LinkedIn caption without also freezing LinkedIn's hashtags at
//     today's generic ones.
//   - Only the names in `overridden` are flagged. Writing `caption` without
//     flagging it is a silent no-op at publish time (see EffectiveForPlatform),
//     so callers pass the names of exactly the shared fields they wrote.
//   - `overridden` is MERGED into whatever the document already lists, never
//     replaced — a caption the user overrode by hand must survive a later write
//     that only touches hashtags.
//   - A nested `platformOptions` map is merged KEY BY KEY, not replaced: the
//     tool writing a youtubeTitle must not wipe the youtubePrivacy the user
//     chose in the editor.
//
// `fields` is the nested document shape (`{"caption": …, "platformOptions":
// {"youtubeTitle": …}}`), not dotted paths — the flattening that keeps
// platformOptions merging lives here rather than in every caller, because a
// caller that gets it wrong replaces the user's whole options bag and nothing
// reports it.
func UpsertContentVariation(
	ctx context.Context,
	brandID, contentID, platform string,
	fields map[string]any,
	overridden []string,
) error {
	if brandID == "" || contentID == "" || platform == "" {
		return fmt.Errorf("UpsertContentVariation: brandID, contentID and platform are required")
	}
	if len(fields) == 0 && len(overridden) == 0 {
		// Refused rather than written as a no-op: a write with nothing in it
		// would still bump updatedAt, which is what the app sorts and renders
		// "edited just now" from.
		return fmt.Errorf("UpsertContentVariation: nothing to write for %s", platform)
	}

	ref := variationsCollection(brandID, contentID).Doc(platform)
	err := firestoredb.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		// Read-modify-write on overriddenFields, so a transaction for the same
		// reason AttachExportsToVariation uses one: the override editor writes
		// this document too, and Firestore retrying on a concurrent change
		// costs a retry instead of costing the user their hand-written caption.
		snap, err := tx.Get(ref)
		if err != nil && status.Code(err) != codes.NotFound {
			return err
		}
		now := nowMs()

		if err != nil || !snap.Exists() {
			doc := map[string]any{
				"platform":  platform,
				"createdAt": now,
				"updatedAt": now,
			}
			for k, v := range fields {
				doc[k] = v
			}
			// Nested here, NOT dotted: Set treats a key containing a dot as a
			// field name with a dot in it, so a dotted key would create a
			// field called "platformOptions.youtubeTitle" that nothing reads.
			doc["overriddenFields"] = withVariationOverrides(nil, overridden)
			return tx.Set(ref, doc)
		}

		var v ContentVariation
		if derr := snap.DataTo(&v); derr != nil {
			return derr
		}
		updates := variationUpdatePaths(fields)
		if len(overridden) > 0 {
			updates = append(updates, firestore.Update{
				Path:  "overriddenFields",
				Value: withVariationOverrides(v.OverriddenFields, overridden),
			})
		}
		updates = append(updates, firestore.Update{Path: "updatedAt", Value: now})
		return tx.Update(ref, updates)
	})
	if err != nil {
		return fmt.Errorf("UpsertContentVariation: %w", err)
	}
	return nil
}

// withVariationOverrides adds several field names to an override list, once
// each. Folds withVariationOverride so there is one definition of "already
// listed" rather than two that can disagree.
func withVariationOverrides(existing []string, fields []string) []string {
	out := existing
	for _, f := range fields {
		if f == "" {
			continue
		}
		out = withVariationOverride(out, f)
	}
	if out == nil {
		return []string{}
	}
	return out
}

// variationUpdatePaths turns the nested document shape into Firestore update
// paths, flattening one level so a map value merges key by key.
//
// This is the function that keeps platformOptions a MERGE. An update whose Path
// is "platformOptions" replaces the entire bag — so writing a youtubeTitle
// would silently drop the privacy setting and the playlist the user picked in
// the editor. Dotted paths touch only the keys given.
//
// Pure, and sorted, so the rule is tested without a Firestore and two runs of
// the same write produce the same update list.
func variationUpdatePaths(fields map[string]any) []firestore.Update {
	var updates []firestore.Update
	for _, k := range sortedKeys(fields) {
		v := fields[k]
		// Only a map of a flat bag is flattened. ContentPlatformOptions is flat
		// by design (prefix-namespaced keys, no nesting), so one level is the
		// whole of it; anything else is written whole, which is right for
		// attachments and for a caption string.
		nested, ok := v.(map[string]any)
		if !ok || len(nested) == 0 {
			updates = append(updates, firestore.Update{Path: k, Value: v})
			continue
		}
		for _, nk := range sortedKeys(nested) {
			updates = append(updates, firestore.Update{Path: k + "." + nk, Value: nested[nk]})
		}
	}
	return updates
}

func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
