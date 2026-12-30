# Quota and warmup

## Quota refresh

Quota observations are initiated server-side against fixed provider
endpoints (`internal/quota/service.go`) or CPA's plugin quota endpoint. **Console Settings →
Data** (`omc_quota_auto_refresh`) controls automatic post-reset reads and scheduled
sweeps, and automatically clears CPA cooldowns when recovery times have passed or a
fresh reading confirms restored capacity: all-required providers require room across
every window, while independent-pool providers such as Antigravity require at least one
independent model pool to state complete positive capacity. That capacity-restored
release skips Copilot (both built-in and plugin-hosted), is credential-wide, and is
withheld while any model on the credential is still resting; cooldown-expiry sweeps
still clear expired cooldowns on enabled credentials.
Claude quota reads serialize and respect `Retry-After` backoff.
Global automatic quota refreshes (scheduled sweeps and post-reset reads) skip
Meta Muse and built-in GitHub Copilot; both download their stored credential token from
CPA only after a fail-closed per-credential audit and dispatch the upstream
probe (`api.meta.ai` or `api.github.com`) through CPA's `api-call` endpoint.
Copilot credentials advertised by a CPA quota plugin continue using CPA's plugin
quota endpoint (including automatic refreshes) without downloading stored tokens,
and grouped Copilot plugin windows evaluate as independent pools. Automatic
capacity-restored CPA cooldown clears skip Copilot (both built-in and plugin-hosted);
cooldown-expiry sweeps still apply to enabled Copilot credentials with expired cooldown
evidence, and operators and agents can clear Copilot cooldowns explicitly through the
audited action.
For labeled Copilot credentials, snapshot ownership binds the normalized GitHub
label fail-closed (no legacy label-less fallback, and no auto-pause migration);
one refresh after upgrading writes the label-bound fingerprint and restores current
live quota readings without stitching pre-upgrade label-less Trends history or
forecast inputs across the ownership boundary.
An operator-configured Meta window warmup task may still perform an audited
Meta quota read after reset; built-in GitHub Copilot quota refreshes only on manual
request.
Codex and Claude credentials also update their standard account-level quota
windows and reset instants in real time from upstream response headers carried
by ingested usage events, preserving previously observed subscription plans,
reset credits/grants, and model-scoped windows while notifying open console
views immediately when readings change.

Each Claude credential reuses the subscription plan from its last successful profile
read for six hours; standard usage windows also update from upstream response headers,
while extra usage and balances update whenever a usage read succeeds. A live profile read runs on the first refresh after startup, after
the six-hour window expires, or when CPA replaces the credential at the same runtime
index. If the profile endpoint returns HTTP 429, the refresh stops before reading usage
and enters the provider pause, during which deferred refreshes contact neither endpoint
and keep the credential's cached profile plan when available. A failed or unusable
profile response also keeps the last profile observed for that credential in the
current process. Without that observation, a successful usage read uses recognized plan
metadata from CPA's credential list when available, or leaves the plan tier unknown.
If usage fails or the read is deferred, the refresh preserves an available stale
local plan before using CPA hints. CPA hints do not establish whether a subscription
is active; a live or cached profile takes precedence, including when it resolves to Free.
After a detected credential replacement, the previous credential's stored plan and
usage windows are withheld until live reads succeed for the replacement. The profile
is retried on the next refresh permitted by backoff.

## Cooldown scope

CPA cools a credential or one of its models. The Quota page lists a
model-scoped cooldown with its own recovery and retry instant and the gateway's backoff
level, and reports it as partial: the credential keeps serving its other models. Spellings
that resolve to one upstream model - a mixed-case id, or an OAuth alias recorded before CPA
resolved it - are listed once, keeping the later recovery time. When CPA's live credential
projection affirmatively reports a credential available, quota reads reconcile stale local
credential-scoped cooldown evidence up to the pre-read watermark without issuing a
credential-wide CPA reset, leaving independent model cooldowns intact.

## Window warmup

