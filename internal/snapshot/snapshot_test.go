package snapshot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	output, err := git(dir, []string{
		"GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@localhost", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@localhost",
	}, args...)
	if err != nil {
		t.Fatal(err)
	}
	return output
}

func write(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestTakesTheFilesAsTheyAreAndLeavesTheRepositoryAlone(t *testing.T) {
	root := t.TempDir()
	run(t, root, "init", "--quiet", "-b", "main")
	write(t, root, ".gitignore", ".env\n")
	write(t, root, "changed", "old")
	write(t, root, "deleted", "old")
	run(t, root, "add", ".")
	run(t, root, "-c", "commit.gpgSign=false", "commit", "--quiet", "-m", "first")
	write(t, root, "changed", "new")
	write(t, root, "app/added", "new")
	write(t, root, ".env", "SECRET=1")
	if err := os.Remove(filepath.Join(root, "deleted")); err != nil {
		t.Fatal(err)
	}
	write(t, root, " app/spaced", "new")
	head, status := run(t, root, "rev-parse", "HEAD"), run(t, root, "status", "--porcelain")

	taken, err := Take(filepath.Join(root, "app"))
	if err != nil {
		t.Fatal(err)
	}
	if files := run(t, root, "ls-tree", "-r", "--name-only", taken.Commit); files != " app/spaced\n.gitignore\napp/added\nchanged" {
		t.Errorf("the snapshot holds:\n%s", files)
	}
	if content := run(t, root, "show", taken.Commit+":changed"); content != "new" {
		t.Errorf("a changed file went as %q", content)
	}
	if taken.Dir != "app" || taken.Branch != "main" {
		t.Errorf("folder %q on branch %q", taken.Dir, taken.Branch)
	}
	if spaced, err := Take(filepath.Join(root, " app")); err != nil || spaced.Dir != " app" {
		t.Errorf("a name that begins with a space became %q, %v", spaced.Dir, err)
	}
	for path, want := range map[string]bool{"app": true, "app/added": true, ".env": false, "missing": false} {
		if holds, err := taken.Holds(path); err != nil || holds != want {
			t.Errorf("holds %s: %v, %v", path, holds, err)
		}
	}
	if run(t, root, "rev-parse", "HEAD") != head || run(t, root, "status", "--porcelain") != status {
		t.Error("taking the snapshot changed the repository")
	}
	if identity := run(t, root, "log", "-1", "--format=%an %ae %cn %ce", taken.Commit); strings.Contains(identity, "a@") {
		t.Errorf("the snapshot is signed by the author: %s", identity)
	}

	run(t, root, "add", ".")
	run(t, root, "-c", "commit.gpgSign=false", "commit", "--quiet", "-m", "second")
	again, err := Take(root)
	if err != nil {
		t.Fatal(err)
	}
	if again.Tree != taken.Tree {
		t.Error("committing the same files changed their hash")
	}
}
