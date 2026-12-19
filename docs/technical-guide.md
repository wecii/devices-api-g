# Devices API Technical Guide

See the [README](../README.md) to start the API.

## Local configuration

Compose accepts `API_PORT` and `LOG_LEVEL` through the shell or a copy of [.env.example](../.env.example) named `.env`. Its bundled database credentials are for local use. For running the binary directly, set `DATABASE_URL` to a PostgreSQL DSN, then run `go run ./cmd/api migrate` followed by `go run ./cmd/api`. Direct runs default to `HTTP_ADDR=:8080` and `LOG_LEVEL=INFO`. Use Go 1.25 or later for local builds.

`docker compose down` stops the stack and preserves the named database volume. `docker compose down -v` permanently deletes the local database volume and its contents. The consolidated version 1 migration requires an empty database if the previous schema was already applied.

## HTTP API

See [OpenAPI 3.1](../api/openapi.yaml) for request and response schemas.

| Method | Path | Result |
|---|---|---|
| POST | `/devices` | Create, 201 with `Location` |
| GET | `/devices` | List with `brand`, `state`, `limit` and `offset`, 200 |
| GET | `/devices/{id}` | Read, 200 |
| PUT | `/devices/{id}` | Replace all mutable fields, 200 |
| PATCH | `/devices/{id}` | Change supplied mutable fields, 200 |
| DELETE | `/devices/{id}` | Soft delete, 204 |
| GET | `/devices/events` | Stream device state changes and brand catalog updates, 200 |
| GET | `/health/live` | Process liveness, 200 |
| GET | `/health/ready` | Database readiness, 200 or 503 |

The resource has a generated UUID and a database-assigned UTC creation timestamp. Both are immutable. POST and PUT require `name`, `brand` and `state`. PATCH requires at least one of those fields. The API rejects duplicate keys, unknown fields, explicit nulls and bodies over 16 KiB. Names and brands are trimmed, limited to 255 Unicode characters after trimming, and may repeat. The brand filter matches the stored string exactly and case-sensitively. Both filters can be combined.

`GET /devices` returns an object with `items`, `total`, `limit` and `offset`. The limit defaults to 20 and accepts 1–100. The offset defaults to 0 and accepts non-negative 64-bit integers. Invalid, empty or repeated parameters return 400. For example, `GET /devices?brand=Acme&state=available&limit=10&offset=20` skips the first 20 matching devices and returns up to 10, newest first by `created_at DESC, id DESC`. The filtered total includes all matching devices before pagination. Out-of-range offsets return an empty `items` array and the same filtered total.

States are `available`, `in-use` and `inactive`. Every state transition is allowed. Changing name or brand while the persisted state is `in-use` rejects the entire update with 409, even when the same request would leave that state. Resubmitting the same normalized values is allowed. Deleting a device in `in-use` also returns 409. A successful DELETE sets the nullable `deleted_at` timestamp and retains the row. Lists and totals exclude soft-deleted devices. GET by ID, PUT, PATCH and repeated DELETE return 404 for a soft-deleted device.

### Brands

| Method | Path | Result |
| --- | --- | --- |
| GET | `/brands` | List brands by name |
| POST | `/brands` | Create a brand from `{"name":"Acme"}` |
| GET | `/brands/{id}` | Get a brand by its numeric ID |
| PUT, PATCH | `/brands/{id}` | Rename a brand with `{"name":"New name"}` |
| DELETE | `/brands/{id}` | Delete a brand if no device references it |

A brand rename updates the name displayed by all linked devices. PUT and PATCH on a brand return `409 Conflict` with code `brand_in_use` while any active device linked to that brand is in use. Device writes still accept a brand name and create the brand if it does not exist. Duplicate brand names and attempts to delete brands referenced by active or soft-deleted devices return `409 Conflict`.

## Browser demo

