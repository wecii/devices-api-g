# Devices API Technical Guide

See the [README](../README.md) to start the API.

## Local configuration

Compose accepts `API_PORT` and `LOG_LEVEL` through the shell or a copy of [.env.example](../.env.example) named `.env`. Its bundled database credentials are for local use. For running the binary directly, set `DATABASE_URL` to a PostgreSQL DSN, then run `go run ./cmd/api migrate` followed by `go run ./cmd/api`. Direct runs default to `HTTP_ADDR=:8080` and `LOG_LEVEL=INFO`. Use Go 1.25 or later for local builds.

`docker compose down` stops the stack and preserves the named database volume. `docker compose down -v` permanently deletes the local database volume and its contents. The single version 1 migration initializes the complete schema on a fresh database. Databases initialized with an earlier development schema require a fresh volume.

## HTTP API

See [OpenAPI 3.1](../api/openapi.yaml) for request and response schemas.

| Method | Path | Result |
|---|---|---|
| POST | `/devices` | Create, 201 with `Location` |
| GET | `/devices` | List with `brand`, `state`, `q`, `limit` and `cursor`, 200 |
| GET | `/devices/{id}` | Read, 200 |
| PUT | `/devices/{id}` | Replace all mutable fields, 200 |
| PATCH | `/devices/{id}` | Change supplied mutable fields, 200 |
| DELETE | `/devices/{id}` | Soft delete, 204 |
| GET | `/devices/events` | Stream device state changes and brand catalog updates, 200 |
| GET | `/health/live` | Process liveness, 200 |
| GET | `/health/ready` | Database readiness, 200 or 503 |

The resource has a generated UUID and a database-assigned UTC creation timestamp. Both are immutable. POST and PUT require `name`, `brand` and `state`. PATCH requires at least one of those fields. The API rejects duplicate keys, unknown fields, explicit nulls and bodies over 16 KiB. Device names and brand names are trimmed and limited to 255 Unicode characters after trimming. Multiple devices can share the same name or brand. The brand filter matches the stored string exactly and case-sensitively. Repeat `brand` or `state` to match any value in that filter. When both filters are present a device must match both. For example, `GET /devices?brand=Acme&brand=Other&state=available&state=in-use` lists available or in-use devices from either brand.

Use `q` to search the device name and brand name together. PostgreSQL full-text search with the `simple` configuration matches words case-insensitively, requires all search terms, and keeps the newest-first order. Terms can match in different fields. For example, `q=Acme+router` can match brand Acme and device name Router A. Search combines with brand and state filters. The API trims `q` and accepts 1–255 characters.

#### Cursor pagination

Omit `cursor` or pass `cursor=start` for the first page. Pass the returned `nextCursor` as `cursor` on the next request and keep the same search and filters. The default page size is 20, with an accepted range of 1–100. The response contains `items` and `limit`, plus `nextCursor` when more items follow. Stop when `nextCursor` is absent.

```sh
base=http://localhost:8080/devices
page=$(curl -fsS "$base?q=Acme+router&state=available&limit=20")
cursor=$(printf '%s\n' "$page" | jq -r '.nextCursor // empty')
if [ -n "$cursor" ]; then
  curl -fsS "$base?q=Acme+router&state=available&limit=20&cursor=$cursor"
fi
```

Treat the cursor as opaque. The API returns `400` for malformed cursors, changed search or filter values, or unsupported parameters such as `offset`. Filter order and repeated values do not affect cursor validity.

Each page uses the last item's `(created_at, id)` as an exclusive boundary in descending order. The UUID breaks ties between equal timestamps. Inserts ahead of the boundary stay out of subsequent pages, and the boundary still works if its row is deleted. Each request reads current data, so deletions and changes to filtered fields can affect later pages.

