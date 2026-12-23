# Agent and MCP capabilities

The built-in Agent and external MCP clients use one declared capability registry and
executor. The registry is the tool catalog; this guide explains how to extend it and
which boundaries an adapter must preserve.

```text
Agent model loop ──┐
                  ├─ capability executor → shared operations → repository / CPA
MCP adapters ──────┘      validate / authorize / prepare / approve / audit
```

## Ownership

- [`internal/operations`](../internal/operations) owns business operations shared with
  console handlers: validation, revisions, write gates, backups and readback.
- [`internal/capability`](../internal/capability) owns declarations, typed schemas,
  authorization, pending operations and auditing.
- [`internal/agent`](../internal/agent) owns model rounds, persisted conversation state,
  presentation and operator questions. It invokes capabilities for managed
  resource changes, rather than creating a second management implementation.
- [`internal/mcpbridge`](../internal/mcpbridge) adapts the same registry to Streamable
  HTTP and stdio. It does not invent business logic or an alternative approval policy.

## Adding an operation

1. Reuse or extract the operation in `internal/operations`.
2. Register its typed input/output, stable name, permission, risk, supported adapters,
   cache invalidations and any confirmation preview. Keep descriptions concise: the
   eligible tool catalog is declared to the model on every round.
3. A high-risk operation prepares a preview; human input uses the declared private
   handoff. Increment the declaration version when pending-operation meaning changes.
4. Return bounded, secret-free data with display labels alongside identifiers. Put
   reusable structured rows in results rather than packing measurements into prose.
5. Add the capability title and description to every registered locale catalog under
   `apps/web/src/shared/i18n/locales/`. Test the new risk or behavior in its owning layer, following
   [Testing](dev/testing.md).

A prepared operation binds canonical arguments, principal, adapter, version and the
revision used for its preview. Approval must not become permission to execute arbitrary
replacement arguments. Expired, changed or already-claimed operations cannot be reused.
The executor authorizes again and audits execution; failure to record admission stops it.

Secrets use `HumanInput: "secret"`: the model prepares non-secret parameters and a
signed-in operator submits the secret directly to the server. OAuth URLs, state and
device codes likewise stay with the server/browser flow, not the model. An external
agent can prepare an operation and inspect its status, but cannot approve it, submit
secret input or complete its OAuth flow for the operator.

## Boundary of authority

Opting a handler into Agent/MCP is a deliberate change. Do not expose raw credential
reads, auth-file downloads, arbitrary outbound HTTP/CPA calls, filesystem or shell
access, host maintenance or container updates. Plugin installation/configuration and
whole-document YAML writes stay outside capabilities. Configuration scalar edits and
credential-field edits use their existing explicit allowlists; a new field that can
carry a credential needs a private handoff, not a model-visible argument or preview.

Do not put raw upstream error bodies, tokens, email addresses or secret-bearing paths
into results. Reuse the shared safety projections. The trusted plugin-page contract is
not the Agent contract. Browser run/session DTOs omit private model history and raw
query results, even though the chosen model can receive approved business data and
quote it in an answer. The product discloses that data transfer; rendering it is not
proof that the data stayed local.

## Quota evidence

Quota windows retain upstream percentages, native amounts and reset times. Recorded
`usage.cost_nanos` is API-equivalent consumption; compare `usage.priced_requests`
with `usage.requests` to identify a partial cost total. Optional `capacity` estimates the
100% full-window cost, requests and tokens by scaling recorded window consumption by the
upstream used percentage (`basis: "current_window"`), or carries forward the last
completed same-plan cycle's estimate (`basis: "previous_window"`) while a fresh window has
no usage yet. When `sample_priced_requests` is below `sample_requests`, `cost_nanos`
extrapolates the priced subset. `capacity_unavailable` names missing boundary, reading or
traffic evidence.

The console, Agent and MCP share these projections. The
`GET /api/v1/management/quota/{authIndex}/capacity?window=` details route returns
recorded current/previous-cycle consumption and the same full-window capacity estimate.

