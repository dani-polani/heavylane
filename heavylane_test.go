package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
command = "a name the wrapper must not take"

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

// fakeSSH drops its options and the host, and runs the rest from the worker's home folder. A file
// named lose-<operation> there makes it pass one such request on and lose the answer, and one named
// slow-link makes whatever follows a request take its time.
const fakeSSH = `#!/usr/bin/env bash
while [[ $1 == -* ]]; do [[ $1 == -o ]] && shift; shift; done
[[ $1 == worker ]] || { echo "ssh: no host $1" >&2; exit 255; }
shift
cd "$WORKER_HOME"
if [[ $* == *" connect" ]]; then
  IFS= read -r request
  for lost in lose-*; do
    if [[ $request == *'"op":"'"${lost#lose-}"'"'* ]] && rm "$lost"; then
      printf '%s\n' "$request" | bash -c "$*" >/dev/null
      exit 255
    fi
  done
  exec bash -c "$*" < <(
    printf '%s\n' "$request"
    [[ -e slow-link ]] || exec cat
    while IFS= read -r request; do sleep 0.3; printf '%s\n' "$request"; done
  )
fi
exec bash -c "$*"
`

// benches counts them, so that each has a socket and scopes of its own.
var benches atomic.Int32

type bench struct {
	t          *testing.T
	name       string
	repository string
	env        []string
	program    string
	home       string
	capacity   []string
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
	t.Parallel()
	folder := t.TempDir()
	name := fmt.Sprintf("heavylane-test-%d-%d", os.Getpid(), benches.Add(1))
	bench := &bench{t: t, name: name, repository: filepath.Join(folder, "shop"), home: filepath.Join(folder, "home"), program: filepath.Join(folder, "heavylane"), capacity: []string{"--cpus", "2", "--memory", "1G"}}
	bench.command("", "go", "build", "-o", bench.program, ".")
	bin := filepath.Join(folder, "bin")
	bench.write(filepath.Join(bin, "ssh"), fakeSSH, 0o755)
	bench.write(filepath.Join(folder, "config", "heavylane", "config.toml"), fmt.Sprintf("worker = \"worker\"\ncommand = %q\n", bench.program), 0o600)
	if err := os.MkdirAll(bench.home, 0o755); err != nil {
		t.Fatal(err)
	}
	// The path of a socket holds about a hundred characters, fewer than a test's folder may take.
	socket := filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), name+".sock")
	bench.env = append(os.Environ(),
		"PATH="+bin+":"+os.Getenv("PATH"), "WORKER_HOME="+bench.home, "XDG_CONFIG_HOME="+filepath.Join(folder, "config"),
		"HEAVYLANE_SOCKET="+socket, "HEAVYLANE=", "HEAVYLANE_WORKER=worker", "HEAVYLANE_AGAIN=", "HEAVYLANE_PRIORITY=",
	)

	bench.write(filepath.Join(bench.repository, ".heavylane.toml"), projectSettings, 0o600)
	bench.write(filepath.Join(bench.repository, ".gitignore"), "results\n", 0o600)
	bench.repositoryHashing(format)
	bench.startWorker()
	t.Cleanup(func() { bench.stopWorker(); bench.sweep(); os.Remove(socket) })
	return bench
}

func (bench *bench) repositoryHashing(format string) {
	bench.t.Helper()
	bench.command(bench.repository, "git", "init", "--quiet", "-b", "main", "--object-format="+format)
	bench.command(bench.repository, "git", "add", ".")
	bench.command(bench.repository, "git", "-c", "user.name=t", "-c", "user.email=t@localhost", "-c", "commit.gpgSign=false", "commit", "--quiet", "-m", "first")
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
	bench.worker = exec.Command(bench.program, append([]string{"worker", "--root", filepath.Join(bench.home, "state")}, bench.capacity...)...)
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
	_ = exec.Command("systemctl", "--user", "stop", bench.name+"-run-*.scope").Run()
}

