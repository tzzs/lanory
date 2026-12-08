package archguard

import (
	"os/exec"
	"strings"
	"testing"
)

// neverCommit lists the paths docs/development.md says must never be committed.
// The list is checked two ways: the path is ignored even when it exists (the
// .gitignore rule is present), and no tracked file resolves into it.
var neverCommit = []string{
	"fixtures/private/snapshot.txt",
	"docs/lanory.md",
	"lanory.db",
	"web/dist/index.html",
	"internal/api/webapp/assets/app.js",
}

// TestPrivatePathsAreIgnored enforces "Never commit fixtures/private/,
// docs/lanory.md, a database file, or web/dist" from docs/development.md.
func TestPrivatePathsAreIgnored(t *testing.T) {
	root := moduleRoot(t)
	for _, path := range neverCommit {
		cmd := exec.Command("git", "check-ignore", "-q", "--no-index", path)
		cmd.Dir = root
		if err := cmd.Run(); err != nil {
			t.Errorf("%s is not ignored by .gitignore", path)
		}
	}
}

// TestNoPrivatePathsTracked is the other half: even if a file appears before
// the ignore rule, it must not end up in the index.
func TestNoPrivatePathsTracked(t *testing.T) {
	cmd := exec.Command("git", "ls-files")
	cmd.Dir = moduleRoot(t)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	for path := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		switch {
		case strings.HasPrefix(path, "fixtures/private/"):
			t.Errorf("tracked private fixture: %s", path)
		case path == "docs/lanory.md":
			t.Errorf("tracked private product brief: %s", path)
		case strings.HasSuffix(path, ".db") || strings.HasSuffix(path, ".db-wal") || strings.HasSuffix(path, ".db-shm"):
			t.Errorf("tracked database file: %s", path)
		case strings.HasPrefix(path, "web/dist/") || strings.HasPrefix(path, "internal/api/webapp/assets/") || path == "internal/api/webapp/index.html":
			t.Errorf("tracked build artifact: %s", path)
		}
	}
}
