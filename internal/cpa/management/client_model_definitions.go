package management

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// StaticModelDefinitions is fixed to CPA's own catalog channels. It never turns
// a channel or a model label supplied by a reader into an arbitrary upstream URL.
func (c *Client) StaticModelDefinitions(ctx context.Context, channel string) ([]AuthModel, error) {
	switch channel {
	case "codex", "claude", "gemini", "xai", "meta", "vertex", "interactions":
	default:
		return nil, errors.New("unsupported model definition channel")
	}
	fetch := func(callCtx context.Context) (modelDefsFetchResult, error) {
		var response struct {
			Models []AuthModel `json:"models"`
		}
		if err := c.DoJSON(callCtx, http.MethodGet, "/routing/model-definitions/"+channel, &response); err != nil {
			return modelDefsFetchResult{}, err
		}
		if response.Models == nil {
			response.Models = []AuthModel{}
		}
		return modelDefsFetchResult{models: response.Models, available: true}, nil
	}
	gw := c.credentialCache().gateway(c.cacheScope(), true)
	if gw == nil {
		res, err := fetch(ctx)
		return res.models, err
	}
	gen := c.credentialCache().modelsGeneration(c.cacheScope())
	res, err := gw.modelDefsFlight.Do(ctx, fmt.Sprintf("static:%d:%s", gen, channel), fetch)
	if err != nil {
		return nil, err
	}
	return cloneAuthModels(res.models), nil
}

// OAuthChannelModelDefinitions reads the catalog CPA serves an OAuth channel
// from, for editors that pick model IDs. CPA answers its built-in channels from
// a static catalog and any other channel from the plugin host or the provider
// registry, so every channel is asked. Callers pass a provider key already
// restricted to lowercase letters, digits and hyphens; it is still escaped as a
// single path segment so it can never name another management path. A gateway
// that does not know the channel, or predates plugin catalogs, reads as "no
// catalog" rather than as a failure, because rules for such a provider are
// still typed by hand.
func (c *Client) OAuthChannelModelDefinitions(ctx context.Context, channel string) ([]AuthModel, bool, error) {
	if channel == "" {
		return []AuthModel{}, false, nil
	}
	fetch := func(callCtx context.Context) (modelDefsFetchResult, error) {
		var response struct {
			Models []AuthModel `json:"models"`
		}
		if err := c.DoJSON(callCtx, http.MethodGet, "/routing/model-definitions/"+url.PathEscape(channel), &response); err != nil {
			var httpErr *HTTPError
			if errors.As(err, &httpErr) && (httpErr.StatusCode == http.StatusBadRequest || httpErr.StatusCode == http.StatusNotFound) {
				return modelDefsFetchResult{models: []AuthModel{}, available: false}, nil
			}
			return modelDefsFetchResult{}, err
		}
		if response.Models == nil {
			response.Models = []AuthModel{}
		}
		// CPA's static Copilot preset catalog stores unprefixed native IDs while
		// Copilot credentials publish and match rules under the `copilot/` namespace
		// before aliases and auth prefixes. Normalize idempotently so rule pickers
		// and warmup read the exact IDs CPA evaluates.
		if strings.EqualFold(strings.TrimSpace(channel), "copilot") {
			for index := range response.Models {
				id := strings.TrimSpace(response.Models[index].ID)
				if id != "" && !strings.HasPrefix(strings.ToLower(id), "copilot/") {
					response.Models[index].ID = "copilot/" + id
				}
			}
		}
		return modelDefsFetchResult{models: response.Models, available: true}, nil
	}
	gw := c.credentialCache().gateway(c.cacheScope(), true)
	if gw == nil {
		res, err := fetch(ctx)
		return res.models, res.available, err
	}
	gen := c.credentialCache().modelsGeneration(c.cacheScope())
	res, err := gw.modelDefsFlight.Do(ctx, fmt.Sprintf("oauth:%d:%s", gen, channel), fetch)
	if err != nil {
		return nil, false, err
	}
	return cloneAuthModels(res.models), res.available, nil
}

// ModelCatalogRefreshRequest specifies optional runtime plugin model refresh options
// accepted by CPA v8.1.42+ on POST /v8/management/routing/model-definitions/refresh.
// When zero-valued, no body is transmitted, preserving legacy catalog-only refresh.
type ModelCatalogRefreshRequest struct {
	IncludePlugins bool   `json:"include_plugins,omitempty"`
	PluginID       string `json:"plugin_id,omitempty"`
}

// ModelCatalogRefreshResult decodes only the native fields the facade needs.
// Sources and raw errors never belong in an ordinary response or audit record.
// Error retains only allowlisted CPA plugin-refresh error codes; arbitrary native
// catalog errors are discarded during decoding.
type ModelCatalogRefreshResult struct {
	OK       *bool                                 `json:"ok"`
	Error    string                                `json:"error,omitempty"`
	Catalogs map[string]ModelCatalogRefreshOutcome `json:"catalogs"`
	// Plugins is non-nil only when CPA v8.1.42+ included a plugins array in the response.
	// Gateways below v8.1.42 omit the field, leaving Plugins nil.
	Plugins *[]PluginModelRefreshResult `json:"plugins,omitempty"`
}

type ModelCatalogRefreshOutcome struct {
	Refreshed        bool     `json:"refreshed"`
	Skipped          bool     `json:"skipped"`
	Error            string   `json:"error"`
	ChangedProviders []string `json:"changed_providers"`
}

