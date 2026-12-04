# dexd-technitium design

Date: 2026-12-04. This records the design as it was agreed on that date. The
code and `AGENTS.md` are the current source of truth.

## Intent

dexd-mikrotik's DNS records now belong in a Technitium DNS Server zone, not in
RouterOS static DNS. Its name no longer describes what it does. The project is
renamed to dexd-technitium in place: same repository, history, CI and release
process. It writes A/CNAME records and ownership TXT records to one Technitium
zone through Technitium's HTTP API. MikroTik support is removed entirely: code,
config, docs, the old GHCR image and the old build cache.

## Goals

- Keep the existing behaviour: watch Docker for `dexd.enabled=true`
  containers, read Traefik `Host()` rules and the `dexd.*` labels, and reconcile
  on Docker events and on a timer, with the same policies, conflict rules and
  dry-run mode.
- Write to one Technitium zone (`TECHNITIUM_ZONE`) through a small, direct HTTP
  client.
- Share the zone safely with external-dns and hand-made records: only touch
  records dexd-technitium's TXT ownership records prove it owns.
- Rename everything to `dexd-technitium`: the Forgejo repo and its GitHub
  mirror, Go module, binary, image, env vars, metrics, dashboard and docs.
- Release as v2.0.0 through the normal release PR.

## Non-goals

- Any backend other than Technitium. The `Provider` interface stays, but no
  second provider is planned.
- Managing zones, zone options, users or permissions in Technitium.
- Record types beyond A, CNAME and ownership TXT.
- Taking over records dexd-mikrotik wrote. Those live on the router, not in
  Technitium.

## Anti-goals (failure even if it "works")

- Any dependency on external-dns, its webhook, or anything else running in the
  cluster. dexd-technitium needs only Docker and the Technitium API.
- Modifying or deleting a record that lacks a dexd-technitium ownership TXT,
  including external-dns's records and any record in the same RRset as one of
  ours.
- Replacing a whole RRset. `records/add` must never be sent with
  `overwrite=true`, because that would delete other writers' records of the
  same name and type.
- Resolution gaps from delete-then-add when an in-place update is possible.

## Constraints

- **Shared zone.** The zone already holds external-dns's records and TXT
  ownership records (external-dns uses its own TXT prefix, so its TXT names do
  not collide with dexd's `a-`/`cname-` names under the default empty
  `TXT_PREFIX`). Every other name in the zone's domain may be resolved
  elsewhere, so dexd must not create catch-all or apex records.
- **Clustered Technitium.** Zone writes must go to the cluster primary; a
  secondary is read-only for zones. dexd talks to one base URL and does not
  use the API's `node` parameter.
- **Permissions.** A dedicated Technitium user needs section-level Zones:
  View+Modify and zone-level View+Modify+Delete on the managed zone only.
  Delete is needed to remove records.
- **TLS.** The API is normally reached through a reverse proxy with a valid
  certificate, so TLS is verified by default. `TECHNITIUM_SKIP_TLS_VERIFY`
  exists for self-signed endpoints.
- **TXT quoting.** Technitium stores TXT text with surrounding quotes if the
  client sends them. dexd writes unquoted text, and `DecodeTXT` already accepts
  both forms; it must keep doing so.
- No internal hostnames or IPs in committed files: `example.com`,
  `192.0.2.x`.

## Approaches considered

1. **Direct Technitium client (chosen).** A small client for login, list,
   add, update and delete, about the size of the RouterOS client it replaces,
   with an in-process simulator for tests. Needs nothing but Technitium.
2. **Post to the external-dns Technitium webhook.** dexd would speak the
   webhook protocol to the webhook pod already in the cluster. Rejected: it
   makes dexd depend on external-dns infrastructure and the webhook's version,
   and dexd would still need its own TXT registry.
3. **Add Technitium as a second provider and keep MikroTik.** Rejected: the
   MikroTik path is no longer used, and keeping it would keep the misleading
   name.

## Design

### Code layout

```text
cmd/dexd-technitium/main.go        entry point, wiring
internal/config/                   env config
internal/source/                   unchanged
internal/plan/                     unchanged apart from names
internal/registry/                 heritage and field names renamed
internal/controller/               unchanged apart from names
internal/dns/                      neutral Record type
internal/provider/technitium/      HTTP client + provider
internal/provider/technitium/technitiumtest/  in-process API simulator
internal/metrics/                  dexd_technitium_* metrics
deploy/                            dashboard + PrometheusRule, renamed
```

