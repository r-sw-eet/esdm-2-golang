#!/usr/bin/env bash
# Both conformance levels for this repo's targets: C4 (golden replay, scripts/conformance.sh) per scenario and target,
# then level 2 (load conformance, `esdm-bench conform` from ../esdm-bench) on todo, directory, search, library and
# external-systems.
#
#   scripts/conformance-full.sh                  # every scenario of ../esdm-extensions/conformance/scenarios
#   scripts/conformance-full.sh todo search      # only these
#   C4_ARGS="--registry <file>" scripts/conformance-full.sh todo
#   L2_ONLY=1 scripts/conformance-full.sh todo   # skip C4
#
# Prints one line per scenario and target. Exit 0 when every check passes, 1 when one fails.
set -uo pipefail
cd "$(dirname "$0")/.."
export PATH="$HOME/go/bin:$PATH"
REPO="$(pwd)"
BENCH="${ESDM_BENCH:-$REPO/../esdm-bench}"
export ESDM_EXTENSIONS="$(scripts/spec-pin.sh)"
EXTENSIONS="$ESDM_EXTENSIONS"
TARGETS=(golang-esdb golang-postgres)
APPS=("$@")
if [ ${#APPS[@]} -eq 0 ]; then
  for f in "$EXTENSIONS"/conformance/scenarios/*.yaml; do APPS+=("$(basename "$f" .yaml)"); done
fi
fail=0
bin="$(mktemp -d)"
trap 'rm -rf "$bin"' EXIT
go build -o "$bin/esdm-conformance" ./cmd/esdm-conformance || exit 2

results=()
if [ -z "${L2_ONLY:-}" ]; then
  for t in "${TARGETS[@]}"; do
    for app in "${APPS[@]}"; do
      log="$bin/$app-$t.log"
      # shellcheck disable=SC2086
      if nice -n 19 "$bin/esdm-conformance" --target "$t" --force ${C4_ARGS:-} "$app" >"$log" 2>&1; then
        results+=("PASS $app [$t]")
      else
        results+=("FAIL $app [$t]: $(grep -E '^\[(FAIL|ERROR)\]' "$log" | head -1)")
        fail=1
      fi
      cat "$log"
    done
  done
fi

# Level 2 knows these apps; the others have C4 only. The bench generates each app from this repo's sources itself.
l2=()
for app in "${APPS[@]}"; do
  case "$app" in todo|directory|search|library|external-systems) l2+=("$app") ;; esac
done
if [ ${#l2[@]} -gt 0 ]; then
  [ -x "$BENCH/target/release/esdm-bench" ] || (cd "$BENCH" && CARGO_BUILD_JOBS=2 nice -n 19 cargo build --release) || exit 2
  for t in "${TARGETS[@]}"; do
    if ! grep -q "^  $t:" "$BENCH/bench.yaml"; then
      results+=("SKIP level 2 [$t]: esdm-bench has no such target")
      fail=1
      continue
    fi
    if (cd "$BENCH" && nice -n 19 ./target/release/esdm-bench conform --target "$t" --app "$(IFS=,; echo "${l2[*]}")"); then
      results+=("PASS level 2 [$t]: ${l2[*]}")
    else
      results+=("FAIL level 2 [$t]: ${l2[*]}")
      fail=1
    fi
  done
fi

printf '\n%s\n' "${results[@]}"
exit $fail
