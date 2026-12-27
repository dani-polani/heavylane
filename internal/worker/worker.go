// Package worker keeps the queue on the machine that runs the checks.
package worker

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/dani-polani/heavylane/internal/config"
	"github.com/dani-polani/heavylane/internal/proto"
	"github.com/dani-polani/heavylane/internal/queue"
)

const (
	// abandoned is how long a run waits in the queue with nobody following it before it is dropped.
	abandoned = 10 * time.Minute
	// unclaimed is how long pushed code is kept for a client that hasn't asked for its run yet.
	unclaimed = time.Hour
)

type Settings struct {
	// Name begins the names of the scopes the runs live in.
	Name     string
	Root     string
	Capacity queue.Capacity
	// Keep is how long a finished run answers for its code and its log can be read.
	Keep time.Duration
}

type Worker struct {
	name     string
	root     string
	capacity queue.Capacity
	keep     time.Duration
	// started is when this worker did. The environment its runs get is read then.
	started time.Time

	// creating is held while a repository or a checkout is made, which git can't do twice at once.
	creating sync.Mutex

	mutex sync.Mutex
	// changed is closed and replaced whenever a run changes, which wakes everybody who follows one.
	changed chan struct{}
	runs    map[int]*tracked
	// joined says which run answers for a job that wasn't given one of its own, by the job's Ref.
	joined map[string]*tracked
	lanes  map[int]bool
	last   int
}

// tracked is a run with what only the living worker knows about it.
type tracked struct {
	proto.Run
	followers int
	// left is when the last follower went away.
	left      time.Time
	scope     *scope
	cancelled bool
	// unsaved is set while the disk holds an older state of the run.
	unsaved bool
	// recorded is set once the history has the run.
	recorded bool
}

func New(settings Settings) (*Worker, error) {
	worker := &Worker{
		name: settings.Name, root: settings.Root, capacity: settings.Capacity, keep: settings.Keep, started: time.Now(),
		changed: make(chan struct{}), runs: map[int]*tracked{}, joined: map[string]*tracked{}, lanes: map[int]bool{},
	}
	if err := checkSystemd(); err != nil {
		return nil, err
	}
	for _, folder := range []string{"repos", "lanes", "runs", "trash"} {
		if err := os.MkdirAll(filepath.Join(worker.root, folder), 0o700); err != nil {
			return nil, err
		}
	}
	if err := stopAll(worker.name); err != nil {
		return nil, fmt.Errorf("stop the runs left from before: %w", err)
	}
	if err := worker.load(); err != nil {
		return nil, err
	}
	for _, run := range worker.runs {
		if run.State == proto.Waiting && !worker.capacity.Holds(run.Job) {
			worker.finish(run, proto.Broken, 1, worker.tooBig(run.Job).Error())
		}
	}
	return worker, nil
}

// Schedule starts waiting runs as room appears. It never returns.
func (worker *Worker) Schedule() {
	go worker.emptyTrash()
	var pruned time.Time
	for {
		now := time.Now()
		if now.Sub(pruned) > unclaimed {
			pruned = now
			if err := worker.prune(now); err != nil {
				log.Printf("prune code without a run: %v", err)
			}
		}
		worker.mutex.Lock()
		worker.dropAbandoned(now)
		if err := worker.forget(now); err != nil {
			log.Printf("forget old runs: %v", err)
		}
		for _, run := range worker.runs {
			if run.unsaved {
				worker.store(run)
			}
		}
		for worker.startNext(now) {
		}
		changed := worker.changed
		worker.mutex.Unlock()
		select {
		case <-changed:
		case <-time.After(5 * time.Second):
		}
	}
}

func (worker *Worker) dropAbandoned(now time.Time) {
	for _, run := range worker.runs {
		if run.State == proto.Waiting && run.followers == 0 && now.Sub(run.left) > abandoned {
			worker.finish(run, proto.Cancelled, 1, "nobody was waiting for it any more")
		}
	}
}

func (worker *Worker) startNext(now time.Time) bool {
	next, found := queue.Next(worker.in(proto.Waiting), worker.in(proto.Running), worker.capacity, now)
	if !found {
		return false
	}
	run := worker.runs[next.ID]
	lane := freeLane(worker.lanes)
	worker.lanes[lane] = true
	run.State, run.Started, run.scope = proto.Running, now, newScope(worker.name, run.ID)
	worker.changedNow(run)
	go worker.execute(run, lane)
	return true
}

