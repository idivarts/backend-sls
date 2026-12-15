package trendlymodels

// Revisions of a design's project — the way back.
//
// ── Why a design needs this before it can be edited ───────────────────────
// Everything that writes a design's project used to OVERWRITE it: one
// prefix, one copy, and the previous film gone the moment the next one
// landed. That was survivable while the only writer was "author the whole
// film from a brief", because the input was the brief and you could run it
// again. It stops being survivable the moment an AI edit can rewrite one
// element of a film you liked: an edit with no way back is worse than no
// edit at all.
//
// So every write becomes a revision. The files go to
// design-projects/{brand}/{design}/revisions/{n}/, and the design document
// holds a short list of what was written when, by what, and where it is.
//
// ── The pointer is projectPrefix, and it already existed ──────────────────
// The renderer, the preview and the player all read the project from the
// design's projectPrefix. Nothing computes that path for itself. So making
// them read a revision needs no change in any of them: the pointer moves,
// and they follow it. Restore is the same write in the other direction.
//
// ── Why the list lives on the design document ─────────────────────────────
// Not a subcollection. The app already subscribes to the design document to
// draw the studio, so a list of revisions on it arrives with everything
// else and needs no second query, no index, and no extra read per open. It
// is bounded (see MaxDesignRevisions) precisely so that stays true.

import (
	"context"
	"fmt"
	"reflect"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	firestoredb "github.com/idivarts/backend-sls/pkg/firebase/firestore"
)

// MaxDesignRevisions is how many revisions of one design are kept.
//
// A project is a few hundred kilobytes, so fifty of them is a design that
// costs more to keep than it did to make — and nobody restores the
// forty-first version of anything. Ten covers a working session with room
// to change your mind, and keeps the design document small enough that
// carrying the list on it stays the cheap option.
const MaxDesignRevisions = 10

// How a revision came to exist. Shown to the user, so these are the words
// the app prints, not internal names.
const (
	DesignRevisionAuthored  = "authoring"
	DesignRevisionAIEdit    = "ai-edit"
	DesignRevisionInspector = "inspector"
	DesignRevisionRestored  = "restore"
)

// DesignRevision is one saved state of a design's project.
type DesignRevision struct {
	// N is the revision number, counting from 1 and never reused.
	N int `json:"n" firestore:"n"`

	// Prefix is where this revision's files are. The design's
	// projectPrefix is a copy of exactly one of these.
	Prefix string `json:"prefix" firestore:"prefix"`

	// PreviewURL is the player page written beside those files. Kept per
	// revision because the player plays the project next to it: restoring
	// has to move this too, or the app plays the newest film while the
	// renderer renders the restored one.
	PreviewURL string `json:"previewUrl,omitempty" firestore:"previewUrl,omitempty"`

	// At is when it was written, epoch milliseconds.
	At int64 `json:"at" firestore:"at"`

	// By is what wrote it: one of the DesignRevision* constants.
	By string `json:"by" firestore:"by"`

	// Note is one line about what changed, for the list in the app.
	Note string `json:"note,omitempty" firestore:"note,omitempty"`

	// DurationMs and Scenes are the shape of the film at this revision, so
	// a restore can put the timeline back without re-parsing the project.
	DurationMs int           `json:"durationMs,omitempty" firestore:"durationMs,omitempty"`
	Scenes     []DesignScene `json:"scenes,omitempty" firestore:"scenes,omitempty"`
	Clips      []DesignClip  `json:"clips,omitempty" firestore:"clips,omitempty"`
}

// clipsOrFromScenes is the restored film's timeline.
//
// The clips where the revision has them. Where it does not — every revision
// written before the timeline knew about rows — the scenes, each as a clip
// on row 0, which is where a scene belongs. That is less than the film
// really contains and more than nothing, and crucially it is all about THIS
// film rather than the one that happened to be loaded before the restore.
func clipsOrFromScenes(clips []DesignClip, scenes []DesignScene) []DesignClip {
	if clips != nil {
		return clips
	}
	out := make([]DesignClip, 0, len(scenes))
	for _, s := range scenes {
		out = append(out, DesignClip{
			ElementID:  s.ID,
			Kind:       "scene",
			TrackIndex: 0,
			StartMs:    s.StartMs,
			DurationMs: s.DurationMs,
			Label:      s.ID,
		})
	}
	return out
}

