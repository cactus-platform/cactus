package pipeline

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/build/workflow"
	"github.com/cactus-platform/cactus/source/projectconfig"
)

// signature identifies everything that can change how a function behaves. A release
// reuses the version that has it, so its warm instances stay.
//
// content covers the files, the dependencies, the runtime and the shim. The spec
// covers the declaration and cactus.yaml, which may lie outside of the source. The
// digest only differs for the same content after a rebuild.
func signature(content, digest string, s lookup.Spec) string {
	b, err := json.Marshal(s)
	if err != nil { // plain strings and numbers
		panic(err)
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\n%s\n", content, digest)
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}

// omitted tells which files stay out of the image of a function, by the file that
// declares it. When the imports of a file cannot be followed, its functions get the
// whole project, and a warning says so.
func omitted(fsys fs.FS, cfg *projectconfig.Config, root string, res lookup.Result) (map[string]map[string]bool, []lookup.Diagnostic, error) {
	included, diags, err := include(fsys, cfg, root)
	if err != nil {
		return nil, nil, err
	}
	// Its settings are in the signature. As a file it would make every function change
	// with the settings of one.
	config := map[string]bool{}
	if name, err := projectconfig.Find(fsys, "."); err == nil {
		if rel, ok := below(root, name); ok && !included[rel] {
			config[rel] = true
		}
	}
	// So are the workflows, which Cactus itself runs.
	files, err := fs.Glob(fsys, path.Join(root, workflow.Dir, "*"))
	if err != nil {
		return nil, nil, err
	}
	for _, f := range files {
		if rel, ok := below(root, f); ok && !included[rel] && slices.Contains([]string{".yaml", ".yml", ".json"}, path.Ext(f)) {
			config[rel] = true
		}
	}
	out := map[string]map[string]bool{}
	whole := map[string][]string{} // reason -> functions
	for _, s := range res.Functions() {
		if s.Graph() {
			continue // it has no image
		}
		if _, done := out[s.File]; !done {
			omit := maps.Clone(config)
			if files, unknown := res.Files(s.File); unknown == "" {
				for f := range res.Modules {
					if !included[f] && !slices.Contains(files, f) {
						omit[f] = true
					}
				}
			}
			out[s.File] = omit
		}
		if _, unknown := res.Files(s.File); unknown != "" {
			whole[unknown] = append(whole[unknown], s.Name)
		}
	}
	for _, reason := range slices.Sorted(maps.Keys(whole)) {
		names := whole[reason]
		slices.Sort(names)
		file, why, _ := strings.Cut(reason, ": ")
		diags = append(diags, lookup.Diagnostic{
			Severity: lookup.SeverityWarning, Code: "SRC101", File: file,
			Message: fmt.Sprintf("%s, so any change of the project rebuilds %s", why, strings.Join(names, ", ")),
		})
	}
	return out, diags, nil
}

// include finds the files that source.include adds to every function. Patterns are
// relative to source.root; one that names a directory adds what is below it.
func include(fsys fs.FS, cfg *projectconfig.Config, root string) (map[string]bool, []lookup.Diagnostic, error) {
	out := map[string]bool{}
	var diags []lookup.Diagnostic
	for _, pattern := range cfg.Source.Include {
		clean := strings.TrimPrefix(path.Clean(pattern), "/")
		if _, err := path.Match(clean, ""); err != nil || clean == ".." || strings.HasPrefix(clean, "../") {
			diags = append(diags, lookup.Diagnostic{Severity: lookup.SeverityError, Code: "SRC102", File: configFile,
				Message: fmt.Sprintf("source.include: %q must be a path below source.root, such as plugins/*.py", pattern)})
			continue
		}
		found := false
		err := fs.WalkDir(fsys, path.Clean(root), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, _ := below(root, p)
			// The pattern may name the file or any directory it is in.
			for at := rel; at != "."; at = path.Dir(at) {
				if ok, _ := path.Match(clean, at); ok || clean == "." {
					out[rel], found = true, true
					break
				}
			}
			return nil
		})
		if err != nil {
			return nil, nil, err
		}
		if !found {
			diags = append(diags, lookup.Diagnostic{Severity: lookup.SeverityWarning, Code: "SRC103", File: configFile,
				Message: fmt.Sprintf("source.include: nothing matches %q", pattern)})
		}
	}
	return out, diags, nil
}

// below returns p relative to root, false when it is not below it.
func below(root, p string) (string, bool) {
	root = path.Clean(root)
	if root == "." {
		return path.Clean(p), true
	}
	return strings.CutPrefix(path.Clean(p), root+"/")
}
