# Operational runbook

## Health and readiness

- `GET /health/live` returns `200` while the process is alive. It does not
  depend on PostgreSQL.
- API `GET /health/ready` verifies PostgreSQL connectivity and delivery
  schema availability.
- Worker `GET /health/ready` on `:8081` verifies PostgreSQL and the
  claim query path.
- `GET /metrics` requires `RELAYFORGE_METRICS_TOKEN` when configured.

## Key signals

- `relayforge_queue_depth` and `relayforge_queue_oldest_age_seconds`:
  growing values mean workers are not keeping up.
- `relayforge_delivery_attempts_total{state="dead_lettered"}`:
  permanent failures; inspect attempt `error_code` and `response_excerpt`.
- `relayforge_retries_scheduled_total`: retry pressure.
- `relayforge_worker_in_flight`: bounded by worker concurrency.
- `relayforge_http_requests_total{status_class="5xx"}`: API errors.

Logs are JSON by default. Correlate with `request_id`, `trace_id`,
`span_id`, `event_id`, `delivery_id` and `attempt` fields. Never enable
`RELAYFORGE_TRACING_ENABLED` without understanding that spans are written
to stdout.

## Common actions

### Queue growth

1. Confirm workers are healthy and `worker_in_flight` is near concurrency.
2. Check receiver latency and `5xx`/timeout attempt codes.
3. Check database connection saturation and lock contention.
4. Scale worker replicas; do not raise concurrency beyond configured bounds
   without measurement.

### Dead-lettered deliveries

Inspect `GET /v1/deliveries/{id}/attempts` with a tenant-scoped key. Fix the
receiver, then use `POST /v1/deliveries/{id}/replay`. Replay creates a new
generation and preserves all prior attempts.

### Stale workers

A lease is a fencing token. If a worker is killed after claiming, recovery
marks its unfinished attempt `lease_expired` and requeues the delivery. A
late finalization from the old worker is rejected. Duplicate receiver hits
are expected under at-least-once delivery; receivers must deduplicate by
delivery ID.

### Database incident

Stop writes by scaling API/worker to zero if data integrity is uncertain.
Restore from backup with point-in-time recovery, verify migrations and
replayed history, then restart with `migrate` before `api`/`worker`.

## Shutdown

Send SIGTERM. Claims stop, in-flight requests finish within
`RELAYFORGE_SHUTDOWN_TIMEOUT`, and remaining outbound requests are
cancelled after the grace period. Uncertain deliveries are left for lease
recovery rather than marked successful.

## Known operational gaps

- No event/attempt retention or destructive cleanup is implemented.
- No OTLP collector, dashboard or alerting rules are bundled.
- The application does not terminate TLS; use a trusted reverse proxy.
