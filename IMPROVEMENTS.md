# Devices API — Future Improvements & Production Evolution

**Status** — Proposals for future work.  
**Reference** — Devices API Engineering Specification & Implementation Plan v1.0.  
**Purpose** — Describe when, why, and in what order to evolve the system for real workloads while keeping the challenge scope focused.

Update this document and the [Turkish version](IMPROVEMENTS_TR.md) together whenever an improvement changes.

## 1. Baseline approach

The baseline uses Go, `net/http`, PostgreSQL, pgx, transactional row locks, striped locking within a single instance, and a bounded in-process SSE hub. The challenge requires persistent device data, enforcement of domain invariants, and post-commit notifications. Recovery of notifications missed during a disconnect or restart is optional.

Use this document as a future-work reference. Complete and verify the engineering specification's acceptance criteria before selecting proposals for implementation. Inspect the actual code before reporting a proposed improvement as a current limitation.

Tie each proposal to a measurable need, a concrete failure mode, or a new product requirement before adding components such as Kafka, Redis, Kubernetes, or microservices.

## 2. Priorities

| ID | Improvement | Priority | Trigger | Complexity |
|---|---|---|---|---|
| I01 | Authentication and authorization | P1 | Access from an untrusted network | Medium |
| I02 | Resource limits and rate limiting | P1 | External clients or growing traffic | Low to medium |
| I03 | Metrics, tracing, and SLOs | P1 | Production operations | Low to medium |
| I05 | Versioning and conditional updates | P1 | Multiple independent writers | Medium |
| I06 | Idempotency and ambiguous commit handling | P1 | Automatic client retries | Medium |
| I07 | Transactional outbox | P2 | Losing committed events is unacceptable | Medium to high |
| I08 | Multi-instance notification fanout | P2 | Multiple API replicas | Medium to high |
| I09 | Replay and client resynchronization | P2 | Clients need event history after a disconnect | High |
| I10 | Audit trail | P2 | Traceability or compliance requirements | Medium |
| I11 | Database resilience and disaster recovery | P1 | Persistent production data | Medium |
| I12 | Deployment and migration safety | P1 | Releases need to avoid downtime | Medium |
| I13 | Load, resilience, and contract testing | P1 | Production readiness needs verification | Medium |
| I14 | Subscription filtering | P3 | High volume of irrelevant events | Low to medium |
| I15 | Domain lifecycle and soft deletion | P3 | New business rules | Medium |

P1 applies when the corresponding production condition arises. P2 covers new reliability or scaling guarantees. P3 depends on product needs. These priorities apply to future work.

## 3. Security and access control

### I01 — Authentication and authorization

The baseline targets a trusted local environment. External access requires authorization for device changes, deletion, and event subscriptions.

Use an existing identity provider and validate OAuth 2.0 or OIDC access tokens. Model read, write, delete, and subscribe permissions as separate scopes or roles. For JWTs, validate the signature, issuer, audience, and expiration, and support key rotation. Consider an appropriate client credentials flow for service-to-service access. If tenancy is required, include the tenant ID in every database query and event filter as well as in HTTP authorization.

Browser `EventSource` cannot set a custom `Authorization` header. Consider a secure same-origin cookie or a fetch-based streaming client. Keep long-lived tokens out of URL query strings. Define how open streams close when authorization expires or is revoked. Use TLS, restrictive CORS, least-privilege database roles, and CSRF protection when using cookies.

The identity provider adds a dependency and permission management adds complexity. Introduce tenancy when a product requirement calls for it.

**Verification** covers 401 and 403 responses, unauthorized mutations, cross-tenant data and event access, expired tokens, key rotation, and loss of permission on an open stream.

### I02 — Rate limiting and resource protection

The baseline specifies request body limits, subscriber limits, bounded queues, and deadlines. For external traffic, add identity-based request limits, SSE connection quotas, admission control, and database pool saturation controls. Account for long-lived SSE connections separately from ordinary HTTP concurrency. Use 429 with an appropriate `Retry-After` when a client exceeds its limit and 503 for temporary service capacity shortages. Use exponential backoff with jitter for client retries.

A local token bucket may suffice for one instance. Use a gateway or a shared limiter when multiple instances must enforce a global quota. Trust forwarded IP addresses only from a trusted reverse proxy. Make limits configurable and set them through load testing.

