package quota

import "testing"

func TestSelectWindowUsageMatchesMeteredFamilies(t *testing.T) {
	t.Parallel()
	groups := []ModelWindowUsage{
		{Model: "anthropic/claude-sonnet-4-5-20250929", Usage: WindowUsage{Requests: 2, PricedRequests: 1, Tokens: 100, CostNanos: 1000}},
		{Model: "claude-3-5-sonnet-20241022", Usage: WindowUsage{Requests: 1, PricedRequests: 1, Tokens: 50, CostNanos: 500}},
		{Model: "claude-opus-4-1", Usage: WindowUsage{Requests: 8, PricedRequests: 8, Tokens: 800, CostNanos: 8000}},
		{Model: "gemini-3-pro-preview", Usage: WindowUsage{Requests: 4, PricedRequests: 4, Tokens: 400, CostNanos: 4000}},
		{Model: "gpt-5(high)", Usage: WindowUsage{Requests: 5, PricedRequests: 5, Tokens: 500, CostNanos: 5000}},
		{Model: "gemini-4-argon-high", Usage: WindowUsage{Requests: 3, PricedRequests: 3, Tokens: 300, CostNanos: 3000}},
	}
	cases := []struct {
		name     string
		window   QuotaWindow
		requests int64
		tokens   int64
	}{
		{"legacy Sonnet family", QuotaWindow{ID: "seven_day_sonnet", Scope: "model", Model: "claude-3-5-sonnet"}, 3, 150},
		{"Gemini group", QuotaWindow{Scope: "group", ModelFamilies: []string{"gemini"}}, 7, 700},
		{"Gemini 4 Argon group", QuotaWindow{Scope: "group", ModelFamilies: AntigravityModelFamilies("Gemini 4 Argon")}, 3, 300},
		{"external models group", QuotaWindow{Scope: "group", ModelFamilies: []string{"claude", "gpt"}}, 16, 1450},
		{"exact dated release", QuotaWindow{Scope: "model", Model: "claude-sonnet-4-5"}, 2, 100},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, reason := SelectWindowUsage(testCase.window, groups)
			if reason != "" || actual.Requests != testCase.requests || actual.Tokens != testCase.tokens {
				t.Fatalf("usage=%+v reason=%q", actual, reason)
			}
		})
	}
}

func TestSelectWindowUsageKeepsMatchedTrafficAndNamesUnknownScope(t *testing.T) {
	t.Parallel()
	window := QuotaWindow{Scope: "group", ModelFamilies: []string{"gemini"}}
	groups := []ModelWindowUsage{{Model: "gemini-3-pro", Usage: WindowUsage{Requests: 1, Tokens: 100}}, {Model: "fast-alias", Usage: WindowUsage{Requests: 1, Tokens: 100}}}
	if actual, reason := SelectWindowUsage(window, groups); reason != "" || actual.Requests != 1 || actual.UnmatchedRequests != 1 || actual.Tokens != 100 {
		t.Fatalf("matched traffic lost: %+v %q", actual, reason)
	}
	for _, window := range []QuotaWindow{{Scope: "group"}, {Scope: "model"}, {Scope: "group", ModelFamilies: []string{"gemini", "unreviewed-family"}}} {
		if _, reason := SelectWindowUsage(window, nil); reason != CapacityReasonScopeUnknown {
			t.Fatalf("unknown scope accepted: %+v", window)
		}
	}
	if actual, reason := SelectWindowUsage(QuotaWindow{Scope: "model", Model: "claude-sonnet-4-5"}, []ModelWindowUsage{{Model: "claude-sonnet-4-50", Usage: WindowUsage{Requests: 1}}}); reason != "" || actual.Requests != 0 {
		t.Fatal("exact identity expanded by prefix")
	}
	if families := AntigravityModelFamilies("Gemini and future models"); len(families) != 0 {
		t.Fatal("partial group name was guessed")
	}
}

func TestSelectWindowUsageRecognizesFableAndReasoningFamilies(t *testing.T) {
	t.Parallel()
	fable := QuotaWindow{ID: "seven_day_fable", Scope: "model", Model: "fable"}
	groups := []ModelWindowUsage{
		{Model: "anthropic/claude-fable-5-1", Usage: WindowUsage{Requests: 4, Tokens: 400}},
		{Model: "o4-mini", Usage: WindowUsage{Requests: 2, Tokens: 200}},
	}
	actual, reason := SelectWindowUsage(fable, groups)
	if reason != "" || actual.Requests != 4 || actual.Tokens != 400 || actual.UnmatchedRequests != 0 {
		t.Fatalf("fable usage = %+v, reason = %q", actual, reason)
	}
	if capacityModelFamily("o3-pro") == "" || capacityModelFamily("claude-mythos-5") == "" {
		t.Fatalf("expected known family for o3-pro and claude-mythos-5")
	}
}
