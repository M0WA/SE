package bootstrap_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// This test keeps a real, already-fixed bug from recurring: cmd/search/
// main.go once passed the raw sqlrepo.Repository directly as
// ports.MCPServerStore/ports.UserMCPServerStore into
// application.NewChatService, instead of the
// bootstrap.DecryptingMCPServerStore/DecryptingUserMCPServerStore wrapper
// that exists specifically to decrypt a sealed APIKey before it reaches a
// live HTTP call (see commit "fix: chat sent an MCP server's sealed API key
// ciphertext as its Bearer token"). The same mistake -- wiring a bare
// `repo` where a bootstrap.NewDecrypting* wrapper belongs -- can recur for
// any of this codebase's other encrypted-at-rest secret fields (a chat
// endpoint's APIKey, a vision caption endpoint's APIKey, GPU mode's
// ControlAPIKey, an MCP server's APIKey, ...) in a future binary or
// refactor, since nothing but manual review currently prevents it.
//
// The approach below never hardcodes which wrappers exist or which
// application.New*Service call sites matter: it discovers every
// bootstrap.NewDecrypting* constructor from internal/bootstrap's own
// source, discovers every internal/application function/method signature
// (plus struct field types, for a config struct like VisionConfig) from
// internal/application's own source, and then walks cmd/search/main.go's
// call graph connecting the two -- so a newly added wrapper, a newly
// added sensitive constructor argument, or a newly added call site in
// main.go is all covered automatically, not just today's known list.

// decryptingWrapper is one bootstrap.NewDecrypting* constructor, keyed by
// the port type it wraps (e.g. "ports.MCPServerStore" ->
// "NewDecryptingMCPServerStore").
type decryptingWrapper = string // constructor name

// exprTypeString renders an ast type expression the same way it reads in
// source (e.g. "ports.MCPServerStore", "*ChatService", "VisionConfig") --
// types.ExprString works on bare syntax, no type-checking required.
func exprTypeString(e ast.Expr) string { return types.ExprString(e) }

// parsePackageDir parses every non-test .go file in dir as one combined
// set of declarations (ast.Package.Files), used for both
// internal/bootstrap and internal/application.
func parsePackageDir(t *testing.T, dir string) map[string]*ast.File {
	t.Helper()
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, dir, func(info fs.FileInfo) bool {
		return !strings.HasSuffix(info.Name(), "_test.go")
	}, 0)
	if err != nil {
		t.Fatalf("parsing %s: %v", dir, err)
	}
	for _, pkg := range pkgs {
		return pkg.Files
	}
	t.Fatalf("found no package in %s", dir)
	return nil
}

// discoverDecryptingWrappers scans internal/bootstrap's own source for
// every `func NewDecrypting*(store ports.X, ...)` constructor and returns
// a map from the port type it wraps ("ports.X") to the constructor name.
func discoverDecryptingWrappers(t *testing.T) map[string]decryptingWrapper {
	t.Helper()
	wrappers := map[string]decryptingWrapper{}
	for _, f := range parsePackageDir(t, ".") {
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !strings.HasPrefix(fn.Name.Name, "NewDecrypting") {
				continue
			}
			if fn.Type.Params == nil || len(fn.Type.Params.List) == 0 {
				continue
			}
			portType := exprTypeString(fn.Type.Params.List[0].Type)
			wrappers[portType] = fn.Name.Name
		}
	}
	if len(wrappers) == 0 {
		t.Fatal("found no bootstrap.NewDecrypting* constructors -- did the package move?")
	}
	return wrappers
}

// appSignatures holds everything this test needs from internal/application's
// own source: free-function and method parameter types (for matching a
// call site's argument positions) and struct field types (for a config
// struct like VisionConfig passed as one argument).
type appSignatures struct {
	funcParams   map[string][]string          // funcName -> param types
	funcReturn   map[string]string            // funcName -> first result type, "*" stripped
	methodParams map[string][]string          // "ReceiverType.Method" -> param types
	structFields map[string]map[string]string // structName -> fieldName -> field type
}

func discoverAppSignatures(t *testing.T) appSignatures {
	t.Helper()
	sig := appSignatures{
		funcParams:   map[string][]string{},
		funcReturn:   map[string]string{},
		methodParams: map[string][]string{},
		structFields: map[string]map[string]string{},
	}
	for _, f := range parsePackageDir(t, "../application") {
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				recordFuncOrMethodSignature(&sig, d)
			case *ast.GenDecl:
				recordStructFields(&sig, d)
			}
		}
	}
	return sig
}

