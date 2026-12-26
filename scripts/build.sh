#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
exec go run -buildvcs=false ./scripts/build.go "$@"
