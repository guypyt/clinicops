# Go backend

- Write idiomatic Go. Prefer the standard library when it meets the requirement.
- Keep `cmd/api` focused on startup and dependency wiring. When a feature needs business logic, place it in a domain package under `internal/`.
- Handle errors explicitly. In HTTP handlers, pass `r.Context()` through to downstream operations that accept a context.
- Synchronize access to mutable state shared by goroutines, including concurrent HTTP handlers.
- Preserve public routes, HTTP methods, status codes, and request and response formats. Obtain explicit approval before changing a contract.
- Test successful and unsuccessful behavior. Use `net/http/httptest` for handler and router tests. Use table-driven tests when cases share setup and assertions.

## Verify Go changes

Work from `apps/api`, the directory containing `go.mod`. Format the Go files you changed with `gofmt -w` followed by their paths, for example `gofmt -w cmd/api/main_test.go`. Then run the module checks.

```sh
go vet ./...
go test ./...
go test -race ./...
```
