// Package goanalyzer is the Go lookup.Analyzer. It parses the source with
// go/parser; user code is never compiled or run.
//
// A function is declared with a directive in its doc comment:
//
//	//cactus:function method=POST path=/{id} memory=128Mi
//	func Create(ctx context.Context, in Order) (Receipt, error)
//
// The signature is func(context.Context[, In]) (Out, error), or that of an
// http.HandlerFunc, which receives the request itself and by default serves
// every method and path below the function's name:
//
//	//cactus:function
//	func API(w http.ResponseWriter, r *http.Request)
//
// With websocket=true the function takes a cactuskit.SocketEvent, or a type like it.
// With stateful=true as well it is func(context.Context, Socket) error.
package goanalyzer

import (
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/cactus-platform/cactus/build/lookup"
)

// Directive marks a function in Go source.
const Directive = "//cactus:function"

// AttributeDirective sets one attribute of a function, by its path:
//
//	//cactus:attribute example.v1.title=Any text, up to the end of the line
const AttributeDirective = "//cactus:attribute"

// Analyzer implements lookup.Analyzer for Go.
type Analyzer struct{}

var _ lookup.Analyzer = Analyzer{}

// Language implements lookup.Analyzer.
func (Analyzer) Language() string { return "go" }

var methods = []string{"ANY", "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}

// Analyze implements lookup.Analyzer. Spec.File is relative to root.
func (Analyzer) Analyze(ctx context.Context, fsys fs.FS, root string) (lookup.Result, error) {
	if root == "" {
		root = "."
	}
	var res lookup.Result
	var sources []string
	seen := map[string]string{}
	err := fs.WalkDir(fsys, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && ignored(fsys, p, d.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		name := d.Name()
		if path.Ext(name) == ".go" {
			sources = append(sources, strings.TrimPrefix(strings.TrimPrefix(p, root), "/"))
		}
		if path.Ext(name) != ".go" || strings.HasSuffix(name, "_test.go") ||
			strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".") {
			return nil
		}
		src, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		analyzeFile(strings.TrimPrefix(strings.TrimPrefix(p, root), "/"), src,
			func() map[string]*ast.StructType { return structs(fsys, path.Dir(p)) }, seen, &res)
		return nil
	})
	if err == nil {
		res.Modules = modules(fsys, root, sources)
	}
	return res, err
}

// ignored mirrors the directories the go tool does not build, plus nested modules.
func ignored(fsys fs.FS, p, name string) bool {
	if name == "vendor" || name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
		return true
	}
	_, err := fs.Stat(fsys, path.Join(p, "go.mod"))
	return err == nil
}

func analyzeFile(rel string, src []byte, siblings func() map[string]*ast.StructType, seen map[string]string, res *lookup.Result) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, rel, src, parser.ParseComments)
	if err != nil {
		res.Diagnostics = append(res.Diagnostics, diagnostic("GO001", "syntax error: "+err.Error(), rel, 0))
		return
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		options, ok := directive(fn.Doc)
		if !ok {
			continue
		}
		line := fset.Position(fn.Pos()).Line
		fail := func(code, format string, args ...any) {
			res.Diagnostics = append(res.Diagnostics, diagnostic(code, fmt.Sprintf(format, args...), rel, line))
		}
		name := fn.Name.Name
		switch {
		case file.Name.Name == "main":
			fail("GO002", "%s is in package main, which cannot be imported; move it to another package", name)
		case !importable(path.Dir(rel)):
			fail("GO003", "%s is in an internal package that is not visible from the module root", name)
		case fn.Recv != nil:
			fail("GO004", "%s is a method; only functions are supported", name)
		case !fn.Name.IsExported():
			fail("GO005", "%s must be exported", name)
		case fn.Type.TypeParams != nil:
			fail("GO006", "%s must not be generic", name)
		case !IsHandler(file, fn.Type) && !validSignature(file, fn.Type) && !IsSocket(file, fn.Type):
			fail("GO007", "%s must be func(context.Context[, In]) (Out, error) or func(http.ResponseWriter, *http.Request)", name)
		case seen[strings.ToLower(name)] != "":
			fail("GO008", "function %s is also declared in %s", name, seen[strings.ToLower(name)])
		default:
			spec, err := buildSpec(options, IsHandler(file, fn.Type))
			if err != nil {
				fail("GO009", "%s: %v", name, err)
				continue
			}
			socket := spec.Entries[0].Kind == "websocket"
			if spec.Stateful != IsSocket(file, fn.Type) || socket && IsHandler(file, fn.Type) {
				fail("GO011", "%s: a function with websocket=true is func(context.Context[, In]) (Out, error), and func(context.Context, Socket) error with stateful=true as well", name)
				continue
			}
			if spec.Attributes, err = attributes(fn.Doc); err != nil {
				fail("GO010", "%s: %v", name, err)
				continue
			}
			spec.Description = strings.TrimSpace(fn.Doc.Text())
			seen[strings.ToLower(name)] = rel
			spec.Name, spec.File, spec.Line = name, rel, line
			if socket {
				spec.Args = []lookup.Param{} // its input is not the caller's
			} else if !IsHandler(file, fn.Type) {
				spec.Args = arguments(fn.Type, siblings)
			}
			res.Controllers = append(res.Controllers, lookup.Controller{Children: []lookup.Spec{spec}})
		}
	}
}

