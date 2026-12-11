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
	"aoscx":   true,
	"aoss":    true,
	"aruba":   true,
	"central": true,
	"hp1910":  true,
	"junos":   true,
	"mist":    true,
	"nokia":   true,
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
	"aoscx_builtin.go -> aoscx":    "the built-in AOS-CX source in one place: its sessions (with the ledger of open ones), the transports the write guard is handed, the write scope (resolveCXScope, cxScopeFor: values pinned by TestCXScopeValues), the learning of the never-written uplinks, the persona choice from the switch (autoSwitch), the live reader and the fixture replay. cxSession, cxUplinks and cxFixture are type aliases of aoscx types that lab.go and lab_obs.go hold, so those two name no vendor by import only: they still call PoEFourPair, Close and Logins on the session, Learned on the uplink set and LayoutWarnings on the reader. It is not looked up in the registry: registering AOS-CX writers would open a second way to write an AOS-CX switch, without the serial pin and the uplink learning (docs/23)",
	"acceptance.go -> aoscx":       "the acceptance command's AOS-CX legs check the switch's own answers through its session and the fixed 24SR10 layout; a diagnostic of one vendor's resources, not the service path",
	"acceptance.go -> mist":        "the acceptance command's Mist legs check Mist's own answers (raw statistics, ports, wired clients, the request budget); a diagnostic of one vendor's resources, not the service path",
	"acceptance_guard.go -> aoscx": "the acceptance command proves the read-only transport blocks writes using AOS-CX's own session-login rule; a diagnostic",
	"clients_cmd.go -> aoscx":      "the clients command reads the switch's MAC table against the AOS-CX layout to print the join; a diagnostic",
	"clients_cmd.go -> mist":       "the clients command reads Mist's wired and wireless client lists directly to print the join; a diagnostic, not the service path",
	"doctor.go -> aoscx":           "doctor reads the AOS-CX switch's interfaces to say which persona its hardware gets; a diagnostic",
	"doctor.go -> mist":            "doctor checks the Mist token and that the configured access point is listed, on Mist's own API",
	"env_config.go -> aoscx":       "the network side of setup: certificate fetch, REST version discovery and the port layout of an AOS-CX switch",
	"env_config.go -> mist":        "the network side of setup: listing a Mist organisation's sites and access points (step 2)",
	"mist_builtin.go -> mist":      "the built-in Mist source in one place: it builds the shared client (one request budget) and hands lab and run neutral readers. Its mistSource is a type alias of mist.Client, held by lab.go, lab_ap.go, lab_obs.go and sources.go, which pass it on and never call it; so those four name no vendor by import only. It is not looked up in the registry as mist-ap / mist-switch (what that would change is recorded in issue #7)",
	"main.go -> aoscx":             "render-fixture, a development command, normalises a recorded AOS-CX observation",
	"probe.go -> aoscx":            "probe prints one direct read of the AOS-CX switch; a diagnostic",
	"probe.go -> mist":             "probe prints one direct read of the Mist access point or switch and Mist's request budget; a diagnostic",
	"shape.go -> aruba":            "the Aruba leg of probe-shape (read-only schema discovery) calls the Aruba clients directly; a diagnostic of one vendor's own resources, kept vendor-named (coordinator, 2026-12-10)",
	"switch_config.go -> aoscx":    "switch-config prints the AOS-CX switch's own VLAN and LAG configuration; a diagnostic of one vendor's resources",
	"wlan_plan.go -> mist":         "the WLAN plan is made against the Mist organisation's own WLAN list; Mist-only, kept vendor-named (coordinator, 2026-12-10)",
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
