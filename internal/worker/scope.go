package worker

import (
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
// so its first failing line ends it.
const script = `bash -euo pipefail -c "$HEAVYLANE_PREPARE" || { status=$?; echo "heavylane: the prepare step failed" >&2; exit $status; }
unset HEAVYLANE_PREPARE
cd -- "$1" && shift && exec "$@"`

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

func (scope *scope) command(folder string, lane int, job proto.Job, log *os.File) *exec.Cmd {
	args := []string{
		"--user", "--scope", "--quiet", "--unit=" + scope.unit,
		"-p", "MemoryMax=" + strconv.FormatInt(job.Memory, 10), "-p", "MemorySwapMax=0",
		"-p", "OOMPolicy=kill",
		"-p", fmt.Sprintf("CPUQuota=%d%%", job.CPUs*100),
		"-p", fmt.Sprintf("RuntimeMaxSec=%dms", job.Timeout.Milliseconds()), "-p", "TimeoutStopSec=15",
		// Chromium moves itself into a scope of its own through the session bus, out of the limits.
		// With no bus to reach it stays in this one.
		"--", "env", "DBUS_SESSION_BUS_ADDRESS=unix:path=/nonexistent",
		"bash", "-c", script, "heavylane", "./" + job.Dir,
	}
	command := exec.Command("systemd-run", append(args, job.Argv...)...)
	command.Dir = folder
	command.Env = os.Environ()
	for name, value := range job.Env {
		command.Env = append(command.Env, name+"="+expand(value, lane, job))
	}
	command.Env = append(command.Env,
		"HEAVYLANE=1",
		"HEAVYLANE_PREPARE="+expand(job.Prepare, lane, job),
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

// result asks systemd how a stopped scope ended, "timeout" and "oom-kill" among the answers, and
// lets go of it. A scope that failed is remembered until then.
func (scope *scope) result() string {
	result, err := exec.Command("systemctl", "--user", "show", "--property=Result", "--value", scope.unit).Output()
	if err != nil {
		return ""
	}
	// It fails for a scope that didn't fail, which systemd has forgotten by itself.
	_ = exec.Command("systemctl", "--user", "reset-failed", scope.unit).Run()
	return strings.TrimSpace(string(result))
}

// stopAll ends the runs a worker before this one left behind.
func stopAll(worker string) error {
	return exec.Command("systemctl", "--user", "stop", worker+"-run-*.scope").Run()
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
