package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// These tests run the built program as its users do: a client in a repository, a worker with its
// queue, and between them an ssh that starts the command on this same machine.

const projectSettings = `
project = "shop"
prepare = "echo prepared"
artifacts = ["results"]
pass_env = ["MARK"]

[env]
WHERE = "lane {lane} port {port+5}"

[[check]]
name = "slow"
match = 'sleep .*'
cpus = 1
memory = "64M"
timeout = "2s"
priority = "low"

[[check]]
name = "script"
match = 'bash .*'
cpus = 2
memory = "64M"
timeout = "60s"
priority = "normal"
`

// fakeSSH drops its options and the host, and runs the rest from the worker's home folder.
const fakeSSH = `#!/usr/bin/env bash
while [[ $1 == -* ]]; do [[ $1 == -o ]] && shift; shift; done
[[ $1 == worker ]] || { echo "ssh: no host $1" >&2; exit 255; }
shift
cd "$WORKER_HOME" && exec bash -c "$*"
`

type bench struct {
	t          *testing.T
	repository string
	env        []string
	program    string
	home       string
	worker     *exec.Cmd
}

func newBench(t *testing.T) *bench {
	t.Helper()
	return newBenchHashing(t, "sha1")
}

// newBenchHashing starts from a repository with the given hash function.
func newBenchHashing(t *testing.T, format string) *bench {
	t.Helper()
	if exec.Command("systemctl", "--user", "show-environment").Run() != nil {
		t.Skip("needs a systemd user session")
	}
	folder := t.TempDir()
	bench := &bench{t: t, repository: filepath.Join(folder, "shop"), home: filepath.Join(folder, "home"), program: filepath.Join(folder, "heavylane")}
	bench.command("", "go", "build", "-o", bench.program, ".")
	bin := filepath.Join(folder, "bin")
	bench.write(filepath.Join(bin, "ssh"), fakeSSH, 0o755)
	bench.write(filepath.Join(folder, "config", "heavylane", "config.toml"), fmt.Sprintf("worker = \"worker\"\ncommand = %q\n", bench.program), 0o600)
	if err := os.MkdirAll(bench.home, 0o755); err != nil {
		t.Fatal(err)
	}
	bench.env = append(os.Environ(),
		"PATH="+bin+":"+os.Getenv("PATH"), "WORKER_HOME="+bench.home, "XDG_CONFIG_HOME="+filepath.Join(folder, "config"),
		"HEAVYLANE_SOCKET="+filepath.Join(folder, fmt.Sprintf("heavylane-test-%d.sock", os.Getpid())),
	)

	bench.write(filepath.Join(bench.repository, ".heavylane.toml"), projectSettings, 0o600)
	bench.write(filepath.Join(bench.repository, ".gitignore"), "results\n", 0o600)
	bench.command(bench.repository, "git", "init", "--quiet", "-b", "main", "--object-format="+format)
	bench.command(bench.repository, "git", "add", ".")
	bench.command(bench.repository, "git", "-c", "user.name=t", "-c", "user.email=t@localhost", "-c", "commit.gpgSign=false", "commit", "--quiet", "-m", "first")
	bench.startWorker()
	t.Cleanup(func() { bench.stopWorker(); bench.sweep() })
	return bench
}

func (bench *bench) write(path, content string, mode os.FileMode) {
	bench.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		bench.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		bench.t.Fatal(err)
	}
}

func (bench *bench) command(dir, name string, args ...string) {
	bench.t.Helper()
	command := exec.Command(name, args...)
	command.Dir = dir
	if output, err := command.CombinedOutput(); err != nil {
		bench.t.Fatalf("%s %v: %v\n%s", name, args, err, output)
	}
}

func (bench *bench) startWorker() {
	bench.t.Helper()
	bench.worker = exec.Command(bench.program, "worker", "--cpus", "2", "--memory", "1G", "--root", filepath.Join(bench.home, "state"))
	bench.worker.Env = bench.env
	bench.worker.Stderr = os.Stderr
	if err := bench.worker.Start(); err != nil {
		bench.t.Fatal(err)
	}
	bench.until("the worker answers", func() bool {
		list := exec.Command(bench.program, "list")
		list.Env = bench.env
		return list.Run() == nil
	})
}

func (bench *bench) stopWorker() {
	_ = bench.worker.Process.Kill()
	_ = bench.worker.Wait()
}

func (bench *bench) sweep() {
	_ = exec.Command("systemctl", "--user", "stop", fmt.Sprintf("heavylane-test-%d-run-*.scope", os.Getpid())).Run()
}

