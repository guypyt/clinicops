# ClinicOps architecture

ClinicOps uses a monorepo. The Go backend is a modular monolith with one API process. As domain features appear, keep their implementation in packages within the API module.

## Current implementation

The `clinicops/api` module lives in `apps/api`. Its entry point in `cmd/api` creates a standard-library HTTP router and listens on port 8080. The router dispatches `GET /healthz` to a handler that returns a static JSON status. This endpoint checks that the HTTP process can respond. Its handler and routing tests live alongside the command.

## Planned components

- Add the Next.js frontend under `apps/web` with the first frontend feature. Use TypeScript and Redux Toolkit.
- Use PostgreSQL for persistence. Introduce database configuration and migrations with the first schema change.
- Record future architecture decisions and their rationale under `docs/adr` as they arise.
