# ClinicOps

ClinicOps is designed for staff at a single-branch aesthetic clinic in Thailand. The Go API serves health, readiness and staff authentication endpoints.

[Business domain and MVP scope](docs/domain/business-domain.md) · [Architecture overview](docs/architecture/overview.md)

## Run the API

Use Go 1.27.4 or later. Start the local PostgreSQL service and complete the role bootstrap below first. The API connects and pings PostgreSQL before it opens the HTTP listener.

Use the runtime login `clinicops_app`. For the local TCP connection, put its password in a private PostgreSQL password file outside the repository (on Unix, `~/.pgpass` with mode `0600`). Match the host, port, database and runtime login in the URL below. The Compose bootstrap and Goose migrator use separate logins.

The API reads the process environment. Compose reads the root `.env` for its own service. From the repository root, start the API with these local settings, adjusting the database name if needed.

```sh
cd apps/api
export DATABASE_URL='postgres://clinicops_app@127.0.0.1:5432/clinicops?sslmode=disable'
go run ./cmd/api
```

| Variable | Accepted values | Default |
| --- | --- | --- |
| `DATABASE_URL` | PostgreSQL connection string for the runtime role | Required |
| `APP_ENV` | `development`, `test`, `production` | `development` |
| `HTTP_PORT` | Integer from 1 to 65535 | `8080` |
| `AUTH_TRUSTED_ORIGIN` | Exact canonical browser origin without a trailing slash. Use HTTP for development and test, HTTPS for production. | `http://localhost:3000` for development and test, required in production |
| `AUTH_HASH_CONCURRENCY` | One digit from 1 to 4 in development and test, 1 or 2 in production | 4 in development and test, 2 in production |

In development and test, omit authentication variables to use defaults. Explicitly empty values fail startup. Apply the database migrations before using authentication. Send the configured `Origin` on `POST /auth/login` and `POST /auth/logout`. Login accepts a JSON object with string fields `email` and `password`. Send the session cookie on `GET /auth/me` to read the current staff ID and role.

For browser access, serve the UI and API through the same public origin. Setting `AUTH_TRUSTED_ORIGIN` checks incoming requests without enabling CORS between ports. See [Authentication architecture](docs/architecture/authentication.md) for request formats, cookies and deployment checks.

Production requires public HTTPS and uses the Secure, host-only `__Host-clinicops_session` cookie even when TLS terminates upstream. Development and test use `clinicops_session`. The login IP quota uses the direct network peer, so clients behind a proxy share the quota. Verify proxy controls and full-process memory on the deployment host. The hash concurrency limit does not guarantee a memory ceiling.

The HTTP server listens on all interfaces on the configured port. The example database URL uses loopback and disables TLS for local development. From a second terminal, check liveness and database readiness.

```sh
curl -i http://localhost:8080/healthz
curl -i http://localhost:8080/readyz
```

`/healthz` returns HTTP 200 with `{"status":"ok"}` while the API is serving. `/readyz` pings PostgreSQL with a two-second timeout and returns 200 with `{"status":"ready"}` or 503 with `{"status":"unavailable"}`. Both respond with `Content-Type: application/json`. Ctrl+C or SIGTERM stops new connections and allows active requests up to ten seconds to finish before the pool closes.

## Run PostgreSQL locally

From the repository root, create your local configuration on first use.

```sh
cp -n .env.example .env
```

Set `POSTGRES_PASSWORD` in `.env` to a local development password. PostgreSQL uses these settings to initialize an empty `postgres_data` volume. An existing database keeps its credentials.

With Docker running, start PostgreSQL 18 and wait for it to accept connections.

```sh
docker compose up -d --wait postgres
```

Connect with the bundled `psql` client.

```sh
docker compose exec postgres sh -c 'exec psql -U "$POSTGRES_USER" -d "$POSTGRES_DB"'
```

To connect from the host with the example user and database names, run the following command. Enter the password from `.env` at the prompt.

