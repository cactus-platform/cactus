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
// More lines say what else starts it than one route:
//
//	//cactus:function retries=5 on_error=queue:alerts,Refund
//	//cactus:http POST /{id}
//	//cactus:cron 0 3 * * * Europe/Paris
//	//cactus:queue mail
//	//cactus:webhook github GITHUB_SECRET
//
// The methods of a type with a //cactus:controller comment are functions too, with the
// options of the type as defaults:
//
//	//cactus:controller prefix=admin visibility=private
//	type Admin struct{}
//
//	//cactus:function
//	func (Admin) List(context.Context) ([]string, error)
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

// ControllerDirective marks a type whose methods are functions.
const ControllerDirective = "//cactus:controller"

// The directives of triggers, one for each.
const (
	httpDirective    = "//cactus:http"
	cronDirective    = "//cactus:cron"
	queueDirective   = "//cactus:queue"
	webhookDirective = "//cactus:webhook"
)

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
	var sources []string
	a := analysis{seen: map[string]string{}}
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
		a.file(strings.TrimPrefix(strings.TrimPrefix(p, root), "/"), src,
			func() map[string]*ast.StructType { return structs(fsys, path.Dir(p)) })
		return nil
	})
	if err == nil {
		a.controllers()
		a.res.Modules = modules(fsys, root, sources)
	}
	return a.res, err
}

// ignored mirrors the directories the go tool does not build, plus nested modules.
func ignored(fsys fs.FS, p, name string) bool {
	if name == "vendor" || name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
		return true
	}
	_, err := fs.Stat(fsys, path.Join(p, "go.mod"))
	return err == nil
}

// analysis is what the files say so far. The methods of a type may be in any file of its
// package, so they are put together at the end.
type analysis struct {
	res     lookup.Result
	seen    map[string]string // lower case name -> file
	types   []declaredType
	methods []method
}

type declaredType struct {
	dir string
	of  lookup.Controller
}

type method struct {
	dir, receiver string
	spec          lookup.Spec
}

func (a *analysis) fail(code, file string, line int, format string, args ...any) {
	a.res.Diagnostics = append(a.res.Diagnostics, diagnostic(code, fmt.Sprintf(format, args...), file, line))
}

// free reports a name that something else has.
func (a *analysis) free(what, name, key, rel string, line int) bool {
	key = strings.ToLower(key)
	if other := a.seen[key]; other != "" {
		a.fail("GO008", rel, line, "%s %s is also declared in %s", what, name, other)
		return false
	}
	a.seen[key] = rel
	return true
}

func (a *analysis) file(rel string, src []byte, siblings func() map[string]*ast.StructType) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, rel, src, parser.ParseComments)
	if err != nil {
		a.fail("GO001", rel, 0, "syntax error: %v", err)
		return
	}
	read := map[*ast.CommentGroup]bool{} // the comments that declare something
	for _, decl := range file.Decls {
		switch decl := decl.(type) {
		case *ast.FuncDecl:
			if _, ok := directive(decl.Doc, Directive); ok {
				read[decl.Doc] = true
				a.function(file, decl, rel, fset.Position(decl.Pos()).Line, siblings)
			}
		case *ast.GenDecl:
			for _, spec := range decl.Specs {
				t, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				doc := t.Doc
				if doc == nil && len(decl.Specs) == 1 {
					doc = decl.Doc
				}
				if options, ok := directive(doc, ControllerDirective); ok {
					read[doc] = true
					a.controller(file, t, doc, options, rel, fset.Position(t.Pos()).Line)
				}
			}
		}
	}
	for _, group := range file.Comments {
		for _, c := range group.List {
			if strings.HasPrefix(c.Text, "//cactus:") && !read[group] {
				word, _, _ := strings.Cut(c.Text, " ")
				a.fail("GO012", rel, fset.Position(c.Pos()).Line,
					"%s declares nothing here: a function starts with %s right above it, a type with %s", word, Directive, ControllerDirective)
				break
			}
		}
	}
}

// place reports what cannot be used from the generated program.
func (a *analysis) place(file *ast.File, name, rel string, line int) bool {
	switch {
	case file.Name.Name == "main":
		a.fail("GO002", rel, line, "%s is in package main, which cannot be imported; move it to another package", name)
	case !importable(path.Dir(rel)):
		a.fail("GO003", rel, line, "%s is in an internal package that is not visible from the module root", name)
	default:
		return true
	}
	return false
}

