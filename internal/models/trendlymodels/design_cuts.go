package trendlymodels

// Writing a design's cut list, and reading what state each cut is in.
//
// ── The gap this closes ─────────────────────────────────────────────────────
// DesignCut shipped as a TYPE: a key, a src, a canvas, a render status, a
// rendered-at, a rendered-prefix, a set of check warnings, a thumbnail. Nothing
// anywhere wrote a single one of them. A cut list is only ever read off the
// design document, so every chip would have read "pending" forever while its
// film sat in Exports — the kind of failure where the data is right, the screen
// is wrong, and nothing errors.
//
// ── Why every write here is a TRANSACTION ───────────────────────────────────
// The same reason design_exports.go gives: `cuts` is ONE array field on ONE
// document and Firestore has no index addressing — there is no `cuts[2]` path —
// so changing a cut means reading the array, changing it in memory and writing
// the whole thing back. Renders run one cut at a time (§7.7: the renderer
// already runs its own workers inside one render, and two at once fight for
// them), but the thumbnail write, the gate's warnings and the render status
// land independently of each other, and a lost update between them puts a chip
// back to "pending" with a rendered film behind it.
//
// ── Why the state a chip shows is DERIVED and not stored ────────────────────
// Four of the five cut states are written here. The fifth, DesignCutStale —
// "rendered, then edited" — is computed by CutRenderState from RenderedPrefix
// against the design's current ProjectPrefix, and is NEVER stored.
//
// Storing it would need a writer on every project edit. Every edit allocates a
// new revision (design_revision.go), and nothing in that path knows or cares
// about cuts — so the field would sit at "rendered" forever and the chip would
// confidently say a film is current when the document it came from is two
// revisions old. That is the exact shape of the bug this file exists to close,
// one field over. The prefix pair is the same trick CheckedPrefix plays for the
// gate's warnings, for the same reason: a timestamp alone cannot tell "rendered"
// from "rendered then edited" across an edit.
//
// ── Who may create a cut ────────────────────────────────────────────────────
// ⚠️ A PERSON, BY PRESSING EXPORT. Nothing else. There is deliberately no AI
// tool that creates cuts and there must not be one: creating cuts is not
// rendering them, and the prompt that offers them names the platforms and waits
// (§7.5). The studio assistant's job is to EDIT a cut's document once the cut
// exists — which is an ordinary project write and needs nothing from this file.

import (
	"context"
	"fmt"
	"strings"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	firestoredb "github.com/idivarts/backend-sls/pkg/firebase/firestore"
)

// MaxDesignCuts caps a design's cut list.
//
// Eight because there are seven publishable platforms and the LinkedIn pair
// shares one cut, so the honest ceiling is six; the slack is for a platform
// added before this constant is revisited. The cap is not about Firestore —
// the list is tiny — it is about renders: every cut is a charged render at
// Export (§7.7, "every cut renders"), so a list that can grow without bound is
// a bill that can.
const MaxDesignCuts = 8

// DesignCutDir is where a cut's root document lives inside the project.
//
// ── Why cuts/ and not compositions/ ─────────────────────────────────────────
// This was left open to be decided here (§7.4) and the codebase has already
// decided it. `compositions/` is not available: hfproject.Build REFUSES a
// project whose index.html mounts anything with data-composition-src, and the
// error it returns tells the model in so many words to "write no files under
// compositions/" — because mounted sub-compositions render as unstyled text in
// our container (pkg/hfproject/contract.go, measured). So the only shape a cut
// can have is a root document of its own, and `cuts/` is where it goes.
//
// The consequence to carry forward: `hyperframes check --include-unmounted`
// lints files under compositions/ and so reaches no cut. The gate therefore has
// to run with the CUT as the entry, not with --include-unmounted — which is
// also the only way it measures the right thing, since the safe band is read
// off the entry document's own canvas (§4.1). That is C3's to wire up; this is
// where the reason is written down so it is not re-litigated.
const DesignCutDir = "cuts/"

// CutSrcForKey is the document a cut for this platform gets by default.
func CutSrcForKey(key string) string { return DesignCutDir + key + ".html" }

// ─── Validation ──────────────────────────────────────────────────────────────

// NormalizeDesignCutKey lowercases and trims a cut key.
//
// The key is a platform and it is also a FILENAME (CutSrcForKey), a Firestore
// value and a join column against DesignExport.CutKey. "Instagram" and
// "instagram" being two cuts would publish the same film twice and show two
// chips for one platform.
func NormalizeDesignCutKey(key string) string {
	return strings.ToLower(strings.TrimSpace(key))
}

