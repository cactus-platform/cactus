// Package pyanalyzer is the Python lookup.Analyzer. It statically parses the
// source with Python's ast module in a separate process; user code is never run.
package pyanalyzer

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/cactus-platform/cactus/build/lookup"
)

//go:embed analyze.py
var script []byte

// Analyzer implements lookup.Analyzer for Python.
type Analyzer struct {
	Python string // interpreter, "python3" by default
}

func (Analyzer) Language() string { return "python" }

// Analyze materializes root of fsys into a temp dir and runs the analyzer script.
func (a Analyzer) Analyze(ctx context.Context, fsys fs.FS, root string) (lookup.Result, error) {
	dir, err := os.MkdirTemp("", "cactus-analyze-")
	if err != nil {
		return lookup.Result{}, err
	}
	defer os.RemoveAll(dir)
	src := filepath.Join(dir, "src")
	if err := extract(fsys, root, src); err != nil {
		return lookup.Result{}, err
	}
	scriptPath := filepath.Join(dir, "analyze.py")
	if err := os.WriteFile(scriptPath, script, 0o600); err != nil {
		return lookup.Result{}, err
	}
	py := a.Python
	if py == "" {
		py = "python3"
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, py, "-I", scriptPath, src)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return lookup.Result{}, fmt.Errorf("pyanalyzer: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	var res lookup.Result
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		return lookup.Result{}, fmt.Errorf("pyanalyzer: bad output: %w", err)
	}
	for i := range res.Controllers {
		res.Diagnostics = append(res.Diagnostics, res.Controllers[i].Inherit()...)
	}
	return res, nil
}

func extract(fsys fs.FS, root, dst string) error {
	if root == "" {
		root = "."
	}
	return fs.WalkDir(fsys, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(p, root), "/")
		if path.Ext(p) != ".py" && !d.IsDir() {
			return nil
		}
		target := filepath.Join(dst, filepath.FromSlash(rel))
		if !strings.HasPrefix(target, dst) {
			return fmt.Errorf("pyanalyzer: unsafe path %q", p)
		}
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o600)
	})
}

var _ lookup.Analyzer = Analyzer{}
