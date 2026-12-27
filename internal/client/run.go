package client

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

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
	// repeated is how soon after a signal another one is taken for the same.
	repeated = time.Second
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
	if os.Getenv(proto.InsideVariable) == "1" {
		// A check that starts another one. It works within the limits of the run around it: a run of
		// its own could wait for room this one holds.
		return runInside(options.Argv, terminal)
	}
	if os.Getenv(config.HereVariable) == "1" {
		return here("%s is set", config.HereVariable)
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
		return here("%v", err)
	}
	// Both sides empty these places before they fill them.
	if err := checkArtifacts(taken.Root, project.Artifacts); err != nil {
		return 1, err
	}
	job := project.Job(check, options.Argv, os.LookupEnv)
	job.Label, job.Dir = taken.Branch, taken.Dir
	job.Ref, job.Commit, job.Tree = taken.Ref, taken.Commit, taken.Tree
	if options.Priority != nil {
		job.Priority = *options.Priority
	}
	// The worker hears of all this in JSON, which would change other bytes on the way.
	for _, text := range append(slices.Concat(slices.Collect(maps.Values(job.Env)), slices.Collect(maps.Values(job.Passed)), job.Argv), job.Dir) {
		if !utf8.ValidString(text) {
			return here("%q is not UTF-8", text)
		}
	}

	run, request, err := prepare(settings, taken, job, options.Again, terminal)
	if unreachable := (lost{}); errors.As(err, &unreachable) {
		return here("%s", unreachable.reason)
	}
	if err != nil {
		return here("%v", err)
	}
	follower := &follower{settings: settings, terminal: terminal, taken: taken, job: &job, run: run, counted: true}
	code, err := follower.follow(request)
	if refusal := (refused{}); errors.As(err, &refusal) && follower.run == 0 {
		return here("%s", refusal.reason)
	}
	if unreachable := (lost{}); errors.As(err, &unreachable) {
		// The run may still go on there. It harms nothing, and its answer won't come.
		return here("%s, for %s", unreachable.reason, patience)
	}
	return code, err
}

// runInside runs the command as a part of the run around it.
func runInside(argv []string, terminal Terminal) (int, error) {
	command := exec.Command(argv[0], argv[1:]...)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, terminal.Out, terminal.Notes
	err := command.Run()
	if ended := (*exec.ExitError)(nil); err != nil && !errors.As(err, &ended) {
		return 1, err
	}
	code := command.ProcessState.ExitCode()
	if code < 0 || code == RunHere {
		return 1, nil
	}
	return code, nil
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
		return known.ID, proto.Request{Op: proto.OpAttach, Run: known.ID, Priority: job.Priority}, nil
	}
	if err := taken.Push(remote(settings, opened.Repo), strings.Join(sshCommand, " ")); err != nil {
		return 0, proto.Request{}, err
	}
	return 0, proto.Request{Op: proto.OpSubmit, Job: &job, Again: again}, nil
}

// Watch shows a run's output from its start, without the run depending on it.
func Watch(settings config.Client, run int, terminal Terminal) (int, error) {
	follower := &follower{settings: settings, terminal: terminal, run: run}
	return follower.follow(proto.Request{Op: proto.OpWatch, Run: run})
}

type follower struct {
	settings config.Client
	terminal Terminal
	// taken is the files that were sent, and job is what was asked for. An onlooker has neither and gets
	// no artifacts.
	taken   snapshot.Snapshot
	job     *proto.Job
	run     int
	offset  int64
	counted bool
	// heard is set by whatever the worker says.
	heard bool
}

func (follower *follower) follow(request proto.Request) (int, error) {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(stop)
	if follower.counted {
		// Caught, a closed output is an error of the write and not the end of this program.
		signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	}

	var broken time.Time
	for {
		follower.heard = false
		finished, err := follower.listen(request, stop)
		if finished != nil {
			signal.Stop(stop)
			return follower.conclude(*finished)
		}
		if errors.Is(err, errStopped) {
			return interrupted, err
		}
		if unreachable := (lost{}); !errors.As(err, &unreachable) || follower.run == 0 && follower.job == nil {
			return 1, err
		}
		if broken.IsZero() || follower.heard {
			broken = time.Now()
			follower.terminal.note("%v; getting back to the run", err)
		}
		if time.Since(broken) > patience {
			return 1, err
		}
		select {
		case <-stop:
			return interrupted, errors.New("stopped, but the worker couldn't be told: the run may go on there")
		case <-time.After(5 * time.Second):
		}
		if follower.run == 0 {
			// The worker may have taken the job or not. It takes it once, however often it is sent.
			request.Offset = follower.offset
			continue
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
				// The worker closes the connection once it has read the request. A second signal doesn't
				// wait for that, unless it is the first one again, passed on by a program around this one.
				asked := time.Now()
				for waiting := true; waiting; {
					select {
					case arrived := <-arrivals:
						waiting = arrived.err == nil
					case <-stop:
						waiting = time.Since(asked) < repeated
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
	follower.heard = true
	switch {
	case event.Log != nil:
		follower.offset = event.Offset
		// Nobody reads the output any more when this fails. The run's outcome still counts.
		_, _ = follower.terminal.Out.Write(event.Log)
	case event.Run != nil:
		run := event.Run
		if follower.run == 0 && follower.job != nil && run.Job.Ref != follower.job.Ref {
			follower.terminal.note("the same check of this code came first, joining run %d", run.ID)
		}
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
	if run.Outcome == proto.Broken && follower.job != nil {
		follower.terminal.note("not on the worker: run %d couldn't start: %s", run.ID, run.Problem)
		return RunHere, nil
	}
	if follower.job != nil {
		// Asked before the artifacts come, which would count as a change where git doesn't ignore them.
		if changed, err := follower.taken.Changed(); err != nil {
			defer follower.terminal.note("can't tell whether the files here changed meanwhile: %v", err)
		} else if changed {
			defer follower.terminal.note("the files here changed after this check was started; run it again to check them as they are now")
		}
	}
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
	if run.HasArtifacts && follower.job != nil {
		if err := checkArtifacts(follower.taken.Root, follower.job.Artifacts); err != nil {
			follower.terminal.note("its artifacts stay on the worker: %v", err)
		} else if err := fetchArtifacts(follower.settings, run, follower.job.Artifacts, follower.taken.Root); err != nil {
			follower.terminal.note("its artifacts didn't come: %v", err)
		} else {
			follower.terminal.note("what it left is in %s", strings.Join(follower.job.Artifacts, ", "))
		}
	}
	if run.Exit == RunHere {
		return 1, nil
	}
	return run.Exit, nil
}

// checkArtifacts makes sure that only checks write to the artifacts' places.
func checkArtifacts(root string, artifacts []string) error {
	for _, artifact := range artifacts {
		if own, err := snapshot.Holds(root, artifact); err != nil {
			return err
		} else if own {
			return fmt.Errorf("artifact %q in %s: the project's own files are there; name a place only the checks write, and let git ignore it", artifact, config.ProjectFile)
		}
	}
	return nil
}