// AllocateDesignRevision reserves the next revision number for a design.
//
// In a transaction, and against a counter rather than the length of the
// list, for two reasons. The list is pruned, so its length is not the
// number of revisions there have ever been — reusing a number would point
// two entries at one directory and make a restore ambiguous. And two
// writers racing (an AI edit while an authoring run finishes) must not get
// the same number: whoever commits second would otherwise overwrite the
// other's files at the very moment this whole mechanism exists to prevent.
//
// A number allocated and then not used is simply skipped. Gaps are cheaper
// than collisions.
func AllocateDesignRevision(ctx context.Context, brandID, designID string) (int, error) {
	if brandID == "" || designID == "" {
		return 0, fmt.Errorf("AllocateDesignRevision: empty brandID or designID")
	}
	ref := designDoc(brandID, designID)
	var next int
	err := firestoredb.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		snap, err := tx.Get(ref)
		if err != nil {
			return err
		}
		counter := 0
		if v, err := snap.DataAt("revisionCounter"); err == nil {
			if n, ok := toInt(v); ok {
				counter = n
			}
		}
		// A design written before revisions existed has no counter and no
		// list: its current files sit at the legacy root prefix, and the
		// first revision it gets is 1.
		next = counter + 1
		return tx.Update(ref, []firestore.Update{{Path: "revisionCounter", Value: next}})
	})
	if err != nil {
		return 0, err
	}
	return next, nil
}

// CommitDesignRevision records a revision and makes it the current one.
//
// One transaction, because the entry and the pointer have to move together:
// a pointer at a revision the list does not mention cannot be restored
// from, and a list entry nothing points at is a revision the user is told
// they have and cannot get back to.
//
// Returns the prefixes of any revisions pruned by the retention cap, for
// the caller to delete. They are returned rather than deleted here so that
// a model stays a model — and so that a failure to delete bytes can never
// fail the write that matters.
func CommitDesignRevision(
	ctx context.Context,
	brandID, designID string,
	rev DesignRevision,
) ([]string, error) {
	if brandID == "" || designID == "" {
		return nil, fmt.Errorf("CommitDesignRevision: empty brandID or designID")
	}
	if rev.N <= 0 || rev.Prefix == "" {
		return nil, fmt.Errorf("CommitDesignRevision: a revision needs a number and a prefix")
	}
	if rev.At == 0 {
		rev.At = nowMs()
	}
	ref := designDoc(brandID, designID)
	var pruned []string
	var link designContentLink
	err := firestoredb.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		pruned = nil
		snap, err := tx.Get(ref)
		if err != nil {
			return err
		}
		link = readDesignContentLink(snap)
		list := readDesignRevisions(snap)

		// Replace rather than append if this number is already listed. It
		// should not happen — numbers come from the counter — but a retry
		// that got as far as committing must not leave two entries that
		// disagree about where revision 7 is.
		replaced := false
		for i := range list {
			if list[i].N == rev.N {
				list[i] = rev
				replaced = true
				break
			}
		}
		if !replaced {
			list = append(list, rev)
		}

		list, pruned = pruneDesignRevisions(list, rev.Prefix)

		updates := []firestore.Update{
			{Path: "revisions", Value: list},
			{Path: "projectPrefix", Value: rev.Prefix},
		}
		if rev.DurationMs > 0 {
			updates = append(updates, firestore.Update{Path: "durationMs", Value: rev.DurationMs})
		}
		if rev.Scenes != nil {
			updates = append(updates, firestore.Update{Path: "scenes", Value: rev.Scenes})
		}
		if rev.Clips != nil {
			updates = append(updates, firestore.Update{Path: "clips", Value: rev.Clips})
		}
		// An empty previewUrl CLEARS the old one, on the same reasoning as
		// SetDesignProject: a revision whose player could not be
		// written must not leave the app playing the previous film.
		if rev.PreviewURL != "" {
			updates = append(updates, firestore.Update{Path: "previewUrl", Value: rev.PreviewURL})
		} else {
			updates = append(updates, firestore.Update{Path: "previewUrl", Value: firestore.Delete})
		}
		// ── A new revision makes the rendered film stale ─────────────────
		// The MP4 was made from the revision that was current a moment
		// ago. Left marked done, the app offers it for download and
		// refuses to render again ("already done and unchanged"), so a
		// user who changes a headline and presses Render gets the film
		// from before their edit and nothing says why. Restore already
		// cleared this; every other write has exactly the same problem.
		updates = append(updates,
			firestore.Update{Path: "renderStatus", Value: firestore.Delete},
			firestore.Update{Path: "renderUrl", Value: firestore.Delete},
		)
		return tx.Update(ref, updates)
	})
	if err != nil {
		return nil, err
	}
	mirrorToLinkedContent(ctx, brandID, designID, link, rev.PreviewURL, rev.DurationMs)
	return pruned, nil
}

