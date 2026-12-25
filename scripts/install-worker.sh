#!/usr/bin/env bash
# Installs or updates the worker on another machine, as a systemd service of its user.
# Usage: scripts/install-worker.sh <user@host> [options of heavylane worker...]
set -euo pipefail
[ $# -gt 0 ] || { echo "usage: $0 <user@host> [--cpus N] [--memory 26G] [--keep 72h]" >&2; exit 2; }
host=$1
shift
cd "$(dirname "$0")/.."

case $(ssh "$host" uname -m) in
  x86_64) arch=amd64 ;;
  aarch64) arch=arm64 ;;
  *) echo "no build for this machine" >&2; exit 1 ;;
esac
mkdir -p dist
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -o dist/heavylane .

ssh "$host" 'mkdir -p .local/bin .config/systemd/user .config/heavylane'
# A running program can't be overwritten, but its file can be replaced.
ssh "$host" 'cat > .local/bin/heavylane.new && chmod +x .local/bin/heavylane.new && mv .local/bin/heavylane.new .local/bin/heavylane' < dist/heavylane
sed "s|@OPTIONS@|$*|" scripts/heavylane.service | ssh "$host" 'cat > .config/systemd/user/heavylane.service'
# Lingering keeps the user's services running with nobody logged in.
ssh "$host" 'loginctl enable-linger && systemctl --user daemon-reload && systemctl --user enable --quiet heavylane && systemctl --user restart heavylane && sleep 1 && systemctl --user --no-pager --lines=3 status heavylane'
