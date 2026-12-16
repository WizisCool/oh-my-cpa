package demo

import (
	"embed"
	"encoding/base64"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/pluginregistry"
	"github.com/oh-my-cpa/oh-my-cpa/internal/pricing"
)

// fixtureInstanceName is the CPA instance the fixture impersonates. The console
// shows it in the header, so it reads like an operator's own gateway rather than
// like a test harness.
const fixtureInstanceName = "Default CPA"

// credential describes one OAuth credential the fixture publishes. The real
// account behind such a row would be a token; here it is a description, and the
// fixture never emits anything shaped like a secret.
type credential struct {
	name        string
	authIndex   string
	kind        string
	provider    string
	label       string
	email       string
	accountType string
	plan        string
	projectID   string
	models      []string
	success     int64
	failed      int64
	priority    int
	weight      int64
	note        string
	// displayName is the operator's own name for the credential, which Oh My CPA
	// stores rather than CPA; the unnamed rows show the masked account instead.
	displayName   string
	isDisabled    bool
	isUnavailable bool
}

// credentialCatalog is deliberately recognisable: the providers a real gateway
// holds after a few months of use, each with plausible traffic behind it.
func credentialCatalog() []credential {
	return []credential{
		{
			name: "codex-team-primary.json", authIndex: "auth-codex-01", kind: "codex", provider: "codex",
			label: "Codex · team primary", email: "ops@acme-labs.example", accountType: "oauth", plan: "pro",
			models:  []string{"gpt-6-luna", "gpt-6.1-sol", "gpt-6.1-terra", "gpt-6-astra"},
			success: 5420, failed: 68, priority: 10, weight: 5, note: "Primary ChatGPT Pro workspace seat", displayName: "Team primary",
		},
		{
			name: "codex-team-secondary.json", authIndex: "auth-codex-02", kind: "codex", provider: "codex",
			label: "Codex · overflow seat", email: "eng@acme-labs.example", accountType: "oauth", plan: "plus",
			models:  []string{"gpt-6-luna", "gpt-6.1-terra"},
			success: 1940, failed: 24, priority: 5, weight: 3, note: "Absorbs burst and cooldown overflow", displayName: "Overflow seat",
		},
		{
			name: "claude-work.json", authIndex: "auth-claude-01", kind: "claude", provider: "claude",
			label: "Claude · work", email: "ops@acme-labs.example", accountType: "oauth", plan: "pro",
			models:  []string{"claude-fable-5.2", "claude-opus-5.5", "claude-sonnet-5.5", "claude-haiku-5.5"},
			success: 3180, failed: 44, priority: 10, weight: 4, note: "Primary Claude Pro seat", displayName: "Claude Pro main",
		},
		{
			name: "gemini-personal.json", authIndex: "auth-gemini-01", kind: "gemini", provider: "gemini",
			label: "Gemini · AI Studio", email: "vision@acme-labs.example", accountType: "oauth", plan: "pro",
			models:  []string{"gemini-4-hydrogen", "gemini-4-carbon", "gemini-4-argon", "gemini-3.8-flash"},
			success: 1840, failed: 14, priority: 8, weight: 4, note: "Paid Gemini API tier for Carbon, Hydrogen & million-token windows", displayName: "Gemini 4 Studio",
		},
		{
			name: "kimi-coding.json", authIndex: "auth-kimi-01", kind: "kimi", provider: "kimi",
			label: "Kimi · coding plan", email: "ops@acme-labs.example", accountType: "oauth",
			models:  []string{"kimi-k3.1-pro", "kimi-k3"},
			success: 890, failed: 10, priority: 6, weight: 2,
		},
		{
			name: "xai-grok.json", authIndex: "auth-xai-01", kind: "xai", provider: "xai",
			label: "xAI · Grok", email: "research@acme-labs.example", accountType: "oauth",
			models:  []string{"grok-4.7"},
			success: 520, failed: 8, priority: 4, weight: 2,
		},
		{
			name: "antigravity-studio.json", authIndex: "auth-antigravity-01", kind: "antigravity", provider: "antigravity",
			label: "Antigravity · Ultra", accountType: "oauth", projectID: "acme-labs-studio",
			models:  []string{"gemini-4-carbon", "gemini-4-hydrogen", "gemini-4-argon", "gemini-3.8-flash-high"},
			success: 2150, failed: 16, priority: 10, weight: 5, note: "Google AI Ultra · Orchestrator (Carbon + Hydrogen) & /swarm", displayName: "Antigravity Ultra",
		},
		{
			name: "codex-billing-target.json", authIndex: "auth-codex-04", kind: "codex", provider: "codex",
			label: "Codex · billing migration", email: "billing@acme-labs.example", accountType: "oauth", plan: "pro",
			models:  []string{"gpt-6-luna", "gpt-6.1-sol"},
			success: 611, failed: 9, priority: 3, weight: 2, isUnavailable: true, note: "Seat pending billing migration",
		},
		{
			name: "codex-standby.json", authIndex: "auth-codex-03", kind: "codex", provider: "codex",
			label: "Codex · standby", email: "backup@acme-labs.example", accountType: "oauth", plan: "free",
			models:  []string{"gpt-6-luna"},
			success: 96, failed: 2, priority: 1, weight: 1, note: "Kept disabled for failover drills", isDisabled: true,
		},
	}
}

// compatibilityProvider is one OpenAI-compatible relay the gateway is configured
// to route through, with the credentials it holds.
type compatibilityProvider struct {
	name     string
	baseURL  string
	prefix   string
	priority int
	models   []modelRoute
	keys     []string
}

type modelRoute struct {
	name        string
	alias       string
	displayName string
}

// compatibilityCatalog covers the two shapes a real deployment mixes: a large
// first-party API and a self-hosted relay.
func compatibilityCatalog() []compatibilityProvider {
	// A request served through this list is attributed by the auth index its key carries,
	// so a provider named here has to declare the keys that will answer for it. The models
	// are the ones the fixture carries traffic for - a record naming a provider whose key
	// list is empty would render as an unattributed request.
	return []compatibilityProvider{
		{
			name: "Z.ai", baseURL: "https://api.z.ai/api/paas/v4", prefix: "zai", priority: 8,
			models: []modelRoute{
				{name: "glm-5.3-flash", displayName: "GLM 5.3 Flash"},
				{name: "glm-5.3", displayName: "GLM 5.3"},
			},
			keys: []string{"relay-zai-primary"},
		},
		{
			name: "DeepSeek", baseURL: "https://api.deepseek.com/v1", prefix: "ds", priority: 6,
			models: []modelRoute{
				{name: "deepseek-v4.1-flash-1017", alias: "deepseek-flash", displayName: "DeepSeek V4.1 Flash 1017"},
				{name: "deepseek-v4.1-flash", displayName: "DeepSeek V4.1 Flash"},
			},
			keys: []string{"relay-deepseek-primary", "relay-deepseek-secondary"},
		},
		{
			name: "Xiaomi MiMo", baseURL: "https://api.mimo.xiaomi.com/v1", prefix: "mimo", priority: 5,
			models: []modelRoute{
				{name: "mimo-v2.6-flash", displayName: "MiMo V2.6 Flash"},
				{name: "mimo-v2.6-pro", displayName: "MiMo V2.6 Pro"},
			},
			keys: []string{"relay-mimo-primary"},
		},
		{
			name: "DashScope (Qwen)", baseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", prefix: "qwen", priority: 4,
			models: []modelRoute{
				{name: "qwen3.8-omni-flash", displayName: "Qwen3.8 Omni Flash"},
				{name: "qwen3.8-max-0902", displayName: "Qwen3.8 Max"},
			},
			keys: []string{"relay-dashscope-primary"},
		},
		{
			name: "MiniMax", baseURL: "https://api.minimax.io/v1", prefix: "minimax", priority: 4,
			models: []modelRoute{
				{name: "minimax-m3.1-flash", displayName: "MiniMax M3.1 Flash"},
				{name: "minimax-m3", displayName: "MiniMax M3"},
			},
			keys: []string{"relay-minimax-primary"},
		},
	}
}