func diagnostic(code, message, file string, line int) lookup.Diagnostic {
	return lookup.Diagnostic{Severity: lookup.SeverityError, Code: code, Message: message, File: file, Line: line}
}

func directive(doc *ast.CommentGroup) (string, bool) {
	if doc == nil {
		return "", false
	}
	for _, c := range doc.List {
		rest, ok := strings.CutPrefix(c.Text, Directive)
		if ok && (rest == "" || rest[0] == ' ' || rest[0] == '\t') {
			return rest, true
		}
	}
	return "", false
}

// attributes reads the attribute directives of a function.
func attributes(doc *ast.CommentGroup) (map[string]any, error) {
	var out map[string]any
	for _, c := range doc.List {
		rest, ok := strings.CutPrefix(c.Text, AttributeDirective)
		if !ok || (rest != "" && rest[0] != ' ' && rest[0] != '\t') {
			continue
		}
		path, text, ok := strings.Cut(strings.TrimSpace(rest), "=")
		if !ok || path == "" || strings.ContainsAny(path, " \t") {
			return nil, fmt.Errorf("attribute %q is not path=value", strings.TrimSpace(rest))
		}
		value := attribute(text)
		if other, dup := out[path]; dup && other != value {
			return nil, fmt.Errorf("attribute %s has two values: %v and %v", path, other, value)
		}
		if out == nil {
			out = map[string]any{}
		}
		out[path] = value
	}
	return out, nil
}

// attribute reads true, false and numbers as such, anything else as text.
func attribute(text string) any {
	if text == "true" || text == "false" {
		return text == "true"
	}
	if json.Valid([]byte(text)) {
		if n, err := strconv.ParseFloat(text, 64); err == nil {
			return n
		}
	}
	return text
}

func importable(dir string) bool {
	parts := strings.Split(dir, "/")
	return !slices.Contains(parts[min(1, len(parts)):], "internal")
}

func validSignature(file *ast.File, t *ast.FuncType) bool {
	params, results := types(t.Params), types(t.Results)
	if len(params) < 1 || len(params) > 2 || len(results) != 2 {
		return false
	}
	if ident, ok := results[1].(*ast.Ident); !ok || ident.Name != "error" {
		return false
	}
	if len(params) == 2 {
		if _, variadic := params[1].(*ast.Ellipsis); variadic {
			return false
		}
	}
	return isContext(file, params[0])
}

