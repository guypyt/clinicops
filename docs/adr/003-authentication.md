# ADR-003 — Authentication

## Status

Accepted.

## Context

The first-party browser application needs staff sign-in and a way to end a session immediately. A subsequent request must see committed changes to staff activity and role. ClinicOps already uses PostgreSQL and starts with a single API instance. [ADR-001 — ClinicOps MVP architecture](001-architecture-selection.md) · [ADR-002 — Go backend structure](002-backend-structure.md)

## Decision

Keep authentication in one Go domain. Use opaque credentials in host-only cookies and server-side sessions in PostgreSQL. Check session state and the current staff record together on each protected request. A committed revocation takes effect at the next fresh lookup. An operation already authorized may still be in flight.

**Credential protection.** Use salted Argon2id for human-selected passwords. Issue a fresh 256-bit random session credential for each successful login. Send its Base64URL representation in the cookie and store the SHA-256 digest of the underlying bytes. Bound login attempts and share one process-wide admission gate for real and dummy password verification.

**Transactions and time.** The service verifies the password before opening a transaction. It binds a new repository to a `READ COMMITTED` transaction, locks the staff row and rechecks activity and the verified password hash before issuing a session. Use the application clock after this check to set an absolute eight-hour lifetime. Release the credential to the transport only after confirmed commit.

Future Staff Management must use the same staff lock, deactivate the account and revoke its outstanding sessions atomically. Reactivation must require fresh login. This is a shared protocol for writers, beyond the guarantees of a foreign key.

**Browser boundary.** Use cookie-only authentication with `HttpOnly` and `SameSite=Lax`. Require `Secure` and the `__Host-` prefix in production, including behind TLS termination. Permit a separate non-Secure cookie only for development and test over HTTP. Require an exact configured `Origin` on login and logout to protect both operations from browser cross-site request forgery.

Plan for a single public browser origin. Serving the UI and API under that origin is a deployment choice. Checking `Origin` validates an incoming request. CORS governs browser access to cross-origin responses and requires its own policy if introduced. Configuring an origin grants no such access.

### Temporary HTTP 401 deviation

**Accepted temporarily for the first-party browser MVP.** ClinicOps returns HTTP 401 without `WWW-Authenticate`. [RFC 9110 Section 11.6.1](https://www.rfc-editor.org/rfc/rfc9110.html#section-11.6.1) and [Section 15.5.2](https://www.rfc-editor.org/rfc/rfc9110.html#section-15.5.2) require at least one applicable challenge on a 401 response. This is a known standards deviation.

The first-party client can use the existing cookie login flow. Keeping 401 distinguishes failed authentication from denial of permission to an authenticated caller. Advertising Basic, Bearer or a custom scheme would misstate what the API accepts. Clients that depend on challenge discovery may fail to interoperate.

**Owner.** The backend maintainer tracks this exception here and must disclose it in the authentication pull request. Revisit it before introducing external API clients, before adding another authentication scheme or whenever the authentication HTTP contract is reconsidered.

## Rationale

PostgreSQL places session issuance, staff state and revocation in one transactional system. The shared lock closes the gap between password verification and issuance without tying up a database connection during memory-intensive work. A fresh post-lock time avoids dating a session or revocation from the start of a transaction that waited for another writer. Absolute expiry bounds the lifetime of a captured credential even if it remains in use.

Passwords can be guessed, so verification deliberately costs memory and CPU. Independently random session secrets have enough entropy for a fast indexed digest lookup. A stored digest alone cannot be replayed as the cookie. Admission limits protect scarce hashing capacity while a dummy verification reduces differences between common rejection paths.

## Alternatives considered

| Choice | Trade-off |
| --- | --- |
| PostgreSQL sessions (selected) | A single commit can cover staff and session changes. Every protected request depends on a database read. |
| Stateless JWT sessions | Local verification can avoid a lookup. Immediate revocation and current roles would require additional state checks or accepting stale claims until expiry. |
| Redis-backed sessions | A separate store can serve high lookup volume. Coordinating revocation with PostgreSQL staff changes would add consistency and recovery work. |
| External identity provider | Managed sign-in can centralize credential policy. The MVP would need provider integration, identity mapping and a local policy for active staff and existing sessions. |
| Script-managed header credentials | Explicit attachment avoids automatic cookie submission but gives client code responsibility for protecting the credential. HttpOnly cookies limit direct script access and require CSRF protection. |
| CSRF tokens | Tokens can support flows where an exact browser origin is unavailable. They add issuance and validation state or signing rules. The current client contract can require an Origin header. |

## Consequences

Database outages interrupt authentication. Capacity planning must cover connection use, session growth and concurrent Argon2id work. Process-local quotas reset on restart and multiply across replicas. Shared peers can exhaust one quota. Operators must provide public HTTPS, synchronized clocks and an appropriate network boundary. See [Authentication architecture](../architecture/authentication.md) for the current runtime contracts and deployment checks.

## Conditions for reconsideration

Review this decision if database latency or availability limits protected traffic, deployment expands to multiple API instances, clinic identity requirements change, or the browser topology requires cross-origin access. Reassess the locking protocol before adding another writer of staff credentials or session state. The [temporary HTTP 401 deviation](#temporary-http-401-deviation) has separate review triggers.