func (a *analysis) controller(file *ast.File, t *ast.TypeSpec, doc *ast.CommentGroup, text, rel string, line int) {
	name := t.Name.Name
	if !a.place(file, name, rel, line) {
		return
	}
	switch _, isInterface := t.Type.(*ast.InterfaceType); {
	case !t.Name.IsExported():
		a.fail("GO005", rel, line, "%s must be exported", name)
		return
	case t.TypeParams != nil:
		a.fail("GO006", rel, line, "%s must not be generic", name)
		return
	case isInterface:
		a.fail("GO004", rel, line, "%s is an interface; the methods of a struct can be functions", name)
		return
	}
	d, err := controllerSpec(text, doc)
	if err != nil {
		a.fail("GO009", rel, line, "%s: %v", name, err)
		// Its methods are not to blame.
	}
	if d.Attributes, err = attributes(doc); err != nil {
		a.fail("GO010", rel, line, "%s: %v", name, err)
	}
	if d.Prefix == "" {
		d.Prefix = strings.ToLower(name)
	}
	d.File, d.Line = rel, line
	if a.free("controller", name, name+".", rel, line) {
		a.types = append(a.types, declaredType{dir: path.Dir(rel), of: lookup.Controller{Name: name, Defaults: d}})
	}
}

// controllers gives the methods to their types.
func (a *analysis) controllers() {
	for _, t := range a.types {
		for i, m := range a.methods {
			if m.dir == t.dir && m.receiver == t.of.Name {
				t.of.Children = append(t.of.Children, m.spec)
				a.methods[i].receiver = ""
			}
		}
		if d := t.of.Defaults; len(t.of.Children) == 0 {
			a.res.Diagnostics = append(a.res.Diagnostics, lookup.Diagnostic{
				Severity: lookup.SeverityWarning, Code: "GO013", File: d.File, Line: d.Line,
				Message: fmt.Sprintf("%s has no method with a %s comment, so nothing of it is deployed", t.of.Name, Directive),
			})
		}
		a.res.Diagnostics = append(a.res.Diagnostics, t.of.Inherit()...)
		a.res.Controllers = append(a.res.Controllers, t.of)
	}
	for _, m := range a.methods {
		if m.receiver != "" {
			a.fail("GO004", m.spec.File, m.spec.Line, "%s is a method, and its type is not declared: put %s above the type %s", m.spec.Name, ControllerDirective, m.receiver)
		}
	}
}

func (a *analysis) function(file *ast.File, fn *ast.FuncDecl, rel string, line int, siblings func() map[string]*ast.StructType) {
	receiver := Receiver(fn)
	name := fn.Name.Name
	if receiver != "" {
		name = receiver + "." + name
	}
	if !a.place(file, name, rel, line) {
		return
	}
	switch {
	case !fn.Name.IsExported():
		a.fail("GO005", rel, line, "%s must be exported", name)
	case fn.Type.TypeParams != nil:
		a.fail("GO006", rel, line, "%s must not be generic", name)
	case !IsHandler(file, fn.Type) && !validSignature(file, fn.Type) && !IsSocket(file, fn.Type):
		a.fail("GO007", rel, line, "%s must be func(context.Context[, In]) (Out, error) or func(http.ResponseWriter, *http.Request)", name)
	default:
		spec, err := buildSpec(fn.Doc, IsHandler(file, fn.Type))
		if err != nil {
			a.fail("GO009", rel, line, "%s: %v", name, err)
			return
		}
		socket := spec.Entries[0].Kind == "websocket"
		if spec.Stateful != IsSocket(file, fn.Type) || socket && IsHandler(file, fn.Type) {
			a.fail("GO011", rel, line, "%s: a function with websocket=true is func(context.Context[, In]) (Out, error), and func(context.Context, Socket) error with stateful=true as well", name)
			return
		}
		if spec.Attributes, err = attributes(fn.Doc); err != nil {
			a.fail("GO010", rel, line, "%s: %v", name, err)
			return
		}
		if !a.free("function", name, name, rel, line) {
			return
		}
		spec.Description = strings.TrimSpace(fn.Doc.Text())
		spec.Name, spec.File, spec.Line = name, rel, line
		if socket {
			spec.Args = []lookup.Param{} // its input is not the caller's
		} else if !IsHandler(file, fn.Type) {
			spec.Args = arguments(fn.Type, siblings)
		}
		if receiver != "" {
			a.methods = append(a.methods, method{dir: path.Dir(rel), receiver: receiver, spec: spec})
			return
		}
		a.res.Controllers = append(a.res.Controllers, lookup.Controller{Children: []lookup.Spec{spec}})
	}
}

