package client

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/dani-polani/heavylane/internal/config"
	"github.com/dani-polani/heavylane/internal/proto"
	"github.com/dani-polani/heavylane/internal/snapshot"
)

const (
	// RunHere is the exit code for a command the worker didn't take: run it on this machine. It is
	// EX_TEMPFAIL, and a command that itself exits with it is reported as 1.
	RunHere = 75
	// patience is how long a client tries to get back to a run after its connection broke.
	patience = 3 * time.Minute
	// interrupted is what a shell reports for a command ended by Ctrl-C.
	interrupted = 130
)

var errStopped = errors.New("stopped")

// Options are the choices of one run.
type Options struct {
	Argv []string
	// Priority overrides the check's own when it is not nil.
	Priority *proto.Priority
	// Again runs the command even if it already passed on this code.
	Again bool
}

// Terminal is where a run is shown: the command's output on Out, heavylane's own words on Notes.
type Terminal struct {
	Out   io.Writer
	Notes io.Writer
}

func (terminal Terminal) note(format string, args ...any) {
	fmt.Fprintf(terminal.Notes, "heavylane: "+format+"\n", args...)
}

// Run sends the command to the worker, shows its output and returns its exit code, or RunHere.
func Run(settings config.Client, options Options, terminal Terminal) (int, error) {
	here := func(format string, args ...any) (int, error) {
		terminal.note("not on the worker: "+format, args...)
		return RunHere, nil
	}
	if settings.Worker == "" {
		return here("this machine has none")
	}
	root, err := snapshot.Root(".")
	if err != nil {
		return here("%v", err)
	}
	project, err := config.LoadProject(root)
	if errors.Is(err, fs.ErrNotExist) {
		return here("no %s in %s", config.ProjectFile, root)
	}
	if err != nil {
		return 1, err
	}
	check, found := project.Find(options.Argv)
	if !found {
		return here("%s doesn't send %q there", config.ProjectFile, strings.Join(options.Argv, " "))
	}
	taken, err := snapshot.Take(".")
	if err != nil {
		return 1, err
	}
	job := project.Job(check, options.Argv, os.LookupEnv)
	job.Label, job.Dir = taken.Branch, taken.Dir
	job.Ref, job.Commit, job.Tree = taken.Ref, taken.Commit, taken.Tree
	if options.Priority != nil {
		job.Priority = *options.Priority
	}

	run, request, err := prepare(settings, taken, job, options.Again, terminal)
	if unreachable := (lost{}); errors.As(err, &unreachable) {
		return here("%s", unreachable.reason)
	}
	if err != nil {
		return 1, err
	}
	follower := &follower{settings: settings, terminal: terminal, root: taken.Root, run: run, counted: true}
	code, err := follower.follow(request)
	if unreachable := (lost{}); errors.As(err, &unreachable) {
		return here("%s, for %s", unreachable.reason, patience)
	}
	return code, err
}

// prepare finds a run that already answers for the job, or sends the code for a new one. It returns
// that run's number, zero for a new one, and the request that follows it.
func prepare(settings config.Client, taken snapshot.Snapshot, job proto.Job, again bool, terminal Terminal) (int, proto.Request, error) {
	opened, err := ask(settings, proto.Request{Op: proto.OpOpen, Project: job.Project, Key: job.Key(), Format: proto.Format(job.Tree)})
	if err != nil {
		return 0, proto.Request{}, err
	}
	if known := opened.Known; known != nil && !again {
		if known.State == proto.Finished {
			terminal.note("this code passed the same check %s ago in run %d, shown below; HEAVYLANE_AGAIN=1 runs it anew", ago(known.Finished), known.ID)
		} else {
			terminal.note("the same check of this code is already on the worker, joining run %d", known.ID)
		}
		return known.ID, proto.Request{Op: proto.OpAttach, Run: known.ID}, nil
	}
	if err := taken.Push(remote(settings, opened.Repo)); err != nil {
		return 0, proto.Request{}, err
	}
	return 0, proto.Request{Op: proto.OpSubmit, Job: &job}, nil
}

// Watch shows a run's output from its start, without the run depending on it.
func Watch(settings config.Client, run int, terminal Terminal) (int, error) {
	follower := &follower{settings: settings, terminal: terminal, run: run}
	return follower.follow(proto.Request{Op: proto.OpWatch, Run: run})
}