OAuth management's **Warmup settings** drawer holds warmup
tasks. A task names one credential and one trigger: after a quota window resets, daily at
a chosen time and zone, or every N hours from an anchor. Its model stays empty by default:
the run then uses the credential's cheapest model priced above zero, so the request neither
burns a premium model nor lands on the free model that starts no window; when the book
prices none of them, the lightest name answers. An OAuth model alias counts as the model it
reaches, and the alias is what is sent. A run is a credential-pinned text completion through
CPA's `credentials/verify`, so a successful run is recorded as `ok`. Window tasks read the
credential's quota first and retry a failed read after five minutes; GitHub Copilot
credentials (both built-in and plugin-hosted) and display-only windows are excluded
from window warmup triggers (pre-existing legacy tasks can still be disabled without
changing their target or trigger), and Meta window tasks record a fail-closed
per-credential audit before each quota read. Before rolling back to an older OMC
version against the same SQLite database, disable any still-enabled legacy Copilot
window warmup tasks and wait for in-flight runs to finish.

## Warmup safety

A run's record is written before the request is sent, and a run whose
record cannot be written is not sent. A run reads its task again as it starts: a task deleted
a moment earlier sends nothing, one switched off does not run on schedule, and a task cannot
be deleted while its run is in flight. Disabled and unavailable credentials are refused as
`credential_disabled` and `credential_unavailable` instead of being woken. An outcome left
uncertain by the transport or by an OMC restart is recorded as unknown and never resent
automatically. Each task keeps its newest 50 run records.

## Auto-pause

OAuth management's **Auto-pause** drawer (`omc_quota_auto_pause`) configures global 5-hour,
weekly, and monthly used-percentage thresholds (`1–99%` active; `100%` or unset disables
pausing), with optional per-credential overrides (`inherit`, `custom`, or `off`) in the
credential details drawer. The console states each rule as remaining quota with a per-window
switch: "stop scheduling when remaining quota reaches 10%" stores a used threshold of `90`.

Auto-pause applies to every credential whose quota is read as an account-wide five-hour,
weekly, or monthly window: Codex, Claude, Kimi, xAI, Devin, Meta, and Google AI Ultra.
Disabling such a credential is a faithful expression of any of those windows' thresholds, and
`capabilities.auto_pause_supported` reports the same rule to the console, which hides the
per-credential editor on credentials it does not cover. A window is identified by the kind
the provider declares, or by its length when it declares only a duration — Meta reports
`window_duration_mins`, so its 300-minute window is the 5-hour window, and a 28-to-32-day
span without a declared kind is the monthly window. A declared kind wins over a similar
length: a window a provider calls custom keeps that verdict even when it is close to five
hours or a month. A provider's other windows stay out of it: a model-scoped quota, a
model-group pool, or a daily bucket never gates.

Antigravity and plugin credentials publish one quota pool per model group instead. A pool
exhausting says nothing about the models another pool still serves, and OMC's only
scheduling write disables the whole credential — CPA exposes no per-model or per-pool
write, and its provider-wide `oauth.excluded-models` list would affect every credential of
that provider. Pausing those credentials is therefore unoffered rather than approximated.
Built-in GitHub Copilot (when not hosted by a CPA quota plugin) publishes only
its monthly Premium allowance as a display-only window; spending it does not
stop the credential from serving included models, so auto-pause is not offered
for built-in Copilot either, while plugin-hosted Copilot credentials follow the
plugin model-group rule above.

When an eligible window meets or exceeds an active threshold (`1–99%`) and reports a valid
future reset time, OMC disables the credential in CPA and re-enables it automatically after
the latest breached reset window plus a 60-second grace period. Redeeming a reset credit can
resume the credential earlier when a fresh reading confirms that no enabled threshold is
still breached. A manual disable through OMC takes precedence; a manual early resume
suppresses re-pausing for that reset cycle. If the credential identity changes while paused,
OMC records the mismatch in the audit log and leaves enablement to the operator.
