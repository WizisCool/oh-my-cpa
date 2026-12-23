package management

import (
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

// ModelCatalogRefreshResult decodes only the native fields the facade needs.
// Sources and raw errors never belong in an ordinary response or audit record.
type ModelCatalogRefreshResult struct {
	OK       *bool                                 `json:"ok"`
	Catalogs map[string]ModelCatalogRefreshOutcome `json:"catalogs"`
}

type ModelCatalogRefreshOutcome struct {
	Refreshed        bool     `json:"refreshed"`
	Skipped          bool     `json:"skipped"`
	Error            string   `json:"error"`
	ChangedProviders []string `json:"changed_providers"`
}

const MODEL_CATALOG_REFRESH_RESPONSE_LIMIT = 64 * 1024

// RefreshModelCatalogs delegates source and Home policy to CPA. It does not
// rewrite configuration or substitute catalog reads for an unsupported POST.
func (c *Client) RefreshModelCatalogs(ctx context.Context) (ModelCatalogRefreshResult, ResponseMeta, error) {
	if err := c.requireManagementV8(ctx); err != nil {
		return ModelCatalogRefreshResult{}, ResponseMeta{}, err
	}
	request, err := c.newRequest(ctx, http.MethodPost, "/routing/model-definitions/refresh", nil, "")
	if err != nil {
		return ModelCatalogRefreshResult{}, ResponseMeta{}, err
	}
	request.Header.Set("Accept", "application/json")
	response, meta, err := c.sendAccepting(request, http.StatusBadGateway)
	if err != nil {
		if writeMayHaveMutatedCPA(err) {
			c.invalidateCredentialModelsCache()
		}
		// Other error bodies may contain source paths or credentials. Even the
		// shared facade error renderer must not inspect their native wording.
		var httpErr *HTTPError
		if errors.As(err, &httpErr) {
			err = &HTTPError{StatusCode: httpErr.StatusCode}
		}
		return ModelCatalogRefreshResult{}, meta, err
	}
	// CPA may have updated upstream definitions even on partial/502 outcomes.
	// Drop cached per-credential model lists so the immediate provenance read
	// observes the newly refreshed catalog without re-downloading credential files.
	c.invalidateCredentialModelsCache()
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, MODEL_CATALOG_REFRESH_RESPONSE_LIMIT+1))
	if err != nil || len(body) > MODEL_CATALOG_REFRESH_RESPONSE_LIMIT {
		return ModelCatalogRefreshResult{}, meta, errors.New("invalid model catalog refresh response")
	}
	var result ModelCatalogRefreshResult
	if err := json.Unmarshal(body, &result); err != nil {
		return ModelCatalogRefreshResult{}, meta, errors.New("invalid model catalog refresh response")
	}
	return result, meta, nil
}
