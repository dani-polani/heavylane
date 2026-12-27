// Heavylane queues the heavy checks of every project and agent and runs them within limits, on this
// machine or another one.
package main

import (
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/dani-polani/heavylane/internal/board"
	"github.com/dani-polani/heavylane/internal/client"
	"github.com/dani-polani/heavylane/internal/config"
	"github.com/dani-polani/heavylane/internal/hook"
	"github.com/dani-polani/heavylane/internal/proto"
	"github.com/dani-polani/heavylane/internal/queue"
	"github.com/dani-polani/heavylane/internal/worker"
)

const usage = `heavylane runs heavy checks in one queue for every project, on this machine or another.

Where you work:
  heavylane run [--priority low|normal|high] [--again] [--] <command>...
                          run the command on the worker, on the files as they
                          are here; exits with the command's code, or with 75
                          when the worker didn't take it
  heavylane list [--json] what runs, what waits, what finished last
  heavylane log <run>     show a run's output, following it if it still runs
  heavylane cancel <run>  stop a run
  heavylane board [--port 7357]
                          a page with the queue as it moves and statistics of
                          every project, open while the command runs
  heavylane guide         how to use it, for people and coding agents
  heavylane hook          stop a coding agent that runs a check past the queue;
                          the agent calls it before each command
  heavylane version       which build this is
Through a script: HEAVYLANE_PRIORITY=high, HEAVYLANE_AGAIN=1, HEAVYLANE_HERE=1.

On the worker, which may be the same machine:
  heavylane worker [--cpus N] [--memory 28G] [--keep 72h] [--root DIR]
                          keep the queue and run what comes
  heavylane connect       pass a client's request from SSH to the worker
`

// These set the choices of a run from outside, for a command that reaches heavylane through a script.
const (
	priorityVariable = "HEAVYLANE_PRIORITY"
	againVariable    = "HEAVYLANE_AGAIN"
)

//go:embed docs/guide.md
var guide string

func main() {
	log.SetFlags(0)
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	code, err := dispatch(os.Args[1], os.Args[2:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "heavylane:", err)
		code = max(code, 1)
	}
	os.Exit(code)
}

func dispatch(command string, args []string) (int, error) {
	terminal := client.Terminal{Out: os.Stdout, Notes: os.Stderr}
	switch command {
	case "guide":
		fmt.Print(guide)
		return 0, nil
	case "help", "--help", "-h":
		fmt.Print(usage)
		return 0, nil
	case "version":
		fmt.Println(version())
		return 0, nil
	case "worker":
		return 1, serve(args)
	case "connect":
		return 0, connect()
	}

	settings, err := config.LoadClient()
	if err != nil {
		return 1, err
	}
	if command == "run" {
		options, err := runOptions(args)
		if err != nil {
			return 2, err
		}
		return client.Run(settings, options, terminal)
	}
	if command == "hook" {
		if settings.Worker == "" {
			return 0, nil // There is no queue to go past.
		}
		return 0, hook.Answer(os.Stdin, os.Stdout)
	}
	if settings.Worker == "" {
		return 1, errors.New(`no worker: put worker = "local" or "user@host" into ~/.config/heavylane/config.toml`)
	}
	switch command {
	case "list":
		return 0, client.List(settings, len(args) > 0 && args[0] == "--json", terminal)
	case "board":
		flags := flag.NewFlagSet("board", flag.ExitOnError)
		port := flags.Int("port", 7357, "where the page is, on this machine only")
		if err := flags.Parse(args); err != nil {
			return 2, err
		}
		return 1, board.Serve(settings, *port, terminal.Notes)
	case "log", "cancel":
		if len(args) != 1 {
			return 2, fmt.Errorf("usage: heavylane %s <run>", command)
		}
		run, err := strconv.Atoi(args[0])
		if err != nil {
			return 2, fmt.Errorf("run %q: want its number, from heavylane list", args[0])
		}
		if command == "cancel" {
			return 0, client.Cancel(settings, run)
		}
		return client.Watch(settings, run, terminal)
	}
	fmt.Fprint(os.Stderr, usage)
	return 2, fmt.Errorf("unknown command %q", command)
}

// version names the release, or the commit of a build from a clone.
func version() string {
	build, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	return fmt.Sprintf("heavylane %s, protocol %d", build.Main.Version, proto.Version)
}

func runOptions(args []string) (client.Options, error) {
	var options client.Options
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	flags.BoolVar(&options.Again, "again", os.Getenv(againVariable) == "1", "run even if this code already passed the check")
	priority := flags.String("priority", os.Getenv(priorityVariable), "low, normal or high")
	if err := flags.Parse(args); err != nil {
		return options, err
	}
	if *priority != "" {
		options.Priority = new(proto.Priority)
		if err := options.Priority.UnmarshalText([]byte(*priority)); err != nil {
			return options, err
		}
	}
	options.Argv = flags.Args()
	if len(options.Argv) == 0 {
		return options, errors.New("usage: heavylane run [--priority low|normal|high] [--again] [--] <command>")
	}
	return options, nil
}

func serve(args []string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	memory := config.Size(8 << 30)
	flags := flag.NewFlagSet("worker", flag.ExitOnError)
	cpus := flags.Int("cpus", runtime.NumCPU(), "cores the runs share")
	flags.TextVar(&memory, "memory", memory, "memory the runs share")
	keep := flags.Duration("keep", 72*time.Hour, "how long a finished run is remembered")
	root := flags.String("root", filepath.Join(home, ".local/share/heavylane"), "where code, checkouts and logs are kept")
	if err := flags.Parse(args); err != nil {
		return err
	}
	path, err := socket()
	if err != nil {
		return err
	}
	if running, err := net.Dial("unix", path); err == nil {
		running.Close()
		return fmt.Errorf("a worker already answers on %s", path)
	}
	// What is left at the path belongs to a worker that is gone.
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	folder, err := filepath.Abs(*root)
	if err != nil {
		return err
	}
	worker, err := worker.New(worker.Settings{
		// Two workers of one user must not stop each other's runs, so each names them its own way.
		Name: strings.TrimSuffix(filepath.Base(path), ".sock"),
		Root: folder, Capacity: queue.Capacity{CPUs: *cpus, Memory: int64(memory)}, Keep: *keep,
	})
	if err != nil {
		return err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	log.Printf("%d cores and %s for the runs, listening on %s", *cpus, memory, path)
	go worker.Schedule()
	return worker.Serve(listener)
}

// connect joins its input and output, which SSH carries, to the worker's socket.
func connect() error {
	path, err := socket()
	if err != nil {
		return err
	}
	worker, err := net.Dial("unix", path)
	if err != nil {
		return fmt.Errorf("the worker isn't running: %w", err)
	}
	defer worker.Close()
	go func() {
		// The client is done or gone. Closing one direction lets the worker's last words out.
		_, _ = io.Copy(worker, os.Stdin)
		_ = worker.(*net.UnixConn).CloseWrite()
	}()
	_, err = io.Copy(os.Stdout, worker)
	return err
}

// socketVariable names another socket, for a second worker beside the first.
const socketVariable = "HEAVYLANE_SOCKET"

// socket lies in the user's runtime folder, which nobody else can enter.
func socket() (string, error) {
	if path := os.Getenv(socketVariable); path != "" {
		return path, nil
	}
	folder := os.Getenv("XDG_RUNTIME_DIR")
	if folder == "" {
		return "", errors.New("XDG_RUNTIME_DIR is not set: the worker needs a systemd user session")
	}
	return filepath.Join(folder, "heavylane.sock"), nil
}
