package worker

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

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

var placeholder = regexp.MustCompile(`\{(lane|port|cpus)(?:\+(\d+))?\}`)

// expand fills {lane}, {port}, {cpus} and sums such as {port+90} in a setting.
func expand(text string, lane int, job proto.Job) string {
	values := map[string]int{"lane": lane, "port": firstPort + lane*portsPerLane, "cpus": job.CPUs}
	return placeholder.ReplaceAllStringFunc(text, func(match string) string {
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
	return repository, git("", "init", "--quiet", "--bare", "--object-format="+format, repository)
}

// checkout puts the job's files into the lane's folder of the project. What git ignores stays
// there from earlier runs, apart from the artifacts, which would pass for this run's.
func (worker *Worker) checkout(job proto.Job, lane int) (string, error) {
	folder := filepath.Join(worker.root, "lanes", home(job.Project, proto.Format(job.Commit)), strconv.Itoa(lane))
	if err := worker.ensureCheckout(folder, job); err != nil {
		return "", err
	}
	if err := git(folder, "checkout", "--quiet", "--force", "--detach", job.Commit); err != nil {
		return "", err
	}
	if err := git(folder, "clean", "-ffd", "--quiet"); err != nil {
		return "", err
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return "", err
	}
	defer root.Close()
	for _, artifact := range job.Artifacts {
		if err := root.RemoveAll(artifact); err != nil {
			return "", err
		}
	}
	return folder, nil
}

func (worker *Worker) ensureCheckout(folder string, job proto.Job) error {
	worker.creating.Lock()
	defer worker.creating.Unlock()
	if _, err := os.Stat(filepath.Join(folder, ".git")); err == nil {
		return nil
	}
	repository := worker.repository(job.Project, proto.Format(job.Commit))
	return git(repository, "worktree", "add", "--quiet", "--force", "--detach", folder, job.Commit)
}

func git(dir string, args ...string) error {
	command := exec.Command("git", args...)
	command.Dir = dir
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(output)))
	}
	return nil
}
