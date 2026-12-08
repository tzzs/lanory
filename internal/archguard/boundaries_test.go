// Package archguard turns the architecture rules that used to live only as
// prose in docs/architecture.md into executable checks.
//
// Each test here is the enforcement of one statement that was previously
// unenforceable documentation. If a rule in the docs is not represented here,
// it is because the code does not satisfy it today or because no mechanical
// check can express it — not because it was forgotten.
package archguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// importBoundary is a rule of the form "package pkg must never import any of
// these paths".
type importBoundary struct {
	pkg    string
	forbid []string
	why    string
}

// boundaries mirrors the "Must not do" column of the package table in
// docs/architecture.md. Paths are exact import paths (without the module
// prefix), not prefixes: internal/monitoring is allowed to import
// internal/discovery/parsers but not internal/discovery.
var boundaries = []importBoundary{
	{
		pkg:    "internal/database",
		forbid: []string{"net/http", "internal/api", "internal/discovery", "internal/topology", "internal/monitoring", "internal/device"},
		why:    "persistence owns SQL and migrations; it must not know about HTTP or the collector/decision layers",
	},
	{
		pkg:    "internal/config",
		forbid: []string{"net", "net/http"},
		why:    "configuration is layered data; it must not touch the network",
	},
	{
		pkg:    "internal/events",
		forbid: []string{"database/sql", "internal/database"},
		why:    "the event bus is in-process; it must not persist events",
	},
	{
		pkg:    "internal/device",
		forbid: []string{"internal/topology"},
		why:    "the identity engine merges observations; it must not decide topology",
	},
	{
		pkg:    "internal/topology",
		forbid: []string{"net/http", "internal/monitoring", "internal/device"},
		why:    "topology derives graphs from stored rows; it must not probe devices or resolve identities",
	},
	{
		pkg:    "internal/monitoring",
		forbid: []string{"internal/discovery", "internal/discovery/arp", "internal/discovery/dhcp", "internal/discovery/fdb", "internal/discovery/lldp", "internal/discovery/mdns", "internal/discovery/ndp", "internal/discovery/openwrt", "internal/discovery/scan", "internal/device", "internal/topology"},
		why:    "monitoring probes known targets; it must not discover devices or build topology",
	},
	{
		pkg:    "internal/adapters",
		forbid: []string{"os", "database/sql", "internal/database"},
		why:    "adapters keep credentials in memory and never write them to disk",
	},
	{
		pkg:    "internal/platform",
		forbid: []string{"net", "net/http"},
		why:    "platform detection reads local files; it must not read network state",
	},
}

// collectorPackages returns the import paths of the per-source collectors.
// internal/discovery/parsers is shared and therefore not a collector.
func collectorPackages(pkgs map[string][]string) []string {
	var out []string
	for pkg := range pkgs {
		if !strings.HasPrefix(pkg, "internal/discovery/") {
			continue
		}
		rest := strings.TrimPrefix(pkg, "internal/discovery/")
		if rest == "parsers" || strings.Contains(rest, "/") {
			continue
		}
		out = append(out, pkg)
	}
	return out
}

// imports lists the non-test imports of every package in the module.
func imports(t *testing.T) map[string][]string {
	t.Helper()
	cmd := exec.Command("go", "list", "-f", `{{.ImportPath}}|{{join .Imports " "}}`, "./...")
	cmd.Dir = moduleRoot(t)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	pkgs := make(map[string][]string)
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "|", 2)
		importPath := strings.TrimPrefix(parts[0], modulePrefix)
		var deps []string
		if len(parts) == 2 && strings.TrimSpace(parts[1]) != "" {
			for dep := range strings.FieldsSeq(parts[1]) {
				deps = append(deps, strings.TrimPrefix(dep, modulePrefix))
			}
		}
		pkgs[importPath] = deps
	}
	return pkgs
}

const modulePrefix = "github.com/lanory/lanory/"

func moduleRoot(t *testing.T) string {
	t.Helper()
	// CI builds with -trimpath, so runtime.Caller reports the import path, not
	// a filesystem path. The working directory of a test is its package
	// directory, so walk up until the module's go.mod turns up.
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test's working directory")
		}
		dir = parent
	}
}

// TestImportBoundaries enforces the package boundaries documented in
// docs/architecture.md.
func TestImportBoundaries(t *testing.T) {
	pkgs := imports(t)
	for _, b := range boundaries {
		deps, ok := pkgs[b.pkg]
		if !ok {
			t.Errorf("%s: package not found by go list", b.pkg)
			continue
		}
		for _, forbidden := range b.forbid {
			for _, dep := range deps {
				if dep == forbidden {
					t.Errorf("%s imports %s: %s", b.pkg, forbidden, b.why)
				}
			}
		}
	}
}

// TestCollectorsDoNotImportEachOther enforces "one source each" from the
// package table: a collector must not build on another collector.
func TestCollectorsDoNotImportEachOther(t *testing.T) {
	pkgs := imports(t)
	collectors := collectorPackages(pkgs)
	if len(collectors) < 2 {
		t.Fatalf("expected several collector packages, found %v", collectors)
	}
	for _, pkg := range collectors {
		for _, dep := range pkgs[pkg] {
			if dep == pkg {
				continue
			}
			for _, other := range collectors {
				if dep == other {
					t.Errorf("%s imports %s: collectors must not import each other", pkg, other)
				}
			}
		}
	}
}