`internal/provider/mikrotik/` and `internal/controller/mikrotik_integration_test.go`
are deleted and replaced by Technitium equivalents.

Go module: `github.com/greyrock-labs/dexd-technitium`. Binary and image:
`dexd-technitium`.

### Ownership TXT records

Same model as before; only the names change.

- Name: `{TXT_PREFIX}{a|cname}-{hostname}` (unchanged `TXTKey`).
- Value:
  `heritage=dexd-technitium,dexd-technitium/owner=<TXT_OWNER>,dexd-technitium/resource=docker/<container>`.
- `TXT_OWNER` defaults to `dexd-technitium`.
- A TXT name may hold several TXT values (an RRset). Only values with our
  heritage and owner are ours; others are never updated or deleted.
- Conflict rules are unchanged from `AGENTS.md`.

### Technitium client

All calls are `POST` with form-encoded bodies (credentials and values never go
in the URL, so they stay out of proxy logs), to these paths:

| Operation | Path                        | Fields                                                                                                                                                 |
| --------- | --------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Login     | `/api/user/login`           | `user`, `pass`, `includeInfo=true`                                                                                                                     |
| List      | `/api/zones/records/get`    | `domain=<zone>`, `zone=<zone>`, `listZone=true`                                                                                                        |
| Create    | `/api/zones/records/add`    | `domain`, `zone`, `type`, `ipAddress` / `cname` / `text`, `ttl` (if set), `comments`, `overwrite=false`                                                |
| Update    | `/api/zones/records/update` | `domain`, `zone`, `type`, current value (`ipAddress` / `cname` / `text`), new value (`newIpAddress` / `cname` / `newText`), `ttl` (if set), `comments` |
| Delete    | `/api/zones/records/delete` | `domain`, `zone`, `type`, exact value (`ipAddress` / `cname` / `text`)                                                                                 |

- **Auth.** Either `TECHNITIUM_TOKEN` (a non-expiring API token from
  `createToken`, preferred) or `TECHNITIUM_USERNAME` + `TECHNITIUM_PASSWORD`.
  Exactly one of the two must be configured. The token is sent as
  `Authorization: Bearer <token>`. With username and password, the client logs
  in at startup. Session tokens expire after the user's idle timeout (30
  minutes by default), so on a `status: invalid-token` response the client logs
  in again once and retries the call. With a static token, `invalid-token` is an
  error.
- **Responses.** Technitium returns HTTP 200 with a JSON `status` of `ok`,
  `error` (with `errorMessage`), `invalid-token` or `2fa-required`. These map to
  typed errors. Non-2xx HTTP statuses are errors too.
- **List.** The client keeps only records of type A, CNAME and TXT, reading
  `name`, `type`, `ttl`, `disabled`, and `rData.ipAddress` / `rData.cname` /
  `rData.text`. Names are lower-cased FQDNs without a trailing dot. Disabled
  records count as present (for conflicts and ownership); dexd never enables or
  disables records.
- **Record IDs.** Technitium has no record IDs. `dns.Record.ID` becomes an
  opaque string the provider builds from type, name and value, and parses back
  in `UpdateRecord`/`DeleteRecord` to supply the current value. The controller
  already treats IDs as opaque.
- **Updates.** A value change on an existing A, CNAME or TXT uses
  `records/update`, never delete-then-add. The update resends the record's
  current TTL and keeps its disabled flag. Changing between A and CNAME is
  still delete plus create, as today.
- **TTL.** Technitium TTLs are integer seconds. As today, TTL applies only on
  create: a TTL difference alone never triggers an update, and changing
  `DEFAULT_TTL` does not rewrite existing records. `DEFAULT_TTL=auto` omits
  `ttl`, so Technitium's default applies.
- **Comments.** Managed records get `comments=dexd-technitium`. Informational
  only; never read for ownership.
- **Zone scope.** A `RecordValidator` rejects a hostname unless both the
  hostname and its ownership TXT name (`TXT_PREFIX` + `a-`/`cname-` key) are
  strictly inside the zone. The zone apex is rejected. Rejected hostnames are
  warned about and skipped rather than failing the reconcile.
- **Startup check.** Log in if needed, then list the zone. On failure, log the
  reason and exit 1. When login returns server info, log the Technitium
  version.
- **Dry run.** Reads go through; writes are logged and skipped, as today.

### Configuration

