# ADR-001 — ClinicOps MVP architecture

## Status

Accepted.

## Context

One developer has a six-week MVP target for appointment scheduling, CRM, and back-office workflows at one clinic branch with five staff members. Development is human-led and agent-assisted. The developer owns architecture decisions and core business logic.

The repository currently contains a Go HTTP API with `GET /healthz` and handler and router tests. The frontend, business workflows, persistence, sessions, notifications, and deployment are planned. See the [architecture overview](../architecture/overview.md).

## Decision

- Keep the frontend and backend in one repository. Organize the Go backend as a modular monolith with domain packages in one API process.
- Build the frontend with Next.js App Router and TypeScript. Use Redux Toolkit for application state and RTK Query for REST API requests and caching.
- Use PostgreSQL as the primary database. Keep session state on the server and send the session identifier in a cookie with the `Secure` and `HttpOnly` attributes.
- Use polling for updates initially. When notifications are implemented, write the pending notification to an outbox in the same database transaction as the business change, then process it after commit.
- Start with a simple single-instance deployment.

## Rationale

One developer can change a staff workflow across the UI, API, and database in one review. Domain packages keep business rules identifiable while allowing related changes to share a transaction. Server-side sessions support revocation, and the outbox preserves notification work if delivery fails after a business change commits.

## Alternatives considered

| Choice | Trade-off |
| --- | --- |
| Modular monolith or microservices | Domain packages keep calls local. Microservices allow independent releases and scaling but add network failure modes and cross-service coordination. |
| Monorepo or multiple repositories | A monorepo keeps related API and UI edits together. Separate repositories give teams independent ownership but require coordination for contract changes. |
| PostgreSQL or multiple databases | PostgreSQL supports relational queries and transactions across workflow data. A specialized store may suit a particular workload but adds synchronization, backup, and recovery work. |
| Polling or SSE/WebSockets | Polling uses ordinary HTTP requests, with some delay and repeated reads. Push can deliver fresher updates but requires managing persistent connections and reconnects. |
| Single instance or distributed infrastructure | One instance simplifies deployment and diagnosis. Kubernetes can orchestrate replicas and failover but adds infrastructure for the developer to operate. |

## Consequences

Backend domains are released together. A single-instance outage interrupts service. Polling can leave staff viewing stale data between requests. The outbox allows retries, so notification processing must account for possible duplicate delivery.

## Conditions for reconsideration

Revisit these choices with the human owner if independent ownership or releases become necessary, downtime disrupts clinic operations, or observed queries reveal a need for specialized storage. Reconsider polling if staff workflows need fresher updates or repeated reads create measurable load.
