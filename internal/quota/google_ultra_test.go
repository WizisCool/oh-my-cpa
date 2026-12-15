package quota

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
)

func TestGoogleUltraURLAllowlist(t *testing.T) {
	t.Parallel()

	if !slices.Contains(AllowedURLPrefixes, GoogleUltraUsageURL) {
		t.Fatalf("AllowedURLPrefixes missing %q", GoogleUltraUsageURL)
	}

	if !IsAllowedQuotaURL(GoogleUltraUsageURL) {
		t.Fatalf("IsAllowedQuotaURL(%q) = false, want true", GoogleUltraUsageURL)
	}

	rejected := []string{
		"http://generativelanguage.googleapis.com/v1alpha:getUsagePerUserQuota",
		"https://generativelanguage.googleapis.com/v1alpha/models/gemini-4-hydrogen:getUsagePerUserQuota",
		"https://generativelanguage.googleapis.com/v1alpha/models/gemini-4-hydrogen:generateContent",
		"https://generativelanguage.googleapis.com/v1alpha:getUsage",
		"https://generativelanguage.googleapis.com/v1alpha:getUsagePerUserQuota/extra",
		"https://generativelanguage.googleapis.com/v1alpha:getUsagePerUserQuota?key=secret",
		"https://generativelanguage.googleapis.com/v1alpha:getUsagePerUserQuota#frag",
		"https://user:pass@generativelanguage.googleapis.com/v1alpha:getUsagePerUserQuota",
		"https://generativelanguage.googleapis.com/v1alpha/../v1beta:getUsagePerUserQuota",
		"https://evil.example/v1alpha:getUsagePerUserQuota",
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
	if !caps.RefreshSupported || !caps.ClearCooldownSupported || caps.ResetCreditSupported || !caps.AutoPauseSupported {
		t.Fatalf("CapabilitiesForProvider(google-ultra) = %+v", caps)
	}

	nowMS := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC).UnixMilli()
	remHealthy := 75.0
	usedHealthy := 25.0
	fullShare := 100.0
	healthy := &NormalizedQuota{
		Provider: "google-ultra",
		Type:     "google-ultra",
		Plan: &QuotaPlan{
			PlanType:       "google-ultra",
			PlanLabel:      "Google AI Ultra",
			Tier:           "elite",
			UsageBreakdown: []QuotaUsageShare{{Name: "gemini-4-neon", SharePercent: &fullShare}},
		},
		Windows: []QuotaWindow{{
			ID:               "monthly",
			Label:            "Monthly allowance",
			Kind:             "monthly",
			Scope:            "standard",
			RemainingPercent: &remHealthy,
			UsedPercent:      &usedHealthy,
		}},
	}
	if policy := ResolveQuotaEvaluationPolicy(healthy); policy.Mode != QuotaPoolModeAllRequired {
		t.Fatalf("ResolveQuotaEvaluationPolicy(google-ultra).Mode = %q, want %q", policy.Mode, QuotaPoolModeAllRequired)
	}
	EvaluateStatusAndRecommendation(healthy, nowMS)
	if healthy.Status != "healthy" || len(healthy.ExhaustedPools) != 0 {
		t.Fatalf("healthy status=%q exhausted=%v, want healthy and no exhausted pools", healthy.Status, healthy.ExhaustedPools)
	}

	remLow := 15.0
	usedHigh := 85.0
	warning := &NormalizedQuota{
		Provider: "google-ultra",
		Type:     "google-ultra",
		Windows: []QuotaWindow{{
			ID:               "monthly",
			Label:            "Monthly allowance",
			Kind:             "monthly",
			Scope:            "standard",
			RemainingPercent: &remLow,
			UsedPercent:      &usedHigh,
		}},
	}
	EvaluateStatusAndRecommendation(warning, nowMS)
	if warning.Status != "warning" {
		t.Fatalf("warning status = %q, want warning", warning.Status)
	}

	remZero := 0.0
	usedFull := 100.0
	exhausted := &NormalizedQuota{
		Provider: "google-ultra",
		Type:     "google-ultra",
		Windows: []QuotaWindow{{
			ID:               "monthly",
			Label:            "Monthly allowance",
			Kind:             "monthly",
			Scope:            "standard",
			RemainingPercent: &remZero,
			UsedPercent:      &usedFull,
		}},
	}
	EvaluateStatusAndRecommendation(exhausted, nowMS)
	if exhausted.Status != "exhausted" {
		t.Fatalf("exhausted status = %q, want exhausted", exhausted.Status)
	}

	legacyGroup := &NormalizedQuota{
		Provider: "google-ultra",
		Type:     "google-ultra",
		Windows: []QuotaWindow{
			{ID: "google_ultra_gemini-4-hydrogen_tokens", Label: "gemini-4-hydrogen" + quotaGroupLabelSeparator + "TOKENS", Scope: "group", RemainingPercent: &remZero, UsedPercent: &usedFull},
			{ID: "google_ultra_gemini-4-neon_tokens", Label: "gemini-4-neon" + quotaGroupLabelSeparator + "TOKENS", Scope: "group", RemainingPercent: &remHealthy, UsedPercent: &usedHealthy},
		},
	}
	if policy := ResolveQuotaEvaluationPolicy(legacyGroup); policy.Mode != QuotaPoolModeIndependentPools {
		t.Fatalf("legacy group policy = %q, want %q", policy.Mode, QuotaPoolModeIndependentPools)
	}
	EvaluateStatusAndRecommendation(legacyGroup, nowMS)
	if legacyGroup.Status != "warning" || !slices.Equal(legacyGroup.ExhaustedPools, []string{"gemini-4-hydrogen"}) {
		t.Fatalf("legacy group status=%q exhausted=%v", legacyGroup.Status, legacyGroup.ExhaustedPools)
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

func TestParseGoogleUltraUsage(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	nowMS := now.UnixMilli()
	resetStr := now.Add(18 * 24 * time.Hour).Format(time.RFC3339)

	t.Run("pooled_monthly_allowance_and_sorted_model_usage_breakdown", func(t *testing.T) {
		body := []byte(`{
			"remainingPercentage": 94.9,
			"resetTime": "` + resetStr + `",
			"modelUsages": [
				{"modelId": "gemini-4-hydrogen", "usedPercentage": 30.0},
				{"modelId": "gemini-4-neon", "usedPercentage": 70.0},
				{"modelId": "gemini-4-carbon"},
				{"modelId": "gemini-3.5-flash-lite", "usedPercentage": 0},
				{"modelId": "", "usedPercentage": 10},
				{"modelId": "bad-share", "usedPercentage": "50"}
			]
		}`)
		plan, windows, err := ParseGoogleUltraUsage(body, nowMS)
		if err != nil {
			t.Fatalf("ParseGoogleUltraUsage error: %v", err)
		}
		if plan == nil || plan.PlanType != "google-ultra" || plan.PlanLabel != "Google AI Ultra" {
			t.Fatalf("plan = %+v", plan)
		}
		if len(windows) != 1 {
			t.Fatalf("len(windows) = %d, want 1: %+v", len(windows), windows)
		}
		monthly := windows[0]
		if monthly.ID != "monthly" || monthly.Kind != "monthly" || monthly.Scope != "standard" || monthly.Label != "Monthly allowance" {
			t.Fatalf("monthly window = %+v", monthly)
		}
		if monthly.PeriodHours != nil {
			t.Fatalf("monthly.PeriodHours = %v, want nil", monthly.PeriodHours)
		}
		if SupportsWindowCapacity("google-ultra", monthly) {
			t.Fatal("SupportsWindowCapacity(google-ultra) = true, want false")
		}
		if _, _, reason := WindowCycleRange(monthly, nowMS, nowMS); reason != CapacityReasonBoundaryUnknown {
			t.Fatalf("WindowCycleRange reason = %q, want %q", reason, CapacityReasonBoundaryUnknown)
		}
		if monthly.RemainingPercent == nil || *monthly.RemainingPercent != 94.9 || monthly.UsedPercent == nil || *monthly.UsedPercent != 5.1 {
			t.Fatalf("monthly percents = rem:%v used:%v, want 94.9 / 5.1", monthly.RemainingPercent, monthly.UsedPercent)
		}
		if monthly.ResetAtMS == nil || *monthly.ResetAtMS != now.Add(18*24*time.Hour).UnixMilli() || monthly.ResetAccuracy != "exact" {
			t.Fatalf("monthly reset = %v (%s)", monthly.ResetAtMS, monthly.ResetAccuracy)
		}
		if len(plan.UsageBreakdown) != 2 {
			t.Fatalf("UsageBreakdown = %+v, want 2 positive sorted entries", plan.UsageBreakdown)
		}
		if plan.UsageBreakdown[0].Name != "gemini-4-neon" || *plan.UsageBreakdown[0].SharePercent != 70 {
			t.Fatalf("UsageBreakdown[0] = %+v", plan.UsageBreakdown[0])
		}
		if plan.UsageBreakdown[1].Name != "gemini-4-hydrogen" || *plan.UsageBreakdown[1].SharePercent != 30 {
			t.Fatalf("UsageBreakdown[1] = %+v", plan.UsageBreakdown[1])
		}
	})

	t.Run("full_allowance_omits_stale_model_shares", func(t *testing.T) {
		body := []byte(`{
			"remainingPercentage": 100,
			"resetTime": "` + resetStr + `",
			"modelUsages": [
				{"modelId": "gemini-4-hydrogen", "usedPercentage": 6.3},
				{"modelId": "gemini-4-neon", "usedPercentage": 93.7}
			]
		}`)
		plan, windows, err := ParseGoogleUltraUsage(body, nowMS)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(windows) != 1 || *windows[0].RemainingPercent != 100 || *windows[0].UsedPercent != 0 {
			t.Fatalf("windows = %+v", windows)
		}
		if len(plan.UsageBreakdown) != 0 {
			t.Fatalf("UsageBreakdown = %+v, want empty at 100%% remaining", plan.UsageBreakdown)
		}
	})

	t.Run("preserves_sub_hundredth_remaining_and_explicit_zero", func(t *testing.T) {
		_, tiny, err := ParseGoogleUltraUsage([]byte(`{"remainingPercentage":0.004}`), nowMS)
		if err != nil || len(tiny) != 1 || *tiny[0].RemainingPercent != 0.004 || *tiny[0].UsedPercent != 99.996 {
			t.Fatalf("tiny = (%+v, %v)", tiny, err)
		}
		_, zero, err := ParseGoogleUltraUsage([]byte(`{"remainingPercentage":0,"resetTime":"`+resetStr+`"}`), nowMS)
		if err != nil || len(zero) != 1 || *zero[0].RemainingPercent != 0 || *zero[0].UsedPercent != 100 {
			t.Fatalf("zero = (%+v, %v)", zero, err)
		}
	})

	t.Run("malformed_optional_fields_keep_valid_monthly_allowance", func(t *testing.T) {
		body := []byte(`{
			"remainingPercentage": 82.4,
			"resetTime": 1798790400,
			"modelUsages": [
				null,
				"not-an-object",
				{"modelId": 42, "usedPercentage": 10},
				{"modelId": "gemini-4-neon", "usedPercentage": 69.5}
			]
		}`)
		plan, windows, err := ParseGoogleUltraUsage(body, nowMS)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(windows) != 1 || *windows[0].RemainingPercent != 82.4 || *windows[0].UsedPercent != 17.6 || windows[0].ResetAtMS != nil {
			t.Fatalf("windows = %+v", windows)
		}
		if plan == nil || len(plan.UsageBreakdown) != 1 || plan.UsageBreakdown[0].Name != "gemini-4-neon" || *plan.UsageBreakdown[0].SharePercent != 69.5 {
			t.Fatalf("plan = %+v", plan)
		}

		planNonArray, winNonArray, err := ParseGoogleUltraUsage([]byte(`{"remainingPercentage":50,"resetTime":"unknown","modelUsages":"not-an-array"}`), nowMS)
		if err != nil || len(winNonArray) != 1 || *winNonArray[0].RemainingPercent != 50 || winNonArray[0].ResetAtMS != nil || len(planNonArray.UsageBreakdown) != 0 {
			t.Fatalf("got (%+v, %+v, %v)", planNonArray, winNonArray, err)
		}
	})

	t.Run("missing_remaining_percentage_returns_unpublished_without_fabricating_exhaustion", func(t *testing.T) {
		for _, body := range []string{
			`{}`,
			`{"remainingPercentage":null}`,
			`{"modelUsages":[]}`,
			`{"resetTime":""}`,
			`{"resetTime":"` + resetStr + `"}`,
			`{"modelUsages":[{"modelId":"gemini-4-neon","usedPercentage":100}]}`,
			`{"resetTime":"` + resetStr + `","modelUsages":[{"modelId":"gemini-4-neon","usedPercentage":100}]}`,
		} {
			plan, windows, err := ParseGoogleUltraUsage([]byte(body), nowMS)
			if err != nil || plan == nil || len(windows) != 0 || len(plan.UsageBreakdown) != 0 {
				t.Fatalf("ParseGoogleUltraUsage(%s) = (%+v, %v, %v), want (plan, nil, nil)", body, plan, windows, err)
			}
		}
	})

	t.Run("rejects_malformed_payloads_and_error_envelopes", func(t *testing.T) {
		cases := []string{
			`not-json`,
			`[]`,
			`{"error":{"code":400,"message":"bad request"}}`,
			`{"remainingPercentage":-1}`,
			`{"remainingPercentage":101}`,
			`{"remainingPercentage":"50"}`,
			`{"remainingPercentage":"NaN"}`,
			`{"remainingPercentage":true}`,
			`{"remainingPercentage":{}}`,
		}
		for _, body := range cases {
			if _, _, err := ParseGoogleUltraUsage([]byte(body), nowMS); err == nil {
				t.Errorf("expected error for malformed payload %s", body)
			}
		}
	})
}

func TestFetchGoogleUltraQuotaEndToEnd(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	resetStr := now.Add(18 * 24 * time.Hour).Format(time.RFC3339)

	baseFile := management.AuthFile{
		AuthIndex: "ultra-auth-1",
		Name:      "google-ultra-pilot@example.com.json",
		Type:      "google-ultra",
		Provider:  "google-ultra",
	}

	t.Run("single_account_request_normalizes_numeric_version_and_reads_pooled_monthly_allowance", func(t *testing.T) {
		var seenURLs []string
		var seenHeaders map[string]string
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
			apiCallFunc: func(_ context.Context, req management.ApiCallRequest) (management.ApiCallResponse, error) {
				seenURLs = append(seenURLs, req.URL)
				seenHeaders = req.Header
				return management.ApiCallResponse{
					StatusCode: http.StatusOK,
					Body: json.RawMessage(`{
						"remainingPercentage": 73.5,
						"resetTime": "` + resetStr + `",
						"modelUsages": [
							{"modelId": "gemini-4-hydrogen", "usedPercentage": 25},
							{"modelId": "gemini-4-neon", "usedPercentage": 75}
						]
					}`),
				}, nil
			},
		}

		svc := NewServiceWithClock(client, func() time.Time { return now })
		got, err := svc.RefreshCredentialQuotaWith(context.Background(), baseFile, nil, ReadOptions{})
		if err != nil {
			t.Fatalf("RefreshCredentialQuotaWith error: %v", err)
		}
		if !slices.Equal(seenURLs, []string{GoogleUltraUsageURL}) {
			t.Fatalf("probed URLs = %v, want [%s]", seenURLs, GoogleUltraUsageURL)
		}
		if seenHeaders["Authorization"] != "Bearer $TOKEN$" || seenHeaders["Accept"] != "application/json" || seenHeaders["User-Agent"] != "123" {
			t.Fatalf("headers = %+v", seenHeaders)
		}
		if _, hasDPoP := seenHeaders["DPoP"]; hasDPoP {
			t.Fatalf("unexpected DPoP header: %+v", seenHeaders)
		}
		if got.Status != "healthy" || len(got.ExhaustedPools) != 0 {
			t.Fatalf("status=%q exhausted=%v", got.Status, got.ExhaustedPools)
		}
		if len(got.Windows) != 1 || got.Windows[0].ID != "monthly" || got.Windows[0].Kind != "monthly" || got.Windows[0].Scope != "standard" || got.Windows[0].PeriodHours != nil {
			t.Fatalf("windows = %+v", got.Windows)
		}
		if *got.Windows[0].RemainingPercent != 73.5 || *got.Windows[0].UsedPercent != 26.5 {
			t.Fatalf("percents = rem:%v used:%v", *got.Windows[0].RemainingPercent, *got.Windows[0].UsedPercent)
		}
		if got.Plan == nil || len(got.Plan.UsageBreakdown) != 2 || got.Plan.UsageBreakdown[0].Name != "gemini-4-neon" || *got.Plan.UsageBreakdown[0].SharePercent != 75 {
			t.Fatalf("plan = %+v", got.Plan)
		}
	})

	t.Run("outer_cpa_502_strips_response_body_from_error", func(t *testing.T) {
		const opaqueBody = "opaque-cpa-502-diagnostic-body"
		client := &mockCPAClient{
			configViewFunc: func(context.Context) (map[string]any, management.ResponseMeta, error) {
				return map[string]any{"oauth": map[string]any{"providers": map[string]any{"google-ultra": map[string]any{"client-version": "opencode/2.5.1"}}}}, management.ResponseMeta{}, nil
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

	t.Run("empty_200_yields_unpublished_status", func(t *testing.T) {
		client := &mockCPAClient{
			configViewFunc: func(context.Context) (map[string]any, management.ResponseMeta, error) {
				return map[string]any{"oauth": map[string]any{"providers": map[string]any{"google-ultra": map[string]any{"client-version": "opencode/2.5.1"}}}}, management.ResponseMeta{}, nil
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

	t.Run("malformed_2xx_fails_and_preserves_prior_snapshot", func(t *testing.T) {
		priorRem := 70.0
		priorUsed := 30.0
		prior := &NormalizedQuota{
			AuthIndex:    baseFile.AuthIndex,
			Provider:     "google-ultra",
			Status:       "healthy",
			ObservedAtMS: now.Add(-10 * time.Minute).UnixMilli(),
			Plan:         defaultGoogleUltraPlan(),
			Windows: []QuotaWindow{{
				ID:               "monthly",
				Label:            "Monthly allowance",
				Kind:             "monthly",
				Scope:            "standard",
				RemainingPercent: &priorRem,
				UsedPercent:      &priorUsed,
			}},
		}
		client := &mockCPAClient{
			configViewFunc: func(context.Context) (map[string]any, management.ResponseMeta, error) {
				return map[string]any{"oauth": map[string]any{"providers": map[string]any{"google-ultra": map[string]any{"client-version": "opencode/2.5.1"}}}}, management.ResponseMeta{}, nil
			},
			apiCallFunc: func(context.Context, management.ApiCallRequest) (management.ApiCallResponse, error) {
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
			name   string
			status int
		}{
			{"401_unauthorized", http.StatusUnauthorized},
			{"403_forbidden", http.StatusForbidden},
		} {
			t.Run(tc.name, func(t *testing.T) {
				calls := 0
				client := &mockCPAClient{
					configViewFunc: func(context.Context) (map[string]any, management.ResponseMeta, error) {
						return map[string]any{"oauth": map[string]any{"providers": map[string]any{"google-ultra": map[string]any{"client-version": "opencode/2.5.1"}}}}, management.ResponseMeta{}, nil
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
				if calls != 1 {
					t.Fatalf("calls = %d, want 1", calls)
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
			t.Fatalf("calls = %d, want 1", calls)
		}
		if got.RateLimit == nil || got.RateLimit.StatusCode != http.StatusTooManyRequests || got.RateLimit.RetryAfter != 120*time.Second {
			t.Fatalf("got rate_limit=%+v, want 429 with 120s retry-after", got.RateLimit)
		}
		if strings.Contains(got.Error, opaqueMarker) {
			t.Fatalf("429 error leaked opaque marker: %q", got.Error)
		}
	})
}