| Variable                     | Default           | Notes                               |
| ---------------------------- | ----------------- | ----------------------------------- |
| `TECHNITIUM_BASEURL`         | required          | e.g. `https://dns.example.com`      |
| `TECHNITIUM_ZONE`            | required          | e.g. `example.com`                  |
| `TECHNITIUM_TOKEN`           |                   | API token; or username and password |
| `TECHNITIUM_USERNAME`        |                   | with `TECHNITIUM_PASSWORD`          |
| `TECHNITIUM_PASSWORD`        |                   |                                     |
| `TECHNITIUM_SKIP_TLS_VERIFY` | `false`           |                                     |
| `TXT_OWNER`                  | `dexd-technitium` |                                     |

`DEFAULT_TARGET`, `TXT_PREFIX`, `POLICY`, `DEFAULT_TTL`, `RECONCILE_INTERVAL`,
`LOG_LEVEL`, `LOG_FORMAT`, `DRY_RUN`, `METRICS_ADDR` and `DOCKER_HOST` are
unchanged. `MIKROTIK_*` variables are removed; nothing reads them.

### Metrics and deploy

The metric prefix becomes `dexd_technitium_`, with the same metric names and
labels after the prefix. Every Technitium call is a POST, so the `method`
label on `provider_requests_total` and `provider_request_duration_seconds`
keeps its name but carries the API operation (`login`, `list`, `add`,
`update`, `delete`) instead of the HTTP method. Provider-specific labels or metrics that mention
RouterOS are renamed to neutral or Technitium terms. `deploy/` dashboard and
PrometheusRule are updated to match.

### Testing

- Existing unit tests for config, source, plan, registry and controller, with
  names updated.
- A Technitium API simulator (`technitiumtest`) covering login and token
  expiry, list, add (rejecting `overwrite=true`), update, delete by exact
  value, RRsets with several TXT values, `status: error` and `invalid-token`
  responses, and TXT values stored with quotes.
- Provider tests prove that deleting or updating our TXT leaves another
  writer's TXT at the same name untouched.
- A controller integration test against the simulator, replacing
  `mikrotik_integration_test.go`.
- A live test, `TestLive_RoundTrip`, skipped unless
  `TECHNITIUM_INTEGRATION=1`. It reads the connection env vars and
  `TECHNITIUM_TEST_NAME` (default `dexd-technitium-livetest.<zone>`), creates,
  updates and deletes an A record, its TXT and a CNAME at
  `c.<TECHNITIUM_TEST_NAME>`, and cleans up. CI never runs it.

### Release

One `feat!:` change removes MikroTik and adds Technitium, so git-cliff makes
the next release v2.0.0. The release workflow pushes
`ghcr.io/greyrock-labs/dexd-technitium:2.0.0` and `latest` and publishes the
GitHub release on `greyrock-labs/dexd-technitium`. The CHANGELOG keeps its
v1.x history. The test workflow's build cache becomes
`<bot>/dexd-technitium-cache:amd64`.

### Rename and cleanup

Claude runs these from this repo's session with Todd's go-ahead at each
outward step. Steps 1-4 happen before the code change merges, because the
release workflow will name the new GitHub repo and GHCR package. Before the
release PR is merged, check that the mirror has pushed `main` to the renamed
GitHub repo. Step 7 is irreversible and happens only after v2.0.0 is
published and pulled successfully.

Order, so that nothing breaks in between:

1. Rename the GitHub mirror to `dexd-technitium`. GitHub redirects the old
   name, so the Forgejo push mirror keeps working.
2. Rename the Forgejo repo. Forgejo redirects the old name; secrets, PRs and
   tags stay.
3. Re-point the push mirror at the new GitHub URL (recreating it if the address
   can't be edited), install its key as a write deploy key on GitHub, and
   remove the old key.
4. Update both repo descriptions, the local `origin`, and the local checkout
   folder.
5. Land the code change, then merge the release PR for v2.0.0.
6. Make the new GHCR package public and confirm it is linked to the GitHub
   repo.
7. Delete the `dexd-mikrotik` GHCR package and the old
   `dexd-mikrotik-cache` build cache.

## Left to the builder

- Simulator design and the exact JSON shapes it returns, checked against the
  live API with the live test.
- The encoding of the opaque record ID.
- README content: Technitium user and permission setup, API token creation,
  configuration table, labels, metrics.
- Whether `AGENTS.md` and the older specs need more than a rename. Older specs
  stay as point-in-time records and are not rewritten.
