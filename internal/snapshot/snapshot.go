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

	"github.com/dani-polani/heavylane/internal/proto"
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
	branch, err := git(root, nil, "branch", "--show-current")
	if err != nil {
		return Snapshot{}, err
	}
	if branch == "" {
		branch = "(no branch)"
	}

	tree, err := writeTree(root)
	if err != nil {
		return Snapshot{}, err
	}
	// The identity is made up: the commit is never part of the project's history. It has no parent, so
	// the history stays here, and a shallow clone or one without a commit yet will do.
	identity := []string{
		"GIT_AUTHOR_NAME=heavylane", "GIT_AUTHOR_EMAIL=heavylane@localhost",
		"GIT_COMMITTER_NAME=heavylane", "GIT_COMMITTER_EMAIL=heavylane@localhost",
	}
	commit, err := git(root, identity, "-c", "commit.gpgSign=false", "commit-tree", tree, "-m", "Files sent to the worker")
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Root: root, Dir: filepath.Clean("./" + below), Branch: branch, Commit: commit, Tree: tree, Ref: "refs/heavylane/" + rand.Text()}, nil
}

// Changed tells whether the files are others now than when the snapshot was taken.
func (snapshot Snapshot) Changed() (bool, error) {
	tree, err := writeTree(snapshot.Root)
	return tree != snapshot.Tree, err
}

// writeTree records the files as they are now and returns git's name for them.
func writeTree(root string) (string, error) {
	private, err := os.MkdirTemp("", "heavylane-index-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(private)
	index := filepath.Join(private, "index")
	if err := copyIndex(root, index); err != nil {
		return "", err
	}
	env := []string{"GIT_INDEX_FILE=" + index}
	if _, err := git(root, env, "add", "--all", "--sparse"); err != nil {
		return "", err
	}
	return git(root, env, "write-tree")
}

// Holds tells whether the repository has files of its own at a path from its root: those git tracks,
// and new ones it doesn't ignore.
func Holds(root, path string) (bool, error) {
	files, err := git(root, nil, "--literal-pathspecs", "ls-files", "--cached", "--others", "--exclude-standard", "--", filepath.Clean(path))
	return files != "", err
}

// Push sends the snapshot, and nothing else, to a repository on the worker, over the given ssh command.
// The author's settings for pushing are for other places: they could send tags or the commits of
// submodules along, sign the push, or take another key.
func (snapshot Snapshot) Push(remote, ssh string) error {
	_, err := git(snapshot.Root, []string{"GIT_SSH_COMMAND=" + ssh}, "-c", "push.pushOption=", "push", "--quiet", "--no-verify", "--atomic",
		"--recurse-submodules=no", "--no-follow-tags", "--no-signed", remote,
		snapshot.Commit+":"+snapshot.Ref, snapshot.Tree+":"+proto.TreeRef(snapshot.Ref))
	return err
}

// copyIndex starts from the author's index, so git rehashes only the files that changed since.
func copyIndex(root, to string) error {
	path, err := git(root, nil, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return err
	}
	index, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // Nothing was ever added here, and git takes a missing index for an empty one.
	}
	if err != nil {
		return err
	}
	defer index.Close()
	copied, err := os.Create(to)
	if err != nil {
		return err
	}
	defer copied.Close()
	if _, err := io.Copy(copied, index); err != nil {
		return err
	}
	// Git rereads files changed after the index was written. A newer copy would hide such a change.
	written, err := index.Stat()
	if err != nil {
		return err
	}
	return os.Chtimes(to, written.ModTime(), written.ModTime())
}

func git(dir string, env []string, args ...string) (string, error) {
	command := exec.Command("git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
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
