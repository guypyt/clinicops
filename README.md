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

## Verify the backend

Run both commands from `apps/api`.

```sh
go test ./...
go vet ./...
```
