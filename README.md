# Devices API

A Go REST API backed by PostgreSQL for managing devices and brands. Clients can subscribe to device state changes and brand catalog updates through Server-Sent Events (SSE).

## Quick start

With Docker Compose installed, run the following from the repository root.

```sh
docker compose up --build
```

Open the [Device Console](http://localhost:8080/demo/) to try the API, or check readiness from a terminal.

```sh
curl -fsS http://localhost:8080/health/ready
```

Open the **Database** tab to inspect paginated device and brand rows, including soft-deleted records and UTC timestamps. The server reads PostgreSQL directly. Local Compose enables this read-only page. Outside Compose, set `ENABLE_DATABASE_DEMO=true` to enable it on a private demo instance.

To stop the stack and keep local data, run `docker compose down`.

## Endpoints

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/devices` | List devices with cursor pagination, filters, and full-text search |
| `POST` | `/devices` | Create a device |
| `GET` | `/devices/{id}` | Get a device |
| `PUT`, `PATCH` | `/devices/{id}` | Replace or partially update a device |
| `DELETE` | `/devices/{id}` | Soft-delete a device |
| `GET` | `/devices/events` | Stream device state changes and brand updates via SSE |
| `GET`, `POST` | `/brands` | List or create brands |
| `GET` | `/brands/{id}` | Get a brand |
| `PUT`, `PATCH` | `/brands/{id}` | Rename a brand |
| `DELETE` | `/brands/{id}` | Soft-delete a brand with no active device references |
| `GET` | `/health/live` | Check whether the API is running |
| `GET` | `/health/ready` | Check database connectivity |

## Create a device

In the Device Console, open **New device**. Choose an existing brand, or type a name in **Or new brand** to create the brand together with the device. The new brand appears in the device form and inventory filters. **Load test data** populates both the catalog and inventory with sample data.

For example, on an empty database a single request creates the brand and the device:

```sh
curl -fsS http://localhost:8080/devices -H 'Content-Type: application/json' \
  -d '{"name":"Router A","brand":"Acme","state":"available"}'
```

`POST /devices` reuses the active brand with the requested name or creates it in the same transaction. If the device cannot be created, no brand is left behind. A newly created brand is announced with a `brands.changed` event after commit. A soft-deleted brand is never resurrected: its name gets a new record. `PUT` and `PATCH` on a device still require an active brand name from `GET /brands`. A valid write with an unknown or deleted brand name returns `422 Unprocessable Entity` with code `unknown_device_brand`.

Select an existing brand in **Brands** to rename it or delete it. A brand linked to an in-use device cannot be renamed, but renaming a brand to its current name returns `202 Accepted` with an empty body and changes nothing. Active device references block brand deletion. A soft-deleted device keeps its brand ID, and the brand can be soft-deleted once no active device references it.

Use **Concurrency test** in the Device Console to send simultaneous requests against a new test device. It shows each outcome and checks the final state. Test records remain available for inspection.

## List and search devices

`GET /devices` returns the first 20 active devices, newest first. Set `limit` to 1–100 to choose a page size. To retrieve the full inventory, pass each response's `nextCursor` as `cursor` with the same filters and search until `nextCursor` is absent. Responses omit the exact total.

Use `q` for case-insensitive full-text search across device and brand names. All search words must match across the two names. For example, `GET /devices?q=Acme+router&state=available&limit=10` searches for available devices containing both words. The Device Console uses the same search and cursor API.

## Documentation

- [OpenAPI contract](api/openapi.yaml)
- [Technical guide](docs/technical-guide.md) covering API behavior, demos, persistence, event delivery, technical decisions, verification and acceptance criteria.
