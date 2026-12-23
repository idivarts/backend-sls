package trendlymodels

import (
	"context"
	"errors"
	"time"

	"cloud.google.com/go/firestore"
	firestoredb "github.com/idivarts/backend-sls/pkg/firebase/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// StudioWebTicketsCollection holds one document per outstanding hand-off from
// the desktop app to a brand-app page it embeds.
//
// Nothing but this backend ever reads or writes it: firestore.rules denies the
// collection outright. A document's id is the SHA-256 of the ticket, never the
// ticket itself, so a dump of this collection hands nobody a session.
const StudioWebTicketsCollection = "studioWebTickets"

var (
	// ErrTicketUnknown covers both a ticket that never existed and one whose
	// document a time-to-live sweep has already removed. The caller must not
	// tell those apart in its answer, since the difference is only useful to
	// someone guessing.
	ErrTicketUnknown = errors.New("no such ticket")
	ErrTicketUsed    = errors.New("ticket already used")
	ErrTicketExpired = errors.New("ticket expired")
)

// StudioWebTicket is a one-time, short-lived claim on a web session.
//
// The desktop app holds the manager's session and mints one of these; the
// embedded page redeems it for a Firebase custom token over a back channel.
// The desktop never pushes a credential into the page, and the page never
// receives anything long-lived — which is the whole point of the indirection.
type StudioWebTicket struct {
	ManagerID string `json:"managerId" firestore:"managerId"`
	// BrandID is the brand the shell had selected when the ticket was minted,
	// so the page opens on the same brand the window is showing. Empty when no
	// brand is selected yet, which is the onboarding case.
	BrandID   string `json:"brandId,omitempty" firestore:"brandId,omitempty"`
	CreatedAt int64  `json:"createdAt" firestore:"createdAt"`
	// ExpiresAt is a Firestore timestamp rather than the epoch milliseconds the
	// rest of these models use, because a time-to-live policy can only be set
	// on a real timestamp field. Changing its type silently stops the sweep.
	ExpiresAt time.Time `json:"expiresAt" firestore:"expiresAt"`
	// UsedAt is nil until a redeem claims it. The claim happens inside a
	// transaction, so two redeems of one ticket cannot both see nil.
	UsedAt *int64 `json:"usedAt,omitempty" firestore:"usedAt,omitempty"`
}

// Set stores a freshly minted ticket under the hash of its secret.
func (t *StudioWebTicket) Set(idHash string) error {
	_, err := firestoredb.Client.Collection(StudioWebTicketsCollection).
		Doc(idHash).Set(context.Background(), t)
	return err
}

// Redeem claims the ticket named by idHash exactly once and returns what it
// was bound to.
//
// The read and the write are one transaction on purpose. Checked-then-written
// as two statements, two redeems arriving together both read UsedAt as nil and
// both succeed, which turns a one-time ticket into a reusable one for as long
// as it takes two requests to overlap.
func RedeemStudioWebTicket(idHash string, now time.Time) (*StudioWebTicket, error) {
	claimed := &StudioWebTicket{}
	ref := firestoredb.Client.Collection(StudioWebTicketsCollection).Doc(idHash)

	err := firestoredb.Client.RunTransaction(context.Background(), func(ctx context.Context, tx *firestore.Transaction) error {
		snap, err := tx.Get(ref)
		if err != nil {
			if status.Code(err) == codes.NotFound {
				return ErrTicketUnknown
			}
			return err
		}
		if err := snap.DataTo(claimed); err != nil {
			return err
		}
		if claimed.UsedAt != nil {
			return ErrTicketUsed
		}
		// A zero expiry fails closed. It can only come from a malformed write,
		// and the lenient reading of it — "no expiry set, so not expired yet" —
		// is a ticket that works for ever.
		if claimed.ExpiresAt.IsZero() || now.After(claimed.ExpiresAt) {
			return ErrTicketExpired
		}
		used := now.UnixMilli()
		claimed.UsedAt = &used
		return tx.Set(ref, map[string]any{"usedAt": used}, firestore.MergeAll)
	})
	if err != nil {
		return nil, err
	}
	return claimed, nil
}
