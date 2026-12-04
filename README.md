# Response Guard (MVP)

API em Go para executar sequências de requests HTTP e comparar respostas para detectar regressões.

## Implementation Status

- Core MVP implemented: suites, steps, sequential DUAL and SINGLE runs, snapshots, body diffs, and persisted latency/size deltas.
- `go test ./...` passes on the current `chore/infra` branch.
- Docker/Postgres smoke flow (Swagger UI, health/readiness, DUAL and SINGLE runs, diffs) last passed on 2026-11-05. Start the stack with `docker compose up -d --build`.
- Comparison: each step compares status code, response headers and body; `GET /runs/{id}/diffs` returns `comparison` (`same`/`diff` per part), `header_changes` and both full responses. A step fails when the status or the body differs; header differences are reported but do not fail it. Headers in `runner.ignore_headers` (default `Date`, `Content-Length`) are not compared.
- Known gaps: `extractors_json` is validated and persisted but not executed; `PUT`/`DELETE /steps/{id}` report success for a step that does not exist. See [the status doc](context/planejamento-status.md).

## Documentation

- **Swagger UI:** http://localhost:8080/docs/
- **OpenAPI Spec:** [openapi.yaml](openapi.yaml)
- **Unified Postman Collection:** [shadow_api_collection.json](shadow_api_collection.json)
- **Mock API Postman Collection:** [mock_api_collection.json](mock_api_collection.json)
- **Project context:** [spec](context/spec.md), [current status](context/planejamento-status.md), [handoff checklist](context/todo.md)
- **Mock target API (for local runs and tests):** [documentation/mock-api.md](documentation/mock-api.md)

### Import Postman Collection

Import `shadow_api_collection.json` into Postman. It contains Infra, Suites, Steps, Runs, and Cleanup folders and runs end to end, in order, in the Collection Runner against the Docker Compose API and mock (`docker compose --profile mock up -d`): it creates a suite with one step that calls the mock, runs DUAL (including one that ends `FAILED`) and SINGLE (switching the mock's side to simulate a deploy), reads the diffs, and deletes the step and the suite. Set `baseUrl` to `http://localhost:8080`; `baseA`/`baseB`/`baseSingle` are the bases the API calls (`http://mock:9001`/`http://mock:9002` from Docker, `http://localhost:9001`/`http://localhost:9002` with `go run`); `mockScenario` picks the mock scenario; `suiteId`, `stepId`, `runId`, and `failedRunId` are filled in by the requests.

Import `mock_api_collection.json` to call the mock directly: health and side switching, one A/B pair per scenario with tests for what differs, and the error responses.

## Quick Start

### Local Development (SQLite)

**Linux/macOS:**
```bash
chmod +x setup.sh
./setup.sh
go run ./cmd/api
```

**Windows:**
```cmd
setup.bat
go run ./cmd/api
```

### Docker Setup (with Postgres)

```bash
docker compose up -d --build
```

The API will be available at `http://localhost:8080`

Postgres will be running at `localhost:5432` with:
- Database: `shadow_api`
- User: `postgres`
- Password: `postgres`

## Configuration

- **Local:** `config.yaml` (uses SQLite at `./data/shadow.db`)
- **Docker:** Uses `config.docker.yaml` (uses Postgres)
- **Example:** `config.example.yaml`

## Migrations

### SQLite
```bash
goose -dir ./migrations/sqlite sqlite ./data/shadow.db up
goose -dir ./migrations/sqlite sqlite ./data/shadow.db down
```

### Postgres
```bash
goose -dir ./migrations/postgres postgres "postgres://user:pass@localhost/db?sslmode=disable" up
goose -dir ./migrations/postgres postgres "postgres://user:pass@localhost/db?sslmode=disable" down
```

## API Endpoints

### CORS
- CORS is fully open for testing: `Access-Control-Allow-Origin: *`, methods `GET, POST, PUT, PATCH, DELETE, HEAD, OPTIONS`, any header requested in `Access-Control-Request-Headers` is echoed back, and preflight `OPTIONS` returns `204`. Restrict this before exposing the service.

### Errors
- Error responses are JSON: `{"error": "...", "timestamp": "..."}`. Unknown routes return `404`; an unsupported method on a known route returns `405` with an `Allow` header; a request body whose `Content-Type` is not `application/json` returns `415`.

### Infra
- `GET /health` - Liveness check
- `GET /ready` - Readiness check (database)

### Suites
- `POST /suites` - Create suite
- `GET /suites` - List suites
- `GET /suites/{id}` - Get suite by ID
- `DELETE /suites/{id}` - Delete suite with its steps, runs, snapshots and diffs (`409` while a run is `RUNNING`)

### Steps
- `POST /suites/{id}/steps` - Create step
- `GET /suites/{id}/steps` - List steps
- `PUT /steps/{id}` - Update step
- `DELETE /steps/{id}` - Delete step

### Runs
- `POST /runs/dual` - Start dual run (A vs B)
- `POST /runs/single/start` - Start single run (capture before)
- `POST /runs/{id}/continue` - Continue single run (capture after)
- `GET /runs/{id}` - Get run status (`RUNNING`, `WAITING_USER`, `COMPLETED`, or `FAILED` with the reason in `error`)
- `GET /runs/{id}/diffs` - List diffs, each with the full compared responses in `before` / `after` (variant, status code, latency, bytes, hash and the complete body as JSON)

## Validations

- **URL validation**: All URLs must be properly formatted (http/https)
- **HTTP Method validation**: Only GET, POST, PUT, DELETE, PATCH, HEAD, OPTIONS are allowed
- **JSON validation**: headers_json and extractors_json fields must contain valid JSON
- **Required fields**: suite_id, base, method, path are validated
- **Body size limit**: Responses are truncated to max_body_bytes (default 1MB)
- **Content-Type**: Requests must have `Content-Type: application/json` for POST/PUT operations

## Testing

```bash
go test ./...
```
