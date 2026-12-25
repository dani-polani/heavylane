package worker

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/dani-polani/heavylane/internal/proto"
	"github.com/dani-polani/heavylane/internal/snapshot"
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
	if err := os.WriteFile(path+".new", content, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

// load reads the runs of the worker before this one. Those it didn't finish go back to waiting.
func (worker *Worker) load() error {
	entries, err := os.ReadDir(filepath.Join(worker.root, "runs"))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		id, err := strconv.Atoi(entry.Name())
		if err != nil {
			return fmt.Errorf("unexpected %s among the runs", entry.Name())
		}
		worker.last = max(worker.last, id)
		content, err := os.ReadFile(filepath.Join(worker.folder(id), "run.json"))
		if err != nil {
			return err
		}
		run := &tracked{Run: proto.Run{}, left: time.Now()}
		if err := json.Unmarshal(content, &run.Run); err != nil {
			return fmt.Errorf("run %d: %w", id, err)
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

// forget drops the runs that finished long ago, with the code pushed for them.
func (worker *Worker) forget(now time.Time) error {
	kept := map[string]bool{}
	var old []*tracked
	for _, run := range worker.runs {
		if run.State == proto.Finished && now.Sub(run.Finished) > worker.keep {
			old = append(old, run)
		} else {
			kept[run.Job.Commit] = true
		}
	}
	for _, run := range old {
		if err := os.RemoveAll(worker.folder(run.ID)); err != nil {
			return err
		}
		delete(worker.runs, run.ID)
		if !kept[run.Job.Commit] {
			if err := git(worker.repository(run.Job.Project), "update-ref", "-d", snapshot.Ref(run.Job.Commit)); err != nil {
				return err
			}
		}
	}
	return nil
}
