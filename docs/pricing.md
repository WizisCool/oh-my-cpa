# Pricing and usage accounting

OMC estimates request cost from a versioned price book. It does not invoice upstreams.
The price effective at the request's timestamp is locked during ingestion; later
catalog downloads, edits and credential changes must not rewrite that evidence.

## Price selection

OpenRouter's public model catalog is the only automatic source, fetched from fixed
server-side OpenRouter URLs. For matched, linked, and top-suggested OpenRouter models,
sync also resolves provider-level endpoint rates (preferring standard-tier first-party
or mainstream consensus hosts over promotional/flex/quantized resellers), stores the
chosen endpoint provenance alongside the rate. An empty endpoint list falls back to the
model-level catalog entry; a failed lookup retains an existing verified endpoint rate
when available. A persisted CPA
catalog defines configured gateway routing and provider membership. Execution models
and serving channels observed in recorded traffic (such as runtime-selected thinking-effort
variants or pass-through models not enumerated by static discovery) extend **observed
pricing membership** so those models can be priced, channel-scoped, and backfilled;
usage-derived models and providers describe observed pricing membership rather than
authoritative current gateway routing configuration.

- **Auto** follows a safe catalog match.
- **Linked** follows the OpenRouter identity the operator selected.
- **Custom** preserves operator-entered rates and tiers across synchronization.

Suggestions are advisory, not matches. Name similarity or a reasoning-effort suffix
must not silently select a price. Ambiguous OAuth aliases remain visible without an
automatic match; explicit links and custom prices remain authoritative. Matching is
deterministic; its normalization and precedence belong to
[`internal/pricing`](../internal/pricing), not a duplicated vendor table here.

OpenRouter's synced catalog also supplies model specifications, modalities, supported
parameters, reasoning metadata, knowledge cutoff, and Hugging Face identifiers stored in
`pricing_upstream_catalog` for Model Square and workspace context readouts; pricing and
metadata matching stay separate so effort suffixes never alter automatic billing.

A channel-specific custom price overrides the shared model price for that channel.
Removing an override appends a tombstone so later requests use shared pricing without
changing older costs. Mode changes update the price and pin together; switching to an
automatic/linked price requires usable catalog evidence. Sync and operator writes
share a lock and reread pins after downloads, so a concurrent operator choice wins.

## Quote semantics

Rates are USD per million tokens. A quote selects one applicable tier, applies model
and channel multipliers as exact fractions, then rounds once, half-up, to USD nanos.
The implementation is [`quote.go`](../internal/pricing/quote.go); browser previews use
[`pricingDisplay.ts`](../apps/web/src/shared/types/pricingDisplay.ts) against the same cases.

A tier can constrain prompt size, service tier and time of day. All its conditions
must hold. Selection prefers a service-tier rule, then the highest prompt threshold,
then a windowed rule, then stored order. Tiers do not stack; priority long-context
pricing must be represented by one tier with both conditions. Omitted rates inherit
the base policy; explicit zero remains zero.

Time windows are half-open and can cross midnight. They use the request timestamp
and the tier's IANA billing zone (UTC when absent), not the browser or deployment's
display clock. A time window can optionally restrict active ISO weekdays (`1`–`7`,
Monday–Sunday), exclude a built-in offline public holiday calendar (`cn`, covering
announced statutory off-days for 2025–2027 while leaving weekends as Saturday/Sunday;
dates outside those bundled years are treated as ordinary calendar days unless also
listed in `exclude_dates`), and exclude custom civil dates or inclusive date ranges
(`YYYY-MM-DD` or `YYYY-MM-DD..YYYY-MM-DD`) evaluated against the request instant's
own civil date in that billing zone. A malformed or unrecognized zone, calendar
name, or date rule fails closed rather than silently falling back.

Service-tier evidence is provider-aware. For Codex, a nonempty final outbound tier
wins, followed by a nonempty client tier; explicit `auto` selects no lane and does
not fall through. Other cases use non-`auto` response evidence then request evidence.
Historical snapshots without a stored selection retain their original policy.
`fast` and `priority` are not automatically synonyms: a price lists the names it covers.
See [`service_tier.go`](../internal/pricing/service_tier.go) for the resolver.

When OpenRouter omits a cache rate, the importer uses its prompt rate, not free cache
usage. Missing values and zero have different meanings throughout pricing.

## Recorded evidence and retention

The insertion transaction stores the chosen price/channel versions, selected tier
and final amount. Versions are append-only. A missing price or unresolved accounting
produces unpriced usage, with an absent cost; totals excluding it must disclose that
they are partial. Editing a price cannot manufacture missing accounting evidence.

CPA's validated complete token-accounting breakdown partitions input into uncached,
cache-read and cache-write, and output into non-reasoning and reasoning. Count
reasoning exactly once; never add it universally to a vendor's completion total.
Absent canonical evidence uses legacy accounting. Supplied but invalid, unsupported
or unresolved evidence is preserved and stays unpriced rather than guessed.
See [`accounting.go`](../internal/usage/accounting.go).

Permanent usage facts retain aggregates after request detail expires. Cost explanations
must use the locked snapshot rather than today's price, today's provider layout or an
inferred service tier from latency. Display currency conversion is presentation only;
recorded costs remain USD. Recorded API-equivalent consumption is separate from
subscription quota; estimated quota window capacity scales recorded request-time costs
and tokens over the upstream used percentage.

## Extending pricing

Business operations live in [`internal/operations/pricing.go`](../internal/operations/pricing.go),
versioned storage in [`internal/repository`](../internal/repository), and parsing,
matching and quoting in [`internal/pricing`](../internal/pricing). Console and Agent
use the same operations. Verify the changed accounting or matching claim in its owning
suite; do not add a browser test to re-prove arithmetic. Follow [Testing](dev/testing.md).
