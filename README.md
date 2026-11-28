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

## Verify the backend

Run both commands from `apps/api`.

```sh
go test ./...
go vet ./...
```
