package golang

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/build/lookup/goanalyzer"
)

type shape int

const (
	shapeNoInput shape = iota // func(context.Context) (Out, error)
	shapeInput                // func(context.Context, In) (Out, error)
	shapeHandler              // func(http.ResponseWriter, *http.Request)
	shapeSocket               // func(context.Context, Socket) error
)

// name is that of a function on Cactus: Type.Method, or only Function.
func name(fn *ast.FuncDecl) string {
	if of := goanalyzer.Receiver(fn); of != "" {
		return of + "." + fn.Name.Name
	}
	return fn.Name.Name
}

// shapeOf finds which accepted signature the function has.
func shapeOf(spec lookup.Spec, source []byte) (shape, error) {
	file, err := parser.ParseFile(token.NewFileSet(), spec.File, source, 0)
	if err != nil {
		return 0, fmt.Errorf("go: parse %s: %w", spec.File, err)
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || name(fn) != spec.Name {
			continue
		}
		if goanalyzer.IsHandler(file, fn.Type) {
			return shapeHandler, nil
		}
		if goanalyzer.IsSocket(file, fn.Type) {
			return shapeSocket, nil
		}
		n := 0
		for _, f := range fn.Type.Params.List {
			n += max(1, len(f.Names))
		}
		if n > 1 {
			return shapeInput, nil
		}
		return shapeNoInput, nil
	}
	return 0, fmt.Errorf("go: %s does not declare %s", spec.File, spec.Name)
}
