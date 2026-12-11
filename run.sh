#!/usr/bin/env bash
# Build and run Neocortex. All Go caches, temp files and data stay inside this folder.
#   ./run.sh            build + start on http://127.0.0.1:8080
#   ./run.sh test       run the test suite
#   ./run.sh build      build bin/note-keeper only
#   ./run.sh -addr 127.0.0.1:9000 -data mydata   (extra flags are passed to the server)
set -euo pipefail
cd "$(dirname "$0")"
ROOT="$PWD"

export GOPATH="$ROOT/.gocache/gopath"
export GOMODCACHE="$ROOT/.gocache/mod"
export GOCACHE="$ROOT/.gocache/build"
export TMPDIR="$ROOT/.gocache/tmp"
export GOTMPDIR="$ROOT/.gocache/tmp"
export GOFLAGS="-modcacherw"
export GOTOOLCHAIN=local
mkdir -p "$TMPDIR"

case "${1:-}" in
  test)  shift; exec go test ./... "$@" ;;
  build) go build -o bin/note-keeper . && echo "built bin/note-keeper"; exit 0 ;;
esac

go build -o bin/note-keeper .
exec ./bin/note-keeper "$@"
