// Package nodeanalyzer is the lookup.Analyzer for JavaScript and TypeScript. It
// parses the source with Babel's parser in a separate Node.js process; user code
// is never run.
//
// A function is an exported constant declared with the cactuskit library:
//
//	export const hello = cactuize({ method: "GET" }, ({ name }) => ({ hello: name }));
//
// With an object of such functions it is a group, whose options they share, and
// chain(["a", "b"]) is a workflow of functions.
package nodeanalyzer

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/cactus-platform/cactus/build/lookup"
)

//go:embed analyze.mjs
var script []byte

//go:embed parser/babel-parser.cjs
var parser []byte

// Analyzer implements lookup.Analyzer for Node.js.
type Analyzer struct {
	Node string // interpreter, "node" by default
}

var _ lookup.Analyzer = Analyzer{}

// Language implements lookup.Analyzer.
func (Analyzer) Language() string { return "node" }

type source struct {
	Sources map[string]string `json:"sources"` // modules to parse, by path below the root
	Files   []string          `json:"files"`   // every path
	Package *string           `json:"package"`
}

// Analyze implements lookup.Analyzer. Spec.File is relative to root.
func (a Analyzer) Analyze(ctx context.Context, fsys fs.FS, root string) (lookup.Result, error) {
	in, err := read(fsys, root)
	if err != nil {
		return lookup.Result{}, err
	}
	stdin, err := json.Marshal(in)
	if err != nil {
		return lookup.Result{}, err
	}
	dir, err := os.MkdirTemp("", "cactus-analyze-")
	if err != nil {
		return lookup.Result{}, err
	}
	defer os.RemoveAll(dir)
	for name, data := range map[string][]byte{"analyze.mjs": script, "babel-parser.cjs": parser} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			return lookup.Result{}, err
		}
	}

	node := a.Node
	if node == "" {
		node = "node"
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, node, filepath.Join(dir, "analyze.mjs"))
	cmd.Dir = dir
	cmd.Env = withoutNodeOptions(os.Environ())
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(stdin), &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return lookup.Result{}, fmt.Errorf("nodeanalyzer: Node.js is not installed: %w", err)
		}
		return lookup.Result{}, fmt.Errorf("nodeanalyzer: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	var res lookup.Result
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		return lookup.Result{}, fmt.Errorf("nodeanalyzer: bad output: %w", err)
	}
	for i := range res.Controllers {
		res.Diagnostics = append(res.Diagnostics, res.Controllers[i].Inherit()...)
	}
	return res, nil
}

func read(fsys fs.FS, root string) (source, error) {
	if root == "" {
		root = "."
	}
	in := source{Sources: map[string]string{}, Files: []string{}}
	err := fs.WalkDir(fsys, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && (d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".")) {
				return fs.SkipDir
			}
			return nil
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(p, root), "/")
		in.Files = append(in.Files, rel)
		if rel != "package.json" && !isModule(d.Name()) {
			return nil
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		if text := string(b); rel == "package.json" {
			in.Package = &text
		} else {
			in.Sources[rel] = text
		}
		return nil
	})
	return in, err
}

// isModule reports whether functions may be declared in a file, or in what it imports.
func isModule(name string) bool {
	if strings.HasSuffix(name, ".d.ts") || strings.HasSuffix(name, ".d.mts") {
		return false
	}
	ext := filepath.Ext(name)
	switch strings.TrimPrefix(filepath.Ext(strings.TrimSuffix(name, ext)), ".") {
	case "test", "spec":
		return false
	}
	return ext == ".js" || ext == ".mjs" || ext == ".ts" || ext == ".mts"
}

// withoutNodeOptions keeps NODE_OPTIONS of the platform away from the analyzer.
func withoutNodeOptions(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if !strings.HasPrefix(kv, "NODE_OPTIONS=") {
			out = append(out, kv)
		}
	}
	return out
}