// Receiver is the name of the type that fn is a method of, empty for a function.
func Receiver(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return ""
	}
	t := fn.Recv.List[0].Type
	if star, ok := t.(*ast.StarExpr); ok {
		t = star.X
	}
	switch x := t.(type) { // the receiver of a generic type has arguments
	case *ast.IndexExpr:
		t = x.X
	case *ast.IndexListExpr:
		t = x.X
	}
	if ident, ok := t.(*ast.Ident); ok {
		return ident.Name
	}
	return "?"
}

func diagnostic(code, message, file string, line int) lookup.Diagnostic {
	return lookup.Diagnostic{Severity: lookup.SeverityError, Code: code, Message: message, File: file, Line: line}
}

// directive returns what follows a directive in a comment.
func directive(doc *ast.CommentGroup, name string) (string, bool) {
	if found := directives(doc, name); len(found) > 0 {
		return found[0], true
	}
	return "", false
}

func directives(doc *ast.CommentGroup, name string) []string {
	var out []string
	if doc == nil {
		return nil
	}
	for _, c := range doc.List {
		rest, ok := strings.CutPrefix(c.Text, name)
		if ok && (rest == "" || rest[0] == ' ' || rest[0] == '\t') {
			out = append(out, rest)
		}
	}
	return out
}

// known refuses a directive that means nothing where it is.
func known(doc *ast.CommentGroup, names ...string) error {
	for _, c := range doc.List {
		if !strings.HasPrefix(c.Text, "//cactus:") {
			continue
		}
		if word := strings.Fields(c.Text)[0]; !slices.Contains(names, word) {
			return fmt.Errorf("%s has no meaning here", word)
		}
	}
	return nil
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

// buildSpec reads the comment of a function.
func buildSpec(doc *ast.CommentGroup, raw bool) (lookup.Spec, error) {
	var spec lookup.Spec
	if err := known(doc, Directive, AttributeDirective, httpDirective, cronDirective, queueDirective, webhookDirective); err != nil {
		return spec, err
	}
	method, route := "", ""
	socket := false
	text, _ := directive(doc, Directive)
	err := options(text, func(key, value string) error {
		var err error
		switch key {
		case "method":
			method, err = httpMethod(value)
		case "path":
			route = value
		case "websocket":
			socket, err = boolean(value)
		case "stateful":
			spec.Stateful, err = boolean(value)
		case "workflow":
			var on bool
			if on, err = boolean(value); on {
				spec.Workflow = &lookup.Workflow{Code: true}
			}
		case "cache":
			spec.Cache = value
		case "vary":
			spec.Vary = strings.Split(value, ",")
		case "id":
			spec.ID = value
		case "renamed_from":
			spec.RenamedFrom = value
		case "prefix":
			return fmt.Errorf("option \"prefix\" is for a type with %s", ControllerDirective)
		default:
			return shared(&spec, key, value)
		}
		return err
	})
	if err != nil {
		return spec, err
	}
	if spec.Entries, err = triggers(doc); err != nil {
		return spec, err
	}
	if spec.Stateful && !socket {
		return spec, fmt.Errorf("stateful=true is for WebSockets: add websocket=true")
	}
	if socket {
		if method != "" || len(spec.Entries) > 0 {
			return spec, fmt.Errorf("a WebSocket has a path, and no method or other triggers")
		}
		spec.Entries = []lookup.Binding{{Kind: "websocket", Params: map[string]string{"path": or(route, "/")}}}
		return spec, nil
	}
	if len(spec.Entries) > 0 && (method != "" || route != "") {
		return spec, fmt.Errorf("use either method and path, or %s lines", httpDirective)
	}
	if len(spec.Entries) == 0 {
		first, all := "GET", "/"
		if raw {
			first, all = "ANY", "/{path...}"
		} else if spec.Workflow != nil {
			first = "POST"
		}
		spec.Entries = []lookup.Binding{{Kind: "http", Params: map[string]string{"method": or(method, first), "path": or(route, all)}}}
	}
	for _, e := range spec.Entries {
		if raw && e.Kind == "http" {
			e.Params["request"] = "raw"
		}
	}
	return spec, nil
}

// controllerSpec reads the comment of a type: defaults for its methods.
func controllerSpec(text string, doc *ast.CommentGroup) (lookup.Spec, error) {
	var spec lookup.Spec
	if err := known(doc, ControllerDirective, AttributeDirective); err != nil {
		return spec, err
	}
	return spec, options(text, func(key, value string) error {
		switch key {
		case "prefix":
			spec.Prefix = value
			return nil
		case "method", "path", "websocket", "stateful", "workflow", "cache", "vary", "id", "renamed_from":
			return fmt.Errorf("option %q is about one function, not about its type", key)
		}
		return shared(&spec, key, value)
	})
}

func options(text string, set func(key, value string) error) error {
	for _, field := range strings.Fields(text) {
		key, value, ok := strings.Cut(field, "=")
		if !ok || value == "" && key != "on_success" && key != "on_error" { // which may go nowhere, unlike those of the type
			return fmt.Errorf("option %q is not key=value", field)
		}
		if err := set(key, value); err != nil {
			return err
		}
	}
	return nil
}

// shared reads what a type can say as well as a function.
func shared(spec *lookup.Spec, key, value string) error {
	var err error
	switch key {
	case "memory":
		spec.Resources.Memory = value
	case "cpu":
		spec.Resources.CPU = value
	case "timeout":
		spec.Resources.Timeout = value
	case "max_concurrency":
		spec.Resources.MaxConcurrency, err = number(key, value)
	case "warm":
		spec.Warm, err = number(key, value)
		spec.WarmDeclared = true
	case "retries":
		var n int
		n, err = number(key, value)
		spec.Retries = &n
	case "on_success":
		spec.OnSuccess, err = destinations(value)
	case "on_error":
		spec.OnError, err = destinations(value)
	case "visibility":
		spec.Visibility = strings.Split(value, ",")
	case "scopes":
		spec.Scopes = strings.Split(value, ",")
	case "network":
		spec.Network = value
	case "isolation":
		spec.Isolation = value
	default:
		return fmt.Errorf("unknown option %q", key)
	}
	return err
}

func number(key, value string) (int, error) {
	n, err := strconv.Atoi(value)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("option %q needs a number", key)
	}
	return n, nil
}

