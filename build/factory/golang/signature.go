package golang

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"

	"github.com/cactus-platform/cactus/build/lookup"
)

// hasInput reports whether the function takes an argument besides the context.
func hasInput(spec lookup.Spec, source []byte) (bool, error) {
	file, err := parser.ParseFile(token.NewFileSet(), spec.File, source, 0)
	if err != nil {
		return false, fmt.Errorf("go: parse %s: %w", spec.File, err)
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != spec.Name {
			continue
		}
		n := 0
		for _, f := range fn.Type.Params.List {
			n += max(1, len(f.Names))
		}
		return n > 1, nil
	}
	return false, fmt.Errorf("go: %s does not declare %s", spec.File, spec.Name)
}