// in lists the runs in a state. The caller holds the mutex.
func (worker *Worker) in(state proto.State) []proto.Run {
	var runs []proto.Run
	for _, run := range worker.runs {
		if run.State == state {
			runs = append(runs, run.Run)
		}
	}
	return runs
}

// changedNow saves a run and wakes its followers. The caller holds the mutex.
func (worker *Worker) changedNow(run *tracked) {
	worker.store(run)
	worker.wake()
}

// store writes a run to the disk. When that fails the schedule tries again.
func (worker *Worker) store(run *tracked) {
	err := worker.save(run.Run)
	if err != nil {
		log.Printf("save run %d: %v", run.ID, err)
	}
	run.unsaved = err != nil
}

// wake lets everybody who follows a run look at it again. The caller holds the mutex.
func (worker *Worker) wake() {
	close(worker.changed)
	worker.changed = make(chan struct{})
}

// finish records how a run ended. The caller holds the mutex.
func (worker *Worker) finish(run *tracked, outcome proto.Outcome, exit int, problem string) {
	run.State, run.Finished = proto.Finished, time.Now()
	run.Outcome, run.Exit, run.Problem = outcome, exit, problem
	worker.changedNow(run)
}

func (worker *Worker) execute(run *tracked, lane int) {
	outcome, exit, problem := worker.perform(run, lane)
	worker.mutex.Lock()
	defer worker.mutex.Unlock()
	delete(worker.lanes, lane)
	if run.cancelled {
		outcome, exit, problem = proto.Cancelled, 1, "cancelled"
	}
	run.PeakMemory, run.CPUTime = run.scope.peak, run.scope.cpu
	worker.finish(run, outcome, exit, problem)
}

// perform runs the command to its end. Only it touches the scope's measurements.
func (worker *Worker) perform(run *tracked, lane int) (proto.Outcome, int, string) {
	broken := func(err error) (proto.Outcome, int, string) {
		log.Printf("run %d: %v", run.ID, err)
		return proto.Broken, 1, err.Error()
	}
	job, scope := run.Job, run.scope
	folder, err := worker.checkout(job, lane)
	if err != nil {
		return broken(err)
	}
	output, err := os.OpenFile(worker.logPath(run.ID), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return broken(err)
	}
	defer output.Close()

	started := filepath.Join(worker.folder(run.ID), "started")
	if err := os.Remove(started); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return broken(err)
	}
	command := scope.command(folder, lane, job, started, output)
	if err := command.Start(); err != nil {
		return broken(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- command.Wait() }()
	for waiting := true; waiting; {
		select {
		case err = <-ended:
			waiting = false
		case <-time.After(500 * time.Millisecond):
			scope.measure()
			worker.mutex.Lock()
			run.PeakMemory, run.CPUTime = scope.peak, scope.cpu
			worker.mutex.Unlock()
			if worker.isCancelled(run) {
				scope.stop()
			}
		}
	}
	// Asked before the scope is stopped: what is left behind and slow to end times out as well, and
	// that says nothing about the command.
	outOfTime := scope.result() == "timeout"
	// Servers and browsers left behind would hold the lane's ports and keep the scope alive.
	scope.stop()
	outOfMemory := scope.result() == "oom-kill"
	scope.forget()

	if _, err := os.Stat(started); err != nil {
		return broken(errors.New("systemd-run couldn't start it, the output above says why"))
	}
	exit := command.ProcessState.ExitCode()
	if exit < 0 {
		exit = 1 // Killed by a signal.
	}
	// A command may take its end calmly and exit with zero. It still didn't do its work.
	limited := outOfTime || outOfMemory
	var stopped *exec.ExitError
	switch {
	case err == nil && !limited:
		return proto.Passed, 0, ""
	case err != nil && !errors.As(err, &stopped):
		return broken(err)
	}
	lost := ""
	if err := worker.keepArtifacts(run, folder); err != nil {
		lost = fmt.Sprintf("; its artifacts are lost: %v", err)
	}
	switch {
	case outOfTime:
		return proto.TimedOut, 124, fmt.Sprintf("stopped at its time limit, %s", job.Timeout) + lost
	case outOfMemory:
		return proto.OutOfMem, max(exit, 1), fmt.Sprintf("ran out of its memory, %s", config.FormatSize(job.Memory)) + lost
	}
	return proto.Failed, exit, fmt.Sprintf("exit code %d", exit) + lost
}

