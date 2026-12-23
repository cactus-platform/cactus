package goanalyzer

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"reflect"
	"strconv"
	"strings"

	"github.com/cactus-platform/cactus/build/lookup"
)

// structs returns the struct types declared in the package at dir, by name.
func structs(fsys fs.FS, dir string) map[string]*ast.StructType {
	out := map[string]*ast.StructType{}
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() || path.Ext(e.Name()) != ".go" || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		src, err := fs.ReadFile(fsys, path.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), e.Name(), src, parser.SkipObjectResolution)
		if err != nil {
			continue // reported when that file is analyzed
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, s := range gen.Specs {
				if t, ok := s.(*ast.TypeSpec); ok {
					if st, ok := t.Type.(*ast.StructType); ok {
						out[t.Name.Name] = st
					}
				}
			}
		}
	}
	return out
}

// arguments describes the input of a function: the JSON fields of its struct.
// Other inputs (a map, a type of another package) have no fields to name.
func arguments(fn *ast.FuncType, siblings func() map[string]*ast.StructType) []lookup.Param {
	params := types(fn.Params)
	if len(params) < 2 {
		return nil
	}
	t := params[1]
	if star, ok := t.(*ast.StarExpr); ok {
		t = star.X
	}
	st, ok := t.(*ast.StructType)
	if !ok {
		ident, isIdent := t.(*ast.Ident)
		if !isIdent {
			return nil
		}
		if st = siblings()[ident.Name]; st == nil {
			return nil
		}
	}
	var out []lookup.Param
	for _, f := range st.Fields.List {
		tag := ""
		if f.Tag != nil {
			if raw, err := strconv.Unquote(f.Tag.Value); err == nil {
				tag = reflect.StructTag(raw).Get("json")
			}
		}
		if tag == "-" {
			continue
		}
		name, options, _ := strings.Cut(tag, ",")
		_, pointer := f.Type.(*ast.StarExpr)
		optional := pointer || strings.Contains(options, "omitempty") || strings.Contains(options, "omitzero")
		for _, ident := range f.Names { // embedded fields have none
			if !ident.IsExported() {
				continue
			}
			p := lookup.Param{Name: name, Type: typeName(f.Type), Required: !optional}
			if name == "" {
				p.Name = ident.Name
			}
			out = append(out, p)
		}
	}
	return out
}

func typeName(t ast.Expr) string {
	switch t := t.(type) {
	case *ast.StarExpr:
		return typeName(t.X)
	case *ast.ArrayType:
		if elem, ok := t.Elt.(*ast.Ident); ok && t.Len == nil && (elem.Name == "byte" || elem.Name == "uint8") {
			return "string" // encoding/json reads bytes from base64
		}
		return "array"
	case *ast.MapType, *ast.StructType:
		return "object"
	case *ast.InterfaceType:
		return "any"
	case *ast.Ident:
		switch t.Name {
		case "string":
			return "string"
		case "bool":
			return "bool"
		case "any":
			return "any"
		case "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64",
			"float32", "float64", "byte", "rune":
			return "number"
		}
		return "object"
	}
	return "any"
}