type follower struct {
	settings config.Client
	terminal Terminal
	// root is where the artifacts of a failed run go. Empty for an onlooker, who gets none.
	root    string
	run     int
	offset  int64
	counted bool
}

func (follower *follower) follow(request proto.Request) (int, error) {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(stop)

	var broken time.Time
	for {
		before := follower.offset
		finished, err := follower.listen(request, stop)
		if finished != nil {
			return follower.conclude(*finished)
		}
		if errors.Is(err, errStopped) {
			return interrupted, err
		}
		if unreachable := (lost{}); !errors.As(err, &unreachable) || follower.run == 0 {
			return 1, err
		}
		if broken.IsZero() || follower.offset > before {
			broken = time.Now()
			follower.terminal.note("%v; the run goes on, getting back to it", err)
		}
		if time.Since(broken) > patience {
			return 1, err
		}
		select {
		case <-stop:
			return interrupted, fmt.Errorf("stopped, but the worker couldn't be told: run %d goes on there", follower.run)
		case <-time.After(5 * time.Second):
		}
		operation := proto.OpWatch
		if follower.counted {
			operation = proto.OpAttach
		}
		request = proto.Request{Op: operation, Run: follower.run, Offset: follower.offset}
	}
}

// listen shows a run until it finishes, the connection breaks or a signal comes.
func (follower *follower) listen(request proto.Request, stop <-chan os.Signal) (*proto.Run, error) {
	connection, err := connect(follower.settings, request)
	if err != nil {
		return nil, err
	}
	defer connection.close()
	type arrival struct {
		event proto.Event
		err   error
	}
	arrivals := make(chan arrival)
	quit := make(chan struct{})
	defer close(quit)
	go func() {
		for {
			event, err := connection.next()
			select {
			case arrivals <- arrival{event, err}:
			case <-quit:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	for {
		select {
		case <-stop:
			if follower.counted {
				_ = connection.out.Encode(proto.Request{Op: proto.OpCancel})
				connection.in.Close()
				// The worker closes the connection once it has read the request.
				for arrived := range arrivals {
					if arrived.err != nil {
						break
					}
				}
			}
			return nil, errStopped
		case arrived := <-arrivals:
			if arrived.err != nil {
				return nil, arrived.err
			}
			if finished := follower.show(arrived.event); finished != nil {
				return finished, nil
			}
		}
	}
}

func (follower *follower) show(event proto.Event) *proto.Run {
	switch {
	case event.Log != nil:
		follower.offset = event.Offset
		// Nobody reads the output any more when this fails. The run's outcome still counts.
		_, _ = follower.terminal.Out.Write(event.Log)
	case event.Run != nil:
		run := event.Run
		follower.run = run.ID
		if run.State == proto.Finished {
			return run
		}
		follower.terminal.note("run %d, %s", run.ID, describe(*run))
	case len(event.Ahead) > 0:
		var ahead []string
		for _, run := range event.Ahead {
			ahead = append(ahead, fmt.Sprintf("%d (%s %s, %s)", run.ID, run.Job.Project, run.Job.Check, run.State))
		}
		follower.terminal.note("waiting behind %s", strings.Join(ahead, ", "))
	}
	return nil
}

func (follower *follower) conclude(run proto.Run) (int, error) {
	used := fmt.Sprintf("in %s, using up to %s of %s", span(run.Finished.Sub(run.Started)),
		config.FormatSize(run.PeakMemory), config.FormatSize(run.Job.Memory))
	if run.Outcome == proto.Passed {
		follower.terminal.note("run %d passed %s", run.ID, used)
		return 0, nil
	}
	if run.Started.IsZero() {
		used = "before it started"
	}
	follower.terminal.note("run %d %s %s: %s", run.ID, run.Outcome, used, run.Problem)
	if run.HasArtifacts && follower.root != "" {
		if err := fetchArtifacts(follower.settings, run, follower.root); err != nil {
			follower.terminal.note("its artifacts didn't come: %v", err)
		} else {
			follower.terminal.note("what it left is in %s", strings.Join(run.Job.Artifacts, ", "))
		}
	}
	if run.Exit == RunHere {
		return 1, nil
	}
	return run.Exit, nil
}