```sh
psql -h 127.0.0.1 -p 5432 -U clinicops -d clinicops -W
```

Exit `psql` with `\q`. To stop PostgreSQL and keep the container and data volume for the next session, run

```sh
docker compose stop postgres
```

## Bootstrap database roles

For a fresh local database, run the bootstrap as the Compose administrator from the repository root. It creates the two login roles if missing and grants access in the configured database. Repeating it preserves their passwords and existing tables.

```sh
docker compose exec -T postgres sh -c 'exec psql -X -U "$POSTGRES_USER" -d "$POSTGRES_DB"' < apps/api/db/bootstrap_roles.sql
```

Use the interactive administrator `psql` session above to set credentials for **new** logins. Each command prompts privately.

```text
\password clinicops_migrator
\password clinicops_app
```

Use `clinicops_migrator` to own the tables and install the trusted `btree_gist` extension. Use `clinicops_app` for runtime access. On an existing installation check that the runtime login has no elevated privileges, membership in the owner role, or CREATE privilege on the application schema. The bootstrap preserves existing memberships and credentials. [Role bootstrap](apps/api/db/bootstrap_roles.sql)

## Apply migrations with Goose

Use the Goose v3.30.2 CLI on the host. Check the installed version with `goose -version`. For a new development machine, the pinned CLI can be installed separately from the API module with `go install github.com/pressly/goose/v3/cmd/goose@v3.30.2`. Put the Go binary directory on your PATH.

Configure the migrator password outside the repository in a private PostgreSQL password file (on Unix, `~/.pgpass` with mode `0600`). Match the host, port, database and role in the connection settings below. Use the local database name from `.env` if it differs from `clinicops`. [Password file format](https://www.postgresql.org/docs/18/libpq-pgpass.html)

Run from the repository root. The connection settings contain no password. The `-env=none` flag skips Goose's automatic loading of the Compose environment file.

```sh
export GOOSE_DRIVER=postgres
export GOOSE_DBSTRING='host=127.0.0.1 port=5432 dbname=clinicops user=clinicops_migrator sslmode=disable'
export GOOSE_MIGRATION_DIR=apps/api/migrations
goose -env=none validate
goose -env=none status
goose -env=none up
goose -env=none version
```

Version 3 includes all six business tables. Keep applied files immutable and introduce corrections in the next numbered migration. DOWN through version 3 removes the dependent tables and intentionally retains `btree_gist`, which can be shared with other schema objects.

## Verify migrations in isolation

With Python 3, Goose and a running local Docker engine holding the `postgres:18` image, run this from the repository root.

```sh
python3 apps/api/tests/migrations/verify.py
```

The runner creates a fresh container with temporary data storage, a random loopback port and private test credentials. It bootstraps roles twice, runs Goose from 0 to 3, runs `down-to 0` inside that container, checks extension retention, and reapplies version 3. It verifies effective privileges as `clinicops_app`, named constraint errors, independent conflicting bookings at commit and rollback, and an appointment/audit transaction. It removes its own container on exit. Go authentication, HTTP responses and service locking protocols have separate implementation checks. [Database design](docs/architecture/database-design.md)

## Verify the backend

Run from `apps/api`. Ordinary tests need Go and local loopback access. They run without Docker, Goose, or a database.

```sh
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...
```

Opt in to the integration suite on a trusted, isolated host. It requires the Docker CLI, a running Docker-compatible runtime with the local `postgres:18` image, and Goose v3.30.2 on `PATH`. The suite creates its own database. The API subprocess listens on all interfaces during application and recovery tests.

```sh
go vet -tags=integration ./...
go test -tags=integration -count=1 -v ./tests/integration
go test -tags=integration -race -count=1 ./tests/integration
```

For focused runs, combined coverage, cleanup checks, and the limits of the recovery evidence, see the [backend testing strategy](docs/architecture/testing-strategy.md).
