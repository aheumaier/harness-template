# apps/api/internal

- `platform/` is plumbing (config, logging, requestid, accesslog, db, auth, telemetry, problem, health; test-only: approvaltest, which handler tests use to pin responses). It imports no domain.
  Add to it only what every domain needs; domain logic never goes here.
- Every other directory is a domain created by `make new-domain NAME=<name>` with `model/ service/ repo/ store/ api/`.
  Read the domain's own `AGENTS.md` before changing it.
- Dependencies point inward to the domain: `api → service → model`; `repo → service` (the port it implements),
  `repo → store → model`; `api`, `service` and `repo` may use `platform`, but `service` and `api` (outside tests) never `platform/db`.
  Another domain may use your `service` or `model` only ([rules](../../../docs/harness/rules.md#go-layers)).
- `api/api.gen.go` and `store/*.go` are generated (`make gen`); edit `api/openapi.yaml` or `db/queries/` instead.
- `api.go` maps requests to service calls and service errors to the problem responses declared in the spec.
  Services return plain Go values and typed errors, never HTTP status codes.
- Pass `ctx` everywhere; never `context.Background()` outside `cmd/` and tests.
- Log with the `*Context` methods so lines carry `request_id` and `trace_id`. Don't `WithGroup` a request
  logger (the IDs would land inside the group); add attrs instead.
- A `service` declares the port it needs (`Storage`) in model or plain types; tests pass a fake. `repo`
  implements it on `*store.Queries`, maps sqlc rows to `model` types and asserts `var _ service.Storage =
  (*Repo)(nil)`. Only `repo` and `store` see SQL types. A test may wire `repo.New(pool)` itself (like
  `cmd/api/routes.go`); `api/` proper never imports `repo` or `store`.
- Unit tests live next to the code (`*_test.go`, `-short`); tests that need Postgres use the
  `integration` build tag and run in `make check-all`.
