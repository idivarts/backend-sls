package trendlymodels

import "fmt"

// What happens to the OTHER side when a design or a content is deleted.
//
// ── Why this is a choice and not a policy ───────────────────────────────────
// A design and a content are independent documents joined by two optional
// fields — Design.ContentID one way, Content.DesignV3Ref the other. Deleting
// one therefore has two defensible answers, and which is right is the
// person's to give: a film made for a post that is being abandoned should
// usually go with it, and a film reused across posts must not.
//
// ⚠️ The design model's header says a content delete must CLEAR ContentID and
// never delete designs. That rule stands where it was aimed — at a SILENT
// cascade, which is how v2's "a design cannot outlive its content" would come
// back without anything in the schema saying so. An explicit, per-call answer
// that the person was shown and chose is the opposite of silent. What must
// never happen is a cascade nobody asked for, which is why LinkKeep is what
// an absent choice means.
type LinkDelete string

const (
	// LinkKeep: delete this one, leave the other and break the link.
	LinkKeep LinkDelete = "keep"
	// LinkDelete: delete the other one too.
	LinkDeleteBoth LinkDelete = "delete"
)

// ParseLinkDelete reads the choice off a request.
//
// Absent is LinkKeep — the behaviour every caller had before this existed, and
// the one that cannot lose anything the person did not name. An unrecognised
// value is an ERROR rather than a quiet fallback: a client that sends
// "cascade" or "yes" has asked for something, and answering it with "keep"
// does the opposite of what the person clicked while reporting success.
func ParseLinkDelete(raw string) (LinkDelete, error) {
	switch raw {
	case "":
		return LinkKeep, nil
	case string(LinkKeep):
		return LinkKeep, nil
	case string(LinkDeleteBoth):
		return LinkDeleteBoth, nil
	default:
		return "", fmt.Errorf("link choice must be %q or %q, not %q", LinkKeep, LinkDeleteBoth, raw)
	}
}

// DeletesTheOtherSide is the one question callers actually ask.
func (l LinkDelete) DeletesTheOtherSide() bool { return l == LinkDeleteBoth }