// RestoreDesignRevision points a design back at a revision it already has.
//
// It writes no files: the revision's bytes are still where they were, which
// is the whole point of keeping them. It moves the pointer, the player URL
// and the timeline together, and it appends a new entry recording that a
// restore happened — so restoring is itself undoable, and the list reads as
// a history rather than quietly rewriting itself.
//
// Returns the restored revision so the caller can answer with it.
func RestoreDesignRevision(ctx context.Context, brandID, designID string, n int) (*DesignRevision, []string, error) {
	if brandID == "" || designID == "" {
		return nil, nil, fmt.Errorf("RestoreDesignRevision: empty brandID or designID")
	}
	if n <= 0 {
		return nil, nil, fmt.Errorf("RestoreDesignRevision: %d is not a revision number", n)
	}
	ref := designDoc(brandID, designID)
	var restored DesignRevision
	var pruned []string
	var link designContentLink
	err := firestoredb.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		pruned = nil
		snap, err := tx.Get(ref)
		if err != nil {
			return err
		}
		link = readDesignContentLink(snap)
		list := readDesignRevisions(snap)
		var found *DesignRevision
		for i := range list {
			if list[i].N == n {
				found = &list[i]
				break
			}
		}
		if found == nil {
			return fmt.Errorf("this design has no revision %d", n)
		}
		restored = *found

		counter := len(list)
		if v, err := snap.DataAt("revisionCounter"); err == nil {
			if c, ok := toInt(v); ok && c > counter {
				counter = c
			}
		}
		entry := DesignRevision{
			N:          counter + 1,
			Prefix:     found.Prefix,
			PreviewURL: found.PreviewURL,
			At:         nowMs(),
			By:         DesignRevisionRestored,
			Note:       fmt.Sprintf("Restored revision %d", n),
			DurationMs: found.DurationMs,
			Scenes:     found.Scenes,
			// ── A revision from before clips existed ──────────────────
			// Every revision written before the timeline knew about rows
			// carries scenes and no clips. Restoring one used to leave
			// the `clips` field alone, which means the timeline keeps
			// drawing the music, voiceovers and photographs of whichever
			// film was loaded a moment ago — rows belonging to a
			// different design. The film's spine is the part we can still
			// recover, so the timeline shows the scenes and admits it
			// knows nothing about the rest, rather than lying.
			Clips: clipsOrFromScenes(found.Clips, found.Scenes),
		}
		list = append(list, entry)
		list, pruned = pruneDesignRevisions(list, entry.Prefix)

		updates := []firestore.Update{
			{Path: "revisions", Value: list},
			{Path: "revisionCounter", Value: entry.N},
			{Path: "projectPrefix", Value: entry.Prefix},
		}
		if entry.DurationMs > 0 {
			updates = append(updates, firestore.Update{Path: "durationMs", Value: entry.DurationMs})
		}
		if entry.Scenes != nil {
			updates = append(updates, firestore.Update{Path: "scenes", Value: entry.Scenes})
		}
		// Always written, never conditionally: the whole failure this
		// guards against is a `clips` field left over from another film,
		// and an empty list is the honest answer when the restored
		// revision has nothing to say about its rows.
		updates = append(updates, firestore.Update{Path: "clips", Value: entry.Clips})
		if entry.PreviewURL != "" {
			updates = append(updates, firestore.Update{Path: "previewUrl", Value: entry.PreviewURL})
		}
		// A restore invalidates the rendered film: it was made from the
		// revision that was current a moment ago. Clearing the status is
		// what puts the Render button back rather than offering a download
		// of the wrong film.
		updates = append(updates,
			firestore.Update{Path: "renderStatus", Value: firestore.Delete},
			firestore.Update{Path: "renderUrl", Value: firestore.Delete},
		)
		return tx.Update(ref, updates)
	})
	if err != nil {
		return nil, nil, err
	}
	mirrorToLinkedContent(ctx, brandID, designID, link, restored.PreviewURL, restored.DurationMs)
	return &restored, pruned, nil
}