func (worker *Worker) keepArtifacts(run *tracked, folder string) error {
	found, err := archive(folder, run.Job.Artifacts, worker.archivePath(run.ID))
	worker.mutex.Lock()
	run.HasArtifacts = found
	worker.mutex.Unlock()
	return err
}

// submit queues a job, or finds the run that answers for it: the one an earlier try of the same client
// queued, or one of the same check, unless again asks for a run of its own.
func (worker *Worker) submit(job proto.Job, again bool) (*tracked, error) {
	worker.mutex.Lock()
	defer worker.mutex.Unlock()
	if run := worker.joined[job.Ref]; run != nil {
		return run, nil
	}
	for _, run := range worker.runs {
		if run.Job.Ref == job.Ref {
			return run, nil
		}
	}
	if known := worker.answering(job.Key()); known != nil && !again {
		worker.raise(known, job.Priority)
		worker.joined[job.Ref] = known
		return known, worker.discard(job)
	}
	if !worker.capacity.Holds(job) {
		return nil, errors.Join(worker.tooBig(job), worker.discard(job))
	}
	now := time.Now()
	run := &tracked{Run: proto.Run{ID: worker.last + 1, Job: job, State: proto.Waiting, Queued: now}, left: now}
	if err := os.Mkdir(worker.folder(run.ID), 0o700); err != nil {
		return nil, err
	}
	if err := worker.save(run.Run); err != nil {
		return nil, errors.Join(err, os.RemoveAll(worker.folder(run.ID)))
	}
	worker.last = run.ID
	worker.runs[run.ID] = run
	worker.wake()
	return run, nil
}

// raise lets a run that still waits go as early as the most important client who wants it. The caller
// holds the mutex.
func (worker *Worker) raise(run *tracked, priority proto.Priority) {
	if run.State == proto.Waiting && priority > run.Job.Priority {
		run.Job.Priority = priority
		worker.changedNow(run)
	}
}

func (worker *Worker) tooBig(job proto.Job) error {
	return fmt.Errorf("check %q wants %d cores and %s, more than the worker's %d and %s",
		job.Check, job.CPUs, config.FormatSize(job.Memory), worker.capacity.CPUs, config.FormatSize(worker.capacity.Memory))
}

// known returns the run that answers for a key.
func (worker *Worker) known(key string) *proto.Run {
	worker.mutex.Lock()
	defer worker.mutex.Unlock()
	run := worker.answering(key)
	if run == nil {
		return nil
	}
	copied := run.Run
	return &copied
}

// answering finds the run with the latest word on a key, if it passed or may still pass. A failure
// after a pass takes the pass back. What passed under an earlier worker doesn't count: the environment may have
// been another. The caller holds the mutex.
func (worker *Worker) answering(key string) *tracked {
	var latest *tracked
	for _, run := range worker.runs {
		says := !run.cancelled && run.Outcome != proto.Cancelled && run.Outcome != proto.Broken
		if says && run.Job.Key() == key && (latest == nil || run.after(latest)) {
			latest = run
		}
	}
	if latest == nil || latest.State != proto.Finished || latest.Outcome == proto.Passed && latest.Started.After(worker.started) {
		return latest
	}
	return nil
}

// after tells whether a run ended later than another. One that hasn't ended is the later.
func (run *tracked) after(other *tracked) bool {
	ended, otherEnded := run.State == proto.Finished, other.State == proto.Finished
	if ended && otherEnded {
		return run.Finished.After(other.Finished)
	}
	return !ended && (otherEnded || run.ID > other.ID)
}

// cancel stops a run, whatever it is doing. The caller holds the mutex.
func (worker *Worker) cancel(run *tracked) {
	switch run.State {
	case proto.Waiting:
		worker.finish(run, proto.Cancelled, 1, "cancelled")
	case proto.Running:
		run.cancelled = true // The goroutine that performs it stops it.
	}
}

func (worker *Worker) isCancelled(run *tracked) bool {
	worker.mutex.Lock()
	defer worker.mutex.Unlock()
	return run.cancelled
}
