package lookup

import (
	"context"
	"fmt"
	"io/fs"
)

// Analyzer extracts function specs from a source tree for one language.
type Analyzer interface {
	Language() string
	Analyze(ctx context.Context, fsys fs.FS, root string) (Result, error)
}

// Function dispatches to the analyzer registered for a language.
type Function struct {
	analyzers map[string]Analyzer
}

// New builds a Function lookup from analyzers.
func New(analyzers ...Analyzer) *Function {
	f := &Function{analyzers: map[string]Analyzer{}}
	for _, a := range analyzers {
		f.analyzers[a.Language()] = a
	}
	return f
}

// Find runs the analyzer for language over fsys.
func (f *Function) Find(ctx context.Context, language string, fsys fs.FS, root string) (Result, error) {
	a, ok := f.analyzers[language]
	if !ok {
		return Result{}, fmt.Errorf("lookup: no analyzer for language %q", language)
	}
	return a.Analyze(ctx, fsys, root)
}