**Verification** covers burst traffic, connection floods, slow clients, oversized payloads, and pool exhaustion while ordinary clients continue to work.

## 4. Observability and operations

### I03 — Metrics, tracing, and SLOs

Extend structured logging with Prometheus-compatible metrics and OpenTelemetry instrumentation to identify where failures occur.

| Signal | Example measurements | Purpose |
|---|---|---|
| HTTP | Request rate, error rate, p50/p95/p99 latency | API health |
| PostgreSQL | Query latency, pool wait, active connections | Database bottlenecks |
| Concurrency | Stripe wait, row lock wait, transaction duration | Contention |
| SSE | Active subscribers, queue overflows, disconnect reasons | Fanout health |
| Events | Commit-to-enqueue latency, enqueue failures | Notification pipeline |
| Runtime | Goroutine count, heap, GC | Leaks and resource pressure |
| Outbox, if added | Pending count, age of oldest pending event, retries | Delivery backlog |

Keep high-cardinality values such as device, request, and user IDs out of metric labels. Use them in structured logs or trace attributes as needed, with sensitive data and secrets excluded. Measure SSE stream duration separately from REST request latency. Track event enqueueing separately from client processing.

Candidate starting SLOs include CRUD p95 latency below 200 ms, commit-to-enqueue p95 latency below 100 ms, and 99.9% monthly API availability. Validate these targets against the workload and business needs. Alert on error-budget burn, sustained database saturation, and event backlog. Keep readiness and liveness separate.

**Verification** uses controlled database slowdowns, queue overflows, and other failures to check that the resulting metrics, logs, traces, dashboard, and runbook identify the source.

## 5. API and persistence improvements

### I05 — Optimistic concurrency and versioning

Row locks enforce domain rules. A client that issues a PUT based on a stale GET can still overwrite another client's change.

Add a monotonically increasing `version BIGINT` to devices and increment it in the transaction that changes the device. Return a strong ETag on GET, PUT, and PATCH. Clients send the expected version via `If-Match`. Return 412 for a mismatched version, or 428 for a missing header if conditional requests become mandatory. Keep 409 for domain conflicts. DELETE can also be conditional. Start with opt-in checks if compatibility with existing clients is important.

Keep row locks and domain validation. A no-op update may leave the version unchanged. State events can carry a device version. Name-only updates can also increment that version, so a gap between versions in state events may reflect other edits. Add a separate state sequence if clients need to detect missing state transitions.

**Verification** checks that only one of two concurrent mutations using the same ETag succeeds, stale deletes fail, and conditional requests still enforce domain invariants.

### I06 — Idempotency and ambiguous commits

A client can time out after the database commits. Retrying a POST can create a duplicate device, and retrying a mutation can cause another state transition.

Support `Idempotency-Key`, especially for POST. Scope uniqueness to the authenticated caller or tenant and operation. Persist the request fingerprint, response status, and required response data in the same database transaction. Reusing a key with the same payload returns the original response. Reusing it with a different payload returns a conflict. Use a unique constraint to serialize concurrent duplicates. Set a retention period and cleanup policy, and document that a key can execute again after expiration. Emit a state event only for the first successful mutation that changes state.

Reconcile ambiguous commit outcomes through the idempotency record or a GET. PUT and DELETE are idempotent at the HTTP level, but responses may differ and concurrent changes still matter. Treat automatic PATCH retries as unsafe unless the operation provides explicit guarantees.

**Verification** covers a lost response after commit, concurrent creates with the same key, payload mismatch, rollback, key expiration, and retry after restart.

## 6. Event reliability and horizontal scaling

### I07 — Transactional outbox

The baseline can lose an event if the process exits between database commit and local publish. Preventing loss of committed events would add a reliability guarantee beyond the challenge.

Write the device update and outbox entry in the same PostgreSQL transaction. Include an event ID, device ID, previous and new states, device version or state sequence, occurrence time, and delivery metadata. A rollback discards both writes. After commit, a worker reads pending entries, publishes to a broker or another delivery layer, and marks each published record as delivered.

```mermaid
flowchart LR
  A[Device mutation] --> T[DB transaction]
  T --> D[(Devices)]
  T --> O[(Outbox)]
  O --> W[Relay worker]
  W --> B[Event transport]
  B --> S[SSE gateways]
```

