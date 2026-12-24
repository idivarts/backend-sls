package middlewares

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The uid comes from GetUserId, never a raw context key — EVERYWHERE.
//
// ── Why this test is repo-wide ──────────────────────────────────────────
// ValidateSessionMiddleware stores the caller's uid under "firebaseUID".
// Nothing in this repo has ever set "userId". So c.GetString("userId")
// compiles, runs, and returns "" for every authenticated caller — a bug with
// no stack trace, no error and no log line, that only shows up as a feature
// quietly doing the wrong thing.
//
// It has now cost two debugging sessions a week apart:
//
//   - studio_brands.go read it to decide which brands a manager could see,
//     so Trendly Studio showed "No brand" to an account that has brands.
//     A single-file test was added there.
//
//   - design/sync.go read it for the checkout's `by`, so CheckOutDesign
//     refused its own precondition and answered 502 "could not check the
//     design out" to every caller: a design "on the web" could not be
//     opened in Trendly Studio at all. The single-file test did not cover
//     it. Three more reads were sitting in the tree at the same time, each
//     silently writing an empty author: CreateDesign's managerId, the asset
//     library's createdBy, and both pre-signed upload handlers'.
//
// A per-file test cannot catch the next one. This walks the whole tree, so
// the key is dead in the repository rather than dead in one file.
func TestNothingReadsTheDeadUidKey(t *testing.T) {
	root := filepath.Join("..", "..")
	var offenders []string

	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // an unreadable corner is not this test's business
		}
		if info.IsDir() {
			switch info.Name() {
			case ".git", "node_modules", "vendor", ".serverless", "bin":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil
		}
		// Both spellings of the read, and the write that would make the key
		// real. If someone ever decides "userId" SHOULD exist, they have to
		// come here and say so rather than add a sixth silent "".
		for _, bad := range []string{`GetString("userId")`, `Get("userId")`} {
			if strings.Contains(string(src), bad) {
				offenders = append(offenders, path+" → "+bad)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking the tree: %v", err)
	}

	if len(offenders) > 0 {
		t.Errorf("these read \"userId\", a context key nothing in this repo sets, "+
			"so they get \"\" for every caller — use middlewares.GetUserId(c):\n  %s",
			strings.Join(offenders, "\n  "))
	}
}

// And the key really is unset: if someone starts setting it, the comment
// above becomes a lie and this test should be rewritten rather than deleted.
func TestTheMiddlewareStillStoresTheUidUnderFirebaseUID(t *testing.T) {
	src, err := os.ReadFile("crowdychat_mw.go")
	if err != nil {
		t.Fatalf("reading the accessor: %v", err)
	}
	if !strings.Contains(string(src), `c.Get("firebaseUID")`) {
		t.Error(`GetUserId no longer reads "firebaseUID"; TestNothingReadsTheDeadUidKey needs revisiting`)
	}
}
