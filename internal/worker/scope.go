package worker

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/dani-polani/heavylane/internal/proto"
)

// script runs the project's prepare step, then the command. The prepare step is a shell of its own,
// so its first failing line ends it. The command comes in the environment: systemd-run expands
// variables in its arguments, in some versions only.
const script = `: >"$HEAVYLANE_STARTED"; unset HEAVYLANE_STARTED
bash -euo pipefail -c "$HEAVYLANE_PREPARE" || { status=$?; echo "heavylane: the prepare step failed" >&2; exit $status; }
eval "unset HEAVYLANE_PREPARE HEAVYLANE_COMMAND; $HEAVYLANE_COMMAND"`

// commandLine writes the command as the shell reads it: go to the folder, become the program.
func commandLine(job proto.Job) string {
	line := "cd -- " + quote("./"+job.Dir) + " && exec --"
	for _, word := range job.Argv {
		line += " " + quote(word)
	}
	return line
}

func quote(word string) string { return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'" }

// scope is a systemd scope: everything a run starts, held to its cores, memory and time.
type scope struct {
	unit  string
	group string
	peak  int64
	cpu   time.Duration
}

func newScope(worker string, run int) *scope {
	return &scope{unit: fmt.Sprintf("%s-run-%d.scope", worker, run)}
}

// command prepares the run. It makes the file named started before anything else, so a run without one
// never got its scope.
func (scope *scope) command(folder string, lane int, job proto.Job, started string, log *os.File) *exec.Cmd {
	args := []string{
		"--user", "--scope", "--quiet", "--unit=" + scope.unit,
		"-p", "MemoryMax=" + strconv.FormatInt(job.Memory, 10), "-p", "MemorySwapMax=0",
		"-p", "OOMPolicy=kill",
		"-p", fmt.Sprintf("CPUQuota=%d%%", job.CPUs*100),
		"-p", fmt.Sprintf("RuntimeMaxSec=%dms", job.Timeout.Milliseconds()), "-p", "TimeoutStopSec=15",
		// Chromium moves itself into a scope of its own through the session bus, out of the limits.
		// With no bus to reach it stays in this one.
		"--", "env", "DBUS_SESSION_BUS_ADDRESS=unix:path=/nonexistent",
		"bash", "-c", script,
	}
	command := exec.Command("systemd-run", args...)
	command.Dir = folder
	command.Env = os.Environ()
	if program, err := os.Executable(); err == nil {
		// A check may call heavylane, and services often don't have its folder on their path.
		command.Env = append(command.Env, "PATH="+os.Getenv("PATH")+":"+filepath.Dir(program))
	}
	for name, value := range job.Env {
		command.Env = append(command.Env, name+"="+expand(value, lane, job))
	}
	for name, value := range job.Passed {
		command.Env = append(command.Env, name+"="+value)
	}
	command.Env = append(command.Env,
		proto.InsideVariable+"=1",
		"HEAVYLANE_PREPARE="+expand(job.Prepare, lane, job),
		"HEAVYLANE_COMMAND="+commandLine(job),
		"HEAVYLANE_STARTED="+started,
		"HEAVYLANE_LANE="+expand("{lane}", lane, job),
		"HEAVYLANE_PORT="+expand("{port}", lane, job),
		"HEAVYLANE_CPUS="+expand("{cpus}", lane, job),
	)
	command.Stdout, command.Stderr = log, log
	return command
}

// stop ends everything in the scope: at a cancel, and after a run for what it left behind.
func (scope *scope) stop() {
	// It fails when the scope is already gone, which is what was asked for.
	_ = exec.Command("systemctl", "--user", "stop", scope.unit).Run()
}

// result asks systemd what it thinks of the scope: "success", "timeout" and "oom-kill" are among the
// answers. A time limit shows from the moment it strikes, before the command hears of it.
func (scope *scope) result() string {
	result, err := exec.Command("systemctl", "--user", "show", "--property=Result", "--value", scope.unit).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(result))
}

// forget lets go of a stopped scope, which systemd remembers when it failed.
func (scope *scope) forget() {
	// It fails for a scope that didn't.
	_ = exec.Command("systemctl", "--user", "reset-failed", scope.unit).Run()
}

// stopAll ends the runs a worker before this one left behind, and lets go of their names.
func stopAll(worker string) error {
	runs := worker + "-run-*.scope"
	return errors.Join(exec.Command("systemctl", "--user", "stop", runs).Run(), exec.Command("systemctl", "--user", "reset-failed", runs).Run())
}

// oldestSystemd is the first that takes an OOMPolicy for a scope.
const oldestSystemd = 253

func checkSystemd() error {
	output, err := exec.Command("systemctl", "--version").Output()
	if err != nil {
		return fmt.Errorf("the worker needs systemd: %w", err)
	}
	var version int
	if _, err := fmt.Sscanf(string(output), "systemd %d", &version); err != nil {
		return fmt.Errorf("systemctl --version says %q: %w", output, err)
	}
	if version < oldestSystemd {
		return fmt.Errorf("the worker needs systemd %d or later, and this is %d", oldestSystemd, version)
	}
	return nil
}

// measure reads what the run has used so far. The kernel's counters go with the scope, so it is
// called while the run lives; the last reading stands.
func (scope *scope) measure() {
	if scope.group == "" {
		path, err := exec.Command("systemctl", "--user", "show", "--property=ControlGroup", "--value", scope.unit).Output()
		if err != nil || len(path) < 2 {
			return
		}
		scope.group = filepath.Join("/sys/fs/cgroup", strings.TrimSpace(string(path)))
	}
	if peak, err := os.ReadFile(filepath.Join(scope.group, "memory.peak")); err == nil {
		scope.peak, _ = strconv.ParseInt(strings.TrimSpace(string(peak)), 10, 64)
	}
	stat, err := os.ReadFile(filepath.Join(scope.group, "cpu.stat"))
	if err != nil {
		return
	}
	for line := range strings.Lines(string(stat)) {
		if used, found := strings.CutPrefix(line, "usage_usec "); found {
			microseconds, _ := strconv.ParseInt(strings.TrimSpace(used), 10, 64)
			scope.cpu = time.Duration(microseconds) * time.Microsecond
		}
	}
}
