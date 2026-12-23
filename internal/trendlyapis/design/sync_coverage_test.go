package design

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestTheLockCoversTheProjectAndNotTheRenderLifecycle reads this package's
// own source and checks which handlers consult refuseIfCheckedOut.
//
// ── Why a test that reads source ─────────────────────────────────────────
// The rule it defends cannot be seen from any one file. A design checked out
// to a computer must refuse every write to the PROJECT and must keep
// accepting every write to the RENDER LIFECYCLE — and both halves fail
// silently. Miss a guard and the two sides write the same film from opposite
// ends, and the loser's work disappears into a revision nobody asked for.
// Add one too many and a render queued before the checkout can never be
// marked failed: the sweep that exists to close it is refused, the studio
// shows a spinner nobody can cancel, and the design reads as "rendering" for
// as long as the laptop stays shut.
//
// This is also the answer to the question design sync had to settle
// deliberately rather than inherit: ListStuckDesignRenders sweeps checked-out
// designs like any other, because it writes render state, which the desktop
// never touches.
func TestTheLockCoversTheProjectAndNotTheRenderLifecycle(t *testing.T) {
	guarded := map[string]bool{
		// Writes the project.
		"EditDesignElement":       true,
		"EditDesignElementWithAI": true,
		"EditDesignStructure":     true,
		"PlaceDesignMedia":        true,
		"AuthorDesign":            true,
		"RestoreDesignRevision":   true,

		// STARTS a worker that rewrites index.html when it resolves media,
		// which makes it a project write like any other — and a far worse
		// one, because it lands minutes later with no idea a laptop now
		// holds the film.
		"RenderDesign":  true,
		"PreviewDesign": true,

		// Reads the film and writes only its own verdict, or nothing at
		// all. These stay open while a design is on someone's computer.
		//
		// So does the stuck-render sweep, which is the half of the render
		// lifecycle that must never be locked: it closes a job through the
		// MODEL and not through any handler here, so a render queued
		// before a checkout can still be marked failed instead of reading
		// as "rendering" until the laptop opens again.
		"ScoreDesign":      false,
		"ListDesigns":      false,
		"GetDesign":        false,
		"RenameDesign":     false,
		"CreateDesign":     false,
		"GetDesignScript":  false,
		"ListDesignAssets": false,

		// Sync's own. Checkout and check-in MOVE the lock, so a guard would
		// make the design impossible to get back.
		"CheckOutDesign": false,
		"CheckInDesign":  false,
		// Push is the one write that happens WHILE checked out. It makes its
		// own, stricter test — the holder, not merely the lock — so the
		// shared guard would refuse the only writer that should get through.
		"PushDesign": false,
	}

	bodies := handlerBodies(t)
	for name, want := range guarded {
		body, ok := bodies[name]
		if !ok {
			t.Fatalf("%s is not a handler in this package any more; update this test with the rule, not around it", name)
		}
		got := strings.Contains(body, "refuseIfCheckedOut(c, d)")
		if got != want {
			if want {
				t.Errorf("%s writes the project but does not call refuseIfCheckedOut: a web edit would land on a design being edited on someone's computer", name)
			} else {
				t.Errorf("%s does not write the project but calls refuseIfCheckedOut: a checked-out design could not finish or fail its render", name)
			}
		}
	}
}

// handlerBodies maps each `func Name(c *gin.Context)` to its text.
func handlerBodies(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(".", e.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		src := string(raw)
		for _, part := range strings.Split(src, "\nfunc ")[1:] {
			head, rest, found := strings.Cut(part, "\n")
			if !found || !strings.Contains(head, "(c *gin.Context)") {
				continue
			}
			name, _, _ := strings.Cut(head, "(")
			// The body ends at the first line that closes at column zero.
			end := strings.Index(rest, "\n}")
			if end < 0 {
				end = len(rest)
			}
			out[strings.TrimSpace(name)] = rest[:end]
		}
	}
	return out
}
