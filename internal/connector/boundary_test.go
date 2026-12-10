package connector_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The import boundary (issue #7, AGENTS.md "Adding a switch or WLAN source"):
// each vendor is its own package, the core never imports a vendor, and no
// vendor imports another. `make ci` runs this with every other test.

const modulePath = "github.com/alexpitcher/controller-sidecar"

// vendorPackages are the directories under internal/ that talk to one vendor's
// devices. A new connector is added here; a name whose directory does not
// exist yet is allowed, so the list can be ahead of the code.
var vendorPackages = map[string]bool{
	"aoscx":  true,
	"aoss":   true,
	"aruba":  true,
	"hp1910": true,
	"mist":   true,
	"nokia":  true,
}

// neutralInConnectors are the non-vendor internal packages
// cmd/controller-sidecar/connectors.go imports. Everything else it imports
// from internal/ must be a vendor: a connector registered there under a name
// missing from vendorPackages fails TestEveryRegisteredVendorIsListed instead
// of escaping the boundary.
var neutralInConnectors = map[string]bool{
	"config":    true,
	"connector": true,
	"model":     true,
	"secret":    true,
	"snmpv2c":   true,
}

// testOnlyExceptions are the imports of a vendor from another package's TEST
// files that are left on purpose, each with its reason. Non-test code has no
// exceptions. An entry that no longer matches any import fails the test, so
// the list cannot go stale.
var testOnlyExceptions = map[string]string{
	"render -> aoscx":    "the render tests feed recorded AOS-CX fixtures (testdata/) through the vendor's own normaliser to prove fixture to inform output end to end",
	"render -> mist":     "the same, for the recorded Mist AP and switch fixtures",
	"writeguard -> mist": "the AP guard tests drive the real Mist transports against an httptest server, to prove the guard and the transport's own allowlist refuse together; a fake would not",
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test")
		}
		dir = parent
	}
}

// internalImports returns the top-level internal/ package names a file imports
// (internal/hp1910/hp1910test counts as hp1910).
func internalImports(t *testing.T, path string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	var out []string
	for _, im := range f.Imports {
		p, err := strconv.Unquote(im.Path.Value)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		rest, ok := strings.CutPrefix(p, modulePath+"/internal/")
		if !ok {
			continue
		}
		top, _, _ := strings.Cut(rest, "/")
		out = append(out, top)
	}
	return out
}

func TestNoPackageUnderInternalImportsAnotherVendor(t *testing.T) {
	root := repoRoot(t)
	internal := filepath.Join(root, "internal")
	used := map[string]bool{}
	files := 0
	err := filepath.WalkDir(internal, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		files++
		rel, err := filepath.Rel(internal, path)
		if err != nil {
			return err
		}
		owner, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
		isTest := strings.HasSuffix(path, "_test.go")
		for _, imp := range internalImports(t, path) {
			if !vendorPackages[imp] || imp == owner {
				continue
			}
			key := owner + " -> " + imp
			switch {
			case vendorPackages[owner]:
				t.Errorf("internal/%s: vendor %q imports vendor %q; what they share belongs in a neutral package", filepath.ToSlash(rel), owner, imp)
			case isTest && testOnlyExceptions[key] != "":
				used[key] = true
			case isTest:
				t.Errorf("internal/%s: a test of %q imports vendor %q; use a fake, or list %q in testOnlyExceptions with the reason", filepath.ToSlash(rel), owner, imp, key)
			default:
				t.Errorf("internal/%s: %q imports vendor %q; the core depends on internal/connector and internal/model only, and cmd/ wires the vendor in", filepath.ToSlash(rel), owner, imp)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files < 100 {
		t.Fatalf("only %d Go files found under %s; the test is not looking at the tree", files, internal)
	}
	var stale []string
	for key := range testOnlyExceptions {
		if !used[key] {
			stale = append(stale, key)
		}
	}
	sort.Strings(stale)
	for _, key := range stale {
		t.Errorf("testOnlyExceptions lists %q but no test imports it any more; remove the entry", key)
	}
}

// A connector cannot escape the boundary by not being listed: whatever
// connectors.go registers from internal/ is either a known neutral package or
// a vendor in vendorPackages.
func TestEveryRegisteredVendorIsListed(t *testing.T) {
	path := filepath.Join(repoRoot(t), "cmd", "controller-sidecar", "connectors.go")
	imports := internalImports(t, path)
	if len(imports) == 0 {
		t.Fatalf("%s imports nothing from internal/; the test is not looking at the registration file", path)
	}
	for _, imp := range imports {
		if !vendorPackages[imp] && !neutralInConnectors[imp] {
			t.Errorf("connectors.go imports internal/%s, which is neither in vendorPackages nor in neutralInConnectors; add it to the one it is", imp)
		}
	}
}
