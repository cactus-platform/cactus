// Package node is the factory.Adapter for JavaScript and TypeScript functions.
package node

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strconv"
	"strings"
	"text/template"

	"github.com/cactus-platform/cactus/build/factory"
	"github.com/cactus-platform/cactus/build/lookup"
)

//go:embed shim.mjs
var shim []byte

// kit is a copy of the cactuskit package, for projects that do not install it. See
// update-cactuskit.sh.
//
//go:embed cactuskit
var kit embed.FS

// ShimVersion labels the images. The shim itself is part of every content hash.
const ShimVersion = "1"

// Command runs the shim: the protocol's output goes to file descriptor 3, and
// standard output joins the logs.
const Command = "exec node --disable-warning=ExperimentalWarning /cactus/shim.mjs 3>&1 1>&2"

// minMajor is the first version that runs TypeScript as is.
const minMajor = 22

// Adapter renders Node.js build contexts.
type Adapter struct {
	// BaseImage maps a version ("24") to the image. Defaults to node:<version>-slim.
	BaseImage func(version string) string
}

var _ factory.Adapter = Adapter{}

// Language implements factory.Adapter.
func (Adapter) Language() string { return "node" }

var dockerfileTmpl = template.Must(template.New("Dockerfile").Parse(`FROM {{.Base}}

LABEL cactus.function="{{.Function}}"
LABEL cactus.runtime="{{.Runtime}}"
LABEL cactus.shim="{{.ShimVersion}}"

WORKDIR /app
ENV NODE_ENV=production CACTUS_TARGET="{{.Target}}"
{{if .Install}}
# layer: dependencies
COPY dependencies/ /app/
RUN npm ci --omit=dev --no-audit --no-fund && npm cache clean --force
{{end}}
# layer: runtime shim
COPY cactus/ /cactus/
{{if .Kit}}COPY cactuskit/ /app/node_modules/cactuskit/
{{end}}
# layer: code
COPY app/ /app/

USER 65534:65534
ENTRYPOINT ["/bin/sh", "-c", "{{.Command}}"]
`))

var versionRE = regexp.MustCompile(`^(\d+)(\.\d+){0,2}$`)

// Render implements factory.Adapter.
func (a Adapter) Render(in factory.Input) (factory.BuildContext, error) {
	none := factory.BuildContext{}
	if in.Spec.File == "" || in.Spec.Name == "" {
		return none, fmt.Errorf("node: spec has no file or name")
	}
	version := versionRE.FindStringSubmatch(in.Runtime.Version)
	if version == nil {
		return none, fmt.Errorf("node: %q is not a Node.js version; write runtime: node24", in.Runtime.Version)
	}
	if major, err := strconv.Atoi(version[1]); err != nil || major < minMajor {
		return none, fmt.Errorf("node: Node.js %s is not supported, use %d or later", in.Runtime.Version, minMajor)
	}
	root := in.Runtime.Root
	if root == "" {
		root = "."
	}

	var files []factory.File
	err := fs.WalkDir(in.Source, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && (d.Name() == "node_modules" || d.Name() == ".git") {
				return fs.SkipDir
			}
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
		return none, err
	}

	deps, err := dependencies(in.Source, root)
	if err != nil {
		return none, err
	}
	files = append(files, deps.files...)
	if !deps.kit {
		copied, err := kitFiles()
		if err != nil {
			return none, err
		}
		files = append(files, copied...)
	}

	var dockerfile bytes.Buffer
	if err := dockerfileTmpl.Execute(&dockerfile, map[string]any{
		"Base": a.base(in.Runtime.Version), "Function": in.Spec.Name, "Runtime": in.Runtime.ID,
		"ShimVersion": ShimVersion, "Target": Target(in.Spec), "Command": Command,
		"Install": len(deps.files) > 0, "Kit": !deps.kit,
	}); err != nil {
		return none, err
	}
	files = append(files,
		factory.File{Path: "Dockerfile", Mode: 0o644, Data: dockerfile.Bytes()},
		factory.File{Path: "cactus/shim.mjs", Mode: 0o644, Data: shim},
	)
	return factory.Finalize(files), nil
}

// Target returns the CACTUS_TARGET value "file:export" for a spec.
func Target(s lookup.Spec) string { return s.File + ":" + s.Name }

type installed struct {
	files []factory.File // context of npm ci, empty when there is nothing to install
	kit   bool           // cactuskit is one of the dependencies
}

func dependencies(fsys fs.FS, root string) (installed, error) {
	none := installed{}
	raw, err := fs.ReadFile(fsys, path.Join(root, "package.json"))
	if err != nil {
		return none, nil // a project does not need one
	}
	manifest := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return none, fmt.Errorf("node: package.json: %w", err)
	}
	wanted := map[string]string{}
	for _, field := range []string{"optionalDependencies", "dependencies"} {
		if manifest[field] == nil {
			continue
		}
		if err := json.Unmarshal(manifest[field], &wanted); err != nil {
			return none, fmt.Errorf("node: package.json: %s: %w", field, err)
		}
	}
	if len(wanted) == 0 {
		return none, nil
	}
	lock, err := fs.ReadFile(fsys, path.Join(root, "package-lock.json"))
	if err != nil {
		return none, fmt.Errorf("node: the dependencies need a package-lock.json: %w", err)
	}
	// The project's own scripts, such as "prepare": "husky", are for development.
	// Those of its dependencies still run. Without what changes from one commit to
	// the next, such as scripts, this layer also stays cached.
	delete(manifest, "scripts")
	if raw, err = json.Marshal(manifest); err != nil {
		return none, err
	}
	_, hasKit := wanted["cactuskit"]
	out := installed{kit: hasKit, files: []factory.File{
		{Path: "dependencies/package.json", Mode: 0o644, Data: raw},
		{Path: "dependencies/package-lock.json", Mode: 0o644, Data: lock},
	}}
	if npmrc, err := fs.ReadFile(fsys, path.Join(root, ".npmrc")); err == nil {
		out.files = append(out.files, factory.File{Path: "dependencies/.npmrc", Mode: 0o644, Data: npmrc})
	}
	return out, nil
}

func kitFiles() ([]factory.File, error) {
	var out []factory.File
	err := fs.WalkDir(kit, "cactuskit", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := kit.ReadFile(p)
		out = append(out, factory.File{Path: p, Mode: 0o644, Data: data})
		return err
	})
	return out, err
}

func (a Adapter) base(version string) string {
	if a.BaseImage != nil {
		return a.BaseImage(version)
	}
	return "node:" + version + "-slim"
}
