package api

import (
	"net/http"
	"strings"
)

// The public demonstration is a deployment of the ordinary server with a fixture
// behind it, which means every route exists and is reachable. Hiding a button in
// the browser therefore cannot be the boundary: the route has to answer for
// itself. This file is that boundary.
//
// The classification is total and the test suite proves it: every route the
// router registers must appear in the table below, so adding an endpoint forces a
// decision instead of inheriting one. At runtime an unclassified route is
// refused, so the failure mode of a gap is a blocked feature rather than an
// exposed one.
const (
	// demoHeader marks every response the demo serves, so a caller that never saw
	// the injected page configuration can still tell what it is talking to.
	demoHeader = "X-OMCPA-Demo"
	// demoBlockedHeader marks a refusal specifically, for a caller that never reads the
	// body: the browser turns it into "not available in the demo" rather than a generic
	// permission error.
	demoBlockedHeader = "X-OMCPA-Demo-Blocked"
	// demoRefusedCode is the machine-readable half of a refusal, in the shaped this
	// facade already uses elsewhere (`{"error": ..., "code": ...}`). A caller must be
	// able to tell "the demo does not do this" from "you may not" and from "it failed"
	// without matching on English prose.
	demoRefusedCode = "demo_operation_refused"
	// demoPersistenceHeader marks a request that would have changed durable state
	// in a self-hosted deployment. A demo holds its writes in memory, so the
	// answer is one the caller has to be told not to trust as permanent.
	demoPersistenceHeader = "X-OMCPA-Demo-Persistence"
)

const (
	demoValue         = "active"
	demoNotPersisted  = "none"
	demoBlockedReason = "demo mode"
)

// demoVerdict is what the server does with one route while demo mode is on.
type demoVerdict int

const (
	// demoAllow serves the request. Reads answer from fixtures; a write answers
	// from the fixture's in-memory state, so a visitor sees the feature work while
	// nothing durable and nothing real changes.
	demoAllow demoVerdict = iota
	// demoRefuse answers 403 and never reaches the handler.
	demoRefuse
)

// demoPolicyRule classifies one route. pattern is a chi route pattern, with
// `{param}` segments standing for exactly one path segment.
type demoPolicyRule struct {
	method  string
	pattern string
	verdict demoVerdict
	// reason is why the route is refused, phrased for an operator reading the API
	// response rather than for a developer reading this file.
	reason string
}

// demoMatch is how a request met the classification.
type demoMatch int

const (
	// demoMatchNone means nothing in either list describes the request. The caller
	// treats it as a refusal; see demoGuard.
	demoMatchNone demoMatch = iota
	// demoMatchVerdict means somebody decided on this route.
	demoMatchVerdict
	// demoMatchFallback means the request was answered by a rule that exists so an
	// unlisted path is refused rather than served. The request is refused, but nobody
	// decided on the route: the coverage test fails on a fallback match, which is what
	// forces an explicit verdict for a route that has just been added.
	demoMatchFallback
)

