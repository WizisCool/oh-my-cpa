# Environment variables

Everything is an environment variable. The binary also reads `.env` from its working
directory (`OMCPA_ENV_FILE` names another file); real environment variables win.
`internal/config/config.go` is authoritative, and a malformed value stops start-up with
a message naming the variable.

A container receives only the variables its Compose file names under `environment:`. Even
current Compose files omit optional settings listed below (such as
`OMCPA_USAGE_RETENTION_DAYS`); adding a variable to `.env` alone reaches a native install,
which reads that file itself, but leaves a container at its default unless the variable is
also forwarded under that service's `environment:` in your Compose file.

## Required

| Variable | Purpose |
| --- | --- |
| `OMCPA_CPA_BASE_URL` | CPA's address, for example `http://127.0.0.1:8317` |
| `OMCPA_CPA_MANAGEMENT_KEY` | CPA's plaintext management key. Also the console's sign-in password |
| `OMCPA_MASTER_KEY` | At-rest encryption key: a 64-character hex key (`openssl rand -hex 32`) or at least 32 bytes |

`compose.full.yml` asks for `CPA_MANAGEMENT_KEY` instead of the last two CPA settings: it sets both the new CPA's `MANAGEMENT_PASSWORD` and OMC's `OMCPA_CPA_MANAGEMENT_KEY`, and the base URL points at the bundled CPA.

## Compose files

These are read by the supplied Compose files, not by OMC itself.

| Variable | Default | Purpose |
| --- | --- | --- |
| `OMCPA_BIND` | `127.0.0.1:8080` | Docker host `[ip:]port` mapped to container port `8080` (for example `127.0.0.1:18317` when `8080` is occupied on the host) |
| `CPA_BIND` | `127.0.0.1:8317` | Docker host `[ip:]port` mapped to CPA container port `8317` (`compose.full.yml` only) |
| `OMCPA_DATA_PATH` | `oh-my-cpa-data` | Named Docker volume by default, or a host directory path such as `./oh-my-cpa-data` |
| `OMCPA_USER` | `10001:10001` | Non-root `uid:gid` running the `oh-my-cpa` container (requires a writable host directory in `OMCPA_DATA_PATH`; the default named volume is owned by `10001:10001`) |
| `OMCPA_NETWORK_NAME` | `oh-my-cpa` / `oh-my-cpa-standalone` | Docker network name |
| `OMCPA_NETWORK_EXTERNAL` | `false` | Set `true` in `compose.omc.yml` to attach OMC to an existing Docker network |
| `CPA_CONFIG_PATH`, `CPA_AUTH_PATH`, `CPA_LOG_PATH`, `CPA_PLUGIN_PATH` | `./config.yaml`, `./auths`, `./logs`, `./plugins` | Host paths for CPA's files in `compose.full.yml` |
| `OMCPA_IMAGE` / `CPA_IMAGE` | `wiziscool/oh-my-cpa:latest` / `eceasy/cli-proxy-api:latest` | Pin a specific release tag or digest |
| `DOCKER_SOCKET_PATH` | `/var/run/docker.sock` | Host Docker socket mounted into `oh-my-cpa-updater` |

## Serving

