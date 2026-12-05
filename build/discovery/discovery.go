// Package discovery detects the language, runtime and dependency manifest of a
// source tree (RuntimeDiscover).
package discovery

import (
	"errors"
	"io/fs"
	"path"
	"strings"
)

// ErrUnknownRuntime is returned when no detector recognises the source tree.
var ErrUnknownRuntime = errors.New("discovery: unknown runtime")

// RuntimeSpec describes the runtime a source tree needs.
type RuntimeSpec struct {
	Language string // "python", "go", ...
	Version  string // "3.12"; empty means the platform default
	ID       string // "python3.12", the image/runtime identifier
	Manifest string // dependency manifest path relative to Root, may be empty
	Root     string // directory the code lives in, "." by default
}

// Detector recognises one language.
type Detector interface {
	Language() string
	// Detect returns ok=false when the tree is not of this language.
	Detect(fsys fs.FS, root string) (RuntimeSpec, bool, error)
}

// Runtime runs detectors in order and returns the first match.
type Runtime struct {
	Detectors []Detector
}

// Discover finds the runtime of fsys. A non-empty hint ("python3.12") overrides
// the detected version/id but not the language.
func (r Runtime) Discover(fsys fs.FS, root, hint string) (RuntimeSpec, error) {
	if root == "" {
		root = "."
	}
	for _, d := range r.Detectors {
		spec, ok, err := d.Detect(fsys, root)
		if err != nil {
			return RuntimeSpec{}, err
		}
		if !ok {
			continue
		}
		spec.Root = root
		if hint != "" {
			if lang, ver := splitHint(hint); lang == spec.Language {
				spec.Version, spec.ID = ver, hint
			}
		}
		return spec, nil
	}
	return RuntimeSpec{}, ErrUnknownRuntime
}

func splitHint(h string) (lang, version string) {
	i := strings.IndexAny(h, "0123456789")
	if i < 0 {
		return h, ""
	}
	return h[:i], h[i:]
}

func exists(fsys fs.FS, name string) bool {
	_, err := fs.Stat(fsys, name)
	return err == nil
}

func join(root, name string) string { return path.Join(root, name) }
