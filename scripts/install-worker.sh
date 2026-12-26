#!/usr/bin/env bash
# Installs or updates the worker as a systemd service of its user, on this machine or another one.
# Usage: scripts/install-worker.sh <local | user@host> [options of heavylane worker...]
set -euo pipefail
[ $# -gt 0 ] || { echo "usage: $0 <local | user@host> [--cpus N] [--memory 26G] [--keep 72h]" >&2; exit 2; }
host=$1
shift
cd "$(dirname "$0")/.."

# Runs a command line in the home folder of the worker's user.
on_worker() {
  if [ "$host" = local ]; then
    (cd && bash -c "$1")
  else
    ssh "$host" "$1"
  fi
}

on_worker 'command -v git && command -v bash && command -v systemd-run && systemctl --user show-environment' >/dev/null || {
  echo "the worker needs git, bash and systemd with a session of its user" >&2
  exit 1
}
case $(on_worker 'uname -sm') in
  'Linux x86_64') arch=amd64 ;;
  'Linux aarch64') arch=arm64 ;;
  *) echo "the worker has to be Linux on x86-64 or arm64" >&2; exit 1 ;;
esac
mkdir -p dist
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -o dist/heavylane .

on_worker 'mkdir -p .local/bin .config/systemd/user .config/heavylane'
# A running program can't be overwritten, but its file can be replaced.
on_worker 'cat > .local/bin/heavylane.new && chmod +x .local/bin/heavylane.new && mv .local/bin/heavylane.new .local/bin/heavylane' < dist/heavylane
sed "s|@OPTIONS@|$*|" scripts/heavylane.service | on_worker 'cat > .config/systemd/user/heavylane.service'
# Lingering keeps the user's services running with nobody logged in.
on_worker 'loginctl enable-linger && systemctl --user daemon-reload && systemctl --user enable --quiet heavylane && systemctl --user restart heavylane && sleep 1 && systemctl --user --no-pager --lines=3 status heavylane'
