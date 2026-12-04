# AGENTS.md

## Purpose

`dexd-technitium` watches Docker containers labelled `dexd.enabled=true`, reads
their Traefik `Host()` rules, and reconciles A/CNAME records into one zone of a
Technitium DNS Server over its HTTP API. Ownership is recorded in companion TXT
records so it can share the zone with external-dns. It must never depend on
external-dns or its webhook.

Go module: `github.com/greyrock-labs/dexd-technitium`. Image: `ghcr.io/greyrock-labs/dexd-technitium`.
Releases before 2.0.0 were `dexd-mikrotik` and wrote to MikroTik RouterOS.

## Layout

```text
cmd/dexd-technitium/main.go       entry point, wiring
internal/config/                  env config
internal/source/                  Docker + Traefik label parsing
internal/plan/                    desired vs current diff and conflict detection
internal/registry/                TXT ownership encode/decode
internal/controller/              reconcile loop; Provider interface uses a neutral record type
internal/dns/                     neutral Record type shared by all packages
internal/provider/technitium/     Technitium HTTP client + provider (technitiumtest/ holds a simulator)
internal/metrics/                 Prometheus metrics
deploy/                           Grafana dashboard + PrometheusRule
```

mise is the task runner (`mise tasks` lists them): `mise run dev`,
`mise run test`, `mise run lint`, `mise run oxfmt-check`.

## Testing

```bash
mise run test
```

Unit tests run against the in-process Technitium simulator
(`internal/provider/technitium/technitiumtest`).

The live test is `TestLive_RoundTrip` in
`internal/provider/technitium/live_test.go`. It is skipped unless
`TECHNITIUM_INTEGRATION=1`, and reads `TECHNITIUM_BASEURL`, `TECHNITIUM_ZONE`,
`TECHNITIUM_TOKEN` (or `TECHNITIUM_USERNAME` and `TECHNITIUM_PASSWORD`),
`TECHNITIUM_SKIP_TLS_VERIFY` and `TECHNITIUM_TEST_NAME` (default
`dexd-technitium-livetest.<zone>`). It creates, updates and deletes an A
record, an ownership TXT and a CNAME at `c.<TECHNITIUM_TEST_NAME>` on a real
server and cleans up after itself. CI never runs it.

## Release process

Releases go through a release pull request, never through hand-made tags.

- `.forgejo/workflows/release-pr.yaml` ("Prepare release") runs on every push to `main`. If any
  releasable commits have landed since the last `v*` tag, the `keymaker` bot
  force-pushes `release/next` with an updated `CHANGELOG.md` and keeps one PR
  open, titled `chore(release): vX.Y.Z`, with the release notes as its body.
  An open release PR stays open and is refreshed on every push; only a person
  closes it. Running the workflow by hand (`workflow_dispatch`) opens one for
  at least a patch even when nothing releasable is pending.
- Merging that PR is the decision to release. `.forgejo/workflows/release.yaml`
  ("Publish release") runs only when `CHANGELOG.md` changes on `main`, or by
  hand to retry a failed release. It sees an untagged version at the top of `CHANGELOG.md`, runs the tests, builds
  `linux/amd64,linux/arm64`, pushes exactly `X.Y.Z` and `latest` to
  `ghcr.io/greyrock-labs/dexd-technitium`, signs the digest with cosign, tags the
  commit `vX.Y.Z`, and publishes the notes as a Forgejo release and a GitHub
  release on the mirror. Every step can be re-run safely.
- Pushes to `main` publish no images. There are no `:main`, `:sha-*` or `X.Y`
  tags.

Versions come from conventional commits (git-cliff, `cliff.toml`):

| Commit                                                             | Release |
| ------------------------------------------------------------------ | ------- |
| breaking change (`feat!:` or `BREAKING CHANGE:`)                   | major   |
| `feat:`                                                            | minor   |
| `fix:`, `perf:`, `fix(deps):`                                      | patch   |
| `chore:`, `ci:`, `docs:`, `test:`, `build:`, `refactor:`, `style:` | none    |

Renovate extends the shared preset but overrides its commit types in
`.renovaterc.json5`. Go modules and the Go toolchain are `fix(deps)`, which
releases a patch. Everything else is `chore` and never carries `!`.

The scripts behind this live in `.forgejo/scripts/`, and
`mise run release-scripts-test` tests them. Repo secrets: `RELEASE_BOT_TOKEN`
(the `keymaker` Forgejo token, with repository and issue write plus
`read:user` for its own name and email, and `write:package` for the build
cache),
`GHCR_TOKEN` (a GitHub classic PAT with `write:packages` and `public_repo`, used
for image pushes and GitHub releases), and `COSIGN_PRIVATE_KEY` plus
`COSIGN_PASSWORD` (signing key; the public half is `cosign.pub`). Images carry
an SBOM but no provenance attestation. Pull requests run tests and lint via
`.forgejo/workflows/test.yaml` and `lint.yaml`.

The Test workflow's `linux/amd64` image build keeps a BuildKit cache
(`mode=max`) in the release bot's namespace of this Forgejo's container
registry, as `<bot>/dexd-technitium-cache:amd64`. It is a cache, never an image
to pull or deploy. Every run reads it, but only pushes to `main` write it,
because each export replaces the whole ref and a pull request would evict
`main`'s layers. Runs without `RELEASE_BOT_TOKEN` build uncached, and a
failed cache upload never fails the build. The release workflow does not use
it.

## Safety invariants

- Never modify or delete a DNS entry that lacks our ownership TXT record. Unrelated entries are never touched.
- Conflicts are skipped, not resolved. For a hostname that is desired or owned, a conflict is more than one A/CNAME entry at the hostname, or another writer's ownership TXT at the `a-`/`cname-` key. For a desired hostname, it is also an A/CNAME without our TXT, or containers asking for both an A and a CNAME. They are warned about each reconcile and counted in `dexd_technitium_plan_changes{operation="conflict"}`.
- `comments=dexd-technitium` on records is informational; ownership comes only from the TXT record.
- `records/add` is always sent with `overwrite=false`; `overwrite=true` would replace other writers' records with the same name and type.
- Value changes use `records/update`, never delete-then-add (A↔CNAME changes excepted).
- Only hostnames strictly inside `TECHNITIUM_ZONE` are written; the apex, other zones and wildcards are skipped.
- Startup exits 1 if the Technitium probe (login when needed, then listing the zone) fails.
- No internal hostnames or IPs in committed files; use `192.0.2.x` and `example.com`.
