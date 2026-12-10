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

// commandExceptions are the non-test files of cmd/controller-sidecar, other
// than connectors.go, that still import a vendor, each with its reason. The
// aim of issue #7 is that connectors.go is the only one; until then this list
// may only shrink: a new import fails the test, and so does an entry that no
// longer matches one. The command's test files are not checked: they stand up
// the vendors' fakes to test the wiring.
var commandExceptions = map[string]string{
	"acceptance.go -> aoscx":       "the built-in AOS-CX path is wired directly, not through the registry (issue #7 stage 2, step 3)",
	"acceptance.go -> mist":        "the built-in Mist path is wired directly, not through the registry (issue #7 stage 2, step 2)",
	"acceptance_guard.go -> aoscx": "the built-in AOS-CX path is wired directly, not through the registry (issue #7 stage 2, step 3)",
	"clients_cmd.go -> aoscx":      "the built-in AOS-CX path is wired directly, not through the registry (issue #7 stage 2, step 3)",
	"clients_cmd.go -> mist":       "the built-in Mist path is wired directly, not through the registry (issue #7 stage 2, step 2)",
	"cx_guard.go -> aoscx":         "builds the three AOS-CX writers the guard is handed, until AOS-CX registers its writers (step 3)",
	"doctor.go -> aoscx":           "the built-in AOS-CX path is wired directly, not through the registry (issue #7 stage 2, step 3)",
	"doctor.go -> mist":            "the built-in Mist path is wired directly, not through the registry (issue #7 stage 2, step 2)",
	"env_config.go -> aoscx":       "the network side of setup: certificate fetch, REST version discovery and the port layout of an AOS-CX switch (step 3)",
	"env_config.go -> mist":        "the network side of setup: listing a Mist organisation's sites and access points (step 2)",
	"lab.go -> aoscx":              "the built-in AOS-CX path is wired directly, not through the registry (issue #7 stage 2, step 3)",
	"lab.go -> mist":               "the built-in Mist path is wired directly, not through the registry (issue #7 stage 2, step 2)",
	"lab_ap.go -> mist":            "the built-in Mist path is wired directly, not through the registry (issue #7 stage 2, step 2)",
	"lab_ap_attempts.go -> mist":   "the built-in Mist path is wired directly, not through the registry (issue #7 stage 2, step 2)",
	"lab_ap_intent.go -> mist":     "the built-in Mist path is wired directly, not through the registry (issue #7 stage 2, step 2)",
	"lab_ap_neighbors.go -> mist":  "the built-in Mist path is wired directly, not through the registry (issue #7 stage 2, step 2)",
	"lab_ap_wlans.go -> mist":      "the built-in Mist path is wired directly, not through the registry (issue #7 stage 2, step 2)",
	"lab_obs.go -> aoscx":          "the built-in AOS-CX path is wired directly, not through the registry (issue #7 stage 2, step 3)",
	"lab_obs.go -> mist":           "the built-in Mist path is wired directly, not through the registry (issue #7 stage 2, step 2)",
	"main.go -> aoscx":             "the built-in AOS-CX path is wired directly, not through the registry (issue #7 stage 2, step 3)",
	"probe.go -> aoscx":            "the built-in AOS-CX path is wired directly, not through the registry (issue #7 stage 2, step 3)",
	"probe.go -> mist":             "the built-in Mist path is wired directly, not through the registry (issue #7 stage 2, step 2)",
	"shape.go -> aruba":            "the Aruba leg of probe-shape (read-only schema discovery) calls the Aruba clients directly; whether a diagnostic of one vendor's own resources stays vendor-named is not yet decided",
	"sources.go -> aoscx":          "the built-in AOS-CX path is wired directly, not through the registry (issue #7 stage 2, step 3)",
	"sources.go -> mist":           "the built-in Mist path is wired directly, not through the registry (issue #7 stage 2, step 2)",
	"switch_config.go -> aoscx":    "the built-in AOS-CX path is wired directly, not through the registry (issue #7 stage 2, step 3)",
	"wlan_plan.go -> mist":         "the built-in Mist path is wired directly, not through the registry (issue #7 stage 2, step 2)",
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

func TestTheCommandImportsVendorsOnlyWhereListed(t *testing.T) {
	root := repoRoot(t)
	cmd := filepath.Join(root, "cmd")
	used := map[string]bool{}
	files := 0
	err := filepath.WalkDir(cmd, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		files++
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "cmd/controller-sidecar/connectors.go" {
			return nil
		}
		for _, imp := range internalImports(t, path) {
			if !vendorPackages[imp] {
				continue
			}
			key := strings.TrimPrefix(rel, "cmd/controller-sidecar/") + " -> " + imp
			if commandExceptions[key] == "" {
				t.Errorf("%s imports vendor %q; a vendor is wired in through the registry in connectors.go (commandExceptions lists what is left, and only shrinks)", rel, imp)
				continue
			}
			used[key] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files < 20 {
		t.Fatalf("only %d Go files found under %s; the test is not looking at the tree", files, cmd)
	}
	var stale []string
	for key := range commandExceptions {
		if !used[key] {
			stale = append(stale, key)
		}
	}
	sort.Strings(stale)
	for _, key := range stale {
		t.Errorf("commandExceptions lists %q but that import is gone; remove the entry", key)
	}
}