func (bench *bench) until(what string, true func() bool) {
	bench.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if true() {
			return
		}
	}
	bench.t.Fatalf("waited 20 s and still not: %s", what)
}

// output is written by one goroutine and read by another.
type output struct {
	mutex  sync.Mutex
	buffer bytes.Buffer
}

func (output *output) Write(piece []byte) (int, error) {
	output.mutex.Lock()
	defer output.mutex.Unlock()
	return output.buffer.Write(piece)
}

func (output *output) String() string {
	output.mutex.Lock()
	defer output.mutex.Unlock()
	return output.buffer.String()
}

type run struct {
	command    *exec.Cmd
	out, notes output
}

func (bench *bench) start(dir string, args ...string) *run {
	bench.t.Helper()
	run := &run{command: exec.Command(bench.program, append([]string{"run"}, args...)...)}
	run.command.Dir, run.command.Env = filepath.Join(bench.repository, dir), bench.env
	run.command.Stdout, run.command.Stderr = &run.out, &run.notes
	if err := run.command.Start(); err != nil {
		bench.t.Fatal(err)
	}
	return run
}

func (run *run) wait(t *testing.T, code int) {
	t.Helper()
	err := run.command.Wait()
	if exit := (*exec.ExitError)(nil); err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	if got := run.command.ProcessState.ExitCode(); got != code {
		t.Fatalf("exit code %d, want %d\n--- output\n%s--- notes\n%s", got, code, run.out.String(), run.notes.String())
	}
}

func (run *run) expect(t *testing.T, out string, notes ...string) {
	t.Helper()
	if got := run.out.String(); got != out {
		t.Errorf("printed %q, want %q", got, out)
	}
	for _, note := range notes {
		if !strings.Contains(run.notes.String(), note) {
			t.Errorf("never said %q:\n%s", note, run.notes.String())
		}
	}
}

func alive(marker string) bool { return exec.Command("pgrep", "-f", marker).Run() == nil }

func TestRunsOnTheFilesAsTheyAreAndAnswersForThemAgain(t *testing.T) {
	bench := newBench(t)
	bench.write(filepath.Join(bench.repository, "app", "say.sh"), `echo "$(cat ../word) $WHERE"`, 0o600)
	bench.write(filepath.Join(bench.repository, "word"), "hello", 0o600)
	first := bench.start("app", "bash", "say.sh")
	first.wait(t, 0)
	first.expect(t, "prepared\nhello lane 0 port 21005\n", `check "script"`, "run 1 passed")

	again := bench.start("app", "bash", "say.sh")
	again.wait(t, 0)
	again.expect(t, "prepared\nhello lane 0 port 21005\n", "passed the same check", "run 1")

	anew := bench.start("app", "--again", "bash", "say.sh")
	anew.wait(t, 0)
	anew.expect(t, "prepared\nhello lane 0 port 21005\n", "run 2 passed")

	bench.env = append(bench.env, "HEAVYLANE_AGAIN=1")
	wrapped := bench.start("app", "bash", "say.sh")
	wrapped.wait(t, 0)
	wrapped.expect(t, "prepared\nhello lane 0 port 21005\n", "run 3 passed")
	bench.env = bench.env[:len(bench.env)-1]

	// Another worker may give its runs another environment.
	bench.stopWorker()
	bench.startWorker()
	later := bench.start("app", "bash", "say.sh")
	later.wait(t, 0)
	later.expect(t, "prepared\nhello lane 0 port 21005\n", "run 4 passed")

	bench.write(filepath.Join(bench.repository, "word"), "bye", 0o600)
	changed := bench.start("app", "bash", "say.sh")
	changed.wait(t, 0)
	changed.expect(t, "prepared\nbye lane 0 port 21005\n", "run 5 passed")
}

func TestTakesARepositoryThatHashesWithSHA256(t *testing.T) {
	bench := newBenchHashing(t, "sha256")
	run := bench.start("", "bash", "-c", "git rev-parse --show-object-format")
	run.wait(t, 0)
	run.expect(t, "prepared\nsha256\n", "run 1 passed")
}

