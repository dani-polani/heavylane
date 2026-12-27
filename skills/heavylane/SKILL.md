---
name: heavylane
description: >-
  Run heavy checks (test suites, end-to-end tests, type checks, linters) through heavylane, one queue
  shared by every project and agent. Use before running any such check in a repository with a
  .heavylane.toml, when output says "heavylane: waiting behind" or "not on the worker", when a check
  waits or fails on the worker and its log is needed, and when asked to set the queue up or to connect
  a project to it.
---

# Heavylane

One queue runs the heavy checks of every project and agent. The worker, which keeps it, is another
machine or a service on this one. `worker` in `~/.config/heavylane/config.toml` says which: `local` is
this machine. You use both the same way.

1. Look for the project's own way first: its agent instructions (`AGENTS.md`, `PROJECT.md`,
   `README.md`) name the script or target that goes through the queue. Use it.
2. With no such script, run the command yourself: `heavylane run -- <command>`. Exit code 75 means the
   worker didn't take it. Then run it here, as the project says, or with `HEAVYLANE_HERE=1` before it.
3. Give it a long timeout or run it in the background. Waiting in the queue is normal: don't start
   the check again, don't run it past the queue, don't cancel other agents' runs. With a worker on
   this machine a check run past the queue slows down everybody's, yours too.

When a hook refuses a check, run it the way the refusal says. `HEAVYLANE_HERE=1` is not a way around the
queue: it is for exit code 75 and for a user who wants the check here.

`heavylane list` shows the queue, `heavylane log <run>` a run's output.

When these files already passed the check, its earlier output comes back at once and counts as a run.
`HEAVYLANE_AGAIN=1` before the project's own command runs it anew.

A check runs on the files as they were when you started it. When heavylane says they changed after that,
its result doesn't cover your later edits: run the check again before you report it.

Read `heavylane guide` before you set a priority or connect a project. It also describes the settings
file.

## Set up a worker

The README of heavylane has the steps for both cases. Ask the user which one they want, and how many
cores and how much memory the checks may take when it is this machine. About two thirds leave it
usable. Installing puts a service into the user's systemd session and starts it, so do it only when
asked. Then run one check and see that it finds its tools: the worker doesn't read the shell's profile.

## Connect a project

1. Find the checks that load the machine, and what each writes: only commands whose result is their
   output and exit code belong on the worker.
2. Write `.heavylane.toml` as the guide shows. Start with generous limits, run each check twice (the
   second time with `--again`), and set the limits by the peak heavylane reports.
3. Make runs independent of each other: ports, databases and container names come from `{port}` and
   `{lane}`. Start two of the same check at once, with different files, to see that they pass.
4. Say in the project's agent instructions how checks are run. When the project has a script for them,
   add `[hook]` to `.heavylane.toml`, so that `heavylane hook` names it.
