package pricing

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/oh-my-cpa/oh-my-cpa/internal/remotedata"
)

const endpointMaxBytes = 4 << 20

// OpenRouterEndpoint captures one provider deployment returned by OpenRouter's
// /api/v1/models/{author}/{slug}/endpoints endpoint.
type OpenRouterEndpoint struct {
	Name          string                     `json:"name"`
	ModelID       string                     `json:"model_id"`
	ProviderName  string                     `json:"provider_name"`
	Tag           string                     `json:"tag"`
	ServiceTier   string                     `json:"service_tier"`
	Quantization  string                     `json:"quantization"`
	ContextLength int64                      `json:"context_length"`
	Status        int                        `json:"status"`
	UptimeLast1D  *float64                   `json:"uptime_last_1d"`
	Pricing       map[string]json.RawMessage `json:"pricing"`
}

type openRouterEndpointsEnvelope struct {
	Data struct {
		ID           string `json:"id"`
		Architecture struct {
			OutputModalities []string `json:"output_modalities"`
		} `json:"architecture"`
		Endpoints []OpenRouterEndpoint `json:"endpoints"`
	} `json:"data"`
}

// FetchModelEndpoints downloads provider-level endpoint pricing for model and
// returns an updated UpstreamModel when the maker's own endpoint yields a rate.
// Models without a published official endpoint return (model, false, nil), so
// the model-level rate OpenRouter publishes stays in effect.
func (c *OpenRouterClient) FetchModelEndpoints(ctx context.Context, model UpstreamModel) (UpstreamModel, bool, error) {
	if c == nil || c.client == nil {
		return model, false, fmt.Errorf("pricing client is not initialized")
	}
	id := strings.TrimSpace(model.ID)
	if id == "" || model.IsAlias() || strings.Contains(id, ":") {
		return model, false, nil
	}
	author, slug, hasSlash := strings.Cut(id, "/")
	if !hasSlash || author == "" || slug == "" || author == "." || author == ".." || slug == "." || slug == ".." || strings.Contains(slug, "/") {
		return model, false, nil
	}
	parsed, err := url.Parse(c.baseURL)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return model, false, fmt.Errorf("pricing source URL must be http(s)")
	}
	basePath := strings.TrimRight(parsed.Path, "/")
	// URL.Path is decoded text; URL.String escapes each segment once.
	parsed.Path = basePath + "/" + author + "/" + slug + "/endpoints"
	parsed.RawPath = ""
	parsed.RawQuery = ""

	body, err := remotedata.Fetch(ctx, c.client, parsed.String(), "oh-my-cpa-pricing/3", endpointMaxBytes)
	if err != nil {
		return model, false, fmt.Errorf("fetch OpenRouter endpoints for %s: %w", id, err)
	}
	endpointsID, endpoints, outputs, err := DecodeOpenRouterEndpoints(body)
	if err != nil {
		return model, false, err
	}
	if !endpointIdentityMatches(model, endpointsID) {
		return model, false, fmt.Errorf("openrouter endpoints for %s returned mismatched model %q", id, endpointsID)
	}
	if len(model.OutputModalities) == 0 && len(outputs) > 0 {
		model.OutputModalities = outputs
	}
	ep, rates, ok := SelectPreferredEndpoint(model, endpoints)
	if !ok {
		return model, false, nil
	}
	model.PromptPricePer1M = rates.prompt
	model.CompletionPer1M = rates.completion
	model.CacheReadPer1M = rates.cacheRead
	model.CacheWritePer1M = rates.cacheWrite
	model.Tiers = rates.tiers
	model.EndpointProvider = strings.TrimSpace(ep.ProviderName)
	model.EndpointTag = strings.TrimSpace(ep.Tag)
	return model, true, nil
}

func endpointIdentityMatches(model UpstreamModel, responseID string) bool {
	responseID = strings.TrimSpace(responseID)
	if responseID == "" {
		return false
	}
	if strings.EqualFold(responseID, strings.TrimSpace(model.ID)) {
		return true
	}
	if model.CanonicalSlug != "" && strings.EqualFold(responseID, strings.TrimSpace(model.CanonicalSlug)) {
		return true
	}
	return false
}

// DecodeOpenRouterEndpoints parses OpenRouter's per-model endpoints payload.
func DecodeOpenRouterEndpoints(body []byte) (string, []OpenRouterEndpoint, []string, error) {
	var envelope openRouterEndpointsEnvelope
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.UseNumber()
	if err := decoder.Decode(&envelope); err != nil {
		return "", nil, nil, fmt.Errorf("decode OpenRouter endpoints: %w", err)
	}
	return strings.TrimSpace(envelope.Data.ID), envelope.Data.Endpoints, normalizeStringList(envelope.Data.Architecture.OutputModalities), nil
}

type scoredEndpoint struct {
	ep           OpenRouterEndpoint
	rates        decodedRates
	discount     float64
	quantRank    int
	hasCacheInfo int
}

