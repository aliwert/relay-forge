# Configuration reference

RelayForge reads configuration once at startup from `RELAYFORGE_*`
environment variables. In local development only, a `.env` file in the
working directory supplies defaults; injected variables always win. When
`RELAYFORGE_ENV=production`, `.env` is ignored.

## Required in production

| Variable                           | Notes                                             |
| ---------------------------------- | ------------------------------------------------- |
| `RELAYFORGE_ENV`                   | Must be `production`.                             |
| `RELAYFORGE_DATABASE_URL`          | PostgreSQL URL; use TLS in production.            |
| `RELAYFORGE_SECRET_ENCRYPTION_KEY` | Base64-encoded 32-byte key for endpoint secrets.  |
| `RELAYFORGE_BOOTSTRAP_TOKEN`       | Protects tenant creation.                         |
| `RELAYFORGE_METRICS_TOKEN`         | Required when metrics are enabled (default true). |

`RELAYFORGE_ALLOW_HTTP_ENDPOINTS` must remain `false` in production. The
service fails fast if any of these checks are violated.

## Operational settings

| Variable                                | Default  | Valid range                                 |
| --------------------------------------- | -------- | ------------------------------------------- |
| `RELAYFORGE_LOG_LEVEL`                  | `info`   | `debug`, `info`, `warn`, `error`            |
| `RELAYFORGE_LOG_FORMAT`                 | `json`   | `json`, `text`                              |
| `RELAYFORGE_HTTP_ADDR`                  | `:8080`  | `host:port`                                 |
| `RELAYFORGE_WORKER_HTTP_ADDR`           | `:8081`  | `host:port`                                 |
| `RELAYFORGE_HTTP_READ_HEADER_TIMEOUT`   | `5s`     | positive; bounded by Go defaults            |
| `RELAYFORGE_HTTP_READ_TIMEOUT`          | `15s`    | positive                                    |
| `RELAYFORGE_HTTP_WRITE_TIMEOUT`         | `15s`    | positive                                    |
| `RELAYFORGE_HTTP_IDLE_TIMEOUT`          | `60s`    | positive                                    |
| `RELAYFORGE_SHUTDOWN_TIMEOUT`           | `15s`    | positive                                    |
| `RELAYFORGE_READINESS_TIMEOUT`          | `2s`     | positive                                    |
| `RELAYFORGE_DATABASE_MAX_CONNS`         | `8`      | `1..1024`                                   |
| `RELAYFORGE_DATABASE_MIN_CONNS`         | `0`      | `0..max_conns`                              |
| `RELAYFORGE_DATABASE_PING_TIMEOUT`      | `3s`     | positive                                    |
| `RELAYFORGE_MAX_EVENT_BODY_BYTES`       | `262144` | `1..16777216`                               |
| `RELAYFORGE_MAX_RESPONSE_EXCERPT_BYTES` | `4096`   | `1..1048576`                                |
| `RELAYFORGE_OUTBOUND_TIMEOUT`           | `10s`    | positive; at most `5m`                      |
| `RELAYFORGE_MAX_ATTEMPTS`               | `12`     | `1..100`                                    |
| `RELAYFORGE_WORKER_CONCURRENCY`         | `16`     | `1..1024`                                   |
| `RELAYFORGE_MAX_ENDPOINTS_PER_TENANT`   | `100`    | `1..10000`                                  |
| `RELAYFORGE_WORKER_LEASE_DURATION`      | `30s`    | greater than outbound timeout; at most `1h` |
| `RELAYFORGE_WORKER_POLL_INTERVAL`       | `250ms`  | at least `10ms`                             |
| `RELAYFORGE_RETRY_BASE_DELAY`           | `1s`     | positive                                    |
| `RELAYFORGE_RETRY_MAX_DELAY`            | `60s`    | at least base delay                         |
| `RELAYFORGE_EVENTS_PER_MINUTE`          | `60`     | `1..1000000`                                |
| `RELAYFORGE_REPLAYS_PER_MINUTE`         | `10`     | `1..100000`                                 |
| `RELAYFORGE_METRICS_ENABLED`            | `true`   | boolean                                     |
| `RELAYFORGE_TRACING_ENABLED`            | `false`  | boolean                                     |

Secrets must be provided by the environment or a secret manager. Never
place real values in `.env.example`, Compose files, logs or traces.
