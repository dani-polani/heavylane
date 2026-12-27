# heavylane

One queue for the heavy checks of every project and every coding agent, on the machine you work on or
on a spare one.

Several agents working side by side each start a browser test suite, a type check and a build, and
the machine freezes. Heavylane puts those checks into one queue and runs as many at once as fit into
the cores and the memory you give it. For whoever starts a check nothing changes: the same command,
the same output, the same exit code.

```console
$ heavylane run -- make e2e
heavylane: waiting behind 40 (shop e2e, running)
heavylane: run 41, check "e2e": running, 8 cores, 12G, at most 25m0s
...
846 passed (8.5m)
heavylane: run 41 passed in 8m43s, using up to 9.8G of 12G
```

## What it does

- **Runs the files as they are.** A snapshot of the working folder goes over with `git push`,
  uncommitted changes included. Your index and branches are not touched. When the files change before
  the run ends, you are told that its result is for the earlier ones.
- **Holds every run to its limits.** Cores, memory and time are set per check. A run starts when its
  share is free, and everything it started is gone when it ends, browsers and servers too.
- **Keeps runs apart.** Each has its own checkout and block of ports. Checkouts are reused, so
  dependencies and caches stay warm.
- **Doesn't repeat itself.** A command that already passed on the same files answers at once.
- **Survives a lost connection and a restart** of the worker.
- **Shows what it does**, on a [page](#watch-it) with the queue and the statistics of every project.

The worker, which keeps the queue, is a service of your user. It listens on a socket only that user
can open, and clients on other machines reach it through `ssh`. There is no server to expose, no
account and no token.

Heavylane trusts everyone who can log in as the worker's user: a check may run any command there. It
is made for your own machines and your own code.

## Set up

The worker needs Linux on x86-64 or arm64 with systemd 253 or later (Ubuntu 24.04 and Debian 13 have
it, Ubuntu 22.04 and Debian 12 don't), cgroup v2, `git`, `bash` and what your checks call. The client
runs on Linux and needs `git` 2.34 or later. It also builds for macOS, but nobody has tried it there
yet. To build both you need Go 1.25 or later.

First build the client, in a clone of this repository: `go install .` puts `heavylane` into
`$(go env GOPATH)/bin`, which has to be on your `PATH`.

### On one machine

This is the quickest way to try it. The checks run where you work, inside the share you leave them.

1. Install the worker and give it about two thirds of the machine, so that the rest stays free for
   you. With 16 cores and 32 GB: `scripts/install-worker.sh local --cpus 10 --memory 20G`
2. Say where it is, in `~/.config/heavylane/config.toml`: `worker = "local"`
3. Let the checks find the tools your shell finds:
   `echo "PATH=$PATH" >> ~/.config/heavylane/worker.env && systemctl --user restart heavylane`

### On a spare machine

The checks leave the machine you work on alone, and get all of the other one.

1. Let your SSH key in there, without a question: `ssh -o BatchMode=yes user@host true` has to work.
2. Install the worker from here: `scripts/install-worker.sh user@host --cpus 16 --memory 26G`. Leave
   some memory for the system.
3. Say where it is, in `~/.config/heavylane/config.toml`: `worker = "user@host"`

### Either way

- **See that it answers.** `heavylane list` prints the head of an empty table.
- **Describe the project's checks** in its `.heavylane.toml`. The [guide](docs/guide.md) shows how,
  and `heavylane guide` prints it.
- **Give the checks their environment.** They get the worker's, without what your shell's profile
  sets. If a run can't find `node` or `pnpm`, put a line `PATH=...` with the whole path into
  `~/.config/heavylane/worker.env` on the worker (it can't refer to `$PATH`), along with other
  variables every run needs. Then restart it: `systemctl --user restart heavylane`.
- **Tell your coding agents.** Link [skills/heavylane](skills/heavylane/SKILL.md) into their skills
  folder, and name the command that runs a check in the project's instructions.
- **Hold them to it.** An agent that forgets and runs a check directly is stopped by `heavylane hook`
  and told how to run it. The [guide](docs/guide.md#keep-coding-agents-in-the-queue) has the entry for
  Claude Code and Codex.
- **Update** with the command that installed the worker, and `go install .` for the client. The runs
  in progress start over.

Containers a check starts live outside its limits, so leave room for them as well.

The installer makes a systemd service of your user and turns on lingering, which keeps it running when
you are logged out. To remove it: `systemctl --user disable --now heavylane`, then delete
`~/.local/share/heavylane`, `~/.config/heavylane` and `~/.local/bin/heavylane` on the worker.

## Watch it

`heavylane list` prints the queue. `heavylane board` shows it as a page, at <http://localhost:7357> for as
long as the command runs:

![Three checks as animals that pull crates to a flag, two more waiting in line at a house](docs/board.png)

Each project has its animal, and a crate stands for two cores. The animal reaches the flag about when
such a check usually ends. Those that wait stand in line at the house. Further down are the latest runs, and for today, a week, a month and all time
how many checks each project ran, how long they took and how long they waited:

![A chart of the time in checks by day, and a table of checks for each project](docs/board-statistics.png)

The worker drops a run's code and output after three days (`--keep`). What ran, when, for how long and
how it ended stays in `~/.local/share/heavylane/history.jsonl` on the worker, a few hundred bytes a run.
To start the statistics anew, delete that file and restart the worker.

The page opens only on the machine where the command runs, and nothing on it changes the queue.

## In a script or a hook

The command's output comes on stdout, what it wrote to stderr included. Heavylane's own lines go to
stderr. A hook whose stderr is what the agent reads has to send the output there: `>&2`.

The time limit of a check counts from its start, and a run stopped at it exits with 124. Waiting in the
queue has no limit, so give the hook or the script around it a long one.

## When the worker is away

`heavylane run` exits with 75 when the worker can't be reached or doesn't take the command, so a
script can go on without it. On Linux:

```bash
code=0
heavylane run -- "$@" || code=$?
[ "$code" = 75 ] || exit "$code"
exec flock "$XDG_RUNTIME_DIR/heavy-checks.lock" "$@"   # one at a time, on this machine
```

When only the connection breaks, the run goes on and the client gets back to it by itself. When the
worker restarts, the runs in progress start over. When the worker doesn't come back, the client gives
up after three minutes of trying and exits with 75 as well.

## Limits of the design

- One queue is one worker of one user. `HEAVYLANE_WORKER=user@host` before a command picks another
  worker for it, but nothing spreads the runs over several.
- Projects are git repositories. Submodules and Git LFS are not sent.
- Containers a check starts are outside its limits and are not stopped with it.
- A run gets your files with every uncommitted edit in them, but as a single commit: git there knows
  neither the project's history nor which files you edited. A check that asks git what changed, such as
  `vitest --changed`, belongs on your own machine.
- "The same files" means what git sees. A check that depends on the date or the network can give another
  answer: use `--again`. A restarted worker forgets its answers, because its
  environment may have changed. After installing something on the worker, restart it.

## Similar tools

- [Robosled](https://github.com/robosled/robosled) learns how much memory each command needs and starts
  it when that much is free. When memory still runs out, it stops the newest command and runs it again.
  It needs no service, works on macOS and Linux, and can send waiting commands to several other machines
  over `ssh`.
- [agent-task-queue](https://github.com/block/agent-task-queue) gives agents a queue as an MCP server,
  with a command line tool beside it. It runs commands one after another on one machine, and in parallel
  where you allow it.

Heavylane was made for browser test suites on a spare Linux machine. Such a suite needs free ports and
cores it can count on, and its traces after a failure. So every run has a checkout and ports of its own
and hard limits on cores and memory, and a failed run sends its traces back.

On a single laptop, above all a Mac, Robosled is the better choice. It needs no settings, and it goes by
the memory that is free at the moment, with your own work counted in.

## Development

`make check` runs everything. The end-to-end tests start a worker of their own on this machine and
need a systemd user session. They are skipped without one.

## License

[MIT](LICENSE). The board's fonts, Pixelify Sans and VT323, are under the SIL Open Font License, which
lies beside them in `internal/board/page`.
