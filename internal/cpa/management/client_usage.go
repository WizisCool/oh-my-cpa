package management

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// APIKeyUsage returns recent request buckets grouped by provider and opaque
// composite key. The overview aggregation only exposes provider-level totals;
// composite keys never leave the Go process.
type APIKeyUsageResponse map[string]map[string]APIKeyUsageEntry

type APIKeyUsageEntry struct {
	Success        int64           `json:"success"`
	Failed         int64           `json:"failed"`
	RecentRequests []RecentRequest `json:"recent_requests"`
}

type RecentRequest struct {
	Time    string `json:"time"`
	Success int64  `json:"success"`
	Failed  int64  `json:"failed"`
}

func cloneAPIKeyUsageResponse(src APIKeyUsageResponse) APIKeyUsageResponse {
	if src == nil {
		return APIKeyUsageResponse{}
	}
	out := make(APIKeyUsageResponse, len(src))
	for provider, entries := range src {
		pCopy := make(map[string]APIKeyUsageEntry, len(entries))
		for k, v := range entries {
			if len(v.RecentRequests) > 0 {
				recent := make([]RecentRequest, len(v.RecentRequests))
				copy(recent, v.RecentRequests)
				v.RecentRequests = recent
			}
			pCopy[k] = v
		}
		out[provider] = pCopy
	}
	return out
}

func (c *Client) APIKeyUsage(ctx context.Context) (APIKeyUsageResponse, ResponseMeta, error) {
	fetch := func(callCtx context.Context) (apiKeyUsageFetchResult, error) {
		var response APIKeyUsageResponse
		meta, err := c.DoJSONWithMeta(callCtx, http.MethodGet, "/observability/usage/api-keys", &response)
		if err != nil {
			return apiKeyUsageFetchResult{meta: meta}, err
		}
		if response == nil {
			response = APIKeyUsageResponse{}
		}
		return apiKeyUsageFetchResult{usage: response, meta: meta}, nil
	}
	gw := c.credentialCache().gateway(c.cacheScope(), true)
	if gw == nil {
		res, err := fetch(ctx)
		return res.usage, res.meta, err
	}
	res, err := gw.apiKeyUsageFlight.Do(ctx, "api-key-usage", fetch)
	if err != nil {
		return nil, cloneResponseMeta(res.meta), err
	}
	return cloneAPIKeyUsageResponse(res.usage), cloneResponseMeta(res.meta), nil
}

// UsageQueue pops up to count usage records from CPA's redis-backed usage
// queue. Records are single-request accounting events (tokens, latency, model)
// captured when CPA's `usage-statistics-enabled` is on. The queue is
// destructive on CPA side: each successful pop removes the records.
func (c *Client) UsageQueue(ctx context.Context, count int) ([]json.RawMessage, ResponseMeta, error) {
	if count <= 0 {
		count = 1
	}
	var response []json.RawMessage
	meta, err := c.DoJSONWithMeta(ctx, http.MethodGet, fmt.Sprintf("/observability/usage/queue?count=%d", count), &response)
	if err != nil {
		return nil, meta, err
	}
	if response == nil {
		response = []json.RawMessage{}
	}
	return response, meta, nil
}