States are `available`, `in-use` and `inactive`. Every state transition is allowed. Changing name or brand while the persisted state is `in-use` rejects the entire update with 409, even when the same request would leave that state. Resubmitting the same normalized values is allowed. Deleting a device in `in-use` also returns 409. A successful DELETE sets the nullable `deleted_at` timestamp and retains the row. Lists exclude soft-deleted devices. GET by ID, PUT, PATCH and repeated DELETE return 404 for a soft-deleted device.

### Brands

| Method | Path | Result |
| --- | --- | --- |
| GET | `/brands` | List brands by name |
| POST | `/brands` | Create a brand from `{"name":"Acme"}` |
| GET | `/brands/{id}` | Get a brand by its numeric ID |
| PUT, PATCH | `/brands/{id}` | Rename a brand with `{"name":"New name"}` |
| DELETE | `/brands/{id}` | Soft-delete a brand if no active device references it |

A brand rename updates the name displayed by all linked devices. PUT and PATCH on a brand return `409 Conflict` with code `brand_in_use` when they would actually rename a brand linked to an in-use device. A request whose normalized name equals the stored name returns `204 No Content` with an empty body, even for an in-use brand. The request completes synchronously as a no-op. It performs no UPDATE, leaves `updated_at` unchanged, publishes no event and queues no work. `POST /devices` reuses the active brand with the requested name or creates it in the same transaction, so a separate `POST /brands` is optional. Device `PUT` and `PATCH` also create a missing brand in the device transaction when domain rules allow the change. Reusing a soft-deleted name creates a new brand ID. A newly created brand produces a `brands.changed` notification after commit. Duplicate active brand names and attempts to delete brands referenced by active devices return `409 Conflict`. Deletion sets `deleted_at` and retains the row. Deleted brands are excluded from lists and return 404 on subsequent reads or mutations. The name can be reused by creating a new brand with a new ID.

## Browser demo

