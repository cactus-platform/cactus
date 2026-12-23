package discovery

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// DefaultNodeVersion is used when the source does not ask for another one.
const DefaultNodeVersion = "24"

// nodeVersions are the versions "engines" chooses from, preferred ones first.
var nodeVersions = []int{24, 26, 22}

// Node detects JavaScript and TypeScript projects. Register it last: projects in
// other languages often hold a package.json for their tools.
type Node struct{}

// Language implements Detector.
func (Node) Language() string { return "node" }

// Detect implements Detector.
func (Node) Detect(fsys fs.FS, root string) (RuntimeSpec, bool, error) {
	spec := RuntimeSpec{Language: "node", Version: DefaultNodeVersion, ID: "node" + DefaultNodeVersion}
	raw, err := fs.ReadFile(fsys, join(root, "package.json"))
	if err != nil {
		for _, ext := range []string{"js", "mjs", "ts", "mts"} {
			matches, err := fs.Glob(fsys, path.Join(root, "*."+ext))
			if err != nil {
				return RuntimeSpec{}, false, err
			}
			if len(matches) > 0 {
				return spec, true, nil
			}
		}
		return RuntimeSpec{}, false, nil
	}
	spec.Manifest = "package.json"
	var manifest struct {
		Engines struct {
			Node string `json:"node"`
		} `json:"engines"`
	}
	// The analyzer reports a file that is not valid, with its position.
	if json.Unmarshal(raw, &manifest) != nil || manifest.Engines.Node == "" {
		return spec, true, nil
	}
	for _, major := range nodeVersions {
		ok, err := allows(manifest.Engines.Node, major)
		if err != nil {
			return RuntimeSpec{}, false, err
		}
		if ok {
			spec.Version = strconv.Itoa(major)
			spec.ID = "node" + spec.Version
			return spec, true, nil
		}
	}
	return RuntimeSpec{}, false, fmt.Errorf("%w: package.json asks for Node.js %q; 22, 24 and 26 are supported", ErrUnknownRuntime, manifest.Engines.Node)
}

var (
	operatorRE   = regexp.MustCompile(`([<>=^~]+)\s+`)
	hyphenRE     = regexp.MustCompile(`(\S+)\s+-\s+(\S+)`)
	comparatorRE = regexp.MustCompile(`^(\^|~|>=|<=|>|<|=)?v?(\d+)((?:\.(?:\d+|x|X|\*)){0,2})(?:-[\w.-]+)?$`)
)

// allows reports whether an npm version range accepts some release of a major
// version. Images are chosen by major version, so nothing finer matters.
func allows(expr string, major int) (bool, error) {
	for _, alternative := range strings.Split(expr, "||") {
		alternative = hyphenRE.ReplaceAllString(strings.TrimSpace(alternative), ">=$1 <=$2")
		ok := true
		for _, part := range strings.Fields(operatorRE.ReplaceAllString(alternative, "$1")) {
			if part == "*" || part == "x" || part == "latest" {
				continue
			}
			m := comparatorRE.FindStringSubmatch(part)
			if m == nil {
				return false, fmt.Errorf("%w: cannot read engines.node %q in package.json", ErrUnknownRuntime, expr)
			}
			n, err := strconv.Atoi(m[2])
			if err != nil {
				return false, fmt.Errorf("%w: cannot read engines.node %q in package.json", ErrUnknownRuntime, expr)
			}
			start := strings.Trim(m[3], ".0xX*") == "" // 24, 24.x or 24.0.0
			switch m[1] {
			case ">=":
				ok = ok && major >= n
			case ">":
				ok = ok && (major > n || major == n && m[3] != "")
			case "<=":
				ok = ok && major <= n
			case "<":
				ok = ok && (major < n || major == n && !start)
			default:
				ok = ok && major == n
			}
		}
		if ok {
			return true, nil
		}
	}
	return false, nil
}
