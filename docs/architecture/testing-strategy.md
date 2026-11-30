# Backend testing strategy

ClinicOps tests each failure at the smallest boundary that can show its effect. A canceled request needs a handler and a controllable pinger. A rejected password needs PostgreSQL authentication. Recovery after a database outage needs a real server, its existing pool, and the same database coming back online. These boundaries follow the division between the HTTP application and the executable. [Backend structure decision](../adr/002-backend-structure.md)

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
go test -tags=integration -count=1 -v ./tests/integration
go test -tags=integration -race -count=1 ./tests/integration
```

Use an exact test name to investigate one boundary. Each tagged invocation provisions and cleans up its own suite database, including focused runs.

```sh
go test -count=1 -run '^TestNewPoolInputValidation$' ./internal/database
go test -tags=integration -count=1 -v -run '^TestAPIPortConflict$' ./tests/integration
go test -tags=integration -count=1 -v -run '^TestProductionAPIDatabaseRecovery$' ./tests/integration
```

Collect one profile across both test packages for combined statement coverage. The two percentages printed by `go test` describe the packages' separate contributions. The total from `go tool cover` counts each covered statement once.

```sh
profile=$(mktemp)
go test -tags=integration -count=1 -coverpkg=./internal/database \
  -coverprofile="$profile" ./internal/database ./tests/integration
go tool cover -func="$profile"
```

## Boundaries and inventory

Use Go's standard library first. Handler contract tests exercise the production mux with `httptest.NewRecorder`. Open a network listener when connection ownership, request draining, or cross-process behavior is under test. The integration suite invokes the Docker CLI through `os/exec`, which gives the harness the exact container ID and direct control over create, start, stop, and removal. Compose owns the development database. The suite uses neither the Compose project nor a Testcontainers dependency.

| Ordinary Go tests | Evidence |
| --- | --- |
| `TestLoad` | Configuration defaults, port limits, allowed environments, and required database URL. |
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

The separate migration runner checks schema, constraints, effective privileges and migration rollback/reapplication in a disposable database. Future end-to-end tests belong at the user-workflow boundary once a frontend and business operations exist. Current subprocess coverage ends at the API probes. [Migration checks](../../README.md#verify-migrations-in-isolation)

## Database ownership

`TestMain` provisions one PostgreSQL 18 container per suite invocation. It generates a unique name and ownership label, separate random passwords, and a database with the suite name. It selects a dynamic loopback port and pins it in the container configuration across restarts. The harness checks Docker's actual mapping and requires authenticated TCP connectivity through it. The image's anonymous data volume belongs to the disposable container. [Suite harness](../../apps/api/tests/integration/harness_test.go)

Setup runs the existing role bootstrap through `psql` to preserve its meta-commands. Goose applies the existing SQL as `clinicops_migrator`, and the harness checks versions 0 through 3. Runtime pools use `clinicops_app`. Setup clears inherited PostgreSQL, Goose and `DATABASE_URL` settings, and Goose runs with `-env=none`. The child receives an explicit test environment, port and suite DSN. Setup failures fail the suite. [Role bootstrap](../../apps/api/db/bootstrap_roles.sql) · [Migrations](../../apps/api/migrations)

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

Process continuity and HTTP results are directly observable. Reuse of the application pool is inferred from that continuity and the single call to `database.NewPool` in startup. Normal shutdown requires exit 0 within the 15-second SIGTERM budget. A forced kill is a distinct failure result for the production child. The ordinary shutdown test separately exercises draining an active request.

## Verification record and limits

At the Phase 2.3.6.8 review against checkpoint `89201b5`, ordinary and tagged vet, uncached tests, and both race runs passed. In the verbose recovery run the original child returned to healthy probes 143 ms after restart began. This is one local observation. Production recovery latency requires separate measurement. Race instrumentation covers the Go test process. The separately built API executable uses an ordinary build.

The combined profile covered **17 of 18 statements (94.4%)** in `internal/database`. The remaining statement returns a sanitized error when `pgxpool.NewWithConfig` fails after parsing. Coverage measures execution and does not establish correct authentication, HTTP responses, or cleanup. The scenario assertions provide that evidence.

The final Docker inventory matched the starting container IDs, states and volume names. Earlier controlled runs also verified cleanup after partial setup. The lost-create-response lookup, Docker daemon loss during removal, and a collision during database port publication were reviewed in source and remain unexercised. Neither the Go process nor its deferred cleanup can guarantee removal after runner termination or SIGKILL. Any future CI cleanup is best effort and must verify job ownership before removing resources.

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