// readDesignRevisions pulls the list off a snapshot, tolerating a design
// that has none.
func readDesignRevisions(snap *firestore.DocumentSnapshot) []DesignRevision {
	var holder struct {
		Revisions []DesignRevision `firestore:"revisions"`
	}
	if err := snap.DataTo(&holder); err != nil || holder.Revisions == nil {
		return nil
	}
	return holder.Revisions
}

// pruneDesignRevisions trims the list to the retention cap and says which
// revisions' files can go.
//
// `keepPrefix` is the prefix the design now points at, and it is never
// reported as prunable. Two cases need that, and both are real: a design
// restored to an old revision would otherwise have the files it is CURRENTLY
// playing deleted by the next edit, and a restore puts a second entry on the
// same prefix, so dropping the older of the two must not take the bytes they
// share.
//
// Returns the list to store and the prefixes to delete, in that order.
func pruneDesignRevisions(list []DesignRevision, keepPrefix string) ([]DesignRevision, []string) {
	sortDesignRevisions(list)
	var pruned []string
	for len(list) > MaxDesignRevisions {
		gone := list[0]
		list = list[1:]
		if gone.Prefix == "" || gone.Prefix == keepPrefix {
			continue
		}
		// Still referenced by an entry we are keeping — a restore makes
		// exactly this shape — so the files stay.
		if prefixInRevisions(list, gone.Prefix) {
			continue
		}
		pruned = append(pruned, gone.Prefix)
	}
	return list, pruned
}

func prefixInRevisions(list []DesignRevision, prefix string) bool {
	for _, r := range list {
		if r.Prefix == prefix {
			return true
		}
	}
	return false
}

// sortDesignRevisions puts the list in revision order, oldest first.
//
// An insertion sort because the list is at most MaxDesignRevisions long and
// is already sorted every time but the one where an entry was replaced.
func sortDesignRevisions(list []DesignRevision) {
	for i := 1; i < len(list); i++ {
		for j := i; j > 0 && list[j-1].N > list[j].N; j-- {
			list[j-1], list[j] = list[j], list[j-1]
		}
	}
}

// toInt reads a Firestore number, which arrives as int64 from the wire and
// as int from a local write in a test.
func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case int64:
		return int(n), true
	case int:
		return n, true
	case float64:
		return int(n), true
	}
	return 0, false
}

