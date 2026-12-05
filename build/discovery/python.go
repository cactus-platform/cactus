package discovery

import (
	"io/fs"
	"path"
)

// DefaultPythonVersion is used when the source does not pin one.
const DefaultPythonVersion = "3.12"

// Python detects Python projects.
type Python struct{}

func (Python) Language() string { return "python" }

func (Python) Detect(fsys fs.FS, root string) (RuntimeSpec, bool, error) {
	spec := RuntimeSpec{Language: "python", Version: DefaultPythonVersion, ID: "python" + DefaultPythonVersion}
	for _, m := range []string{"requirements.txt", "pyproject.toml", "Pipfile"} {
		if exists(fsys, join(root, m)) {
			spec.Manifest = m
			return spec, true, nil
		}
	}
	matches, err := fs.Glob(fsys, path.Join(root, "*.py"))
	if err != nil {
		return RuntimeSpec{}, false, err
	}
	return spec, len(matches) > 0, nil
}
