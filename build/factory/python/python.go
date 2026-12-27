// Package python is the factory.Adapter for Python functions.
package python

import (
	"bytes"
	_ "embed"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"text/template"

	"github.com/cactus-platform/cactus/build/factory"
	"github.com/cactus-platform/cactus/build/lookup"
)

//go:embed shim.py
var shim []byte

// ShimVersion is part of every content hash, so shim changes rebuild images.
const ShimVersion = "12"

// Shim returns the shim source, for providers that run functions without an image.
func Shim() []byte { return append([]byte(nil), shim...) }

// defaultKit names a version: without one, Docker may reuse a layer that holds a
// library too old for the settings Cactus reads in the code.
const defaultKit = "cactuskit>=0.5,<1"

// Adapter renders Python build contexts.
type Adapter struct {
	// BaseImage maps a runtime id ("python3.12") to its base image. Defaults to
	// localhost:5001/cmaestro-python:<version>.
	BaseImage func(runtimeID, version string) string
	// CactusKit is the pip requirement installed when the manifest lacks it.
	// Defaults to defaultKit.
	CactusKit string
}

func (Adapter) Language() string { return "python" }

var dockerfileTmpl = template.Must(template.New("Dockerfile").Parse(`FROM {{.Base}}

LABEL cactus.function="{{.Function}}"
LABEL cactus.runtime="{{.Runtime}}"
LABEL cactus.shim="{{.ShimVersion}}"

WORKDIR /app
ENV PYTHONUNBUFFERED=1 PYTHONPATH=/app CACTUS_TARGET="{{.Target}}"

# layer: dependencies
COPY requirements.txt /app/requirements.txt
RUN ["{{.Interpreter}}", "-m", "pip", "install", "--no-cache-dir", "-r", "/app/requirements.txt"]

# layer: runtime shim
COPY cactus_shim.py /cactus/shim.py

# layer: code
COPY app/ /app/

CMD ["/cactus/shim.py"]
`))

// Render implements factory.Adapter.
func (a Adapter) Render(in factory.Input) (factory.BuildContext, error) {
	spec := in.Spec
	if spec.File == "" || spec.Name == "" {
		return factory.BuildContext{}, fmt.Errorf("python: spec has no file or name")
	}
	if m := in.Runtime.Manifest; m != "" && m != "requirements.txt" {
		return factory.BuildContext{}, fmt.Errorf("python: dependency manifest %q is not supported yet (use requirements.txt)", m)
	}
	root := in.Runtime.Root
	if root == "" {
		root = "."
	}

	var files []factory.File
	err := fs.WalkDir(in.Source, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if skip(p) {
			return nil
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(p, root), "/")
		if in.Omit[rel] {
			return nil
		}
		data, err := fs.ReadFile(in.Source, p)
		if err != nil {
			return err
		}
		files = append(files, factory.File{Path: path.Join("app", rel), Mode: 0o644, Data: data})
		return nil
	})
	if err != nil {
		return factory.BuildContext{}, err
	}

	reqs := a.requirements(in)
	base := a.base(in)
	var df bytes.Buffer
	if err := dockerfileTmpl.Execute(&df, map[string]string{
		"Base": base, "Function": spec.Name, "Runtime": in.Runtime.ID, "ShimVersion": ShimVersion,
		"Target": Target(spec), "Interpreter": in.Runtime.ID,
	}); err != nil {
		return factory.BuildContext{}, err
	}
	files = append(files,
		factory.File{Path: "Dockerfile", Mode: 0o644, Data: df.Bytes()},
		factory.File{Path: "requirements.txt", Mode: 0o644, Data: []byte(reqs)},
		factory.File{Path: "cactus_shim.py", Mode: 0o755, Data: shim},
		factory.File{Path: ".dockerignore", Mode: 0o644, Data: []byte("**/__pycache__\n*.pyc\n")},
	)
	return factory.Finalize(files), nil
}

// Target returns the CACTUS_TARGET value "module:attr" for a spec.
func Target(s lookup.Spec) string {
	mod := strings.ReplaceAll(strings.TrimSuffix(s.File, ".py"), "/", ".")
	mod = strings.TrimSuffix(mod, ".__init__")
	return mod + ":" + s.Name
}

func skip(p string) bool {
	for _, part := range strings.Split(p, "/") {
		switch part {
		case ".git", "__pycache__", ".venv", "venv", "node_modules":
			return true
		}
	}
	return false
}

func (a Adapter) base(in factory.Input) string {
	if a.BaseImage != nil {
		return a.BaseImage(in.Runtime.ID, in.Runtime.Version)
	}
	return "localhost:5001/cmaestro-python:" + in.Runtime.Version
}

func (a Adapter) requirements(in factory.Input) string {
	var reqs string
	if in.Runtime.Manifest != "" {
		root := in.Runtime.Root
		if root == "" {
			root = "."
		}
		if b, err := fs.ReadFile(in.Source, path.Join(root, in.Runtime.Manifest)); err == nil {
			reqs = string(b)
		}
	}
	if !strings.Contains(strings.ToLower(reqs), "cactuskit") {
		kit := a.CactusKit
		if kit == "" {
			kit = defaultKit
		}
		if reqs != "" && !strings.HasSuffix(reqs, "\n") {
			reqs += "\n"
		}
		reqs += kit + "\n"
	}
	return reqs
}
