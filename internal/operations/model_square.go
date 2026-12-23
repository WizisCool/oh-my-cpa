package operations

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"unicode"

	"github.com/oh-my-cpa/oh-my-cpa/internal/capability"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/gateway"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/pricing"
)

type ModelSquareRoute struct {
	ProviderID    string `json:"provider_id"`
	UpstreamModel string `json:"upstream_model"`
	CallPoint     string `json:"call_point"`
}
type ModelSquareProvider struct {
	ID           string `json:"id"`
	Family       string `json:"family"`
	Name         string `json:"name"`
	EndpointHost string `json:"endpoint_host,omitempty"`
	IsOAuth      bool   `json:"is_oauth"`
	IconID       string `json:"icon_id,omitempty"`
	// AuthIndex and Prefix tell an API key from the one that takes its place in the configuration.
	AuthIndex string `json:"-"`
	Prefix    string `json:"-"`
}

var ErrClientKeyRequired = errors.New("client_key_required")

type ModelReasoning struct {
	Mandatory        bool     `json:"mandatory"`
	DefaultEnabled   bool     `json:"default_enabled"`
	SupportedEfforts []string `json:"supported_efforts"`
	DefaultEffort    string   `json:"default_effort,omitempty"`
}

type ModelReference struct {
	ID                  string          `json:"id"`
	Name                string          `json:"name"`
	Description         string          `json:"description,omitempty"`
	Author              string          `json:"author,omitempty"`
	ContextLength       int64           `json:"context_length,omitempty"`
	MaxCompletionTokens int64           `json:"max_completion_tokens,omitempty"`
	InputModalities     []string        `json:"input_modalities"`
	OutputModalities    []string        `json:"output_modalities"`
	SupportedParameters []string        `json:"supported_parameters"`
	Reasoning           *ModelReasoning `json:"reasoning,omitempty"`
	KnowledgeCutoff     string          `json:"knowledge_cutoff,omitempty"`
	HuggingFaceID       string          `json:"hugging_face_id,omitempty"`
}

func nonNilStrings(values []string) []string {
	if len(values) == 0 {
		return []string{}
	}
	copied := make([]string, len(values))
	copy(copied, values)
	return copied
}

func projectModelReference(upstream pricing.UpstreamModel) ModelReference {
	var reasoning *ModelReasoning
	if upstream.Reasoning != nil {
		reasoning = &ModelReasoning{
			Mandatory:        upstream.Reasoning.Mandatory,
			DefaultEnabled:   upstream.Reasoning.DefaultEnabled,
			SupportedEfforts: nonNilStrings(upstream.Reasoning.SupportedEfforts),
			DefaultEffort:    upstream.Reasoning.DefaultEffort,
		}
	}
	return ModelReference{
		ID:                  upstream.ID,
		Name:                upstream.Name,
		Description:         upstream.Description,
		Author:              upstream.Author,
		ContextLength:       upstream.ContextLength,
		MaxCompletionTokens: upstream.MaxCompletionTokens,
		InputModalities:     nonNilStrings(upstream.InputModalities),
		OutputModalities:    nonNilStrings(upstream.OutputModalities),
		SupportedParameters: nonNilStrings(upstream.SupportedParameters),
		Reasoning:           reasoning,
		KnowledgeCutoff:     upstream.KnowledgeCutoff,
		HuggingFaceID:       pricing.SanitizeHuggingFaceID(upstream.HuggingFaceID),
	}
}

type ModelSquareQuery struct{}
type ModelSquareDirectory struct {
	ModelInfo map[string]ModelReference `json:"model_info"`
	Models    []gateway.Model           `json:"models"`

	Providers []ModelSquareProvider `json:"providers"`
	Routes    []ModelSquareRoute    `json:"routes"`
	Partial   []string              `json:"partial"`
}

