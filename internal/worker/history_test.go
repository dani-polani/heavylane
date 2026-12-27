package worker

import (
	"bytes"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/dani-polani/heavylane/internal/proto"
	"github.com/dani-polani/heavylane/internal/queue"
)

func remembered(t *testing.T, worker *Worker) []proto.Run {
	t.Helper()
	var runs []proto.Run
	if err := worker.history(func(run proto.Run) error { runs = append(runs, run); return nil }); err != nil {
		t.Fatal(err)
	}
	return runs
}

func TestTheHistoryOutlivesTheRuns(t *testing.T) {
	settings := Settings{Name: "heavylane-history-test", Root: t.TempDir(), Capacity: queue.Capacity{CPUs: 1, Memory: 1}, Keep: time.Hour}
	worker, err := New(settings)
	if err != nil {
		t.Skip("needs a systemd user session")
	}
	if _, err := worker.ensureRepository("shop", "sha1"); err != nil {
		t.Fatal(err)
	}
	job := proto.Job{Project: "shop", Check: "e2e", Label: "main", Argv: []string{"make", "e2e"}, Ref: "refs/heavylane/1", Commit: "1",
		Env: map[string]string{"WORKERS": "8"}, Passed: map[string]string{"TOKEN": "secret"}, Prepare: "npm ci", CPUs: 1, Memory: 1}
	run, err := worker.submit(job, false)
	if err != nil {
		t.Fatal(err)
	}
	worker.finish(run, proto.Failed, 3, "exit code 3")
	later := time.Now().Add(2 * time.Hour)
	if err := worker.forget(later); err != nil {
		t.Fatal(err)
	}

	past := remembered(t, worker)
	if len(past) != 1 || past[0].ID != 1 || past[0].Exit != 3 || !past[0].Finished.Equal(run.Finished) || !slices.Equal(past[0].Job.Argv, job.Argv) {
		t.Fatalf("remembers %+v", past)
	}
	if content, err := os.ReadFile(worker.historyPath()); err != nil || slices.ContainsFunc([]string{"secret", "WORKERS", "npm ci"}, func(gone string) bool { return bytes.Contains(content, []byte(gone)) }) {
		t.Errorf("the history keeps more than it should (%v): %s", err, content)
	}

	// Its number is not given again, though nothing else is left of the run.
	worker, err = New(settings)
	if err != nil {
		t.Fatal(err)
	}
	next, err := worker.submit(job, false)
	if err != nil {
		t.Fatal(err)
	}
	if next.ID != 2 {
		t.Errorf("the run after the forgotten one is %d, want 2", next.ID)
	}
}

func TestAnInterruptedLineOfTheHistoryHarmsNoOther(t *testing.T) {
	worker := &Worker{root: t.TempDir()}
	if err := worker.record(proto.Run{ID: 1, State: proto.Finished}); err != nil {
		t.Fatal(err)
	}
	history, err := os.OpenFile(worker.historyPath(), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := history.WriteString(`{"id":2,"job":{"pro`); err != nil {
		t.Fatal(err)
	}
	history.Close()
	if past := remembered(t, worker); len(past) != 1 {
		t.Errorf("remembers %+v, want run 1", past)
	}
	for _, id := range []int{2, 3} {
		if err := worker.record(proto.Run{ID: id, State: proto.Finished}); err != nil {
			t.Fatal(err)
		}
	}
	var ids []int
	for _, run := range remembered(t, worker) {
		ids = append(ids, run.ID)
	}
	if !slices.Equal(ids, []int{1, 2, 3}) {
		t.Errorf("remembers runs %v, want 1, 2 and 3", ids)
	}
}
