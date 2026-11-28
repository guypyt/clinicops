# ClinicOps architecture

ClinicOps uses a monorepo. The Go backend is a modular monolith with one API process. As domain features appear, keep their implementation in packages within the API module.

## Current implementation

The `clinicops/api` module lives in `apps/api`. Its entry point in `cmd/api` creates a standard-library HTTP router and listens on port 8080. The router dispatches `GET /healthz` to a handler that returns a static JSON status. This endpoint checks that the HTTP process can respond. Its handler and routing tests live alongside the command.

The repository provides a local PostgreSQL 18 service through Docker Compose. It listens on `127.0.0.1:5432`, keeps data in the `postgres_data` volume and uses `pg_isready` for its health check. Setup and connection commands are in the README. [Compose configuration](../../compose.yaml) · [Local setup](../../README.md#run-postgresql-locally)

## Planned components

- Add the Next.js frontend under `apps/web` with the first frontend feature. Use TypeScript and Redux Toolkit.
- Introduce schema migrations and connect the Go API to PostgreSQL when implementing the first persisted workflow. [Database design](database-design.md)
- Record future architecture decisions and their rationale under `docs/adr` as they arise.
