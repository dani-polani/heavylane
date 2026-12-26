// Package snapshot takes a project's files as they are on disk, uncommitted changes and new files
// included, without touching the author's index, branch or working folder.
package snapshot

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type Snapshot struct {
	Root   string
	Dir    string
	Branch string
	Commit string
	Tree   string
	// Ref keeps the commit alive in the worker's repository until its run is forgotten. No two
	// snapshots share one, even of the same files.
	Ref string
}

// Root returns the top folder of the repository around dir.
func Root(dir string) (string, error) { return git(dir, nil, "rev-parse", "--show-toplevel") }

// Take records the files git would commit from the repository around dir. Ignored files, .env among
// them, stay out.
func Take(dir string) (Snapshot, error) {
	root, err := Root(dir)
	if err != nil {
		return Snapshot{}, err
	}
	below, err := git(dir, nil, "rev-parse", "--show-prefix")
	if err != nil {
		return Snapshot{}, err
	}
	branch, err := git(root, nil, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return Snapshot{}, err
	}

	index, err := copyIndex(root)
	if err != nil {
		return Snapshot{}, err
	}
	defer os.Remove(index)
	env := []string{"GIT_INDEX_FILE=" + index}
	if _, err := git(root, env, "add", "--all"); err != nil {
		return Snapshot{}, err
	}
	tree, err := git(root, env, "write-tree")
	if err != nil {
		return Snapshot{}, err
	}
	// The identity is made up: the commit is never part of the project's history.
	identity := []string{
		"GIT_AUTHOR_NAME=heavylane", "GIT_AUTHOR_EMAIL=heavylane@localhost",
		"GIT_COMMITTER_NAME=heavylane", "GIT_COMMITTER_EMAIL=heavylane@localhost",
	}
	commit, err := git(root, identity, "-c", "commit.gpgSign=false", "commit-tree", tree, "-p", "HEAD", "-m", "Files sent to the worker")
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Root: root, Dir: filepath.Clean("./" + below), Branch: branch, Commit: commit, Tree: tree, Ref: "refs/heavylane/" + rand.Text()}, nil
}

// Holds tells whether the snapshot has files at a path from its root.
func (snapshot Snapshot) Holds(path string) (bool, error) {
	files, err := git(snapshot.Root, nil, "--literal-pathspecs", "ls-tree", "-r", "--name-only", snapshot.Tree, "--", filepath.Clean(path))
	return files != "", err
}

// Push sends the snapshot to a repository on the worker.
func (snapshot Snapshot) Push(remote string) error {
	_, err := git(snapshot.Root, nil, "push", "--quiet", "--no-verify", remote, snapshot.Commit+":"+snapshot.Ref)
	return err
}

// copyIndex starts from the author's index, so git rehashes only the files that changed since.
func copyIndex(root string) (string, error) {
	path, err := git(root, nil, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return "", err
	}
	copied, err := os.CreateTemp("", "heavylane-index-")
	if err != nil {
		return "", err
	}
	defer copied.Close()
	index, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		// A repository nothing was ever added to. Git takes a missing index for an empty one, and
		// an empty file for a broken one.
		return copied.Name(), os.Remove(copied.Name())
	}
	if err != nil {
		return "", err
	}
	defer index.Close()
	if _, err := io.Copy(copied, index); err != nil {
		return "", err
	}
	// Git rereads files changed after the index was written. A newer copy would hide such a change.
	written, err := index.Stat()
	if err != nil {
		return "", err
	}
	return copied.Name(), os.Chtimes(copied.Name(), written.ModTime(), written.ModTime())
}

func git(dir string, env []string, args ...string) (string, error) {
	command := exec.Command("git", args...)
	command.Dir = dir
	command.Env = append(os.Environ(), env...)
	var complaint bytes.Buffer
	command.Stderr = &complaint
	output, err := command.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(complaint.String()))
	}
	// Only git's own line end goes: the name of a folder may begin or end with a space.
	return strings.TrimSuffix(string(output), "\n"), nil
}