// refs lists the snapshots the worker keeps for its runs.
func (bench *bench) refs() []string {
	bench.t.Helper()
	listing := exec.Command("git", "for-each-ref", "--format=%(refname)", "refs/heavylane/")
	listing.Dir = filepath.Join(bench.home, "state", "repos", "shop.git")
	output, err := listing.Output()
	if err != nil {
		bench.t.Fatal(err)
	}
	return slices.DeleteFunc(strings.Fields(string(output)), func(ref string) bool { return strings.HasSuffix(ref, "-tree") })
}

func (bench *bench) until(what string, true func() bool) {
	bench.t.Helper()
	for deadline := time.Now().Add(40 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if true() {
			return
		}
	}
	bench.t.Fatalf("waited 40 s and still not: %s", what)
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

func TestSaysWhenTheFilesChangedMeanwhile(t *testing.T) {
	const changed = "the files here changed after this check was started"
	bench := newBench(t)
	word, gate := filepath.Join(bench.repository, "word"), filepath.Join(bench.home, "gate")
	bench.write(word, "hello", 0o600)
	script := fmt.Sprintf("echo on; until [ -e %s ]; do sleep 0.1; done; mkdir -p results; echo trace >results/trace; cat word; exit ", gate)
	for _, end := range []struct {
		code int
		says string
	}{{0, "run 1 passed"}, {3, "run 2 failed"}} {
		run := bench.start("", "bash", "-c", script+strconv.Itoa(end.code))
		bench.until("the run works", func() bool { return strings.Contains(run.out.String(), "on\n") })
		bench.write(word, fmt.Sprintf("bye %d", end.code), 0o600)
		bench.write(gate, "", 0o600)
		run.wait(t, end.code)
		if !strings.Contains(run.notes.String(), end.says) || !strings.HasSuffix(run.notes.String(), changed+"; run it again to check them as they are now\n") {
			t.Errorf("a run of files that changed said:\n%s", run.notes.String())
		}
		if err := os.Remove(gate); err != nil {
			t.Fatal(err)
		}
	}

	// Neither a file git ignores nor the artifacts of the run count, ignored or not.
	bench.write(filepath.Join(bench.repository, ".gitignore"), "local\n", 0o600)
	if err := os.RemoveAll(filepath.Join(bench.repository, "results")); err != nil {
		t.Fatal(err)
	}
	run := bench.start("", "bash", "-c", script+"3")
	bench.until("the run works", func() bool { return strings.Contains(run.out.String(), "on\n") })
	bench.write(filepath.Join(bench.repository, "local"), "mine", 0o600)
	bench.write(gate, "", 0o600)
	run.wait(t, 3)
	run.expect(t, "prepared\non\nbye 3", "what it left is in results")
	if strings.Contains(run.notes.String(), changed) {
		t.Errorf("a run of files that stayed the same said:\n%s", run.notes.String())
	}
}

func TestTakesARepositoryThatHashesWithSHA256(t *testing.T) {
	bench := newBenchHashing(t, "sha256")
	run := bench.start("", "bash", "-c", "git rev-parse --show-object-format")
	run.wait(t, 0)
	run.expect(t, "prepared\nsha256\n", "run 1 passed")

	// The project began anew with the usual hashes, under the same name.
	if err := os.RemoveAll(filepath.Join(bench.repository, ".git")); err != nil {
		t.Fatal(err)
	}
	bench.repositoryHashing("sha1")
	anew := bench.start("", "bash", "-c", "git rev-parse --show-object-format")
	anew.wait(t, 0)
	anew.expect(t, "prepared\nsha1\n", "run 2 passed")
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

func TestAFailedRunHarmsNothingHere(t *testing.T) {
	bench := newBench(t)
	old := filepath.Join(bench.repository, "results", "old")
	bench.write(old, "from before", 0o600)
	bench.write(filepath.Join(bench.home, "lose-artifacts"), "", 0o600)
	lost := bench.start("", "bash", "-c", "mkdir results; echo new >results/new; exit 3")
	lost.wait(t, 3)
	lost.expect(t, "prepared\n", "its artifacts didn't come")
	if _, err := os.Stat(old); err != nil {
		t.Errorf("the old results went before the new ones came: %v", err)
	}

	gate := filepath.Join(bench.home, "gate")
	edited := bench.start("", "bash", "-c", fmt.Sprintf("echo on; until [ -e %s ]; do sleep 0.1; done; mkdir results; echo new >results/new; exit 3", gate))
	bench.until("the run works", func() bool { return strings.Contains(edited.out.String(), "on\n") })
	bench.write(filepath.Join(bench.repository, ".gitignore"), "", 0o600)
	bench.write(gate, "", 0o600)
	edited.wait(t, 3)
	edited.expect(t, "prepared\non\n", "its artifacts stay on the worker", "the project's own files are there")
	if _, err := os.Stat(old); err != nil {
		t.Errorf("a file that became the project's own was deleted: %v", err)
	}
	bench.write(filepath.Join(bench.repository, ".gitignore"), "results\n", 0o600)

	settings := filepath.Join(bench.repository, ".heavylane.toml")
	bench.write(settings, strings.Replace(projectSettings, `["results"]`, `["results", "src"]`, 1), 0o600)
	bench.write(filepath.Join(bench.repository, "src", "main"), "mine", 0o600)
	refused := bench.start("", "bash", "-c", "exit 3")
	refused.wait(t, 1)
	refused.expect(t, "", `artifact "src"`, "the project's own files are there")
}

func TestTheCommandArrivesWordForWord(t *testing.T) {
	bench := newBench(t)
	words := []string{"$HOME", "${HOME}", "$$", "$UNSET", "a  b", "it's", `"q"`, `back\slash`, "*", "", "new\nline", "-x", "%h"}
	if err := exec.Command("git", "-C", bench.repository, "config", "core.sshCommand", "false").Run(); err != nil {
		t.Fatal(err)
	}
	run := bench.start("", append([]string{"bash", "-c", `printf '<%s>' "$@"`, "bash"}, words...)...)
	run.wait(t, 0)
	run.expect(t, "prepared\n<"+strings.Join(words, "><")+">")

	bench.env = append(bench.env, "MARK={port} $HOME")
	variables := bench.start("", "bash", "-c", `echo "$MARK, $command, ${HEAVYLANE_COMMAND-gone}"`)
	variables.wait(t, 0)
	variables.expect(t, "prepared\n{port} $HOME, a name the wrapper must not take, gone\n")
}

func TestAFailureTakesAnEarlierPassBack(t *testing.T) {
	bench := newBench(t)
	broken := filepath.Join(bench.home, "broken")
	script := fmt.Sprintf("[ ! -e %s ]", broken)
	bench.start("", "bash", "-c", script).wait(t, 0)
	bench.write(broken, "", 0o600)
	bench.start("", "--again", "bash", "-c", script).wait(t, 1)
	after := bench.start("", "bash", "-c", script)
	after.wait(t, 1)
	after.expect(t, "prepared\n", "run 3 failed")
}

func TestLimitsHold(t *testing.T) {
	bench := newBench(t)
	slow := bench.start("", "sleep", "30.25")
	slow.wait(t, 124)
	slow.expect(t, "prepared\n", "timed out", "stopped at its time limit, 2s")

	bench.write(filepath.Join(bench.repository, ".heavylane.toml"), strings.Replace(projectSettings, `'sleep .*'`, `'(sleep|env) .*'`, 1), 0o600)
	calm := bench.start("", "env", "bash", "-c", "trap 'exit 0' TERM; echo on; sleep 30.25 & wait")
	calm.wait(t, 124)
	calm.expect(t, "prepared\non\n", "run 2 timed out")

	bench.write(filepath.Join(bench.repository, "eat.sh"), "x=$(head -c 200M /dev/zero | tr '\\0' x); echo ${#x}", 0o600)
	hungry := bench.start("", "bash", "eat.sh")
	_ = hungry.command.Wait()
	hungry.expect(t, "prepared\n", "run 3 out of memory", "ran out of its memory, 64M")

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

// A program around the client may pass a signal on that the client got as well. timeout does.
func TestASignalSentTwiceStillCancelsTheRun(t *testing.T) {
	bench := newBench(t)
	bench.write(filepath.Join(bench.home, "slow-link"), "", 0o600)
	run := bench.start("", "bash", "-c", "echo on; sleep 600.75")
	bench.until("the run works", func() bool { return strings.Contains(run.out.String(), "on\n") })
	for range 2 {
		if err := run.command.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	run.wait(t, 130)
	bench.until("the run is cancelled", func() bool { return !alive(`^sleep 600\.75`) })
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

func TestTheSameCheckAskedForManyTimesAtOnceRunsOnce(t *testing.T) {
	bench := newBench(t)
	count := filepath.Join(bench.home, "count")
	var runs []*run
	for range 6 {
		runs = append(runs, bench.start("", "bash", "-c", fmt.Sprintf("echo x >>%s; sleep 1", count)))
	}
	for _, run := range runs {
		run.wait(t, 0)
	}
	if content, _ := os.ReadFile(count); string(content) != "x\n" {
		t.Errorf("the command ran %d times", len(content)/2)
	}
	if refs := bench.refs(); len(refs) != 1 {
		t.Errorf("code kept for one run: %v", refs)
	}
}

func TestALostAnswerDoesNotStartASecondRun(t *testing.T) {
	bench := newBench(t)
	count := filepath.Join(bench.home, "count")
	bench.write(filepath.Join(bench.home, "lose-submit"), "", 0o600)
	run := bench.start("", "--again", "bash", "-c", fmt.Sprintf("echo x >>%s; echo done", count))
	run.wait(t, 0)
	run.expect(t, "prepared\ndone\n", "getting back to the run", "run 1 passed")
	if content, _ := os.ReadFile(count); string(content) != "x\n" {
		t.Errorf("the command ran %d times", len(content)/2)
	}
}

func TestAWorkerStartsOverWhateverItFinds(t *testing.T) {
	bench := newBench(t)
	run := bench.start("", "bash", "-c", "echo on; sleep 600.75")
	bench.until("the run works", func() bool { return strings.Contains(run.out.String(), "on\n") })
	bench.stopWorker()
	// The machine stopped before the first state of run 2 was written, and in the middle of run 3's.
	bench.write(filepath.Join(bench.home, "state", "runs", "2", "run.json.new"), "{", 0o600)
	bench.write(filepath.Join(bench.home, "state", "runs", "3", "run.json"), "", 0o600)
	bench.capacity = []string{"--cpus", "1", "--memory", "1G"}
	bench.startWorker()
	run.wait(t, 75)
	run.expect(t, run.out.String(), "wants 2 cores and 64M, more than the worker's 1 and 1G")

	tooBig := bench.start("", "bash", "-c", "echo hi")
	tooBig.wait(t, 75)
	tooBig.expect(t, "", "not on the worker", "wants 2 cores")
	small := bench.start("", "sleep", "0.1")
	small.wait(t, 0)
	small.expect(t, "prepared\n", "run 4 passed")
	if refs := bench.refs(); len(refs) != 2 {
		t.Errorf("code kept for two runs: %v", refs)
	}
}

func TestALaneOutlivesWhatARunDoesToIt(t *testing.T) {
	bench := newBench(t)
	hooked := filepath.Join(bench.home, "hooked")
	spoil := `mkdir -p node_modules/deep; touch node_modules/deep/file; chmod -R a-w node_modules
git worktree lock .
touch "$(git rev-parse --git-dir)/index.lock"
hooks=$(git rev-parse --git-common-dir)/hooks; mkdir -p "$hooks"
printf '#!/bin/sh\ntouch %s\n' ` + hooked + ` >"$hooks/post-checkout"; chmod +x "$hooks/post-checkout"
chmod a-w .`
	bench.start("", "bash", "-c", spoil).wait(t, 0)
	bench.write(filepath.Join(bench.repository, "word"), "hello", 0o600)
	next := bench.start("", "bash", "-c", "cat word; ls -d node_modules 2>/dev/null; true")
	next.wait(t, 0)
	next.expect(t, "prepared\nhello", "run 2 passed")
	if _, err := os.Stat(hooked); err == nil {
		t.Error("a hook of the project ran in the worker's own git")
	}
	trash := filepath.Join(bench.home, "state", "trash")
	bench.until("the old lane is deleted", func() bool { left, err := os.ReadDir(trash); return err == nil && len(left) == 0 })
}

// deaf starts a process that has to be killed, and waits until it is one.
const deaf = "setsid bash -c 'trap \"\" TERM; echo deaf; while :; do sleep 0.2; done' & sleep 1; "

func TestAProcessSlowToEndSaysNothingAboutTheCommand(t *testing.T) {
	bench := newBench(t)
	run := bench.start("", "bash", "-c", deaf+"exit 3")
	run.wait(t, 3)
	run.expect(t, "prepared\ndeaf\n", "run 1 failed", "exit code 3")
}

func TestStartsOverARunThatIsSlowToEnd(t *testing.T) {
	bench := newBench(t)
	gate := filepath.Join(bench.home, "gate")
	run := bench.start("", "bash", "-c", fmt.Sprintf("[ -e %s ] && exit 0; %s sleep 50", gate, deaf))
	bench.until("the run works", func() bool { return strings.Contains(run.out.String(), "deaf\n") })
	bench.stopWorker()
	bench.write(gate, "", 0o600)
	bench.startWorker()
	run.wait(t, 0)
	run.expect(t, "prepared\ndeaf\nheavylane: the worker restarted, starting over\nprepared\n", "run 1 passed")
}

func TestWorksOnThisMachineWithoutSSH(t *testing.T) {
	bench := newBench(t)
	bench.write(filepath.Join(bench.home, "..", "bin", "ssh"), "#!/bin/sh\nexit 255\n", 0o755)
	bench.env = append(bench.env, "HEAVYLANE_WORKER=local")
	bench.stopWorker()
	bench.startWorker()
	bench.write(filepath.Join(bench.repository, "word"), "hello", 0o600)
	failed := bench.start("", "bash", "-c", "cat word; mkdir results; echo trace >results/new; exit 4")
	failed.wait(t, 4)
	failed.expect(t, "prepared\nhello", "run 1 failed", "what it left is in results")
	if _, err := os.Stat(filepath.Join(bench.repository, "results", "new")); err != nil {
		t.Error(err)
	}
}

func TestACheckInsideARunJoinsIt(t *testing.T) {
	bench := newBench(t)
	bench.env = append(bench.env, "HEAVYLANE_WORKER=local")
	run := bench.start("", "bash", "-c", "heavylane run -- bash -c 'echo inside; exit 5'")
	run.wait(t, 5)
	run.expect(t, "prepared\ninside\n", "run 1 failed")

	// 75 would make a script run the command a second time.
	taken := bench.start("", "bash", "-c", bench.program+" run -- bash -c 'exit 75'; echo $?")
	taken.wait(t, 0)
	taken.expect(t, "prepared\n1\n")
}

func TestSurvivesALostConnectionAndARestart(t *testing.T) {
	bench := newBench(t)
	gate := filepath.Join(bench.home, "gate")
	script := fmt.Sprintf("echo one; until [ -e %s ]; do sleep 0.1; done; echo two", gate)
	run := bench.start("", "bash", "-c", script)
	bench.until("the run works", func() bool { return strings.Contains(run.out.String(), "one\n") })
	bench.command("", "pkill", "-f", "^"+bench.program+" connect")
	bench.until("the client notices", func() bool { return strings.Contains(run.notes.String(), "getting back to the run") })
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

func TestKeepsAnAgentInTheQueue(t *testing.T) {
	bench := newBench(t)
	ask := func(command string) string {
		t.Helper()
		asked := fmt.Sprintf(`{"tool_name": "Bash", "cwd": %q, "tool_input": {"command": %q}}`, bench.repository, command)
		hook := exec.Command(bench.program, "hook")
		hook.Env, hook.Stdin = bench.env, strings.NewReader(asked)
		said, err := hook.Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(said)
	}
	if said := ask("bash -c 'exit 0'"); !strings.Contains(said, `"permissionDecision":"deny"`) || !strings.Contains(said, "heavylane run -- bash -c 'exit 0'") {
		t.Errorf("a check past the queue got %q", said)
	}
	if said := ask("HEAVYLANE_HERE=1 bash -c 'exit 0'"); said != "" {
		t.Errorf("a check meant for this machine got %q", said)
	}
	bench.env = append(bench.env, "HEAVYLANE_HERE=1")
	kept := bench.start("", "bash", "-c", "exit 0")
	kept.wait(t, 75)
	kept.expect(t, "", "HEAVYLANE_HERE is set")
	bench.env = append(bench.env, "HEAVYLANE_WORKER=")
	if said := ask("bash -c 'exit 0'"); said != "" {
		t.Errorf("without a worker the hook said %q", said)
	}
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

func TestTheBoardShowsTheQueueAndWhatTheWorkerForgot(t *testing.T) {
	bench := newBench(t)
	bench.stopWorker()
	bench.capacity = append(bench.capacity, "--keep", "1s")
	bench.startWorker()
	bench.write(filepath.Join(bench.repository, "say.sh"), "echo hello", 0o600)
	bench.start("", "bash", "say.sh").wait(t, 0)
	bench.until("the run is forgotten", func() bool { return len(bench.refs()) == 0 })

	port, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := port.Addr().(*net.TCPAddr)
	port.Close()
	board := exec.Command(bench.program, "board", "--port", strconv.Itoa(address.Port))
	board.Env = bench.env
	if err := board.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = board.Process.Kill(); _ = board.Wait() })

	// look opens the page's stream and reads the first word of it, the queue as it is.
	type live struct {
		Problem                    string
		Running, Waiting, Finished []struct{ ID int }
	}
	look := func() (now live) {
		answer, err := http.Get(fmt.Sprintf("http://localhost:%d/events", address.Port))
		if err != nil {
			return live{}
		}
		defer answer.Body.Close()
		lines := bufio.NewReader(answer.Body)
		_, _ = lines.ReadString('\n')
		line, _ := lines.ReadString('\n')
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &now); err != nil {
			t.Fatalf("%v in %q", err, line)
		}
		return now
	}
	bench.until("the forgotten run is shown", func() bool { now := look(); return len(now.Finished) == 1 && now.Finished[0].ID == 1 })

	gate := filepath.Join(bench.home, "gate")
	long := bench.start("", "bash", "-c", fmt.Sprintf("until [ -e %s ]; do sleep 0.1; done", gate))
	bench.until("the new run is shown", func() bool { now := look(); return len(now.Running) == 1 && now.Running[0].ID == 2 })

	bench.stopWorker()
	bench.until("the board misses the worker", func() bool { return look().Problem != "" })
	bench.startWorker()
	bench.write(gate, "", 0o600)
	long.wait(t, 0)
	bench.until("the board is back", func() bool {
		now := look()
		return now.Problem == "" && len(now.Finished) == 2 && len(now.Running) == 0
	})
}
