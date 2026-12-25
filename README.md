# heavylane

One queue for the heavy checks of every project and every coding agent, run on another machine.

Several agents working side by side each start a browser test suite, a type check and a build, and
the machine you work on freezes. Heavylane sends those checks over SSH to a spare computer and runs
as many at once as fit there. For whoever starts a check nothing changes: the same command, the same
output, the same exit code.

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
  uncommitted changes included. Your index and branches are not touched.
- **Holds every run to its limits.** Cores, memory and time are set per check. A run starts when its
  share is free, and everything it started is gone when it ends, browsers and servers too.
- **Keeps runs apart.** Each has its own checkout and block of ports. Checkouts are reused, so
  dependencies and caches stay warm.
- **Doesn't repeat itself.** A command that already passed on the same files answers at once.
- **Survives a lost connection and a restart** of the worker.

There is no server to expose, no account and no token. The client starts `ssh`, and the worker
listens on a socket only its user can open.

Heavylane trusts everyone who can log in as the worker's user: a check may run any command there. It
is made for your own machines and your own code.

## Set up

The worker is a Linux machine with systemd, cgroup v2, `git`, `bash` and what your checks call. The
client needs `git` and `ssh`, with a key the worker accepts.

1. Build the client: `go install .`
2. Install the worker from here: `scripts/install-worker.sh user@host --cpus 16 --memory 26G`. Leave
   some memory for the system and for containers, which live outside a run's limits. Run the same
   command to update it later. The runs in progress start over.
3. Say where the worker is, in `~/.config/heavylane/config.toml`: `worker = "user@host"`
4. Describe the project's checks in `.heavylane.toml`. The [guide](docs/guide.md) shows how.

Variables every run needs on this worker, such as the path of a browser, go into
`~/.config/heavylane/worker.env` there, a `NAME=value` a line.

`heavylane guide` prints the guide. For coding agents there is a skill in
[skills/heavylane](skills/heavylane/SKILL.md): link it into their skills folder.

## When the worker is away

`heavylane run` exits with 75 when the worker can't be reached or doesn't take the command, so a
script can go on without it:

```bash
code=0
heavylane run -- "$@" || code=$?
[ "$code" = 75 ] || exit "$code"
exec flock "$XDG_RUNTIME_DIR/heavy-checks.lock" "$@"   # one at a time, on this machine
```

## Limits of the design

- One worker, one user, projects in git. Submodules and Git LFS are not sent.
- Containers a check starts are outside its limits and are not stopped with it.
- "The same files" means what git sees. A check that depends on the date, the network or the project's
  history can give another answer: use `--again`. A restarted worker forgets its answers, because its
  environment may have changed. After installing something on the worker, restart it.

## Development

`make check` runs everything. The end-to-end tests start a worker of their own on this machine and
need a systemd user session. They are skipped without one.

## License

[MIT](LICENSE)