// demoPolicy is the classification table.
//
// The refusals are grouped by what makes them dangerous:
//
//   - Sign-in flows that would start a real OAuth exchange (oauth start, callback,
//     session cancel).
//   - Credential movement in either direction (upload, download, delete, and the
//     raw request and error log bodies that quote request content).
//   - Anything that leaves the process or reaches a real upstream: provider model
//     reads, the pricing catalogue sync, a forced usage pull, and the diagnostic
//     bundle that packages deployment internals.
//   - Plugin installation, enablement and configuration, which execute third-party
//     code inside the gateway.
//   - Writes that are credential state rather than presentation: gateway key
//     material, provider definitions, the raw configuration document, and quota
//     resets and credit redemption.
//
// Everything else is allowed, and keeps working exactly as it does when
// self-hosted: dashboard reads, request records, pricing rows, caller-key aliases,
// preferences, credential metadata, configuration reads, quota reads and the
// in-process discovery sweep.
var demoPolicy = []demoPolicyRule{
	{http.MethodGet, "/api/auth/database-backup/callback", demoRefuse, "Database backup authorization is unavailable in the demo"},
	{http.MethodPost, "/api/v1/management/system/database-backup-authorization", demoRefuse, "Database backup authorization is unavailable in the demo"},
	{http.MethodGet, "/api/v1/management/system/database-backup-authorization/{id}", demoRefuse, "Database backup authorization is unavailable in the demo"},
	{http.MethodPost, "/api/v1/management/system/database-backup-authorization/{id}/complete", demoRefuse, "Database backup authorization is unavailable in the demo"},
	{http.MethodDelete, "/api/v1/management/system/database-backup-authorization/{id}", demoRefuse, "Database backup authorization is unavailable in the demo"},
	{http.MethodGet, "/api/v1/management/system/database-backup-automation", demoRefuse, "Database backup and restore are unavailable in the demo"},
	{http.MethodPut, "/api/v1/management/system/database-backup-automation", demoRefuse, "Database backup and restore are unavailable in the demo"},
	{http.MethodPost, "/api/v1/management/system/database-backup-automation/run", demoRefuse, "Database backup and restore are unavailable in the demo"},
	{http.MethodPost, "/api/v1/management/system/database-backup-destinations/{id}/probe", demoRefuse, "Database backup and restore are unavailable in the demo"},
	{http.MethodGet, "/api/v1/management/system/database-backup-recovery-profile", demoRefuse, "Database backup and restore are unavailable in the demo"},
	{http.MethodGet, "/api/v1/management/system/database-backup-archives", demoRefuse, "Database backup and restore are unavailable in the demo"},
	{http.MethodGet, "/api/v1/management/system/database-backup-archives/{key}/download", demoRefuse, "Database backup and restore are unavailable in the demo"},
	{http.MethodPost, "/api/v1/management/system/database-backup-archives/inspect", demoRefuse, "Database backup and restore are unavailable in the demo"},
	{http.MethodGet, "/api/v1/management/system/database-backups", demoRefuse, "Database backup and restore are unavailable in the demo"},
	{http.MethodPost, "/api/v1/management/system/database-backups", demoRefuse, "Database backup and restore are unavailable in the demo"},
	{http.MethodGet, "/api/v1/management/system/database-backups/{id}/download", demoRefuse, "Database backup and restore are unavailable in the demo"},
	{http.MethodGet, "/api/v1/management/system/database-backup-jobs/{id}", demoRefuse, "Database backup and restore are unavailable in the demo"},
	{http.MethodDelete, "/api/v1/management/system/database-backup-jobs/{id}", demoRefuse, "Database backup and restore are unavailable in the demo"},
	{http.MethodPost, "/api/v1/management/system/database-restores", demoRefuse, "Database backup and restore are unavailable in the demo"},
	{http.MethodPost, "/api/v1/management/system/database-restores/{id}/apply", demoRefuse, "Database backup and restore are unavailable in the demo"},
	{http.MethodGet, "/api/v1/custom-icons", demoAllow, ""},
	{http.MethodGet, "/api/v1/custom-icons/{id}/content", demoAllow, ""},
	{http.MethodHead, "/api/v1/custom-icons/{id}/content", demoAllow, ""},
	{http.MethodPost, "/api/v1/custom-icons/preview", demoRefuse, "Custom icon uploads are unavailable in the demo"},
	{http.MethodPost, "/api/v1/custom-icons", demoRefuse, "Custom icon uploads are unavailable in the demo"},
	{http.MethodPatch, "/api/v1/custom-icons/{id}", demoRefuse, "Custom icon updates are unavailable in the demo"},
	{http.MethodDelete, "/api/v1/custom-icons/{id}", demoRefuse, "Custom icon deletion is unavailable in the demo"},
	// The public surface of the API: the health probe and the session endpoints the
	// sign-in card uses. They are verdicts on API paths, so they resolve before the
	// `/api/*` fallback refuses an unclassified one.
	{http.MethodGet, "/api/healthz", demoAllow, ""},
	// State coordination SSE streams answer 204 in demo mode rather than holding a stream open.
	{http.MethodGet, "/api/events", demoAllow, ""},
	{http.MethodGet, "/api/v1/events", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/state", demoAllow, ""},
	{http.MethodPost, "/api/auth/login", demoAllow, ""},
	{http.MethodGet, "/api/auth/session", demoAllow, ""},
	{http.MethodPost, "/api/auth/logout", demoAllow, ""},
	// Discovery runs against the in-process fixture, so it is a read of the demo's
	// own data even though it is a POST.
	{http.MethodPost, "/api/v1/instances/default/discover", demoAllow, ""},

	// Oh My CPA's own metadata. None of these reaches CPA or the network.
	{http.MethodGet, "/api/v1/resources", demoAllow, ""},
	{http.MethodGet, "/api/v1/capabilities", demoAllow, ""},
	{http.MethodPost, "/api/v1/capabilities/invoke", demoRefuse, "agent execution and authorization are unavailable in the demonstration"},
	{http.MethodGet, "/api/v1/capabilities/operations/{id}", demoRefuse, "agent execution and authorization are unavailable in the demonstration"},
	{http.MethodPost, "/api/mcp", demoRefuse, "external agent access is unavailable in the demonstration"},
	{http.MethodGet, "/api/mcp", demoRefuse, "external agent access is unavailable in the demonstration"},
	{http.MethodDelete, "/api/mcp", demoRefuse, "external agent access is unavailable in the demonstration"},
	{http.MethodGet, "/api/v1/agent/session", demoAllow, ""},
	{http.MethodGet, "/api/v1/agent/mcp", demoAllow, ""},
	{http.MethodGet, "/api/v1/agent/images/{id}", demoRefuse, "agent execution and authorization are unavailable in the demonstration"},
	{http.MethodPost, "/api/v1/agent/data-rows", demoRefuse, "agent execution and authorization are unavailable in the demonstration"},
	{http.MethodPost, "/api/v1/agent/session/reset", demoRefuse, "agent execution and authorization are unavailable in the demonstration"},
	{http.MethodPost, "/api/v1/agent/run", demoRefuse, "agent execution and authorization are unavailable in the demonstration"},
	{http.MethodGet, "/api/v1/agent/operations/{id}", demoRefuse, "agent execution and authorization are unavailable in the demonstration"},
	{http.MethodPost, "/api/v1/agent/operations/{id}/oauth", demoRefuse, "OAuth authorization is unavailable in the demonstration"},
	{http.MethodPost, "/api/v1/agent/operations/{id}/decision", demoRefuse, "agent execution and authorization are unavailable in the demonstration"},
	{http.MethodGet, "/api/v1/playground/models", demoAllow, ""},
	{http.MethodPost, "/api/v1/playground/chat", demoRefuse, "model inference spends provider entitlement"},
	{http.MethodGet, "/api/v1/{workspace:agent|playground}/runs/active", demoAllow, ""},
	{http.MethodGet, "/api/v1/{workspace:agent|playground}/runs/{id}", demoRefuse, "live inference is unavailable in the demonstration"},
	{http.MethodPost, "/api/v1/{workspace:agent|playground}/runs/{id}/cancel", demoRefuse, "live inference is unavailable in the demonstration"},
	{http.MethodPatch, "/api/v1/resources/{id}/override", demoAllow, ""},
	{http.MethodGet, "/api/v1/fonts", demoAllow, ""},
	{http.MethodGet, "/api/v1/fonts/{id}/faces/{faceId}", demoAllow, ""},
	{http.MethodHead, "/api/v1/fonts/{id}/faces/{faceId}", demoAllow, ""},
	{http.MethodPost, "/api/v1/fonts/google", demoRefuse, "Installing fonts is unavailable in the demo"},
	{http.MethodPost, "/api/v1/fonts/upload", demoRefuse, "Font uploads are unavailable in the demo"},
	{http.MethodDelete, "/api/v1/fonts/{id}", demoRefuse, "Font deletion is unavailable in the demo"},
	{http.MethodGet, "/api/v1/exchange-rates", demoAllow, ""},
	{http.MethodPost, "/api/v1/exchange-rates/refresh", demoRefuse, "Exchange rate updates are unavailable in the demo"},
	{http.MethodGet, "/api/v1/preferences", demoAllow, ""},
	{http.MethodGet, "/api/v1/preferences/{key}", demoAllow, ""},
	{http.MethodPut, "/api/v1/preferences/{key}", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/client-key-aliases", demoAllow, ""},
	{http.MethodPut, "/api/v1/management/client-key-aliases", demoAllow, ""},
	{http.MethodDelete, "/api/v1/management/client-key-aliases/{fingerprint}", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/client-key-usage", demoAllow, ""},
	{http.MethodGet, "/api/v1/pricing", demoAllow, ""},
	{http.MethodGet, "/api/v1/pricing/attention", demoAllow, ""},
	{http.MethodGet, "/api/v1/pricing/catalog", demoAllow, ""},
	{http.MethodGet, "/api/v1/pricing/models/{model}", demoAllow, ""},
	{http.MethodPut, "/api/v1/pricing/models/{model}", demoAllow, ""},
	{http.MethodDelete, "/api/v1/pricing/models/{model}", demoAllow, ""},
	{http.MethodPost, "/api/v1/pricing/models/{model}/dismiss-candidate", demoAllow, ""},
	{http.MethodPost, "/api/v1/pricing/models/{model}/price-unpriced", demoAllow, ""},
	{http.MethodPost, "/api/v1/pricing/price-unpriced", demoAllow, ""},
	{http.MethodPut, "/api/v1/pricing/channels/{channel}", demoAllow, ""},
	{http.MethodDelete, "/api/v1/pricing/channels/{channel}", demoAllow, ""},
	{http.MethodGet, "/api/v1/pricing/sync-schedule", demoAllow, ""},
	{http.MethodPut, "/api/v1/pricing/sync-schedule", demoAllow, ""},

	// Observation of the fixture: the dashboard, the request records and the log
	// tail all read data the fixture published.
	{http.MethodGet, "/api/v1/management/model-square", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/overview", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/dashboard", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/dashboard/tail", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/dashboard/token-heatmap", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/dashboard/models", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/dashboard/providers", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/insights/cube", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/insights/rhythm", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/insights/clients", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/trends/quota", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/trends/usage", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/trends/telemetry", demoAllow, ""},
	// CPA Usage Ranking: read surfaces serve offline deterministic fixtures in demo mode;
	// registration, settings, reporting, withdrawal, and resets are refused so the demo
	// never contacts an external ranking service or initiates OAuth.
	{http.MethodGet, "/api/v1/management/ranking/status", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/ranking/leaderboard", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/ranking/avatars/{id}", demoAllow, ""},
	{http.MethodHead, "/api/v1/management/ranking/avatars/{id}", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/ranking/avatars/github/{user_id}", demoRefuse, "loading GitHub avatars is disabled in the demo"},
	{http.MethodHead, "/api/v1/management/ranking/avatars/github/{user_id}", demoRefuse, "loading GitHub avatars is disabled in the demo"},
	{http.MethodGet, "/api/v1/management/ranking/preview", demoAllow, ""},
	{http.MethodPut, "/api/v1/management/ranking/settings", demoRefuse, "changing ranking settings is disabled in the demo"},
	{http.MethodPost, "/api/v1/management/ranking/register/start", demoRefuse, "joining the public ranking via GitHub OAuth is disabled in the demo"},
	{http.MethodPost, "/api/v1/management/ranking/register/complete", demoRefuse, "joining the public ranking via GitHub OAuth is disabled in the demo"},
	{http.MethodDelete, "/api/v1/management/ranking/register/pending", demoRefuse, "changing ranking registration state is disabled in the demo"},
	{http.MethodPost, "/api/v1/management/ranking/sync", demoRefuse, "uploading usage reports to a ranking service is disabled in the demo"},
	{http.MethodPost, "/api/v1/management/ranking/withdraw", demoRefuse, "withdrawing from a ranking service is disabled in the demo"},
	{http.MethodPost, "/api/v1/management/ranking/reset", demoRefuse, "resetting ranking credentials is disabled in the demo"},
	{http.MethodGet, "/api/v1/management/logs", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/logs/status", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/service-logs", demoAllow, ""},
	// The error-log file list. Its download is refused below; naming the file is not.
	{http.MethodGet, "/api/v1/management/request-error-logs", demoAllow, ""},
	// The gateway key list. Creating and deleting keys are refused below; reading them is
	// what the key page is.
	{http.MethodGet, "/api/v1/management/api-keys", demoAllow, ""},
	{http.MethodGet, "/api/v1/usage/ingest-status", demoAllow, ""},
	{http.MethodGet, "/api/v1/usage/events", demoAllow, ""},
	{http.MethodGet, "/api/v1/usage/events/{id}", demoAllow, ""},
	{http.MethodGet, "/api/v1/usage/facets", demoAllow, ""},
	// The live stream answers 204 in the demonstration, which has no collector to
	// signal from; the pages keep polling the fixture instead.
	{http.MethodGet, "/api/v1/usage/live", demoAllow, ""},
	{http.MethodGet, "/api/v1/usage/routing", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/audit/events", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/audit/summary", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/audit/export", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/system", demoAllow, ""},

	// Release observation. The index the page reads is served from the demo's own
	// fixture, so the pages render without a gateway and without the internet. The
	// check itself is refused: it is the one route here that would reach outside this
	// process, and "the demonstration performs no outbound request" has to be a
	// property of the code rather than a promise about the environment.
	{http.MethodGet, "/api/v1/management/system/releases", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/system/repository", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/system/updates", demoAllow, ""},
	// The live stream answers 204 in the demonstration rather than opening a stream; its console
	// keeps the polling interval.
	{http.MethodGet, "/api/v1/management/system/live", demoAllow, ""},
	{http.MethodPost, "/api/v1/management/system/check-updates", demoRefuse, "checking for updates is disabled: it would call the GitHub API"},

	// Console updates. The read answers "disabled" because a demonstration builds no
	// updater client; applying one would replace containers.
	{http.MethodGet, "/api/v1/management/system/updater", demoAllow, ""},
	{http.MethodPost, "/api/v1/management/system/updater/apply", demoRefuse, "applying updates is disabled in the demo"},

	// Database maintenance. Reads are allowed so the page renders; both actions are
	// refused because they rewrite the demonstration's database, and a visitor must not
	// be able to change what the next visitor sees.
	{http.MethodGet, "/api/v1/management/system/maintenance", demoAllow, ""},
	{http.MethodPost, "/api/v1/management/system/maintenance/checkpoint", demoRefuse, "database maintenance is disabled in the demo"},
	{http.MethodPost, "/api/v1/management/system/maintenance/vacuum", demoRefuse, "database maintenance is disabled in the demo"},
	{http.MethodGet, "/api/v1/management/system/data-retention", demoAllow, ""},
	{http.MethodPut, "/api/v1/management/system/data-retention", demoRefuse, "changing data retention is disabled in the demo"},

	// Configuration and capability reads. The console renders them; nothing here
	// writes to the gateway.
	{http.MethodGet, "/api/v1/management/outbound-proxy", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/github-token", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/config", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/config/source", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/config/backups", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/providers", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/providers/balances", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/identity-directory", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/routing", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/routing/models", demoAllow, ""},

	// Credential metadata: the list, the per-credential model list and the fields a
	// visitor can safely exercise. Editing a label, a priority or a note changes the
	// fixture and nothing else.
	{http.MethodGet, "/api/v1/management/auth-files", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/auth-files/safe-fields", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/auth-files/model-aliases", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/auth-files/excluded-models", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/auth-files/request-scoped-errors", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/auth-files/provider-models", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/auth-files/models", demoAllow, ""},
	{http.MethodPatch, "/api/v1/management/auth-files/status", demoAllow, ""},
	{http.MethodPatch, "/api/v1/management/auth-files/fields", demoAllow, ""},
	{http.MethodPut, "/api/v1/management/auth-files/display-name", demoAllow, ""},
	// A provider row's name is the console's own overlay; it never reaches the gateway.
	{http.MethodPut, "/api/v1/management/providers/{id}/name", demoAllow, ""},

	// Quota reads. The refresh is answered by the fixture's own provider payloads,
	// so it performs no upstream request.
	{http.MethodGet, "/api/v1/management/oauth/providers", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/oauth/status", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/quota", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/quota/ledger", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/quota/{authIndex}", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/quota/{authIndex}/capacity", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/quota/{authIndex}/subscription-cycle", demoAllow, ""},
	{http.MethodPost, "/api/v1/management/quota/refresh", demoAllow, ""},

	// A manual capture pass is answered locally: it reports a pass that found an
	// empty queue, so the request list's own refresh button works without a queue
	// to pop.
	{http.MethodPost, "/api/v1/usage/ingest/refresh", demoAllow, ""},

	// Plugin and store reads: the lists are fixture data, and a plugin's declared
	// logo is never fetched because no fixture plugin publishes one.
	{http.MethodGet, "/api/v1/management/plugins", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/plugins/settings", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/plugins/{id}/config", demoAllow, ""},
	{http.MethodGet, "/api/v1/management/plugin-store", demoAllow, ""},

	// Sign-in: starting a real OAuth exchange is the one thing a public demo must
	// never do, because it would mint a credential against a real provider account.
	{http.MethodPost, "/api/v1/management/oauth/start", demoRefuse, "sign-in is disabled: the demo holds no provider account to authorize"},
	{http.MethodPost, "/api/v1/management/oauth/siwc/bind", demoRefuse, "credential binding is disabled in the demonstration"},
	{http.MethodPost, "/api/v1/management/oauth/siwc/callback", demoRefuse, "credential binding is disabled in the demonstration"},
	{http.MethodGet, "/api/v1/management/oauth/siwc/status", demoRefuse, "credential binding is disabled in the demonstration"},
	{http.MethodDelete, "/api/v1/management/oauth/siwc/session", demoRefuse, "credential binding is disabled in the demonstration"},
	{http.MethodPost, "/api/v1/management/oauth/callback", demoRefuse, "sign-in is disabled: the demo holds no provider account to authorize"},
	{http.MethodDelete, "/api/v1/management/oauth/session", demoRefuse, "sign-in is disabled: the demo holds no provider account to authorize"},

	// Credential movement.
	{http.MethodPost, "/api/v1/management/auth-files", demoRefuse, "uploading a credential is disabled"},
	{http.MethodDelete, "/api/v1/management/auth-files", demoRefuse, "deleting a credential is disabled"},
	{http.MethodGet, "/api/v1/management/auth-files/download", demoRefuse, "downloading credential material is disabled"},
	{http.MethodPost, "/api/v1/management/auth-files/refresh", demoRefuse, "refreshing a credential is disabled"},
	{http.MethodPost, "/api/v1/management/auth-files/verify", demoRefuse, "inference verification consumes tokens and is disabled"},
	{http.MethodPost, "/api/v1/management/auth-files/vertex-import", demoRefuse, "importing a credential is disabled"},

	// Raw request and error content.
	{http.MethodGet, "/api/v1/management/request-error-logs/{name}", demoRefuse, "downloading a request log is disabled: it quotes request content"},
	{http.MethodGet, "/api/v1/management/request-logs/{id}", demoRefuse, "downloading a request log is disabled: it quotes request content"},
	{http.MethodGet, "/api/v1/usage/events/{id}/request-log", demoRefuse, "downloading a request log is disabled: it quotes request content"},
	{http.MethodDelete, "/api/v1/management/logs", demoRefuse, "clearing the gateway log is disabled"},

	// Anything that would reach outside this process.
	{http.MethodPost, "/api/v1/management/model-square/refresh-catalogs", demoRefuse, "Refreshing model catalogs is unavailable in the demo"},
	{http.MethodPost, "/api/v1/management/providers/pull-models", demoRefuse, "reading models from a provider is disabled: it would call the provider"},
	{http.MethodPost, "/api/v1/management/providers/probe", demoRefuse, "probing a provider is disabled: it would call the provider"},
	{http.MethodPost, "/api/v1/management/providers/balances/refresh", demoRefuse, "refreshing provider balances is disabled: it would call the provider"},
	{http.MethodPost, "/api/v1/pricing/sync", demoRefuse, "syncing the price catalogue is disabled: it would call openrouter.ai"},
	{http.MethodPost, "/api/v1/management/github-token/test", demoRefuse, "testing a GitHub token is disabled: it would call api.github.com"},
	{http.MethodGet, "/api/v1/management/system/diagnostics", demoRefuse, "generating a diagnostic bundle is disabled"},

	// Plugin execution.
	{http.MethodPost, "/api/v1/management/plugin-store/{id}/install", demoRefuse, "installing a plugin is disabled: plugins execute inside the gateway"},
	// The demonstration's gateway credential is a fixture value; it is not the demo's to hand out.
	{http.MethodGet, "/api/v1/management/cpa-credential", demoRefuse, "the demonstration has no gateway credential to read"},
	{http.MethodPatch, "/api/v1/management/plugins/{id}/enabled", demoRefuse, "changing a plugin's status is disabled: plugins execute inside the gateway"},
	{http.MethodPost, "/api/v1/management/plugins/{id}/models/refresh", demoRefuse, "refreshing a plugin's models is disabled: plugins execute inside the gateway"},
	{http.MethodPut, "/api/v1/management/plugins/settings", demoRefuse, "changing the plugin system settings is disabled: plugins execute inside the gateway"},
	{http.MethodDelete, "/api/v1/management/plugins/{id}", demoRefuse, "removing a plugin is disabled"},
	{http.MethodPut, "/api/v1/management/plugins/{id}/config", demoRefuse, "editing a plugin's configuration is disabled"},
	// A plugin page is the plugin's own code and its routes are the plugin's own
	// handlers; no fixture plugin registers either.
	{http.MethodGet, "/api/v1/plugin-host/v0/resource/plugins/*", demoRefuse, "plugin pages are disabled: plugins execute inside the gateway"},
	{http.MethodGet, "/api/v1/plugin-host/v0/management/*", demoRefuse, "plugin pages are disabled: plugins execute inside the gateway"},
	{http.MethodPost, "/api/v1/plugin-host/v0/management/*", demoRefuse, "plugin pages are disabled: plugins execute inside the gateway"},
	{http.MethodPut, "/api/v1/plugin-host/v0/management/*", demoRefuse, "plugin pages are disabled: plugins execute inside the gateway"},
	{http.MethodPatch, "/api/v1/plugin-host/v0/management/*", demoRefuse, "plugin pages are disabled: plugins execute inside the gateway"},
	{http.MethodDelete, "/api/v1/plugin-host/v0/management/*", demoRefuse, "plugin pages are disabled: plugins execute inside the gateway"},

	{http.MethodHead, "/api/v1/plugin-host/v0/management/*", demoRefuse, "plugin pages are disabled: plugins execute inside the gateway"},
	{http.MethodGet, "/api/v1/plugin-host/v8/management/plugin-routes/{id}/*", demoRefuse, "plugin pages are disabled: plugins execute inside the gateway"},
	{http.MethodHead, "/api/v1/plugin-host/v8/management/plugin-routes/{id}/*", demoRefuse, "plugin pages are disabled: plugins execute inside the gateway"},
	{http.MethodPost, "/api/v1/plugin-host/v8/management/plugin-routes/{id}/*", demoRefuse, "plugin pages are disabled: plugins execute inside the gateway"},
	{http.MethodPut, "/api/v1/plugin-host/v8/management/plugin-routes/{id}/*", demoRefuse, "plugin pages are disabled: plugins execute inside the gateway"},
	{http.MethodPatch, "/api/v1/plugin-host/v8/management/plugin-routes/{id}/*", demoRefuse, "plugin pages are disabled: plugins execute inside the gateway"},
	{http.MethodDelete, "/api/v1/plugin-host/v8/management/plugin-routes/{id}/*", demoRefuse, "plugin pages are disabled: plugins execute inside the gateway"},
	{http.MethodGet, "/api/v1/plugin-host/v8/management/*", demoRefuse, "plugin pages are disabled: plugins execute inside the gateway"},
	{http.MethodHead, "/api/v1/plugin-host/v8/management/*", demoRefuse, "plugin pages are disabled: plugins execute inside the gateway"},
	{http.MethodPost, "/api/v1/plugin-host/v8/management/*", demoRefuse, "plugin pages are disabled: plugins execute inside the gateway"},
	{http.MethodPut, "/api/v1/plugin-host/v8/management/*", demoRefuse, "plugin pages are disabled: plugins execute inside the gateway"},
	{http.MethodPatch, "/api/v1/plugin-host/v8/management/*", demoRefuse, "plugin pages are disabled: plugins execute inside the gateway"},
	{http.MethodDelete, "/api/v1/plugin-host/v8/management/*", demoRefuse, "plugin pages are disabled: plugins execute inside the gateway"},
	{http.MethodGet, "/api/v1/plugin-host/v1/models", demoRefuse, "plugin pages are disabled: plugins execute inside the gateway"},

	// Gateway configuration and credential state.
	{http.MethodPut, "/api/v1/management/outbound-proxy", demoRefuse, "writing the gateway configuration is disabled"},
	{http.MethodPut, "/api/v1/management/github-token", demoRefuse, "writing the gateway configuration is disabled"},
	{http.MethodPatch, "/api/v1/management/config", demoRefuse, "writing the gateway configuration is disabled"},
	{http.MethodPatch, "/api/v1/management/routing", demoRefuse, "writing the gateway configuration is disabled"},
	{http.MethodDelete, "/api/v1/management/routing/session-affinity", demoRefuse, "releasing session affinity is disabled"},
	{http.MethodGet, "/api/v1/management/config/backups/{id}", demoRefuse, "configuration backups hold the gateway's secrets"},
	{http.MethodPost, "/api/v1/management/config/backups", demoRefuse, "writing the gateway configuration is disabled"},
	{http.MethodPut, "/api/v1/management/config/backups/settings", demoRefuse, "writing the gateway configuration is disabled"},
	{http.MethodDelete, "/api/v1/management/config/backups/{id}", demoRefuse, "writing the gateway configuration is disabled"},
	{http.MethodPost, "/api/v1/management/config/backups/{id}/restore", demoRefuse, "writing the gateway configuration is disabled"},
	{http.MethodPut, "/api/v1/management/config/source", demoRefuse, "writing the gateway configuration is disabled"},
	{http.MethodPut, "/api/v1/management/config/{key}", demoRefuse, "writing the gateway configuration is disabled"},
	{http.MethodPost, "/api/v1/management/api-keys", demoRefuse, "changing gateway key material is disabled"},
	{http.MethodPut, "/api/v1/management/api-keys/{index}", demoRefuse, "changing gateway key material is disabled"},
	{http.MethodDelete, "/api/v1/management/api-keys/{index}", demoRefuse, "changing gateway key material is disabled"},
	{http.MethodPost, "/api/v1/management/providers", demoRefuse, "changing provider configuration is disabled"},
	{http.MethodPut, "/api/v1/management/providers/{id}", demoRefuse, "changing provider configuration is disabled"},
	{http.MethodDelete, "/api/v1/management/providers/{id}", demoRefuse, "changing provider configuration is disabled"},
	{http.MethodPatch, "/api/v1/management/providers/status", demoRefuse, "changing provider configuration is disabled"},
	{http.MethodGet, "/api/v1/management/providers/pending-remaps", demoRefuse, "provider metadata reconciliation is unavailable in the demo"},
	{http.MethodPost, "/api/v1/management/providers/pending-remaps/{id}/resolve", demoRefuse, "changing provider configuration is disabled"},
	{http.MethodPatch, "/api/v1/management/auth-files/model-aliases", demoRefuse, "changing a credential's model aliases is disabled"},
	{http.MethodPatch, "/api/v1/management/auth-files/excluded-models", demoRefuse, "changing a provider's excluded models is disabled"},
	{http.MethodPatch, "/api/v1/management/auth-files/request-scoped-errors", demoRefuse, "changing a provider's request-scoped error rules is disabled"},
	{http.MethodPost, "/api/v1/management/quota/reset", demoRefuse, "resetting a credential's quota is disabled"},
	{http.MethodPost, "/api/v1/management/quota/clear-cooldown", demoRefuse, "changing a credential's cooldown is disabled"},
	{http.MethodGet, "/api/v1/management/quota/warmup/settings", demoAllow, "read warmup settings"},
	{http.MethodPost, "/api/v1/management/quota/warmup/tasks", demoRefuse, "automatic consuming requests require a real operator"},
	{http.MethodPut, "/api/v1/management/quota/warmup/tasks/{id}", demoRefuse, "automatic consuming requests require a real operator"},
	{http.MethodDelete, "/api/v1/management/quota/warmup/tasks/{id}", demoRefuse, "automatic consuming requests require a real operator"},
	{http.MethodPost, "/api/v1/management/quota/warmup/tasks/{id}/run", demoRefuse, "warmup consumes real subscription entitlement"},
	{http.MethodDelete, "/api/v1/management/quota/warmup/runs", demoRefuse, "clearing warmup history requires a real operator"},
	{http.MethodPost, "/api/v1/management/quota/redeem-credit", demoRefuse, "redeeming a reset credit is disabled: it spends a real entitlement"},
}

// demoPolicyConsole is the console itself and the assets it loads.
//
// It is a third list because it resolves last of all: a trailing wildcard matches every
// path below it, so these rules have to be reached only after the endpoint verdicts and
// the fallbacks have had their chance. Placed first - which is where a wildcard reads
// most naturally - the SPA wildcard classified every `GET` in the application as public,
// including the credential download and the request log that must never be served.
//
// Every rule here is still a verdict: `/api/*` is refused by the fallback list rather
// than by the wildcard, so the wildcard only ever answers for the console and its own
// assets. `/api-keys` is a page and stays public, because the API is mounted at
// `/api/` and not at every path beginning with those four letters.
var demoPolicyConsole = []demoPolicyRule{
	{http.MethodGet, "/assets/*", demoAllow, ""},
	{http.MethodHead, "/assets/*", demoAllow, ""},
	{http.MethodGet, "/lobe-icons/*", demoAllow, ""},
	{http.MethodHead, "/lobe-icons/*", demoAllow, ""},
	{http.MethodGet, "/favicon.svg", demoAllow, ""},
	{http.MethodHead, "/favicon.svg", demoAllow, ""},
	// The installable-app surface is public build output, like the assets above: it
	// carries no operator data and the manifest cannot be authenticated anyway, since
	// the browser reads it while evaluating whether the app can be installed.
	{http.MethodGet, "/manifest.webmanifest", demoAllow, ""},
	{http.MethodHead, "/manifest.webmanifest", demoAllow, ""},
	{http.MethodGet, "/icons/*", demoAllow, ""},
	{http.MethodHead, "/icons/*", demoAllow, ""},
	{http.MethodGet, "/*", demoAllow, ""},
	{http.MethodHead, "/*", demoAllow, ""},
}

// demoPolicyFallbacks answer a request no verdict describes.
//
// They are a separate list because they are not verdicts on a route: the coverage test
// requires a non-fallback match for every route the router registers, and the runtime
// uses these to fail closed. Putting them in the table above with a marker would say
// the same thing twice; keeping them here says it once, in the place that means it.
var demoPolicyFallbacks = []demoPolicyRule{
	// An API path nobody classified is a gap, and a gap must not be answered by the SPA
	// wildcard at the end of the table above - which is what a trailing wildcard does to
	// every unlisted `GET`. This sits between the table and the wildcard, so the wildcard
	// covers the console and its assets only: `/api-keys` is a page and stays public,
	// `/api/v1/...` is an API and is refused.
	{"*", "/api/*", demoRefuse, "this endpoint is not part of the demo"},
}

// demoVerdictFor classifies one request. The three lists are consulted in order - the
// endpoint verdicts, then the fallbacks, then the console itself - and the first match
// wins, so each list is only reached when nothing before it applies.
func demoVerdictFor(method, path string) (demoPolicyRule, demoMatch) {
	method = strings.ToUpper(strings.TrimSpace(method))
	for _, rule := range demoPolicy {
		if rule.method != method && rule.method != "*" {
			continue
		}
		if routePatternMatches(rule.pattern, path) {
			return rule, demoMatchVerdict
		}
	}
	for _, rule := range demoPolicyFallbacks {
		if rule.method != method && rule.method != "*" {
			continue
		}
		if routePatternMatches(rule.pattern, path) {
			return rule, demoMatchFallback
		}
	}
	for _, rule := range demoPolicyConsole {
		if rule.method != method && rule.method != "*" {
			continue
		}
		if routePatternMatches(rule.pattern, path) {
			return rule, demoMatchVerdict
		}
	}
	return demoPolicyRule{}, demoMatchNone
}

// routePatternMatches reports whether a request path matches one chi route
// pattern. `*` is a trailing wildcard, and a `{name}` segment matches exactly one
// non-empty segment, which is how chi's own matcher behaves for the routes the
// table covers.
func routePatternMatches(pattern, path string) bool {
	if pattern == "" {
		return false
	}
	patternSegments := splitPath(pattern)
	pathSegments := splitPath(path)
	wildcard := false
	if len(patternSegments) > 0 && patternSegments[len(patternSegments)-1] == "*" {
		wildcard = true
		patternSegments = patternSegments[:len(patternSegments)-1]
	}
	// `/favicon.svg` has one segment and `/assets/*` has one fixed segment, so the
	// wildcard has to be able to match zero remaining segments as well.
	if len(pathSegments) < len(patternSegments) {
		return false
	}
	if !wildcard && len(pathSegments) != len(patternSegments) {
		return false
	}
	for index, segment := range patternSegments {
		if strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}") {
			if pathSegments[index] == "" {
				return false
			}
			continue
		}
		if segment != pathSegments[index] {
			return false
		}
	}
	return true
}

func splitPath(value string) []string {
	trimmed := strings.Trim(value, "/")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}

// stripBasePath removes the configured mount prefix so the classification table
// stays independent of where the console is mounted.
func stripBasePath(basePath, path string) string {
	if basePath == "" || basePath == "/" {
		return path
	}
	if path == basePath {
		return "/"
	}
	if !strings.HasPrefix(path, basePath+"/") {
		return path
	}
	return strings.TrimPrefix(path, basePath)
}

// revealKeysAllowed decides whether a list response may carry key material.
//
// The console asks for it with `include_keys=true` on the two pages whose contract
// includes editing keys. A public demonstration never answers it, because revealing a
// credential is one of the operations a demo must not perform - the fixture's keys are
// not real, and showing them would teach the wrong thing about what the deployment
// protects. The pages still render: they receive the mask the same endpoint already
// sends to every caller that does not ask.
func (h *Handler) revealKeysAllowed(request *http.Request) bool {
	if h.cfg.IsDemoMode {
		return false
	}
	return strings.EqualFold(request.URL.Query().Get("include_keys"), "true")
}

// demoGuard enforces the classification table. It is installed only in demo mode,
// so the self-hosted request path is unchanged.
func (h *Handler) demoGuard(next http.Handler) http.Handler {
	if !h.cfg.IsDemoMode {
		return next
	}
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set(demoHeader, demoValue)
		rule, match := demoVerdictFor(request.Method, stripBasePath(h.cfg.BasePath, request.URL.Path))
		if match == demoMatchNone {
			writeDemoRefusal(writer, "this endpoint is not part of the demo")
			return
		}
		if rule.verdict == demoRefuse {
			writeDemoRefusal(writer, rule.reason)
			return
		}
		if request.Method != http.MethodGet && request.Method != http.MethodHead && request.Method != http.MethodOptions {
			// The demo keeps its writes in memory. Saying so on the response is the
			// only way a caller can know the result is not durable.
			writer.Header().Set(demoPersistenceHeader, demoNotPersisted)
		}
		next.ServeHTTP(writer, request)
	})
}

func writeDemoRefusal(writer http.ResponseWriter, reason string) {
	writer.Header().Set(demoHeader, demoValue)
	writer.Header().Set(demoBlockedHeader, demoBlockedReason)
	writeJSON(writer, http.StatusForbidden, map[string]string{
		"error": "demo mode — " + reason,
		"code":  demoRefusedCode,
	})
}
