# Devices API

## Overview

Devices API manages an inventory of devices and their shared brand catalog.
It exposes a JSON REST API, streams device state changes and brand catalog updates
via Server-Sent Events (SSE), and serves a browser console for trying both.

The service uses Go's `net/http`, PostgreSQL 17 with pgx, and an in-process
event hub. Docker Compose builds the API, starts PostgreSQL, and applies the
schema before starting the server. The API contract is defined in OpenAPI 3.1.

## Quick Start

Install Docker with the Compose plugin. The terminal walkthrough also uses
`curl` and `jq`. From the repository root, with port 8080 available, start the stack and check readiness.

```sh
docker compose up --build -d --wait
curl -fsS http://127.0.0.1:8080/health/ready
```

The readiness check returns `{"status":"ok"}` when the API can reach PostgreSQL.
Use `docker compose logs db migrate api` to diagnose startup failures.

| URL | Purpose |
| --- | --- |
| `http://127.0.0.1:8080` | API base URL |
| [`/demo/`](http://127.0.0.1:8080/demo/) | Device Console for CRUD, SSE, and concurrency demos |
| [`/health/live`](http://127.0.0.1:8080/health/live) | Process liveness |
| [`/health/ready`](http://127.0.0.1:8080/health/ready) | Database connectivity, with HTTP 503 if unavailable |

Compose enables the console's read-only **Database** tab, which shows stored
device and brand rows, including soft-deleted records. To use a different host
port, prefix the startup command with `API_PORT=8081` and use that port in the URLs.

Use this command to stop the stack and keep its PostgreSQL data.

```sh
docker compose down
```

To permanently erase local PostgreSQL data, run `docker compose down -v`.
Run the startup command again to initialize an empty database.

## Try the API

In one terminal, start the event stream and wait for the `: connected` comment.

```sh
curl -fsSN http://127.0.0.1:8080/devices/events
```

In a second terminal, create a device on a fresh database. The first request
creates the previously nonexistent `Northstar` brand and returns HTTP 201 with
the device JSON and a `Location` header. If you repeat the walkthrough, the
request reuses the active brand.

```sh
base=http://127.0.0.1:8080
created=$(curl -fsS "$base/devices" \
  -H 'Content-Type: application/json' \
  -d '{"name":"Gateway A","brand":"Northstar","state":"available"}')
id=$(printf '%s\n' "$created" | jq -er '.id')

curl -fsS "$base/devices/$id" | jq .
curl -fsS "$base/devices" | jq .
curl -fsS --get "$base/devices" \
  --data-urlencode 'brand=Northstar' \
  --data-urlencode 'state=available' \
  --data-urlencode 'q=Northstar gateway' \
  --data-urlencode 'limit=5' | jq .
```

Use the same terminal to move the device into use, then retire and delete it.
Each PATCH returns HTTP 200 with the updated device. DELETE returns HTTP 204.

```sh
curl -fsS -X PATCH "$base/devices/$id" \
  -H 'Content-Type: application/json' -d '{"state":"in-use"}' | jq .
curl -fsS -X PATCH "$base/devices/$id" \
  -H 'Content-Type: application/json' -d '{"state":"inactive"}' | jq .
curl -fsS -i -X DELETE "$base/devices/$id"
```

The stream receives `brands.changed` when Northstar is first created and
`device.state.changed` for both PATCH requests. Each state event carries
`deviceId`, `previousState`, and `newState`. Press Ctrl+C to close the stream.

## Features and Domain Rules

- **Devices.** Create, read, list, replace with PUT, partially update with PATCH,
  and delete. The generated UUID and database-assigned UTC `createdAt` are immutable.
- **States.** Devices can move between `available`, `in-use`, and `inactive`.
  Changing the name or brand of an in-use device, or deleting it, returns HTTP 409.
  Move it out of `in-use` in a separate request before changing those fields.
- **Brands.** List, create, read, rename, and delete brands. Active brand names
  are unique and case-sensitive. Renaming changes the name displayed on linked
  devices. In-use references block a rename, and any active device reference
  blocks deletion. A same-name rename returns HTTP 202 with an empty body.
- **Automatic brand creation.** Device POST creates or reuses an active brand.
  PUT and PATCH require an active brand when one is supplied. An unknown or
  deleted brand name on an otherwise valid update returns HTTP 422.
- **Lists.** Repeat `brand` or `state` to match any value within that filter.
  Different filters combine with AND. The `q` search matches all words,
  case-insensitively, across device and brand names. Pages are newest first
  and default to 20 items, with a supported range of 1–100. Pass `nextCursor`
  as `cursor` with the same filters and search until `nextCursor` is absent.
- **Soft deletion.** Deleted devices and brands disappear from ordinary reads
  and lists. Their rows and foreign keys remain. A deleted brand's name can
  be reused by creating a new brand record.
- **Post-commit notifications.** Actual device state transitions produce
  `device.state.changed`. Brand creation, rename, and deletion produce
  `brands.changed`, including automatic creation during device POST.

## Architecture

```mermaid
flowchart LR
    Client["API client or embedded console"] --> HTTP["net/http handlers"]
    HTTP --> Service["Device service"]
    HTTP -->|Brand/Device operations| Repo["pgx repository"]
    Service --> Repo
    Repo --> DB[("PostgreSQL")]
    Service -->|Committed state change| Hub["In-memory event hub"]
    HTTP -->|Committed brand change| Hub
    Hub -->|SSE via HTTP handler| Client
```

- **HTTP** handles routing, request validation, response and error mapping,
  health checks, the embedded console, and SSE connections.
- **Device service** applies device rules to the current record, coordinates
  concurrent mutations, and publishes committed state changes.
- **Persistence** runs queries and transactions and enforces brand lifecycle
  checks. Brand handlers call the repository directly.
- **Events** fan out state changes and brand catalog notifications to
  subscribers in the same process.

| Path | Contents |
| --- | --- |
| `cmd/api/`, `internal/config/` | Startup, configuration, and shutdown |
| `internal/httpapi/` | HTTP handlers, SSE transport, and embedded console |
| `internal/device/`, `internal/event/` | Device domain, service, and event hub |
| `internal/postgres/`, `migrations/` | Repository, schema, and migration runner |
| `internal/testdb/` | Isolated PostgreSQL fixtures for tests alongside the code |
| `api/`, `docs/`, `.github/workflows/` | OpenAPI contract, technical guide, and CI |

## Key Engineering Decisions

- **Transactions and row-level locks** let updates and deletes evaluate rules
  against the latest committed row. Concurrent PATCH requests to different
  fields can preserve both changes. Brand row locks coordinate reference
  checks with device writes.
- **Context-aware striped locking** bounds the number of in-process locks and
  lets a request cancel while waiting for its device's stripe.
- **Commit-to-event ordering** holds the stripe through commit and enqueue.
  Subscribers can observe successive state changes for the same device in
  commit order within one API process.
- **SSE with bounded channels** fits a one-way notification feed. A cap of 128
  subscribers and a 32-event buffer per subscriber bound memory use. The hub
  disconnects slow consumers whose buffers fill so writes can continue.
- **Transactional brand creation** keeps a failed device insert from leaving
  a new brand behind. A unique index on active names lets concurrent creates
  converge on one brand.
- **Cursor pagination** uses `(created_at, id)` as a stable tie-broken boundary.
  It avoids scanning past an offset, and subsequent pages can use the boundary
  even if the corresponding row has been deleted.
- **Soft deletion** retains stored rows and references for inspection while
  removing the records from the active catalog.

## API Reference

See the [OpenAPI specification](api/openapi.yaml) for request and response
schemas, status codes, and SSE frames.

| Method | Path | Operation |
| --- | --- | --- |
| GET, POST | `/devices` | List devices or create one |
| GET, PUT, PATCH, DELETE | `/devices/{id}` | Read, replace, update, or soft-delete a device by UUID |
| GET | `/devices/events` | Stream device state changes and brand catalog updates |
| GET, POST | `/brands` | List brands or create one |
| GET, PUT, PATCH, DELETE | `/brands/{id}` | Read, rename, or soft-delete a brand by numeric ID |
| GET | `/health/live`, `/health/ready` | Check process liveness and database connectivity |

## Testing and Verification

Use Go 1.25 or later for local commands. Docker and CI use Go 1.27.5.
The race detector also requires CGO and a C compiler.

Run the unit tests with the database setting unset.

```sh
env -u TEST_DATABASE_URL go test -count=1 ./...
```

PostgreSQL-backed tests cover migrations, repository concurrency and queries,
and HTTP and SSE behavior with real commits. They skip when
`TEST_DATABASE_URL` is unset. The database name must end in `_test`, and the
test user must be able to create schemas. Tests apply migrations in isolated
schemas and drop those schemas at cleanup.

Start a disposable database on port 55432 and check its readiness.

```sh
docker run --rm -d --name devices-db-test -p 127.0.0.1:55432:5432 \
  -e POSTGRES_DB=devices_test -e POSTGRES_PASSWORD=devices postgres:17.12-alpine3.25
docker exec devices-db-test pg_isready -h 127.0.0.1 -U postgres -d devices_test
```

Repeat the readiness command if PostgreSQL is still starting. Then run the full
suite, race detector, and coverage with the test database enabled.

```sh
export TEST_DATABASE_URL='postgres://postgres:devices@127.0.0.1:55432/devices_test?sslmode=disable'
go test -count=1 ./...
go test -race -cover -count=1 ./...
go test -coverprofile=coverage.out -count=1 ./...
go tool cover -func=coverage.out

docker stop devices-db-test
unset TEST_DATABASE_URL
```

Run build and static checks from the repository root.

```sh
test -z "$(gofmt -l cmd internal migrations)"
go vet ./...
go build ./...
docker compose config --quiet
```

[CI](.github/workflows/ci.yaml) runs these static checks and builds, and runs
the full suite with the race detector and coverage against PostgreSQL.

## Known Limitations and Future Improvements

- **Delivery and scaling.** SSE is best-effort and local to one API instance.
  A process crash after commit can lose an event, and reconnecting clients
  should refetch current devices and brands because the stream has no replay.
  A transactional outbox and a shared transport could support durable,
  cross-instance delivery.
- **Access control.** The API has no authentication or authorization. Compose
  binds it to loopback for local use. A shared deployment would need access
  control and should disable the database demo.
- **Search.** Full-text search computes a document from the joined device and
  brand names at query time. At larger volumes, an indexed search projection
  could reduce query cost while accounting for brand renames.

## Additional Documentation

- [Technical guide](docs/technical-guide.md) for configuration, browser demos,
  persistence, concurrency, and event semantics.
- [Production evolution notes](IMPROVEMENTS.md) for potential extensions.