// ProjectModelSquare does not use the pricing alias map: an alias with several targets
// must retain every route here, rather than becoming the pricing ambiguity sentinel.
func ProjectModelSquare(snapshot management.ConfiguredModelSnapshot, aliases map[string][]management.OAuthModelAlias, hasAliases bool) ModelSquareDirectory {
	directory := ModelSquareDirectory{Providers: []ModelSquareProvider{}, Routes: []ModelSquareRoute{}, Partial: []string{}}
	if !hasAliases {
		directory.Partial = append(directory.Partial, "oauth_aliases")
	}
	seen := map[ModelSquareRoute]bool{}
	addRoute := func(route ModelSquareRoute) {
		if route.CallPoint != "" && !seen[route] {
			directory.Routes = append(directory.Routes, route)
			seen[route] = true
		}
	}
	for _, provider := range snapshot.Providers {
		directory.Providers = append(directory.Providers, ModelSquareProvider{ID: provider.ID, Family: provider.Family, Name: provider.Name, EndpointHost: provider.EndpointHost, IsOAuth: provider.IsOAuth, AuthIndex: provider.AuthIndex, Prefix: provider.Prefix})
		if !provider.IsOAuth {
			for _, route := range provider.Routes {
				if IsModelExcluded(route.UpstreamModel, provider.ExcludedModels) {
					continue
				}
				addRoute(ModelSquareRoute{provider.ID, route.UpstreamModel, route.CallPoint})
			}
			continue
		}
		if hasAliases && len(provider.Routes) > 0 {
			for _, route := range provider.Routes {
				addRoute(ModelSquareRoute{provider.ID, route.UpstreamModel, route.CallPoint})
			}
			continue
		}
		for _, model := range provider.Models {
			// CPA's OAuth directory is already alias/exclusion-aware. Only invert a mapping
			// that actually appears there; fabricating a native call point would bypass fork semantics.
			targets := []string{}
			if hasAliases {
				for _, alias := range aliases[provider.Family] {
					if strings.EqualFold(alias.Alias, model) {
						targets = append(targets, alias.Name)
					}
				}
				if len(targets) == 0 {
					targets = append(targets, model)
				}
			} else {
				targets = append(targets, "")
			}
			for _, target := range targets {
				addRoute(ModelSquareRoute{provider.ID, target, model})
			}
		}
	}
	sort.Slice(directory.Routes, func(left, right int) bool {
		first, second := directory.Routes[left], directory.Routes[right]
		if first.CallPoint != second.CallPoint {
			return first.CallPoint < second.CallPoint
		}
		if first.UpstreamModel != second.UpstreamModel {
			return first.UpstreamModel < second.UpstreamModel
		}
		return first.ProviderID < second.ProviderID
	})
	return directory
}

// ListModelSquare combines live availability with cached provider provenance.
func (s *Service) ListModelSquare(ctx context.Context, input ModelSquareQuery) (ModelSquareDirectory, error) {
	client, err := s.Client(ctx)
	if err != nil {
		return ModelSquareDirectory{}, err
	}
	var keys []string
	if s.ClientAPIKeys != nil {
		keys, err = s.ClientAPIKeys(ctx, client)
	} else {
		keys, err = client.ClientAPIKeys(ctx)
	}
	if err != nil {
		return ModelSquareDirectory{}, err
	}
	selectedKey := ""
	for _, key := range keys {
		if key = strings.TrimSpace(key); key != "" {
			selectedKey = key
			break
		}
	}
	if selectedKey == "" {
		return ModelSquareDirectory{}, ErrClientKeyRequired
	}
	var advertised []gateway.Model
	if s.ListGatewayModels != nil {
		advertised, err = s.ListGatewayModels(ctx, client, selectedKey)
	} else {
		inference, clientErr := gateway.NewClient(client.BaseURL(), selectedKey, s.TLSSkipVerify)
		if clientErr != nil {
			return ModelSquareDirectory{}, clientErr
		}
		advertised, err = inference.ListModels(ctx)
	}
	if err != nil {
		return ModelSquareDirectory{}, err
	}
	// Live availability remains authoritative; provenance never sweeps the gateway
	// on the page request, including while the first background sweep runs.
	directory := ModelSquareDirectory{Providers: []ModelSquareProvider{}, Routes: []ModelSquareRoute{}, Partial: []string{"routes"}}
	if s.ModelSquareProvenance != nil {
		directory = s.ModelSquareProvenance(client.BaseURL())
	}
	directory = RetainAdvertisedModels(directory, advertised)
	identities := []string{}
	for _, route := range directory.Routes {
		identity := route.UpstreamModel
		if identity == "" {
			identity = route.CallPoint
		}
		identities = append(identities, identity)
	}
	directory.ModelInfo = map[string]ModelReference{}
	if s.Pricing != nil {
		for identity, upstream := range s.Pricing.MatchMetadata(ctx, identities) {
			directory.ModelInfo[identity] = projectModelReference(upstream)
		}
	}
	if s.Repo != nil {
		names := map[string]string{}
		icons := map[string]string{}
		if raw, _, readErr := s.Repo.GetPreference(ctx, "provider_names"); readErr == nil {
			_ = json.Unmarshal([]byte(raw), &names)
		}
		if raw, _, readErr := s.Repo.GetPreference(ctx, "provider_icons"); readErr == nil {
			_ = json.Unmarshal([]byte(raw), &icons)
		}
		for index := range directory.Providers {
			provider := &directory.Providers[index]
			if name := names[provider.ID]; name != "" {
				provider.Name = name
			}
			if provider.Name == "" {
				provider.Name = provider.Family
			}
			provider.IconID = icons[provider.ID]
		}
	}
	return directory, nil
}

