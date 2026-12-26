package worker

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/dani-polani/heavylane/internal/proto"
	"github.com/dani-polani/heavylane/internal/queue"
)

func TestForgetsOldRunsWithTheirCode(t *testing.T) {
	root := t.TempDir()
	worker, err := New(Settings{Name: "heavylane-store-test", Root: root, Capacity: queue.Capacity{CPUs: 1, Memory: 1}, Keep: time.Hour})
	if err != nil {
		t.Skip("needs a systemd user session")
	}
	repository, err := worker.ensureRepository("shop", "sha1")
	if err != nil {
		t.Fatal(err)
	}
	tree := strings.TrimSpace(run(t, repository, "hash-object", "-t", "tree", "-w", "/dev/null"))
	commit := strings.TrimSpace(run(t, repository, "-c", "user.name=t", "-c", "user.email=t@localhost", "commit-tree", tree, "-m", "files"))
	for _, ref := range []string{"refs/heavylane/old", "refs/heavylane/new"} {
		run(t, repository, "update-ref", ref, commit)
		if _, err := worker.submit(proto.Job{Project: "shop", Commit: commit, Ref: ref, CPUs: 1, Memory: 1}, true); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	worker.finish(worker.runs[1], proto.Passed, 0, "")
	worker.finish(worker.runs[2], proto.Passed, 0, "")
	worker.runs[1].Finished = now.Add(-2 * time.Hour)

	if err := worker.forget(now); err != nil {
		t.Fatal(err)
	}
	if refs := strings.TrimSpace(run(t, repository, "for-each-ref", "--format=%(refname)")); refs != "refs/heavylane/new" {
		t.Errorf("refs left: %s", refs)
	}
	if _, err := os.Stat(worker.folder(1)); !os.IsNotExist(err) {
		t.Error("the old run's folder is still there")
	}
	if len(worker.list()) != 1 {
		t.Errorf("%d runs left, want 1", len(worker.list()))
	}
}

func TestTheMostImportantClientSetsThePriority(t *testing.T) {
	worker, err := New(Settings{Name: "heavylane-priority-test", Root: t.TempDir(), Capacity: queue.Capacity{CPUs: 1, Memory: 1}, Keep: time.Hour})
	if err != nil {
		t.Skip("needs a systemd user session")
	}
	if _, err := worker.ensureRepository("shop", "sha1"); err != nil {
		t.Fatal(err)
	}
	job := proto.Job{Project: "shop", Ref: "refs/heavylane/first", CPUs: 1, Memory: 1, Priority: proto.Low}
	first, err := worker.submit(job, false)
	if err != nil {
		t.Fatal(err)
	}
	job.Ref, job.Priority = "refs/heavylane/second", proto.High
	second, err := worker.submit(job, false)
	if err != nil {
		t.Fatal(err)
	}
	if second != first || first.Job.Priority != proto.High {
		t.Errorf("run %d with priority %s, want run 1 with high", second.ID, second.Job.Priority)
	}
}

func TestTheLatestWordOnACheckCounts(t *testing.T) {
	worker, err := New(Settings{Name: "heavylane-word-test", Root: t.TempDir(), Capacity: queue.Capacity{CPUs: 1, Memory: 1}, Keep: time.Hour})
	if err != nil {
		t.Skip("needs a systemd user session")
	}
	if _, err := worker.ensureRepository("shop", "sha1"); err != nil {
		t.Fatal(err)
	}
	submit := func(ref string, again bool) *tracked {
		t.Helper()
		run, err := worker.submit(proto.Job{Project: "shop", Ref: "refs/heavylane/" + ref, CPUs: 1, Memory: 1}, again)
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	first, second := submit("first", false), submit("second", true)
	if joined := submit("joined", false); joined != second {
		t.Fatalf("joined run %d, want the later one", joined.ID)
	}
	second.Started, first.Started = time.Now(), time.Now()
	worker.finish(second, proto.Passed, 0, "")
	worker.finish(first, proto.Failed, 8, "")
	if worker.answering(first.Job.Key()) != nil {
		t.Error("a pass stands although a run that ended later failed")
	}
	if repeated := submit("joined", false); repeated != second {
		t.Errorf("a repeated request got run %d, want the one it had joined", repeated.ID)
	}
	if fresh := submit("fresh", false); fresh == first || fresh == second {
		t.Errorf("a new request got run %d, which has ended", fresh.ID)
	}
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = dir
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
	return string(output)
}
