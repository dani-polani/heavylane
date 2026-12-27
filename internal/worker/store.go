package worker

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/dani-polani/heavylane/internal/proto"
)

// Every run has a folder: run.json, its log, and the archive of its artifacts.
func (worker *Worker) folder(run int) string {
	return filepath.Join(worker.root, "runs", strconv.Itoa(run))
}
func (worker *Worker) logPath(run int) string { return filepath.Join(worker.folder(run), "log") }
func (worker *Worker) archivePath(run int) string {
	return filepath.Join(worker.folder(run), "artifacts.tar.gz")
}

// save writes through a second file, so a crash leaves the old state or the new one.
func (worker *Worker) save(run proto.Run) error {
	content, err := json.MarshalIndent(run, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(worker.folder(run.ID), "run.json")
	file, err := os.OpenFile(path+".new", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(content)
	// Without the sync a power cut can leave the new name on an empty file.
	if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

// load reads the runs of the worker before this one. Those it didn't finish go back to waiting.
func (worker *Worker) load() error {
	recorded := map[int]bool{}
	err := worker.history(func(run proto.Run) error {
		recorded[run.ID] = true
		worker.last = max(worker.last, run.ID)
		return nil
	})
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(filepath.Join(worker.root, "runs"))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		id, err := strconv.Atoi(entry.Name())
		if err != nil {
			log.Printf("%s among the runs is none, left alone", entry.Name())
			continue
		}
		worker.last = max(worker.last, id)
		run := &tracked{left: time.Now(), recorded: recorded[id]}
		content, err := os.ReadFile(filepath.Join(worker.folder(id), "run.json"))
		if err == nil {
			err = json.Unmarshal(content, &run.Run)
		}
		if err != nil {
			// The machine stopped while the run was being written. One such run must not hold up the rest.
			log.Printf("run %d can't be read and is left out: %v", id, err)
			continue
		}
		if run.State == proto.Running {
			if err := worker.note(id, "the worker restarted, starting over"); err != nil {
				return err
			}
			run.State, run.Started = proto.Waiting, time.Time{}
			if err := worker.save(run.Run); err != nil {
				return err
			}
		}
		worker.runs[id] = run
	}
	return nil
}

func (worker *Worker) note(run int, text string) error {
	log, err := os.OpenFile(worker.logPath(run), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	_, err = fmt.Fprintln(log, "heavylane: "+text)
	return err
}

// forget drops the runs that finished long ago, with the code pushed for them. The history keeps them in
// brief.
func (worker *Worker) forget(now time.Time) error {
	for _, run := range worker.runs {
		if run.State != proto.Finished || now.Sub(run.Finished) <= worker.keep {
			continue
		}
		if !run.recorded {
			if err := worker.record(run.Run); err != nil {
				return err
			}
			run.recorded = true
		}
		if err := os.RemoveAll(worker.folder(run.ID)); err != nil {
			return err
		}
		delete(worker.runs, run.ID)
		maps.DeleteFunc(worker.joined, func(_ string, joined *tracked) bool { return joined == run })
		if err := worker.discard(run.Job); err != nil {
			return err
		}
	}
	return nil
}

// discard lets git drop the code pushed for a job.
func (worker *Worker) discard(job proto.Job) error {
	return drop(worker.repository(job.Project, proto.Format(job.Commit)), job.Ref)
}

func drop(repository, ref string) error {
	return errors.Join(git("", "--git-dir="+repository, "update-ref", "-d", ref), git("", "--git-dir="+repository, "update-ref", "-d", proto.TreeRef(ref)))
}

// prune drops code no run came for: its client went away between the push and the request.
func (worker *Worker) prune(now time.Time) error {
	worker.mutex.Lock()
	claimed := map[string]bool{}
	for _, run := range worker.runs {
		claimed[run.Job.Ref] = true
	}
	worker.mutex.Unlock()
	repositories, err := filepath.Glob(filepath.Join(worker.root, "repos", "*.git"))
	if err != nil {
		return err
	}
	for _, repository := range repositories {
		refs, err := exec.Command("git", "--git-dir="+repository, "for-each-ref", "--format=%(refname) %(committerdate:unix)", "refs/heavylane/").Output()
		if err != nil {
			return err
		}
		for line := range strings.Lines(string(refs)) {
			ref, date, _ := strings.Cut(strings.TrimSpace(line), " ")
			if proto.IsTreeRef(ref) {
				continue // It goes with its commit, and has no date.
			}
			seconds, err := strconv.ParseInt(date, 10, 64)
			if err != nil {
				return err
			}
			if claimed[ref] || now.Sub(time.Unix(seconds, 0)) <= unclaimed {
				continue
			}
			if err := drop(repository, ref); err != nil {
				return err
			}
		}
	}
	return nil
}
