# CPA integration contract

OMC requires **CLIProxyAPI (CPA) v8.1.29 or later** and communicates exclusively with its
`/v8/management` API (aside from CPA's exempted plugin-hosting paths). A gateway can run
CPA v8.1.29+ while still storing a legacy-layout configuration file; these are independent
facts. This guide covers the integration boundary, not a second catalog of CPA settings or
CPAMC features.

## Minimum CPA version and retired `/v0/management` reads

OMC does not issue any non-plugin `/v0/management/*` requests. Every retired v0 read maps
to its v8 contract (minimum CPA **v8.1.29**):

| Retired `/v0/management` read | v8 replacement | Notes |
| --- | --- | --- |
| `GET /v0/management/config.yaml` | `GET /v8/management/config.yaml?raw=true` | Added in CPA v8.1.29; returns untouched on-disk YAML bytes with strong `ETag` (`If-Match`-compatible), `Cache-Control: no-store`, `X-Content-Type-Options: nosniff`, and `X-CPA-SERVER-ID` for legacy layout detection and encrypted pre-write backups. |
| `GET /v0/management/config` | `GET /v8/management/config` / `GET /v8/management/config/config-version` (`If-None-Match`) / `GET /v8/management/config.yaml` | When `/v8/management/config` returns an authoritative v8 document (`"config-version": 8` with a strong SHA-256 `ETag` and present `"api-keys"`/`"oauth"` sections, or with omitted sections explicitly verified via `/v8/management/config/api-keys` or `/v8/management/config/oauth`), OMC decomposes all 7 `api-keys.*` families, `openai-compatibility`, and all 3 `oauth.*` rule maps without per-family subpath requests (partial gateways fall back to subpath reads). `StateCoordinator` reconciles via v8 config ETag / YAML revision checks with a bounded 30-second post-change reload-catchup deadline and 2-minute periodic runtime identity recheck; when CPA's live RESP `SUBSCRIBE usage` stream confirms `{"support_refresh":true}`, scheduled idle polling relaxes to a 60-second safety net while CPA's real-time `{"refresh":true}` frames wake reconciliation and invalidate cached credential models and auth-file lists immediately while keeping the bounded 30-second post-write `configWriteReloadGrace` safeguard intact. |
| `GET /v0/management/debug` | `GET /v8/management/config/config-version` | Probed directly with no `/v0/management` fallback: `404`/`405`/`501` reports `cpa_management_disabled`; `2xx` bodies other than integer `8` report `cpa_v8_required`; transient/401/5xx errors remain undecided. |
| `GET /v0/management/<family>-api-key`, `GET /v0/management/openai-compatibility` | `GET /v8/management/config` (single-GET decomposition) / `GET /v8/management/config/api-keys/<family>` | Since CPA v8.1.7, v8 JSON reads inject `auth_index` directly on each key (and on keyless `openai-compatibility` groups); OMC decomposes all families from a single authoritative root `/v8/management/config` response whenever available (falling back to per-family subpaths otherwise) and strips `auth_index` before writing groups back. |
| Plugin routes `/v0/management/<plugin>/*` & resources `/v0/resource/plugins/<id>/*` | Exempted by CPA | Preserved exclusively inside OMC's trusted Plugin Host boundary (`internal/cpa/management/client_plugin_host.go`, `internal/api/management_plugin_host.go`). |

## Discover capabilities, not version guesses

[`v8_gate.go`](../internal/cpa/management/v8_gate.go) probes `/v8/management/config/config-version`
directly and validates its value, not just a successful HTTP status. It never falls back to
`/v0/management`. A `404`, `405` or `501` response is classified as `cpa_management_disabled`
(v8 management routes disabled, no management secret configured, or gateway predating v8);
a `2xx` response whose body is not integer `8` returns `cpa_v8_required`; transient
network, `401` or `5xx` responses stay undecided (`unknown`) so temporary failures are not
cached. Optional newer features are detected by their actual endpoint/response behavior,
not by inventing data when a field is absent.

Plugin login discovery follows the identifiers declared in the installed-plugin list,
bounded by the [plugin DTO projection](../internal/api/management_plugin_projection.go).
On CPA v8.1.29 and later, registered entries in `/v8/management/plugins` also report
runtime `priority`, `fused` state, 64-character hex `artifact_sha256`, monotonic positive
uint64 `runtime_generation` (projected as a base-10 string in OMC's DTO so JavaScript clients
preserve 64-bit precision), and active `management_routes` (`method` + `/v0/management/<subpath>`,
empty when disabled or panic-fused, omitted when unregistered or unsupported). OMC projects
these fields with strict format, wire-safe path, and method-scoped reserved-path checks while
preserving explicit `0`, `false` and `[]` distinct from absent fields on older gateways.
Automatic upgrades from non-reserved `/v0/management/<subpath>` calls to scoped
`/v8/management/plugin-routes/<id>/<subpath>` fail closed whenever explicit
`X-CPA-Plugin-Generation`/`X-CPA-Plugin-SHA256` assertion headers cannot be enforced (including
reserved core routes, non-wire-safe paths, or gateways lacking v8 runtime identity), whenever a
v8 gateway attributes a wire-safe call to a plugin (via `X-OMC-Plugin-ID`, same-origin `Referer`,
declared `management_routes`, `/plugins/<id>` path hint, or a leading segment matching a listed
plugin ID) whose target is missing, fused, disabled, or lacks a valid `runtime_generation`, or
when `/v8/management/plugins` fails with a transient `5xx` error. Because automatic upgrades bind
hosted plugin pages to their own plugin ID by default, cross-plugin calls from a hosted page must
target the destination's scoped `/v8/management/plugin-routes/<id>/<subpath>` route or pass an
explicit `X-OMC-Plugin-ID` header. Unscoped `/v0/management/<subpath>` passthrough continues
only when no assertion headers are supplied and either the route is a reserved core path, the
gateway lacks v8 runtime identity (`404`/`405`/`501` or absent identity fields), the legacy path
is not wire-safe for scoped dispatch, or on a v8 gateway the request is completely unattributed
to any plugin.
The [shared identity resolver](../apps/web/src/shared/types/pluginOAuthProviders.ts) distinguishes
login entries from their owning plugin's credential identity and branding, while retaining
older single-entry declarations. A plugin that publishes `oauth_provider_entries` names
and draws each login portal for itself; the plugin-wide logo remains the fallback, so a
credential, quota or request row that only knows a provider key resolves the same artwork
the login card did. The declared `quota_provider` also identifies the plugin's credential
family when it differs from the login and plugin IDs; it does not add a login choice.
When a plugin declares several login entries, a credential list that reports each
credential's `oauth_provider` files it under the entry that issued it, with that entry's
name and artwork; a gateway that does not report it groups those credentials by type.
A plugin quota's bucket `description` and its `summary` are the only amounts the plugin
ABI carries, so OMC keeps both, bounded to one line of display text, in the stored
reading. OMC identifies the WorkBuddy quota contract by the plugin ID CPA selects,
independently of the sign-in portal. Its total credit balance governs availability;
base and extra buckets within that total remain visible as `is_display_only` windows.
A separate prepaid balance may keep the credential available when the cycle balance
runs out.
OMC does not infer undeclared credential families from naming similarities. Plugin logos
may be inline images or absolute HTTP(S) URLs loaded by the browser, independently of
OMC's egress network. A store entry CPA has not installed carries the same artwork as an
installed one: OMC projects the catalog under one image rule rather than withholding a
publisher's mark until installation. Plugin sign-in and management-page actions are
independent: an explicit sign-in request lets CPA determine the authorization flow, while
a registered page remains available separately. Device-code and redirect controls
appear only after CPA returns an authorization URL and session identity; incomplete
details produce an actionable error. If an incomplete response includes a session
identity, OMC cancels it before allowing another start; failed cancellation retains
the session controls and status polling until cancellation or a terminal status is
confirmed. The page action is disabled while any authorization is starting or
waiting, including another provider's attempt. CPA still owns login execution and
account matching. Targeted recovery for credentials owned by plugins with a
registered page remains unavailable.

Terminal OAuth failures retain CPA's actionable reason as a sanitized message of at
most 300 Unicode characters. Credential-bearing forms, callback parameters, session
identity, runtime auth IDs and email addresses are redacted before truncation. Pending
status reads carry only the normalized status. When CPA reports persisted-credential
completion fields (`auth_id`, `saved`, `adopted`, `recovery_stage`, `renewal_state`,
lifecycle flags, and adoption/verification errors) on a completed status read, OMC
resolves `auth_id` against live credentials to its browser-safe `name` / `auth_index`
reference, allowlists lifecycle enums, sanitizes adoption/verification errors before
truncation, and keeps raw `auth_id` out of the browser response.

Plugin-store translations are optional publisher metadata, not a plugin page's
language or installation identity. The [locale projection](../internal/api/management_plugin_projection.go)
decodes CPA's HTML entities once before bounding the allowlisted text and validating
URLs. Consumers still render the decoded values as text. The browser's
[shared metadata selector](../apps/web/src/shared/types/pluginStoreMetadata.ts) maps OMC's reading
languages explicitly, keeps Simplified and Traditional Chinese separate, and falls
back to base metadata per missing field. Cards, catalog-derived installed information,
confirmation names and search use that selection; IDs, provenance, trust and install
targets remain independent. Installed names and authors use catalog translations only
when the catalog source matches the installed copy. Older responses without translations
keep base metadata.

The stored layout is read independently via `GET /v8/management/config.yaml?raw=true`
before a configuration write. Reads do not migrate it. The first v8 write can make CPA
convert a legacy file, including reformatting and handling unknown sections; preserve the
exact pre-write file before asking CPA to do that. Because CPA v8.0.31–v8.1.28 answer `8`
on `/v8/management/config/config-version` while ignoring `?raw=true` (returning v8-projected
YAML alongside the SHA-256 `ETag` of the untouched on-disk bytes), `StoredConfigYAML` requires
a strong 64-hex SHA-256 `ETag` matching the response body bytes and refuses any missing, weak,
or mismatched `ETag` with `ErrManagementV8Required` (`cpa_v8_required`) before saving a backup
or sending a write. Whole-family provider writes likewise require a strong `ETag` on
`GET /v8/management/config/api-keys/*` so the read snapshot binds to the exact `If-Match`
revision; any reverse proxy or intermediary between OMC and CPA must preserve strong `ETag`
headers across both `/v8/management/config.yaml?raw=true` (and `/v8/management/config.yaml`)
and `/v8/management/config/*` (including `/v8/management/config/config-version` and every
`/v8/management/config/api-keys/*` family route). If an intermediary strips or weakens the
`ETag` on a family read, OMC fails closed with `ErrConfigRevisionProofMissing`
(`provider_revision_proof_missing`) rather than misreporting `cpa_v8_required`.

## Read and write boundaries

Ordinary browser responses are projections in [`internal/api`](../internal/api),
not native CPA payloads. Preserve absent, unknown, explicit zero and explicit false
where the upstream distinguishes them. Secrets use the dedicated audited reveal path;
provider and client-key identity must not depend on a masked display value.

Configuration editing uses the loaded revision and names only the paths the operator
changed. Serialize writers, validate the change set, keep the encrypted stored file,
then perform the upstream write and read back the result. Refuse a stale revision as
`config_conflict` and a rejected value as `config_rejected`; do not overwrite unrelated
settings to make the operation succeed. Restore also backs up the file it replaces.
High-frequency scalar, caller-key, provider-enablement, auth-file status and global OAuth
rule toggles apply optimistically to `StateCoordinator` and coalesce within a 250ms
write-behind batch under the same serialized backup-and-write gate (callers requiring
synchronous persistence pass `X-OMC-Sync: 1`); structural saves and Agent writes flush
pending batches first so revisions and readbacks never observe unpersisted drift.

External file edits and writes through other management clients are reconciled outside
the write gate by combining CPA's real-time RESP `SUBSCRIBE usage` push signals with
lightweight conditional probes on `/v8/management/config/config-version` (`If-None-Match`).
When the RESP subscription is live and CPA has confirmed `{"support_refresh":true}`, CPA
broadcasts `{"refresh":true}` strictly after completing `reloadClients`/`refreshAuthState`
or auth-file mutations; OMC wakes `StateCoordinator` immediately, invalidates cached
credential models and auth-file listings (`NotifyCPAReloadCompleted`) while keeping any
active bounded 30-second post-write `configWriteReloadGrace` safeguard intact (since
`{"refresh":true}` does not identify a config revision), relaxes scheduled idle
`config-version` probes to a 60-second defensive safety net, and backs off empty
pull-queue backfill sweeps progressively.
When push refresh is inactive (for example `usage.mode = pull` or `off`), `StateCoordinator`
reconciles on its 5-second interval via conditional `config-version` probes and keeps a
bounded 30-second reload-catchup deadline after startup or any ETag or revision change
during which unchanged `304` ticks still re-check runtime credential and API-key identity
(using two parallel calls — `GET /v8/management/config` + `GET /v8/management/credentials` —
when `/config` proves complete `api-keys` coverage) and reuse the fetched snapshot directly when drift is
detected; grace closes only after one successful post-deadline identity check against the
same coordinator baseline generation confirms no further drift, after which steady-state
ticks return to zero-overhead `304` short-circuiting with a low-frequency 2-minute periodic
runtime identity recheck so hot reloads finishing beyond 30 seconds still converge
automatically. The credential model cache likewise defers caching `/credentials/models`
results for up to 30 seconds (`configWriteReloadGrace`) after a strong ETag write or
transition. Automatic
fallback to a single `GET /v8/management/config.yaml` revision check per tick occurs when
the baseline lacks a strong `ETag`, a `200` probe omits or weakens its strong `ETag` (or a
`304` response carries a weak or mismatched `ETag`—when OMC already holds a strong baseline
`ETag`, a conditional `304` without an `ETag` header is treated as reliable and does not
fall back to YAML), the gateway answers a conditional probe with `404`, `405` or `501`, or
it returns a non-`200`/`304` `2xx` or non-`8` probe response; other HTTP errors—including an
intermediary proxy rejecting `If-None-Match` with `412`—propagate as refresh errors rather
than falling back to YAML reads, and operators behind such proxies can manually disable
conditional probing by setting `OMCPA_STATE_CONDITIONAL_REFRESH=false`. A changed baseline
replaces the full in-memory projection before connected consoles are notified; failed reads
retain the last successful baseline and are retried. Pending write-behind batches and
synchronous config saves verify their baseline before writing: when the warm baseline proved
that `?raw=true` matches `/config.yaml`'s strong SHA-256 `ETag`, conflict checking runs
directly on the mandatory pre-write `StoredConfigYAML` (`?raw=true`) backup read via
`WithExpectedStoredETag`, avoiding an extra pre-write `GET /config.yaml` round trip; older
or partial baselines fall back to a live `ConfigYAML` revision check.

OMC's CPA management and inference HTTP transports negotiate `Accept-Encoding: zstd, gzip`
with pooled decoders (`internal/cpa/management/transport_compress.go`,
`internal/cpa/gateway/client.go`) so CPA v8.1.36+'s native zstd compression cuts JSON wire
traffic automatically without touching streaming responses or `Range` reads. Targeted
credential lookups and field-patch verifications pass CPA's native
`GET /v8/management/credentials?name=...&auth_index=...` server-side filter so large fleets
transfer only the targeted credential instead of the entire credential list, and every
authenticated 2xx `/v8/management/*` response passively harvests `X-CPA-SERVER-ID`,
`X-CPA-Version`, and `X-CPA-Build-Date` headers so `system` and `ranking` reads avoid
redundant `GET /v8/management/server/server-id` round trips once any authenticated call has
completed.

The visual editor exposes shared Claude header and OAuth login scope settings through
the [configuration schema](../apps/web/src/shared/types/configSchema.ts) and the existing change-set
path. When `oauth.providers.claude.oauth-include-create-api-key` is omitted from the
saved baseline, it stays omitted while matching CPA's default (`true`) and persists an
explicit `false` opt-out; saved explicit values follow the baseline-aware writer
(enabling a saved `false` sends an explicit `true` patch). CPA owns authorization URL
scope assembly. Native-client entrypoint labels extend CPA's built-in entries and still require
its other strong request signals; an absent or empty list adds no custom entries.
CPA owns normalization (trim, lowercase, drop blanks and duplicates in order) and
request detection; OMC accepts the gateway's saved readback without maintaining a
client catalog or detection policy.

User-keyed phrase maps (`string_map` fields such as provider `sensitive-words-replace`)
are replaced or deleted as whole mapping values at their configuration path rather than
placing free-form phrase keys into URL path segments; an empty replacement string stays
explicit (`""`) so CPA deletes the phrase, while clearing all entries removes the key.
CPA owns phrase normalization, prompt sanitization and Anthropic refusal-fallback
injection (`upstream.claude.server-side-fallback`), reporting the serving model in
responses and usage records when a fallback fires.

The deployment identity (`server.server-id`, `GET /v8/management/server/server-id` and
the `X-CPA-SERVER-ID` management response header) is a non-secret deployment UUID
distinct from any Home node identifier. OMC reads it through the existing admin system
surface and omits it when the gateway predates support or is offline. Because CPA's
management write handler silently allocates a new UUIDv4 when `server.server-id` is
missing, blank or invalid, OMC validates a nonzero hyphenated UUID before sending
configuration patches, refuses patch-level removal of `server.server-id`, leaves the
key untouched on unrelated edits, and displays the lowercased value read back from CPA
after saving rather than echoing the submitted input.

A multi-path change can require several CPA calls (merge, map replacement, deletion).
It is not an upstream atomic transaction. Pre-write backup and honest failure/readback
reporting matter precisely because an earlier call can succeed before a later one fails.
Do not promise rollback that CPA cannot perform.

Provider credentials are edited within their v8 groups. Preserve group metadata,
unknown fields and sibling keys when changing one credential; array order is not
identity. The API Connections console manages each stored CPA v8 configuration group
as one connection (`?connection=true`), while routing, usage attribution and
non-connection callers keep their per-key positional runtime identities. Separate
stored groups are never auto-merged. Group writes verify full credential membership
(`expected_auth_indexes`) before deleting or replacing keys, mutate stored groups
directly without flattening away group defaults or per-key overrides, refuse protocol
moves into `openai-compatibility` that would drop mixed enabled states, model
exclusions, distinct per-key retry/cooling policies or per-key
endpoint/header/prefix/priority/model overrides, and remap positional overlays and
balance pins atomically in SQLite after verified readback. Before patching CPA for a
grouped create, update, delete or protocol move, OMC durably records a secret-free
write-ahead remap intent in SQLite (aborting before touching CPA if persistence
fails), discards the intent if CPA refuses the patch, and clears it in the same
SQLite transaction as the verified overlay commit. If post-write readback lags or
fails (`502 provider_metadata_unverified`) or local overlay persistence fails after an
accepted CPA write (`500 provider_commit_partial`), the intent remains durable across
restarts, blocks conflicting positional writes on affected families (`503
provider_metadata_unverified`), and reconciles automatically once CPA's v8
configuration view confirms the new layout; uncommitted prepared intents stay pending while
their `If-Match` patch could still land and are discarded automatically only once the
in-flight window (or post-restart grace window measured from process startup) elapses with
the source still unchanged (and, for uncommitted deletes, still sitting at its recorded
index with an unshrunk family count). An uncommitted delete
whose exact source disappeared stays pending whenever the source was a same-key, keyless,
shared-auth-index, or same-name/same-endpoint compatibility sibling, whenever the family
did not shrink, or whenever preceding prefix entries shifted, rather than guessing from
post-hoc layout. Operators can inspect any blocked intent via
`GET /api/v1/management/providers/pending-remaps` (which reports secret-free diagnostics,
`manual_resolution_ready`, live CPA family count, strong `config_version`, `source_present`,
`prefix_matches`, `next_matches`, and ordered group-identity-bound `live_membership_tokens`)
and resolve it explicitly under the provider write gate and audit trail via
`POST /api/v1/management/providers/pending-remaps/{id}/resolve` using `action: "reconcile"`,
`"apply_shift"`, or `"discard"`. `"discard"` refuses uncommitted intents while the local
waiting window has not elapsed or while CPA's live strong `config_version` still equals the
intent's `BaseConfigVersion` `If-Match` precondition (`409 provider_metadata_unverified`),
and both `"apply_shift"` and `"discard"` require confirming the inspected layout with
`expected_membership_tokens` (or `expected_config_version` when the family is empty or
holds indistinguishable siblings) so stale or reordered operator decisions fail with `409
provider_stale_identity`. For delete remaps, `"apply_shift"` requires a CPA-acknowledged
(`committed: true`) delete — refusing unacknowledged (`committed: false`) deletes with
`409 provider_metadata_unverified` because a live CPA snapshot cannot prove whether OMC's
delete or an external sibling removal/edit occurred — and additionally verifies that CPA no
longer holds the source group, that all recorded preceding positions still match
(`prefix_matches: true`), and that the entire surviving suffix whose overlays will shift
still matches in order (or that a tail delete shrunk the family to the recorded index,
`next_matches: true`). If a delete is unacknowledged or if preceding positions or any
shifting survivor changed, use `"discard"` once `manual_resolution_ready: true` to clear
the blocked intent without shifting overlays, and then inspect and re-save affected
provider overlays (names, websites, icons, test models, and balance keys/pins) through
the ordinary provider management endpoints while keeping concurrent edits paused. Both
automatic reconciliation (`reconcile`) and `"apply_shift"` likewise hold pre-upgrade delete
intents created before full prefix/suffix tracking whenever preceding positions
(`expected_index > 0`) or multiple surviving positions beyond the single immediate
successor cannot be proven; use `"discard"` to unblock the family and then inspect and
re-save any affected provider overlays. Verified overlay
shifts and intent removals commit atomically in SQLite. Because `providerWrites` serializes
OMC's own writers and cannot lock independent external CPA clients, operators should avoid
concurrent direct CPA edits to the affected family while inspecting and resolving a pending
remap. Before downgrading OMC to an older release that predates keyless readback support,
inspect `GET /api/v1/management/providers/pending-remaps` and drain all pending remaps on
the current version first. Client access keys and upstream provider keys occupy different
configuration trees.

API-key connection reuse is credential-scoped, not a global or OAuth policy.
The API Connections editor keeps the group's connection-pool default separate from
each key's raw override, with inheritance resolved per field. A missing or null key
field inherits the group; an empty block remains an opt-in, and explicit false
and zero remain explicit. Removing a key block restores inheritance, not a forced
off state. Unrelated edits keep the original block ownership, including an
explicit override equal to the current group value: collapsing it would change
what happens when the group default is edited later. Pool writes use the same
provider write gate, configuration revision checks and encrypted pre-write backup.

The trusted Plugin Host is a separate native-response boundary; its fixed origins,
credential separation, audit and write-backup requirements are in
[Architecture](dev/architecture.md#trusted-plugin-pages). It is not permission to add
native responses to the ordinary facade or an arbitrary HTTP proxy.

Claude credentials on CPA v8.1.12 and later may carry `organization_type` and
`rate_limit_tier` in the credential list, including its disk fallback. OMC exposes
only recognized values in its credential facade. These fields are
[quota plan hints](features/quota.md#quota-refresh); the credential list does not
report subscription status.

## Credential recovery evidence

The credential facade and Agent reads share a bounded renewal/recovery projection.
Missing lifecycle fields remain unknown, not healthy. Quota reads, SIWC local status,
runtime adoption, successful inference and automatic renewal are independent evidence.
Refresh failure projection retains only allowlisted codes and an HTTP status, never
provider messages, OAuth codes, account profiles or native credential bodies.

Selected-credential sign-in resolves the name/index pair before asking CPA to pin the
account. The sign-in provider must be the credential's own provider or the issuing
login entry CPA reports for it (`oauth_provider`); any other provider or entry is
refused. Lifecycle fields are required evidence of support, and the auth-url response
must acknowledge the same target ID before OMC releases the login URL: a provider
handler can otherwise ignore the selectors even on a gateway with lifecycle fields.
Missing support, acknowledgement or endpoints must refuse recovery, never restart it
as ordinary login. CPA owns account
matching, exchange and persistence, including refusal of a different account.

Inference verification is a separate, explicitly confirmed token-consuming action;
post-login verification defaults to false. Both paths require audit admission before
execution. A completed sign-in is not proof of inference or automatic renewal, and a
failed summary read after completion is reported as a read failure, not a rolled-back
login. When verification confirms `verified=true` and post-verify readback affirmatively shows
no credential-level cooldown remains for the same unique credential, OMC releases its
locally observed credential-scoped cooldown evidence captured before verification began
while preserving independent per-model and force cooldowns, and attempts a best-effort
bounded refresh of the credential's quota reading; a failed, deferred, or skipped refresh
keeps the prior reading and does not fail the verification. CPA's live auth-file projection
stays authoritative when it shows a credential cooldown has already been lifted. When CPA
answers `409 verification_not_applied`, OMC preserves that outcome distinctly without
clearing local cooldown evidence or exposing upstream bodies. Recovery and verification
remain operator-driven browser actions; Agent reads receive the same safe evidence
without OAuth interaction material.

## Where the live contract is defined

| Concern | Source |
| --- | --- |
| Endpoint handling and configuration changes | [`internal/cpa/management`](../internal/cpa/management) |
| Layout parsing, masking and lossless node edits | [`internal/cpa/configyaml`](../internal/cpa/configyaml) |
| Configuration editor fields and validation | [`apps/web/src/features/config/components`](../apps/web/src/features/config/components) |
| Credential discovery and stable identity | [`internal/cpa/discovery`](../internal/cpa/discovery) |
| Usage wire evidence and accounting | [`internal/usage`](../internal/usage) |
| Quota observations | [`internal/quota`](../internal/quota) |

Use these declarations and their owned fixtures when evaluating a new CPA release.
Read the upstream change and check the exact operation affected: optional reads,
field presence, credential grouping, revision conflicts, write preservation and
secrets. Extend the smallest existing contract case rather than maintaining a
spreadsheet of mirrored routes and version introductions.

## Structured request-usage evidence

The usage decoder retains the allowlisted structured observations published by CPA's
existing queue: modality and cache-TTL counters, cache and tool details, requested and
observed image settings, media counts, iterations, upstream costs and execution metadata.
[`structured_details.go`](../internal/usage/structured_details.go) owns the field schema
and capture bounds. Invalid or shortened observations set `is_partial`; an absent field
stays unknown, while explicit zero and false survive storage and projection. Named
TTL/tool counters are also allowlisted; unrecognized names make the capture partial
rather than opening a free-text export path.

Evidence is saved with the request in `usage_events.structured_usage`, follows request
retention, and is immutable after insertion. Historical rows remain NULL; no inbox replay
or backfill is implied. The single-request API and Agent/MCP `requests_get` expose bounded
typed projections. Lists and permanent aggregate facts do not acquire this detail payload.

Request lists and detail also project a supported plugin's primary meter as
`plugin_usage`. OMC matches CPA's execution label (`plugin:<id>`) and accepts only
measurements registered for that ID. WorkBuddy reports `omc-workbuddy-oauth:credits`
with unit `credits`. The execution label identifies the metering contract, not the
publisher. A missing measurement leaves its value absent; an observed zero is
preserved, and the console prints the request's model-pricing estimate whenever the
meter reported nothing. Plugin measurements do not contribute to aggregate usage or cost.

These observations are independent of the canonical disjoint token partition. Iteration,
modality and cache-TTL counters must not be added to existing totals. Upstream-reported
amounts retain their published units and remain separate from OMC's locked price-book
estimate; they neither introduce tariffs nor reprice stored requests. Image settings
requested by a caller are not evidence of the settings observed upstream.

## Adoption and coexistence

Installing OMC must not rewrite or upgrade an existing CPA deployment implicitly.
Keep its files, auth directory, network topology and other panels intact.
Authentication probes must never pop the queue.

[Standalone](install/standalone.md#other-management-panels) covers coexistence choices.
[SQLite operations](ops/sqlite-operations.md) covers encrypted configuration copies
and manual recovery of legacy layouts. [Quota and warmup](features/quota.md) covers current
credential/quota controls and their limitations.