// compatibilityRecordLabel is the provider label CPA writes on a request served
// through the openai-compatibility list, derived from the provider's own name the
// way the gateway derives it. The fixture builds its records with this rather than
// with a literal, so the demonstration's provider labels cannot drift from what a
// real gateway writes - and the request list's resolution therefore has something
// real to match.
func compatibilityRecordLabel(providerName string) string {
	return management.OpenAICompatibilityLabelPrefix + strings.ToLower(providerName)
}

// compatibilityAuthIndex is the runtime auth index the fixture's credentials carry
// for the position-th key of a compatibility provider. The provider list the console
// reads and the request records it seeds both derive it here, so the two sides cannot
// disagree about which key answered a request.
func compatibilityAuthIndex(prefix string, position int) string {
	return fmt.Sprintf("auth-%s-%02d", prefix, position)
}

// apiKeyFamily is one of CPA's `{family}-api-key` credential lists.
type apiKeyFamily struct {
	family string
	keys   []familyKey
}

type familyKey struct {
	apiKey    string
	authIndex string
	baseURL   string
	models    []modelRoute
	priority  int
	weight    int
}

// familyCatalog holds the first-party credentials CPA stores as its own lists.
// The values are deliberately not shaped like any provider's keys: the demo's
// configuration source view shows the file unmasked, as the product's does, and
// the dataset's privacy check refuses anything that looks like a real credential.
// Nothing in the demo contacts the hosts they point at.
func familyCatalog() []apiKeyFamily {
	return []apiKeyFamily{
		{
			family: "claude",
			keys: []familyKey{{
				apiKey: "demo-claude-upstream-0001", authIndex: "key-claude-01",
				models:   []modelRoute{{name: "claude-sonnet-5.5", alias: "sonnet"}, {name: "claude-haiku-5.5", alias: "haiku"}},
				priority: 5, weight: 3,
			}},
		},
		{
			family: "gemini",
			keys: []familyKey{{
				apiKey: "demo-gemini-upstream-0001", authIndex: "key-gemini-01",
				models:   []modelRoute{{name: "gemini-4-hydrogen", alias: "hydrogen"}, {name: "gemini-4-carbon", alias: "carbon"}, {name: "gemini-4-argon"}},
				priority: 6, weight: 3,
			}},
		},
		{
			family: "codex",
			keys: []familyKey{{
				apiKey: "demo-codex-upstream-0001", authIndex: "key-codex-01", baseURL: "https://api.openai.com/v1",
				models:   []modelRoute{{name: "gpt-6-luna", alias: "luna"}, {name: "gpt-6.1-terra-high", alias: "terra-high"}},
				priority: 5, weight: 2,
			}},
		},
	}
}

// gatewayKey is one client key through which callers reach the gateway. The
// alias is Oh My CPA's own metadata, which is what the request list renders.
type gatewayKey struct {
	value string
	alias string
	// usageWeight decides how much of the fabricated traffic this key carries.
	usageWeight int
	// userAgent is the client product that uses this key, as CPA reports it after
	// minimisation: the first token of the header. It is what names the caller on
	// the routing page, so each key is one recognisable agent.
	userAgent string
}

func gatewayKeyCatalog() []gatewayKey {
	return []gatewayKey{
		{value: "omc-demo-key-platform", alias: "platform-services", usageWeight: 5, userAgent: "opencode/0.15.8"},
		{value: "omc-demo-key-ci", alias: "ci-pipelines", usageWeight: 3, userAgent: "codex_cli_rs/0.47.0"},
		// The alias is rendered in the request list, and the demonstration is public, so
		// it names a role rather than a person: an operator's own device name here would
		// put their identity on a page anyone can open.
		{value: "omc-demo-key-laptop", alias: "personal-laptop", usageWeight: 2, userAgent: "claude-cli/2.0.14"},
		{value: "omc-demo-key-eval", alias: "eval-harness", usageWeight: 1, userAgent: "python-httpx/0.27.2"},
	}
}

// modelProfile describes how one model behaves: which provider answers it, how
// large its traffic is, and what its requests look like. The shapes matter more
// than the exact numbers - a reasoning model that emits thousands of reasoning
// tokens and a flash model that answers in a few hundred are what make the
// dashboard read as a real instance.
type modelProfile struct {
	name     string
	provider string
	// servedAs is the model this one's upstream occasionally answers with
	// instead, so the request list has substitutions to show: a subscription
	// routing a frontier model to a cheaper sibling, and a canary build answering
	// under its own name. Empty for a model that is always served as requested.
	servedAs string
	// weight is the share of requests this model carries relative to its peers.
	weight int
	// authType is what CPA records for the credential that answered.
	authType   string
	endpoint   string
	inputMean  int64
	outputMean int64
	// reasonShare is the part of the answer the model spends thinking. It is a
	// share of the output rather than a count of its own, because that is how
	// every provider reports it: reasoning tokens are a subset of the completion.
	reasonShare float64
	cacheRead   float64
	cacheCreate float64
	// latencyMS is the mean end-to-end time; ttftRatio is the share of it before
	// the first token.
	latencyMS int64
	ttftRatio float64
	// failureRate is the share of requests this model refuses, before the global
	// failure floor is applied.
	failureRate float64
}

