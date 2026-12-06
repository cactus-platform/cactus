package client

import (
	"archive/zip"
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// skipDirs are never part of an upload.
var skipDirs = map[string]bool{".git": true, "node_modules": true, "__pycache__": true, ".venv": true, "venv": true, ".idea": true, ".vscode": true}

// ZipDir archives dir (paths relative to it), skipping VCS, virtualenv and
// cache directories and the CLI's own project file. Entries are sorted so the
// same tree always gives the same archive.
func ZipDir(dir string) ([]byte, error) {
	var names []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != dir && skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || d.Name() == ProjectFile || strings.HasSuffix(d.Name(), ".pyc") {
			return nil // symlinks and special files stay out of uploads
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		names = append(names, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(names)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range names {
		f, err := os.Open(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil {
			return nil, err
		}
		info, _ := f.Stat()
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		h.SetMode(info.Mode().Perm())
		w, err := zw.CreateHeader(h)
		if err == nil {
			_, err = io.Copy(w, f)
		}
		f.Close()
		if err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ProjectFile remembers the project id of a directory between deployments.
const ProjectFile = ".cactus-project"

// ReadProject returns the project id stored in dir, or "".
func ReadProject(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, ProjectFile))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// WriteProject stores the project id of dir.
func WriteProject(dir, id string) error {
	return os.WriteFile(filepath.Join(dir, ProjectFile), []byte(id+"\n"), 0o644)
}
