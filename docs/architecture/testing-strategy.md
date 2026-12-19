# Backend testing strategy

ClinicOps tests each failure at the smallest boundary that can show its effect. A canceled readiness request needs a handler and a controllable pinger. A password mismatch can be checked locally. A rejected database login needs PostgreSQL. Recovery after an outage needs a real server, its existing pool and the same database coming back online. [Backend structure decision](../adr/002-backend-structure.md)

## Running the tests

Run these commands from `apps/api` with Go 1.27.4 or later. Ordinary tests use local loopback for the shutdown test and run without Docker, Goose, or PostgreSQL.

```sh
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...
```

Integration tests use the `integration` build tag and run sequentially. Use a trusted, isolated Unix-like host with the Docker CLI, a running Docker-compatible runtime reachable from the host via loopback, the local `postgres:18` image, and Goose v3.30.2 on `PATH`. The signal tests use POSIX process semantics. The production HTTP listener binds all interfaces even though the client connects to loopback. Keep other traffic off the child API during these runs.

```sh
go vet -tags=integration ./...
go test -tags=integration -count=1 ./...
go test -tags=integration -race -count=1 ./...
```

Use an exact test name to investigate one boundary. Each tagged invocation provisions and cleans up its own suite database, including focused runs.

```sh
go test -count=1 -run '^TestNewPoolInputValidation$' ./internal/database
go test -tags=integration -count=1 -v -run '^TestAPIPortConflict$' ./tests/integration
go test -tags=integration -count=1 -v -run '^TestProductionAPIDatabaseRecovery$' ./tests/integration
go test -race -count=10 -run '^TestMiddlewareConcurrentIdentities$' ./internal/auth
go test -run '^$' -fuzz '^FuzzHashSessionToken$' -fuzztime=10s -parallel=2 ./internal/auth
go test -tags=integration -count=1 -v -run '^TestAuth' ./tests/integration
go test -tags=integration -count=5 -v \
  -run '^TestAuth(RepositoryStaffLockProtocol|ServiceConcurrency)$' ./tests/integration
```

For combined statement coverage, collect unit and tagged integration execution in one profile per target. Use the total from `go tool cover` for that target. Keep measurements, benchmark results and run-specific diagnostics in the pull request.

```sh
(
  set -e
  profile=$(mktemp)
  trap 'rm -f "$profile"' EXIT
  for target in ./internal/auth ./internal/database; do
    go test -tags=integration -count=1 -coverpkg="$target" \
      -coverprofile="$profile" "$target" ./tests/integration
    go tool cover -func="$profile"
  done
)
```

## Boundaries and inventory

Use Go's standard library first. Handler unit tests call the transport directly and router tests exercise the production mux with `httptest.NewRecorder`. Open a network listener for wire behavior, connection ownership, request draining or cross-process checks. The suite invokes the Docker CLI through `os/exec` to control its own container by exact ID. Compose owns the development database.

| Ordinary Go tests | Evidence |
| --- | --- |
| `TestLoad`, `TestAuthConfig` | Configuration defaults, port limits, environment, required database URL, cookie policy, trusted origin and environment-specific hash capacity. |
| `TestNewPoolInputValidation` | A nil context and malformed URL return a nil pool and a sanitized validation error before a database connection is needed. |
| `TestHealthEndpoint`, `TestReadinessEndpoint`, `TestReadinessEndpointWithoutDatabase` | JSON liveness, successful and failed pings, propagation of cancellation, presence of a ping deadline, and 503 for a missing database. |
| `TestHealthRouter` | Unsupported POST requests return 405 and an unknown route returns 404. |
| `TestShutdownDrainsActiveReadinessRequest` | A request held inside a test pinger completes after shutdown starts and before the HTTP server returns. |

