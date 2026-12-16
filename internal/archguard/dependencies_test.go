package archguard

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// allowedDirectDependencies is the dependency budget from docs/development.md:
// the standard library plus these modules. Adding another one is
// a deliberate change that must edit this list, which makes the cost visible in
// review instead of in a sentence nobody reads.
var allowedDirectDependencies = map[string]bool{
	"github.com/gosnmp/gosnmp": true, // SNMPv3 USM and BER for authenticated, encrypted bridge reads.
	"modernc.org/sqlite":       true,
	"gopkg.in/yaml.v3":         true,
	"golang.org/x/net":         true,
}

// TestDirectDependencies enforces "no new dependency without a reason".
func TestDirectDependencies(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(moduleRoot(t), "go.mod"))
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	direct := directRequires(string(data))
	if len(direct) == 0 {
		t.Fatal("no direct dependencies parsed from go.mod")
	}
	var unexpected []string
	for _, dep := range direct {
		if !allowedDirectDependencies[dep] {
			unexpected = append(unexpected, dep)
		}
	}
	sort.Strings(unexpected)
	if len(unexpected) > 0 {
		t.Errorf("unexpected direct dependencies: %v", unexpected)
		t.Errorf("update allowedDirectDependencies and explain the new dependency in the PR")
	}
}

// directRequires returns the module paths in go.mod that are not marked
// "// indirect".
func directRequires(gomod string) []string {
	var out []string
	inBlock := false
	for line := range strings.SplitSeq(gomod, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		if strings.HasPrefix(line, "require (") {
			inBlock = true
			continue
		}
		if inBlock && line == ")" {
			inBlock = false
			continue
		}
		var fields []string
		switch {
		case inBlock:
			fields = strings.Fields(line)
		case strings.HasPrefix(line, "require "):
			fields = strings.Fields(strings.TrimPrefix(line, "require "))
		default:
			continue
		}
		if len(fields) < 2 || strings.Contains(line, "// indirect") {
			continue
		}
		out = append(out, fields[0])
	}
	return out
}