func modelCatalog() []modelProfile {
	return []modelProfile{
		// The catalogue is drawn from what carries the most traffic today, checked against
		// OpenRouter's published ranking and OpenCode Go's list of curated coding models
		// rather than from memory. A demonstration whose "frontier" names are two
		// generations old undermines the thing it is showing: an operator reading the
		// model breakdown is reading a claim about what people run now.
		//
		// The weights are the ranking's order of magnitude, so the busiest line is the
		// busiest model rather than whichever name happens to sit first.
		{name: "deepseek-v4.1-flash-1017", provider: compatibilityRecordLabel("DeepSeek"), weight: 22, authType: "api_key", endpoint: "/v1/chat/completions",
			inputMean: 11200, outputMean: 1380, reasonShare: 0.3, cacheRead: 0.62, cacheCreate: 0.02,
			latencyMS: 2400, ttftRatio: 0.27, failureRate: 0.007},
		{name: "glm-5.3-flash", provider: compatibilityRecordLabel("Z.ai"), weight: 20, authType: "api_key", endpoint: "/v1/chat/completions",
			inputMean: 15900, outputMean: 2140, reasonShare: 0.5, cacheRead: 0.6, cacheCreate: 0.07,
			latencyMS: 3200, ttftRatio: 0.18, failureRate: 0.011},
		{name: "gpt-6-luna", provider: "codex", weight: 18, authType: "oauth", endpoint: "/v1/responses",
			inputMean: 14600, outputMean: 1820, reasonShare: 0.45, cacheRead: 0.63, cacheCreate: 0.08,
			latencyMS: 6400, ttftRatio: 0.17, failureRate: 0.012},
		{name: "mimo-v2.6-flash", provider: compatibilityRecordLabel("Xiaomi MiMo"), weight: 12, authType: "api_key", endpoint: "/v1/chat/completions",
			inputMean: 11800, outputMean: 1540, reasonShare: 0.35, cacheRead: 0.52, cacheCreate: 0.02,
			latencyMS: 3100, ttftRatio: 0.25, failureRate: 0.009},
		{name: "claude-opus-5.5", provider: "claude", weight: 9, authType: "oauth", endpoint: "/v1/messages",
			inputMean: 18600, outputMean: 3120, reasonShare: 0.4, cacheRead: 0.54, cacheCreate: 0.15,
			latencyMS: 11800, ttftRatio: 0.23, failureRate: 0.018},
		{name: "kimi-k3.1-pro", provider: "kimi", weight: 8, authType: "oauth", endpoint: "/v1/chat/completions",
			inputMean: 13400, outputMean: 1920, reasonShare: 0.45, cacheRead: 0.48, cacheCreate: 0.03,
			latencyMS: 4900, ttftRatio: 0.24, failureRate: 0.01},
		{name: "claude-sonnet-5.5", provider: "claude", weight: 7, authType: "oauth", endpoint: "/v1/messages",
			inputMean: 13100, outputMean: 2380, reasonShare: 0.3, cacheRead: 0.59, cacheCreate: 0.13,
			latencyMS: 6200, ttftRatio: 0.21, failureRate: 0.013},
		{name: "gpt-6.1-sol", provider: "codex", weight: 6, authType: "oauth", endpoint: "/v1/responses",
			inputMean: 16200, outputMean: 2060, reasonShare: 0.55, cacheRead: 0.61, cacheCreate: 0.09,
			latencyMS: 8200, ttftRatio: 0.16, failureRate: 0.012},
		{name: "minimax-m3.1-flash", provider: compatibilityRecordLabel("MiniMax"), weight: 5, authType: "api_key", endpoint: "/v1/chat/completions",
			inputMean: 10800, outputMean: 1490, reasonShare: 0.35, cacheRead: 0.48, cacheCreate: 0.02,
			latencyMS: 3600, ttftRatio: 0.26, failureRate: 0.008},
		{name: "grok-4.7", provider: "xai", weight: 4, authType: "oauth", endpoint: "/v1/chat/completions",
			inputMean: 12400, outputMean: 1690, reasonShare: 0.45, cacheRead: 0.38, cacheCreate: 0.02,
			latencyMS: 6400, ttftRatio: 0.27, failureRate: 0.015},
		{name: "qwen3.8-omni-flash", provider: compatibilityRecordLabel("DashScope (Qwen)"), weight: 3, authType: "api_key", endpoint: "/v1/chat/completions",
			inputMean: 8100, outputMean: 1120, reasonShare: 0.25, cacheRead: 0.4, cacheCreate: 0.02,
			latencyMS: 2600, ttftRatio: 0.32, failureRate: 0.008},
		// Antigravity Orchestrator pairs Gemini 4 Carbon (deep architecture, security
		// audits, and complex planning with high thinking-token depth) with Gemini 4
		// Hydrogen (2.5x faster agentic execution, parallel codebase reads, and surgical
		// edits). Including both captures the contrast in latency, reasoning share, and cost.
		{name: "gemini-4-hydrogen", provider: "antigravity", weight: 14, authType: "oauth", endpoint: "/v1beta/models",
			inputMean: 18400, outputMean: 1620, reasonShare: 0.38, cacheRead: 0.62, cacheCreate: 0.04,
			latencyMS: 2800, ttftRatio: 0.21, failureRate: 0.006},
		{name: "gemini-4-carbon", provider: "antigravity", weight: 6, authType: "oauth", endpoint: "/v1beta/interactions",
			inputMean: 24800, outputMean: 3640, reasonShare: 0.66, cacheRead: 0.58, cacheCreate: 0.05,
			latencyMS: 12400, ttftRatio: 0.32, failureRate: 0.009},
		{name: "gemini-3.8-flash-high", servedAs: "gemini-3.8-flash-n", provider: "antigravity", weight: 2, authType: "oauth", endpoint: "/v1beta/models",
			inputMean: 14200, outputMean: 1380, reasonShare: 0.3, cacheRead: 0.49, cacheCreate: 0.04,
			latencyMS: 2700, ttftRatio: 0.28, failureRate: 0.009},
		{name: "gemini-4-argon", provider: "gemini", weight: 3, authType: "oauth", endpoint: "/v1beta/models",
			inputMean: 12800, outputMean: 1640, reasonShare: 0.45, cacheRead: 0.55, cacheCreate: 0.04,
			latencyMS: 4200, ttftRatio: 0.24, failureRate: 0.008},
		{name: "claude-fable-5.2", provider: "claude", weight: 2, authType: "oauth", endpoint: "/v1/messages",
			inputMean: 22400, outputMean: 3920, reasonShare: 0.65, cacheRead: 0.58, cacheCreate: 0.14,
			latencyMS: 14800, ttftRatio: 0.22, failureRate: 0.015},
		// A reasoning model on a subscription, so the request list shows a long-thinking
		// row beside the fast ones and the cost column has a high-priced entry to report.
		{name: "gpt-6-astra", servedAs: "gpt-6.1-sol", provider: "codex", weight: 1, authType: "oauth", endpoint: "/v1/responses",
			inputMean: 21400, outputMean: 3860, reasonShare: 0.7, cacheRead: 0.57, cacheCreate: 0.11,
			latencyMS: 16400, ttftRatio: 0.2, failureRate: 0.016},
	}
}

// openRouterSnapshot is a trimmed copy of OpenRouter's real model list, the one the
// demo's price book, model picker and automatic matches are read from. It is data
// captured from the live source rather than rates written by hand, so the demo's
// automatic prices are what a synced deployment would show, and it is decoded by the
// same decoder a sync uses.
//
//go:embed openrouter_snapshot.json
var openRouterSnapshot []byte

// linkedModels are served models an operator pinned to a chosen OpenRouter model.
// DeepSeek's endpoint serves the July snapshot, which the automatic match would not
// pick over the undated id, so the price follows the pin. Antigravity names a
// reasoning tier in the model id, which no OpenRouter entry carries.
var linkedModels = map[string]string{
	"gemini-3.8-flash-high": "google/gemini-3.8-flash",
}

// unpricedCatalogModels are models the gateway offers that no price covers yet. They
// carry no traffic, which is the case the attention inbox exists for: a model an
// operator just configured, whose name only resembles an OpenRouter entry, so it is
// offered as a suggestion rather than matched.
var unpricedCatalogModels = []string{"gpt-6.1-terra-high"}

// priceRow is one hand-set price, in USD per million tokens.
type priceRow struct {
	model      string
	prompt     float64
	completion float64
	cacheRead  float64
	cacheWrite float64
	tiers      []pricing.PriceTier
}

// customPriceCatalog is the rates an operator set by hand: the relay and
// self-hosted models whose operator decides their own price. Every other served
// model is priced from the OpenRouter snapshot.
func customPriceCatalog() []priceRow {
	return []priceRow{
		{model: "mimo-v2.6-flash", prompt: 0.14, completion: 0.28, cacheRead: 0.0028, cacheWrite: 0.14},
		// A priority lane, so the demo shows a request billed on the upstream's fast
		// lane at its own rates beside the same model's standard requests.
		{model: "minimax-m3.1-flash", prompt: 0.15, completion: 0.60, cacheRead: 0.015, cacheWrite: 0.15, tiers: []pricing.PriceTier{{
			ServiceTiers: []string{"priority"}, PromptPricePer1M: demoRate(0.225), CompletionPer1M: demoRate(0.90),
			CacheReadPer1M: demoRate(0.0225), CacheWritePer1M: demoRate(0.225),
		}}},
		{model: "qwen3.8-omni-flash", prompt: 0.15, completion: 0.47, cacheRead: 0.016, cacheWrite: 0.15},
	}
}

func demoRate(value float64) *float64 { return &value }

// channelCatalog is the channel multipliers the fixture configures: the Qwen
// endpoint is billed under a coding-plan discount, so every request it answers
// costs half its list price.
func channelCatalog() []channelRow {
	return []channelRow{
		{channel: compatibilityRecordLabel("DashScope (Qwen)"), multiplier: 0.5, note: "Coding-plan discount on the Qwen endpoint"},
	}
}

