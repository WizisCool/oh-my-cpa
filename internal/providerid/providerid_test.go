package providerid

import "testing"

func TestRecognizeEndpoint(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name            string
		baseURL         string
		wantMatch       bool
		wantID          ID
		wantBalance     bool
		wantSourceLabel string
	}{
		{name: "opencode zen", baseURL: "https://opencode.ai/zen/v1", wantMatch: true, wantID: IDOpenCode, wantBalance: false, wantSourceLabel: "OpenCode Go"},
		{name: "opencode go", baseURL: "https://opencode.ai/inference/go/openai/v1", wantMatch: true, wantID: IDOpenCode, wantBalance: true, wantSourceLabel: "OpenCode Go"},
		{name: "opencode go legacy zen lane", baseURL: "https://opencode.ai/zen/go/v1/", wantMatch: true, wantID: IDOpenCode, wantBalance: true, wantSourceLabel: "OpenCode Go"},
		{name: "opencode go lane bare", baseURL: "https://opencode.ai/inference/go", wantMatch: true, wantID: IDOpenCode, wantBalance: true, wantSourceLabel: "OpenCode Go"},
		{name: "opencode lookalike lane", baseURL: "https://opencode.ai/zen/gold/v1", wantMatch: true, wantID: IDOpenCode, wantBalance: false, wantSourceLabel: "OpenCode Go"},
		{name: "opencode root", baseURL: "https://opencode.ai", wantMatch: true, wantID: IDOpenCode, wantBalance: false, wantSourceLabel: "OpenCode Go"},
		{name: "deepseek root", baseURL: "https://api.deepseek.com", wantMatch: true, wantID: IDDeepSeek, wantBalance: true, wantSourceLabel: "DeepSeek"},
		{name: "deepseek v1 padded uppercase", baseURL: "  https://API.DEEPSEEK.COM./v1  ", wantMatch: true, wantID: IDDeepSeek, wantBalance: true, wantSourceLabel: "DeepSeek"},
		{name: "deepseek explicit 443", baseURL: "https://api.deepseek.com:443/v1", wantMatch: true, wantID: IDDeepSeek, wantBalance: true, wantSourceLabel: "DeepSeek"},
		{name: "openrouter v1", baseURL: "https://openrouter.ai/api/v1", wantMatch: true, wantID: IDOpenRouter, wantBalance: true, wantSourceLabel: "OpenRouter"},
		{name: "openrouter anthropic", baseURL: "https://openrouter.ai/api", wantMatch: true, wantID: IDOpenRouter, wantBalance: true, wantSourceLabel: "OpenRouter"},
		{name: "reject plaintext http", baseURL: "http://api.deepseek.com/v1", wantMatch: false},
		{name: "reject lookalike suffix", baseURL: "https://api.deepseek.com.evil.test/v1", wantMatch: false},
		{name: "reject subdomain prefix", baseURL: "https://evil-api.deepseek.com/v1", wantMatch: false},
		{name: "reject userinfo", baseURL: "https://user:pass@openrouter.ai/api/v1", wantMatch: false},
		{name: "reject non-443 port", baseURL: "https://openrouter.ai:8443/api/v1", wantMatch: false},
		{name: "reject empty", baseURL: "   ", wantMatch: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			spec, ok := RecognizeEndpoint(tc.baseURL)
			if ok != tc.wantMatch {
				t.Fatalf("RecognizeEndpoint(%q) ok = %v, want %v (spec=%+v)", tc.baseURL, ok, tc.wantMatch, spec)
			}
			if !tc.wantMatch {
				return
			}
			if spec.ID != tc.wantID || spec.SupportsBalance != tc.wantBalance || spec.SuggestedSource != tc.wantSourceLabel {
				t.Fatalf("RecognizeEndpoint(%q) = %+v, want id=%q balance=%v source=%q", tc.baseURL, spec, tc.wantID, tc.wantBalance, tc.wantSourceLabel)
			}
		})
	}
}