| Tagged integration tests | Evidence |
| --- | --- |
| `TestPoolConnection`, `TestPoolConfiguration` | The production pool executes `SELECT 1` as `clinicops_app` in the suite database. Its configuration specifies 5 maximum connections, 0 minimum, a one-hour lifetime, and a 15-minute idle timeout. |
| `TestPoolAuthenticationFailure`, `TestPoolUnavailableEndpoint` | A known-good login succeeds, an incorrect password fails, and a test-owned TCP endpoint that closes during startup also fails. Failure returns a nil pool and a credential-safe error. |
| `TestPoolCanceledContext`, `TestPoolExhaustion`, `TestPoolClose` | Canceled acquisition returns a cancellation error. Holding five connections makes a sixth acquisition time out. Releasing a slot permits acquisition, and closing the pool prevents it. Cleanup releases borrowed connections before closing their pool. |
| `TestProbeRoutes` | With an open pool, health and readiness both return 200. Closing that test's pool keeps health at 200 and makes readiness return 503 while PostgreSQL continues running. The four probes check content type and decoded status. POST readiness and unknown-route cases check 405 and 404. |
| `TestProductionAPIDatabaseRecovery` | A single production child serves real HTTP through a database stop and restart, then exits successfully on SIGTERM. |
| `TestInterruptedDatabaseRecovery`, `TestFailedRestorationBlocksDatabaseUse` | Registered cleanup restores the database after a canceled restart. A restoration refusal on a copy of suite state blocks runtime credentials and a further outage operation. |
| `TestSIGTERMFallback` | A test child signals that it ignores SIGTERM. The grace period expires, forced termination is reported, and the single wait observes SIGKILL. |
| `TestStopRejectsOwnershipMismatch`, `TestCleanupFailureExitCode` | A resolvable partial ID and a wrong label each prevent a stop. A refused removal changes a successful exit code to failure through the same deferred function used by the suite. |
| `TestAPIPortConflict` | An occupied API port must cause a bind failure or rejection of the decoy's valid HTTP 200 before outage injection. |