Open [Device Console](http://localhost:8080/demo/) after starting Compose. The console is served by the API and uses the same PostgreSQL data as the REST endpoints.

1. On an empty database, select **Load test data** to populate the brand choices. Then select **New device** and create an available device. Use **Inventory** to filter by exact brand, state, or both. Change **Per page** and use **Previous** or **Next** to navigate results. Open a row or paste its UUID into **Find by UUID** to issue a GET.
2. With **State events** showing **Live**, set the device state to **In use** and select **Save (PATCH)**. The state transition appears in the stream. Open the PATCH entry in **API activity** to inspect its payload and response.
3. Try changing the brand or deleting the in-use device. The API returns 409 and the activity panel shows the error. Cancel the unsaved edit and reopen the device before making a state-only change.
4. Set the state back to **Available** using **Replace (PUT)**, then delete the device. **Check health** calls the liveness and readiness endpoints and records both results in **API activity**.

To try the brand refresh, open an available device on a brand with no in-use devices and edit its name without saving. Find the brand ID with `GET /brands`, then rename it with `PATCH /brands/{id}`. With the stream connected, the new brand name appears in the inventory, filter choices and open form. The edited device name stays in the form.

## Terminal demo

Open the stream in one terminal:

```sh
curl -N http://localhost:8080/devices/events
```

In a second terminal, run the following with `curl` and `jq`:

```sh
base=http://localhost:8080/devices
id=$(curl -fsS -X POST "$base" -H 'Content-Type: application/json' \
  -d '{"name":"Router A","brand":"Acme","state":"available"}' | jq -er .id)
curl -i -X PATCH "$base/$id" -H 'Content-Type: application/json' -d '{"state":"in-use"}'
curl -i -X PATCH "$base/$id" -H 'Content-Type: application/json' -d '{"brand":"Other"}'
curl -i -X DELETE "$base/$id"
curl -fsS "$base?brand=Acme&state=in-use"
curl -i -X PATCH "$base/$id" -H 'Content-Type: application/json' -d '{"state":"available"}'
curl -i -X DELETE "$base/$id"
```

The first PATCH emits a frame like this:

```text
event: device.state.changed
data: {"deviceId":"550e8400-e29b-41d4-a716-446655440000","previousState":"available","newState":"in-use"}

```

The brand PATCH and first DELETE return 409. The next PATCH emits the reverse transition. The final DELETE returns 204. Device creation, deletion, name-only or brand-only device updates, no-op device updates and failed device mutations produce no state events.

Successful creation, renaming and deletion through the brand endpoints emit this frame after the write commits. Refresh `GET /brands` and any device views that show brand names.

```text
event: brands.changed
data: {}

```

## Persistence and delivery

HTTP handlers decode requests and delegate business rules to the device service. The PostgreSQL repository locks the current row with `SELECT ... FOR UPDATE` inside a READ COMMITTED transaction. PATCH merges into the locked row, so concurrent writes to different fields preserve both changes. The service holds a per-device mutex stripe through commit and enqueue to preserve same-device event order within one API process.

Delivery is best-effort with one API instance. The server sends heartbeat comments every 20 seconds, caps subscriptions at 128 and disconnects a subscriber whose 32-event buffer fills. Clients can reconnect and fetch the current device list and brand catalog. There is no replay, global ordering or atomic list-and-subscribe operation. A crash between commit and enqueue can lose an event. A connection failure during commit can leave the outcome uncertain. Use GET to confirm state before retrying a mutation. Direct database writes and additional API instances are outside the event ordering guarantee.

The local API binds to loopback in Compose. The service has no authentication. Potential extensions include access control, cursor pagination, a transactional outbox for durable delivery, and metrics for database and subscription health.

## Verification

Use a disposable PostgreSQL database for integration tests. The database name must end in `_test`. Tests create and clean up isolated schemas. The command below starts a dedicated database. Adjust port 55432 if it is in use.

```sh
docker run --rm -d --name devices-db-test -p 127.0.0.1:55432:5432 \
  -e POSTGRES_DB=devices_test -e POSTGRES_PASSWORD=devices postgres:17.12-alpine3.25
docker exec devices-db-test pg_isready -h 127.0.0.1 -U postgres -d devices_test

go vet ./...
go build ./...
TEST_DATABASE_URL='postgres://postgres:devices@127.0.0.1:55432/devices_test?sslmode=disable' \
  go test -race -cover -count=1 ./...
docker stop devices-db-test
```

Run the readiness command again if PostgreSQL is still starting. Without `TEST_DATABASE_URL`, tests requiring PostgreSQL are skipped.

## Acceptance criteria

| Expected behavior | How to verify |
| --- | --- |
| Clients can create, read, replace, partially update and soft-delete devices. The API assigns the ID and creation timestamp, keeps both immutable and rejects invalid requests. | `TestDeviceREST`, `TestInvalidRequests` and the [database schema](../migrations/001_create_devices.sql) |
| The device list supports brand and state filters, returns the filtered total before pagination and excludes soft-deleted devices. | `TestDevicePagination` and `TestListFiltersAndPagination` |
| Clients can manage brands. Renames appear on linked devices once none are in use. Referenced brands cannot be deleted. | `TestBrandREST` and `TestBrandRepository` |
| An in-use device can change state. Attempts to change its name or brand or to delete it return 409. Concurrent mutations apply these rules to the latest committed row. | `TestApply`, `TestConcurrentMutations`, `TestUpdateReadsCommittedLockedRow` and `TestSoftDeleteWaitsForLockedRow` |
| SSE subscribers receive committed state changes in per-device order within one API process. Failed mutations and updates that leave the state unchanged emit no state event. | `TestPublishOnlyAfterCommitInDeviceOrder`, `TestSSECommittedChanges` and `TestConcurrentCommittedEventChain` |
| Compose runs migrations before starting the API, runs the API as a non-root user and preserves data across restarts. Readiness reports database outages. | [Compose configuration](../compose.yaml), [Dockerfile](../Dockerfile), `TestReadinessAndLiveness` and the startup steps in the [README](../README.md) |
| The project builds, passes vet and passes unit and PostgreSQL integration tests with the race detector. | Commands in [Verification](#verification) |
| Successful brand endpoint mutations notify SSE subscribers after commit, so clients can refresh brand choices and device views. | `TestBrandMutationsNotifySSESubscribers` and the [browser demo](#browser-demo) |
| A new user can start the API, find the request and response schemas and try an SSE subscription. | [README](../README.md), [OpenAPI contract](../api/openapi.yaml) and [terminal demo](#terminal-demo) |

## How the API works and why

### Request handling

The API uses Go's standard `net/http` package for routing and streaming. HTTP handlers parse requests and write responses, the device service applies business rules, and the PostgreSQL repository manages queries and transactions. These boundaries let tests exercise device rules directly and check database behavior against PostgreSQL. [HTTP handlers](../internal/httpapi/handlers.go) · [Device service](../internal/device/service.go) · [PostgreSQL repository](../internal/postgres/device_repository.go)

PUT requires all mutable fields and replaces them. PATCH changes only the fields supplied. Both operations reject duplicate JSON keys and explicit nulls. The application generates the device UUID and PostgreSQL assigns its creation timestamp. Both fields stay fixed after creation. [Request decoder](../internal/httpapi/dto.go) · [OpenAPI contract](../api/openapi.yaml)

### Storage and concurrent updates

The repository uses pgx for connection pooling and transactions, with SQL kept in the repository. Each device references a shared brand row through an indexed foreign key. Partial indexes support state filtering and newest-first listing for devices that have not been deleted. [Database schema](../migrations/001_create_devices.sql) · [PostgreSQL repository](../internal/postgres/device_repository.go)

Before updating or deleting a device, the repository locks its row and checks the current state. If another request has just moved the device to `in-use`, an attempted rename or deletion sees that state and returns 409. PATCH also merges its fields into the locked row, so concurrent updates to different fields can both take effect. Device writes that enter `in-use` and brand renames lock the same brand row so the rename checks the committed device state. [PostgreSQL repository](../internal/postgres/device_repository.go)

Deleting a device sets `deleted_at`. The row stays in the database and is excluded from device lookups, mutations and lists. Each list request reads the filtered count and page from the same database snapshot. Results can shift between page requests when devices are added, updated or deleted. [PostgreSQL repository](../internal/postgres/device_repository.go)

### Device and brand notifications

SSE lets the server push device state changes and brand catalog updates over HTTP. The service queues an event only after PostgreSQL commits the change. It serializes commit and enqueue for each device so subscribers receive that device's events in commit order within one API process. Bounded buffers and write deadlines keep slow subscribers from holding up device writes. See [persistence and delivery](#persistence-and-delivery) for the delivery guarantees. [Device service](../internal/device/service.go) · [SSE handler](../internal/httpapi/events.go) · [Event hub](../internal/event/hub.go)

### Startup and testing

Compose starts PostgreSQL, waits for it to report healthy, runs versioned migrations and then starts the API. Liveness checks whether the API process responds. Readiness checks whether it can reach PostgreSQL, so a database outage can make readiness fail while liveness still succeeds. [Compose configuration](../compose.yaml) · [Migration runner](../migrations/migrate.go) · [Health handlers](../internal/httpapi/lifecycle.go)

The API serves the browser console from the same origin as its REST and SSE endpoints, so the console exercises the same routes as other clients. Integration tests use PostgreSQL to check lock waits, rollbacks and commit failures. The Go race detector checks concurrent code such as subscription management. [Console assets](../internal/httpapi/demo/)