// SelectPreferredEndpoint picks the model maker's own rate from a model's
// OpenRouter provider endpoints:
//
//  1. Active, standard-tier endpoints (excluding flex/priority/spot/batch flavors;
//     when a model publishes only non-standard tiers everywhere, all valid
//     endpoints remain eligible so provenance is still recorded).
//  2. First-party provider for the model's author (e.g. OpenAI, Anthropic,
//     Google AI Studio/Google, DeepSeek, Z.AI, Alibaba, Moonshot AI).
//  3. Authorized first-tier cloud hosts for closed-model authors when the maker
//     does not expose a direct endpoint (e.g. Amazon Bedrock for Claude).
//
// Only those hosts speak for the model's price. A reseller's rate is a retail
// price for one route, not the model's price, and its presence — or a rate it
// happens to share with other resellers — never makes it one. A model with no
// official host returns ok=false and keeps the rate OpenRouter publishes for the
// model itself.
func SelectPreferredEndpoint(model UpstreamModel, endpoints []OpenRouterEndpoint) (OpenRouterEndpoint, decodedRates, bool) {
	candidates := make([]scoredEndpoint, 0, len(endpoints))
	for _, ep := range endpoints {
		if len(strings.TrimSpace(ep.ProviderName)) > 128 || len(strings.TrimSpace(ep.Tag)) > 128 {
			continue
		}
		if epID := strings.TrimSpace(ep.ModelID); epID != "" && !endpointIdentityMatches(model, epID) {
			continue
		}
		// Generic completion prices are text rates. They must not replace a
		// pure-image model's catalog image-output rate when one is absent.
		if len(model.OutputModalities) == 1 && model.OutputModalities[0] == "image" {
			if _, ok := perMillion(ep.Pricing["image_output"]); !ok {
				continue
			}
		}
		rates, ok := decodePricingFields(ep.Pricing, model.OutputModalities)
		if !ok {
			continue
		}
		cacheScore := 0
		if rates.hasCacheRead {
			cacheScore++
		}
		if rates.hasCacheWrite {
			cacheScore++
		}
		candidates = append(candidates, scoredEndpoint{
			ep:           ep,
			rates:        rates,
			discount:     endpointDiscount(ep.Pricing["discount"]),
			quantRank:    quantizationRank(ep.Quantization),
			hasCacheInfo: cacheScore,
		})
	}
	if len(candidates) == 0 {
		return OpenRouterEndpoint{}, decodedRates{}, false
	}

	candidates = preferFilter(candidates, func(item scoredEndpoint) bool { return item.ep.Status >= 0 })
	// Prefer standard endpoints when available; models that expose only flex/priority
	// endpoints everywhere intentionally fall through so provenance remains visible.
	candidates = preferFilter(candidates, func(item scoredEndpoint) bool { return isStandardEndpointTier(item.ep) })

	official := officialProvidersFor(model)
	hosts := make([]scoredEndpoint, 0, len(candidates))
	for _, item := range candidates {
		if isOfficialHost(model, official, item.ep) {
			hosts = append(hosts, item)
		}
	}
	if len(hosts) == 0 {
		return OpenRouterEndpoint{}, decodedRates{}, false
	}
	sortEndpointPreferences(hosts, official)
	return hosts[0].ep, hosts[0].rates, true
}

// officialProvidersFor ranks the provider names that may speak for a model's
// price: the maker's own hosting, then an authorized cloud for a closed-model
// author. An author with no known maker is identified by its namespace instead.
func officialProvidersFor(model UpstreamModel) []string {
	providers := firstPartyProvidersForAuthor(model.Author)
	for _, cloud := range authorizedCloudProvidersForAuthor(model.Author) {
		if providerIndex(cloud, providers) < 0 {
			providers = append(providers, cloud)
		}
	}
	return providers
}

func isOfficialHost(model UpstreamModel, official []string, ep OpenRouterEndpoint) bool {
	if len(official) > 0 {
		return providerIndex(ep.ProviderName, official) >= 0
	}
	authorKey := normalizeProviderKey(model.Author)
	return authorKey != "" && normalizeProviderKey(ep.ProviderName) == authorKey
}

func preferFilter(candidates []scoredEndpoint, keep func(scoredEndpoint) bool) []scoredEndpoint {
	filtered := make([]scoredEndpoint, 0, len(candidates))
	for _, item := range candidates {
		if keep(item) {
			filtered = append(filtered, item)
		}
	}
	if len(filtered) > 0 {
		return filtered
	}
	return candidates
}

func sortEndpointPreferences(candidates []scoredEndpoint, preferredProviders []string) {
	sort.SliceStable(candidates, func(i, j int) bool {
		left, right := candidates[i], candidates[j]
		if len(preferredProviders) > 0 {
			li := providerIndex(left.ep.ProviderName, preferredProviders)
			ri := providerIndex(right.ep.ProviderName, preferredProviders)
			if li != ri {
				return li < ri
			}
		}
		if (left.discount == 0) != (right.discount == 0) {
			return left.discount == 0
		}
		if left.quantRank != right.quantRank {
			return left.quantRank < right.quantRank
		}
		if left.ep.ContextLength != right.ep.ContextLength {
			return left.ep.ContextLength > right.ep.ContextLength
		}
		if left.hasCacheInfo != right.hasCacheInfo {
			return left.hasCacheInfo > right.hasCacheInfo
		}
		return endpointTieBreakLess(left, right)
	})
}