type channelRow struct {
	channel    string
	multiplier float64
	note       string
}

// PricingCatalogModels names every model the demo's price book lists, priced or
// not, in order. The dataset export captures one editor read per model.
func PricingCatalogModels() []string {
	targets := pricingCatalogTargets()
	models := make([]string, 0, len(targets))
	for model := range targets {
		models = append(models, model)
	}
	sort.Strings(models)
	return models
}

// pluginEntry is one installed CPA plugin, in the shape CPA's plugin host reports it.
//
// Fixture artwork is self-contained so the demo can show plugin branding without
// contacting a publisher's host.
type pluginEntry struct {
	id            string
	name          string
	version       string
	author        string
	repository    string
	logo          string
	isEnabled     bool
	isConfigured  bool
	isRegistered  bool
	supportsOAuth bool
	supportsQuota bool
	configFields  []map[string]any
	config        map[string]any
}

// storePluginEntry is one plugin a store registry offers.
type storePluginEntry struct {
	id               string
	name             string
	version          string
	author           string
	description      string
	repository       string
	license          string
	tags             []string
	logo             string
	sourceID         string
	installedVersion string
}

// demoPluginLogos are resized copies of the artwork published by the OMC plugin registry.
//
//go:embed plugin-logos/*.png
var demoPluginLogos embed.FS

type realPluginFixture struct {
	id, name, installedVersion, version, description string
}

var realPluginFixtures = []realPluginFixture{
	{"omc-qoder-oauth", "OMC Qoder OAuth", "0.2.1", "0.2.2", "Native Qoder provider with OAuth login, model discovery, OpenAI-compatible requests and quota."},
	{"omc-zcode-oauth", "OMC ZCode OAuth", "0.2.2", "0.2.3", "Native ZCode provider with Z.ai and BigModel OAuth login, model discovery and quota."},
	{"omc-workbuddy-oauth", "OMC WorkBuddy OAuth", "0.1.7", "0.1.8", "Native WorkBuddy provider with OAuth login, model discovery and quota."},
	{"omc-opencode-zen-free", "OMC OpenCode Zen Free", "0.1.0", "0.1.2", "OpenCode Zen free models with public-credential login and live model discovery."},
}

func realPluginLogo(id string) string {
	data, err := demoPluginLogos.ReadFile("plugin-logos/" + id + ".png")
	if err != nil {
		panic(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
}

// fixtureLogo draws a plugin mark as an inline SVG, so the demo shows plugin artwork
// without anything to fetch.
func fixtureLogo(initials, color string) string {
	svg := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 48 48"><rect width="48" height="48" rx="12" fill="` + color +
		`"/><text x="24" y="30" font-family="sans-serif" font-size="17" font-weight="700" fill="#fff" text-anchor="middle">` + initials + `</text></svg>`
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg))
}

func configField(name, fieldType, description string, enumValues ...string) map[string]any {
	field := map[string]any{"name": name, "type": fieldType, "description": description, "enum_values": []string{}}
	if len(enumValues) > 0 {
		field["enum_values"] = enumValues
	}
	return field
}

func pluginCatalog() []pluginEntry {
	plugins := make([]pluginEntry, 0, len(realPluginFixtures)+3)
	for _, plugin := range realPluginFixtures {
		plugins = append(plugins, pluginEntry{
			id: plugin.id, name: plugin.name, version: plugin.installedVersion, author: "OMC-Community",
			repository: "omc-community/" + plugin.id, logo: realPluginLogo(plugin.id),
			isEnabled: true, isConfigured: true, isRegistered: true, supportsOAuth: true, supportsQuota: true,
			configFields: []map[string]any{}, config: map[string]any{"enabled": true},
		})
	}
	return append(plugins, []pluginEntry{
		{
			id: "usage-exporter", name: "Usage exporter", version: "1.4.2", author: "router-for-me",
			repository: "router-for-me/cpa-plugin-usage-exporter", logo: fixtureLogo("UE", "#0F766E"),
			isEnabled: true, isConfigured: true, isRegistered: true,
			configFields: []map[string]any{
				configField("bucket", "string", "Destination bucket name."),
				configField("region", "enum", "Bucket region.", "us-east-1", "eu-west-1", "ap-southeast-1"),
				configField("flush-interval-seconds", "integer", "How often buffered records are uploaded."),
				configField("compress", "boolean", "Gzip each uploaded batch."),
				configField("include-models", "array", "Only export records for these models; empty exports all."),
			},
			config: map[string]any{
				"enabled": true, "priority": 10, "bucket": "cpa-usage-archive", "region": "eu-west-1",
				"flush-interval-seconds": 60, "compress": true, "include-models": []any{},
			},
		},
		{
			id: "prompt-redactor", name: "Prompt redactor", version: "0.9.0", author: "community",
			repository: "cpa-community/prompt-redactor",
			isEnabled:  true, isConfigured: false, isRegistered: true,
			configFields: []map[string]any{
				configField("mode", "enum", "What happens to a matched span.", "mask", "drop"),
				configField("patterns", "array", "Regular expressions whose matches are redacted."),
				configField("replacement", "string", "Text a masked span is replaced with."),
			},
			config: map[string]any{},
		},
		{
			id: "quota-notifier", name: "Quota notifier", version: "2.1.0", author: "community",
			repository: "cpa-community/quota-notifier", logo: fixtureLogo("QN", "#B45309"),
			isEnabled: false, isConfigured: true, isRegistered: true,
			configFields: []map[string]any{
				configField("webhook-url", "string", "Where the notification is posted."),
				configField("threshold-percent", "number", "Remaining quota that triggers a notification."),
				configField("labels", "object", "Extra labels attached to every notification."),
			},
			config: map[string]any{
				"enabled": false, "webhook-url": "https://hooks.example.net/cpa-quota",
				"threshold-percent": 15, "labels": map[string]any{"team": "platform"},
			},
		},
	}...)
}