// recordFuncOrMethodSignature records one top-level func's or method's
// parameter types (and, for a free function, its first result type) into
// sig -- split out of discoverAppSignatures to keep that function's own
// cognitive complexity down.
func recordFuncOrMethodSignature(sig *appSignatures, d *ast.FuncDecl) {
	params := paramTypes(d.Type.Params)
	if d.Recv == nil {
		sig.funcParams[d.Name.Name] = params
		if d.Type.Results != nil && len(d.Type.Results.List) > 0 {
			sig.funcReturn[d.Name.Name] = strings.TrimPrefix(exprTypeString(d.Type.Results.List[0].Type), "*")
		}
		return
	}
	recvType := strings.TrimPrefix(exprTypeString(d.Recv.List[0].Type), "*")
	sig.methodParams[recvType+"."+d.Name.Name] = params
}

// recordStructFields records every struct type declared in d (e.g.
// VisionConfig) and its field->type map into sig -- split out of
// discoverAppSignatures for the same reason as recordFuncOrMethodSignature.
func recordStructFields(sig *appSignatures, d *ast.GenDecl) {
	for _, spec := range d.Specs {
		ts, ok := spec.(*ast.TypeSpec)
		if !ok {
			continue
		}
		st, ok := ts.Type.(*ast.StructType)
		if !ok || st.Fields == nil {
			continue
		}
		fields := map[string]string{}
		for _, field := range st.Fields.List {
			ft := exprTypeString(field.Type)
			for _, name := range field.Names {
				fields[name.Name] = ft
			}
		}
		sig.structFields[ts.Name.Name] = fields
	}
}

func paramTypes(fl *ast.FieldList) []string {
	if fl == nil {
		return nil
	}
	var out []string
	for _, field := range fl.List {
		t := exprTypeString(field.Type)
		n := len(field.Names)
		if n == 0 {
			n = 1
		}
		for i := 0; i < n; i++ {
			out = append(out, t)
		}
	}
	return out
}

// violation is one place main.go passes a value into a sensitive
// constructor/method/struct-field slot without it tracing back to the
// matching bootstrap.NewDecrypting* wrapper.
type violation struct {
	where  string // human-readable call site description
	detail string
}

// wiringChecker walks cmd/search/main.go, tracking which local variables
// originated from a bootstrap.NewDecrypting* call (or from an
// application.New*Service call, so a later method call on that variable
// can be matched back to its receiver type) and flags any sensitive
// argument that doesn't trace back to the wrapper its parameter type
// requires.
type wiringChecker struct {
	wrappers   map[string]decryptingWrapper // port type -> constructor name
	sig        appSignatures
	varOrigin  map[string]string // var name -> constructor name it was assigned from (e.g. "NewDecryptingMCPServerStore")
	varType    map[string]string // var name -> application struct type it was assigned from (e.g. "ChatService")
	violations []violation
}

func (c *wiringChecker) recordAssignments(file *ast.File) {
	ast.Inspect(file, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok {
			return true
		}
		varName, pkgName, selName, ok := assignmentCallInfo(as)
		if !ok {
			return true
		}
		switch pkgName {
		case "bootstrap":
			if strings.HasPrefix(selName, "NewDecrypting") {
				c.varOrigin[varName] = selName
			}
		case "application":
			if ret, ok := c.sig.funcReturn[selName]; ok {
				c.varType[varName] = ret
			}
		}
		return true
	})
}

