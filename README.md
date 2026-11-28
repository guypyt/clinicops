# ClinicOps

ClinicOps is a monorepo for a clinic operations application. The Go API currently serves a health endpoint. See the [architecture overview](docs/architecture/overview.md) for the system design and implementation status.

## Run the API

Use Go 1.27.4 or later. From the repository root, run

```sh
cd apps/api
go run ./cmd/api
```

With the server running, check its response from a second terminal.

```sh
curl -i http://localhost:8080/healthz
```

Expect HTTP 200, a content type of `application/json`, and the body `{"status":"ok"}`. Press Ctrl+C in the server terminal to stop it.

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

Run both commands from `apps/api`.

```sh
go test ./...
go vet ./...
```
