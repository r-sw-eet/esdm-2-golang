# esdm-2-golang - scope

Plan of record for the Go generator of the ESDM family. Written 2026-12-09, before any code existed.
Where the plan and the built system differ later, the built system wins and this document says so
inline.

---

## 1. Where it sits

The family is generators around one spec, `../esdm-extensions`: the proposals, the blueprint with its
test catalog (`blueprint/tests.json`) and shared vectors, and the C4 conformance data. Each generator
is standalone, written in its own stack's language, and emits an app that behaves like the others.

| Repo                | Language   | Emits                               | Event stores   |
|---------------------|------------|-------------------------------------|----------------|
| `esdm-2-nimbus`     | TypeScript | Nimbus + Hono                       | ESDB, Postgres |
| `esdm-2-symfony`    | PHP        | Symfony                             | Postgres, ESDB |
| `esdm-2-python`     | Python     | Django                              | Postgres, ESDB |
| `esdm-2-opencqrs`   | Java       | Spring Boot + OpenCQRS              | ESDB, Postgres |
| `esdm-2-rust`       | Rust       | axum, no CQRS framework             | ESDB, Postgres |
| **`esdm-2-golang`** | **Go**     | **net/http, no CQRS framework**     | **ESDB, Postgres** |

`esdm-2-rust` is the template: it is the most complete reference for the runtime modules, and Go can
follow its structure closely. The family starts at blueprint 0.3.0, so this generator joins at that
level: proposals 0001, 0002, 0005 to 0010 and 1001 to 1003, all IDs of the test catalog.

## 2. Why no framework

The emitted app talks to EventSourcingDB with its own small v2 client (below), and uses no CQRS framework.

- **ArchitectureKit** (the native web, Go v2.2.2 on 2026-12-09) was compared with the runtime contract
  (`esdm-extensions/handoff-wave3/s152/architecturekit-compare.md`, local). It covers the write side and
  in-memory projections only: no process managers, durable halts, MongoDB read models or PostgreSQL
  store, and its answers break the contract in places (422 instead of 409, a restart on a stopped
  worker). It also changes very often. Decided on 2026-12-09: not now; check again when it is mature.
  Modules 1001 M1, M2 and M8 keep seams where it could stand later.
- **The family convention is plain code over a thin client.** Commands, folds and guards are pure
  functions; the store seam is a few calls. That is also what makes emitted tests need no database.

The store calls are the app's own, over `net/http` (decided in phase 1, 2026-12-09). The official client
`eventsourcingdb-client-golang/v2` v2.3.6 falls back to the v1 API by itself when its ping gets 404 or 405, even
from a proxy, and its API choice and transport are not open to the caller. So it cannot be held to v2 only (rule
R14-1). The own client speaks only `/api/v2`: QUERY for reads, POST for writes.

## 3. Targets

| Field       | `golang-eventsourcingdb`                 | `golang-postgres`                       |
|-------------|------------------------------------------|-----------------------------------------|
| Slug        | `golang` (`<app>/generated/golang/`)     | `golang-postgres`                       |
| Event store | EventSourcingDB 1.3.0+, v2 API only, own client | PostgreSQL 16, one `eventstore` table   |
| Read models | MongoDB 7 (`rm_*`), mongo-go-driver v2   | the same                                |
| HTTP        | `net/http` with Go 1.22+ route patterns  | the same                                |
| Build       | Go modules, generator and app            | the same                                |

The PostgreSQL target uses `pgx` v5 and copies the table layout, the commit queue under one advisory
lock and the hash chain of `esdm-2-rust` (its README, "Targets").

## 4. The generator

Written in Go. YAML through `gopkg.in/yaml.v3`, so `on:` stays a string. Emitted code comes from
`text/template` and passes `gofmt` and `go vet`; runtime files are copied, as in rust's `runtime/`.

```
esdm-2-golang/
  go.mod
  cmd/esdmgen/              CLI: generate, targets [--json]
  internal/model/           loader, resolved model, gates (model-gates vectors)
  internal/feel/            lexer, parser, checker, Go emission (feel, feel-product vectors)
  internal/emit/            the emitter, per module of 1001
  runtime/                  files copied into apps
  examples/<app>/           models from the family, esdmgen.yaml; generated/ is disposable
  reference/todo/           hand-written reference app
  scripts/                  test.sh, stores.sh, fetch-esdm.sh, conformance.sh
```

## 5. Phases

Each phase is checkable on its own. Every rule of the blueprint gets its catalog test IDs in the phase
that builds it; `conformance/blueprint_tests.py check ../esdm-2-golang --mode report` shows what is left.

**Phase 0 - pure logic.** Go module, CLI skeleton, the model loader and its gates, FEEL, and every
other shared vector that needs no store (parse-params, classify, error-envelope, safe-id, words, ...).
Gate: the vector files pass in `go test`, and a broken case fails.

**Phase 1 - reference app.** Hand-write `reference/todo/` on both stores, exactly the app `todo` should
generate. Compare its answers and stored events with the rust app and the golden file. Do not skip.

**Phase 2 - write side.** Events, state, fold, commands, handlers, both stores, errors, boot.
Gate: `todo` generates, compiles, boots; a POST appends the right type, subject and envelope.

**Phase 3 - read side.** Rows, projectors, durable cursors, queries with 0008, search with 0009.

**Phase 4 - 0001 and 0002 in apps, emitted tests.** State machines, guards, invariants, GWT tests.

**Phase 5 - 1003 and C4.** The console contract and the C4 runner. Gate: all 11 scenarios on both
targets.

**Phase 6 - reactions.** Policies with 0005, process managers (0006), boundaries (0007), external
systems (0010).

**Phase 7 - runtime contract 1002.** Lanes, retry and halt, health, ops CLI, boot exit codes, the
esdm-bench black box on both targets.

**Phase 8 - release gate.** All catalog IDs, both tiers green with 0 skipped, C4, black box, modules
check, the speed matrix. Then the family table in all READMEs gets the Go row.

## 6. Non-goals

- A BPMN mapper. `../bpmn-2-esdm` is the one the family shares.
- A manual-code seam in the emitted app. Change the model, regenerate.
- ArchitectureKit, until it is mature (section 2).
