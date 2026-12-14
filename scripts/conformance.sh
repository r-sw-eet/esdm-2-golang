#!/usr/bin/env bash
# C4 conformance: the Go targets against the golden answers in ../esdm-extensions/conformance.
# Generates the app from the scenario's model (or takes --app-dir), boots its compose stack with only the api published
# on host port 1816x (scenario N of a run gets 18160 + N) and compares the answers with the golden file and the registry.
#
#   scripts/conformance.sh --force todo                                  # target golang-esdb (EventSourcingDB)
#   scripts/conformance.sh --target golang-postgres --force todo orders
#   scripts/conformance.sh --keep --app-dir <generated app> --force todo  # leave the stack up
#   scripts/conformance.sh --record --force users                        # observe only, no compare
#
# --force is needed until the scenarios list golang-esdb and golang-postgres in their `targets:`.
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$HOME/go/bin:$PATH"
export ESDM_EXTENSIONS="$(scripts/spec-pin.sh)"

bin="$(mktemp -d)"
trap 'rm -rf "$bin"' EXIT
go build -o "$bin/esdm-conformance" ./cmd/esdm-conformance
nice -n 19 "$bin/esdm-conformance" "$@"
