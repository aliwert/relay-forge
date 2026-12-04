# Production deployment

## Prerequisites

- PostgreSQL 16 with TLS enabled and a database owner account for migrations.
- A 32-byte encryption key for endpoint signing secrets, supplied as base64.
- A bootstrap token for tenant creation and a metrics scrape token.
- A container runtime and the production Compose example in
  `deploy/production/docker-compose.yml`.

## Steps

1. Build the image with stable metadata:

   ```bash
   make docker VERSION=v1.0.0
   ```

2. Export secrets in the deployment environment. Do not write them to
   disk or into Compose files:

   ```bash
   export POSTGRES_PASSWORD=...
   export RELAYFORGE_DATABASE_URL='postgres://relayforge:...@postgres:5432/relayforge?sslmode=require'
   export RELAYFORGE_SECRET_ENCRYPTION_KEY=...
   export RELAYFORGE_BOOTSTRAP_TOKEN=...
   export RELAYFORGE_METRICS_TOKEN=...
   ```

3. Start the stack:

   ```bash
   docker compose -f deploy/production/docker-compose.yml up -d
   ```

   The `migrate` service applies append-only migrations before `api` and
   `worker` start. Both application containers run as UID 65532 with all
   Linux capabilities dropped and a read-only root filesystem.

4. Create the first tenant through the bootstrap-protected API, then store
   the returned API key securely; it is shown only once.

5. Scale API and worker replicas independently. Each worker uses the same
   validated configuration and fences claims with lease tokens; no shared
   in-memory state is required.

## Network exposure

Bind API `:8080` and worker `:8081` to a trusted network or reverse proxy.
Terminate TLS at the proxy. Restrict `/metrics` with the configured token
and a network policy; it is also served on the worker port.

## Data and backups

PostgreSQL is the only source of truth. Back up the database continuously
with point-in-time recovery. Before deleting backups, verify that tenant,
event, delivery, attempt and replay rows can be restored together; foreign
keys and tenant-consistent constraints depend on the complete schema.

Retention and deletion policies are not implemented. Plan archival and
tenant-data deletion procedures before accepting regulated data.
