package pricing

import (
	"strings"
	"testing"
	"time"
)

func TestCatalogMatchMetadata(t *testing.T) {
	t.Parallel()
	catalog := NewCatalog([]UpstreamModel{
		{ID: "openai/gpt-5", Author: "openai", ContextLength: 400_000},
		{ID: "anthropic/claude-sonnet-4.5", CanonicalSlug: "anthropic/claude-4.5-sonnet-20250929", Author: "anthropic", ContextLength: 1_000_000},
		{ID: "openai/gpt-5.4-mini", Author: "openai", ContextLength: 400_000},
		{ID: "openai/gpt-5.1", Author: "openai", ContextLength: 400_000},
		{ID: "vendor/model", Author: "vendor", ContextLength: 128_000},
		{ID: "vendor/model-high", Author: "vendor", ContextLength: 256_000},
		{ID: "vendor/model-thinking-v2", CanonicalSlug: "vendor/model-thinking", Author: "vendor", ContextLength: 196_000},
		{ID: "a-vendor/shared-model", Author: "a-vendor", ContextLength: 64_000},
		{ID: "z-vendor/shared-model", Author: "z-vendor", ContextLength: 200_000},
		{ID: "vendor/online", Author: "vendor", ContextLength: 32_000},
	}, time.Now())

	cases := []struct {
		identity string
		wantID   string
	}{
		{"openai/gpt-5", "openai/gpt-5"},
		{"gpt-5", "openai/gpt-5"},
		{"gpt-5:free", "openai/gpt-5"},
		{"gpt-5:online", "openai/gpt-5"},
		{"gpt-5-high:online", "openai/gpt-5"},
		{"openai/gpt-5:free", "openai/gpt-5"},
		{"openai/gpt-5:online", "openai/gpt-5"},
		{"relay/gpt-5:online", "openai/gpt-5"},
		{"relay/gpt-5-high:online", "openai/gpt-5"},
		{"openai:gpt-5", "openai/gpt-5"},
		{"openai:gpt-5-high", "openai/gpt-5"},
		{"relay:gpt-5:online", "openai/gpt-5"},
		{"relay:gpt-5-high:online", "openai/gpt-5"},
		{"gpt-5-high:free", "openai/gpt-5"},
		{"relay/claude-sonnet-4-5-high", "anthropic/claude-sonnet-4.5"},
		{"claude-sonnet-4-5-thinking", "anthropic/claude-sonnet-4.5"},
		{"gpt-5.4-mini-xhigh", "openai/gpt-5.4-mini"},
		{"GPT-5.4-MINI-LOW", "openai/gpt-5.4-mini"},
		{"model-high", "vendor/model-high"},
		{"relay/model-high", "vendor/model-high"},
		{"model-thinking", "vendor/model-thinking-v2"},
		{"vendor/model-thinking", "vendor/model-thinking-v2"},
		{"vendor/model-thinking:online", "vendor/model-thinking-v2"},
		{"openai:model-thinking", "vendor/model-thinking-v2"},
		{"relay:online", "vendor/online"},
		{"relay/z-vendor/shared-model", "z-vendor/shared-model"},
	}
	for _, tc := range cases {
		got, ok := catalog.MatchMetadata(tc.identity)
		if !ok || got.ID != tc.wantID {
			t.Fatalf("MatchMetadata(%q) = (%q, %v), want (%q, true)", tc.identity, got.ID, ok, tc.wantID)
		}
	}

	// Billing MatchModel remains strict on tags and reasoning suffixes.
	for _, strictMiss := range []string{"gpt-5:free", "relay/claude-sonnet-4-5-high", "gpt-5.4-mini-xhigh"} {
		if match, ok := catalog.MatchModel(strictMiss); ok {
			t.Fatalf("billing MatchModel(%q) unexpectedly matched %q", strictMiss, match.Model.ID)
		}
	}

	// Read-only metadata lookup never strips multiple suffixes or guesses versions.
	for _, miss := range []string{"", "   ", "model-low-high", "gpt-5.10", "totally-unknown"} {
		if got, ok := catalog.MatchMetadata(miss); ok {
			t.Fatalf("MatchMetadata(%q) unexpectedly matched %q", miss, got.ID)
		}
	}
}

// A suggestion may only be the requested model under another spelling. A listed
// name that would have to gain a version or a family qualifier is a different
// model, and offering it is how a lookalike became the price source of a model
// that OpenRouter does not list under that name at all.
func TestSuggestKeepsIdentity(t *testing.T) {
	t.Parallel()
	catalog := NewCatalog([]UpstreamModel{
		{ID: "deepseek/deepseek-v4-flash", Author: "deepseek"},
		{ID: "deepseek/deepseek-v4-flash-0731", Author: "deepseek"},
		{ID: "deepseek/deepseek-v4.1-flash", Author: "deepseek"},
		{ID: "deepseek/deepseek-v4.1-flash-1017", Author: "deepseek"},
		{ID: "deepseek/deepseek-chat", Author: "deepseek"},
		{ID: "deepseek/deepseek-r1-0528", Author: "deepseek"},
		{ID: "~deepseek/deepseek-flash-latest", Author: "deepseek"},
		{ID: "openai/gpt-5.4", Author: "openai"},
		{ID: "openai/gpt-5.4-mini", Author: "openai"},
		{ID: "openai/gpt-5.1-mini", Author: "openai"},
	}, time.Now())

	cases := []struct {
		model string
		want  []string
	}{
		// No version to inherit: only the unversioned listing qualifies.
		{"deepseek-flash", []string{"~deepseek/deepseek-flash-latest"}},
		// A version never changes, and a dated release of the same version still does.
		{"deepseek-v4.1-flash", []string{"deepseek/deepseek-v4.1-flash", "deepseek/deepseek-v4.1-flash-1017"}},
		{"deepseek-v4-flash", []string{"deepseek/deepseek-v4-flash", "deepseek/deepseek-v4-flash-0731"}},
		// A family qualifier is identity, not decoration.
		{"deepseek-chat-high", []string{"deepseek/deepseek-chat"}},
		// Effort decorations still resolve to their base model — and only to it: the
		// non-mini model next to it is a different variant, not a spelling of this one.
		{"gpt-5.4-mini-high", []string{"openai/gpt-5.4-mini"}},
	}
	for _, tc := range cases {
		var got []string
		for _, model := range catalog.Suggest(tc.model, 5) {
			got = append(got, model.ID)
		}
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Fatalf("Suggest(%q) = %v, want %v", tc.model, got, tc.want)
		}
	}
	for _, similar := range []string{"deepseek", "deepseek-flash-high"} {
		for _, model := range catalog.Suggest(similar, 5) {
			if model.ID != "~deepseek/deepseek-flash-latest" {
				t.Fatalf("Suggest(%q) offered the lookalike %q", similar, model.ID)
			}
		}
	}
}

func TestModelVersion(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"deepseek-v4.1-flash":             "4.1",
		"deepseek-v4-flash":               "4",
		"gpt-5.4-mini-high":               "5.4",
		"claude-3-5-sonnet":               "3.5",
		"claude-3-7-sonnet":               "3.7",
		"claude-sonnet-4.5":               "4.5",
		"qwen3.8-max-0902":                "3.8",
		"deepseek/deepseek-v4-flash":      "4",
		"gpt-4o-2024-11-20":               "4",
		"~deepseek/deepseek-flash-latest": "",
	}
	for name, want := range cases {
		if got := modelVersion(name); got != want {
			t.Fatalf("modelVersion(%q) = %q, want %q", name, got, want)
		}
	}
}
