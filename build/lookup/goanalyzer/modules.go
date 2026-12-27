package goanalyzer

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/cactus-platform/cactus/build/lookup"
)

var moduleLine = regexp.MustCompile(`(?m)^module[ \t]+"?([^\s"]+)"?`)

// modules tells which files each source file needs. Go compiles packages, so that is
// every file of its own package and of those it imports. sources are the files that
// the analyzer walks over; the ones it does not, such as those below vendor, are data.
func modules(fsys fs.FS, root string, sources []string) map[string]lookup.Module {
	name := ""
	if b, err := fs.ReadFile(fsys, path.Join(root, "go.mod")); err == nil {
		if m := moduleLine.FindSubmatch(b); m != nil {
			name = string(m[1])
		}
	}
	packages := map[string][]string{} // directory -> its files, without tests
	for _, f := range sources {
		if !strings.HasSuffix(f, "_test.go") {
			packages[path.Dir(f)] = append(packages[path.Dir(f)], f)
		}
	}
	out := map[string]lookup.Module{}
	for _, f := range sources {
		if strings.HasSuffix(f, "_test.go") {
			out[f] = lookup.Module{} // never compiled into a function
			continue
		}
		m := lookup.Module{Needs: slices.Clone(packages[path.Dir(f)])}
		src, err := fs.ReadFile(fsys, path.Join(root, f))
		if err == nil {
			var file *ast.File
			if file, err = parser.ParseFile(token.NewFileSet(), f, src, parser.ImportsOnly|parser.ParseComments); err == nil {
				for _, imp := range file.Imports {
					p, _ := strconv.Unquote(imp.Path.Value)
					if p == name {
						m.Needs = append(m.Needs, packages["."]...)
					} else if dir, ours := strings.CutPrefix(p, name+"/"); ours && name != "" {
						m.Needs = append(m.Needs, packages[dir]...)
					}
				}
			}
		}
		if err != nil {
			m.Unknown = "it cannot be parsed"
		}
		if strings.Contains(string(src), "//go:embed") {
			// The files it embeds may be source files too.
			for _, other := range sources {
				if dir := path.Dir(f); dir == "." || strings.HasPrefix(other, dir+"/") {
					m.Needs = append(m.Needs, other)
				}
			}
		}
		slices.Sort(m.Needs)
		m.Needs = slices.Compact(m.Needs)
		out[f] = m
	}
	return out
}
