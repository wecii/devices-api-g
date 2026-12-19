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

To stop the stack and keep local data, run `docker compose down`.

## Endpoints

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/devices` | List devices with brand and state filters and pagination |
| `POST` | `/devices` | Create a device |
| `GET` | `/devices/{id}` | Get a device |
| `PUT`, `PATCH` | `/devices/{id}` | Replace or partially update a device |
| `DELETE` | `/devices/{id}` | Soft-delete a device |
| `GET` | `/devices/events` | Stream device state changes and brand updates via SSE |
| `GET`, `POST` | `/brands` | List or create brands |
| `GET` | `/brands/{id}` | Get a brand |
| `PUT`, `PATCH` | `/brands/{id}` | Rename a brand |
| `DELETE` | `/brands/{id}` | Delete an unreferenced brand |
| `GET` | `/health/live` | Check whether the API is running |
| `GET` | `/health/ready` | Check database connectivity |

## Documentation

- [OpenAPI contract](api/openapi.yaml)
- [Technical guide](docs/technical-guide.md) covering API behavior, demos, persistence, event delivery, technical decisions, verification and acceptance criteria.
