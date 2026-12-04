# Mock API

`cmd/mockapi` is a small target API for exercising Shadow API runs locally. It
uses only the Go standard library.

One process opens two listeners:

| Listener | Default address | Env var       | Flag      | Serves at startup |
|----------|-----------------|---------------|-----------|-------------------|
| A        | `:9001`         | `MOCK_ADDR_A` | `-addr-a` | side A            |
| B        | `:9002`         | `MOCK_ADDR_B` | `-addr-b` | side B            |

Flags win over env vars. In DUAL mode Shadow API sends the same headers to both
bases, so the mock tells A from B by the listener a request arrives on, not by a
header. Every response carries an `X-Mock-Side` header, which Shadow API does not
compare.

Postman: [mock_api_collection.json](../mock_api_collection.json) calls the mock
directly (Admin, one A/B pair per scenario, Errors), with tests for what each
scenario changes. [shadow_api_collection.json](../shadow_api_collection.json)
runs the Shadow API against it.

## Running

Locally:

```bash
go run ./cmd/mockapi
# or on other ports
go run ./cmd/mockapi -addr-a :9101 -addr-b :9102
```

With Docker Compose, the `mock` service sits behind the `mock` profile, so a plain
`docker compose up` does not start it:

```bash
docker compose --profile mock up --build
```

From your machine the bases are `http://localhost:9001` and `http://localhost:9002`.
From the `api` container (same `shadow-network`) they are `http://mock:9001` and
`http://mock:9002`.

The mock logs one line per request:

```
mockapi 2026/11/30 10:12:36.782032 listener=A side=A method=GET path=/v1/products/42 scenario=same status=200
```

`status=canceled` means the client hung up before the mock answered (for example,
the Shadow API runner timed out on the `slow` scenario).

## Scenarios

Any path outside `/__mock/` returns the scenario response for any method. JSON
bodies echo `scenario`, `method` and `path`. The `X-Mock-Scenario` header picks the
scenario, case-insensitively; without it the scenario is `same`.

The last column shows what Shadow API reported in a DUAL run against
`http://localhost:9001` and `http://localhost:9002`, with `ignore_json_paths` set to
`$.timestamp` and `$.requestId` and the default 1 MiB `max_body_bytes`.

| Scenario  | Side A | What side B changes | Shadow API reports today |
|-----------|--------|---------------------|--------------------------|
| `same` (default) | `{"scenario","method","path","product":{"id":42,"name":"Widget","price":19.99,"currency":"USD"}}` | Nothing. The bodies are byte-identical. | passed, `no changes` |
| `body`    | same product | `product.price` is 24.99 and a new `"stock":7` field | failed, `2 change(s)` (`$.product.price`, `$.stock`), `delta_bytes` 10 |
| `ignored` | product plus `timestamp` and `requestId` | Only `timestamp` and `requestId` differ | passed, `no changes` |
| `status`  | product, HTTP 200 | Same body, HTTP **500** | **passed**, `no changes` (status codes are stored, 200/500, but not compared yet) |
| `array`   | `items` = ids 1, 2, 3 | Item id 0 inserted at the start | failed, `7 change(s)` (`length` plus every shifted index) |
| `text`    | `text/plain`, `version: 1.0.0` | `version: 1.1.0` | failed, `body changed` |
| `slow`    | product, answers at once | Same body, sleeps `X-Mock-Delay-Ms` ms first (default 300, capped at 10000) | passed, `delta_latency_ms` about +300. A delay above `runner.timeout_ms` makes the run fail with HTTP 500. |
| `large`   | JSON of `X-Mock-Size-Bytes` bytes (default 2097152 = 2 MiB, capped at 16 MiB), mostly `padding` | Only the final `"tail"` field (`"A"` vs `"B"`) | **passed**, `no changes`: both bodies are cut to 1048576 bytes, so the difference past the cut is lost |
| unknown   | HTTP 400 `{"error":"unknown scenario \"x\"","valid_scenarios":[...]}` | Same as A | passed (both sides return the same 400) |

## Admin endpoints (SINGLE mode)

Each listener has its own side, and you can switch it. This lets a SINGLE run's
AFTER pass differ from its BEFORE pass on the same port, as if a deploy had
happened. The switch only affects the listener it is sent to.

| Request | Effect |
|---------|--------|
| `GET /__mock/health` | `{"status":"ok","listener":"A","side":"A"}` |
| `GET /__mock/side` | `{"listener":"A","side":"A"}` |
| `PUT /__mock/side` with body `B` (or `?side=B`) | Switch to side B. Returns `{"listener":"A","side":"B","previous":"A"}`. Any value other than `A`/`B` gives 400. |

```bash
curl -X PUT http://localhost:9001/__mock/side -d B
curl -X PUT "http://localhost:9001/__mock/side?side=A"
```

## Example: DUAL run

Shadow API requires `Content-Type: application/json` on its POST bodies. These
examples assume Shadow API on `http://localhost:8080` and use `jq` to capture IDs.

```bash
API=http://localhost:8080

SUITE=$(curl -s -X POST $API/suites -H 'Content-Type: application/json' \
  -d '{"name":"mock body scenario"}' | jq -r .id)

curl -s -X POST $API/suites/$SUITE/steps -H 'Content-Type: application/json' \
  -d '{"position":1,"method":"GET","path":"/v1/products/42","headers_json":"{\"X-Mock-Scenario\":\"body\"}","body_text":""}'

RUN=$(curl -s -X POST $API/runs/dual -H 'Content-Type: application/json' \
  -d "{\"suite_id\":\"$SUITE\",\"base_a\":\"http://localhost:9001\",\"base_b\":\"http://localhost:9002\"}" | jq -r .id)

curl -s $API/runs/$RUN/diffs | jq '.[] | {passed, summary, delta_latency_ms, delta_bytes, a: .before.status_code, b: .after.status_code}'
```

If Shadow API runs in Compose, use `"base_a":"http://mock:9001","base_b":"http://mock:9002"`.

To try another scenario, change `X-Mock-Scenario` in `headers_json`. Add
`X-Mock-Delay-Ms` for `slow` or `X-Mock-Size-Bytes` for `large`, for example
`"{\"X-Mock-Scenario\":\"slow\",\"X-Mock-Delay-Ms\":\"800\"}"`.

## Example: SINGLE run

```bash
API=http://localhost:8080

# Make sure listener A serves side A for the BEFORE pass
curl -s -X PUT http://localhost:9001/__mock/side -d A

RUN=$(curl -s -X POST $API/runs/single/start -H 'Content-Type: application/json' \
  -d "{\"suite_id\":\"$SUITE\",\"base\":\"http://localhost:9001\"}" | jq -r .id)
# status: WAITING_USER

# "Deploy": listener A now answers like side B
curl -s -X PUT http://localhost:9001/__mock/side -d B

curl -s -X POST $API/runs/$RUN/continue
curl -s $API/runs/$RUN/diffs | jq '.[] | {passed, summary, delta_bytes}'
# with the body scenario: passed=false, summary="2 change(s)", delta_bytes=10

# Reset for the next run
curl -s -X PUT http://localhost:9001/__mock/side -d A
```

## Tests

```bash
go test ./cmd/mockapi/
```

The tests call the handler through `httptest` and do not open real ports.