Use bounded batches, retry backoff, leases or claims, recovery for stuck records, and retention. Workers can claim work using `FOR UPDATE SKIP LOCKED`. A lease-based claim can keep a transaction from remaining open during a long network call. A worker crash after publishing and before recording delivery can cause duplicates. Design for at-least-once relay with event ID deduplication.

Per-device ordering requires a sequence and serialization by partition or worker. Parallel `SKIP LOCKED` workers need additional coordination to preserve that order. Define retry limits, alerts, and manual recovery for events that repeatedly fail. The ordering requirements determine whether later events can proceed.

The outbox adds a table, a worker, disk usage, cleanup, and operational work. Replay for disconnected SSE clients requires the additional design in I09.

**Verification** covers process exit after commit, rollback, broker outages, worker crashes after publish, duplicate events, lease expiration, and per-device ordering.

### I08 — Multi-instance fanout

**Current behavior** — When API replicas share a PostgreSQL primary, row locks and transactions protect device updates and brand rules across processes. Striped locking preserves the order between commit and enqueueing into the local SSE hub within one process. Replica A's hub cannot reach SSE clients connected to B. Sticky sessions keep a client on the same replica, but writes from other clients still need shared fanout.

**Local verification** — Two API processes used one PostgreSQL database, with an SSE subscriber connected directly to each process. Creating a brand and changing device state through A emitted `brands.changed` and `device.state.changed` only on A. B returned the latest state on GET and rejected both deleting the in-use device and renaming its brand with 409. Concurrent name and state PATCH requests through different processes persisted both changes.

**First stage** — Use PostgreSQL `LISTEN/NOTIFY` if live, best-effort SSE is sufficient. This uses the existing database and requires moderate implementation effort.

1. Enqueue notifications for state changes and brand creation, renaming, and deletion via `pg_notify` in the **same transaction** as the data write. PostgreSQL delivers notifications after commit and discards them on rollback. Preserve the existing device state event fields. Emit events only for successful writes that change data. Give brand creation an explicit transaction boundary as well.
2. Give every API replica a dedicated, long-lived `LISTEN` connection to the PostgreSQL primary. Forward received notifications sequentially to the local bounded SSE hub. Route the writing replica's events through the same listener and disable direct local publication to avoid duplicates. PostgreSQL delivers notifications in commit order, so forwarding them sequentially preserves per-device order across listening replicas.
3. Reconnect with backoff and reissue `LISTEN` after a disconnect. Close existing SSE sessions or explicitly resynchronize clients during an outage. Wait until the listener is ready before accepting new streams. After reconnecting to SSE, clients fetch current data using `GET /devices` and `GET /brands`. Intermediate transitions during the outage are outside the replay guarantee.
4. Use an SSE-compatible reverse proxy as the single public entry point in place of the fixed Compose host port. Disable proxy buffering and set the idle timeout above the 20-second heartbeat. Budget for each replica's HTTP pool and listener connection. Monitor listener health and PostgreSQL notification queue usage.
5. Start with one replica on the new event path and verify it before adding replicas. During a mixed rollout, writers that still publish locally cannot provide shared fanout.