// IsHandler reports whether t is the signature of an http.HandlerFunc.
func IsHandler(file *ast.File, t *ast.FuncType) bool {
	params := types(t.Params)
	if len(params) != 2 || len(types(t.Results)) != 0 {
		return false
	}
	pkg := importName(file, "net/http", "http")
	is := func(e ast.Expr, name string) bool {
		sel, ok := e.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != name {
			return false
		}
		x, ok := sel.X.(*ast.Ident)
		return ok && x.Name == pkg
	}
	star, ok := params[1].(*ast.StarExpr)
	return ok && is(params[0], "ResponseWriter") && is(star.X, "Request")
}

// IsSocket reports whether t is func(context.Context, Socket) error, whatever the
// second type is.
func IsSocket(file *ast.File, t *ast.FuncType) bool {
	params, results := types(t.Params), types(t.Results)
	if len(params) != 2 || len(results) != 1 {
		return false
	}
	ident, ok := results[0].(*ast.Ident)
	return ok && ident.Name == "error" && isContext(file, params[0])
}

func isContext(file *ast.File, e ast.Expr) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Context" {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == importName(file, "context", "context")
}

// importName is the identifier under which the file imports a package.
func importName(file *ast.File, importPath, base string) string {
	for _, imp := range file.Imports {
		if imp.Path.Value == strconv.Quote(importPath) {
			if imp.Name != nil {
				return imp.Name.Name
			}
			return base
		}
	}
	return ""
}

// types lists one type per parameter, expanding grouped names.
func types(fields *ast.FieldList) []ast.Expr {
	var out []ast.Expr
	if fields == nil {
		return out
	}
	for _, f := range fields.List {
		for range max(1, len(f.Names)) {
			out = append(out, f.Type)
		}
	}
	return out
}

func buildSpec(options string, raw bool) (lookup.Spec, error) {
	var spec lookup.Spec
	method, route := "GET", "/"
	if raw {
		method, route = "ANY", "/{path...}"
	}
	socket, methodGiven := false, false
	for _, field := range strings.Fields(options) {
		key, value, ok := strings.Cut(field, "=")
		if !ok || value == "" {
			return spec, fmt.Errorf("option %q is not key=value", field)
		}
		var err error
		switch key {
		case "method":
			method, methodGiven = strings.ToUpper(value), true
			if !slices.Contains(methods, method) {
				return spec, fmt.Errorf("unknown method %q", value)
			}
		case "path":
			route = value
		case "memory":
			spec.Resources.Memory = value
		case "cpu":
			spec.Resources.CPU = value
		case "timeout":
			spec.Resources.Timeout = value
		case "max_concurrency":
			spec.Resources.MaxConcurrency, err = strconv.Atoi(value)
		case "warm":
			spec.Warm, err = strconv.Atoi(value)
			spec.WarmDeclared = true
		case "websocket", "stateful":
			if value != "true" && value != "false" {
				return spec, fmt.Errorf("option %q must be true or false", key)
			}
			if key == "websocket" {
				socket = value == "true"
			} else {
				spec.Stateful = value == "true"
			}
		case "cache":
			spec.Cache = value
		case "vary":
			spec.Vary = strings.Split(value, ",")
		case "visibility":
			spec.Visibility = strings.Split(value, ",")
		case "scopes":
			spec.Scopes = strings.Split(value, ",")
		case "network":
			spec.Network = value
		case "isolation":
			spec.Isolation = value
		case "id":
			spec.ID = value
		case "renamed_from":
			spec.RenamedFrom = value
		default:
			return spec, fmt.Errorf("unknown option %q", key)
		}
		if err != nil {
			return spec, fmt.Errorf("option %q needs a number", key)
		}
	}
	if spec.Stateful && !socket {
		return spec, fmt.Errorf("stateful=true is for WebSockets: add websocket=true")
	}
	if socket {
		if methodGiven {
			return spec, fmt.Errorf("a WebSocket has a path and no method")
		}
		spec.Entries = []lookup.Binding{{Kind: "websocket", Params: map[string]string{"path": route}}}
		return spec, nil
	}
	params := map[string]string{"method": method, "path": route}
	if raw {
		params["request"] = "raw"
	}
	spec.Entries = []lookup.Binding{{Kind: "http", Params: params}}
	return spec, nil
}
