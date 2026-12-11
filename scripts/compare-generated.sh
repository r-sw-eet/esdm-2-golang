#!/usr/bin/env bash
# Runs the comparison of reference/todo with the Rust app against the GENERATED todo apps instead of the reference.
# The comparison builds its Go app with `go build -tags <store> -o <binary> .`; a `go` first on PATH turns exactly that
# call into a build of the generated app of the store, and passes every other call on. The reference stays untouched.
# Needs the stores (eval "$(scripts/stores.sh up)") and the Rust apps (ESDM_RUST_TODO_BIN, ESDM_RUST_TODO_PG_BIN).
# Usage: scripts/compare-generated.sh [test pattern, e.g. TestSameAsTheRustApp]
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
real_go="$(command -v go)"
shims="$(mktemp -d)"
trap 'rm -rf "$shims"' EXIT

(cd "$root" && "$real_go" run ./cmd/esdmgen generate examples/todo --target golang-eventsourcingdb >/dev/null)
(cd "$root" && "$real_go" run ./cmd/esdmgen generate examples/todo --target golang-postgres >/dev/null)

cat >"$shims/go" <<SHIM
#!/usr/bin/env bash
if [ "\$#" -eq 6 ] && [ "\$1" = build ] && [ "\$2" = -tags ] && [ "\$4" = -o ] && [ "\$6" = . ]; then
    case "\$3" in
        "") app="$root/examples/todo/generated/golang-esdb" ;;
        postgres) app="$root/examples/todo/generated/golang-postgres" ;;
        *) exec "$real_go" "\$@" ;;
    esac
    echo "\$app" >>"$shims/built"
    cd "\$app" && exec nice -n 19 "$real_go" build -o "\$5" .
fi
exec "$real_go" "\$@"
SHIM
chmod +x "$shims/go"

# `go test` puts GOROOT/bin first on the PATH of its tests, so the test binary is built here and run by itself.
cd "$root/reference/todo"
"$real_go" test -c -o "$shims/todo.test" .
status=0
PATH="$shims:$PATH" "$shims/todo.test" -test.count=1 -test.v -test.timeout=30m \
    -test.run "${1:-TestSameAsTheRustApp|TestBootExitsLikeTheRustApp|TestStartingLikeTheRustApp|TestHaltLikeTheRustApp}" || status=$?
echo "compare-generated: the Go apps under comparison were built from:"
sort "$shims/built" 2>/dev/null | uniq -c || echo "  nothing: no comparison built a Go app"
exit "$status"
