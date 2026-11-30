# ClinicOps architecture

ClinicOps uses a monorepo. The Go backend is a modular monolith with one API process. [ADR-001 — ClinicOps MVP architecture](../adr/001-architecture-selection.md)

## Implemented foundation

The `clinicops/api` module lives in `apps/api`.

| Package | Current responsibility |
| --- | --- |
| `cmd/api` | Loads configuration, owns the PostgreSQL pool, and passes it to `app.NewRouter`. Creates the listener on the configured port (8080 by default), serves HTTP, and drains active requests during graceful shutdown. The shutdown test lives here. |
| `internal/app` | Owns the standard-library HTTP router and both probe handlers. The executable and tests within the API module can import `app.NewRouter` to construct the same mux. Endpoint and routing tests live here. |
| `internal/config` | Reads and validates the environment, HTTP port, and database connection settings. |
| `internal/database` | Configures and creates a pgx connection pool and verifies connectivity at startup. |

`GET /healthz` reports that the HTTP process can respond. `GET /readyz` pings the database with the request context and a two-second timeout. It returns HTTP 200 on success and 503 when the database is unavailable. [Health and readiness handlers](../../apps/api/internal/app/health.go)

The repository provides a local PostgreSQL 18 service through Docker Compose. It listens on `127.0.0.1:5432`, keeps data in the `postgres_data` volume and uses `pg_isready` for its health check. Goose migrations 1–3 define the six MVP tables. [Compose configuration](../../compose.yaml) · [Local setup](../../README.md#run-postgresql-locally) · [Database design](database-design.md)

## Accepted policies for future modules

Add business packages by domain as workflows are implemented. Within each domain, handlers own HTTP transport, services enforce business rules and authorization and set transaction boundaries, and repositories own SQL and data mapping. PostgreSQL constraints protect stored data. Infrastructure probes may call a narrow dependency directly.

Wire dependencies with constructors and use small, consumer-owned interfaces where justified. Pass transactions explicitly and keep mutable request-specific state out of application-scoped components. [ADR-002 — Go backend structure](../adr/002-backend-structure.md)

## Deferred work

- Patient and doctor management, appointment scheduling, staff authentication and sessions, and notification delivery are future application features. The schema provides a foundation for the first persisted workflows. Notifications will use a transactional outbox when delivery is implemented.
- Implement transaction-aware repositories with the first workflow that needs them. The database design describes the required atomic writes, including an appointment change and its audit event. [Database design](database-design.md#state-changes-and-transaction-boundaries)
- Add the Next.js frontend under `apps/web` with the first frontend feature. Use TypeScript and Redux Toolkit.

Record future architecture decisions and their rationale under `docs/adr` as they arise.
