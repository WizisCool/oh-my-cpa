# Architecture

OMC is the identity and management layer above CPA, not a second model gateway.
CPA owns protocol translation, credential execution and request routing. OMC owns
names, organization, management projections, usage history and operator workflows.
See [the domain vocabulary](domain-language.md) for terms.

## Runtime and code ownership

```text
Browser → embedded React SPA → OMC HTTP/session boundary
                                   ├─ operations → CPA management/gateway
                                   ├─ repository → SQLite WAL
                                   ├─ Agent → capability executor → operations
                                   └─ updater client → isolated Docker updater
CPA usage stream/queue → collector → sanitized inbox → usage/cost facts
External MCP clients → MCP adapter → the same capability executor
```

| Area | Entry point and responsibility |
| --- | --- |
| Composition | [`internal/app`](../../internal/app): startup, services and background lifetimes |
| HTTP boundary | [`internal/api`](../../internal/api): authentication, DTOs, routes and audit admission |
| Projected state & SSE | [`internal/statecoord`](../../internal/statecoord): in-memory hot projection, 250ms write-behind coalescing and `/api/events` reconciliation |
| Business operations | [`internal/operations`](../../internal/operations): shared console/Agent behavior |
| CPA integration | [`internal/cpa`](../../internal/cpa): discovery, management and inference clients |
| Persistence | [`internal/repository`](../../internal/repository), [`migrations`](../../migrations): transactions, retention and schema |
| Usage and cost | [`internal/usage`](../../internal/usage), [`internal/pricing`](../../internal/pricing): ingestion, accounting and immutable quotes |
| Credential observation | [`internal/quota`](../../internal/quota), [`internal/warmup`](../../internal/warmup): quota evidence, auto-pause policy and warmup task scheduling |
| Automation | [`internal/agent`](../../internal/agent), [`internal/capability`](../../internal/capability), [`internal/mcpbridge`](../../internal/mcpbridge) |
| Updates | [`internal/release`](../../internal/release) observes; [`internal/updater`](../../internal/updater) installs |
| Browser | [`apps/web/src`](../../apps/web/src): domain features under `features/`, everything two or more features share under `shared/` |

Discover individual endpoints from `internal/api/handler.go`, wire shapes from its
DTOs, settings from `internal/config`, and schema from migrations. These are the
executable definitions; prose does not maintain a parallel inventory.

## Security boundaries

### Sessions and ordinary responses

