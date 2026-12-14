#!/usr/bin/env bash
# The generator's checks, then the generated todo apps of both targets: build, vet, gofmt and their own tests.
# With the stores up (eval "$(scripts/stores.sh up)") the apps' store tests run too.
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
cd "$root"
export ESDM_EXTENSIONS="$(scripts/spec-pin.sh)"
export FAMILY_DIR="${FAMILY_DIR:-$ESDM_EXTENSIONS/blueprint}"
export GOFLAGS="${GOFLAGS:--p=4}"

go build ./... && go vet ./...
test -z "$(gofmt -l cmd internal runtime)" || { gofmt -l cmd internal runtime; exit 1; }
# One package at a time: the live tests share one set of stores.
nice -n 19 go test -p 1 ./...

for target in golang-eventsourcingdb golang-postgres; do
    go run ./cmd/esdmgen generate examples/todo --target "$target" >/dev/null
done
for app in examples/todo/generated/golang-esdb examples/todo/generated/golang-postgres; do
    echo "== $app"
    (cd "$app" && nice -n 19 go build ./... && go vet ./... && test -z "$(gofmt -l .)" && nice -n 19 go test ./...)
done