func allowlistedPluginRefreshErrorCode(code string) string {
	switch strings.TrimSpace(code) {
	case "plugin_model_refresh_failed", "plugin_model_refresh_unavailable", "plugin_fused", "plugin_not_found", "invalid_plugin_id":
		return strings.TrimSpace(code)
	default:
		return ""
	}
}

const MODEL_CATALOG_REFRESH_RESPONSE_LIMIT = 64 * 1024

// RefreshModelCatalogs delegates source and Home policy to CPA. It does not
// rewrite configuration or substitute catalog reads for an unsupported POST.
// Optional request options enable runtime plugin model refresh on CPA v8.1.42+;
// gateways below v8.1.42 ignore the body and omit the plugins field.
func (c *Client) RefreshModelCatalogs(ctx context.Context, opts ...ModelCatalogRefreshRequest) (ModelCatalogRefreshResult, ResponseMeta, error) {
	if err := c.requireManagementV8(ctx); err != nil {
		return ModelCatalogRefreshResult{}, ResponseMeta{}, err
	}
	var bodyReader io.Reader
	contentType := ""
	if len(opts) > 0 {
		payload := ModelCatalogRefreshRequest{
			IncludePlugins: opts[0].IncludePlugins,
			PluginID:       strings.TrimSpace(opts[0].PluginID),
		}
		if payload.IncludePlugins || payload.PluginID != "" {
			encoded, err := json.Marshal(payload)
			if err != nil {
				return ModelCatalogRefreshResult{}, ResponseMeta{}, fmt.Errorf("encode model catalog refresh request: %w", err)
			}
			bodyReader = bytes.NewReader(encoded)
			contentType = "application/json"
		}
	}
	request, err := c.newRequest(ctx, http.MethodPost, "/routing/model-definitions/refresh", bodyReader, contentType)
	if err != nil {
		return ModelCatalogRefreshResult{}, ResponseMeta{}, err
	}
	request.Header.Set("Accept", "application/json")
	response, meta, err := c.sendRaw(request)
	if err != nil {
		if writeMayHaveMutatedCPA(err) {
			c.invalidateCredentialModelsCache()
		}
		return ModelCatalogRefreshResult{}, meta, err
	}
	defer response.Body.Close()

	body, readErr := io.ReadAll(io.LimitReader(response.Body, MODEL_CATALOG_REFRESH_RESPONSE_LIMIT+1))
	isSuccess := meta.StatusCode >= http.StatusOK && meta.StatusCode < http.StatusMultipleChoices
	if isSuccess || meta.StatusCode == http.StatusBadGateway {
		// CPA may have updated upstream definitions even on partial/502 outcomes.
		// Drop cached per-credential model lists so the immediate provenance read
		// observes the newly refreshed catalog without re-downloading credential files.
		c.invalidateCredentialModelsCache()
		if readErr != nil || len(body) > MODEL_CATALOG_REFRESH_RESPONSE_LIMIT {
			return ModelCatalogRefreshResult{}, meta, errors.New("invalid model catalog refresh response")
		}
		var result ModelCatalogRefreshResult
		if err := json.Unmarshal(body, &result); err != nil {
			return ModelCatalogRefreshResult{}, meta, errors.New("invalid model catalog refresh response")
		}
		result.Error = allowlistedPluginRefreshErrorCode(result.Error)
		return result, meta, nil
	}

	if meta.StatusCode == http.StatusUnauthorized || meta.StatusCode == http.StatusForbidden {
		c.invalidateAllCredentialCache()
	}
	if readErr == nil && len(body) <= MODEL_CATALOG_REFRESH_RESPONSE_LIMIT {
		// CPA v8.1.42+ refreshes built-in catalogs before running plugin refreshes and
		// may return a non-502 status (such as 504 on a plugin timeout, or 401/403 from
		// an expired plugin credential) carrying completed catalogs and plugins in the
		// body. Preserve those partial outcomes whenever the JSON body reports catalogs;
		// genuine management authentication failures omit catalogs and stay errors.
		var partial ModelCatalogRefreshResult
		if json.Unmarshal(body, &partial) == nil && len(partial.Catalogs) > 0 {
			c.invalidateCredentialModelsCache()
			partial.Error = allowlistedPluginRefreshErrorCode(partial.Error)
			return partial, meta, nil
		}
	}

	rawBody := body
	if len(rawBody) > 16*1024 {
		rawBody = rawBody[:16*1024]
	}
	rawErr := &HTTPError{StatusCode: meta.StatusCode, Body: redactSecret(strings.TrimSpace(string(rawBody)), c.management)}
	if shouldForgetManagementV8(request, rawErr) {
		c.forgetManagementV8()
	}
	if writeMayHaveMutatedCPA(rawErr) {
		c.invalidateCredentialModelsCache()
	}
	// Other error bodies may contain source paths or credentials. Even the
	// shared facade error renderer must not inspect their native wording;
	// retain only allowlisted plugin error codes without upstream prose.
	sanitized := &HTTPError{StatusCode: meta.StatusCode}
	if readErr == nil && len(body) <= MODEL_CATALOG_REFRESH_RESPONSE_LIMIT {
		var errPayload struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &errPayload) == nil {
			if code := allowlistedPluginRefreshErrorCode(errPayload.Error); code != "" {
				sanitized.Body = fmt.Sprintf(`{"error":%q}`, code)
			}
		}
	}
	return ModelCatalogRefreshResult{}, meta, sanitized
}