// LoadModelSquareProvenance builds a non-secret cache entry from every credential.
// Missing definition capabilities produce partial provenance; operational failures
// refuse the sweep so the caller can retain the last successful entry.
func LoadModelSquareProvenance(ctx context.Context, client *management.Client) (ModelSquareDirectory, error) {
	return LoadModelSquareProvenanceWithDefs(ctx, client, nil)
}

// LoadModelSquareProvenanceWithDefs behaves like LoadModelSquareProvenance while
// allowing callers to supply a shared static-model-definition cache.
func LoadModelSquareProvenanceWithDefs(
	ctx context.Context,
	client *management.Client,
	staticDefs func(context.Context, *management.Client, string) ([]management.AuthModel, error),
) (ModelSquareDirectory, error) {
	if staticDefs == nil {
		staticDefs = func(callCtx context.Context, c *management.Client, family string) ([]management.AuthModel, error) {
			return c.StaticModelDefinitions(callCtx, family)
		}
	}
	snapshot, err := client.ListAllConfiguredModelProvenance(ctx)
	if err != nil {
		return ModelSquareDirectory{}, err
	}
	// A native API-key entry may rely on CPA's built-in catalog rather than listing
	// every model in configuration. Resolve only those configured families, never the
	// OpenRouter universe, and apply that entry's exclusions before publishing routes.
	hasMissingModels := false
	missingFamilies := make([]string, 0)
	seenMissing := make(map[string]struct{})
	for index := range snapshot.Providers {
		provider := &snapshot.Providers[index]
		if provider.IsOAuth || len(provider.Routes) > 0 {
			continue
		}
		if provider.Family == "openai-compatibility" {
			hasMissingModels = true
			continue
		}
		if _, ok := seenMissing[provider.Family]; !ok {
			seenMissing[provider.Family] = struct{}{}
			missingFamilies = append(missingFamilies, provider.Family)
		}
	}
	definitions := make(map[string][]management.AuthModel, len(missingFamilies))
	if len(missingFamilies) > 0 {
		type defResult struct {
			models []management.AuthModel
			err    error
		}
		results := make([]defResult, len(missingFamilies))
		var wg sync.WaitGroup
		for idx, family := range missingFamilies {
			wg.Add(1)
			go func(pos int, fam string) {
				defer wg.Done()
				models, defErr := staticDefs(ctx, client, fam)
				results[pos] = defResult{models: models, err: defErr}
			}(idx, family)
		}
		wg.Wait()
		for idx, family := range missingFamilies {
			res := results[idx]
			if res.err != nil {
				if ctx.Err() != nil {
					return ModelSquareDirectory{}, ctx.Err()
				}
				if !management.IsMissingCapability(res.err) {
					return ModelSquareDirectory{}, res.err
				}
				// Older gateways can omit a definition channel. Keep other providers
				// and remember this missing family so the sweep stays partially useful.
				definitions[family] = nil
				continue
			}
			definitions[family] = res.models
		}
	}
	for index := range snapshot.Providers {
		provider := &snapshot.Providers[index]
		if provider.IsOAuth || len(provider.Routes) > 0 || provider.Family == "openai-compatibility" {
			continue
		}
		models := definitions[provider.Family]
		if models == nil {
			hasMissingModels = true
			continue
		}
		for _, model := range models {
			if IsModelExcluded(model.ID, provider.ExcludedModels) {
				continue
			}
			callPoint := model.ID
			if prefix := strings.Trim(strings.TrimSpace(provider.Prefix), "/"); prefix != "" {
				callPoint = prefix + "/" + callPoint
			}
			provider.Routes = append(provider.Routes, management.ConfiguredModelRoute{UpstreamModel: model.ID, CallPoint: callPoint})
		}
	}
	// Reuse aliases captured by the sweep, including a valid empty alias map.
	aliases, hasAliases := snapshot.OAuthAliases, snapshot.HasOAuthAliases
	if !hasAliases {
		var aliasErr error
		aliases, aliasErr = client.OAuthModelAliases(ctx)
		if aliasErr != nil {
			return ModelSquareDirectory{}, aliasErr
		}
		hasAliases = true
	}
	directory := ProjectModelSquare(snapshot, aliases, hasAliases)
	if hasMissingModels {
		directory.Partial = append(directory.Partial, "provider_models")
	}
	return directory, nil
}

