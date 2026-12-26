package snapshot

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dani-polani/heavylane/internal/proto"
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

func TestSendsTheFilesAndNothingElse(t *testing.T) {
	folder := t.TempDir()
	root, library, worker := filepath.Join(folder, "shop"), filepath.Join(folder, "library.git"), filepath.Join(folder, "worker.git")
	run(t, folder, "init", "--quiet", "--bare", "-b", "main", library)
	run(t, folder, "init", "--quiet", "--bare", worker)
	run(t, folder, "clone", "--quiet", library, filepath.Join(folder, "copy"))
	write(t, folder, "copy/lib", "published")
	run(t, filepath.Join(folder, "copy"), "add", ".")
	run(t, filepath.Join(folder, "copy"), "-c", "commit.gpgSign=false", "commit", "--quiet", "-m", "first")
	run(t, filepath.Join(folder, "copy"), "push", "--quiet", "origin", "HEAD:main")
	published := run(t, library, "rev-parse", "main")

	run(t, folder, "init", "--quiet", "-b", "main", root)
	if _, err := Take(root); err != nil {
		t.Errorf("a repository without a commit: %v", err)
	}
	run(t, root, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", "-b", "main", library, "lib")
	write(t, root, "lib/lib", "private work in progress")
	run(t, filepath.Join(root, "lib"), "-c", "commit.gpgSign=false", "commit", "--quiet", "-am", "unfinished")
	run(t, root, "add", ".")
	run(t, root, "-c", "commit.gpgSign=false", "commit", "--quiet", "-m", "first")
	run(t, root, "-c", "tag.gpgSign=false", "tag", "-a", "-m", "mine", "v1")
	for setting, value := range map[string]string{"submodule.recurse": "true", "push.followTags": "true", "push.gpgSign": "true"} {
		run(t, root, "config", setting, value)
	}

	taken, err := Take(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := taken.Push(worker, "ssh"); err != nil {
		t.Fatal(err)
	}
	if now := run(t, library, "rev-parse", "main"); now != published {
		t.Error("the submodule's unfinished commit went to its remote")
	}
	if refs := run(t, worker, "for-each-ref", "--format=%(refname)"); refs != taken.Ref+"\n"+proto.TreeRef(taken.Ref) {
		t.Errorf("the worker got %s", refs)
	}
	if count := run(t, worker, "rev-list", "--count", taken.Ref); count != "1" {
		t.Errorf("%s commits went, want the snapshot alone", count)
	}
}

func TestSendsAgainOnlyWhatChanged(t *testing.T) {
	folder := t.TempDir()
	root, worker := filepath.Join(folder, "shop"), filepath.Join(folder, "worker.git")
	run(t, folder, "init", "--quiet", "--bare", worker)
	// Each push stays in a pack of its own.
	run(t, worker, "config", "receive.unpackLimit", "1")
	run(t, worker, "config", "receive.autoGC", "false")
	run(t, folder, "init", "--quiet", root)
	big := make([]byte, 1<<20)
	_, _ = rand.Read(big)
	write(t, root, "big", string(big))
	for _, content := range []string{"one", "two", "three"} {
		write(t, root, "small", content)
		taken, err := Take(root)
		if err != nil {
			t.Fatal(err)
		}
		if err := taken.Push(worker, "ssh"); err != nil {
			t.Fatal(err)
		}
	}
	packs, _ := filepath.Glob(filepath.Join(worker, "objects", "pack", "*.pack"))
	var size int64
	for _, pack := range packs {
		info, err := os.Stat(pack)
		if err != nil {
			t.Fatal(err)
		}
		size += info.Size()
	}
	if len(packs) != 3 || size > 1<<20+1<<16 {
		t.Errorf("three pushes of a megabyte came as %d packs of %d bytes together", len(packs), size)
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
		if holds, err := Holds(root, path); err != nil || holds != want {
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