The separate migration runner checks schema, constraints, effective privileges and migration rollback/reapplication in a disposable database. Browser workflow tests remain deferred. [Migration checks](../../README.md#verify-migrations-in-isolation)

## Authentication evidence

Use synthetic accounts and compare HTTP outcomes with committed rows when both matter. The [authentication architecture](authentication.md) defines the runtime contract.

| Ordinary tests | What the assertions distinguish |
| --- | --- |
| [Password](../../apps/api/internal/auth/password_test.go) and [token](../../apps/api/internal/auth/token_test.go) | Independent Node.js/OpenSSL Argon2id and Python Base64URL/SHA-256 vectors, fresh salts and tokens, byte boundaries, malformed PHC and canonical encoding. `FuzzHashSessionToken` checks strict round trips and digest correctness or a safe error and zero digest. |
| [Service](../../apps/api/internal/auth/service_test.go) and [repository errors](../../apps/api/internal/auth/repository_test.go) | Generic rejection, dummy checks, transaction ordering, stale credentials, cancellation, ambiguous commits, cleanup and safe error classification. Controlled failures exercise paths difficult to reproduce over a network. |
| [Hash Gate](../../apps/api/internal/auth/hash_gate_test.go), [login quotas](../../apps/api/internal/auth/rate_limit_test.go) and [IP quotas](../../apps/api/internal/auth/ip_limit_test.go) | Concurrent admission, slot retention during canceled work, exact reset boundaries, tracker capacity and independent keys. |
| [Handlers](../../apps/api/internal/auth/handler_test.go), [cookies](../../apps/api/internal/auth/cookie_test.go), [Origin](../../apps/api/internal/auth/csrf_test.go) and [router](../../apps/api/internal/app/router_test.go) | Strict bounded JSON, safe errors, no-store, cookie scope and ambiguity, exact Origin and method checks before downstream calls. |
| [Middleware](../../apps/api/internal/auth/middleware_test.go) and [Principal](../../apps/api/internal/auth/principal_test.go) | Failed validation stops dispatch. `TestMiddlewareConcurrentIdentities` synchronizes distinct staff IDs with mixed `admin` and `staff` roles and compares the full Principal to each request's independent context marker despite conflicting identity headers. |

| Tagged tests | Evidence and boundary |
| --- | --- |
| [Repository](../../apps/api/tests/integration/auth_repository_test.go) | Real SQL, binary digests, error mapping, visibility across commit and rollback, idempotent revocation and validation one microsecond before, at and after expiry. |
| [Service](../../apps/api/tests/integration/auth_service_test.go) | Real hashing, exact lifetime, generic rejection with no session, a forced unique collision and a server rollback at commit. Concurrent login rechecks activity and password changes and samples time after the lock. |
| [HTTP handlers](../../apps/api/tests/integration/auth_handler_test.go) | HTTP and TLS test servers with cookie jars exercise the real service, persisted expiry, repeated logout, generic credential errors and unavailable storage. A failed logout retains the cookie. |
| [API executable](../../apps/api/tests/integration/auth_application_test.go) | `TestAuthApplicationLifecycle` checks login, digest storage, current role, inactivity, unchanged expiry, replay rejection and selected secrets absent from captured diagnostics. `TestAuthApplicationInvalidStartup` checks invalid production settings before database initialization. `TestAuthApplicationRecovery` checks production cookie attributes and the same session across an outage. |
| [Security regressions](../../apps/api/tests/integration/auth_security_test.go) | Fresh sessions despite a presented cookie, duplicate logout rejection, atomic visibility, bulk revocation including expired sessions, prior timestamps, unaffected staff, reactivation and fresh login. A timestamp constraint failure forces rollback of the staff change and revocations. |

`TestAuthRepositoryStaffLockProtocol` exercises the repository protocol. `TestAuthServiceConcurrency` runs the login service against a test-only deactivation transaction. Both use independent PostgreSQL transactions and bounded checks of the expected blocker PID through `pg_blocking_pids()`. Verify the resulting rows in both orders. Login first permits insertion followed by revocation. Deactivation first prevents a new session. Repeated runs can expose instability without proving all interleavings safe.

The status-only toggle in the API lifecycle test isolates the active-account predicate. `TestAuthApplicationAtomicDeactivation` uses real API login and validation with test-only staff mutations. `TestAuthDeactivationRollback` inspects persisted state after an explicit rollback. Production Staff Management and RBAC still require their own tests.

## Database ownership

`TestMain` provisions one PostgreSQL 18 container per suite invocation. It generates a unique name and ownership label, separate random passwords, and a database with the suite name. It selects a dynamic loopback port and pins it in the container configuration across restarts. The harness checks Docker's actual mapping and requires authenticated TCP connectivity through it. The image's anonymous data volume belongs to the disposable container. [Suite harness](../../apps/api/tests/integration/harness_test.go)

Setup runs the existing role bootstrap through `psql` to preserve its meta-commands. Goose applies the existing SQL as `clinicops_migrator`, and the harness checks versions 0 through 3. Runtime pools use `clinicops_app`. Setup clears inherited PostgreSQL, Goose and `DATABASE_URL` settings, and Goose runs with `-env=none`. Running API fixtures specify the environment, port, suite DSN, trusted origin and hash concurrency. Setup failures fail the suite. [Role bootstrap](../../apps/api/db/bootstrap_roles.sql) · [Migrations](../../apps/api/migrations)

Cleanup is registered before Docker create. If the CLI loses the returned ID, cleanup can look up the run's unique label. Destructive operations inspect the full ID and label before acting. Removal targets the owned container and its anonymous volume. The restoration and removal paths use fresh bounded contexts. The suite helper returns its exit code after deferred cleanup, so a removal error makes the run fail.

## Recovery evidence

The test builds `cmd/api` with `go build` in a test temporary directory, starts it once, and waits for its post-bind log message. One goroutine owns `cmd.Wait` and publishes exit through a closed channel. Log capture is size-limited, synchronized, and reports recognized milestones. [Recovery test](../../apps/api/tests/integration/recovery_test.go)

**Attributing the HTTP connection.** The startup ping completes before the child binds its listener. After bind, the test records the latest PostgreSQL query start time for the tagged child application, runtime role and suite database. It sends a fresh `GET /readyz` and requires both a valid ready response and a changed, nonempty query timestamp. Startup activity alone leaves both samples equal. A decoy serving the expected JSON without touching the child's database session fails this check. The client then uses that TCP connection for every stage, refuses a second dial, and disables proxies and redirects. [Production startup](../../apps/api/cmd/api/main.go) · [Pool startup ping](../../apps/api/internal/database/postgres.go)

The timestamp is a session-level observation. Attributing its change to this request relies on sequential execution and exclusive traffic to the test child. Another readiness request to the real child between samples could also advance it. The check does not attach a per-request token to SQL.

| Observed stage | GET /healthz | GET /readyz |
| --- | --- | --- |
| Before fault injection | 200, `ok` | 200, `ready` |
| Owned PostgreSQL container confirmed stopped | 200, `ok` | 503, `unavailable` |
| Original container running on its original port | 200, `ok` | 200, `ready` |

Each observation requires `application/json` and a decoded `status` field. A refused connection or timeout cannot satisfy the outage assertion. The test registers restoration before stopping PostgreSQL and verifies the original mapping and an authenticated runtime connection during cleanup. A failed restoration marks the suite database unusable for subsequent runtime connections and outage operations.

The authentication recovery test also checks `GET /auth/me` on the same child with the same issued cookie. It expects 200 before the stop, 503 during the outage and 200 after restoration. During the outage, missing, duplicate and malformed cookies still return 401 and rejected methods still return 405.

Process continuity and HTTP results are directly observable. Reuse of the application pool is inferred from that continuity and the single call to `database.NewPool` in startup. Normal shutdown requires exit 0 within the 15-second SIGTERM budget. A forced kill is a distinct failure result for the production child. The ordinary shutdown test separately exercises draining an active request.

## Verification limits

Race and coverage instrumentation apply to the Go test process. The separately built `cmd/api` executable uses an ordinary build. Its requests provide behavioral evidence only. Race detection observes exercised paths and coverage measures statement execution. Neither establishes correctness or a production memory budget.

The production-profile subprocess uses explicit synthetic Cookie headers over internal HTTP. The separate TLS handler tests use a Go client. Verify browser enforcement of Secure, SameSite and `__Host-`, Origin generation and cross-origin restrictions separately.

Compare container IDs, states and volumes before and after each run. Check that API children exit and temporary binaries are removed. Lost create responses, Docker daemon failure during removal and collisions during port publication remain recovery risks. Deferred cleanup cannot guarantee removal after runner termination or SIGKILL. Any CI cleanup must verify job ownership before removing resources.

## Inspecting a failed run

Check the selected local Docker runtime, the preloaded image, and the Goose version first. The harness uses `--pull=never`. List suite candidates by label, then compare the exact ID and ownership label with the failed run before acting. Field-limited inspection avoids displaying the container environment or credentials.

```sh
docker context show
docker image inspect postgres:18 --format '{{.Id}}'
goose -version
docker ps -a --no-trunc --filter label=clinicops.integration.suite
docker volume ls
```

For a specific candidate, set `container_id` to the full ID from the run and inspect its ownership and storage.

```sh
docker inspect --type container --format '{{.Id}} {{index .Config.Labels "clinicops.integration.suite"}} {{.State.Status}}' "$container_id"
docker inspect --type container --format '{{range .Mounts}}{{.Type}} {{.Name}} {{.Destination}}{{println}}{{end}}' "$container_id"
```

A bind or peer-verification failure ends the scenario before the database is stopped. Rerunning a focused test creates a fresh suite. Keep development containers and volumes outside any manual or CI cleanup.