## Read-only SQL

The built-in Agent alone can use `database_schema` and `database_query`. The policy is
[`readonly_query.go`](../internal/repository/readonly_query.go): a separate read-only
connection, one SELECT/WITH statement, compiled-program inspection, classified tables,
redacted columns and bounded rows, bytes, cells and execution time.

A new table must be classified; a new sensitive column in a readable table must be
redacted in the same change. Do not rely on output masking to protect columns: SQL
could transform a secret before a string mask sees it. Writes, attached databases,
virtual tables and reads through indexes covering redacted columns are refused.
Raw query results remain in server-side model history, not ordinary browser previews.
Display programs use projected data references instead.

## Conversations and presentation

AG-UI streams server-owned runs to the browser. Disconnection ends a subscription,
not the run; reconnect reads its journal. Stop explicitly cancels execution. Prepared
operations and conversation state have different lifetimes; a restarted process cannot
continue an execution merely because a stored row says it was running.

OpenUI presentation is separate from managed-resource authority. OMC's native
OpenUI Lang schema (`apps/web/src/features/agent/conversation/openui/spec.ts`) generates
the compact prompt embedded in `internal/agent/openui/openui.json`; a capability
should not add a parallel UI language. Tool-call arguments stream incrementally across
all three inference endpoints so `present_openui` surfaces render progressively before
the model round finishes. Display calls render data, while forms and operator questions
use their declared waiting/answer path. Reference-backed results avoid copying large
tables into every model round. Keep the full approved result on the server and pass
bounded projections where needed.

`present_openui` draws an interface; `present_html` draws a page the operator asked for
as a document - a drawing, a diagram, a small interactive page. A `present_html` page is
rendered in a frame with an opaque origin and an enforced CSP that blocks remote
subresources, fetches, and form submissions and cannot read the console (a script inside
the frame can still navigate its own frame), so its styles, scripts and images must be
inline. By contrast, `present_openui` interfaces — both during live viewing and during off-screen
rendering for HTML/PNG conversation export — mount inside the console document using OMC's
native component library (`apps/web/src/features/agent/conversation/openui/library.tsx`),
which renders strictly local console components without remote image or favicon fetches, and
the finished standalone HTML export defensively strips non-inline asset URLs to match its
enforced `img-src data:` policy. Both calls change
nothing, and both are kept with the turn so a follow-up can refine what was drawn. A whole
HTML or SVG document that arrives as answer text is offered as a page too, but stays code
until the reader asks for it.

## Connecting external clients

Streamable HTTP is served at `<console URL>/api/mcp`, including the deployment's base
path. It accepts the CPA management key as a bearer credential, not a browser session
cookie, and is disabled in demo mode. Pass `?profile=standard` (default, 17 tools),
`?profile=core` (11 tools: reads plus common safe adjustments), or `?profile=readonly`
(7 read-only tools, omitting `omc_operation_status`) to tune external agent context
overhead. The server also exposes MCP Resources (`omc://overview`, `omc://routing/audit`,
`omc://quota/urgent`, `omc://docs/credential-fields`, `omc://docs/pricing-tiers`),
Resource Templates (`omc://providers/{id}`, `omc://requests/{id}`,
`omc://quota/{authIndex}/capacity`), and 5 operational Prompts, and wakes
`omc_operation_status` waiters immediately when an operator approves or denies a pending
operation. Use the Agent page's **Connect** drawer for the actual deployment URL, live
status, and current client configuration; keep the key in the client's private
configuration, not a checked-in example.

For stdio clients, run `oh-my-cpa mcp` with `OMCPA_SERVER_URL`,
`OMCPA_CPA_MANAGEMENT_KEY`, and optional `OMCPA_MCP_PROFILE` (`standard`, `core`, or
`readonly`) in its private environment. This bridge opens no OMC database. Non-loopback
targets require HTTPS; redirects are refused. Both transports expose the same authorized
registry and human-approval behavior. Operator configuration and recovery are in
[Agent and MCP](features/agent.md).