func pluginStoreCatalog() []storePluginEntry {
	plugins := make([]storePluginEntry, 0, len(realPluginFixtures)+8)
	for _, plugin := range realPluginFixtures {
		plugins = append(plugins, storePluginEntry{
			id: plugin.id, name: plugin.name, version: plugin.version, installedVersion: plugin.installedVersion,
			author: "OMC-Community", description: plugin.description, repository: "omc-community/" + plugin.id,
			license: "MIT", tags: []string{"Provider", "OAuth", "OMC"}, logo: realPluginLogo(plugin.id),
			sourceID: pluginregistry.SourceID(pluginregistry.OMCSourceURL),
		})
	}
	return append(plugins, []storePluginEntry{
		{id: "usage-exporter", name: "Usage exporter", version: "1.5.0", author: "router-for-me",
			description: "Streams every captured request record to an S3-compatible bucket.",
			repository:  "router-for-me/cpa-plugin-usage-exporter", license: "MIT",
			tags: []string{"observability", "export"}, logo: fixtureLogo("UE", "#0F766E"),
			sourceID: "official", installedVersion: "1.4.2"},
		{id: "otel-bridge", name: "OpenTelemetry bridge", version: "1.0.3", author: "router-for-me",
			description: "Exports request traces to an OTLP collector, one span per upstream attempt, with the model, credential index and latency as attributes.",
			repository:  "router-for-me/cpa-plugin-otel-bridge", license: "Apache-2.0",
			tags: []string{"observability", "tracing"}, logo: fixtureLogo("OT", "#4F46E5"), sourceID: "official"},
		{id: "cost-anomaly", name: "Cost anomaly detector", version: "0.4.1", author: "router-for-me",
			description: "Flags a model whose spend leaves its trailing baseline.",
			repository:  "router-for-me/cpa-plugin-cost-anomaly", license: "MIT",
			tags: []string{"cost", "alerting"}, sourceID: "official"},
		// The official registry is a catalogue: it also lists plugins whose code stays in
		// the author's own repository, which the console marks differently from the
		// vendor's own plugins.
		{id: "deepseek-search", name: "DeepSeek Search", version: "0.1.0", author: "karuboniru",
			description: "Adds DeepSeek-powered web search to Responses-compatible models, with streaming, multi-round search, and client-carried search context.",
			repository:  "karuboniru/deepseek-search", license: "MIT",
			tags: []string{"Search", "DeepSeek", "Responses", "Streaming"}, logo: fixtureLogo("DS", "#4D6BFE"),
			sourceID: "official"},
		{id: "quota-notifier", name: "Quota notifier", version: "2.1.0", author: "community",
			description: "Posts a webhook when a credential's quota window crosses a threshold.",
			repository:  "cpa-community/quota-notifier", license: "MIT",
			tags: []string{"quota", "alerting"}, logo: fixtureLogo("QN", "#B45309"),
			sourceID: "community", installedVersion: "2.1.0"},
		{id: "team-router", name: "Team router", version: "1.2.0", author: "community",
			description: "Routes a caller key to a credential pool by team.",
			repository:  "cpa-community/team-router", license: "BSD-3-Clause",
			tags: []string{"routing"}, logo: fixtureLogo("TR", "#BE185D"), sourceID: "community"},
		// OMC-Community registry: the default source the console manages, whose
		// organization-maintained entries are pinned above every other registry's.
		{id: "usage-digest", name: "Usage digest", version: "0.3.0", author: "OMC-Community",
			description: "Posts a daily spend and request summary for this console to a webhook.",
			repository:  "omc-community/omc-usage-digest", license: "MIT",
			tags: []string{"observability", "digest"}, logo: fixtureLogo("UD", "#0369A1"),
			sourceID: pluginregistry.SourceID(pluginregistry.OMCSourceURL)},
		// The registry also curates community plugins, whose code stays in the author's
		// own account; the console marks them apart from the ones OMC-Community maintains.
		{id: "model-bench", name: "Model bench", version: "0.2.0", author: "bench-lab",
			description: "Runs a fixed reasoning set against a model and keeps the scores for comparison.",
			repository:  "bench-lab/cpa-model-bench", license: "MIT",
			tags: []string{"evaluation"}, logo: fixtureLogo("MB", "#7C3AED"),
			sourceID: pluginregistry.SourceID(pluginregistry.OMCSourceURL)},
	}...)
}

// pluginStoreSources are the registries the fixture's store lists, keyed by source id.
func pluginStoreSources() []map[string]any {
	return []map[string]any{
		{"id": "official", "name": "official", "url": "https://plugins.router-for-me.example/registry.json"},
		{"id": "community", "name": "plugins.cpa-community.example", "url": "https://plugins.cpa-community.example/registry.json"},
		// CPA names a custom source after its URL host; the console renames this one.
		{"id": pluginregistry.SourceID(pluginregistry.OMCSourceURL), "name": "raw.githubusercontent.com", "url": pluginregistry.OMCSourceURL},
	}
}

// pluginsSection is the `plugins` block of the fixture's configuration document.
func pluginsSection() map[string]any {
	configs := map[string]any{}
	for _, plugin := range pluginCatalog() {
		if plugin.isConfigured {
			configs[plugin.id] = plugin.config
		}
	}
	return map[string]any{
		"enabled": true,
		"dir":     "plugins",
		"store-sources": []string{
			"https://plugins.cpa-community.example/registry.json",
			// The console appends its own registry when it reconciles the list; the
			// fixture starts from the state a running installation is in.
			pluginregistry.OMCSourceURL,
		},
		"store-auth": []map[string]any{{
			"match": "https://plugins.cpa-community.example/", "apply-to": []string{"registry", "artifact"},
			"type": "bearer", "token-env": "CPA_COMMUNITY_PLUGIN_TOKEN",
		}},
		"configs": configs,
	}
}

// errorLogFiles are the request-error logs the log page lists.
//
// The names are the log's own convention - it stamps each file with the moment it
// opened - so they are derived from the same instant their `modified` time is, rather
// than written out. A fixed name beside a moving timestamp ages: within a week the
// list would be offering files dated months ago, which is exactly the "obviously a
// fixture" look the demo has to avoid.
//
// Downloading one is refused in demo mode: the file behind it would be a raw request log.
func errorLogFiles(now time.Time) []map[string]any {
	entries := []struct {
		ago  time.Duration
		size int64
	}{
		{2 * time.Hour, 18_442},
		{8 * time.Hour, 7_930},
		{26 * time.Hour, 31_205},
	}
	files := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		openedAt := now.Add(-entry.ago)
		files = append(files, map[string]any{
			"name":     "request-error-" + openedAt.UTC().Format("2006-01-02T15-04-05Z") + ".log",
			"size":     entry.size,
			"modified": openedAt.Unix(),
		})
	}
	return files
}

// logTail is the CPA file log the log page tails. It reads like a gateway that
// has been running: routing decisions, retries, a cooldown.
func logTail(now time.Time) []string {
	entries := []struct {
		ago     time.Duration
		message string
	}{
		{90 * time.Second, `level=info msg="request completed" model=gpt-6-luna provider=codex auth_index=auth-codex-01 status=200 latency_ms=5420 stream=true`},
		{3 * time.Minute, `level=info msg="request completed" model=claude-sonnet-5.5 provider=claude auth_index=auth-claude-01 status=200 latency_ms=6120 stream=true`},
		{5 * time.Minute, `level=warn msg="credential cooling down" auth_index=auth-codex-02 reason=rate_limited cooldown_seconds=28`},
		{6 * time.Minute, `level=error msg="upstream returned an error" model=gpt-6.1-sol provider=codex auth_index=auth-codex-02 status=429 body="rate limit reached"`},
		{6 * time.Minute, `level=info msg="retrying with the next credential" model=gpt-6.1-sol auth_index=auth-codex-01 attempt=2`},
		{8 * time.Minute, `level=info msg="request completed" model=gemini-4-hydrogen provider=antigravity auth_index=auth-antigravity-01 status=200 latency_ms=2640 stream=true`},
		{10 * time.Minute, `level=info msg="request completed" model=gemini-4-carbon provider=antigravity auth_index=auth-antigravity-01 status=200 latency_ms=11820 stream=true`},
		{11 * time.Minute, `level=info msg="routing decision" strategy=round-robin model=deepseek-v4.1-flash-1017 candidates=2 selected=auth-ds-01`},
		{14 * time.Minute, `level=info msg="request completed" model=glm-5.3-flash provider=openai-compatibility:z.ai auth_index=auth-zai-01 status=200 latency_ms=2980 stream=true`},
		{19 * time.Minute, `level=info msg="usage record queued" channel=usage records=1`},
		{24 * time.Minute, `level=info msg="request completed" model=claude-opus-5.5 provider=claude auth_index=auth-claude-01 status=200 latency_ms=10840 stream=true`},
	}
	// The request lines are in the gin access-log shape CPA writes, which is what
	// the log page reads a method, a path and a status from.
	requests := []struct {
		ago                                     time.Duration
		requestID, status, latency, method, url string
	}{
		{90 * time.Second, "9f2c41aa", "200", "5.420s", "POST", "/v1/responses"},
		{3 * time.Minute, "5b7e0c13", "200", "6.120s", "POST", "/v1/messages"},
		{6 * time.Minute, "c81d77f0", "429", "380ms", "POST", "/v1/responses"},
		{8 * time.Minute, "2a6b93de", "200", "2.640s", "POST", "/v1beta/models/gemini-4-hydrogen:streamGenerateContent?alt=sse"},
		{10 * time.Minute, "4e91c0ab", "200", "11.82s", "POST", "/v1beta/interactions"},
		{12 * time.Minute, "e04f5a67", "200", "3ms", "GET", "/v1/models"},
		{14 * time.Minute, "71c3d2b8", "200", "2.980s", "POST", "/v1/chat/completions"},
		{21 * time.Minute, "0d9a6e42", "401", "1ms", "GET", "/v1/models"},
		{24 * time.Minute, "b3f81c55", "200", "10.84s", "POST", "/v1/messages"},
	}
	type datedLine struct {
		ago  time.Duration
		text string
	}
	dated := make([]datedLine, 0, len(entries)+len(requests))
	stamp := func(ago time.Duration) string { return now.Add(-ago).UTC().Format("2006-01-02T15:04:05.000Z") }
	for _, entry := range entries {
		dated = append(dated, datedLine{entry.ago, fmt.Sprintf("%s %s", stamp(entry.ago), entry.message)})
	}
	for _, request := range requests {
		dated = append(dated, datedLine{request.ago, fmt.Sprintf(`[%s] [%s] [info ] [gin_logger.go:101] %s | %s | 203.0.113.24 | %s "%s"`,
			stamp(request.ago), request.requestID, request.status, request.latency, request.method, request.url)})
	}
	// Newest first, as the entries above are written; a request line follows the
	// gateway message it shares a moment with.
	sort.SliceStable(dated, func(left, right int) bool { return dated[left].ago < dated[right].ago })
	lines := make([]string, 0, len(dated))
	for _, line := range dated {
		lines = append(lines, line.text)
	}
	return lines
}

