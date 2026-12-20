# ClinicOps architecture

ClinicOps uses a monorepo. The Go backend is a modular monolith with one API process. The [business domain](../domain/business-domain.md) defines the clinic workflows, terminology and MVP scope. [ADR-001 — ClinicOps MVP architecture](../adr/001-architecture-selection.md)

## Implemented foundation

The `clinicops/api` module lives in `apps/api`.

| Package | Current responsibility |
| --- | --- |
| `cmd/api` | Loads configuration, owns the PostgreSQL pool, constructs the shared Hash Gate, rate limiters and authentication service, and supplies dependencies to `app.NewRouter`. Owns the HTTP listener (port 8080 by default) and graceful shutdown. |
| `internal/app` | Builds the standard-library mux, registers auth handlers and middleware with the same service and cookie policy, and handles both public probes. |
| `internal/auth` | Owns login, logout, protected identity lookup, credential handling, admission controls and transaction-aware repositories. |
| `internal/config` | Validates environment, HTTP port, database URL presence, trusted origin and hash concurrency. Selects the cookie profile from the environment. |
| `internal/database` | Configures and creates a pgx connection pool and verifies connectivity at startup. |

`GET /healthz` reports that the HTTP process can respond. `GET /readyz` pings the database with the request context and a two-second timeout. It returns HTTP 200 on success and 503 when the database is unavailable. [Health and readiness handlers](../../apps/api/internal/app/health.go)

`POST /auth/login` and `POST /auth/logout` require the configured Origin. Logout accepts missing or expired credentials. `GET /auth/me` requires session validation and reads the resulting request-scoped Principal. The service uses a shared repository for independent statements and a transaction-scoped repository for the staff lock and session insert. [Authentication architecture](authentication.md) · [ADR-003 — Authentication](../adr/003-authentication.md)

The repository provides a local PostgreSQL 18 service through Docker Compose. It listens on `127.0.0.1:5432`, keeps data in the `postgres_data` volume and uses `pg_isready` for its health check. Goose migrations 1–3 define the six MVP tables. [Compose configuration](../../compose.yaml) · [Local setup](../../README.md#run-postgresql-locally) · [Database design](database-design.md)

## Domain boundaries

Add business packages by domain as workflows are implemented. Within each domain, handlers own HTTP transport, services enforce business rules and authorization and set transaction boundaries, and repositories own SQL and data mapping. PostgreSQL constraints protect stored data. Infrastructure probes may call a narrow dependency directly.

Wire dependencies with constructors and use small, consumer-owned interfaces where justified. Pass transactions explicitly and keep mutable request-specific state out of application-scoped components. [ADR-002 — Go backend structure](../adr/002-backend-structure.md)

## Deferred work

- Staff Management, RBAC, patient and doctor management, the minimal Service Catalog, appointment scheduling and CRM Lite remain future work. Notification delivery will use a transactional outbox when implemented.
- Future workflows must keep related writes atomic. See [staff deactivation and session revocation](authentication.md#future-staff-management-contract) and [appointment changes and audit events](database-design.md#state-changes-and-transaction-boundaries).
- Add the Next.js frontend under `apps/web` with the first frontend feature. Use TypeScript and Redux Toolkit.

Record future architecture decisions and their rationale under `docs/adr` as they arise.