// RetainAdvertisedModels makes /v1/models authoritative. Static configuration only
// enriches identities that the gateway actually published for this client key.
func RetainAdvertisedModels(directory ModelSquareDirectory, advertised []gateway.Model) ModelSquareDirectory {
	directory.Models = advertised
	directory.Routes = append([]ModelSquareRoute{}, directory.Routes...)
	allowed := map[string]bool{}
	for _, model := range advertised {
		allowed[model.ID] = true
	}
	filtered := []ModelSquareRoute{}
	represented := map[string]bool{}
	for _, route := range directory.Routes {
		if allowed[route.CallPoint] {
			filtered = append(filtered, route)
			represented[route.CallPoint] = true
		}
	}
	for _, model := range advertised {
		if !represented[model.ID] {
			filtered = append(filtered, ModelSquareRoute{CallPoint: model.ID})
		}
	}
	directory.Routes = filtered
	usedProviders := map[string]bool{}
	for _, route := range filtered {
		usedProviders[route.ProviderID] = true
	}
	providers := []ModelSquareProvider{}
	for _, provider := range directory.Providers {
		if usedProviders[provider.ID] {
			providers = append(providers, provider)
		}
	}
	directory.Providers = providers
	return directory
}

// IsModelExcluded matches a model against CPA's excluded-models globs, where *
// stands for any run of non-newline characters and case is ignored.
func IsModelExcluded(model string, patterns []string) bool {
	for _, pattern := range patterns {
		if matchWildcardFold(strings.TrimSpace(pattern), model) {
			return true
		}
	}
	return false
}

func matchWildcardFold(pattern, value string) bool {
	if isASCIIString(pattern) && isASCIIString(value) {
		return matchWildcardFoldASCII(pattern, value)
	}
	return matchWildcardFoldRunes([]rune(pattern), []rune(value))
}

func isASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func asciiEqualFold(a, b byte) bool {
	if a == b {
		return true
	}
	if a >= 'A' && a <= 'Z' {
		a += 'a' - 'A'
	}
	if b >= 'A' && b <= 'Z' {
		b += 'a' - 'A'
	}
	return a == b
}

func matchWildcardFoldASCII(p, s string) bool {
	pi, si := 0, 0
	starIdx, matchIdx := -1, 0
	for si < len(s) {
		switch {
		case pi < len(p) && p[pi] == '*':
			starIdx = pi
			matchIdx = si
			pi++
		case pi < len(p) && asciiEqualFold(p[pi], s[si]):
			pi++
			si++
		case starIdx != -1 && s[matchIdx] != '\n':
			matchIdx++
			si = matchIdx
			pi = starIdx + 1
		default:
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}

func equalFoldRune(a, b rune) bool {
	if a == b {
		return true
	}
	if a < 0x80 && b < 0x80 {
		return asciiEqualFold(byte(a), byte(b))
	}
	for r := unicode.SimpleFold(a); r != a; r = unicode.SimpleFold(r) {
		if r == b {
			return true
		}
	}
	return false
}

func matchWildcardFoldRunes(p, s []rune) bool {
	pi, si := 0, 0
	starIdx, matchIdx := -1, 0
	for si < len(s) {
		switch {
		case pi < len(p) && p[pi] == '*':
			starIdx = pi
			matchIdx = si
			pi++
		case pi < len(p) && equalFoldRune(p[pi], s[si]):
			pi++
			si++
		case starIdx != -1 && s[matchIdx] != '\n':
			matchIdx++
			si = matchIdx
			pi = starIdx + 1
		default:
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}

func (s *Service) registerModelSquare(registry *capability.Registry) error {
	return read(registry, "models_list", "List models advertised by CPA /v1/models for an existing client key, with configured route provenance when known. Defaults to the first configured client key. Empty upstream_model or provider_id means unresolved provenance. Enriches model_info from the local OpenRouter cache when available; it never establishes availability. No inference or credential disclosure.", func(ctx context.Context, input ModelSquareQuery) (ModelSquareDirectory, error) {
		directory, err := s.ListModelSquare(ctx, input)
		if len(directory.Routes) > 2000 {
			return ModelSquareDirectory{}, errors.New("tool_result_too_large")
		}
		return directory, err
	})
}
