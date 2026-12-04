# dexd-technitium

External DNS, but for Docker and Technitium.

`dexd-technitium` is a lightweight Go agent that watches your Docker daemon and
automatically creates and removes DNS records in one zone of a **Technitium DNS
Server** for services exposed via Traefik. It talks to Technitium over its HTTP
API and needs nothing else.

It uses TXT ownership records so it can safely share a zone with other DNS
automation, such as external-dns.

## How it works

1. Scans running containers opted in with `dexd.enabled=true`.
2. Extracts hostnames from `traefik.http.routers.<name>.rule: Host(\`...\`)` labels.
3. Creates an **A** or **CNAME** record and a companion **TXT ownership
   record** in the zone for each hostname.
4. Listens for Docker lifecycle events (start/stop/remove) and reconciles on a
   periodic interval. Records are removed when containers disappear and new
   ones appear within seconds.

At startup it logs in (when using a username and password) and lists the zone.
It exits with status 1 if Technitium is unreachable, the credentials are wrong,
or the zone cannot be read.

Changed values are updated in place, so a record never disappears between a
delete and an add. Records are always added without overwriting, so other
records with the same name and type are kept.

### Ownership safety

For every managed record at `foo.example.com`, a TXT record is created at
`<type>-foo.example.com` (for example `a-foo.example.com` or
`cname-foo.example.com`) with an unquoted value:

```text
heritage=dexd-technitium,dexd-technitium/owner=<TXT_OWNER>,dexd-technitium/resource=docker/<container-name>
```

Values stored with surrounding quotes are recognised too. Records created by
`dexd-technitium` also carry the comment `dexd-technitium`. The comment is
informational only; ownership is decided by the TXT record.

Records without a matching ownership TXT are never touched, and unrelated
records are never touched. Deleting our TXT leaves any other TXT at the same
name in place.

Only hostnames inside `TECHNITIUM_ZONE` are managed. Hostnames outside the
zone, the zone apex itself and wildcards are skipped with a warning.

### Conflicts and coexistence with external-dns

Because ownership is recorded per hostname, `dexd-technitium` can share a zone
with external-dns or another `dexd-technitium` instance with a different
`TXT_OWNER`. When a hostname that is desired (or already owned) is in any of
these states, it is a **conflict**:

- more than one A/CNAME record exists for the hostname (desired or owned);
- another writer's ownership TXT (external-dns, or another `dexd-technitium`
  owner) exists at the `a-` / `cname-` key (desired or owned);
- an A/CNAME record exists without our ownership TXT (desired hostnames only);
- containers ask for the hostname as both an A and a CNAME (desired hostnames
  only).

Conflicting hostnames are skipped, a warning is logged on every reconcile, and
they are counted in `dexd_technitium_plan_changes{operation="conflict"}`.
Resolve the conflict in Technitium (or give each writer distinct hostnames) and
the next reconcile picks the hostname up.

## Technitium setup

Create a dedicated user for `dexd-technitium`; don't share one with
external-dns. Give it these permissions:

- **Zones** section: View and Modify.
- The managed zone only: View, Modify and Delete. Delete is needed to remove
  records.

Then either create a non-expiring API token for that user (for example with `/api/user/createToken`) and set
`TECHNITIUM_TOKEN`, or set `TECHNITIUM_USERNAME` and `TECHNITIUM_PASSWORD`.
With a username and password, `dexd-technitium` logs in at startup and logs in
again when the session expires. An API token is preferred.

In a Technitium cluster, point `TECHNITIUM_BASEURL` at the primary node:
secondaries are read-only for zones. If the server's certificate is
self-signed, either trust it in the container or set
`TECHNITIUM_SKIP_TLS_VERIFY=true`.

## Deployment

```bash
# .env
TECHNITIUM_BASEURL=https://dns.example.com
TECHNITIUM_ZONE=example.com
TECHNITIUM_TOKEN=<api-token>
DEFAULT_TARGET=192.0.2.10
```

```bash
docker compose up -d
```

The Compose file mounts the Docker socket read-only.

### Images