[PostgreSQL 17 NOTIFY](https://www.postgresql.org/docs/17/sql-notify.html) · [PostgreSQL 17 LISTEN](https://www.postgresql.org/docs/17/sql-listen.html)

**Acceptance tests** — With both streams healthy, subscribers on A and B each receive one event per successful change regardless of which replica handles the write. Concurrent state updates arrive in the same per-device order in both streams. Rollbacks, 409 responses, and no-op updates emit no events. Test listener loss, replica restart, slow subscribers, and GET-based resynchronization after reconnect.

**Durable delivery** — If replay after a disconnect becomes a requirement, design a transactional outbox, durable event log, and cursor under I07 and I09. If a broker is introduced, design gateway broadcast separately from consumer-group load balancing. Per-device ordering suffices.

### I09 — Replay and client resynchronization

Clients can fetch current state after reconnect, but an event can occur between taking a snapshot and subscribing. Clients that need every transition require replay.

Use a durable event log and define SSE `id` and `Last-Event-ID` behavior, cursor ordering, and retention. Use a watermark and buffer live events during the transition from replay so the client sees a continuous sequence. Database sequence allocation can differ from commit order. Use a broker offset or another verified ordered log for commit-ordered cursors. In a partitioned transport, a cursor may represent multiple partition offsets.

If a cursor falls outside retention, signal that resynchronization is required. The client takes a snapshot and continues with a new cursor. Associate the snapshot and cursor with the same consistency boundary. Prefer version-aware GET and reconnect resync when the client needs only current state. Introduce a separate acknowledgement protocol if the client must acknowledge receipt.

**Verification** covers mutations during disconnect, the replay-to-live boundary, expired cursors, duplicate delivery, out-of-order events, and snapshot races.

### I14 — Subscription filtering

Broadcasting every event to every subscriber does work proportional to the subscriber count. Consider subscription filters by device ID, brand, or tenant. Apply authorization before filtering. Define whether a brand filter uses the brand at event time or the current brand. Keep a subscription index and bounded per-client queues. Gaps in a global sequence can be normal on a filtered stream.

**Verification** covers matching and nonmatching events, filter changes, authorization boundaries, high fanout, and slow subscribers.

## 7. Domain and data governance

### I10 — Audit trail

State notifications are best-effort and may omit name or brand changes and deletion. For operational traceability, append an audit record containing actor, action, device ID, timestamp, request correlation ID, and relevant before and after values. Write the audit record in the same transaction as the mutation. Failed authorization attempts can go to a separate security log. Set retention, audit access, redaction, and tamper resistance according to business needs. Preserve audit records when devices are deleted.

**Verification** covers audit entries for updates and deletes, rollback discarding the success audit entry, unauthorized audit access, and retention.

### I15 — Lifecycle, soft deletion, and database invariants

Extend the state transition policy when a product requirement calls for it. The challenge allows transitions between valid states. Each new state or transition rule changes the domain contract. Design soft deletion, restore, retention, and uniqueness together. Exclude soft-deleted devices from default GET and list results, and enforce the deletion restriction for in-use devices on soft deletes.

If other applications write directly to the database, add a second line of defense for immutable `created_at` and rules that depend on old and new state. A PostgreSQL trigger or controlled write procedure can enforce these rules. A CHECK constraint cannot compare the old row. Duplicated policy can drift, so prefer a single authorized writer with restricted database privileges where possible. If triggers are added, test agreement between application and database policies.

## 8. Infrastructure and operational resilience

### I11 — PostgreSQL availability, backup, and recovery

For production data, consider managed PostgreSQL, automated backups, point-in-time recovery, encryption, and an appropriate high-availability topology. Agree on RPO and RTO with the business owner. An RPO of five minutes and an RTO of 30 minutes are candidate targets. Run restore drills to verify recovery. Budget connection pools across all replicas. Reconcile ambiguous transaction outcomes during failover using idempotency where applicable. Add read replicas if the read workload warrants them. Use the primary for read-after-write and domain validation because replicas can lag.

**Verification** covers restore, failover, pool saturation, network interruption, and data integrity.

### I12 — Deployment and migration safety

Docker Compose serves local use. For production, use CI/CD with immutable images, dependency and image scanning, an SBOM, secret management, and a rollback strategy. Run migrations through one authorized job. Use expand-contract migrations by adding compatible schema first, deploying compatible code, backfilling as needed, and dropping obsolete columns in a later release. Measure the effects of large index builds and DDL locks beforehand. Plan application and schema rollbacks separately.

Rolling deployments can interrupt SSE streams. Use graceful draining, bounded shutdown, and jittered reconnects. Document event loss during outages if replay is unavailable. Set load balancer timeouts around the heartbeat interval and disable proxy buffering. Consider Kubernetes if the platform already exists or the replica management requirements justify it.

**Verification** covers old and new application versions on the same schema, migration failures, rolling deployments, rollback, SSE reconnect, and clean startup.

## 9. Verification and performance

### I13 — Risk-based test coverage

The baseline calls for unit tests, HTTP tests, real PostgreSQL integration tests, and race detector runs. Before production, add evidence from the following scenarios.

- **Load tests** cover read-heavy, write-heavy, mixed, and SSE-heavy workloads. Measure contention on one device separately from access to different devices.
- **Soak tests** track long-lived SSE streams, reconnect churn, goroutines, heap, and pool usage.
- **Failure injection** covers database timeouts, connection loss, ambiguous commits, process exit, slow subscribers, and broker outages if a broker is added.
- **Property- and model-based tests** verify domain invariants across randomly generated valid and invalid state transitions and mutations. Check that concurrent histories match allowed serial outcomes.
- **Contract tests** check OpenAPI requests and responses, SSE framing, backwards compatibility, and error codes.
- **Fuzz tests** cover JSON parsing, absent and null PATCH fields, UUIDs, cursors, and filters.
- **Security tests** cover authorization enforcement, tenant isolation, oversized requests, token expiration, and dependency vulnerabilities.

Go's race detector catches memory races. Test logical database races separately using barriers and controlled transactions in place of fixed sleeps. Report Go and database versions, hardware, dataset size, connection count, request mix, and test duration. Support throughput and latency claims with measurements.

Measure first, identify the bottleneck, make a small change, rerun the same workload, and check for correctness regressions. Evaluate caching after confirming a database read bottleneck. Account for invalidation and stale reads with mutable device state, and use authoritative data for domain validation.

## 10. Phased rollout

| Phase | Scope | Entry condition |
|---|---|---|
| 0 — Challenge | Engineering specification baseline | Mandatory criteria and test evidence |
| 1 — Production hardening | Auth, rate limits, metrics, backup, deployment, load tests | External access and operations |
| 2 — API maturity | ETags, idempotency, audit | Data growth, concurrent clients, or retries |
| 3 — Reliability | Outbox, durable transport, deduplication | Losing committed events is unacceptable |
| 4 — Scale | Multi-instance fanout and subscription filtering | A single instance reaches capacity or HA is required |
| 5 — Advanced delivery | Replay, snapshot and cursor consistency, client acknowledgements if needed | Offline clients need event history |

Choose phases based on requirements. HA alone may call for multi-instance fanout without durable replay. Audit or idempotency can move earlier when needed. Preserve the API contract, domain invariants, and test suite throughout.

## 11. Interview discussion

> I intentionally kept the implementation small: a single Go service, PostgreSQL transactions, and an in-process SSE hub. The core challenge is correctness under concurrent mutations and publishing notifications only after a successful commit. The specification does not require recovery of missed notifications, so introducing a durable broker or transactional outbox would add complexity without satisfying an additional mandatory requirement. If this service were exposed to production traffic, I would first harden access control, observability, resource limits, database recovery and deployment. If notification loss became unacceptable, I would introduce a transactional outbox and an appropriate event transport, with explicit ordering, deduplication and replay semantics where required.

Use past tense only for work that has been implemented and verified. Describe the rest as planned work.

| Follow-up question | Answer |
|---|---|
| Why skip Kafka initially? | Replay is optional, and a broker adds operating costs and scope. |
| What if the process crashes after commit? | The baseline can lose the event. An outbox supports durable relay. |
| How would you scale horizontally? | Keep database enforcement and add shared event transport with fanout to every gateway. |
| Does an outbox guarantee exactly-once delivery? | Duplicates are possible, so consumers need idempotency. |
| How do you prevent stale client writes? | Use versions with ETag and `If-Match`, and keep the database transaction. |
| How do you handle a million devices? | Measure the workload, use keyset pagination and suitable indexes, and bound resource usage. |
| How do you demonstrate production readiness? | Use test results, metrics, restore drills, load tests, and failure tests. |

## 12. Agent handoff and delivery

1. Use this document as a reference for future work and preserve the baseline scope.
2. Inspect the implementation before reporting a proposal as a confirmed gap.
3. Add features beyond the challenge only when a concrete requirement justifies them.
4. Summarize the actual limitations and the three to five most relevant improvements in the README.
5. Label implemented, verified, proposed, and out-of-scope work explicitly.
6. Write delivery documentation in English. Publish internal planning material when appropriate.
7. For a selected improvement, define its trigger, acceptance criteria, compatibility, and failure behavior before implementation and verification.

System maturity comes from clear guarantees, controlled failure behavior, measurable performance, and operability. A small solution fits the challenge, and the architecture can evolve as production needs change.
