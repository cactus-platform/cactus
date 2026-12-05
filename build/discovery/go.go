package discovery

import (
	"bufio"
	"io/fs"
	"strings"
)

// Go detects Go projects.
type Go struct{}

func (Go) Language() string { return "go" }

func (Go) Detect(fsys fs.FS, root string) (RuntimeSpec, bool, error) {
	f, err := fsys.Open(join(root, "go.mod"))
	if err != nil {
		return RuntimeSpec{}, false, nil
	}
	defer f.Close()
	spec := RuntimeSpec{Language: "go", Manifest: "go.mod", Version: "1.25", ID: "go1.25"}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "go "); ok {
			v = strings.TrimSpace(v)
			spec.Version, spec.ID = v, "go"+v
			break
		}
	}
	return spec, true, sc.Err()
}