Images are published to `ghcr.io/greyrock-labs/dexd-technitium` for `linux/amd64` and
`linux/arm64`, tagged with the exact version (`2.0.0`) and `latest`. Version tags never
change once published, so pin one, ideally with its digest, and let Renovate propose
updates. Version numbers follow semver: a patch release only fixes things or updates
dependencies, a minor release adds features, and a major release may need configuration
changes. Release notes are on the GitHub releases page.

Images are signed with cosign. To verify one:

```bash
cosign verify \
  --key https://raw.githubusercontent.com/greyrock-labs/dexd-technitium/main/cosign.pub \
  ghcr.io/greyrock-labs/dexd-technitium:2.0.0
```

Releases before 2.0.0 were published as `dexd-mikrotik` and wrote to MikroTik
RouterOS; that image is no longer maintained.

## Configuration

| Environment variable         | Default           | Description                                                                                 |
| ---------------------------- | ----------------- | ------------------------------------------------------------------------------------------- |
| `TECHNITIUM_BASEURL`         | **required**      | Technitium web/API base URL, e.g. `https://dns.example.com`                                 |
| `TECHNITIUM_ZONE`            | **required**      | Zone to manage, e.g. `example.com`                                                          |
| `TECHNITIUM_TOKEN`           | empty             | API token. Set this, or both `TECHNITIUM_USERNAME` and `TECHNITIUM_PASSWORD`                |
| `TECHNITIUM_USERNAME`        | empty             | User for password login                                                                     |
| `TECHNITIUM_PASSWORD`        | empty             | Password for that user                                                                      |
| `TECHNITIUM_SKIP_TLS_VERIFY` | `false`           | Skip TLS verification (self-signed certificates)                                            |
| `DEFAULT_TARGET`             | **required**      | Default target. IPv4 → A record, hostname → CNAME                                           |
| `TXT_OWNER`                  | `dexd-technitium` | Scopes TXT ownership; change if running multiple instances                                  |
| `TXT_PREFIX`                 | empty             | Optional prefix for ownership TXT record names                                              |
| `POLICY`                     | `sync`            | Change policy: `sync`, `upsert-only`, or `create-only`                                      |
| `DEFAULT_TTL`                | `auto`            | TTL for created records. `auto` uses Technitium's default; or a positive number of seconds. |
| `RECONCILE_INTERVAL`         | `5m`              | How often to run a full reconcile                                                           |
| `LOG_LEVEL`                  | `info`            | `debug`, `info`, `warn`, or `error`                                                         |
| `LOG_FORMAT`                 | `text`            | `text` or `json`                                                                            |
| `DRY_RUN`                    | `false`           | List current records and log planned changes without changing the zone                      |
| `METRICS_ADDR`               | `:8080`           | Address for the Prometheus metrics HTTP server. Empty disables metrics.                     |

`DEFAULT_TTL` applies when a record is created. Existing records keep their TTL.

### Policy

`POLICY` controls which planned changes are applied:

| Policy        | Creates | Updates | A/CNAME replacements | Deletes                               |
| ------------- | ------- | ------- | -------------------- | ------------------------------------- |
| `sync`        | yes     | yes     | yes                  | yes                                   |
| `upsert-only` | yes     | yes     | yes                  | no stale-record or orphan-TXT cleanup |
| `create-only` | yes     | no      | no                   | no                                    |

`upsert-only` allows A/CNAME replacements because they are updates by intent.

## Container labels

Add `dexd.enabled=true` to any service you want managed:

```yaml
labels:
  dexd.enabled: "true"
  traefik.http.routers.myapp.rule: Host(`myapp.example.com`)
  # ... other traefik labels
```

Multiple hosts in a single rule are all created:

```yaml
traefik.http.routers.myapp.rule: Host(`foo.example.com`) || Host(`bar.example.com`)
```

`HostRegexp(...)` entries are skipped, since they cannot be materialized into DNS records.

### Record type detection

Record type is inferred from the target value: an **IPv4 address** produces an
**A record**, and a **hostname** produces a **CNAME**. There is no `record-type`
label.

A container-level target override applies to every router from that container:

```yaml
labels:
  dexd.enabled: "true"
  dexd.target: "traefik.example.com" # hostname → CNAME for all routers
```

Per-router target overrides take precedence, and each router's type is detected independently:

```yaml
labels:
  dexd.enabled: "true"
  traefik.http.routers.s3.rule: Host(`bucket.example.com`)
  traefik.http.routers.console.rule: Host(`console.example.com`)
  dexd.routers.console.target: "traefik.example.com"
  # bucket.example.com → A (uses DEFAULT_TARGET, an IP)
  # console.example.com → CNAME (hostname override)
```

Per-router hostname overrides can replace or extend hostnames parsed from
Traefik `Host(...)` rules:

```yaml
labels:
  dexd.enabled: "true"
  traefik.http.routers.rustfs.rule: Host(`s3.example.com`)
  dexd.routers.rustfs.extra-hostnames: "bucket.s3.example.com"
```

Use `dexd.routers.<name>.hostnames` to replace parsed hostnames entirely, or
`dexd.routers.<name>.extra-hostnames` to append comma-separated names. Router
`skip=true` wins over hostnames, extra hostnames, and target overrides.
dexd-technitium does not support wildcard hostnames: names such as
`*.s3.example.com` are skipped with a warning.

Standalone host blocks create records that are not tied to Traefik router
labels:

```yaml
labels:
  dexd.enabled: "true"
  dexd.hosts.dashboard.hostnames: "traefik.example.com"
  dexd.hosts.dashboard.target: "192.0.2.10"
```

`dexd.hosts.<name>.target` is optional and falls back to container-level
`dexd.target`, then `DEFAULT_TARGET`. `dexd.hosts.<name>.skip=true` skips the
whole standalone block, including all configured hostnames.

## Metrics

Prometheus metrics are exposed at `/metrics` on `METRICS_ADDR`. The example
Docker Compose file publishes the default metrics listener on host port `8080`.
The `dexd_technitium_build_info` metric carries `version`, `gitsha`, `policy` and
`provider` (`technitium`) labels. On the provider request metrics, the
`method` label holds the Technitium API operation: `login`, `list`, `add`,
`update` or `delete`.

Useful alerting metrics:

```promql
time() - dexd_technitium_reconcile_last_success_timestamp_seconds > 900
increase(dexd_technitium_reconcile_total{result="error"}[10m]) > 0
increase(dexd_technitium_changes_total{result="error"}[10m]) > 0
increase(dexd_technitium_provider_errors_total[10m]) > 0
dexd_technitium_plan_changes{operation="conflict"} > 0
```

`deploy/prometheusrule.yaml` includes alerts for stale successful reconciles,
source/reconcile/change/provider errors, slow reconciles, and conflicts. Apply
it in clusters using the Prometheus Operator.

Import [`deploy/grafana-dashboard.json`](deploy/grafana-dashboard.json) into
Grafana to monitor reconciliation health, managed DNS records, conflicts, plans
and applied DNS changes, Docker events, Technitium API requests/latency,
errors, build information, and the Go process runtime. The dashboard includes
datasource, `job`, and `instance` variables so it works with any Prometheus
scrape configuration.

Useful dashboard metrics:

- `dexd_technitium_reconcile_total`
- `dexd_technitium_reconcile_duration_seconds`
- `dexd_technitium_reconcile_last_success_timestamp_seconds`
- `dexd_technitium_plan_desired_records{record_type}`
- `dexd_technitium_plan_changes{operation}` (including `operation="conflict"`)
- `dexd_technitium_changes_total`
- `dexd_technitium_provider_requests_total`
- `dexd_technitium_provider_request_duration_seconds`
- `dexd_technitium_provider_errors_total`
- `dexd_technitium_docker_events_total`
- `process_cpu_seconds_total`
- `process_resident_memory_bytes`
- `go_memstats_heap_alloc_bytes`
- `go_goroutines`
- `go_threads`

## Building

```bash
go build ./cmd/dexd-technitium
```

or with Docker, using the Go version pinned by mise:

```bash
mise run docker-build
```