func endpointTieBreakLess(left, right scoredEndpoint) bool {
	leftTag := strings.TrimSpace(left.ep.Tag)
	rightTag := strings.TrimSpace(right.ep.Tag)
	leftDepth := strings.Count(leftTag, "/")
	rightDepth := strings.Count(rightTag, "/")
	if leftDepth != rightDepth {
		return leftDepth < rightDepth
	}
	leftUp := uptimeValue(left.ep.UptimeLast1D)
	rightUp := uptimeValue(right.ep.UptimeLast1D)
	if leftUp != rightUp {
		return leftUp > rightUp
	}
	if len(leftTag) != len(rightTag) {
		return len(leftTag) < len(rightTag)
	}
	return leftTag < rightTag
}

func uptimeValue(value *float64) float64 {
	if value == nil {
		return -1
	}
	return *value
}

func isStandardEndpointTier(ep OpenRouterEndpoint) bool {
	if strings.TrimSpace(ep.ServiceTier) != "" {
		return false
	}
	for _, segment := range strings.Split(strings.ToLower(strings.TrimSpace(ep.Tag)), "/") {
		switch segment {
		case "flex", "fast", "priority", "spot", "batch":
			return false
		}
	}
	return true
}

func quantizationRank(raw string) int {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "unknown", "fp32", "bf16", "fp16":
		return 0
	case "fp4", "mxfp4", "int4":
		return 2
	default:
		return 1
	}
}

func endpointDiscount(raw json.RawMessage) float64 {
	text := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	if text == "" || text == "null" {
		return 0
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil || value <= 0 {
		return 0
	}
	return value
}

func providerIndex(provider string, allowed []string) int {
	trimmed := strings.TrimSpace(provider)
	for i, candidate := range allowed {
		if strings.EqualFold(trimmed, candidate) {
			return i
		}
	}
	return -1
}

func normalizeProviderKey(value string) string {
	var builder strings.Builder
	for _, r := range value {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			builder.WriteRune(unicode.ToLower(r))
		}
	}
	return builder.String()
}

// firstPartyProvidersForAuthor maps an OpenRouter model author namespace to the
// OpenRouter hosting provider_name(s) operated by that model maker.
func firstPartyProvidersForAuthor(author string) []string {
	switch strings.ToLower(strings.TrimPrefix(strings.TrimSpace(author), "~")) {
	case "openai":
		return []string{"OpenAI"}
	case "anthropic":
		return []string{"Anthropic"}
	case "google":
		return []string{"Google AI Studio", "Google"}
	case "x-ai":
		return []string{"xAI"}
	case "deepseek":
		return []string{"DeepSeek"}
	case "z-ai", "thudm":
		return []string{"Z.AI"}
	case "qwen":
		return []string{"Alibaba"}
	case "moonshotai":
		return []string{"Moonshot AI"}
	case "minimax":
		return []string{"Minimax"}
	case "xiaomi":
		return []string{"Xiaomi"}
	case "mistralai":
		return []string{"Mistral"}
	case "meta-llama", "meta":
		return []string{"Meta"}
	case "cohere":
		return []string{"Cohere"}
	case "bytedance-seed", "bytedance":
		return []string{"Seed"}
	case "stepfun":
		return []string{"StepFun"}
	case "baidu":
		return []string{"Baidu"}
	case "tencent":
		return []string{"Tencent"}
	case "nvidia":
		return []string{"Nvidia"}
	case "ai21":
		return []string{"AI21"}
	case "perplexity":
		return []string{"Perplexity"}
	case "reka":
		return []string{"Reka"}
	case "liquid":
		return []string{"Liquid"}
	case "arcee-ai":
		return []string{"Arcee AI"}
	case "amazon":
		return []string{"Amazon Nova"}
	case "microsoft":
		return []string{"Azure"}
	case "upstage":
		return []string{"Upstage"}
	case "inception":
		return []string{"Inception"}
	case "inflection":
		return []string{"Inflection"}
	case "aion-labs":
		return []string{"AionLabs"}
	case "black-forest-labs":
		return []string{"Black Forest Labs"}
	case "antdigital":
		return []string{"Ant Digital"}
	case "nex-agi":
		return []string{"Nex AGI"}
	default:
		return nil
	}
}

func authorizedCloudProvidersForAuthor(author string) []string {
	switch strings.ToLower(strings.TrimPrefix(strings.TrimSpace(author), "~")) {
	case "anthropic":
		return []string{"Claude Platform on AWS", "Amazon Bedrock", "Google", "Azure"}
	case "openai":
		return []string{"Azure"}
	case "google":
		return []string{"Google", "Google AI Studio"}
	case "amazon":
		return []string{"Amazon Bedrock"}
	default:
		return nil
	}
}