func boolean(value string) (bool, error) {
	if value != "true" && value != "false" {
		return false, fmt.Errorf("%q must be true or false", value)
	}
	return value == "true", nil
}

func httpMethod(value string) (string, error) {
	method := strings.ToUpper(value)
	if !slices.Contains(methods, method) {
		return "", fmt.Errorf("unknown method %q", value)
	}
	return method, nil
}

func or(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// destinations reads queue:alerts,Refund: queues, and functions by their names.
func destinations(value string) ([]lookup.Binding, error) {
	out := []lookup.Binding{}
	if value == "" {
		return out, nil
	}
	for _, d := range strings.Split(value, ",") {
		kind, name := "function", d
		if q, ok := strings.CutPrefix(d, "queue:"); ok {
			kind, name = "queue", q
		}
		if name == "" || strings.Contains(name, ":") {
			return nil, fmt.Errorf("%q is neither a function nor queue:name", d)
		}
		out = append(out, lookup.Binding{Kind: kind, Params: map[string]string{"name": name}})
	}
	return out, nil
}

// triggers reads the lines that say what starts a function, in their order.
func triggers(doc *ast.CommentGroup) ([]lookup.Binding, error) {
	var out []lookup.Binding
	for _, c := range doc.List {
		if !strings.HasPrefix(c.Text, "//cactus:") {
			continue
		}
		words := strings.Fields(c.Text)
		given := words[1:]
		switch words[0] {
		case httpDirective:
			if len(given) < 1 || len(given) > 2 {
				return nil, fmt.Errorf("a route is a method and a path: %s POST /{id}", httpDirective)
			}
			method, err := httpMethod(given[0])
			if err != nil {
				return nil, err
			}
			route := "/"
			if len(given) == 2 {
				route = given[1]
			}
			out = append(out, lookup.Binding{Kind: "http", Params: map[string]string{"method": method, "path": route}})
		case cronDirective:
			fields := 5
			if len(given) > 0 && given[0][0] == '@' {
				fields = 1
			}
			if len(given) < fields || len(given) > fields+1 {
				return nil, fmt.Errorf("a schedule has five fields or is a word such as @daily, and may have a time zone: %s 0 3 * * * Europe/Paris", cronDirective)
			}
			params := map[string]string{"schedule": strings.Join(given[:fields], " ")}
			if len(given) > fields {
				params["timezone"] = given[fields]
			}
			out = append(out, lookup.Binding{Kind: "cron", Params: params})
		case queueDirective:
			if len(given) != 1 {
				return nil, fmt.Errorf("a queue has one name: %s mail", queueDirective)
			}
			out = append(out, lookup.Binding{Kind: "queue", Params: map[string]string{"name": given[0]}})
		case webhookDirective:
			if len(given) < 2 || len(given) > 3 {
				return nil, fmt.Errorf("a webhook is who sends it, the variable with the secret and maybe a path: %s github GITHUB_SECRET /", webhookDirective)
			}
			out = append(out, lookup.Binding{Kind: "webhook", Params: map[string]string{"provider": given[0], "secret": given[1], "path": append(given, "/")[2]}})
		}
	}
	return out, nil
}