// validDesignCutKey accepts lowercase letters, digits, '-' and '_'.
//
// Narrow on purpose: this string becomes a path segment. Every platform key in
// social_v2.go already fits, "linkedin_page" included.
func validDesignCutKey(key string) bool {
	if key == "" || len(key) > 40 {
		return false
	}
	for _, r := range key {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// validateDesignCutSrc refuses the three documents a cut can never be.
//
// All three fail SILENTLY otherwise — the cut is written, the chip appears, and
// the failure only shows up at a charged render:
//
//   - a path under compositions/ is a mounted sub-composition, which renders as
//     unstyled text in our container (see DesignCutDir above);
//   - index.html is the MASTER, whose exports carry cutKey "". A cut pointing at
//     it would render the same film twice and route one copy to a variation;
//   - anything that is not .html, or that climbs out of the project with "..",
//     is not a document the renderer can enter at all.
func validateDesignCutSrc(src string) error {
	src = strings.TrimSpace(src)
	switch {
	case src == "":
		return fmt.Errorf("a cut needs a src — the root document it is laid out in")
	case strings.HasPrefix(src, "/"), strings.Contains(src, ".."):
		return fmt.Errorf("cut src %q is not a relative path inside the project", src)
	case !strings.HasSuffix(strings.ToLower(src), ".html"):
		return fmt.Errorf("cut src %q is not an .html document", src)
	case strings.HasPrefix(src, "compositions/"):
		return fmt.Errorf("cut src %q is under compositions/, which does not render here; "+
			"a cut is a root document of its own, e.g. %s", src, CutSrcForKey("instagram"))
	case src == "index.html":
		return fmt.Errorf("index.html is the master cut; a platform cut needs its own document")
	}
	return nil
}

// validateDesignCut checks one entry before it can join the list.
func validateDesignCut(c DesignCut) error {
	if !validDesignCutKey(c.Key) {
		return fmt.Errorf("cut key %q is not a platform key (lowercase letters, digits, - and _)", c.Key)
	}
	return validateDesignCutSrc(c.Src)
}

// ─── The pure list arithmetic ────────────────────────────────────────────────
//
// Everything below takes and returns a slice and touches nothing else, so the
// rules that matter are tested without a Firestore. Each of them fails
// silently: a carried-forward render state that is dropped reads as "pending"
// with a film behind it, and a dropped cut takes a chip off the screen while
// its exports stay attached to a published post.

// identityOf copies the fields a caller OWNS when it names a cut.
//
// ⚠️ THE SPLIT IS THE CONTRACT OF THIS FILE. A cut has two halves:
//
//	identity  key · name · src · width · height · durationMs · platforms
//	history   renderStatus · renderedAt · renderedPrefix · checkWarnings · thumbUrl
//
// SetDesignCuts and AddDesignCuts write the first and NEVER the second. The
// history is written only by the Mark* functions below and by UpdateDesignCut,
// each of which names exactly what it is changing.
//
// Without that split, the reconcile that runs when a project is pushed — which
// knows a cut's key, src and canvas and knows nothing about whether it was
// rendered — would reset every chip to "pending" on every push, with the films
// still sitting in Exports. That is this file's own bug, reintroduced by the
// function that was supposed to fix it.
func identityOf(into, from DesignCut) DesignCut {
	into.Key = from.Key
	into.Name = from.Name
	into.Src = from.Src
	into.Width = from.Width
	into.Height = from.Height
	into.DurationMs = from.DurationMs
	into.Platforms = from.Platforms
	return into
}

// upsertCuts folds `incoming` into `existing` by key.
//
// A key present in both keeps its history (see identityOf) and its CreatedAt; a
// key only in `incoming` is appended as DesignCutPending. Existing order is
// preserved and new cuts go on the end, so the chip row does not reshuffle
// itself when a cut is re-pushed.
//
// `replace` drops the cuts `incoming` does not name. That is the reconcile
// case — "these are the cut documents the project actually holds" — and it is
// off by default because the create-cuts action must be idempotent: pressing
// Export twice has to create nothing the second time, not delete and remake.
func upsertCuts(existing, incoming []DesignCut, replace bool, now int64) ([]DesignCut, error) {
	named := make(map[string]int, len(incoming))
	for i := range incoming {
		incoming[i].Key = NormalizeDesignCutKey(incoming[i].Key)
		if err := validateDesignCut(incoming[i]); err != nil {
			return nil, err
		}
		if _, dup := named[incoming[i].Key]; dup {
			return nil, fmt.Errorf("cut %q is named twice", incoming[i].Key)
		}
		named[incoming[i].Key] = i
	}

	out := make([]DesignCut, 0, len(existing)+len(incoming))
	for _, old := range existing {
		i, ok := named[NormalizeDesignCutKey(old.Key)]
		if !ok {
			if !replace {
				out = append(out, old)
			}
			continue
		}
		merged := identityOf(old, incoming[i])
		merged.UpdatedAt = now
		out = append(out, merged)
		delete(named, merged.Key)
	}
	// Whatever is left in `named` is new. Walked in `incoming` order rather
	// than map order so two identical calls produce an identical list.
	for i := range incoming {
		if _, still := named[incoming[i].Key]; !still {
			continue
		}
		fresh := incoming[i]
		fresh.RenderStatus = DesignCutPending
		fresh.CreatedAt = now
		fresh.UpdatedAt = now
		out = append(out, fresh)
	}

	if len(out) > MaxDesignCuts {
		return nil, fmt.Errorf("that would be %d cuts; a design holds at most %d", len(out), MaxDesignCuts)
	}
	return out, nil
}

// withoutCut drops one cut by key, reporting whether it was there.
func withoutCut(existing []DesignCut, key string) ([]DesignCut, bool) {
	out := make([]DesignCut, 0, len(existing))
	found := false
	for _, c := range existing {
		if NormalizeDesignCutKey(c.Key) == key {
			found = true
			continue
		}
		out = append(out, c)
	}
	return out, found
}

// patchCut applies fn to one cut by key, reporting whether it was there.
//
// Every history write goes through this, so "a cut that is not on this design"
// is answered once rather than in five places that can disagree about it.
func patchCut(existing []DesignCut, key string, now int64, fn func(*DesignCut)) ([]DesignCut, bool) {
	out := make([]DesignCut, len(existing))
	copy(out, existing)
	for i := range out {
		if NormalizeDesignCutKey(out[i].Key) != key {
			continue
		}
		fn(&out[i])
		out[i].UpdatedAt = now
		return out, true
	}
	return out, false
}

// ─── The state a chip shows ──────────────────────────────────────────────────

// CutRenderState is what this cut's chip says, given the design's current
// project prefix.
//
// Stored status, except that a cut rendered from a revision the design has
// since moved off reads DesignCutStale. See the note at the top of this file
// for why stale is never written down.
//
// An empty stored status reads as DesignCutPending, which is what every cut
// starts as and what a cut written by an older build carries.
func CutRenderState(c DesignCut, projectPrefix string) string {
	switch c.RenderStatus {
	case DesignCutRendering, DesignCutFailed:
		return c.RenderStatus
	case DesignCutRendered:
		// Both prefixes must be known for the comparison to mean anything. A
		// cut rendered before RenderedPrefix was written has an empty one, and
		// calling that stale would mark every pre-existing cut stale at once.
		if c.RenderedPrefix != "" && projectPrefix != "" && c.RenderedPrefix != projectPrefix {
			return DesignCutStale
		}
		return DesignCutRendered
	default:
		return DesignCutPending
	}
}

// CutState is CutRenderState for one of this design's cuts, by key. Empty for
// a key the design does not carry — the master included, which has no chip of
// its own in this list.
func (d *Design) CutState(key string) string {
	c := d.CutByKey(NormalizeDesignCutKey(key))
	if c == nil {
		return ""
	}
	return CutRenderState(*c, d.ProjectPrefix)
}

// ─── The writes ──────────────────────────────────────────────────────────────

// AddDesignCuts creates the cuts a design does not have and refreshes the
// identity of the ones it does, removing nothing.
//
// This is what the create-cuts action calls, and the idempotence is the point:
// a double-press of "Create the cuts" must create nothing the second time, the
// same way pressing "post this design" twice returns the first post's id rather
// than making a second one.
//
// Returns the keys it actually created, so the caller can say "four cuts
// created" instead of "ok" — and so a second press can honestly say none were.
func AddDesignCuts(ctx context.Context, brandID, designID string, cuts []DesignCut) ([]string, error) {
	if len(cuts) == 0 {
		return nil, fmt.Errorf("AddDesignCuts: no cuts to add")
	}
	var created []string
	err := mutateDesignCuts(ctx, brandID, designID, "AddDesignCuts",
		func(existing []DesignCut, now int64) ([]DesignCut, error) {
			had := make(map[string]bool, len(existing))
			for _, c := range existing {
				had[NormalizeDesignCutKey(c.Key)] = true
			}
			next, err := upsertCuts(existing, cuts, false, now)
			if err != nil {
				return nil, err
			}
			// Recomputed inside the transaction body, not outside it: Firestore
			// retries this function when the document changed underneath, and a
			// list accumulated across retries would report a cut created twice.
			created = created[:0]
			for _, c := range next {
				if !had[c.Key] {
					created = append(created, c.Key)
				}
			}
			return next, nil
		})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// SetDesignCuts makes `cuts` the design's complete list — a cut it does not
// name is removed.
//
// For the reconcile that belongs with a project push: the project's own files
// are the truth about which cuts EXIST, and a cut whose document was deleted on
// someone's machine should stop showing a chip. It carries the render history
// of every key it keeps (identityOf), so a reconcile never resets a chip.
//
// It does NOT touch Exports. A removed cut's files may already be attached to a
// variation on a scheduled post, and taking a scheduled post's media away is a
// decision for the caller, not a side effect of tidying a list — the same stance
// ClearDesignExportsForCut takes.
func SetDesignCuts(ctx context.Context, brandID, designID string, cuts []DesignCut) error {
	return mutateDesignCuts(ctx, brandID, designID, "SetDesignCuts",
		func(existing []DesignCut, now int64) ([]DesignCut, error) {
			return upsertCuts(existing, cuts, true, now)
		})
}

// RemoveDesignCut drops one cut. Removing one that is not there is not an
// error: a double-press of a delete is not a failure, and the state the caller
// wanted is the state they have.
func RemoveDesignCut(ctx context.Context, brandID, designID, key string) error {
	key = NormalizeDesignCutKey(key)
	if key == "" {
		return fmt.Errorf("RemoveDesignCut: say which cut")
	}
	return mutateDesignCuts(ctx, brandID, designID, "RemoveDesignCut",
		func(existing []DesignCut, _ int64) ([]DesignCut, error) {
			next, _ := withoutCut(existing, key)
			return next, nil
		})
}

// DesignCutPatch is what UpdateDesignCut may change: everything a cut's own
// document or the gate can tell us about it, and nothing about where it
// publishes.
//
// Pointers, because the zero value of every one of these is meaningful. A
// width of 0 is "I did not read the canvas", not "the canvas is zero wide", and
// an empty CheckWarnings is "the gate found nothing", which is a real and
// different answer from "the gate has not run".
type DesignCutPatch struct {
	Name          *string
	Src           *string
	Width         *int
	Height        *int
	DurationMs    *int
	Platforms     *[]Platform
	ThumbURL      *string
	CheckWarnings *[]string
}

// UpdateDesignCut writes what the studio learned about a cut after making it:
// the canvas read off its document, a real frame for its chip, and what the
// safe-zone gate said.
//
// ⚠️ This is the ONLY writer of ThumbURL and CheckWarnings, and together with
// the Mark* functions it is why a cut no longer reads "pending" forever. The
// three arrive at different times — the document is written, then snapshotted,
// then checked — which is why they are a patch and not one call.
//
// A cut that fails its safe-zone check is WARNED ABOUT, never blocked (§7.9.4).
// Writing warnings here must therefore never change RenderStatus, and it does
// not: the two halves do not meet.
func UpdateDesignCut(ctx context.Context, brandID, designID, key string, patch DesignCutPatch) error {
	key = NormalizeDesignCutKey(key)
	if key == "" {
		return fmt.Errorf("UpdateDesignCut: say which cut")
	}
	if patch.Src != nil {
		if err := validateDesignCutSrc(*patch.Src); err != nil {
			return fmt.Errorf("UpdateDesignCut: %w", err)
		}
	}
	missing := false
	err := mutateDesignCuts(ctx, brandID, designID, "UpdateDesignCut",
		func(existing []DesignCut, now int64) ([]DesignCut, error) {
			next, found := patchCut(existing, key, now, func(c *DesignCut) {
				if patch.Name != nil {
					c.Name = *patch.Name
				}
				if patch.Src != nil {
					c.Src = strings.TrimSpace(*patch.Src)
				}
				if patch.Width != nil {
					c.Width = *patch.Width
				}
				if patch.Height != nil {
					c.Height = *patch.Height
				}
				if patch.DurationMs != nil {
					c.DurationMs = *patch.DurationMs
				}
				if patch.Platforms != nil {
					c.Platforms = *patch.Platforms
				}
				if patch.ThumbURL != nil {
					c.ThumbURL = *patch.ThumbURL
				}
				if patch.CheckWarnings != nil {
					c.CheckWarnings = *patch.CheckWarnings
				}
			})
			missing = !found
			return next, nil
		})
	if err != nil {
		return err
	}
	if missing {
		return fmt.Errorf("UpdateDesignCut: this design has no %q cut", key)
	}
	return nil
}

// MarkDesignCutRendering says a render is in flight for one cut.
//
// Called before the render starts, so the chip moves off "pending" while the
// work is happening rather than after it. A key the design does not carry is
// IGNORED rather than refused — the same stance RouteExportsForCut takes on the
// far side, and for the same reason: a cut deleted while its render was in
// flight must not turn a tidy-up into a failed render.
func MarkDesignCutRendering(ctx context.Context, brandID, designID, key string) error {
	return markCut(ctx, brandID, designID, key, "MarkDesignCutRendering", func(c *DesignCut) {
		c.RenderStatus = DesignCutRendering
	})
}

// MarkDesignCutRendered says a cut produced a file, from a named revision.
//
// `renderedPrefix` is the design's ProjectPrefix at the moment of the render,
// and it is the whole reason "rendered, then edited" is tellable. Passing an
// empty one is allowed and means "a file exists, from we do not know where" —
// CutRenderState then reads it as plainly rendered rather than guessing stale.
//
// ⚠️ It writes nothing about the FILE. What came out of a cut is an entry in
// Exports tagged with this key (DesignExport.CutKey); a cut carries RenderStatus
// and nothing else about its output. Two records of the same URL is how one of
// them goes stale.
func MarkDesignCutRendered(ctx context.Context, brandID, designID, key, renderedPrefix string) error {
	return markCut(ctx, brandID, designID, key, "MarkDesignCutRendered", func(c *DesignCut) {
		c.RenderStatus = DesignCutRendered
		c.RenderedAt = nowMs()
		if renderedPrefix != "" {
			c.RenderedPrefix = renderedPrefix
		}
	})
}

// MarkDesignCutFailed says this cut's last render produced no file.
//
// ⚠️ No reason is stored on the cut, deliberately. The design's own RenderError
// already carries the sentence for the render that just failed, the app already
// reads it, and a second copy on the cut would be the one that goes stale. If a
// per-cut reason is ever genuinely needed it is a new field on DesignCut, which
// means a shared-libs PR merged before either app can read it — not worth it
// for a string that is already on screen.
func MarkDesignCutFailed(ctx context.Context, brandID, designID, key string) error {
	return markCut(ctx, brandID, designID, key, "MarkDesignCutFailed", func(c *DesignCut) {
		c.RenderStatus = DesignCutFailed
	})
}

// markCut is the shared body of the three above: patch one cut's history, and
// treat a missing cut as nothing to do.
func markCut(ctx context.Context, brandID, designID, key, caller string, fn func(*DesignCut)) error {
	key = NormalizeDesignCutKey(key)
	if key == "" {
		// Not an error: the master cut has no entry in this list, and every
		// render path calls this with whatever cut key it was given. Refusing
		// "" would make the master's render fail on a call that has nothing to
		// do with it.
		return nil
	}
	return mutateDesignCuts(ctx, brandID, designID, caller,
		func(existing []DesignCut, now int64) ([]DesignCut, error) {
			next, _ := patchCut(existing, key, now, fn)
			return next, nil
		})
}

// mutateDesignCuts is the transaction all of the above share.
//
// ⚠️ "cuts" is written WHOLE and every other path stays dotted, exactly as
// design_exports.go writes "exports" — the whole array is the smallest thing
// Firestore lets us address, and `updatedAt` is not.
func mutateDesignCuts(
	ctx context.Context,
	brandID, designID, caller string,
	fn func(existing []DesignCut, now int64) ([]DesignCut, error),
) error {
	if brandID == "" || designID == "" {
		return fmt.Errorf("%s: empty brandID or designID", caller)
	}
	ref := designDoc(brandID, designID)
	err := firestoredb.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		snap, err := tx.Get(ref)
		if err != nil {
			if status.Code(err) == codes.NotFound {
				return fmt.Errorf("no such design %s/%s", brandID, designID)
			}
			return err
		}
		var d Design
		if err := snap.DataTo(&d); err != nil {
			return err
		}
		now := nowMs()
		next, ferr := fn(d.Cuts, now)
		if ferr != nil {
			return ferr
		}

		var value any = next
		if len(next) == 0 {
			// An absent field rather than an empty array, so a design whose
			// last cut was removed reads identically to one that never had any
			// — which is what every design predating this field carries, and
			// what CutByKey and the chip row both already handle.
			value = firestore.Delete
		}
		return tx.Update(ref, []firestore.Update{
			{Path: "cuts", Value: value},
			{Path: "updatedAt", Value: now},
		})
	})
	if err != nil {
		return fmt.Errorf("%s: %w", caller, err)
	}
	return nil
}