CPA's management key verifies sign-in on the server. Browser sessions use signed,
HttpOnly, SameSite=Strict cookies; browser mutations require the origin check.
A session lasts a working day, or a month when the operator asks to stay signed in;
the expiry is signed into the cookie, and rotating the key ends every session. Keep the
management key out of ordinary DTOs, logs and preferences. The sign-in form is a
standard one (an account field and a `current-password` field), so the browser's
password manager or an extension may offer to save the key; that is the operator's own
manager, acting with their consent. The console writes the key to browser storage in
exactly one place - the entry a CPAMC-native plugin page reads (see
[Trusted plugin pages](#trusted-plugin-pages)) - and withdraws it when the session ends.

Facade responses are handwritten allowlists. Default credential reads return
masks and keyed-HMAC identities. Authenticated non-demo console HTML responses
(`Cache-Control: no-store`, skipped in demo mode) may embed a bounded initial
bootstrap snapshot limited strictly to those same handwritten allowlisted `/api`
DTOs (core server preferences excluding heavy Playground blobs, updates,
repository metadata, pricing attention, and already-warm server read-cache
snapshots for health, plugins, identity directory, and landing-route quota).
Dedicated editing/reveal/export paths can expose
only their intended credential material after the required audit succeeds; their
caches must not answer ordinary masked reads. Never echo a submitted secret.
Management keys, OAuth tokens and TLS private keys remain outside ordinary responses,
logs, preferences and browser SWR caches. At-rest secret encryption and identity
HMACs depend on the operator's master key; losing or casually replacing it is not
a reset procedure.

Audit admission is fail-closed. If recording the required attempt fails, do not
execute the sensitive action. If recording a credential-read outcome fails, withhold
the body. An upstream write already completed cannot be rolled back by pretending
it failed; preserve that outcome while reporting audit trouble appropriately.
Meta Muse and built-in GitHub Copilot quota reads download their stored credential file from
CPA only after a fail-closed per-credential audit attempt, dispatch the upstream
probe (`api.meta.ai` or `api.github.com`) through CPA's `api-call` endpoint, and
never persist tokens or raw upstream bodies. By contrast, non-secret per-credential
routing metadata (`model_aliases`, `prefix`, and sanitized `headers.User-Agent`
for Codex quota probes) is projected internally via the watermark-cached catalog
metadata reader, zeroing downloaded bytes immediately while leaving upstream
authentication on CPA's server-side `$TOKEN$` substitution.

### Content Security Policy and external images

Ordinary console and API HTTP responses send `Content-Security-Policy-Report-Only` (with no
report endpoint configured) strictly as a browser diagnostic header, not as an enforced
security boundary or collected telemetry. External HTTP(S) images — published plugin logos —
may load directly from the operator's browser under `Referrer-Policy: no-referrer`, without
an OMC server-side image proxy (`no-referrer` suppresses the `Referer` header, not the
operator's IP address, request timing, or destination URL contents). Live `present_openui`
answers render directly in the console document using OMC's native component library
(`apps/web/src/features/agent/conversation/openui/library.tsx`), which emits strictly local
console elements with no remote `<img>` or favicon fetches; off-screen rendering for HTML
and PNG conversation exports (`apps/web/src/features/agent/conversation/openui/staticRender.tsx`,
`apps/web/src/features/agent/conversation/conversationDownload.ts`) additionally strips any
non-inline asset URLs via `inertMarkup` so saved HTML files match their enforced CSP.
Avoiding an arbitrary outbound image proxy keeps OMC free of SSRF exposure and server-egress
dependencies, and keeps same-origin CPAMC plugin pages working without breaking on a global
enforced console CSP.

Enforced CSP and rendering isolation apply to the specific surfaces OMC controls:

- **Console and plugin frame shells**: `apps/web/index.html` and
  `apps/web/src/features/plugins/components/pluginFrameShell.html` declare enforced
  `frame-src 'self' blob:` so frames stay on the console's own origin or blobs.
- **Uploaded user assets**: custom icons, uploaded fonts, and Agent conversation images
  are served with enforced `Content-Security-Policy: default-src 'none'; style-src 'none'; sandbox`.
- **Sandboxed model HTML (`present_html`)**: renders inside an opaque-origin
  `<iframe sandbox="allow-scripts" referrerpolicy="no-referrer">` prefixed with an
  enforced `default-src 'none'` policy (`apps/web/src/features/agent/conversation/htmlDocument.ts`) that allows only
  inline styles/scripts and `data:`/`blob:` media, blocking remote subresources, fetches, and
  form submissions (a script inside the frame can still navigate its own frame, as noted in
  `htmlDocument.ts`).
- **Exported standalone conversation HTML**: once written, enforces `default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; font-src data:; connect-src 'none'; base-uri 'none'; form-action 'none'` (`apps/web/src/features/agent/conversation/conversationHtml.ts`), and `inertMarkup` (`apps/web/src/features/agent/conversation/openui/exportMarkup.ts`) strips non-inline asset URLs from exported OpenUI markup so saved files remain self-contained offline.
- **Model Markdown**: `ModelMarkdown` (via `safeMarkdownComponents`) renders Markdown image
  syntax as explicit external links rather than `<img>` elements.

### Trusted plugin pages

Installing a CPA plugin is a trust decision: its same-origin page is not an untrusted
sandbox. A plugin's published logo is drawn wherever its identity is, under one rule: the
installed list, the store's cards, and the identity a catalog entry supplies for an
installed plugin. The store is where an operator decides what to install, so its cards
are not a lesser surface. The browser loads those HTTP(S) images itself, without a
referrer and without OMC proxying a publisher URL: OMC needs no egress route, and a
publisher learns nothing about the console's address. The public demo withholds external
artwork, because its dataset must not make a reader's browser contact a publisher. What
stays refused is a source the browser cannot load as an image: relative paths,
credential-bearing URLs and anything that is neither HTTP(S) nor a bounded inline image.
Trusted image URLs still use the browser's ordinary DNS and redirect behavior.

The authenticated host deliberately exposes native, possibly secret-bearing responses
only from the configured CPA origin:

- plugin resources under `/v0/resource/plugins/<id>/`, with no injected credential;
- scoped plugin-owned management routes under `/v8/management/plugin-routes/<id>/<subpath>`, isolated from core `/v8/management/*`, `/v0/management/*` and `<provider>-auth-url` handlers, requiring `X-CPA-Plugin-Generation` and forwarding optional `X-CPA-Plugin-SHA256` (when a hosted page or console call invokes a plugin-owned `/v0/management/<subpath>` route on a gateway reporting v8 runtime identity, OMC prefers this scoped route and resolves `runtime_generation` and `artifact_sha256` from the plugin's v8 entry while honoring explicit caller assertion headers);
- the `/v0/management/` and `/v8/management/` trees;
- `GET /v1/models` with the caller's client authorization, never a server-key fallback.

Reject traversal, malformed paths and arbitrary targets. The outbound `api-call`
bridges and descendants are blocked. Cookies do not cross; redirects are not followed.
An explicit management credential, even empty, is validated locally before CPA is
called. The server key is injected only when neither management header was supplied.

A plugin page written for CPAMC reads the gateway credential from browser storage
rather than from its host, so the console mirrors the stored key into the entry CPAMC
keeps its own connection in (`cli-proxy-auth`, obfuscated the way CPAMC obfuscates it)
before the frame loads. Sign-out, a refused session check and the next sign-in withdraw
it; a session that expires while no console tab is open leaves the entry in place until
the console is next opened. That entry is the only
copy of the key the browser holds; ordinary DTOs, logs and preferences still never
carry it, and the plugin host still judges a page's own credential before CPA sees it.
The frame's parent document also carries the console's colour mode and reading
language, which is what CPAMC's own document supplies to a page it embeds.

Unscoped API reads and writes record fixed surface/method/status, while validated scoped
`/v8/management/plugin-routes/<id>/<subpath>` calls record the fixed scoped surface
(`/v8/management/plugin-routes/`), owning plugin ID, method, and status; dynamic subpath
segments, queries, bodies, credentials and upstream transport errors are never recorded.
Responses are `no-store`.
Configuration-affecting native writes and scoped plugin writes join the same serialization
and encrypted backup gate as console writes. Native plugin writes retain CPA's last-write
semantics; do not promise the console's revision-checked editing contract for those calls.
These rules live in `management_plugin_host.go` and
`internal/cpa/management/client_plugin_host.go`; they do not widen ordinary DTOs.

### Operator-entered provider endpoints

Model-list pulls and connectivity probes may send provider credentials over HTTP
only to localhost, loopback/private IPs, or hostnames whose resolved addresses are
all loopback/private. This supports Docker service names without allowing a name
that resolves to public or mixed public/private addresses. A failed or empty DNS
answer is refused. Direct connections to these hostnames use the checked IPs,
while preserving the configured HTTP Host and same-origin redirect checks, so a
later DNS change cannot move the credential elsewhere.

HTTP hostname requests cannot use a proxy, because proxy-side DNS would bypass
that pinning. Add the hostname to `NO_PROXY` for environment proxies, or configure
a private IP endpoint when the proxy is required. OMC never silently bypasses an
operator-selected proxy. HTTPS and allowed IP-literal endpoints keep their existing
proxy behavior. These server-side requests are separate from optional plugin logos,
which browsers load as images rather than through an OMC outbound proxy.

Official balance checks send credentials directly from OMC only to hardcoded official
HTTPS endpoints with same-origin redirect guards and fixed local diagnostics: DeepSeek's
`https://api.deepseek.com/user/balance` and OpenCode Go's
`https://opencode.ai/inference/go/v1/usage` (Go lanes only, not Zen) with each provider
API key, and OpenRouter's
`https://openrouter.ai/api/v1/credits` with an OpenRouter management key. The management key is account-level and never serves requests, so it is not a CPA field:
OMC historically stored it per flat provider row, sealed with the instance cipher in a
positional overlay that moves with the row's other metadata, and accepts it write-only
(a read reports only that it is set and, in the key-management projection, its mask). On
grouped connection reads and refreshes (`?connection=true`), the connection's anchor row
key is authoritative; when the anchor has no key, a single unambiguous legacy key stored
on continuation member rows is reused, whereas distinct legacy keys across members refuse
targeted reads and refreshes (`409 provider_balance_key_ambiguous`) until the operator
saves one account key on the connection. OpenRouter's balance stays off until that key is
stored. Authenticated console administrators can run checks manually, and
OMC can refresh eligible stored connections on the scheduled quota interval. The public
demo does not run live refreshes. Stored refreshes follow the stored route
(`direct`/`none`, an explicit `proxy_url`, or OMC's inherited outbound proxy policy; the
management key always takes the inherited policy), while request-supplied `proxy_url`
overrides are permitted only alongside administrator-supplied draft credentials. Cached
observations are keyed by HMAC fingerprints covering the provider, key, and resolved
effective route, so changing the deployment outbound policy invalidates inherited
readings without disturbing explicit per-key routes. Disabled connections are omitted
from default cached balance listings (`GET`) unless a single connection is requested
by `provider_id`, and are skipped or refused (`409 provider_disabled`) on stored
balance refreshes (`POST`) unless `include_disabled: true` is specified.

DeepSeek's pricing window adds one credential-free egress: a daily background fetch of
`https://raw.githubusercontent.com/NateScarlet/holiday-cn/master/<year>.json` through the
same outbound policy. That calendar only labels the live window; saved price tiers and
historical costs stay on the bundled immutable calendar.

### Agent and MCP

The [capability executor](../agent-capabilities.md) owns authorization, approval and audit
for both Agent and MCP. Tools opt in to that surface; they do not inherit the plugin
host's authority. Secret input goes through private operator forms, never model-visible
arguments. Read-only SQL uses schema classification and a read-only connection;
redaction after a query is not a substitute for denying sensitive columns.

### Container updates

The console is socket-free, read-only and unprivileged. Only the updater sidecar has
Docker authority. Its authenticated API accepts a product name and the selected outbound
route; the updater chooses the image and container.
OMC replacements verify the signed manifest using the
compiled-in public key and pull its digest; a missing/invalid key never falls back
to trust. CPA replacements pull the running container's configured tag because OMC
cannot sign upstream releases. Version/digest pins are never upgraded.

The OMC outbound policy is encrypted separately from preferences and synchronized to
CPA's request proxy with the ordinary audited, revision-checked configuration write.
OMC-owned external clients use that policy without changing internal CPA or updater
connections. Individual provider and OAuth proxies retain their own routing semantics.
Browser-loaded resources and protocols without an OMC-controlled proxy adapter have
separate execution boundaries. Proxy credentials travel in the authenticated updater
control request and are redacted from job errors and logs; authentication alone does not
encrypt that connection.

Selected proxy or direct image downloads run in the updater, which verifies registry
content and streams an image archive to the local daemon. An independently networked
updater can temporarily join the console's network containing
the configured proxy container. It removes that attachment before replacement or handover,
while preserving networks it already belonged to.

A failed replacement health check restores the previous container and image tag.
Namespace dependents require coordinated rebinding; recovery details and limits are
in [Updates](../operate/updates.md#console-updates), publication in [Releasing](releasing.md).

## State and request lifetimes

One OMC replica owns each data directory. The normal SQLite writer pool serializes writes;
a bounded concurrent read-only SQLite WAL pool (`ReadSQL`, `mode=ro`, `query_only=1`) serves
hot read-only queries (`usage_facts`, `usage_events`, `usage_trends`, `audit`, `quota`,
`preferences`) in parallel without competing with ingestion writes, while maintenance takes
the write gate so ingestion waits instead of failing. Separate bounded read-only query and
maintenance connections do not authorize a second application replica. Migrations run forward
and back up the WAL-backed database consistently; audit events and price versions are
append-only. See the [SQLite runbook](../ops/sqlite-operations.md).

Discovery binds resources by stable, family-scoped evidence, not list positions or
key masks. Missing or rotated credentials must not rewrite historical attribution.
CPA writes use loaded revisions, explicit changed paths and an encrypted copy of the
stored file taken immediately before mutation. A failed copy blocks the write. High-frequency
idempotent settings and enablement switches project into `StateCoordinator` memory with
monotonic versions and coalesce under the same write gate across a 250ms write-behind window;
structural writes drain pending domains before reading or replacing `config.yaml`, and a
failed background flush attempts to reload CPA's authoritative state (marking the projection
unready for lazy re-fetch if CPA is unreachable) and broadcasts a secret-scrubbed
`sync_error` frame on `/api/events` while recording the deferred audit outcome.
[CPA integration](../cpa-v8-compat.md) explains adoption and legacy-layout handling.

High-frequency read endpoints (`healthz`, `plugins`, `system`, `overview`, `identity-directory`,
unfiltered `auth-files`, `quota`, `routing/models`, `/v1/models` gateway model lists, and
built-in per-family/OAuth static model definitions) share generation-invalidated singleflight
short-TTL read caches (`internal/api/read_cache.go`) layered over a cached per-instance
`management.Client` (`internal/cpa/management`) with client-level in-flight request coalescing,
pooled `zstd`/`gzip` decompression, passive `X-CPA-*` header harvesting, and single-GET
`/v8/management/config` decomposition. `StateCoordinator` projects `config`, `providers`,
`routing` (with `fresh=1` live reads), `logs/status`, `github-token`, `outbound-proxy`,
`plugins/settings` fast-path source reconciliation, `overview` key counts, `usage/events`
provider key masks, OAuth global alias rules, release GitHub token reads, and caller API key
lookups directly from memory without issuing CPA requests; synchronous config/routing saves
refresh the warm baseline in place (`ReplaceBaseline`) and targeted credential field patches
update the single credential entry in place (`updateCoordinatorAuthFile`), while filtered
`auth-files` lookups (`?name=` / `?auth_index=`) use CPA's native server-side selector filter.
When CPA's RESP `SUBSCRIBE usage` stream confirms `{"support_refresh":true}`, real-time
`{"refresh":true}` frames wake `StateCoordinator` immediately and invalidate cached
credential models and auth-file lists (`NotifyCPAReloadCompleted`) while keeping any
active bounded 30-second post-write `configWriteReloadGrace` safeguard intact, letting
scheduled idle polling relax to a 60-second safety net. Connected browser SSE streams
(`/api/events?since_version=<N>&since_epoch=<id>`) use `statecoord.Broker`'s bounded
version ring buffer keyed to a per-process server `epoch` so tab switches and brief
reconnects carry `missed_scopes` on the `ready` frame and invalidate only changed scopes
while falling back to broad reconciliation whenever the server epoch changes across
restarts.
`model-square` serves the last provenance sweep less the connections `StateCoordinator` already
holds as disabled; it peeks that memory only when loaded, so page reads never trigger a cold
configuration load. For authenticated non-demo HTML navigations, the SPA handler
(`internal/api/spa_bootstrap.go`) embeds a strictly secret-free, local-only bootstrap snapshot
(`window.__OMCPA_BOOTSTRAP__`, consumed and deleted once before React mounts; CPA-backed slices
are peeked strictly from already-warm `readCaches` with zero upstream network blocking) alongside
per-route `<link rel="modulepreload">` hints from `dist/assets/boot-manifest.json`; plaintext
keys, OAuth tokens, and credential editors never enter bootstrap payloads, read caches, the
browser's default-deny allowlist SWR persistence layer (`apps/web/src/shared/api/queryPersistence.ts`,
namespaced by `(basePath, version)` and bound to a cross-tab session epoch revoked on sign-out or `401`), or the
`content-visibility: hidden` route slot pool (`HOT_ACTIVITY_ROUTES`), which freezes
React Router's `UNSAFE_DataRouterStateContext`, `UNSAFE_LocationContext`, and
`UNSAFE_RouteContext` on inactive slots so hidden views perform zero re-renders during
intra-session navigation.

UI preferences are partitioned by ownership: deployment-wide policies and CPA-linked positional
or entity overlays live in SQLite `ui_preferences` (with large Playground documents loaded on
demand through `GET /api/v1/preferences/{key}` and omitted from HTML bootstrap and core
preference lists), whereas pure browser/device viewport geometry and transient workspace filters
persist directly in `localStorage` (`omc:pref:*`, adopting any legacy SQLite value once without
writing back).

HTTP caching is strictly tiered (`internal/api/http_cache.go`, `internal/api/analytics_cache.go`,
`internal/api/pwa.go`, `internal/api/custom_icons.go`): authentication, writes, streaming,
degraded responses, plugin-host proxies, raw configuration/credential downloads, and
`include_keys=true` reveals remain strictly `Cache-Control: no-store`; strictly secret-free
allowlist-projected read endpoints emit `Cache-Control: private, no-cache`, `Vary: Cookie`, and
a principal-bound strong `ETag` supporting `304 Not Modified`; content-addressed build assets,
font faces, and revision-pinned custom icons emit `immutable`.

[Quota auto-pause](../features/quota.md#auto-pause) evaluates account-level quota
headers from committed usage events. Traffic without usable headers can trigger a
targeted read on the existing quota refresh loop. Header evidence does not replace
stored quota observations. OMC records pause ownership and the required audit attempt
before changing scheduling in CPA. Recovery is limited to the credential OMC paused:
the live selector, provider and account fingerprint must still match. That fingerprint
is stored as a digest, and an explicit disable through OMC takes precedence over
automatic recovery.

Probe availability with AUTH, never with a pop. Persist and sanitize input before
deriving facts; report ingestion gaps rather than inventing events. Request details and decoded inbox rows have retention;
dashboard usage facts are permanent. Late arrivals must count once, and unpriced
usage must remain distinguishable from zero. [Pricing](../pricing.md) owns cost semantics.

Calendar presets are resolved on the deployment's clock and expressed as instants;
the browser does not reinterpret them in its own zone. Tier billing clocks and quota
reset windows keep their own semantics. Timestamps in older identity tables can be
seconds while usage timestamps are milliseconds; conversions belong at joins.

Dashboard, Insights, and Usage/Telemetry Trends endpoints share a bounded, process-local
analytics cache keyed by authenticated principal, normalized filter digest, and the
repository analytics watermark (with sealed historical segments verified against late
inserts). Cached responses emit `Cache-Control: private, no-cache`, `Vary: Cookie`, and
a principal-bound strong `ETag` supporting `304 Not Modified` revalidation; quota trends
remain live `no-store`. The `OMCPA_ANALYTICS_CACHE` environment variable controls this
layer: unset, empty, `1`, `true`, `on`, `yes`, or `enabled` keeps it enabled (unrecognized
values log a warning and default to enabled), while `0`, `false`, `off`, `no`, or
`disabled` bypasses the cache completely and restores `Cache-Control: no-store`.

Agent and Playground execution outlives a browser subscription. Reconnect to the
server-owned journal; only an explicit Stop cancels a running request. Persisted
conversation data is private; browser snapshots exclude model history and sensitive
raw tool results. A restart cannot resume a vanished in-process execution.

## Frontend and distribution

Routes own page state. Shared components and pure utilities do not import a page to
obtain general behavior. Dispose subscriptions, timers and observers by effect lifetime,
including development remounts. Use one dataset for desktop and phone presentations;
keep unsaved drafts separate from server refreshes. See [Design](design.md).

The production SPA ships with the application. Preserve the configured base path
through routing, assets, API calls and reverse proxies. Public CDNs are optional and
require a local fallback so an offline deployment still renders the console. The
console draws in the platform's own fonts and requests none from the browser; the
optional server-side font installer (`OMCPA_GOOGLE_FONTS_URL`) stores installed
library families locally. Plugin publishers may declare optional HTTP(S) logos; the
browser loads those directly, with bundled or neutral fallbacks when unavailable,
while the public demo withholds external plugin logos. On the server side, the console
already makes a defined set of external requests beyond CPA itself (such as release
checks, pricing and exchange-rate refreshes, and optional font installs). A Go build
without the frontend contains a placeholder, not a complete release; generated assets
are not committed.

The demo uses synthetic data and an explicit route boundary around the real console.
It must not call a live gateway or expose production data. Its dataset is generated
from the actual handlers. [Demo operations](../ops/cloudflare-demo.md) owns deployment and
replay details; [Testing](testing.md) owns verification layers and CI scheduling.
