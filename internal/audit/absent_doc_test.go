package audit

// The audit that makes "a missing document is nil, not an error" a build
// failure rather than something each caller remembers.
//
// ── What went wrong ───────────────────────────────────────────────────────
// trendlymodels.GetDesign answers (nil, nil) when the design is not there —
// deliberately, so a handler can tell "gone" from "the database is down" and
// answer 404 rather than 502. The cost is that `if err != nil` alone is not
// enough: the happy path then runs on a nil pointer.
//
// DeleteDesign did exactly that. It checked err, took the NotFound branch for
// a read failure, and read ContentID straight off the nil — so deleting a
// design that was already gone panicked and answered 500 with an empty body.
// Live on dev, recovered by Gin, invisible from the client beyond the 500.
//
// It matters most to whoever is already cleaning up: Trendly Studio's handover
// deletes the design it made when a step fails, so a retry, or a cleanup
// racing somebody pressing Delete, is precisely the call that arrives with the
// design already gone. The one request shape most likely to repeat was the one
// that crashed.
//
// 41 of the 42 call sites had the check. This is for the 42nd.
//
// ⚠️ This parses rather than counting lines. A window of N lines after the
// call sounds simpler and is worse: the correct fix for this bug carries a
// long comment explaining it, which pushed the check past any window small
// enough to be meaningful — so the heuristic version failed the very code it
// exists to bless, and the way to "fix" it would have been to delete the
// explanation.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// absentIsNil are the model reads that return (nil, nil) for a document that
// is not there. Add to this list when a model gains another.
var absentIsNil = map[string]bool{
	"GetDesign": true,
}

// comparedToNil collects every identifier compared against nil anywhere in a
// function body — `x == nil`, `x != nil`, either way round.
func comparedToNil(fn ast.Node) map[string]bool {
	found := map[string]bool{}
	ast.Inspect(fn, func(n ast.Node) bool {
		be, ok := n.(*ast.BinaryExpr)
		if !ok || (be.Op != token.EQL && be.Op != token.NEQ) {
			return true
		}
		for _, pair := range [][2]ast.Expr{{be.X, be.Y}, {be.Y, be.X}} {
			id, isID := pair[0].(*ast.Ident)
			other, isOther := pair[1].(*ast.Ident)
			if isID && isOther && other.Name == "nil" {
				found[id.Name] = true
			}
		}
		return true
	})
	return found
}

func TestAbsentDocumentIsNilChecked(t *testing.T) {
	roots := []string{"../trendlyapis", "../models", "../matchmaking", "../websocket"}
	seen := 0

	for _, root := range roots {
		err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return err
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			fset := token.NewFileSet()
			file, perr := parser.ParseFile(fset, path, nil, 0)
			if perr != nil {
				return perr
			}

			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				checked := comparedToNil(fn.Body)

				ast.Inspect(fn.Body, func(n ast.Node) bool {
					as, ok := n.(*ast.AssignStmt)
					if !ok || len(as.Rhs) != 1 {
						return true
					}
					call, ok := as.Rhs[0].(*ast.CallExpr)
					if !ok {
						return true
					}
					sel, ok := call.Fun.(*ast.SelectorExpr)
					if !ok || !absentIsNil[sel.Sel.Name] {
						return true
					}
					pkg, ok := sel.X.(*ast.Ident)
					if !ok || pkg.Name != "trendlymodels" {
						return true
					}
					seen++
					// The first result is the document.
					doc, ok := as.Lhs[0].(*ast.Ident)
					if !ok || doc.Name == "_" {
						return true
					}
					if checked[doc.Name] {
						return true
					}
					pos := fset.Position(call.Pos())
					t.Errorf(
						"%s:%d — %s calls trendlymodels.%s and never compares %q to nil.\n"+
							"A missing document comes back as (nil, nil), so the next "+
							"dereference panics and the caller answers 500 instead of 404.",
						path, pos.Line, fn.Name.Name, sel.Sel.Name, doc.Name,
					)
					return true
				})
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walking %s: %v", root, err)
		}
	}

	// Without this the walk could match nothing — a green test that checks no
	// code at all, which is worse than no test because it reads as cover.
	if seen < 20 {
		t.Fatalf("the audit found only %d call sites; it is not reaching the code", seen)
	}
	t.Logf("checked %d call sites", seen)
}