// RefreshDesignTimeline rewrites a design's stored timeline from a project
// that has been re-read, and reports whether anything changed.
//
// ── Why the timeline needs rewriting at all ──────────────────────────────
// The clips are derived when a project is WRITTEN, and at that moment the
// film only declares its media: `<audio id="score" data-media="bgm">` with
// no src. hfproject reads that as a clip that is pending, which it is. The
// preparation then fetches the real file, writes the src into index.html in
// the bucket, and uploads the document again — and nothing re-derived the
// clips, so a film whose soundtrack is sitting right there beside it kept a
// timeline saying `pending: true` and carrying no src, for ever. Verified on
// dev on two separate films.
//
// It is written straight to the document rather than through UpdateDesign,
// for the reason SetDesignPreviewProgress gives: updatedAt is the key
// ListDesigns sorts on, and reconciling a timeline is not an edit the user
// made. A design must not climb back to the top of the list because its
// music arrived.
//
// ── The prefix is a guard, not a parameter ──────────────────────────────
// `prefix` is the project these clips were read from, and the write is
// skipped unless the design still points at it. A refresh is asynchronous,
// so an authoring retry or an edit can land a NEW revision while one is in
// flight — and writing then would replace a current timeline with one
// derived from a film that is no longer the film.
//
// The revision entry is updated with it. The list carries its own snapshot
// of the clips, which is what a restore reads back (see clipsOrFromScenes);
// leaving it stale would mean going back to this revision resurrects exactly
// the staleness this function exists to remove.
func RefreshDesignTimeline(
	ctx context.Context,
	brandID, designID, prefix string,
	scenes []DesignScene,
	clips []DesignClip,
) (bool, error) {
	if brandID == "" || designID == "" {
		return false, fmt.Errorf("RefreshDesignTimeline: empty brandID or designID")
	}
	if prefix == "" {
		return false, fmt.Errorf("RefreshDesignTimeline: a refresh needs the prefix it read")
	}

	ref := designDoc(brandID, designID)
	changed := false
	err := firestoredb.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		changed = false
		snap, err := tx.Get(ref)
		if err != nil {
			if status.Code(err) == codes.NotFound {
				// Deleted between the read that queued this and now. An
				// ordinary outcome for an asynchronous refresh, and not
				// worth a Sentry event — the caller treats a missing
				// design as nothing to do.
				return nil
			}
			return err
		}
		var d Design
		if err := snap.DataTo(&d); err != nil {
			return err
		}
		if d.ProjectPrefix != prefix {
			// The film moved on. Not an error: the newer write derived its
			// own timeline, and it will get its own refresh.
			return nil
		}
		if sameTimeline(d.Scenes, d.Clips, scenes, clips) {
			// The overwhelmingly common case — a film with no declared
			// media is already correct the moment it is written. Writing
			// anyway would wake every live subscriber for no change.
			return nil
		}

		updates := []firestore.Update{
			{Path: "scenes", Value: scenes},
			{Path: "clips", Value: clips},
		}
		list := readDesignRevisions(snap)
		for i := range list {
			if list[i].Prefix != prefix {
				continue
			}
			list[i].Scenes = scenes
			list[i].Clips = clips
		}
		if list != nil {
			updates = append(updates, firestore.Update{Path: "revisions", Value: list})
		}
		changed = true
		return tx.Update(ref, updates)
	})
	if err != nil {
		return false, fmt.Errorf("RefreshDesignTimeline: %w", err)
	}
	return changed, nil
}

// sameTimeline reports whether a re-read project says exactly what the
// document already says.
//
// reflect.DeepEqual rather than a field-by-field comparison, deliberately.
// A hand-written comparator over DesignClip is the same construction that
// caused the bug above it: six fields were added to the struct and the loop
// that copied them was not updated, so they were silently dropped. A
// comparator with the same shape would silently report "unchanged" for a
// film whose fades had changed, which is a worse failure than an occasional
// redundant write — and it would do so for whichever field someone adds
// next. DeepEqual cannot drift.
func sameTimeline(haveScenes []DesignScene, haveClips []DesignClip,
	wantScenes []DesignScene, wantClips []DesignClip) bool {
	// len-0 and nil mean the same thing to the app and arrive differently
	// from Firestore (an absent field reads as nil), so they compare equal.
	if len(haveScenes) == 0 && len(wantScenes) == 0 &&
		len(haveClips) == 0 && len(wantClips) == 0 {
		return true
	}
	return reflect.DeepEqual(haveScenes, wantScenes) && reflect.DeepEqual(haveClips, wantClips)
}