Open [Device Console](http://localhost:8080/demo/) after starting Compose. The console is served by the API and uses the same PostgreSQL data as the REST endpoints.

1. On an empty database, select **New device**, enter a name, type a brand name in **Or new brand** and click **Create device**. The API creates the brand with the device, and the open device form and inventory filters refresh automatically. You can also select an existing brand. **Load test data** inserts sample devices and lets the API create the sample brands. Use **Search devices** in **Inventory** to search device and brand names, then click **Apply**. You can combine search with exact brand and state filters. Change **Per page** and use **Previous** or **Next** to navigate cursor pages. The console tracks visited cursors for **Previous**, and changing search, filters or page size restarts at the first page. It shows the current page number and how many devices are on that page. Open a row or paste its UUID into **Find by UUID** to issue a GET.
2. In the open device’s details, select **Connect to device** to show only its state events. Once **State events** shows **Live**, set the device state to **In use** and select **Save (PATCH)**. The state transition appears in the stream. Select **Watch all devices** to return to the full feed. Open the PATCH entry in **API activity** to inspect its payload and response.
3. Try changing the brand or deleting the in-use device. The API returns 409 and the activity panel shows the error. Cancel the unsaved edit and reopen the device before making a state-only change.
4. Set the state back to **Available** using **Replace (PUT)**, then delete the device. **Check health** calls the liveness and readiness endpoints and records both results in **API activity**.

To try the brand refresh, open an available device on a brand with no in-use devices and edit its name without saving. Select that brand in **Brands**, enter its new name and click **Save brand**. The new name appears in the inventory, filters and open device form. To check restrictions, try **Save brand** while a linked device is in use or **Delete brand** while an active device still references it. The console displays the API’s `409` response. The edited device name stays in the form.

### Concurrency test

Choose a scenario under **Concurrency test** and click **Run test**. The console prepares an isolated test fixture, sends both requests concurrently, and fetches the final state.

- **Update name and state together** verifies that both PATCH requests succeed and that the final device reflects both changes.
- **Set in use while deleting** accepts either valid order. If the update wins, deletion returns `409`. If deletion wins, the update returns `404`.
- **Delete brand while creating a device** starts with an unused brand. If creation wins, brand deletion returns `409` and both records stay active. If deletion wins, brand deletion returns `204`, the old brand ID returns `404`, and device creation returns `201` with a new active brand record of the same name.

The panel shows the HTTP status, browser-measured elapsed time in milliseconds, and the relevant record details for each request. The timer starts before sending the request and includes reading its response body. **API activity** shows individual HTTP responses. Test records remain in the database for inspection.

## Terminal demo

Open the stream in one terminal:

```sh
curl -N http://localhost:8080/devices/events
```

In a second terminal, run the device requests with `curl` and `jq`. The first request creates the Acme brand if it does not exist:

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

Successful brand creation, renaming and soft deletion emit this frame after the write commits. Refresh `GET /brands` and any device views that show brand names.

```text
event: brands.changed
data: {}

```

## Persistence and delivery

HTTP handlers decode requests and delegate business rules to the device service. For device updates and deletes, the PostgreSQL repository locks the active device row with `FOR NO KEY UPDATE`, then locks its current brand row with `FOR SHARE`, inside a READ COMMITTED transaction. It reads the device and brand name after acquiring both locks. Brand rename and delete take `FOR UPDATE` on the active brand row before checking device references for a change. PATCH merges into the locked row, so concurrent writes to different fields preserve both changes. The service holds a per-device stripe, one of 64 binary semaphores built from buffered channels, through commit and enqueue to preserve same-device event order within one API process. Waiting for a stripe honors the request context. If the deadline expires there, the request returns HTTP 503 with code `request_timeout` without touching the repository.

Delivery is best-effort with one API instance. The server sends heartbeat comments every 20 seconds, caps subscriptions at 128 and disconnects a subscriber whose 32-event buffer fills. Clients can reconnect and fetch the current device list and brand catalog. There is no replay, global ordering or atomic list-and-subscribe operation. A crash between commit and enqueue can lose an event. A connection failure during commit can leave the outcome uncertain. Use GET to confirm state before retrying a mutation. Direct database writes and additional API instances are outside the event ordering guarantee.

The local API binds to loopback in Compose. The service has no authentication. Potential extensions include access control, a transactional outbox for durable delivery, and metrics for database and subscription health.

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

Run the readiness command again if PostgreSQL is still starting. Without `TEST_DATABASE_URL`, tests requiring PostgreSQL are skipped. The [CI workflow](../.github/workflows/ci.yaml) provisions a dedicated test database and runs the integration tests alongside the unit tests.

## Acceptance criteria

| Expected behavior | How to verify |
| --- | --- |
| Clients can create, read, replace, partially update and soft-delete devices. The API assigns the ID and creation timestamp, keeps both immutable and rejects invalid requests. | `TestDeviceREST`, `TestInvalidRequests` and the [database schema](../migrations/001_create_devices.sql) |
| The device list supports brand and state filters, full-text search and cursor pagination. Soft-deleted devices are excluded. | `TestDevicePagination` and `TestListFiltersAndPagination` |
| Clients can manage brands. Renames appear on linked devices once none are in use. Active device references block brand deletion. | `TestBrandREST` and `TestBrandRepository` |
| `POST /devices` reuses an active brand or creates it in the same transaction. Concurrent creates make one brand and publish one `brands.changed` event, a failed create leaves no brand, and a soft-deleted brand is never resurrected. | `TestDeviceCreateCreatesMissingBrand`, `TestConcurrentDeviceCreatesShareOneNewBrand`, `TestCreateMakesBrandOnlyWhenMissing`, `TestCreateFailureRollsBackNewBrand`, `TestConcurrentCreatesOfUnknownBrandCreateOneBrand`, `TestDeviceCreateRacesBrandRenameAndDelete`, `TestDeviceCreateAfterBrandDeletedWhileWaitingUsesNewBrand`, `TestDeviceWriteCommitFailureRollsBackBrandAndEmitsNoEvent` and the [browser demo](#browser-demo) |
| Device `PUT` and `PATCH` reuse an active brand or create it transactionally when the change is allowed. | `TestBrandREST`, `TestDeviceUpdateCreatesMissingBrand` and `TestConcurrentDeviceUpdatesShareOneNewBrand` |
| Renaming a brand to its current name returns 204 with an empty body, writes nothing and publishes no event, even for an in-use brand. A real rename of an in-use brand returns 409. | `TestBrandSameNameUpdateIsNoOp` and `TestBrandREST` |
| Waiting for a device lock honors cancellation and deadlines without reaching the repository or leaking lock tokens. | `TestStripeLockHonorsContext`, `TestStripeLockRejectsCanceledContextBeforeRepository` and `TestCanceledWaiterDoesNotBreakQueuedPublicationOrder` |
| An in-use device can change state. Attempts to change its name or brand or to delete it return 409. Concurrent mutations apply these rules to the latest committed row. | `TestApply`, `TestConcurrentMutations`, `TestUpdateReadsCommittedLockedRow` and `TestSoftDeleteWaitsForLockedRow` |
| SSE subscribers receive committed state changes in per-device order within one API process. Failed mutations and updates that leave the state unchanged emit no state event. | `TestPublishOnlyAfterCommitInDeviceOrder`, `TestSSECommittedChanges` and `TestConcurrentCommittedEventChain` |
| Compose runs migrations before starting the API, runs the API as a non-root user and preserves data across restarts. Readiness reports database outages. | [Compose configuration](../compose.yaml), [Dockerfile](../Dockerfile), `TestReadinessAndLiveness` and the startup steps in the [README](../README.md) |
| The project builds, passes vet and passes unit and PostgreSQL integration tests with the race detector. | Commands in [Verification](#verification) and the [CI workflow](../.github/workflows/ci.yaml) |
| Successful brand endpoint mutations, and device writes that create a brand, notify SSE subscribers after commit, so clients can refresh brand choices and device views. | `TestBrandMutationsNotifySSESubscribers` and the [browser demo](#browser-demo) |
| A new user can start the API, find the request and response schemas and try an SSE subscription. | [README](../README.md), [OpenAPI contract](../api/openapi.yaml) and [terminal demo](#terminal-demo) |

## How the API works and why

### Request handling

The API uses Go's standard `net/http` package for routing and streaming. HTTP handlers parse requests and write responses, the device service applies business rules, and the PostgreSQL repository manages queries and transactions. These boundaries let tests exercise device rules directly and check database behavior against PostgreSQL. [HTTP handlers](../internal/httpapi/handlers.go) · [Device service](../internal/device/service.go) · [PostgreSQL repository](../internal/postgres/device_repository.go)

PUT requires all mutable fields and replaces them. PATCH changes only the fields supplied. Both operations reject duplicate JSON keys and explicit nulls. The application generates the device UUID and PostgreSQL assigns its creation timestamp. Both fields stay fixed after creation. [Request decoder](../internal/httpapi/dto.go) · [OpenAPI contract](../api/openapi.yaml)

### Storage and concurrent updates

The repository uses pgx for connection pooling and transactions. Each device references a shared brand row through a foreign key. [Database schema](../migrations/001_create_devices.sql)

#### Database entity relationship diagram

```mermaid
erDiagram
    brands ||..o{ devices : "is referenced by"

    brands {
        bigint id PK "Generated identity"
        text name "Required, unique among active brands"
        timestamptz created_at "Required, defaults to now()"
        timestamptz updated_at "Required, defaults to now()"
        timestamptz deleted_at "Nullable, set on soft delete"
    }

    devices {
        uuid id PK
        text name "Required"
        bigint brand_id FK "Required, references brands.id"
        device_state state "available, in-use, inactive"
        timestamptz created_at "Required, defaults to now()"
        timestamptz updated_at "Required, defaults to now()"
        timestamptz deleted_at "Nullable, set on soft delete"
    }

    devices_schema_versions {
        integer version PK "Applied migration version"
    }
```

Each device references exactly one brand. A brand can have zero or more devices. Soft-deleted devices retain their brand references and do not block soft deletion of the brand. The standalone `devices_schema_versions` table records applied migrations. [Initial schema](../migrations/001_create_devices.sql) · [Migration runner](../migrations/migrate.go)

#### Row timestamps

PostgreSQL initializes `created_at` and `updated_at` to the same time when it inserts a brand or device. Repository writes set `updated_at` on actual changes, including soft deletion. A no-op update leaves it unchanged. Renaming a brand updates the brand row's timestamp. Linked device rows retain their own timestamps, while reads display the new brand name. The existing device `createdAt` remains in API responses. Brand timestamps and `updated_at` are stored for database use. [Device repository](../internal/postgres/device_repository.go) · [Brand repository](../internal/postgres/brand_repository.go)

#### Device list indexes and query paths

| Query | Index keys | Purpose |
| --- | --- | --- |
| Active devices, newest first | `(created_at DESC, id DESC)` | Ordered scan and cursor boundary on the active inventory |
| Active devices filtered by brand | `(brand_id, created_at DESC, id DESC)` | Match the brand ID resolved from the brand name and scan that brand's devices in page order |
| Active devices filtered by state | `(state, created_at DESC, id DESC)` | Match a state and scan that state's devices in page order |
| Brand foreign-key lookups | `(brand_id)` | Cover historical references as well as active device references |

The first three indexes are partial and cover rows where `deleted_at IS NULL`. The full `brand_id` index remains available for historical references. When a request combines filters or matches multiple values, PostgreSQL can use the available indexes to narrow the candidates and sort the combined result as needed. [Database schema](../migrations/001_create_devices.sql)

Cursor pages fetch up to `limit + 1` rows to decide whether to return `nextCursor`. They skip the exact count. For search requests, PostgreSQL builds the search vector from the joined device and brand names and compares it with a plain-text query. A rename is reflected on the next request. The existing indexes still support filters and cursor ordering, and the joined search vector is evaluated at query time. [PostgreSQL repository](../internal/postgres/device_repository.go)

Before updating or deleting a device, the repository locks its row and checks the current state. If another request has just moved the device to `in-use`, an attempted rename or deletion sees that state and returns 409. PATCH also merges its fields into the locked row, so concurrent updates to different fields can both take effect. Device writes that enter `in-use` and brand renames lock the same brand row so the rename checks the committed device state. [PostgreSQL repository](../internal/postgres/device_repository.go)

Deleting a device sets `deleted_at`. The row stays in the database and is excluded from device lookups, mutations and lists. [PostgreSQL repository](../internal/postgres/device_repository.go)

### Device and brand notifications

SSE lets the server push device state changes and brand catalog updates over HTTP. The service queues an event only after PostgreSQL commits the change. It serializes commit and enqueue for each device, with a context-aware lock, so subscribers receive that device's events in commit order within one API process. Bounded buffers and write deadlines keep slow subscribers from holding up device writes. See [persistence and delivery](#persistence-and-delivery) for the delivery guarantees. [Device service](../internal/device/service.go) · [SSE handler](../internal/httpapi/events.go) · [Event hub](../internal/event/hub.go)

### Startup and testing

Compose starts PostgreSQL, waits for it to report healthy, runs versioned migrations and then starts the API. Liveness checks whether the API process responds. Readiness checks whether it can reach PostgreSQL, so a database outage can make readiness fail while liveness still succeeds. [Compose configuration](../compose.yaml) · [Migration runner](../migrations/migrate.go) · [Health handlers](../internal/httpapi/lifecycle.go)

The API serves the browser console from the same origin as its REST and SSE endpoints, so the console exercises the same routes as other clients. Integration tests use PostgreSQL to check lock waits, rollbacks and commit failures. The Go race detector checks concurrent code such as subscription management. [Console assets](../internal/httpapi/demo/) · [CI workflow](../.github/workflows/ci.yaml)
