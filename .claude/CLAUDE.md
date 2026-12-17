# CLAUDE.md

This file provides guidance to coding agents when working
with code in this repository.

## Design Reference

The canonical ADR for this project is
`~/work/architecture-decision-records/architecture-decision-records/ai-gateway/ODH-ADR-0001-Tokenomics.md`.
It is the authoritative specification for the Metering Service
architecture, admission contract, budget object model, storage schema,
API surface, authentication model, and BYOM/federated mode. Consult it
when design questions arise that aren't answered by the code.

Related: the shared OIDC identity contract ADR at
`../model-serving/ODH-ADR-MS-0007-ai-grid-shared-oidc-identity-contract.md`
(relative to the Tokenomics ADR) defines the org/group conventions the
metering service relies on.

## Requirements

- Go 1.26+ (see `go.mod`)
- Rust stable 1.96+ (see `rust-toolchain.toml`)
- PostgreSQL (for the metering service data store)
- Redis (for admission flags and balance counters)
- Docker or Podman (for container builds)

## Quick Reference

```console
make fmt          # format Go and Rust sources
make test         # Go unit tests (excludes e2e)
make test-rust    # Rust admission crate unit tests
make rust-build   # Rust library + examples (debug)
make rust-release # Rust library + examples (release)
make test-e2e     # e2e tests (requires running service, PostgreSQL, Redis)
make run          # start the service against .local/config.yaml
```

Run a single Go test:

```console
go test -race -run TestName ./internal/handler/
```

Run a single Rust test:

```console
cargo test --manifest-path metering-admission/Cargo.toml -- test_name
```

> **E2E cache warning:** always run e2e tests with `-count=1` (as
> `make test-e2e` does). The tests depend on a live service, PostgreSQL,
> and Redis — without `-count=1`, `go test` can replay a stale cached
> pass without sending any requests.

## Architecture

Two components, one repo:

```
Client → Praxis → Redis (admission read via Rust crate)
                     ↑
           Metering Service (sole writer, Go)
                     ↑
           OTEL Collector (CloudEvents)
                     ↑
                  Praxis (usage emission)
```

**Metering Service (Go):** event-driven accounting — pricing, policy
resolution, balance tracking, admission flag computation. Sole writer of
Redis flags and PostgreSQL state.

**Metering Admission (Rust crate):** read-only library linked by Praxis
to read admission flags from Redis. Owns the key layout and encoding so
Praxis contains no key names.

### Crate dependency flow

```
Praxis (consumer)
  -> metering-admission (this repo, Rust crate)
  -> Redis (read-only)
```

### Go package layout

```
cmd/metering-service    # binary entrypoint
internal/
  accounting/           # usage event pricing and charge settlement
  admission/            # flag computation (allow / over / deny) and state
  api/                  # API types: CloudEvent, model, usage, errors
  balance/              # balance counters, flags, renewal, utilization
  catalog/              # LiteLLM catalog rate import
  config/               # YAML config loading and validation
  handler/              # Gin HTTP handlers (CRUD, events, usage, utilization)
  metrics/              # Prometheus metrics
  period/               # budget period arithmetic (monthly, weekly, daily)
  server/               # HTTP server setup and routing
  store/                # store interface and error types
    postgres/           # PostgreSQL store implementation
    redis/              # Redis store (flags, balances)
  utils/                # pagination helpers
migrations/             # golang-migrate numbered SQL files
```

### Rust crate layout

```
metering-admission/
  src/
    lib.rs              # re-exports admission module
    admission/
      mod.rs            # Identity, Subject, Resource, KVStore trait, errors
      client.rs         # AdmissionClient: read + fold flags
      keys.rs           # Redis key construction, resource hashing
      redis/mod.rs      # RedisKVStore implementation
      utils.rs          # key escaping
  examples/
    admission-check.rs  # CLI harness invoked by e2e tests
```

## Two-Language Contract

The Go service writes admission flags and the Rust crate reads them.
They share:

1. **Redis key format:** `ai-metering:{tenant}:admit:{kind}:{id}:{resource_hash}`
2. **Resource hash:** sorted key=value pairs, pipe-separated, SHA-256 truncated to 16 hex chars
3. **Flag values:** `allow`, `over`, `deny` (string literals)
4. **Group key escaping:** `%` → `%25`, `/` → `%2F` to distinguish literal slashes from org/name separators
5. **Fold semantics:** `deny` beats `over` beats `allow` (most-restrictive wins)

When changing key layout, hashing, escaping, or flag semantics in one
language, make the matching change in the other and ensure the
cross-language unit tests (`resource_hash_matches_go`) still pass.

## Store Layer Conventions

- **Error containment:** `store.StoreError` wraps PostgreSQL and Redis
  errors with typed codes (`not_found`, `in_use`, `internal`). The
  `Cause()` goes to the service log, never to API clients. Do not leak
  SQL or Redis errors outside the store packages.
- **Store interface (`store/defs.go`):** add new operations to the
  interface, implement in `store/postgres/` and `store/redis/`.
- **Migrations:** add numbered files in `migrations/` following the
  `NNNN_name.up.sql` / `.down.sql` convention. Migrations run at
  startup; use `IF NOT EXISTS` / `IF EXISTS` for convergent DDL.

## Admission Flags

The service computes admission flags per (identity-object, resource)
pair. Identity objects are user, group(s), organization, and tenant.
The flag reflects whether a matching budget allows, is over, or denies.

The fold applies at read time in the Rust crate: across all identity
levels, the most restrictive flag wins. A missing key means no budget
applies — allowed by default.

## Budget Policies and Allocation

A `BudgetPolicy` binds a budget to subjects and resources with match
rules. Policies support an `allocation` option that controls how the
budget limit is distributed (e.g., `allocation: user` gives each user
their own balance carved from the policy's budget limit).

## API Conventions

- All management endpoints require `X-Tenant` header
- Self-scoped `/my` endpoints use forwarded identity headers
  (`X-MaaS-Username`, `X-MaaS-Group`, `X-MaaS-Organization-ID`)
- Event ingestion (`POST /api/v1/events`) takes CloudEvents; tenant
  comes from the payload's `identity.tenant`
- Error responses use `api.ErrorResponse` — do not return raw store or
  database errors

## Git Workflow

- **Main branch:** `v2`
- **Never amend commits** — add fixup commits on top
- PRs are squash-merged, so intermediate fixup commits are fine
- Commit message style: `type: description` or `type(scope): description`
  (e.g., `fix: ...`, `feat(handler): ...`, `chore: ...`)

## CI

GitHub Actions runs on PR and push to `v2`:
1. Go formatting check (`gofmt -l`)
2. Go vet
3. Go unit tests (`make test`)
4. Rust unit tests (`make test-rust`)

## Key Patterns

- **Praxis reads one flag per request.** The metering service is the
  sole writer. Keep the admission crate read-only.
- **Accounting is asynchronous.** Usage is priced after the response;
  flags update when balances change.
- **Tenant isolation:** every Redis key and PostgreSQL row is scoped to
  a tenant. Never mix tenant data.
- **Config from YAML:** the service reads `.local/config.yaml` locally.
  See `internal/config/config.go` for the shape.
- **Prometheus metrics on `/metrics`:** no tenant scope, scraped
  directly. See `internal/metrics/metrics.go`.
