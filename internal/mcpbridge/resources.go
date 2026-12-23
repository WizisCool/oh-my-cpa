package mcpbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const credentialFieldsDoc = `# OAuth Credential Allowlisted Fields (` + "`credentials_mutate`" + ` / ` + "`oauth_set_fields`" + `)

Credential secrets, custom HTTP headers, and proxy URLs are never accepted through Agent or MCP tools.

| Field | Type | Notes |
| --- | --- | --- |
| ` + "`prefix`" + ` | string | Optional routing prefix for this credential |
| ` + "`priority`" + ` | int | Higher priority tier receives traffic first |
| ` + "`weight`" + ` | int | Relative traffic share under ` + "`weighted-round-robin`" + ` |
| ` + "`note`" + ` | string | Operator-facing label or note |
| ` + "`excluded_models`" + ` | string[] \| null | Non-empty replaces provider exclusions (requires CPA v8.0.33+); null/empty restores inheritance |
| ` + "`expired`" + ` | string \| null | Expiration marker |
| ` + "`disable_cooling`" + ` | bool | Skip automatic cooldown on upstream errors |
| ` + "`websockets`" + ` | bool | Enable upstream WebSocket transport |
| ` + "`http_to_websockets`" + ` | bool | Codex only: upgrade plain HTTP ` + "`/v1/responses`" + ` onto WebSockets |
| ` + "`using_api`" + ` | bool | Prefer API mode when supported |
| ` + "`request_retry`" + ` | int \| null | Per-credential retry override (` + "`null`" + ` inherits) |
| ` + "`request_scoped_errors`" + ` | rule[] | Rules of ` + "`{status, match, match_regex, action}`" + `; ` + "`[]`" + ` clears |
| ` + "`use_siwc`" + ` | bool | Codex only: use already-bound SIWC partition (does not bind) |
| ` + "`model_aliases`" + ` | alias[] | Entries of ` + "`{name, alias, fork?, display_name?, force_mapping?, openapi?}`" + `; ` + "`[]`" + ` clears |
| ` + "`openapi`" + ` | bool \| null | Vertex service account only: force/disable OpenAPI route |
| ` + "`openapi_location`" + ` | string \| null | Vertex service account only (e.g. ` + "`global`" + `) |
| ` + "`openapi_models`" + ` | string[] \| null | Vertex service account only: model IDs registered via OpenAPI |
`

const pricingTiersDoc = `# OMC Pricing Book & Tiers (` + "`pricing_inspect`" + ` / ` + "`pricing_mutate`" + `)

- **Base rates** are in USD per 1M tokens (` + "`prompt_price_per_1m`" + `, ` + "`completion_price_per_1m`" + `, optional ` + "`cache_read_price_per_1m`" + `, ` + "`cache_write_price_per_1m`" + `).
- **Multipliers**: ` + "`price_multiplier`" + ` scales the model globally; channel overrides (` + "`set_channel`" + `) add per-channel price/multiplier rules.
- **Tiers** (` + "`tiers[]`" + `): single-winner override matching ` + "`service_tiers`" + ` (highest precedence), ` + "`min_prompt_tokens`" + ` (against total prompt including cached tokens), and optional time/weekday schedules (` + "`utc_start`" + `/` + "`utc_end`" + ` minutes in ` + "`timezone`" + `, ` + "`weekdays`" + `).
- **Pricing modes** (` + "`set_mode`" + `): ` + "`openrouter`" + ` (synced catalog), ` + "`custom`" + ` (manual rates), ` + "`free`" + ` (zero cost).
- **Backfill** (` + "`pricing_mutate`" + ` ` + "`action: \"backfill\"`" + `): re-prices historical unpriced/stale requests inside SQLite after rate updates.
`