// configDocument is the gateway's configuration in the v8 layout, as CPA's v8
// view renders a migrated file. When includeAuthIndex is true, each upstream
// key carries its runtime `auth_index` just as CPA v8.1.7+ injects on JSON
// reads of `/v8/management/config` and `/v8/management/config/api-keys/<family>`.
// YAML views leave `auth_index` absent.
func configDocument() map[string]any {
	return buildConfigDocument(false)
}

func configDocumentWithAuthIndexes() map[string]any {
	return buildConfigDocument(true)
}

func buildConfigDocument(includeAuthIndex bool) map[string]any {
	upstreamGroups := map[string]any{"openai-compatibility": v8Groups("openai-compatibility", compatibilitySection(), includeAuthIndex)}
	for _, family := range []string{"claude", "gemini", "codex"} {
		upstreamGroups[family] = v8Groups(family, familySection(family), includeAuthIndex)
	}
	return map[string]any{
		"config-version": 8,
		"server":         map[string]any{"server-id": fixtureCPAServerID, "host": "0.0.0.0", "port": 8317},
		"management":     map[string]any{"allow-remote": false, "disable-control-panel": false},
		"access":         map[string]any{"api-keys": gatewayKeyValues()},
		"requests":       map[string]any{"proxy-url": ""},
		"routing": map[string]any{
			"strategy":           "round-robin",
			"force-model-prefix": false,
			"retry":              map[string]any{"request-retry": 2, "max-retry-interval": 30, "max-retry-credentials": 3},
		},
		"observability": map[string]any{
			"logs": map[string]any{
				"debug": false, "logging-to-file": true, "request-log": true,
				"logs-max-total-size-mb": 128, "error-logs-max-files": 20,
			},
			"usage": map[string]any{"usage-statistics-enabled": true},
		},
		"oauth": map[string]any{
			"providers":             map[string]any{"aistudio": map[string]any{"ws-auth": false}},
			"model-alias":           oauthModelAliases(),
			"excluded-models":       oauthExcludedModels(),
			"request-scoped-errors": oauthRequestScopedErrors(),
		},
		"api-keys": upstreamGroups,
		"plugins":  pluginsSection(),
	}
}

// v8Groups turns the demo catalog entries into v8 provider groups. JSON reads
// carry each key's runtime `auth_index`; stored YAML documents omit it.
func v8Groups(family string, entries []map[string]any, includeAuthIndex bool) []map[string]any {
	groups := make([]map[string]any, 0, len(entries))
	for index, entry := range entries {
		group := map[string]any{}
		for key, value := range entry {
			switch key {
			case "api-key", "auth-index", "api-key-entries":
			default:
				group[key] = value
			}
		}
		if _, named := group["name"]; !named {
			group["name"] = fmt.Sprintf("%s-%d", family, index+1)
		}
		keys := []map[string]any{}
		if apiKey, ok := entry["api-key"].(string); ok {
			item := map[string]any{"api-key": apiKey}
			if includeAuthIndex {
				if authIndex, ok := entry["auth-index"].(string); ok && strings.TrimSpace(authIndex) != "" {
					item["auth_index"] = authIndex
				}
			}
			keys = append(keys, item)
		}
		if nested, ok := entry["api-key-entries"].([]map[string]any); ok {
			for _, key := range nested {
				item := map[string]any{"api-key": key["api-key"]}
				if includeAuthIndex {
					if authIndex, ok := key["auth-index"].(string); ok && strings.TrimSpace(authIndex) != "" {
						item["auth_index"] = authIndex
					}
				}
				keys = append(keys, item)
			}
		}
		group["keys"] = keys
		groups = append(groups, group)
	}
	return groups
}

func gatewayKeyValues() []string {
	keys := gatewayKeyCatalog()
	values := make([]string, 0, len(keys))
	for _, key := range keys {
		values = append(values, key.value)
	}
	return values
}

func oauthModelAliases() map[string]any {
	return map[string]any{
		"codex": []map[string]any{
			{"name": "gpt-6.1-sol", "alias": "sol-high", "display-name": "GPT-6.1 Sol (high effort)", "fork": false},
			{"name": "gpt-6-luna", "alias": "luna-fast", "display-name": "GPT-6 Luna"},
		},
		"claude": []map[string]any{
			{"name": "claude-sonnet-5.5", "alias": "sonnet", "display-name": "Claude Sonnet 5.5"},
			{"name": "claude-haiku-5.5", "alias": "haiku", "display-name": "Claude Haiku 5.5"},
		},
	}
}

func oauthExcludedModels() map[string]any {
	return map[string]any{
		"codex":  []string{"gpt-6.1-terra"},
		"claude": []string{"claude-fable-5.1"},
	}
}

func oauthRequestScopedErrors() map[string]any {
	return map[string]any{
		"codex": []map[string]any{
			{
				"status": 400,
				"match":  []string{"context_window_exceeded"},
				"action": "stop",
			},
		},
		"claude": []map[string]any{
			{
				"status": 400,
				"match":  []string{"prompt is too long"},
				"action": "stop",
			},
		},
	}
}

