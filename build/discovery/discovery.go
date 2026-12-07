// Package discovery detects the language, runtime and dependency manifest of a
// source tree (RuntimeDiscover).
package discovery

import (
	"errors"
	"fmt"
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

// Discover finds the runtime of fsys. A non-empty hint ("python3.12") chooses
// the language, so a tree holding several is not decided by detector order, and
// overrides the detected version/id.
func (r Runtime) Discover(fsys fs.FS, root, hint string) (RuntimeSpec, error) {
	if root == "" {
		root = "."
	}
	lang, version := splitHint(hint)
	if hint != "" && !r.knows(lang) {
		return RuntimeSpec{}, fmt.Errorf("%w: runtime %q is not supported", ErrUnknownRuntime, hint)
	}
	for _, d := range r.Detectors {
		if hint != "" && d.Language() != lang {
			continue
		}
		spec, ok, err := d.Detect(fsys, root)
		if err != nil {
			return RuntimeSpec{}, err
		}
		if !ok {
			continue
		}
		spec.Root = root
		if version != "" {
			spec.Version, spec.ID = version, hint
		}
		return spec, nil
	}
	return RuntimeSpec{}, ErrUnknownRuntime
}

func (r Runtime) knows(language string) bool {
	for _, d := range r.Detectors {
		if d.Language() == language {
			return true
		}
	}
	return false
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
