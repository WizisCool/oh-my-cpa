package quota

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
)

func TestGoogleUltraURLAllowlist(t *testing.T) {
	t.Parallel()

	if !slices.Contains(AllowedURLPrefixes, GoogleUltraUsageURLPrefix) {
		t.Fatalf("AllowedURLPrefixes missing %q", GoogleUltraUsageURLPrefix)
	}

	allowed := []string{
		"https://generativelanguage.googleapis.com/v1alpha/models/gemini-4-hydrogen:getUsagePerUserQuota",
		"https://generativelanguage.googleapis.com/v1alpha/models/gemini-3.5-flash-lite:getUsagePerUserQuota",
		"https://generativelanguage.googleapis.com/v1alpha/models/model_v1.2-beta:getUsagePerUserQuota",
	}
	for _, raw := range allowed {
		if !IsAllowedQuotaURL(raw) {
			t.Errorf("IsAllowedQuotaURL(%q) = false, want true", raw)
		}
	}

	rejected := []string{
		"http://generativelanguage.googleapis.com/v1alpha/models/gemini-4-hydrogen:getUsagePerUserQuota",
		"https://generativelanguage.googleapis.com/v1alpha/models/gemini-4-hydrogen:generateContent",
		"https://generativelanguage.googleapis.com/v1alpha/models/gemini-4-hydrogen:getUsage",
		"https://generativelanguage.googleapis.com/v1alpha/models/:getUsagePerUserQuota",
		"https://generativelanguage.googleapis.com/v1alpha/models/..:getUsagePerUserQuota",
		"https://generativelanguage.googleapis.com/v1alpha/models/a/b:getUsagePerUserQuota",
		"https://generativelanguage.googleapis.com/v1alpha/models/gemini-4-hydrogen:getUsagePerUserQuota?key=secret",
		"https://generativelanguage.googleapis.com/v1alpha/models/gemini-4-hydrogen:getUsagePerUserQuota#frag",
		"https://generativelanguage.googleapis.com/v1alpha/models/gemini-4-hydrogen%2F..:getUsagePerUserQuota",
		"https://evil.example/v1alpha/models/gemini-4-hydrogen:getUsagePerUserQuota",
	}
	for _, raw := range rejected {
		if IsAllowedQuotaURL(raw) {
			t.Errorf("IsAllowedQuotaURL(%q) = true, want false", raw)
		}
	}
}

func TestGoogleUltraCapabilitiesAndPolicy(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{"google-ultra", "google_ultra", "google-ai-ultra", "GOOGLE-ULTRA"} {
		if got := DetectProvider(raw, ""); got != "google-ultra" {
			t.Fatalf("DetectProvider(%q, \"\") = %q, want google-ultra", raw, got)
		}
	}

	caps := CapabilitiesForProvider("google-ultra")
	if !caps.RefreshSupported || !caps.ClearCooldownSupported || caps.ResetCreditSupported || caps.AutoPauseSupported {
		t.Fatalf("CapabilitiesForProvider(google-ultra) = %+v", caps)
	}

	remZero := 0.0
	usedFull := 100.0
	remHigh := 72.0
	usedLow := 28.0
	nowMS := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC).UnixMilli()

	partial := &NormalizedQuota{
		Provider: "google-ultra",
		Type:     "google-ultra",
		Windows: []QuotaWindow{
			{
				ID:               "google_ultra_gemini-4-hydrogen_tokens",
				Label:            "gemini-4-hydrogen" + quotaGroupLabelSeparator + "TOKENS",
				Scope:            "group",
				Model:            "gemini-4-hydrogen",
				ModelFamilies:    []string{"gemini-4-hydrogen"},
				RemainingPercent: &remZero,
				UsedPercent:      &usedFull,
			},
			{
				ID:               "google_ultra_gemini-4-neon_tokens",
				Label:            "gemini-4-neon" + quotaGroupLabelSeparator + "TOKENS",
				Scope:            "group",
				Model:            "gemini-4-neon",
				ModelFamilies:    []string{"gemini-4-neon"},
				RemainingPercent: &remHigh,
				UsedPercent:      &usedLow,
			},
		},
	}
	if policy := ResolveQuotaEvaluationPolicy(partial); policy.Mode != QuotaPoolModeIndependentPools {
		t.Fatalf("ResolveQuotaEvaluationPolicy(google-ultra).Mode = %q, want %q", policy.Mode, QuotaPoolModeIndependentPools)
	}
	EvaluateStatusAndRecommendation(partial, nowMS)
	if partial.Status != "warning" {
		t.Fatalf("partial exhaustion status = %q, want warning", partial.Status)
	}
	if !slices.Equal(partial.ExhaustedPools, []string{"gemini-4-hydrogen"}) {
		t.Fatalf("ExhaustedPools = %v, want [gemini-4-hydrogen]", partial.ExhaustedPools)
	}

	allExhausted := &NormalizedQuota{
		Provider: "google-ultra",
		Type:     "google-ultra",
		Windows: []QuotaWindow{
			partial.Windows[0],
			{
				ID:               "google_ultra_gemini-4-neon_tokens",
				Label:            "gemini-4-neon" + quotaGroupLabelSeparator + "TOKENS",
				Scope:            "group",
				Model:            "gemini-4-neon",
				RemainingPercent: &remZero,
				UsedPercent:      &usedFull,
			},
		},
	}
	EvaluateStatusAndRecommendation(allExhausted, nowMS)
	if allExhausted.Status != "exhausted" {
		t.Fatalf("all exhausted status = %q, want exhausted", allExhausted.Status)
	}
}