// quotaPayloads answers the quota page's upstream reads. The quota service calls
// these provider URLs through CPA's api-call proxy; the fixture answers them
// locally, which is what keeps a deployed demo from reaching chatgpt.com or
// api.anthropic.com.
func quotaPayloads(now time.Time) map[string]any {
	resetAt := now.Add(2*time.Hour + 14*time.Minute).UTC().Format(time.RFC3339)
	weeklyResetInstant := now.Add(4*24*time.Hour + 6*time.Hour)
	weeklyReset := weeklyResetInstant.UTC().Format(time.RFC3339)
	// The credits document states the span its percentage covers, and the service reads the window's
	// length from it rather than assuming one, so the fixture states a whole week.
	creditsPeriodStart := weeklyResetInstant.Add(-7 * 24 * time.Hour).UTC().Format(time.RFC3339)
	return map[string]any{
		codexUsageURL: map[string]any{
			"plan_type": "pro",
			"rate_limit": map[string]any{
				"allowed": true,
				"primary_window": map[string]any{
					"used_percent": 42.5, "limit_window_seconds": 18000,
					"reset_after_seconds": 8040, "reset_at": now.Add(2*time.Hour + 14*time.Minute).Unix(),
				},
				"secondary_window": map[string]any{
					"used_percent": 61.2, "limit_window_seconds": 604800,
					"reset_after_seconds": 367200, "reset_at": now.Add(4*24*time.Hour + 6*time.Hour).Unix(),
				},
			},
			"credits": map[string]any{"has_credits": true, "unlimited": false, "balance": "48.25"},
		},
		codexResetCreditsURL: map[string]any{
			"available_count": 2,
			"credits": []map[string]any{
				{"id": "credit-01", "status": "available", "reset_type": "monthly", "granted_at": now.Add(-9 * 24 * time.Hour).Format(time.RFC3339), "expires_at": now.Add(21 * 24 * time.Hour).Format(time.RFC3339)},
				{"id": "credit-02", "status": "available", "reset_type": "promotional", "granted_at": now.Add(-2 * 24 * time.Hour).Format(time.RFC3339), "expires_at": now.Add(28 * 24 * time.Hour).Format(time.RFC3339)},
			},
		},
		codexSubscriptionURL: map[string]any{
			"plan_type":      "pro",
			"active_start":   now.Add(21*24*time.Hour).AddDate(0, -3, 0).UTC().Format(time.RFC3339),
			"active_until":   now.Add(21 * 24 * time.Hour).UTC().Format(time.RFC3339),
			"billing_period": "monthly",
			"will_renew":     true,
			"is_delinquent":  false,
		},
		claudeUsageURL: map[string]any{
			"five_hour":   map[string]any{"utilization": 16.0, "resets_at": resetAt},
			"seven_day":   map[string]any{"utilization": 32.0, "resets_at": weeklyReset},
			"extra_usage": map[string]any{"is_enabled": false, "monthly_limit": 0, "used_credits": 0},
			// The cloud session credit pool shares the legacy Fable key; its dollar
			// amounts make it a balance rather than a window.
			"iguana_necktie": map[string]any{"utilization": 30, "limit_dollars": 50, "used_dollars": 15, "remaining_dollars": 35, "resets_at": weeklyReset},
			"limits":         []map[string]any{{"kind": "session", "group": "five_hour", "percent": 16.0, "resets_at": resetAt, "is_active": true}},
		},
		claudeProfileURL: map[string]any{
			"account": map[string]any{
				"email":          "ops@acme-labs.example",
				"has_claude_pro": true,
				"has_claude_max": false,
			},
			"organization": map[string]any{
				"name":            "Acme Labs",
				"rate_limit_tier": "default_claude_pro_5x",
			},
			"has_extra_usage_enabled": false,
			"subscription_status":     "active",
		},
		// Listing-only, like the service's own grants read: the demo answers a
		// grant document so the Claude card's display path is exercised, and
		// there is no claim path anywhere to exercise.
		claudeGrantsURL: map[string]any{
			"cedar_ember": map[string]any{
				"eligible": true, "at_limit": false,
				"grants": []map[string]any{
					{
						"id": "demo-grant-weekly", "label": "Weekly Reset",
						"resets_total": 2, "resets_left": 1,
						"starts_at": now.Add(-2 * 24 * time.Hour).UTC().Format(time.RFC3339),
						"ends_at":   weeklyReset,
						"clears":    []string{"five_hour", "seven_day"},
						"paused":    false, "usable_now": true, "use_requires_limit": true,
					},
				},
			},
		},
		kimiUsageURL: map[string]any{
			"limits": []map[string]any{{
				"window": map[string]any{"duration": 300, "timeUnit": "TIME_UNIT_MINUTE"},
				"detail": map[string]any{"limit": 1000, "remaining": 682, "resetTime": resetAt},
			}},
		},
		// The credits document is the subscription's own window and the ledger beside it is the
		// account's metered spending. They are two reads on one path, and only the credits one
		// publishes a percentage for a subscription account.
		xaiCreditsURL: map[string]any{
			"config": map[string]any{
				"creditUsagePercent": 28.5,
				"currentPeriod":      map[string]any{"type": "USAGE_PERIOD_TYPE_WEEKLY", "start": creditsPeriodStart, "end": weeklyReset},
				"productUsage": []map[string]any{
					{"product": "grok-4", "usagePercent": 31.2},
					{"product": "grok-4-fast", "usagePercent": 14.8},
				},
			},
		},
		xaiUsageURL: map[string]any{
			"config": map[string]any{
				"monthlyLimit": map[string]any{"val": 20000},
				"used":         map[string]any{"val": 5700},
			},
		},
		xaiSubscriptionURL:         map[string]any{"subscriptionTier": "SUPERGROK"},
		xaiSettingsURL:             map[string]any{"subscription_tier_display": "SuperGrok"},
		antigravitySubscriptionURL: map[string]any{"currentTier": map[string]any{"id": "g1-pro-tier"}, "paidTier": map[string]any{"id": "g1-ultra-tier"}},
		metaUsageURL:               map[string]any{"subs_tier_name": "Muse Pro", "is_subs_active": true, "subs_usage": map[string]any{"window": map[string]any{"used_percent": 28, "window_duration_mins": 300, "resets_at": now.Add(3 * time.Hour).Unix()}, "weekly": map[string]any{"used_percent": 46, "resets_at": now.Add(4 * 24 * time.Hour).Unix()}}},
		antigravityUsageURL: map[string]any{
			// The three families a subscription reports, in the provider's own order: two that publish
			// a five-hour and a weekly bucket, and Gemini 4 Argon, which publishes weekly only. The
			// weekly-only family is what leaves one group's five-hour column empty in a row.
			"groups": []map[string]any{
				{
					"displayName": "Gemini Models",
					"buckets": []map[string]any{
						{"bucketId": "gemini-shared-week", "displayName": "Weekly Limit", "window": "weekly", "resetTime": weeklyReset, "remainingFraction": 0.71},
						{"bucketId": "gemini-shared-5h", "displayName": "Five Hour Limit", "window": "5h", "resetTime": resetAt, "remainingFraction": 0.86},
					},
				},
				{
					"displayName": "Claude and GPT models",
					"buckets": []map[string]any{
						{"bucketId": "aerolith-week", "displayName": "Weekly Limit", "window": "weekly", "resetTime": weeklyReset, "remainingFraction": 0.94},
						{"bucketId": "aerolith-5h", "displayName": "Five Hour Limit", "window": "5h", "resetTime": resetAt, "remainingFraction": 1.0},
					},
				},
				{
					"displayName": "Gemini 4 Argon",
					"buckets": []map[string]any{
						{"bucketId": "gemini-4-argon-week", "displayName": "Weekly Limit", "window": "weekly", "resetTime": weeklyReset, "remainingFraction": 0.5},
					},
				},
			},
		},
		devinUsageURL: map[string]any{
			"planStatus": map[string]any{
				"planInfo":                    map[string]any{"planName": "Team"},
				"dailyQuotaRemainingPercent":  74.0,
				"dailyQuotaResetAtUnix":       now.Add(6 * time.Hour).Unix(),
				"weeklyQuotaRemainingPercent": 61.5,
				"weeklyQuotaResetAtUnix":      now.Add(3 * 24 * time.Hour).Unix(),
			},
		},
	}
}

// quotaPayloadKeys is the URL list quotaPayloads answers, exported through a
// helper so the upstream and its test agree on what is covered.
func quotaPayloadKeys() []string {
	return []string{
		codexUsageURL, codexResetCreditsURL, codexSubscriptionURL, claudeUsageURL, claudeGrantsURL, claudeProfileURL,
		kimiUsageURL, xaiUsageURL, xaiCreditsURL, antigravityUsageURL, devinUsageURL,
		xaiSubscriptionURL, xaiSettingsURL, antigravitySubscriptionURL, metaUsageURL,
	}
}

