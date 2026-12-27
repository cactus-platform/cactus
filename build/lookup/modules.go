package lookup

import (
	"maps"
	"slices"
)

// Module is a source file, and what it needs from the project to run.
type Module struct {
	Needs []string `json:"needs,omitempty"` // other modules, not what those need in turn
	// Unknown says why Needs may lack something, such as "it uses importlib".
	Unknown string `json:"unknown,omitempty"`
}

// Files returns the modules that the function declared in file needs, itself
// included. When that cannot be told, unknown says why, and files is nil.
func (r Result) Files(file string) (files []string, unknown string) {
	if _, ok := r.Modules[file]; !ok {
		return nil, file + " was not analyzed"
	}
	seen := map[string]bool{}
	todo := append([]string{file}, r.Always...)
	for len(todo) > 0 {
		f := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		m, ok := r.Modules[f]
		if seen[f] || !ok {
			continue // a file that is no module is in every image
		}
		seen[f] = true
		if m.Unknown != "" {
			return nil, f + ": " + m.Unknown
		}
		todo = append(todo, m.Needs...)
	}
	return slices.Sorted(maps.Keys(seen)), ""
}
