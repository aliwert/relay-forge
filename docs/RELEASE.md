# Release notes and versioning

## Versioning

RelayForge uses semantic versioning. `internal/build` values are injected
at build time:

- `VERSION` from the git tag or release name.
- `COMMIT` from the git commit.
- `BUILD_TIME` as an RFC3339 UTC timestamp.

`make build` and `make docker` inject these values. `relayforge version`
prints them. CI rejects builds that do not contain commit metadata.

## Release gates

A release requires all of the following on a clean environment:

1. `go mod verify`
2. `gofmt -l .` returns no files
3. `go vet ./...`
4. `go test ./...` with PostgreSQL integration tests enabled
5. `go test -race ./...`
6. Migration upgrade and checksum tests
7. Load and failure-recovery tests (`RELAYFORGE_LOAD_TEST=1`)
8. Dependency vulnerability review (`govulncheck`)
9. Reproducible build with metadata and container image build
10. Fresh-install health checks for API and worker

## Current limitations

- Delivery is at-least-once; receivers must deduplicate by delivery ID.
- No strict ordering guarantee is provided.
- No retention, archival or tenant deletion workflow is implemented.
- Metrics use a stdout OTel exporter by default; no collector is required.
- Kubernetes/Helm, dashboards and alerting are out of scope.
- TLS termination, network ACLs and backup scheduling are deployment
  responsibilities.

## Security gates

Before publishing, confirm the security regression suite passes: prohibited
IPv4/IPv6 destinations, metadata addresses, DNS rebinding, redirect
rejection, proxy bypass attempts, tenant isolation, invalid signatures,
secret rotation, and absence of secrets in logs, spans and metrics.