func TestAFailureKeepsItsCodeAndBringsItsArtifacts(t *testing.T) {
	bench := newBench(t)
	bench.write(filepath.Join(bench.repository, "results", "old"), "from before", 0o600)
	bench.write(filepath.Join(bench.repository, "fail.sh"), "mkdir -p results/deep; echo trace >results/deep/new; exit 42", 0o600)
	failed := bench.start("", "bash", "fail.sh")
	failed.wait(t, 42)
	failed.expect(t, "prepared\n", "run 1 failed", "exit code 42", "what it left is in results")
	if content, err := os.ReadFile(filepath.Join(bench.repository, "results", "deep", "new")); err != nil || string(content) != "trace\n" {
		t.Errorf("the artifact came as %q, %v", content, err)
	}
	if _, err := os.Stat(filepath.Join(bench.repository, "results", "old")); err == nil {
		t.Error("an older run's artifact stayed among the new ones")
	}
	// A failure is not an answer: the same command runs again.
	repeated := bench.start("", "bash", "fail.sh")
	repeated.wait(t, 42)
	repeated.expect(t, "prepared\n", "run 2 failed")
}

func TestLimitsHold(t *testing.T) {
	bench := newBench(t)
	slow := bench.start("", "sleep", "30.25")
	slow.wait(t, 124)
	slow.expect(t, "prepared\n", "timed out", "stopped at its time limit, 2s")

	bench.write(filepath.Join(bench.repository, "eat.sh"), "x=$(head -c 200M /dev/zero | tr '\\0' x); echo ${#x}", 0o600)
	hungry := bench.start("", "bash", "eat.sh")
	_ = hungry.command.Wait()
	hungry.expect(t, "prepared\n", "run 2 out of memory", "ran out of its memory, 64M")

	bench.write(filepath.Join(bench.repository, "leave.sh"), "setsid sleep 987.125 >/dev/null 2>&1 & echo left", 0o600)
	left := bench.start("", "bash", "leave.sh")
	left.wait(t, 0)
	if alive(`^sleep 987\.125`) {
		t.Error("a process outlived its run")
	}
}

func TestRunsWaitForRoomAndStopWhenTold(t *testing.T) {
	bench := newBench(t)
	first := bench.start("", "bash", "-c", "echo on; sleep 600.5")
	bench.until("the first run works", func() bool { return strings.Contains(first.out.String(), "on\n") })
	second := bench.start("", "bash", "-c", "echo second")
	bench.until("the second waits", func() bool {
		return strings.Contains(second.notes.String(), "waiting behind 1 (shop script, running)")
	})
	if err := first.command.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	first.wait(t, 130)
	second.wait(t, 0)
	second.expect(t, "prepared\nsecond\n")
	if alive(`^sleep 600\.5`) {
		t.Error("a cancelled run goes on")
	}
}

func TestTakesManyRunsOfTheSameFilesAtOnce(t *testing.T) {
	bench := newBench(t)
	var runs []*run
	for number := range 6 {
		runs = append(runs, bench.start("", "bash", "-c", fmt.Sprintf("echo %d", number)))
	}
	for number, run := range runs {
		run.wait(t, 0)
		run.expect(t, fmt.Sprintf("prepared\n%d\n", number))
	}
}

func TestSurvivesALostConnectionAndARestart(t *testing.T) {
	bench := newBench(t)
	gate := filepath.Join(bench.home, "gate")
	script := fmt.Sprintf("echo one; until [ -e %s ]; do sleep 0.1; done; echo two", gate)
	run := bench.start("", "bash", "-c", script)
	bench.until("the run works", func() bool { return strings.Contains(run.out.String(), "one\n") })
	bench.command("", "pkill", "-f", "^"+bench.program+" connect")
	bench.until("the client notices", func() bool { return strings.Contains(run.notes.String(), "getting back to it") })
	bench.write(gate, "", 0o600)
	run.wait(t, 0)
	run.expect(t, "prepared\none\ntwo\n", "run 1 passed")

	if err := os.Remove(gate); err != nil {
		t.Fatal(err)
	}
	interrupted := bench.start("", "--again", "bash", "-c", script)
	bench.until("the run works", func() bool { return strings.Contains(interrupted.out.String(), "one\n") })
	bench.stopWorker()
	bench.startWorker()
	bench.write(gate, "", 0o600)
	interrupted.wait(t, 0)
	interrupted.expect(t, "prepared\none\nheavylane: the worker restarted, starting over\nprepared\none\ntwo\n", "run 2 passed")
}

func TestSaysWhenACommandShouldRunHere(t *testing.T) {
	bench := newBench(t)
	unknown := bench.start("", "make", "coffee")
	unknown.wait(t, 75)
	unknown.expect(t, "", `doesn't send "make coffee" there`)

	taken := bench.start("", "bash", "-c", "exit 75")
	taken.wait(t, 1)
	taken.expect(t, "prepared\n", "exit code 75")

	bench.stopWorker()
	alone := bench.start("", "bash", "-c", "echo hi")
	alone.wait(t, 75)
	alone.expect(t, "", "not on the worker", "the worker isn't running")
}