func TestNormalizeGoogleUltraClientVersion(t *testing.T) {
	t.Parallel()

	valid := []struct {
		name string
		raw  any
		want string
	}{
		{"string", "opencode/2.5.1", "opencode/2.5.1"},
		{"trimmed string", "  pi/1.9.0  ", "pi/1.9.0"},
		{"int scalar", 123, "123"},
		{"float scalar", float64(123), "123"},
		{"json number", json.Number("2026.12"), "2026.12"},
		{"bool scalar", true, "true"},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeGoogleUltraClientVersion(tc.raw)
			if err != nil {
				t.Fatalf("normalizeGoogleUltraClientVersion(%v) error = %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("normalizeGoogleUltraClientVersion(%v) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}

	invalid := []struct {
		name string
		raw  any
	}{
		{"nil", nil},
		{"empty string", ""},
		{"whitespace string", "   "},
		{"object map", map[string]any{"v": "1"}},
		{"slice", []string{"1"}},
		{"newline control char", "bad\r\nX-Injected: 1"},
		{"tab control char", "bad\tvalue"},
		{"DEL control char", "bad\x7fvalue"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			_, err := normalizeGoogleUltraClientVersion(tc.raw)
			if err == nil {
				t.Fatalf("expected error for %v", tc.raw)
			}
			if !strings.Contains(err.Error(), "oauth.providers.google-ultra.client-version") {
				t.Fatalf("error %q should point to oauth.providers.google-ultra.client-version", err.Error())
			}
		})
	}
}

func TestParseGoogleUltraModelUsage(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	nowMS := now.UnixMilli()
	resetStr := now.Add(15 * 24 * time.Hour).Format(time.RFC3339)

	t.Run("tokens_and_requests_emit_group_windows_without_period_hours", func(t *testing.T) {
		body := []byte(`{
			"quotaItems": [
				{"type": "TOKENS", "resetTime": "` + resetStr + `", "remainingPercentage": 73.5},
				{"type": "REQUESTS", "resetTime": "` + resetStr + `", "remainingPercentage": 40}
			]
		}`)
		windows, err := ParseGoogleUltraModelUsage("gemini-4-hydrogen", body, nowMS)
		if err != nil {
			t.Fatalf("ParseGoogleUltraModelUsage error: %v", err)
		}
		if len(windows) != 2 {
			t.Fatalf("len(windows) = %d, want 2: %+v", len(windows), windows)
		}

		tokens := windows[0]
		if tokens.ID != "google_ultra_gemini-4-hydrogen_tokens" || tokens.Scope != "group" || tokens.Kind != "" {
			t.Fatalf("tokens window = %+v", tokens)
		}
		if tokens.Label != "gemini-4-hydrogen"+quotaGroupLabelSeparator+"TOKENS" {
			t.Fatalf("tokens.Label = %q", tokens.Label)
		}
		if tokens.Model != "gemini-4-hydrogen" || !slices.Equal(tokens.ModelFamilies, []string{"gemini-4-hydrogen"}) {
			t.Fatalf("tokens model metadata = %q / %v", tokens.Model, tokens.ModelFamilies)
		}
		if tokens.PeriodHours != nil {
			t.Fatalf("tokens.PeriodHours = %v, want nil", tokens.PeriodHours)
		}
		if SupportsWindowCapacity("google-ultra", tokens) {
			t.Fatal("SupportsWindowCapacity(google-ultra) = true, want false")
		}
		if _, _, reason := WindowCycleRange(tokens, nowMS, nowMS); reason != CapacityReasonBoundaryUnknown {
			t.Fatalf("WindowCycleRange reason = %q, want %q", reason, CapacityReasonBoundaryUnknown)
		}
		if tokens.RemainingPercent == nil || *tokens.RemainingPercent != 73.5 || tokens.UsedPercent == nil || *tokens.UsedPercent != 26.5 {
			t.Fatalf("tokens percents = rem:%v used:%v", tokens.RemainingPercent, tokens.UsedPercent)
		}
		if tokens.ResetAtMS == nil || *tokens.ResetAtMS != now.Add(15*24*time.Hour).UnixMilli() || tokens.ResetAccuracy != "exact" {
			t.Fatalf("tokens reset = %v (%s)", tokens.ResetAtMS, tokens.ResetAccuracy)
		}

		requests := windows[1]
		if requests.ID != "google_ultra_gemini-4-hydrogen_requests" || requests.Label != "gemini-4-hydrogen"+quotaGroupLabelSeparator+"REQUESTS" {
			t.Fatalf("requests window = %+v", requests)
		}
		if requests.RemainingPercent == nil || *requests.RemainingPercent != 40 {
			t.Fatalf("requests remaining = %v", requests.RemainingPercent)
		}
	})

	t.Run("proto3_omitted_zero_with_valid_type_means_exhausted", func(t *testing.T) {
		body := []byte(`{"quotaItems":[{"type":"TOKENS","resetTime":"` + resetStr + `"}]}`)
		windows, err := ParseGoogleUltraModelUsage("gemini-4-neon", body, nowMS)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(windows) != 1 || windows[0].RemainingPercent == nil || *windows[0].RemainingPercent != 0 || *windows[0].UsedPercent != 100 {
			t.Fatalf("windows = %+v, want 0%% remaining / 100%% used", windows)
		}
	})

	t.Run("preserves_sub_hundredth_percentage_and_large_counts", func(t *testing.T) {
		body := []byte(`{"quotaItems":[
			{"type":"TOKENS","remainingPercentage":0.004,"total":"1000000","remaining":"40"},
			{"type":"REQUESTS","total":"100000000000000000","remaining":"1"}
		]}`)
		windows, err := ParseGoogleUltraModelUsage("gemini-4-carbon", body, nowMS)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(windows) != 2 {
			t.Fatalf("len(windows) = %d, want 2", len(windows))
		}
		if *windows[0].RemainingPercent != 0.004 || windows[0].Limit == nil || *windows[0].Limit != 1000000 || windows[0].Used == nil || *windows[0].Used != 999960 {
			t.Fatalf("tokens window = %+v", windows[0])
		}
		if windows[1].RemainingPercent == nil || *windows[1].RemainingPercent <= 0 {
			t.Fatalf("large-total remaining=1 should remain > 0, got %+v", windows[1])
		}
	})

	t.Run("empty_object_returns_no_windows_without_error", func(t *testing.T) {
		for _, body := range []string{`{}`, `{"quotaItems":[]}`} {
			windows, err := ParseGoogleUltraModelUsage("gemini-4-hydrogen", []byte(body), nowMS)
			if err != nil || len(windows) != 0 {
				t.Fatalf("ParseGoogleUltraModelUsage(%s) = (%v, %v), want (nil, nil)", body, windows, err)
			}
		}
	})

	t.Run("rejects_malformed_items_and_error_envelopes", func(t *testing.T) {
		cases := []string{
			`not-json`,
			`[]`,
			`{"error":{"code":400,"message":"bad model"}}`,
			`{"quotaItems":[{}]}`,
			`{"quotaItems":[{"type":"   ","remainingPercentage":50}]}`,
			`{"quotaItems":[{"resetTime":"` + resetStr + `"}]}`,
			`{"quotaItems":[{"type":"TOKENS","remainingPercentage":-1}]}`,
			`{"quotaItems":[{"type":"TOKENS","remainingPercentage":101}]}`,
			`{"quotaItems":[{"type":"TOKENS","remainingPercentage":"50"}]}`,
			`{"quotaItems":[{"type":"TOKENS","remainingPercentage":"NaN"}]}`,
			`{"quotaItems":[{"type":"TOKENS","remainingPercentage":50},{"type":""}]}`,
		}
		for _, body := range cases {
			if _, err := ParseGoogleUltraModelUsage("gemini-4-hydrogen", []byte(body), nowMS); err == nil {
				t.Errorf("expected error for malformed payload %s", body)
			}
		}
	})
}

func TestFetchGoogleUltraQuotaEndToEnd(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	resetStr := now.Add(20 * 24 * time.Hour).Format(time.RFC3339)

	baseFile := management.AuthFile{
		AuthIndex: "ultra-auth-1",
		Name:      "google-ultra-pilot@example.com.json",
		Type:      "google-ultra",
		Provider:  "google-ultra",
	}

	t.Run("iterates_catalog_normalizes_numeric_version_and_succeeds_with_partial_models", func(t *testing.T) {
		var seenURLs []string
		var seenUA, seenAPIClient, seenAuth string
		client := &mockCPAClient{
			configViewFunc: func(context.Context) (map[string]any, management.ResponseMeta, error) {
				return map[string]any{
					"oauth": map[string]any{
						"providers": map[string]any{
							"google-ultra": map[string]any{
								"client-version": float64(123),
							},
						},
					},
				}, management.ResponseMeta{}, nil
			},
			oauthChannelModelDefinitionsFn: func(_ context.Context, channel string) ([]management.AuthModel, bool, error) {
				if channel != "google-ultra" {
					t.Fatalf("channel = %q, want google-ultra", channel)
				}
				return []management.AuthModel{
					{ID: "gemini-4-hydrogen"},
					{ID: "../unsafe"},
					{ID: "gemini-4-hydrogen"}, // duplicate must be deduped
					{ID: "gemini-4-neon"},
					{ID: "gemini-4-carbon"},
				}, true, nil
			},
			apiCallFunc: func(_ context.Context, req management.ApiCallRequest) (management.ApiCallResponse, error) {
				seenURLs = append(seenURLs, req.URL)
				seenUA = req.Header["User-Agent"]
				seenAPIClient = req.Header["x-goog-api-client"]
				seenAuth = req.Header["Authorization"]
				switch req.URL {
				case GoogleUltraUsageURL("gemini-4-hydrogen"):
					return management.ApiCallResponse{
						StatusCode: http.StatusOK,
						Body:       json.RawMessage(`{"quotaItems":[{"type":"TOKENS","resetTime":"` + resetStr + `"}]}`),
					}, nil
				case GoogleUltraUsageURL("gemini-4-neon"):
					return management.ApiCallResponse{
						StatusCode: http.StatusOK,
						Body:       json.RawMessage(`{"quotaItems":[{"type":"TOKENS","resetTime":"` + resetStr + `","remainingPercentage":64.5}]}`),
					}, nil
				default:
					return management.ApiCallResponse{
						StatusCode: http.StatusNotFound,
						Body:       json.RawMessage(`{"error":{"code":404,"message":"not enabled"}}`),
					}, nil
				}
			},
		}

		svc := NewServiceWithClock(client, func() time.Time { return now })
		got, err := svc.RefreshCredentialQuotaWith(context.Background(), baseFile, nil, ReadOptions{})
		if err != nil {
			t.Fatalf("RefreshCredentialQuotaWith error: %v", err)
		}
		if len(seenURLs) != 3 {
			t.Fatalf("probed URLs = %v, want 3 valid deduped models", seenURLs)
		}
		if seenAuth != "Bearer $TOKEN$" || seenUA != "123" || seenAPIClient != "123" {
			t.Fatalf("headers = auth:%q ua:%q api-client:%q", seenAuth, seenUA, seenAPIClient)
		}
		// One model exhausted (0%) and one healthy (64.5%) -> partial exhaustion warning via independent_pools.
		if got.Status != "warning" {
			t.Fatalf("status = %q, want warning", got.Status)
		}
		if !slices.Equal(got.ExhaustedPools, []string{"gemini-4-hydrogen"}) {
			t.Fatalf("ExhaustedPools = %v, want [gemini-4-hydrogen]", got.ExhaustedPools)
		}
		if len(got.Windows) != 3 {
			t.Fatalf("len(windows) = %d, want 3 (2 readable + 1 unknown): %+v", len(got.Windows), got.Windows)
		}
		if got.Windows[0].PeriodHours != nil || got.Windows[1].PeriodHours != nil || got.Windows[2].RemainingPercent != nil || got.Windows[2].Label != "gemini-4-carbon" {
			t.Fatalf("windows = %+v", got.Windows)
		}
	})

	t.Run("zero_plus_failed_model_preserves_unknown_pool_and_avoids_false_all_exhausted", func(t *testing.T) {
		client := &mockCPAClient{
			configViewFunc: func(context.Context) (map[string]any, management.ResponseMeta, error) {
				return map[string]any{"oauth": map[string]any{"providers": map[string]any{"google-ultra": map[string]any{"client-version": "opencode/2.5.1"}}}}, management.ResponseMeta{}, nil
			},
			oauthChannelModelDefinitionsFn: func(context.Context, string) ([]management.AuthModel, bool, error) {
				return []management.AuthModel{{ID: "gemini-4-hydrogen"}, {ID: "gemini-4-neon"}}, true, nil
			},
			apiCallFunc: func(_ context.Context, req management.ApiCallRequest) (management.ApiCallResponse, error) {
				if req.URL == GoogleUltraUsageURL("gemini-4-hydrogen") {
					return management.ApiCallResponse{
						StatusCode: http.StatusOK,
						Body:       json.RawMessage(`{"quotaItems":[{"type":"TOKENS","resetTime":"` + resetStr + `"}]}`),
					}, nil
				}
				return management.ApiCallResponse{
					StatusCode: http.StatusInternalServerError,
					Body:       json.RawMessage(`{"error":{"code":500,"message":"internal"}}`),
				}, nil
			},
		}
		svc := NewServiceWithClock(client, func() time.Time { return now })
		got, err := svc.RefreshCredentialQuotaWith(context.Background(), baseFile, nil, ReadOptions{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Status != "warning" || got.Recommendation.Status != "warning" {
			t.Fatalf("got status=%q rec=%+v, want partial warning (not exhausted) when peer model probe failed", got.Status, got.Recommendation)
		}
		if !slices.Equal(got.ExhaustedPools, []string{"gemini-4-hydrogen"}) {
			t.Fatalf("ExhaustedPools = %v, want [gemini-4-hydrogen]", got.ExhaustedPools)
		}
		if len(got.Windows) != 2 || got.Windows[1].Label != "gemini-4-neon" || got.Windows[1].RemainingPercent != nil {
			t.Fatalf("expected unknown pool window for failed neon probe, got %+v", got.Windows)
		}
	})

	t.Run("outer_cpa_502_strips_response_body_from_error", func(t *testing.T) {
		const opaqueBody = "opaque-cpa-502-diagnostic-body"
		client := &mockCPAClient{
			configViewFunc: func(context.Context) (map[string]any, management.ResponseMeta, error) {
				return map[string]any{"oauth": map[string]any{"providers": map[string]any{"google-ultra": map[string]any{"client-version": "opencode/2.5.1"}}}}, management.ResponseMeta{}, nil
			},
			oauthChannelModelDefinitionsFn: func(context.Context, string) ([]management.AuthModel, bool, error) {
				return []management.AuthModel{{ID: "gemini-4-hydrogen"}}, true, nil
			},
			apiCallFunc: func(context.Context, management.ApiCallRequest) (management.ApiCallResponse, error) {
				return management.ApiCallResponse{}, &management.HTTPError{StatusCode: http.StatusBadGateway, Body: opaqueBody}
			},
		}
		svc := NewServiceWithClock(client, func() time.Time { return now })
		got, err := svc.RefreshCredentialQuotaWith(context.Background(), baseFile, nil, ReadOptions{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Status != "error" || !strings.Contains(got.Error, "502") {
			t.Fatalf("got status=%q error=%q, want error with HTTP 502", got.Status, got.Error)
		}
		if strings.Contains(got.Error, opaqueBody) {
			t.Fatalf("outer CPA 502 body leaked into quota error: %q", got.Error)
		}
	})

	t.Run("fails_fast_when_client_version_missing_or_invalid", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			cfg  map[string]any
		}{
			{"missing", map[string]any{}},
			{"control_char", map[string]any{"oauth": map[string]any{"providers": map[string]any{"google-ultra": map[string]any{"client-version": "bad\nvalue"}}}}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				apiCalls := 0
				client := &mockCPAClient{
					configViewFunc: func(context.Context) (map[string]any, management.ResponseMeta, error) {
						return tc.cfg, management.ResponseMeta{}, nil
					},
					oauthChannelModelDefinitionsFn: func(context.Context, string) ([]management.AuthModel, bool, error) {
						return []management.AuthModel{{ID: "gemini-4-hydrogen"}}, true, nil
					},
					apiCallFunc: func(context.Context, management.ApiCallRequest) (management.ApiCallResponse, error) {
						apiCalls++
						return management.ApiCallResponse{StatusCode: http.StatusOK, Body: json.RawMessage(`{}`)}, nil
					},
				}
				svc := NewServiceWithClock(client, func() time.Time { return now })
				got, err := svc.RefreshCredentialQuotaWith(context.Background(), baseFile, nil, ReadOptions{})
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if apiCalls != 0 {
					t.Fatalf("expected 0 api calls when client-version invalid, got %d", apiCalls)
				}
				if got.Status != "error" || !strings.Contains(got.Error, "oauth.providers.google-ultra.client-version") {
					t.Fatalf("got = %+v, want error pointing to oauth.providers.google-ultra.client-version", got)
				}
			})
		}
	})

	t.Run("all_models_empty_200_yields_unpublished_status", func(t *testing.T) {
		client := &mockCPAClient{
			configViewFunc: func(context.Context) (map[string]any, management.ResponseMeta, error) {
				return map[string]any{"oauth": map[string]any{"providers": map[string]any{"google-ultra": map[string]any{"client-version": "opencode/2.5.1"}}}}, management.ResponseMeta{}, nil
			},
			oauthChannelModelDefinitionsFn: func(context.Context, string) ([]management.AuthModel, bool, error) {
				return []management.AuthModel{{ID: "gemini-4-hydrogen"}, {ID: "gemini-4-neon"}}, true, nil
			},
			apiCallFunc: func(context.Context, management.ApiCallRequest) (management.ApiCallResponse, error) {
				return management.ApiCallResponse{StatusCode: http.StatusOK, Body: json.RawMessage(`{}`)}, nil
			},
		}
		svc := NewServiceWithClock(client, func() time.Time { return now })
		got, err := svc.RefreshCredentialQuotaWith(context.Background(), baseFile, nil, ReadOptions{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Status != QuotaStatusUnpublished || got.Plan == nil || got.Plan.PlanLabel != "Google AI Ultra" || len(got.Windows) != 0 {
			t.Fatalf("got = %+v, want unpublished Google AI Ultra with 0 windows", got)
		}
	})

	t.Run("malformed_2xx_after_empty_200_fails_and_preserves_prior_snapshot", func(t *testing.T) {
		priorRem := 70.0
		priorUsed := 30.0
		prior := &NormalizedQuota{
			AuthIndex:    baseFile.AuthIndex,
			Provider:     "google-ultra",
			Status:       "healthy",
			ObservedAtMS: now.Add(-10 * time.Minute).UnixMilli(),
			Plan:         defaultGoogleUltraPlan(),
			Windows: []QuotaWindow{{
				ID:               "google_ultra_gemini-4-hydrogen_tokens",
				Label:            "gemini-4-hydrogen" + quotaGroupLabelSeparator + "TOKENS",
				Scope:            "group",
				RemainingPercent: &priorRem,
				UsedPercent:      &priorUsed,
			}},
		}
		client := &mockCPAClient{
			configViewFunc: func(context.Context) (map[string]any, management.ResponseMeta, error) {
				return map[string]any{"oauth": map[string]any{"providers": map[string]any{"google-ultra": map[string]any{"client-version": "opencode/2.5.1"}}}}, management.ResponseMeta{}, nil
			},
			oauthChannelModelDefinitionsFn: func(context.Context, string) ([]management.AuthModel, bool, error) {
				return []management.AuthModel{{ID: "gemini-4-hydrogen"}, {ID: "gemini-4-neon"}}, true, nil
			},
			apiCallFunc: func(_ context.Context, req management.ApiCallRequest) (management.ApiCallResponse, error) {
				if req.URL == GoogleUltraUsageURL("gemini-4-hydrogen") {
					return management.ApiCallResponse{StatusCode: http.StatusOK, Body: json.RawMessage(`{}`)}, nil
				}
				return management.ApiCallResponse{StatusCode: http.StatusOK, Body: json.RawMessage(`not-json`)}, nil
			},
		}
		svc := NewServiceWithClock(client, func() time.Time { return now })
		got, err := svc.RefreshCredentialQuotaWith(context.Background(), baseFile, prior, ReadOptions{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Status != "stale" || got.Error == "" {
			t.Fatalf("status=%q error=%q, want stale with parse error", got.Status, got.Error)
		}
		if len(got.Windows) != 1 || *got.Windows[0].RemainingPercent != 70 {
			t.Fatalf("prior windows should be preserved, got %+v", got.Windows)
		}
	})

	t.Run("401_and_403_trigger_needs_reauth_without_leaking_body", func(t *testing.T) {
		const opaqueMarker = "ya29.opaque-token-echo-marker"
		for _, tc := range []struct {
			name      string
			status    int
			wantCalls int
		}{
			{"401_fails_fast", http.StatusUnauthorized, 1},
			{"403_all_models", http.StatusForbidden, 2},
		} {
			t.Run(tc.name, func(t *testing.T) {
				calls := 0
				client := &mockCPAClient{
					configViewFunc: func(context.Context) (map[string]any, management.ResponseMeta, error) {
						return map[string]any{"oauth": map[string]any{"providers": map[string]any{"google-ultra": map[string]any{"client-version": "opencode/2.5.1"}}}}, management.ResponseMeta{}, nil
					},
					oauthChannelModelDefinitionsFn: func(context.Context, string) ([]management.AuthModel, bool, error) {
						return []management.AuthModel{{ID: "gemini-4-hydrogen"}, {ID: "gemini-4-neon"}}, true, nil
					},
					apiCallFunc: func(context.Context, management.ApiCallRequest) (management.ApiCallResponse, error) {
						calls++
						return management.ApiCallResponse{
							StatusCode: tc.status,
							Body:       json.RawMessage(`{"error":{"code":401,"message":"denied ` + opaqueMarker + `"}}`),
						}, nil
					},
				}
				svc := NewServiceWithClock(client, func() time.Time { return now })
				got, err := svc.RefreshCredentialQuotaWith(context.Background(), baseFile, nil, ReadOptions{})
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if calls != tc.wantCalls {
					t.Fatalf("calls = %d, want %d", calls, tc.wantCalls)
				}
				if got.Status != "error" || got.Recommendation.Status != "needs_reauth" || got.Recommendation.Action != "reauth" {
					t.Fatalf("got status=%q rec=%+v (error=%q), want error + needs_reauth/reauth", got.Status, got.Recommendation, got.Error)
				}
				if strings.Contains(got.Error, opaqueMarker) {
					t.Fatalf("error leaked opaque upstream body: %q", got.Error)
				}
			})
		}
	})

	t.Run("429_preserves_rate_limit_backoff_signal_without_leaking_body", func(t *testing.T) {
		const opaqueMarker = "ya29.opaque-429-marker"
		calls := 0
		client := &mockCPAClient{
			configViewFunc: func(context.Context) (map[string]any, management.ResponseMeta, error) {
				return map[string]any{"oauth": map[string]any{"providers": map[string]any{"google-ultra": map[string]any{"client-version": "opencode/2.5.1"}}}}, management.ResponseMeta{}, nil
			},
			oauthChannelModelDefinitionsFn: func(context.Context, string) ([]management.AuthModel, bool, error) {
				return []management.AuthModel{{ID: "gemini-4-hydrogen"}, {ID: "gemini-4-neon"}}, true, nil
			},
			apiCallFunc: func(context.Context, management.ApiCallRequest) (management.ApiCallResponse, error) {
				calls++
				return management.ApiCallResponse{
					StatusCode: http.StatusTooManyRequests,
					Header:     map[string][]string{"Retry-After": {"120"}},
					Body:       json.RawMessage(`{"error":{"code":429,"message":"rate limited ` + opaqueMarker + `"}}`),
				}, nil
			},
		}
		svc := NewServiceWithClock(client, func() time.Time { return now })
		got, err := svc.RefreshCredentialQuotaWith(context.Background(), baseFile, nil, ReadOptions{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if calls != 1 {
			t.Fatalf("429 must stop probing further models; got %d calls", calls)
		}
		if got.RateLimit == nil || got.RateLimit.StatusCode != http.StatusTooManyRequests || got.RateLimit.RetryAfter != 120*time.Second {
			t.Fatalf("got rate_limit=%+v, want 429 with 120s retry-after", got.RateLimit)
		}
		if strings.Contains(got.Error, opaqueMarker) {
			t.Fatalf("429 error leaked opaque marker: %q", got.Error)
		}
	})

	t.Run("model_definitions_error_fails_without_echoing_body", func(t *testing.T) {
		client := &mockCPAClient{
			configViewFunc: func(context.Context) (map[string]any, management.ResponseMeta, error) {
				return map[string]any{"oauth": map[string]any{"providers": map[string]any{"google-ultra": map[string]any{"client-version": "opencode/2.5.1"}}}}, management.ResponseMeta{}, nil
			},
			oauthChannelModelDefinitionsFn: func(context.Context, string) ([]management.AuthModel, bool, error) {
				return nil, false, &management.HTTPError{StatusCode: http.StatusBadGateway, Body: "secret-body"}
			},
		}
		svc := NewServiceWithClock(client, func() time.Time { return now })
		got, err := svc.RefreshCredentialQuotaWith(context.Background(), baseFile, nil, ReadOptions{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Status != "error" || strings.Contains(got.Error, "secret-body") || !strings.Contains(got.Error, "502") {
			t.Fatalf("got = %+v, want sanitized 502 error", got)
		}
	})

	t.Run("catalog_empty_fails_cleanly", func(t *testing.T) {
		client := &mockCPAClient{
			configViewFunc: func(context.Context) (map[string]any, management.ResponseMeta, error) {
				return map[string]any{"oauth": map[string]any{"providers": map[string]any{"google-ultra": map[string]any{"client-version": "opencode/2.5.1"}}}}, management.ResponseMeta{}, nil
			},
			oauthChannelModelDefinitionsFn: func(context.Context, string) ([]management.AuthModel, bool, error) {
				return nil, true, nil
			},
			apiCallFunc: func(context.Context, management.ApiCallRequest) (management.ApiCallResponse, error) {
				return management.ApiCallResponse{}, errors.New("should not call")
			},
		}
		svc := NewServiceWithClock(client, func() time.Time { return now })
		got, err := svc.RefreshCredentialQuotaWith(context.Background(), baseFile, nil, ReadOptions{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Status != "error" || !strings.Contains(got.Error, "no google-ultra models") {
			t.Fatalf("got = %+v", got)
		}
	})
}
