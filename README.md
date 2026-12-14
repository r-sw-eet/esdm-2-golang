# esdm-2-golang

Go codegen of the ESDM family: an ESDM model in, a runnable Go app out, with its events in
EventSourcingDB or PostgreSQL and its read models in MongoDB.

It is the sixth generator next to esdm-2-nimbus, esdm-2-symfony, esdm-2-python, esdm-2-opencqrs and
esdm-2-rust, and it emits apps that behave like theirs. The spec and the shared conformance suite live
in [esdm-extensions](https://github.com/r-sw-eet/esdm-extensions).

Implements blueprint 0.3 ([esdm-extensions/blueprint](https://github.com/r-sw-eet/esdm-extensions/blob/main/blueprint/BLUEPRINT.md)).

Version: v0.3.2

## The ESDM generator family

| Repository                                                     | Language          | Target stack                               |
|----------------------------------------------------------------|-------------------|--------------------------------------------|
| [esdm-2-nimbus](https://github.com/r-sw-eet/esdm-2-nimbus)     | TypeScript / Deno | Nimbus + Hono                              |
| [esdm-2-symfony](https://github.com/r-sw-eet/esdm-2-symfony)   | PHP               | Symfony                                    |
| [esdm-2-python](https://github.com/r-sw-eet/esdm-2-python)     | Python            | Django                                     |
| [esdm-2-opencqrs](https://github.com/r-sw-eet/esdm-2-opencqrs) | Java              | Spring Boot + OpenCQRS                     |
| [esdm-2-rust](https://github.com/r-sw-eet/esdm-2-rust)         | Rust              | axum                                       |
| [esdm-2-golang](https://github.com/r-sw-eet/esdm-2-golang)     | Go                | net/http                                   |
| [esdm-extensions](https://github.com/r-sw-eet/esdm-extensions) | -                 | ESDM family proposals and shared contracts |

## Targets

| Target                   | Slug (output dir)            | Event store                                                  |
|--------------------------|------------------------------|--------------------------------------------------------------|
| `golang-eventsourcingdb` | `generated/golang-esdb/`     | EventSourcingDB 1.3.0+, through the app's own v2 HTTP client |
| `golang-postgres`        | `generated/golang-postgres/` | PostgreSQL 16, one `eventstore` table, through pgx v5        |

Each generated app is a module of its own with only its store's files and driver. The app speaks
only the v2 API of EventSourcingDB; a proxy in front of the store must let the HTTP method `QUERY`
through. Read models live in MongoDB 7 through the official driver v2.

## What the generated app is

| Part        | Choice                                                                 |
|-------------|------------------------------------------------------------------------|
| HTTP        | `net/http` of the standard library                                     |
| Event store | EventSourcingDB or PostgreSQL, see Targets                             |
| Read models | MongoDB 7, one `rm_<name>` collection per read model                   |
| CQRS        | no framework: deciders and folds are plain functions over a thin store |
| Telemetry   | OpenTelemetry spans and metrics over OTLP                              |

The app is cut into the modules of the family's runtime map (proposal 1001) and follows its runtime
contract (1002). `modules.json` beside the compose file lists every module with its files and
functions, and `conformance/modules.py` in esdm-extensions checks it.

## Use

Go 1.27 or newer.

```bash
go run ./cmd/esdmgen generate examples/todo --target golang-eventsourcingdb
go run ./cmd/esdmgen generate examples/todo --target golang-postgres
cd examples/todo/generated/golang-esdb && docker compose up
```

`generate` runs `esdm lint` first (`scripts/fetch-esdm.sh` puts the tool in `tools/`); `--skip-lint`
leaves it out.

## Tests

```bash
eval "$(scripts/stores.sh up)"     # EventSourcingDB, PostgreSQL and MongoDB in containers
scripts/test.sh                    # generator checks, then the generated todo apps of both targets
scripts/conformance.sh todo        # one C4 scenario against the golden answers
scripts/stores.sh down
```

The live tests share one set of stores, so `go test -p 1 ./...` runs one package at a time.
`reference/todo` is the hand-written app that the generated todo app must equal byte for byte.

The tests and the conformance scripts read the spec repo from `ESDM_EXTENSIONS`; unset, from a copy of
`../esdm-extensions` at tag v0.3.1 that `scripts/spec-pin.sh` makes in `../esdm-extensions-pin/v0.3.1/` (`scripts/test.sh` runs it; before a plain `go test`, run it once).

## Roadmap

- [ ] **Event-sourcing and CQRS framework.** The generated app uses no such framework yet: its runtime is plain
  code over a thin store. A mature Go framework or package will be adopted once one is found worthy, which
  means it can meet the family blueprint on both targets. Until then, existing frameworks serve as inspiration. ArchitectureKit, which also exists for this language, is one such source.

## License

[MIT](LICENSE) © 2026 Ralf Süss