// assignmentCallInfo reports the shape `varName := pkgName.selName(...)` for
// a single-value, single-target assignment statement, or ok=false if as
// isn't exactly that shape -- split out of recordAssignments to keep that
// function's own cognitive complexity down.
func assignmentCallInfo(as *ast.AssignStmt) (varName, pkgName, selName string, ok bool) {
	if len(as.Lhs) != 1 || len(as.Rhs) != 1 {
		return "", "", "", false
	}
	lhs, ok := as.Lhs[0].(*ast.Ident)
	if !ok {
		return "", "", "", false
	}
	call, ok := as.Rhs[0].(*ast.CallExpr)
	if !ok {
		return "", "", "", false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", "", "", false
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok {
		return "", "", "", false
	}
	return lhs.Name, pkg.Name, sel.Sel.Name, true
}

// checkArg reports a violation unless expr is either an inline call to the
// exact wrapper constructor wantWrapper requires, or a variable whose
// recorded origin is that same constructor.
func (c *wiringChecker) checkArg(where string, expr ast.Expr, wantWrapper string) {
	switch v := expr.(type) {
	case *ast.Ident:
		origin := c.varOrigin[v.Name]
		if origin != wantWrapper {
			if origin == "" {
				origin = "not a bootstrap.NewDecrypting* result"
			}
			c.violations = append(c.violations, violation{
				where:  where,
				detail: "variable `" + v.Name + "` expected from bootstrap." + wantWrapper + "(...), but " + origin,
			})
		}
	case *ast.CallExpr:
		sel, ok := v.Fun.(*ast.SelectorExpr)
		if !ok {
			c.violations = append(c.violations, violation{where: where, detail: "unexpected call expression, not bootstrap." + wantWrapper})
			return
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok || pkg.Name != "bootstrap" || sel.Sel.Name != wantWrapper {
			c.violations = append(c.violations, violation{where: where, detail: "inline call is not bootstrap." + wantWrapper})
		}
	default:
		c.violations = append(c.violations, violation{where: where, detail: "unexpected argument shape, expected bootstrap." + wantWrapper})
	}
}

// checkArgsAgainstParams walks one call's arguments against the parameter
// types discovered for whatever it's calling, flagging any argument whose
// parameter type is itself a sensitive port, or (for a config struct like
// VisionConfig) recursing into that struct literal's own sensitive fields.
func (c *wiringChecker) checkArgsAgainstParams(where string, args []ast.Expr, params []string) {
	for i, arg := range args {
		if i >= len(params) {
			break
		}
		paramType := params[i]
		if wrapper, ok := c.wrappers[paramType]; ok {
			c.checkArg(where, arg, wrapper)
			continue
		}
		// Not a directly sensitive parameter: check whether it's a config
		// struct (e.g. VisionConfig) carrying a sensitive field.
		if fields, ok := c.sig.structFields[structNameOf(paramType)]; ok {
			c.checkStructFieldArgs(where, arg, fields)
		}
	}
}

// structNameOf strips a qualified type string (e.g. "domain.ChatVisionSettings")
// down to its bare type name ("ChatVisionSettings"), matching how
// discoverAppSignatures keys appSignatures.structFields.
func structNameOf(paramType string) string {
	if idx := strings.LastIndex(paramType, "."); idx >= 0 {
		return paramType[idx+1:]
	}
	return paramType
}

// checkStructFieldArgs checks arg (expected to be a struct literal for a
// config type like VisionConfig) field by field, flagging any field whose
// type is itself a sensitive port -- split out of checkArgsAgainstParams to
// keep that function's own cognitive complexity down.
func (c *wiringChecker) checkStructFieldArgs(where string, arg ast.Expr, fields map[string]string) {
	lit, ok := arg.(*ast.CompositeLit)
	if !ok {
		return
	}
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok {
			continue
		}
		fieldType := fields[key.Name]
		if wrapper, ok := c.wrappers[fieldType]; ok {
			c.checkArg(where+" field "+key.Name, kv.Value, wrapper)
		}
	}
}

func (c *wiringChecker) walkCalls(file *ast.File) {
	ast.Inspect(file, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			c.checkCallSite(call)
		}
		return true
	})
}

// checkCallSite is walkCalls's per-call-expression body, split out to keep
// walkCalls itself (an ast.Inspect closure, already one nesting level deep)
// under the cognitive complexity limit. Matches either an
// "application.Func(...)" call or a "<var>.Method(...)" call whose
// receiver's type was recorded by recordAssignments, and forwards its
// arguments to checkArgsAgainstParams when a matching signature is known.
func (c *wiringChecker) checkCallSite(call *ast.CallExpr) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return
	}
	xIdent, ok := sel.X.(*ast.Ident)
	if !ok {
		return
	}
	if xIdent.Name == "application" {
		if params, ok := c.sig.funcParams[sel.Sel.Name]; ok {
			c.checkArgsAgainstParams("application."+sel.Sel.Name+"(...)", call.Args, params)
		}
		return
	}
	recvType, ok := c.varType[xIdent.Name]
	if !ok {
		return
	}
	if params, ok := c.sig.methodParams[recvType+"."+sel.Sel.Name]; ok {
		c.checkArgsAgainstParams(xIdent.Name+"."+sel.Sel.Name+"(...)", call.Args, params)
	}
}

// TestMainWiresDecryptingStoresNotBareRepo is the guard test described in
// the package-level doc comment above.
func TestMainWiresDecryptingStoresNotBareRepo(t *testing.T) {
	wrappers := discoverDecryptingWrappers(t)
	sig := discoverAppSignatures(t)

	mainPath := filepath.Join("..", "..", "cmd", "search", "main.go")
	fset := token.NewFileSet()
	mainFile, err := parser.ParseFile(fset, mainPath, nil, 0)
	if err != nil {
		t.Fatalf("parsing %s: %v", mainPath, err)
	}

	checker := &wiringChecker{
		wrappers:  wrappers,
		sig:       sig,
		varOrigin: map[string]string{},
		varType:   map[string]string{},
	}
	checker.recordAssignments(mainFile)
	checker.walkCalls(mainFile)

	if len(checker.violations) == 0 {
		return
	}
	sort.Slice(checker.violations, func(i, j int) bool {
		return checker.violations[i].where < checker.violations[j].where
	})
	var msgs []string
	for _, v := range checker.violations {
		msgs = append(msgs, v.where+": "+v.detail)
	}
	t.Errorf("%s wires a sensitive store without going through its bootstrap.NewDecrypting* wrapper:\n  %s",
		mainPath, strings.Join(msgs, "\n  "))
}
