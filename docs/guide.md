# Running heavy checks with heavylane

Heavylane runs a project's heavy checks (test suites, type checks, builds made only to test) through
one queue, shared by every project, every worktree and every coding agent. The worker keeps the queue
and runs as many checks at once as fit into its cores and memory. It is a service on another machine
or on this same one, and you use it the same way in both cases.

## Run a check

    heavylane run -- make e2e

Many projects wrap this in a script of their own. Use the project's script when it has one.

- **What runs.** The files as they are on disk now, uncommitted changes and new files included.
  Files git ignores, such as `.env`, stay here. You can go on editing while the check runs: it has
  its own copy. If the files changed by its end, heavylane says so: the result is for the files as they
  were at the start. In that copy everything is a single commit: git there knows neither your history nor
  which files you edited, so a check that asks git what changed finds nothing. Run such a check here.
- **What you see.** The command's output, as if it ran here, and its exit code. What the command writes
  to stderr comes on stdout with the rest. Heavylane's own words go to stderr and start with
  `heavylane:`.
- **How long to wait.** The command returns when the check ends, so give it a long timeout or run it
  in the background. While the check waits in the queue it says what is ahead. Waiting is normal.
  Don't start the same check again or run it directly to go around the queue. When the worker is on
  this machine, that takes the cores the queue shares out.
- **After a failure.** The files the check left (traces, screenshots) are put where the command
  would have left them here, in place of older ones.
- **The same code twice.** When these files already passed the same command, the earlier output comes
  back at once. It counts as having run the check. A failure is never an answer, and one after a pass
  takes the pass back. `HEAVYLANE_AGAIN=1` before the project's own command (or `--again` after
  `heavylane run`) runs it anew, to look for a test that fails now and then.
- **Stopping.** Ctrl-C or SIGTERM stops the check on the worker too. A broken connection doesn't:
  the client gets back to the run by itself.
- **A check that starts another one.** Inside a run `heavylane run` is the command itself, within the
  limits of that run.

## Exit codes

| Code | Meaning |
| --- | --- |
| the command's own | the check ran. A command that itself exits with 75 is reported as 1. |
| 1 | also: a mistake in `.heavylane.toml`, or somebody cancelled the run. Stderr says which. |
| 124 | stopped at its time limit |
| 75 | the worker didn't take it: it can't be reached, the files couldn't be sent, it couldn't start the run, it has less than the check wants, or the settings don't send this command there. Run it here, the way the project does: its script does so by itself. Without a script, check that the command is spelled as in `.heavylane.toml`, then run it with `HEAVYLANE_HERE=1` before it. |
| 130 | stopped by you |

## Look at the queue

    heavylane list          # what runs, what waits, what finished last
    heavylane log 41        # a run's output, also while it runs
    heavylane cancel 41     # stop a run; only your own, others may be waiting for it
    heavylane board         # the queue and statistics of every project, as a page for people

The worker keeps a run's output for three days unless told otherwise. The board's statistics go back
further: what ran, for how long and how it ended is kept for good, the command and the branch with it.

## Priorities

`--priority high` (or `HEAVYLANE_PRIORITY=high`) is for a check somebody waits for before a merge.
Leave the rest at what the project's settings say. A run that waits rises by one priority every ten
minutes.

## Settings of a project

`.heavylane.toml` in the root of the repository says which commands the worker takes:

```toml
project = "shop"
# Run before every command, in the project's root. The checkout is kept between runs, ignored
# files with it, so installing dependencies again takes a moment.
prepare = "npm ci --prefer-offline"
# What a failed run sends back. Name places only the checks write, ignored by git: both sides empty
# them before they fill them.
artifacts = ["test-results"]
# Variables taken from the client's environment. The worker remembers them with the run, for three days
# unless told otherwise, and `heavylane list --json` shows them.
pass_env = ["SPEC"]
# Commands that change files here never go to the worker, even when a check below matches them.
here = '.* (--fix|--update)( .*)?'

[env]
# Runs go side by side, each in a lane: a checkout and a block of 100 ports of its own. The prepare
# script takes the same placeholders. After a dollar sign, as in ${port}, they are the shell's.
APP_PORT = "{port}"
DATABASE_PORT = "{port+90}"
DATABASE_CONTAINER = "shop-db-{lane}"

[[check]]
name = "e2e"
# A regular expression for the whole command. The first check that matches counts.
match = 'make e2e( .*)?'
# What a run may use. It starts when this much is free, and can't take more.
cpus = 8
memory = "12G"
timeout = "25m"
priority = "low"
env = { WORKERS = "{cpus}" }
```

## Keep coding agents in the queue

Instructions get forgotten, and an agent runs `make e2e` directly. `heavylane hook` stops it: the agent
calls it before each shell command, and when that is a check from `.heavylane.toml`, the hook refuses
and says how to run it. It looks into `cd web && ...`, `timeout 300 ...`, `bash -c '...'` and loops, and
leaves alone what only mentions a check, such as a commit message. Scripts the agent starts are not
looked into. In a project without `.heavylane.toml`, or without a worker, it does nothing.

Claude Code reads hooks from `~/.claude/settings.json`, Codex from `~/.codex/hooks.json`. Both take the
same entry. Codex runs it once you have trusted it in `/hooks`, where `statusMessage` is its name.

```json
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {
            "type": "command",
            "command": "heavylane hook",
            "timeout": 10,
            "statusMessage": "Heavylane: keeping checks in the queue"
          }
        ]
      }
    ]
  }
}
```

A project whose checks have a script of their own says so in `.heavylane.toml`:

```toml
[hook]
# Commands that go to the queue by themselves, though a check matches them.
allow = 'make check'
# Commands that belong in the queue, though no check takes them as they are.
refuse = 'npx playwright test.*'
# What the agent is told. Without it that is `heavylane run -- <the command>`.
say = "Use scripts/check.sh <command>."
```

`HEAVYLANE_HERE=1` before a command lets it run here: when the queue didn't take it (exit code 75), or
when you want it here. `heavylane run` with it exits with 75 at once, so a script runs the check here.

## What stays out

A command whose result is files you need here (a build to serve, generated code) doesn't belong in
the checks: only the artifacts of a failed run come back.
