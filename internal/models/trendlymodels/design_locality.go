package trendlymodels

// Checking a design out to a computer, and back in again.
//
// A design's project is a directory of files. The web edits it one document
// at a time through the backend; Trendly Studio edits it as files, on the
// user's own disk, with an agent that can rewrite the lot in a single turn.
// Both at once has no sensible answer — whichever side pushed last would
// silently erase the other — so the document carries a flag saying which
// side owns it, and taking it is a transaction.

import (
	"context"
	"fmt"

	"cloud.google.com/go/firestore"
	firestoredb "github.com/idivarts/backend-sls/pkg/firebase/firestore"
)

// ErrCheckedOutElsewhere is returned when the design is already on someone's
// computer. The caller turns it into a 409 with CheckedOutLabel as the
// sentence.
type ErrCheckedOutElsewhere struct {
	By     string
	Name   string
	Device string
	At     int64
}

func (e *ErrCheckedOutElsewhere) Error() string {
	return fmt.Sprintf("design is checked out by %q since %d", e.By, e.At)
}

// ErrDesignBusy is returned when a job that rewrites the project is still
// running. The caller turns it into a 409 the desktop can retry.
type ErrDesignBusy struct{ What string }

func (e *ErrDesignBusy) Error() string { return "design is " + e.What }

// CheckOutDesign takes the design onto a computer, or fails saying who has
// it.
//
// One transaction and not a read-then-write, because the race is real: two
// machines opening the same design within a second of each other both read
// "web", both write "desktop", and the second one's push silently replaces
// the first one's film. A transaction makes the loser lose loudly.
//
// Taking it twice from the SAME manager and device succeeds and only moves
// the clock. A desktop that crashed and reopened must be able to carry on —
// refusing it would strand the user behind a lock they cannot see and would
// teach them to use the force path, which is the one that can lose work.
func CheckOutDesign(ctx context.Context, brandID, designID, by, name, device string) error {
	if brandID == "" || designID == "" || by == "" {
		return fmt.Errorf("CheckOutDesign: empty brandID, designID or manager")
	}
	ref := designDoc(brandID, designID)
	return firestoredb.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		snap, err := tx.Get(ref)
		if err != nil {
			return err
		}
		var d Design
		if err := snap.DataTo(&d); err != nil {
			return err
		}
		// A job that is still going will rewrite the project under the
		// desktop. See BusyWith.
		if busy := d.BusyWith(); busy != "" {
			return &ErrDesignBusy{What: busy}
		}
		if d.EditsLocked() && !(d.CheckedOutBy == by && d.CheckedOutDevice == device) {
			return &ErrCheckedOutElsewhere{
				By: d.CheckedOutBy, Name: d.CheckedOutName, Device: d.CheckedOutDevice, At: d.CheckedOutAt,
			}
		}
		return tx.Update(ref, []firestore.Update{
			{Path: "locality", Value: DesignLocalityDesktop},
			{Path: "checkedOutBy", Value: by},
			{Path: "checkedOutName", Value: name},
			{Path: "checkedOutDevice", Value: device},
			{Path: "checkedOutAt", Value: nowMs()},
			{Path: "updatedAt", Value: nowMs()},
		})
	})
}

// CheckInDesign hands the design back to the web.
//
// `force` is the way out of a lock nobody can release: the laptop that holds
// it is shut, lost or reinstalled. It is a deliberate act by a brand member,
// not a timeout, because a timed unlock would hand the web a design whose
// newest version is on a machine that is merely asleep — and the first web
// edit would then write a revision over work that still exists.
//
// Without force, a check-in by anyone but the holder is refused, so a
// colleague cannot quietly take a design out from under someone mid-edit.
func CheckInDesign(ctx context.Context, brandID, designID, by string, force bool) error {
	if brandID == "" || designID == "" {
		return fmt.Errorf("CheckInDesign: empty brandID or designID")
	}
	ref := designDoc(brandID, designID)
	return firestoredb.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		snap, err := tx.Get(ref)
		if err != nil {
			return err
		}
		var d Design
		if err := snap.DataTo(&d); err != nil {
			return err
		}
		// Already on the web. Not an error: a desktop that pushes, checks in
		// and retries after a dropped reply must not be told it failed.
		if !d.EditsLocked() {
			return nil
		}
		if !force && d.CheckedOutBy != by {
			return &ErrCheckedOutElsewhere{
				By: d.CheckedOutBy, Name: d.CheckedOutName, Device: d.CheckedOutDevice, At: d.CheckedOutAt,
			}
		}
		return tx.Update(ref, []firestore.Update{
			{Path: "locality", Value: DesignLocalityWeb},
			{Path: "checkedOutBy", Value: firestore.Delete},
			{Path: "checkedOutName", Value: firestore.Delete},
			{Path: "checkedOutDevice", Value: firestore.Delete},
			{Path: "checkedOutAt", Value: firestore.Delete},
			{Path: "updatedAt", Value: nowMs()},
		})
	})
}