// Provider URLs the quota service is allowed to call.
//
// They are duplicated rather than imported because internal/quota already owns the
// list and importing it would let a change there silently change what the fixture
// answers. The demo test asserts every one of them is still inside the quota
// allowlist, so the duplication cannot drift into answering a URL the console would
// never ask for - which would leave the quota page empty with no visible reason.
const (
	codexUsageURL        = "https://chatgpt.com/backend-api/wham/usage"
	codexResetCreditsURL = "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits"
	codexSubscriptionURL = "https://chatgpt.com/backend-api/subscriptions"
	claudeUsageURL       = "https://api.anthropic.com/api/oauth/usage"
	// The reset-grant listing is the same usage path with the grant program's
	// scoping query, answered exactly like the xAI credits document below.
	claudeGrantsURL  = "https://api.anthropic.com/api/oauth/usage?cedar_ember=1&skip_spend=1"
	claudeProfileURL = "https://api.anthropic.com/api/oauth/profile"
	kimiUsageURL     = "https://api.kimi.com/coding/v1/usages"
	// The monthly billing read is the first one the quota service tries for xAI, so
	// it is the one that has to answer; the paid-account probe behind it is never
	// reached once this succeeds.
	xaiSubscriptionURL         = "https://cli-chat-proxy.grok.com/v1/user"
	xaiSettingsURL             = "https://cli-chat-proxy.grok.com/v1/settings"
	antigravitySubscriptionURL = "https://daily-cloudcode-pa.googleapis.com/v1internal:loadCodeAssist"
	metaUsageURL               = "https://api.meta.ai/muse-code/key"
	xaiUsageURL                = "https://cli-chat-proxy.grok.com/v1/billing"
	// The credits document shares the ledger's path and is told apart by its query, which is why the
	// catalogue may name an endpoint with one.
	xaiCreditsURL = "https://cli-chat-proxy.grok.com/v1/billing?format=credits"
	// Antigravity is queried through a list of regional hosts and the first is used,
	// which is what makes this one the fixture's answer.
	antigravityUsageURL = "https://daily-cloudcode-pa.googleapis.com/v1internal:retrieveUserQuotaSummary"
	devinUsageURL       = "https://server.codeium.com/exa.seat_management_pb.SeatManagementService/GetUserStatus"
)

func compatibilitySection() []map[string]any {
	catalog := compatibilityCatalog()
	entries := make([]map[string]any, 0, len(catalog))
	for _, provider := range catalog {
		models := make([]map[string]any, 0, len(provider.models))
		for _, model := range provider.models {
			entry := map[string]any{"name": model.name}
			if model.alias != "" {
				entry["alias"] = model.alias
			}
			if model.displayName != "" {
				entry["display-name"] = model.displayName
			}
			models = append(models, entry)
		}
		keys := make([]map[string]any, 0, len(provider.keys))
		for index, key := range provider.keys {
			keys = append(keys, map[string]any{
				"api-key":    key,
				"auth-index": compatibilityAuthIndex(provider.prefix, index+1),
			})
		}
		entries = append(entries, map[string]any{
			"name":            provider.name,
			"disabled":        false,
			"prefix":          provider.prefix,
			"priority":        provider.priority,
			"base-url":        provider.baseURL,
			"api-key-entries": keys,
			"models":          models,
		})
	}
	return entries
}

func familySection(family string) []map[string]any {
	for _, catalog := range familyCatalog() {
		if catalog.family != family {
			continue
		}
		entries := make([]map[string]any, 0, len(catalog.keys))
		for _, key := range catalog.keys {
			entry := map[string]any{
				"api-key":    key.apiKey,
				"auth-index": key.authIndex,
				"priority":   key.priority,
				"weight":     key.weight,
			}
			if key.baseURL != "" {
				entry["base-url"] = key.baseURL
			}
			if len(key.models) > 0 {
				models := make([]map[string]any, 0, len(key.models))
				for _, model := range key.models {
					route := map[string]any{"name": model.name}
					if model.alias != "" {
						route["alias"] = model.alias
					}
					models = append(models, route)
				}
				entry["models"] = models
			}
			entries = append(entries, entry)
		}
		return entries
	}
	return nil
}

// authFileModels answers the per-credential model list the credential page
// expands, keyed by credential name.
func authFileModels(name string) []map[string]any {
	for _, item := range credentialCatalog() {
		if item.name != name {
			continue
		}
		models := make([]map[string]any, 0, len(item.models))
		for _, model := range item.models {
			models = append(models, map[string]any{"id": model, "display_name": displayNameForModel(model)})
		}
		return models
	}
	return []map[string]any{}
}

// channelModelDefinitions is the catalog an OAuth channel is served from: every
// model its credentials list, and the ones the channel's exclusion rules name,
// because an excluded model is in the catalog and absent from the credentials.
func channelModelDefinitions(channel string) []map[string]any {
	models := []map[string]any{}
	seen := map[string]bool{}
	add := func(model string) {
		if seen[model] || strings.Contains(model, "*") {
			return
		}
		seen[model] = true
		models = append(models, map[string]any{"id": model, "display_name": displayNameForModel(model)})
	}
	for _, item := range credentialCatalog() {
		if item.provider != channel || item.accountType != "oauth" {
			continue
		}
		for _, model := range item.models {
			add(model)
		}
	}
	if len(models) == 0 {
		return models
	}
	if rules, ok := oauthExcludedModels()[channel].([]string); ok {
		for _, rule := range rules {
			add(rule)
		}
	}
	return models
}

// displayNameForModel is the presentation name the credential page shows beside
// each model id.
func displayNameForModel(model string) string {
	switch model {
	case "gpt-6-luna":
		return "GPT-6 Luna"
	case "gpt-6.1-sol":
		return "GPT-6.1 Sol"
	case "gpt-6.1-terra", "gpt-6.1-terra-high":
		return "GPT-6.1 Terra"
	case "gpt-6-astra":
		return "GPT-6 Astra"
	case "claude-fable-5.2":
		return "Claude Fable 5.2"
	case "claude-fable-5.1":
		return "Claude Fable 5.1"
	case "claude-opus-5.5":
		return "Claude Opus 5.5"
	case "claude-sonnet-5.5":
		return "Claude Sonnet 5.5"
	case "claude-haiku-5.5":
		return "Claude Haiku 5.5"
	case "gemini-4-carbon":
		return "Gemini 4 Carbon"
	case "gemini-4-hydrogen":
		return "Gemini 4 Hydrogen"
	case "gemini-4-argon":
		return "Gemini 4 Argon"
	case "gemini-3.8-flash":
		return "Gemini 3.8 Flash"
	case "gemini-3.8-flash-high":
		return "Gemini 3.8 Flash"
	case "kimi-k3.1-pro":
		return "Kimi K3.1 Pro"
	case "kimi-k3":
		return "Kimi K3"
	case "grok-4.7":
		return "Grok 4.7"
	case "glm-5.3-flash":
		return "GLM 5.3 Flash"
	case "glm-5.3":
		return "GLM 5.3"
	case "deepseek-v4.1-flash-1017":
		return "DeepSeek V4.1 Flash 1017"
	case "deepseek-v4.1-flash":
		return "DeepSeek V4.1 Flash"
	case "mimo-v2.6-flash":
		return "MiMo V2.6 Flash"
	case "mimo-v2.6-pro":
		return "MiMo V2.6 Pro"
	case "qwen3.8-omni-flash":
		return "Qwen3.8 Omni Flash"
	case "qwen3.8-max-0902":
		return "Qwen3.8 Max"
	case "minimax-m3.1-flash":
		return "MiniMax M3.1 Flash"
	case "minimax-m3":
		return "MiniMax M3"
	default:
		return model
	}
}
