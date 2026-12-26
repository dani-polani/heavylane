package worker

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dani-polani/heavylane/internal/proto"
)

const (
	// Each lane has a block of ports, so runs side by side never meet on one.
	firstPort    = 21000
	portsPerLane = 100
)

// freeLane returns the lowest lane no run holds. Low numbers come back often, so their checkouts
// stay warm: dependencies installed, caches filled.
func freeLane(taken map[int]bool) int {
	lane := 0
	for taken[lane] {
		lane++
	}
	return lane
}

var placeholder = regexp.MustCompile(`\$?\{(lane|port|cpus)(?:\+(\d+))?\}`)

// expand fills {lane}, {port}, {cpus} and sums such as {port+90} in a setting. After a dollar sign they
// are the shell's.
func expand(text string, lane int, job proto.Job) string {
	values := map[string]int{"lane": lane, "port": firstPort + lane*portsPerLane, "cpus": job.CPUs}
	return placeholder.ReplaceAllStringFunc(text, func(match string) string {
		if match[0] == '$' {
			return match
		}
		parts := placeholder.FindStringSubmatch(match)
		add, _ := strconv.Atoi(parts[2]) // Digits or nothing, by the expression.
		return strconv.Itoa(values[parts[1]] + add)
	})
}

// home names a project's repository and its lanes. A repository holds hashes of one format, so a
// project that changed its format gets others.
func home(project, format string) string {
	if format == "sha1" {
		return project
	}
	return project + "." + format
}

func (worker *Worker) repository(project, format string) string {
	return filepath.Join(worker.root, "repos", home(project, format)+".git")
}

func (worker *Worker) ensureRepository(project, format string) (string, error) {
	worker.creating.Lock()
	defer worker.creating.Unlock()
	repository := worker.repository(project, format)
	if _, err := os.Stat(repository); err == nil {
		return repository, nil
	}
	// Made beside its place, so one half made on a full disk is never taken for a repository.
	begun := repository + ".new"
	if err := os.RemoveAll(begun); err != nil {
		return "", err
	}
	if err := git("", "init", "--quiet", "--bare", "--object-format="+format, begun); err != nil {
		return "", err
	}
	return repository, os.Rename(begun, repository)
}

// checkout puts the job's files into the lane's folder of the project and returns the folder.
func (worker *Worker) checkout(job proto.Job, lane int) (string, error) {
	project := home(job.Project, proto.Format(job.Commit))
	folder := filepath.Join(worker.root, "lanes", project, strconv.Itoa(lane))
	err := worker.refresh(folder, job)
	if err == nil {
		return folder, nil
	}
	// An earlier run can leave what git can't get past: its own lock, a folder nobody may write to, the
	// files of a container. The lane starts anew without them.
	log.Printf("%s, lane %d starts anew: %v", project, lane, err)
	aside := filepath.Join(worker.root, "trash", fmt.Sprintf("%s-%d-%d", project, lane, time.Now().UnixNano()))
	_ = os.Chmod(folder, 0o700) // A folder nobody may write to can't be moved.
	if err := os.Rename(folder, aside); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	go worker.emptyTrash()
	return folder, worker.refresh(folder, job)
}

// refresh makes the lane's folder hold the job's files. What git ignores stays there from earlier
// runs, apart from the artifacts, which would pass for this run's.
func (worker *Worker) refresh(folder string, job proto.Job) error {
	if err := worker.ensureCheckout(folder, job); err != nil {
		return err
	}
	if err := git(folder, "checkout", "--quiet", "--force", "--detach", job.Commit); err != nil {
		return err
	}
	if err := git(folder, "clean", "-ffd", "--quiet"); err != nil {
		return err
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, artifact := range job.Artifacts {
		if err := root.RemoveAll(artifact); err != nil {
			return err
		}
	}
	return nil
}

// emptyTrash deletes the folders put aside, as far as this user may.
func (worker *Worker) emptyTrash() {
	trash := filepath.Join(worker.root, "trash")
	_ = filepath.WalkDir(trash, func(path string, entry fs.DirEntry, _ error) error {
		if entry != nil && entry.IsDir() {
			_ = os.Chmod(path, 0o700)
		}
		return nil
	})
	entries, err := os.ReadDir(trash)
	for _, entry := range entries {
		err = errors.Join(err, os.RemoveAll(filepath.Join(trash, entry.Name())))
	}
	if err != nil {
		log.Printf("left in %s: %v", trash, err)
	}
}

func (worker *Worker) ensureCheckout(folder string, job proto.Job) error {
	worker.creating.Lock()
	defer worker.creating.Unlock()
	if _, err := os.Stat(filepath.Join(folder, ".git")); err == nil {
		return nil
	}
	repository := worker.repository(job.Project, proto.Format(job.Commit))
	// Forced twice, it also replaces a lane that is gone and was locked.
	return git("", "--git-dir="+repository, "worktree", "add", "--quiet", "--force", "--force", "--detach", folder, job.Commit)
}

// git runs without the project's hooks: a prepare step may have installed some, and here they would
// work outside every limit. A bare repository is named with --git-dir, since a user's settings can
// forbid git to find one by itself.
func git(dir string, args ...string) error {
	command := exec.Command("git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
	command.Dir = dir
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(output)))
	}
	return nil
}