| Variable | Default | Purpose |
| --- | --- | --- |
| `OMCPA_VERSION` | embedded stable tag; `v0.1.0-dev` for untagged source builds | Optional display/User-Agent version override; does not change the installed build |
| `OMCPA_LISTEN_ADDR` | `:8080` | Process listen address (`deploy/native/native.env.example` sets `127.0.0.1:8080`; Docker bridge deployments change the host port with `OMCPA_BIND` instead, see [Changing the port](../operate/ports-storage.md#changing-the-port)) |
| `OMCPA_BASE_PATH` | `/` | URL prefix. The default serves the console at the root; a configured sub-path is normalised without a trailing slash |
| `OMCPA_DEFAULT_LANGUAGE` | unset: each visitor's browser | Pins the console's reading language for every visitor: any registered console language ID (for example `zh`, `en`, or `fa`; see [`LANGUAGES`](../../apps/web/src/shared/i18n/language.ts)), or `auto` to follow each visitor's browser. A language chosen in the console is saved in that browser and outranks it, so changing the pin reaches every visitor who never chose one and leaves the others alone. Any other value stops start-up and lists the supported IDs |
| `OMCPA_DATA_DIR` | `/data` (image) / `./data` (binary) | Directory holding `oh-my-cpa.db`. Local disk only |
| `OMCPA_SQLITE_CACHE_SIZE_MB` | `32` | Per-connection SQLite page cache ceiling in MiB (`2`–`1024`). SQLite allocates cache pages lazily up to this limit |
| `OMCPA_SQLITE_MMAP_SIZE_MB` | `0` | Optional SQLite memory-mapped I/O ceiling in MiB (`0`–`2047`). Disabled by default so disk I/O errors return `SQLITE_IOERR` rather than `SIGBUS` |
| `OMCPA_PUBLIC_URL` | unset | The address browsers use. An `https://` value marks the session cookie `Secure` |
| `OMCPA_TRUSTED_PROXY_CIDRS` | unset | Comma-separated CIDRs of reverse proxies whose forwarding headers may be trusted for login throttling |
| `TZ` | system zone | Server calendar; see [Time zone](../operate/time-zone.md) |

## CPA Usage Ranking

| Variable | Default | Purpose |
| --- | --- | --- |
| `OMCPA_RANKING_SERVICE_URL` | `https://ranking.router-for.ai` | Ranking endpoint read at startup. Unset and blank values use the default. Use HTTPS for public endpoints; HTTP is supported on loopback and private networks, over a direct connection that the outbound proxy's exclusions must allow. |

Set the variable in the process environment, the native `.env` file, or the
OMC service's Compose `environment:` block. The supplied Compose files also
forward it from the Compose project’s `.env`. A native deployment applies a
change on restart; a Compose deployment applies it when the OMC container is
recreated (`docker compose up -d`).

The leaderboard uses the new address immediately after restart. An existing seat
stays bound to its original address, so reporting pauses on a mismatch. To join
the new service, reset the local binding in Participation & Sync and join again.
To keep the old seat, restore the original address instead.

## Gateway connection

| Variable | Default | Purpose |
| --- | --- | --- |
| `OMCPA_CPA_USAGE_ADDR` | host and port of `OMCPA_CPA_BASE_URL` | `host:port` of CPA's usage stream |
| `OMCPA_REQUEST_TIMEOUT` | `15s` | Timeout for ordinary CPA management calls |
| `OMCPA_CPA_TLS_SKIP_VERIFY` | `false` | Skip certificate verification when CPA uses a private certificate |

## Usage collection

| Variable | Default | Purpose |
| --- | --- | --- |
| `OMCPA_USAGE_INGEST_MODE` | `auto` | `auto`, `subscribe`, `resp_pull`, `http_pull` or `off` |
| `OMCPA_USAGE_IDLE_INTERVAL` | `1s` | First wait after an empty poll |
| `OMCPA_USAGE_MAX_IDLE_INTERVAL` | `10s` | Ceiling the idle backoff grows to. Keep it well below CPA's `redis-usage-queue-retention-seconds` |
| `OMCPA_USAGE_BATCH_SIZE` | `1000` | Records read per poll (1–10000) |
| `OMCPA_USAGE_RETENTION_DAYS` | `90` | Days of request records (the request list and its detail) kept, `0` to keep them all. Ninety matches the request list's longest preset. Dashboard statistics do not depend on it: they are kept permanently as usage facts. A retention saved in Console Settings → Data → Request record retention replaces it without a restart |
| `OMCPA_USAGE_INBOX_RETENTION_DAYS` | `7` | Days a captured payload is kept after it was decoded into a request record, `0` to keep it as long as the record. Payloads are the largest part of the database and nothing reads them once decoded except a re-decode after a decoder fix. |
| `OMCPA_ANALYTICS_CACHE` | `true` | Server-side in-memory cache and conditional ETag (`304 Not Modified`) revalidation for dashboard, insights, and usage/telemetry trend endpoints. Set to `0` or `false` (`off`, `no`, `disabled`) in the OMC process environment (including container `environment:`) to disable caching and restore `Cache-Control: no-store` |

## Model catalog and pricing refresh

OMC refreshes model provenance and pricing catalogs on startup and on debounced
CPA configuration or credential change signals. These variables tune the
background fallback intervals and shared rate-limit cooldown.

| Variable | Default | Purpose |
| --- | --- | --- |
| `OMCPA_MODEL_PROVENANCE_INTERVAL` | `15m` | Fallback interval between background model-provenance sweeps. Set to `0` to disable the periodic timer (updates still run at startup and on change signals, while a failed sweep waits for the next change signal or manual refresh) |
| `OMCPA_PRICING_CATALOG_INTERVAL` | `30m` | Fallback interval between background pricing-catalog reconciliation sweeps. Set to `0` to disable the periodic timer (manual sync and change-driven syncs still run) |
| `OMCPA_CATALOG_REFRESH_COOLDOWN` | `30s` | Minimum cooldown between consecutive change-triggered provenance or pricing sweeps. Explicit manual syncs bypass this cooldown; set to `0` to disable cooldown throttling |

## Update checks and demo

| Variable | Default | Purpose |
| --- | --- | --- |
| `OMCPA_UPDATE_CHECK_ENABLED` | `true` | The background release and plugin-update checks |
| `OMCPA_UPDATE_CHECK_ON_PAGE_LOAD` | `true` | The check the System Information page makes when opened |
| `OMCPA_OMC_REPO` / `OMCPA_CPA_REPO` | `WizisCool/oh-my-cpa` / `router-for-me/CLIProxyAPI` | `owner/name` the checks read, for a fork |
| `OMCPA_DEMO_MODE` | `false` | Serve the console from the built-in fixture; see [Demo mode](#demo-mode) |
| `OMCPA_UPDATER_ENABLED` | `true` | `false` disables console updates (both container and native) and hides update actions; see [Console updates](../operate/updates.md#console-updates) |
| `OMCPA_UPDATER_URL` | `http://oh-my-cpa-updater:8090` | Where a containerized console looks for its updater sidecar, or an explicit external native updater URL on a native install |
| `OMCPA_UPDATER_TOKEN` | derived from `OMCPA_MASTER_KEY` | Optional explicit bearer token for `OMCPA_UPDATER_URL` or standalone `updater serve` |
| `OMCPA_CPA_UPDATER_URL` | empty | Optional dedicated updater URL for CLIProxyAPI (for Docker OMC + host/remote native CPA, or native OMC + Docker/remote CPA) |
| `OMCPA_CPA_UPDATER_TOKEN` | derived from `OMCPA_MASTER_KEY` | Optional dedicated bearer token for `OMCPA_CPA_UPDATER_URL` so `OMCPA_MASTER_KEY` never leaves the OMC host |
| `OMCPA_GOOGLE_FONTS_URL` | `https://fonts.googleapis.com` | The Google Fonts stylesheet API the font library installs from, or a compatible mirror for a deployment that cannot reach Google. Requests use the OMC outbound network policy; font files are downloaded only from Google's font hosts or the mirror's own site. Used only when an operator installs a family; uploading needs no network |



## Updater

Read by `oh-my-cpa updater serve` (Docker or native mode) and by native OMC installs
when overriding auto-detected paths or service managers. An ordinary installation needs
none of them; see [Updates](../operate/updates.md#console-updates).

| Variable | Default | Purpose |
| --- | --- | --- |
| `OMCPA_UPDATER_MODE` | `auto` | Backend for `oh-my-cpa updater serve`: `auto`, `docker`, or `native` |
| `OMCPA_UPDATER_LISTEN_ADDR` | `:8090` (Docker) / `127.0.0.1:8090` (native) | Listen address for `updater serve` |
| `OMCPA_UPDATER_SOCKET` | `/var/run/docker.sock` | The Docker socket as mounted in the container |
| `OMCPA_UPDATER_OMC_CONTAINER` | found by image | The console container, when more than one Oh My CPA runs on the host |
| `OMCPA_UPDATER_CPA_CONTAINER` | found from `OMCPA_CPA_BASE_URL` | The gateway container, when it cannot be found that way |
| `OMCPA_UPDATER_SELF_CONTAINER` | found from hostname or a unique updater | This updater's own container name or ID. Handover sets it to the successor's stable name because shared network namespaces inherit the owner's hostname |
| `OMCPA_UPDATER_LINK_NETWORK` | empty | Set by `updater install`: the network the updater keeps the console attached to. Empty when both are services of one Compose file |
| `OMCPA_UPDATER_HEALTH_TIMEOUT` | `5m` (`90s` default for native CPA) | How long the updater waits for a replacement container or native executable to become healthy; setting it explicitly overrides the timeout for containers (also waiting past an image's `start-period`), native OMC, and native CPA |
| `OMCPA_UPDATER_OMC_BINARY` | empty | Standalone native updater (`updater serve --mode native`) only: explicit path to the `oh-my-cpa` binary to manage (required to enable OMC updates in standalone mode) |
| `OMCPA_UPDATER_OMC_HEALTH_URL` | derived from `OMCPA_LISTEN_ADDR` and `OMCPA_BASE_PATH` | Standalone native updater only: health check URL verified after restarting OMC before deleting the previous binary backup |
| `OMCPA_UPDATER_PUBLIC_KEY` | built in | Base64 Ed25519 public key that replaces the built-in release key, for a fork that signs its own releases |
| `OMCPA_UPDATER_RESTART_MODE` | `auto` | Native OMC restart strategy: `auto`, `direct`, or `supervisor` |
| `OMCPA_UPDATER_SERVICE_NAME` | auto-detected | Native OMC service name (`systemd` unit, `launchd` label, Windows Service, or FreeBSD `rc.d` service) |
| `OMCPA_UPDATER_RESTART_COMMAND` | empty | Optional shell command to restart native OMC after swapping its binary |
| `OMCPA_CPA_BINARY_PATH` | auto-detected on local port | Explicit path to the native `cli-proxy-api` / `cli-proxy-api.exe` executable |
| `OMCPA_CPA_WORK_DIR` | auto-detected | Working directory for restarting a direct native CPA process |
| `OMCPA_CPA_ARGS` | auto-detected | Extra command-line arguments for restarting a direct native CPA process |
| `OMCPA_CPA_RELEASE_VARIANT` | `auto` | Upstream CPA Linux build variant: `auto` (ELF `PT_INTERP` probe), `default`, or `no-plugin` |
| `OMCPA_CPA_RESTART_MODE` | `auto` | Native CPA restart strategy: `auto`, `direct`, or `supervisor` |
| `OMCPA_CPA_SERVICE_NAME` | auto-detected | Native CPA service name when managed by an OS service manager |
| `OMCPA_CPA_RESTART_COMMAND` | empty | Optional shell command to restart native CPA after swapping its binary |

## MCP bridge

The stdio bridge (`oh-my-cpa mcp`) reads `OMCPA_SERVER_URL`, `OMCPA_CPA_MANAGEMENT_KEY`
and the optional `OMCPA_VERSION` only; the remote MCP endpoint has no setting of its own.
See [Agent and MCP](../features/agent.md).

## Demo mode

`OMCPA_DEMO_MODE` (default `false`) serves the console from a built-in fixture instead
of a CPA instance, requiring no management key or provider credentials. Its database
(`oh-my-cpa-demo.db`) is rebuilt on every boot, and the server refuses sign-in flows,
credential mutations, plugin execution, gateway configuration writes and outbound calls.

```bash
pnpm build
OMCPA_DEMO_MODE=true go run ./cmd/oh-my-cpa
```

This mode also generates the static dataset for the Cloudflare Worker deployment; see
[the demo runbook](../ops/cloudflare-demo.md).