func registerResourcesAndPrompts(server *mcp.Server, backend Backend, available map[string]bool) {
	jsonResource := func(uri, capName string, args json.RawMessage) mcp.ResourceHandler {
		return func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			if !available[capName] {
				return nil, mcp.ResourceNotFoundError(req.Params.URI)
			}
			res, err := backend.Invoke(ctx, capName, args)
			if err != nil {
				return nil, err
			}
			raw, _ := json.Marshal(res)
			return &mcp.ReadResourceResult{
				Contents: []*mcp.ResourceContents{{
					URI:      req.Params.URI,
					MIMEType: "application/json",
					Text:     string(raw),
				}},
			}, nil
		}
	}

	if available["omc_overview"] {
		server.AddResource(&mcp.Resource{
			URI:         "omc://overview",
			Name:        "omc_overview",
			Title:       "OMC System Overview",
			Description: "Current OMC health, versions, 24h KPI summary, active alerts and credential cooldowns.",
			MIMEType:    "application/json",
		}, jsonResource("omc://overview", "omc_overview", json.RawMessage(`{"sections":["health","kpi","alerts","cooldowns"]}`)))
	}
	if available["routing_inspect"] {
		server.AddResource(&mcp.Resource{
			URI:         "omc://routing/audit",
			Name:        "omc_routing_audit",
			Title:       "Routing Board Audit",
			Description: "Deterministic routing board diagnostics and active credential cooldowns.",
			MIMEType:    "application/json",
		}, jsonResource("omc://routing/audit", "routing_inspect", json.RawMessage(`{"view":"audit"}`)))
	}
	if available["quota_analyze"] {
		server.AddResource(&mcp.Resource{
			URI:         "omc://quota/urgent",
			Name:        "omc_quota_urgent",
			Title:       "Urgent OAuth Quotas",
			Description: "Limit-reached and projected-to-exhaust OAuth subscription quota windows.",
			MIMEType:    "application/json",
		}, jsonResource("omc://quota/urgent", "quota_analyze", json.RawMessage(`{"view":"forecast","urgency":"attention"}`)))
	}
	server.AddResource(&mcp.Resource{
		URI:         "omc://docs/credential-fields",
		Name:        "omc_docs_credential_fields",
		Title:       "OAuth Credential Allowlisted Fields Reference",
		Description: "Exact allowlisted fields accepted by credentials_mutate (oauth_set_fields).",
		MIMEType:    "text/markdown",
	}, func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{{URI: req.Params.URI, MIMEType: "text/markdown", Text: credentialFieldsDoc}},
		}, nil
	})
	server.AddResource(&mcp.Resource{
		URI:         "omc://docs/pricing-tiers",
		Name:        "omc_docs_pricing_tiers",
		Title:       "OMC Pricing Book & Tiers Reference",
		Description: "Pricing modes, multipliers, service tiers, and backfill semantics.",
		MIMEType:    "text/markdown",
	}, func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{{URI: req.Params.URI, MIMEType: "text/markdown", Text: pricingTiersDoc}},
		}, nil
	})

	// Resource templates for direct drill-down.
	if available["inventory_read"] {
		server.AddResourceTemplate(&mcp.ResourceTemplate{
			URITemplate: "omc://providers/{id}",
			Name:        "omc_provider_detail",
			Title:       "Provider Detail",
			Description: "Read one API provider's safe configuration and models by ID.",
			MIMEType:    "application/json",
		}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			id := strings.TrimPrefix(req.Params.URI, "omc://providers/")
			id, _ = url.PathUnescape(id)
			if id == "" || strings.Contains(id, "/") {
				return nil, mcp.ResourceNotFoundError(req.Params.URI)
			}
			args, _ := json.Marshal(map[string]any{"resource": "providers", "id": id})
			res, err := backend.Invoke(ctx, "inventory_read", args)
			if err != nil {
				return nil, err
			}
			raw, _ := json.Marshal(res)
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, MIMEType: "application/json", Text: string(raw)}}}, nil
		})
	}
	if available["requests_inspect"] {
		server.AddResourceTemplate(&mcp.ResourceTemplate{
			URITemplate: "omc://requests/{id}",
			Name:        "omc_request_detail",
			Title:       "Request Detail & Cost Breakdown",
			Description: "Inspect one recorded request's metadata, failure code, and full pricing breakdown.",
			MIMEType:    "application/json",
		}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			rawID := strings.TrimPrefix(req.Params.URI, "omc://requests/")
			id, err := strconv.ParseInt(rawID, 10, 64)
			if err != nil || id <= 0 {
				return nil, mcp.ResourceNotFoundError(req.Params.URI)
			}
			args, _ := json.Marshal(map[string]any{"mode": "detail", "id": id, "include_cost_breakdown": true})
			res, err := backend.Invoke(ctx, "requests_inspect", args)
			if err != nil {
				return nil, err
			}
			raw, _ := json.Marshal(res)
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, MIMEType: "application/json", Text: string(raw)}}}, nil
		})
	}
	if available["quota_analyze"] {
		server.AddResourceTemplate(&mcp.ResourceTemplate{
			URITemplate: "omc://quota/{authIndex}/capacity",
			Name:        "omc_quota_capacity",
			Title:       "Credential Quota Capacity & Burn Rate",
			Description: "Inspect projected exhaustion and full-window capacity estimates for one OAuth credential.",
			MIMEType:    "application/json",
		}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			trimmed := strings.TrimPrefix(req.Params.URI, "omc://quota/")
			if !strings.HasSuffix(trimmed, "/capacity") {
				return nil, mcp.ResourceNotFoundError(req.Params.URI)
			}
			authIndex, _ := url.PathUnescape(strings.TrimSuffix(trimmed, "/capacity"))
			if authIndex == "" || strings.Contains(authIndex, "/") {
				return nil, mcp.ResourceNotFoundError(req.Params.URI)
			}
			args, _ := json.Marshal(map[string]any{"view": "capacity", "auth_indexes": []string{authIndex}})
			res, err := backend.Invoke(ctx, "quota_analyze", args)
			if err != nil {
				return nil, err
			}
			raw, _ := json.Marshal(res)
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, MIMEType: "application/json", Text: string(raw)}}}, nil
		})
	}

	// Operational Prompts.
	server.AddPrompt(&mcp.Prompt{
		Name:        "diagnose-cost-spike",
		Title:       "Diagnose Cost Spike",
		Description: "Investigate unexpected spend increases by comparing period totals, anomalies, top models, cache rates and pricing.",
		Arguments:   []*mcp.PromptArgument{{Name: "window", Description: "Time window preset (default 24h, e.g. 24h, 7d, today)", Required: false}},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		window := promptArg(req, "window", "24h")
		return promptText("Diagnose OMC cost spike", fmt.Sprintf(
			"Investigate spend over the %s window in Oh My CPA:\n1. Call usage_analyze with view=\"compare\" and preset=%q grouped by model (sorted by cost) and view=\"anomalies\".\n2. Check cache hit rate, reasoning share, and top rising callers (group_by=\"client_key\").\n3. Call pricing_inspect for the top cost-driving models to verify rates/multipliers.\n4. Summarize the root drivers with exact USD deltas, token buckets, and concrete recommendations.",
			window, window,
		)), nil
	})
	server.AddPrompt(&mcp.Prompt{
		Name:        "diagnose-failing-channels",
		Title:       "Diagnose Failing Channels",
		Description: "Triage HTTP 429/5xx spikes, cooldowns, stream truncations, and unhealthy providers or OAuth credentials.",
		Arguments:   []*mcp.PromptArgument{{Name: "window", Description: "Time window preset (default 6h, e.g. 1h, 6h, 24h)", Required: false}},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		window := promptArg(req, "window", "6h")
		return promptText("Diagnose failing channels", fmt.Sprintf(
			"Triage errors over the %s window in Oh My CPA:\n1. Call usage_analyze with view=\"errors\" and preset=%q, and routing_inspect with view=\"live\" and view=\"audit\".\n2. For the highest-failure provider/model pair, call requests_inspect (filters.status=\"failed\") to confirm status codes and failure classifications.\n3. Check quota_analyze (urgency=\"attention\") to see if failures correlate with exhausted OAuth windows.\n4. Report affected channels, error taxonomy, and propose concrete remediation steps before making changes.",
			window, window,
		)), nil
	})
	server.AddPrompt(&mcp.Prompt{
		Name:        "quota-capacity-report",
		Title:       "Quota & Capacity Report",
		Description: "Summarize OAuth subscription utilization, burn rates, exhaustion ETAs, and estimated full-window capacity.",
		Arguments:   []*mcp.PromptArgument{{Name: "provider", Description: "Optional OAuth provider filter (e.g. codex, claude, antigravity)", Required: false}},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		provider := promptArg(req, "provider", "")
		filterNote := "all providers"
		if provider != "" {
			filterNote = "provider " + provider
		}
		return promptText("Quota and capacity report", fmt.Sprintf(
			"Generate an OAuth quota and capacity report for %s:\n1. Call quota_analyze with view=\"forecast\" (and providers filter if specified).\n2. Highlight any limit_reached or projected_exhaust windows with burn rate, reset time, and estimated full-window capacity.\n3. Check quota_analyze with view=\"warmup\" if any accounts are underutilized or need scheduled probes.\n4. Recommend routing priority or warmup adjustments if needed.",
			filterNote,
		)), nil
	})
	server.AddPrompt(&mcp.Prompt{
		Name:        "audit-routing-config",
		Title:       "Audit Routing Configuration",
		Description: "Review routing strategy, priorities, weights, shadowed tiers, and live cooldowns.",
	}, func(_ context.Context, _ *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		return promptText("Audit routing configuration",
			"Audit the current Oh My CPA routing configuration:\n1. Call routing_inspect with view=\"audit\" and view=\"board\".\n2. Review every warning/error finding (unused weights under fill-first, zero-weight members, disabled top-priority tiers, shadowed tiers, active cooldowns).\n3. Present a concise remediation plan; wait for explicit confirmation before calling routing_mutate.",
		), nil
	})
	server.AddPrompt(&mcp.Prompt{
		Name:        "compare-models",
		Title:       "Compare Models",
		Description: "Compare traffic, cost, latency P50/P95, TTFT, TPS, and error rates across models.",
		Arguments: []*mcp.PromptArgument{
			{Name: "models", Description: "Comma-separated model names to compare (optional; defaults to top models)", Required: false},
			{Name: "window", Description: "Time window preset (default 7d)", Required: false},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		window := promptArg(req, "window", "7d")
		models := promptArg(req, "models", "")
		scope := "top models"
		if models != "" {
			scope = "models: " + models
		}
		return promptText("Compare models", fmt.Sprintf(
			"Compare %s over the %s window in Oh My CPA:\n1. Call usage_analyze with view=\"breakdown\" and view=\"telemetry\" (group_by=\"model\", preset=%q, filtered by models if specified).\n2. Call pricing_inspect for the compared models.\n3. Present a side-by-side table of requests, failure rate, cost, cost per 1M tokens, latency P50/P95, TTFT P50, and TPS.",
			scope, window, window,
		)), nil
	})
}

func promptArg(req *mcp.GetPromptRequest, name, fallback string) string {
	if req == nil || req.Params == nil || req.Params.Arguments == nil {
		return fallback
	}
	if v := strings.TrimSpace(req.Params.Arguments[name]); v != "" {
		return v
	}
	return fallback
}

func promptText(description, text string) *mcp.GetPromptResult {
	return &mcp.GetPromptResult{
		Description: description,
		Messages: []*mcp.PromptMessage{{
			Role:    "user",
			Content: &mcp.TextContent{Text: text},
		}},
	}
}
