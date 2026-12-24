package sqlrepo

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// The tests below keep the "one placeholder rewriter" design (bind.go)
// from eroding: SQL in this package is a plain literal with bare "?"
// placeholders, and nothing formats a dialect placeholder into a query by
// hand (which is what SonarCloud's go:S2077 flags, and what used to need a
// manual false-positive mark on every new query).

// queryMethods are the calls that hand SQL text to the database.
var queryMethods = map[string]bool{
	"ExecContext": true, "QueryContext": true, "QueryRowContext": true,
	"PrepareContext": true, "QueryRowForUpdateContext": true,
}

// sprintfSQLAllowlist names functions whose fmt.Sprintf-built SQL is
// genuinely dynamic in an identifier, keyword or integer literal that SQL
// cannot bind as a parameter -- never a value, never a placeholder:
//   - ensureVectorColumn/ensureVectorIndex: DDL naming the per-provider pgvector column/index;
//   - TopSemanticMatches: SET LOCAL's integer literal (Postgres rejects a bound parameter there);
//   - VocabularyStats: ORDER BY column/direction chosen from a fixed whitelist.
//
// A new entry needs the same justification; a value belongs in a "?".
var sprintfSQLAllowlist = map[string]bool{
	"ensureVectorColumn": true,
	"ensureVectorIndex":  true,
	"TopSemanticMatches": true,
	"VocabularyStats":    true,
}

func parseNonTestFiles(t *testing.T) map[string]*ast.File {
	t.Helper()
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	files := map[string]*ast.File{}
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", p, err)
		}
		files[p] = f
	}
	if len(files) == 0 {
		t.Fatal("found no source files to check")
	}
	return files
}

func isSprintf(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "fmt" && sel.Sel.Name == "Sprintf"
}

// handRolledPlaceholderUses reports, for one parsed file, every spot that
// formats placeholders by hand.
func handRolledPlaceholderUses(name string, f *ast.File) []string {
	var out []string
	for _, decl := range f.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == "ph" {
			out = append(out, name+": func ph reintroduces the per-call placeholder formatter")
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch {
		case sel.Sel.Name == "ph":
			out = append(out, name+": ph(...) formats placeholders by hand")
		case sel.Sel.Name == "Placeholder" && name != "bind.go" && name != "dialect.go":
			out = append(out, name+": dialect.Placeholder is for bind.go's rewriter only")
		}
		return true
	})
	return out
}

// sprintfAssignedVars collects every variable name assigned a fmt.Sprintf
// result anywhere in a function body -- extracted from sprintfSQLUses so
// that function's own loop only has to call it once per declaration.
func sprintfAssignedVars(body *ast.BlockStmt) map[string]bool {
	fromSprintf := map[string]bool{}
	ast.Inspect(body, func(n ast.Node) bool {
		if as, ok := n.(*ast.AssignStmt); ok {
			for i, rhs := range as.Rhs {
				if id, ok := as.Lhs[min(i, len(as.Lhs)-1)].(*ast.Ident); ok && isSprintf(rhs) {
					fromSprintf[id.Name] = true
				}
			}
		}
		return true
	})
	return fromSprintf
}

// sprintfQueryCallSites reports, within one function body, every query-method
// call whose SQL argument is a fmt.Sprintf call or a variable assigned from
// one -- extracted from sprintfSQLUses so it only walks the body once per
// declaration, after sprintfAssignedVars has already found fromSprintf.
func sprintfQueryCallSites(name, fnName string, body *ast.BlockStmt, fromSprintf map[string]bool) []string {
	var out []string
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) < 2 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || !queryMethods[sel.Sel.Name] {
			return true
		}
		q := call.Args[1]
		if id, ok := q.(*ast.Ident); (ok && fromSprintf[id.Name]) || isSprintf(q) {
			out = append(out, name+": "+fnName)
		}
		return true
	})
	return out
}

// sprintfSQLUses reports each function in f (not in allow) that passes a
// fmt.Sprintf-built string to a query method.
func sprintfSQLUses(name string, f *ast.File, allow map[string]bool) []string {
	var out []string
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil || allow[fn.Name.Name] {
			continue
		}
		fromSprintf := sprintfAssignedVars(fn.Body)
		out = append(out, sprintfQueryCallSites(name, fn.Name.Name, fn.Body, fromSprintf)...)
	}
	return out
}

func TestNoHandRolledPlaceholderFormatting(t *testing.T) {
	var offenders []string
	for name, f := range parseNonTestFiles(t) {
		offenders = append(offenders, handRolledPlaceholderUses(name, f)...)
	}
	sort.Strings(offenders)
	if len(offenders) > 0 {
		t.Errorf("write bare \"?\" placeholders instead (see bind.go):\n  %s", strings.Join(offenders, "\n  "))
	}
}

func TestNoSprintfBuiltSQLOutsideAllowlist(t *testing.T) {
	var offenders []string
	for name, f := range parseNonTestFiles(t) {
		offenders = append(offenders, sprintfSQLUses(name, f, sprintfSQLAllowlist)...)
	}
	sort.Strings(offenders)
	if len(offenders) > 0 {
		t.Errorf("fmt.Sprintf builds SQL in these functions (write a plain literal with \"?\" placeholders, or -- only for an identifier/keyword SQL cannot bind -- add the function to sprintfSQLAllowlist with a reason):\n  %s", strings.Join(offenders, "\n  "))
	}
}

// TestGuardsCatchViolations proves the finders above actually fire.
func TestGuardsCatchViolations(t *testing.T) {
	const src = `package x
import "fmt"
func (r *R) ph(t string, p ...int) string { return t }
func (r *R) bad(ctx C) {
	q := fmt.Sprintf("SELECT %s", r.dialect.Placeholder(1))
	r.db.QueryContext(ctx, q)
	r.db.ExecContext(ctx, fmt.Sprintf("DELETE FROM t WHERE id = %s", r.ph("?", 1)))
}
func (r *R) allowed(ctx C) { r.db.ExecContext(ctx, fmt.Sprintf("SET x = %d", 1)) }
func (r *R) fine(ctx C) { r.db.ExecContext(ctx, "DELETE FROM t WHERE id = ?", 1) }
func (r *R) declOnly()
`
	f, err := parser.ParseFile(token.NewFileSet(), "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := handRolledPlaceholderUses("x.go", f); len(got) != 3 {
		t.Errorf("expected func ph + 1 ph( call + 1 Placeholder( call flagged, got %v", got)
	}
	got := sprintfSQLUses("x.go", f, map[string]bool{"allowed": true})
	if len(got) != 2 || got[0] != "x.go: bad" || got[1] != "x.go: bad" {
		t.Errorf("expected both Sprintf-built queries in bad flagged, got %v", got)
	}
}
