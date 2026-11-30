# ADR-002 — Go backend structure

## Status

Accepted.

## Context

ClinicOps runs one Go API process. Its two HTTP endpoints check process health and database readiness. Upcoming database integration tests need to exercise the production routes with a test-owned connection pool. Future business operations, such as recording an appointment and its audit event together, will also need clear ownership of business rules and transactions. [ADR-001](001-architecture-selection.md) · [Database design](../architecture/database-design.md)

## Decision

Retain the modular monolith established by ADR-001. Organize business code by domain under `apps/api/internal` as features arrive. Domains share configuration and database infrastructure through `internal/config` and `internal/database`.

**HTTP application and process lifecycle.** The approved minimal extraction puts routing and the health and readiness handlers in `internal/app`. Its importable HTTP entry point, `app.NewRouter`, takes a dependency that implements `Ping(context.Context) error` and returns a `*http.ServeMux`. The app package owns that small interface. In production, `cmd/api` loads configuration, obtains the connection pool from `internal/database`, passes it to the router, and owns its lifetime. The command also creates the listener, serves HTTP, handles process signals, and coordinates graceful shutdown.

**Layering.** Apply strict layering to business operations. Keep the following responsibilities within the domain that owns the use case. They can live in the same Go package.

| Responsibility | Owner |
| --- | --- |
| HTTP transport | The handler owns request and response DTOs, decodes requests, calls the service, and maps outcomes and errors to HTTP responses. |
| Business operation | The service coordinates the use case, enforces business rules and authorization, and owns transaction boundaries. |
| Persistence | The repository binds parameters, executes SQL, maps rows to domain data, and translates database errors into errors the service can act on. |
| Stored data integrity | PostgreSQL enforces schema constraints, including foreign keys, uniqueness, and scheduling exclusions across concurrent writes. |

Infrastructure endpoints use relaxed layering. The health handler can return its static response directly. The readiness handler can call the pinger directly because reachability requires a single infrastructure check.

**Dependencies and concurrency.** Wire dependencies manually through constructors. Define a small interface in the consuming package when a caller needs a specific capability. Create packages and abstractions only for concrete use cases. Avoid empty packages, generic repositories, and dependency injection frameworks. Application-scoped components must support concurrent requests. Keep mutable request-specific state local to each request.

**Transactions.** When a business workflow requires atomic writes, the service starts the transaction, propagates it explicitly to every participating repository operation, and owns commit and rollback. A repository can accept a minimal `DBTX` interface containing the query or execution methods it uses, or the service can construct a transaction-scoped repository bound to that transaction. Keep the request context available for cancellation and deadlines. Never mutate a shared repository's dependency to attach a request's transaction. Implement the repository pattern that fits the first transactional workflow when it arrives.

## Rationale

The executable and integration tests can construct the same router while each owns its pool and server lifetime. A readiness probe needs only a ping. A future appointment command needs a service to authorize the change and ensure that the appointment and its audit event commit or roll back together. Those two paths justify different layering within a single process.

## Alternatives considered

| Choice | Trade-off |
| --- | --- |
| Package by layer or by domain | Top-level handler, service, and repository packages make each technical role easy to find. A change to one workflow then spans all three packages. Domain packages keep related changes together while allowing configuration and pool setup to be shared. |
| Strict or relaxed layering | Strict layering gives business operations a consistent place to enforce authorization and atomicity. Applying it to a ping adds pass-through calls. Relaxed layering keeps probes small, but allowing business handlers to bypass services could also bypass use-case checks. |
| Keep everything in `main`, extract the router, or extract the whole application | Keeping everything in the command is simple, but another test package cannot import it. Extracting just the router and handlers exposes the production routes to tests. A full extraction could share startup and shutdown too, at the cost of moving pool and listener ownership for a single executable. |
| Manual injection or a DI framework | Constructor calls show exactly which pool or pinger each caller supplies. A framework can automate a larger dependency graph, but adds a dependency and wiring conventions for a graph that currently fits in `run`. |
| Explicit transactions or transactions stored in context | Explicit parameters or transaction-scoped instances make participation visible at the call site. Context lookup shortens signatures but can hide a missing transaction and allow a write through the pool to commit independently. |

## Consequences

Integration tests within the API module can exercise the production mux with either a real pool or a test pinger. Business services and repositories remain deferred. When a transactional workflow is implemented, its tests must be able to observe that a failed participating write rolls back the whole operation.

## Conditions for reconsideration

Revisit the extraction with the human architect if another executable needs the same process lifecycle. Revisit repository wiring if a concrete transactional workflow cannot express its atomicity requirements with explicit transaction passing or transaction-scoped instances.
