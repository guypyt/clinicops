# Authentication architecture

## Scope and implementation status

The Go API authenticates existing staff, issues and revokes PostgreSQL sessions and returns the current identity on `GET /auth/me`. [ADR-003](../adr/003-authentication.md) records the decisions and alternatives. The [database design](database-design.md) owns schema constraints and privileges.

Staff provisioning, account management, role-based authorization (RBAC) and the browser UI are deferred. The [deactivation protocol](#future-staff-management-contract) is approved and exercised by test fixtures. Deployment still requires [operational checks](#known-limitations-and-deployment-prerequisites).

## Components and ownership

Arrows show construction or calls. The handler and middleware share one service. The repository uses the executor supplied at construction.

```mermaid
flowchart TD
    Main["cmd/api"] --> Config["internal/config"]
    Main --> Router["internal/app router"]
    Main --> Service["auth.Service"]
    Main --> Pool["internal/database pool"]
    Router --> Handler["Login and Logout handlers"]
    Router --> Middleware["RequireAuth"]
    Router --> Probes["Public probes"]
    Probes -->|Readiness ping| Pool
    Middleware -->|ValidateSession| Service
    Middleware -->|Principal in request context| Me["Me handler"]
    Handler -->|Login and Logout| Service
    Handler -->|Login only| IP["IP limiter"]
    Service --> Accounts["Account and global limiter"]
    Service --> Gate["Hash Gate"]
    Gate -->|Admitted callback| Password["Password verification"]
    Service --> Token["Session tokens"]
    Service -->|Begin transaction| Pool
    Service --> Repo["Repository"]
    Repo -->|Independent statements| Pool
    Repo -->|Login lock and insert| Tx["pgx transaction"]
    Tx --> PG
    Pool --> PG[("PostgreSQL")]
```

[Startup](../../apps/api/cmd/api/main.go) loads [configuration](../../apps/api/internal/config/config.go), checks the trusted origin and capacity, and constructs one Hash Gate and both limiters. The [pool](../../apps/api/internal/database/postgres.go) has up to five connections and a five-second startup ping. The command owns pool cleanup immediately after successful creation. It builds the service and passes the pool, service, cookie policy, origin and IP limiter to [`app.NewRouter`](../../apps/api/internal/app/router.go) before listening.

The [auth domain](../../apps/api/internal/auth) owns HTTP decoding and responses, session middleware, business rules and SQL. The service constructs one pool-scoped repository for independent statements. For login writes it creates a separate `NewRepository(tx)`. The repository uses parameterized SQL through `DBTX` (`QueryRow` and `Exec`). The service alone starts and completes the transaction.

The HTTP listener binds all interfaces. On interrupt or SIGTERM the command allows up to ten seconds for HTTP shutdown, falls back to closing the server on shutdown error and closes the pool on return.

## Password security

[`HashPassword` and `VerifyPassword`](../../apps/api/internal/auth/password.go) accept 1–1,024 bytes. They preserve the exact bytes, including whitespace and Unicode. Each hash uses a fresh 16-byte `crypto/rand` salt and Argon2id version 19 with 65,536 KiB of memory, three iterations, parallelism four and a 32-byte result.

The stored PHC form is `$argon2id$v=19$m=65536,t=3,p=4$<salt>$<hash>`. Both fields use unpadded standard Base64. The parser rejects input over 256 bytes, requires the literal profile in that order and checks strict encoding and exact encoded and decoded lengths before deriving a hash. Work factors and output size are fixed in code. Only the derived bytes are compared in constant time. A mismatch returns `false, nil`.

For an admitted login, an active account uses its stored hash. Unknown and inactive accounts use a fixed synthetic hash of the same profile. Only `ErrInvalidPasswordHash` identifies a pre-computation parse failure and permits a dummy check in the same gate slot. The service records a fixed diagnostic for that failure. A dummy match always fails login. Unexpected verifier errors, including dummy verification errors, fail closed as internal errors. These measures do not guarantee uniform login timing.

## Session credentials

[`GenerateSessionToken`](../../apps/api/internal/auth/token.go) reads 32 fresh bytes from `crypto/rand`. The opaque cookie value is 43 bytes of unpadded Base64URL. `HashSessionToken` checks the encoded length before decoding, requires the URL-safe alphabet, zero unused bits and exactly 32 decoded bytes. The paired length checks exclude line breaks even though Go's decoder skips CR and LF.

Both paths compute SHA-256 over the original random bytes. PostgreSQL stores only the 32-byte binary digest in `sessions.token_hash` (`BYTEA`). A canonical value can be hashed even if it was never issued. Only a database lookup establishes session validity. Treat the cookie as a secret. Keep credentials, password hashes, tokens and digests out of logs, URLs and response bodies. The service result excludes the token from JSON and handlers serialize explicit response types.

## Login lifecycle

The diagram follows a successful request through [the handler](../../apps/api/internal/auth/handler.go), [service](../../apps/api/internal/auth/service.go) and [repository](../../apps/api/internal/auth/repository.go). Database arrows include repository calls for SQL and direct service calls for transaction control.

```mermaid
sequenceDiagram
    participant B as Browser
    participant H as Login handler
    participant S as Auth service
    participant D as PostgreSQL
    B->>H: POST /auth/login
    H->>H: Check method and Origin, admit peer IP
    H->>H: Check media type, bound body, decode JSON
    H->>S: Login with request context
    S->>S: Validate credentials, normalize email, apply quotas
    S->>D: FindCredentials through pool
    D-->>S: ID, password hash and active flag
    S->>S: Acquire gate, verify password, release slot
    S->>S: Generate fresh token and digest
    S->>D: BEGIN READ COMMITTED
    S->>D: Lock staff by ID FOR UPDATE
    D-->>S: Current credentials, role and activity
    S->>S: Recheck active staff and unchanged hash
    S->>S: Sample application clock and add eight hours
    S->>D: Insert session with digest and timestamps
    D-->>S: Stored expiry
    S->>D: COMMIT
    D-->>S: Commit confirmed
    S-->>H: Principal, token and stored expiry
    H->>H: Validate result and set cookie
    H-->>B: 200 with ID and role
```

Before lookup the service rejects an email longer than 1,024 bytes, invalid UTF-8 or NUL in the email, and passwords outside the byte limits. It applies `strings.TrimSpace` then `strings.ToLower` to email and requires 1–254 resulting bytes. The password stays as decoded. Invalid input at this stage, wrong passwords, unknown or inactive accounts and rejected corrupt hashes share one credential rejection response.

The initial scan releases its connection before hashing. The gate is released before token generation. No transaction spans password verification. The locked row must still exist and be active with exactly the verified hash. Any failed recheck rejects login. The locked role supplies the response. The application clock defaults to `time.Now`, converted to UTC and truncated to microseconds for session operations. The stored expiry is exactly eight hours after the post-lock creation time. Each login creates a fresh session even when a cookie is supplied. It leaves earlier sessions intact.

**Failure boundary.** After begin, the service defers rollback with an independent five-second cleanup context. A closed transaction is expected after completion. Other cleanup failures produce a fixed diagnostic. Only SQLSTATE `23505` on `sessions_token_hash_unique` during insertion maps to a token collision. There is no retry. A confirmed rollback or an uncertain commit returns no credential. An uncertain commit may still have persisted a session. Cancellation, an invalid internal result or a failed response write after commit can leave an issued session without a usable client response. The handler never retries a committed response.

## Session validation and GET /auth/me

`GET /auth/me` requires no Origin header. The router checks the method before [`RequireAuth`](../../apps/api/internal/auth/middleware.go). Only the configured cookie can authenticate. Query parameters, authorization headers, request bodies, alternate cookie names and client identity headers cannot supply a Principal.

```mermaid
sequenceDiagram
    participant B as Browser
    participant M as RequireAuth
    participant S as Auth service
    participant D as PostgreSQL
    participant H as Me handler
    B->>M: GET /auth/me
    M->>M: Extract configured cookie across all headers
    alt Missing or duplicate
        M-->>B: 401 invalid session
    else Single credential
        M->>S: ValidateSession
        S->>S: Check canonical token and hash raw bytes
        alt Malformed
            S-->>M: Invalid session without lookup
            M-->>B: 401 invalid session
        else Canonical
            S->>D: FindValidSession by digest at fresh application time
            D->>D: Join active staff, require unrevoked and unexpired session
            alt No match
                D-->>S: No row
                S-->>M: Invalid session
                M-->>B: 401 invalid session
            else Match
                D-->>S: Staff ID and current role
                S-->>M: Principal
                M->>H: Call once with validated Principal in context
                H-->>B: 200 with ID and role
            end
        end
    end
```

The single query requires `revoked_at IS NULL`, `expires_at > $2` (the supplied instant) and `staff.is_active = TRUE`. Equality at expiry fails. Each new validation sees the role visible to that query. A database error follows the failure mapping below. Validation never rotates a token, extends expiry or changes a cookie.

The middleware requires a positive staff ID and a role of `admin` or `staff`. It checks cancellation again after validation and stores only the [Principal value](../../apps/api/internal/auth/principal.go) under a private typed key in a derived request context. Existing values, deadline and cancellation are preserved. `Me` reads `PrincipalFromContext` without another lookup. Invalid internal identity or missing handler context returns 500. The identity is a snapshot at validation time. Authorization may change during the request.

## Logout and revocation

Logout runs outside `RequireAuth`. The [cookie helper](../../apps/api/internal/auth/cookie.go) counts recognizable occurrences of the configured name across all Cookie headers before trusting values, including malformed duplicates. Ambiguity returns 400 on logout and 401 on protected requests. Neither path changes cookies or invokes the service for a duplicate.

Missing or single malformed credentials require no database access. For a canonical token the service samples a fresh timestamp and issues one update by digest where `revoked_at IS NULL`, including expired sessions. Unknown and previously revoked tokens affect zero rows successfully. Repetition preserves the original revocation time. Only a successful operation or no-op sends a deletion cookie and 204. Database failure or uncertainty leaves the browser cookie untouched.

## HTTP API contract

| Route | Session and Origin | Request | Success and cookie effect | Other statuses |
| --- | --- | --- | --- | --- |
| `GET /healthz` | Public, no Origin check | No body required | 200 `{"status":"ok"}`, no cookie | 405 |
| `GET /readyz` | Public, no Origin check | No body required | 200 `{"status":"ready"}`, no cookie | 503 `{"status":"unavailable"}`, 405 |
| `POST /auth/login` | Public, exact Origin | JSON credentials | 200 `{"id":42,"role":"staff"}`, one session cookie | 400, 401, 403, 405, 413, 415, 429, 500, 503 |
| `POST /auth/logout` | Optional cookie, exact Origin | Body ignored | 204 empty, delete cookie | 400, 403, 405, 500, 503 |
| `GET /auth/me` | Valid cookie, no Origin check | No body required | 200 `{"id":42,"role":"staff"}`, no cookie | 401, 405, 500, 503 |

The [probes](../../apps/api/internal/app/health.go) also accept HEAD through Go's GET patterns. Readiness pings PostgreSQL with a two-second timeout. The probes return JSON, set no explicit cache policy and leave method errors to `ServeMux`. Unknown paths normally return 404.

All three auth routes set `Cache-Control: no-store`, including early errors. Method errors return 405 with `Allow: POST` for login/logout and `Allow: GET` for `/auth/me`. HEAD on `/auth/me` fails before validation. HEAD responses carry no body on the wire. Auth bodies use `application/json`. The 204 response has no body.

[Login decoding](../../apps/api/internal/auth/login_json.go) requires one `Content-Type: application/json` with only an optional UTF-8 charset and no `Content-Encoding`. The handler uses `http.MaxBytesReader` to enforce the 8,192-byte body limit even without a known length. It rejects oversized input before JSON parsing. Supply exactly one object with case-sensitive `email` and `password` string fields. Missing, null, unknown or duplicate fields, invalid Unicode and trailing values fail. Empty strings reach service validation.

Auth errors use a fixed JSON object such as `{"error":"invalid session"}`. No error sets or clears a cookie.

| Status | Meaning |
| --- | --- |
| 400 | `invalid request` for a bad peer address, unreadable body, invalid JSON structure or duplicate logout cookies |
| 401 | `invalid credentials` for login or `invalid session` for protected access |
| 403, 405 | `forbidden` for rejected Origin, `method not allowed` for the wrong method |
| 413, 415 | `request entity too large` or `unsupported media type` |
| 429 | `too many requests` for a denied login quota |
| 500 | `internal server error` for unexpected failures, including persistence errors, collisions and invalid internal results |
| 503 | `service unavailable` for a full Hash Gate, recognized storage unavailability or context failure while writable |

The [error classifier](../../apps/api/internal/auth/errors.go) recognizes specific connection, shutdown and capacity failures. Unrecognized database errors remain persistence failures. A canceled request stops processing at cancellation checks without forcing a response. A deadline at those checks gets 503. The first-party MVP temporarily omits `WWW-Authenticate` on 401, an [accepted RFC 9110 deviation](../adr/003-authentication.md#temporary-http-401-deviation).

## Cookie and Origin policy

| `APP_ENV` | `AUTH_TRUSTED_ORIGIN` | Cookie name | Secure | `AUTH_HASH_CONCURRENCY` |
| --- | --- | --- | --- | --- |
| `development` (default), `test` | HTTP, default `http://localhost:3000` | `clinicops_session` | No | 1–4, default 4 |
| `production` | Explicit HTTPS required | `__Host-clinicops_session` | Yes | 1–2, default 2 |

Explicitly empty authentication variables fail startup. Capacity must be one ASCII digit in range. Both profiles set `HttpOnly`, `SameSite=Lax` and `Path=/` and omit Domain (host-only). Issuance uses the stored UTC expiry at HTTP second precision and omits Max-Age. Deletion uses the same scope, empty value, `Max-Age=0` and expiry one second after the Unix epoch. Headers and connection TLS state cannot select or downgrade the profile.

The [Origin validator](../../apps/api/internal/auth/csrf.go) accepts a canonical scheme and host with an optional non-default decimal port. Use lower-case ASCII DNS labels or a canonical IP literal. Omit credentials, paths, trailing slash, query, fragment and wildcards. Both POST routes require exactly one matching Origin value. Host, forwarding headers and Referer provide no fallback. This browser CSRF control cannot establish a non-browser client's identity.

## Rate limits and resource management

| Control | Process-wide policy | Admission point |
| --- | --- | --- |
| [IP limiter](../../apps/api/internal/auth/ip_limit.go) | 20 attempts per peer per 60 seconds, up to 1,024 peers | After method and Origin, before media type and body checks |
| [Login limiter](../../apps/api/internal/auth/rate_limit.go) | 5 attempts per normalized email and 30 total per 60 seconds, up to 1,024 emails | After service input checks, before lookup. Both counters advance together. |
| [Hash Gate](../../apps/api/internal/auth/hash_gate.go) | 1–4 slots subject to the environment limits above | After lookup, immediately before real or dummy verification |

The two limiters use fixed windows starting with the first admission. Elapsed time retains monotonic readings where available. Windows reset at or after 60 seconds. Each tracker removes expired entries lazily and rejects new keys at capacity without evicting active entries. Admitted attempts count regardless of later failure or success. Malformed bodies consume IP quota. Logout and validation bypass login quotas.

The gate rejects immediately when full. It checks cancellation before admission and again before work. Synchronous Argon2id cannot be interrupted. Deferred release keeps the slot occupied through completion. Login checks cancellation after successful verification and again after token generation before starting the transaction.

## Future Staff Management contract

**Approved future policy.** In one `READ COMMITTED` transaction, lock the same staff row as login, set `is_active = false`, then call `RevokeStaffSessions` in a separate statement with a fresh post-lock timestamp and commit together. Revoke every unrevoked session for that staff member, including expired ones. Preserve earlier revocation timestamps and other accounts. Roll back both changes on failure. Reactivation must leave the old sessions revoked and require fresh login.

A login that locks first can commit a session that the waiting revocation then sees. A login that waits for deactivation sees the inactive row and fails. The repository provides the lock and bulk update. [Service concurrency tests](../../apps/api/tests/integration/auth_service_test.go) and [security fixtures](../../apps/api/tests/integration/auth_security_test.go) exercise both orderings, rollback and reactivation with test-only staff changes. Toggling activity alone can restore an unexpired, unrevoked session. The API has no production deactivation command yet.

## Known limitations and deployment prerequisites

- **Browser and edge verification required.** Provide public HTTPS and protect the internal HTTP listener. Plan same-origin browser access. The API provides no credentialed CORS policy. Different ports are different origins. Go tests inspect headers and client behavior. Verify cookie prefix rules, SameSite, Origin generation and browser access in the deployed topology.
- **Process-local controls.** The IP key comes only from `RemoteAddr`, with port and zone removed and IPv4-mapped addresses unmapped. NAT and proxies share quotas. Arrange trusted address handling or edge limits before proxy deployment. Quotas reset on restart, multiply with replicas and allow boundary bursts. Exhaustion can deny legitimate logins.
- **Capacity validation required.** Measure the full API under deployment load. Two production slots limit simultaneous computations without guaranteeing a process memory ceiling.
- **Clock and timeouts.** Synchronize application clocks. Skew affects expiry and a rollback before creation can make PostgreSQL reject revocation. The server sets a five-second header read timeout. Request body size limits provide no time bound. Review body, overall request, write and idle timeouts before exposure.
- **Accepted exception.** The backend maintainer must disclose the temporary 401 deviation in the PR.
- **Deferred authorization.** Future RBAC must enforce permissions separately from authentication.

## Testing references

The [testing strategy](testing-strategy.md#authentication-evidence) covers independent cryptographic vectors, fuzzing, HTTP contracts, concurrent identities, PostgreSQL transactions, real API lifecycle and outage recovery. Race and statement coverage in the test process exclude the separately built API child.
