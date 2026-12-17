package quota

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
)

func pluginTestItems() []management.PluginItem {
	return []management.PluginItem{
		{ID: "fixture-limiter", Registered: true, Enabled: true, SupportsQuota: true, QuotaProvider: "codebuddy"},
		{ID: "fixture-meter", Registered: true, Enabled: true, SupportsQuota: true, QuotaProvider: "metered"},
		{ID: "fixture-logger", Registered: true, Enabled: true},
	}
}

// Built-ins listed in builtInQuotaProviders win even when a plugin also advertises
// quota for the same provider. Copilot is deliberately outside that map so a
// plugin-hosted Copilot credential keeps using CPA's plugin quota path instead of
// downloading GitHub OAuth tokens.
func TestIsPluginQuotaFilePrefersBuiltIn(t *testing.T) {
	t.Parallel()
	for _, builtIn := range []management.AuthFile{
		{Type: "codex", Provider: "codex", SupportsQuota: true, QuotaProvider: "codex"},
		{Type: "meta", Provider: "meta", SupportsQuota: true, QuotaProvider: "meta"},
	} {
		if IsPluginQuotaFile(builtIn) {
			t.Fatalf("IsPluginQuotaFile(%s) = true, want false", builtIn.Type)
		}
	}
	for _, plugin := range []management.AuthFile{
		{Type: "codebuddy", Provider: "codebuddy", SupportsQuota: true, QuotaProvider: "codebuddy"},
		{Type: "custom-copilot", Provider: "custom-copilot", SupportsQuota: true, QuotaProvider: "custom-copilot"},
		{Type: "copilot", Provider: "copilot", SupportsQuota: true, QuotaProvider: "copilot"},
		{Type: "copilot", Provider: "copilot", QuotaPluginID: "copilot-quota-plugin"},
	} {
		if !IsPluginQuotaFile(plugin) {
			t.Fatalf("IsPluginQuotaFile(%+v) = false, want true", plugin)
		}
	}
	for _, plain := range []management.AuthFile{
		{Type: "codebuddy", Provider: "codebuddy"},
		{Type: "copilot", Provider: "copilot"},
		{Type: "copilot", Provider: "copilot", SupportsQuota: true},
		{Type: "copilot", Provider: "copilot", QuotaProbe: json.RawMessage(`{"kind":"declarative"}`)},
		{Type: "copilot", Provider: "copilot", SupportsQuota: true, QuotaProbe: json.RawMessage(`{"kind":"declarative"}`)},
	} {
		if IsPluginQuotaFile(plain) {
			t.Fatalf("IsPluginQuotaFile(%+v) without executable plugin target = true, want false", plain)
		}
	}
	probe := management.AuthFile{Type: "codebuddy", QuotaProbe: json.RawMessage(`{"kind":"declarative"}`)}
	if !IsPluginQuotaFile(probe) {
		t.Fatal("IsPluginQuotaFile(probe) = false, want true")
	}
}

func TestPluginHostedCopilotUsesPluginQuotaWithoutDownload(t *testing.T) {
	t.Parallel()
	file := management.AuthFile{
		AuthIndex:     "copilot-plugin-idx",
		Name:          "copilot-plugin.json",
		Type:          "copilot",
		Provider:      "copilot",
		RuntimeOnly:   true,
		SupportsQuota: true,
		QuotaPluginID: "copilot-quota-plugin",
	}
	if !CapabilitiesForFile(file).RefreshSupported {
		t.Fatal("plugin-hosted runtime-only Copilot credential must support refresh")
	}
	if !IsAutoRefreshFile(file) {
		t.Fatal("plugin-hosted Copilot credential must remain eligible for auto-refresh")
	}
	var pluginCalled bool
	client := &storedQuotaClient{
		files: []management.AuthFile{file},
		download: func(context.Context, string) ([]byte, management.ResponseMeta, error) {
			t.Fatal("plugin-hosted Copilot must not download stored credential file")
			return nil, management.ResponseMeta{}, nil
		},
	}
	client.pluginQuotaFn = func(_ context.Context, pluginID, authIndex string) (json.RawMessage, error) {
		pluginCalled = true
		if pluginID != "copilot-quota-plugin" || authIndex != file.AuthIndex {
			t.Fatalf("unexpected plugin target: %q %q", pluginID, authIndex)
		}
		return json.RawMessage(`{"groups":[{"displayName":"Copilot","buckets":[{"bucketId":"premium","displayName":"Premium","window":"monthly","remainingFraction":0}]}]}`), nil
	}
	client.apiCallFunc = func(context.Context, management.ApiCallRequest) (management.ApiCallResponse, error) {
		t.Fatal("plugin-hosted Copilot must not call GitHub directly")
		return management.ApiCallResponse{}, nil
	}
	reading, err := NewService(client).RefreshCredentialQuota(t.Context(), file, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !pluginCalled || reading.Status != "exhausted" || len(reading.Windows) != 1 {
		t.Fatalf("unexpected plugin-hosted Copilot reading: pluginCalled=%t reading=%+v", pluginCalled, reading)
	}

	// Copilot credentials with QuotaPluginID always stay strictly on the plugin
	// path (never falling back to DownloadAuthFile). Credentials carrying only a
	// QuotaProvider hint query CPA's plugin catalog:
	//   - matching registered quota plugin -> plugin endpoint (0 downloads);
	//   - clean catalog miss (even with QuotaProbe) -> audited built-in Copilot
	//     reader on manual refresh, while automatic refresh refuses (0 downloads);
	//   - transient Plugins(ctx) error -> fail closed (0 downloads).
	for _, tc := range []struct {
		name           string
		file           management.AuthFile
		plugins        []management.PluginItem
		pluginsErr     error
		pluginErr      error
		wantStatus     string
		wantAuto       bool
		wantDownloaded bool
	}{
		{
			name:       "provider-advertised stored file resolves matching plugin without download",
			file:       management.AuthFile{AuthIndex: "copilot-p1", Name: "copilot.json", Type: "copilot", Provider: "copilot", SupportsQuota: true, QuotaProvider: "copilot"},
			plugins:    []management.PluginItem{{ID: "copilot-plugin", Registered: true, SupportsQuota: true, QuotaProvider: "copilot"}},
			wantStatus: "exhausted",
			wantAuto:   true,
		},
		{
			name:           "unmatched quota_provider hint falls back to built-in reader on manual refresh only",
			file:           management.AuthFile{AuthIndex: "copilot-p2", Name: "copilot.json", Type: "copilot", Provider: "copilot", SupportsQuota: true, QuotaProvider: "copilot", QuotaProbe: json.RawMessage(`{"kind":"declarative"}`)},
			plugins:        nil,
			wantStatus:     "healthy",
			wantAuto:       false,
			wantDownloaded: true,
		},
		{
			name:       "transient plugin catalog error fails closed without download",
			file:       management.AuthFile{AuthIndex: "copilot-p2-err", Name: "copilot.json", Type: "copilot", Provider: "copilot", SupportsQuota: true, QuotaProvider: "copilot"},
			pluginsErr: errors.New(`CPA HTTP 500: {"internal_path":"/srv/private/plugins/config.yaml"}`),
			wantStatus: "error",
			wantAuto:   false,
		},
		{
			name:       "id-only stored file uses plugin endpoint",
			file:       management.AuthFile{AuthIndex: "copilot-p3", Name: "copilot.json", Type: "copilot", Provider: "copilot", QuotaPluginID: "copilot-quota"},
			wantStatus: "exhausted",
			wantAuto:   true,
		},
		{
			name:       "id-only stored file plugin error never falls back to download",
			file:       management.AuthFile{AuthIndex: "copilot-p4", Name: "copilot.json", Type: "copilot", Provider: "copilot", QuotaPluginID: "copilot-quota"},
			pluginErr:  errors.New("plugin unavailable"),
			wantStatus: "error",
			wantAuto:   true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			downloaded := false
			c := &storedQuotaClient{
				files: []management.AuthFile{tc.file},
				download: func(context.Context, string) ([]byte, management.ResponseMeta, error) {
					if !tc.wantDownloaded {
						t.Fatal("Copilot credential on plugin route or transient error must never download stored OAuth token")
					}
					downloaded = true
					return []byte(`{"type":"copilot","refresh_token":"private-github"}`), management.ResponseMeta{}, nil
				},
			}
			c.pluginsFunc = func(context.Context) ([]management.PluginItem, error) {
				if tc.pluginsErr != nil {
					return nil, tc.pluginsErr
				}
				return tc.plugins, nil
			}
			c.pluginQuotaFn = func(context.Context, string, string) (json.RawMessage, error) {
				if tc.pluginErr != nil {
					return nil, tc.pluginErr
				}
				return json.RawMessage(`{"groups":[{"displayName":"Copilot","buckets":[{"bucketId":"premium","displayName":"Premium","window":"monthly","remainingFraction":0}]}]}`), nil
			}
			c.apiCallFunc = func(context.Context, management.ApiCallRequest) (management.ApiCallResponse, error) {
				if !tc.wantDownloaded {
					t.Fatal("plugin-routed Copilot credential must never call GitHub directly")
				}
				return management.ApiCallResponse{
					StatusCode: 200,
					Body:       json.RawMessage(`{"quota_snapshots":{"premium_interactions":{"percent_remaining":80}}}`),
				}, nil
			}
			route := ResolvePluginQuotaRoute(t.Context(), c.Plugins, tc.file)
			if tc.pluginsErr != nil {
				if route.Err == nil || !errors.Is(route.Err, tc.pluginsErr) {
					t.Fatalf("expected wrapped plugin catalog cause, got route=%+v", route)
				}
				if route.Err.Error() != "failed to verify plugin quota route" {
					t.Fatalf("expected sanitized public route error, got %q", route.Err.Error())
				}
			}
			if gotAuto := IsAutoRefreshForRoute(tc.file, route); gotAuto != tc.wantAuto {
				t.Fatalf("IsAutoRefreshForRoute = %t, want %t (route=%+v)", gotAuto, tc.wantAuto, route)
			}
			got, err := NewService(c).RefreshCredentialQuota(t.Context(), tc.file, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != tc.wantStatus || downloaded != tc.wantDownloaded {
				t.Fatalf("status=%q downloaded=%t, want status=%q downloaded=%t (reading=%+v)", got.Status, downloaded, tc.wantStatus, tc.wantDownloaded, got)
			}
			if tc.pluginsErr != nil && (got.Error != "failed to verify plugin quota route" || strings.Contains(got.Error, "/srv/private/plugins")) {
				t.Fatalf("plugin catalog failure leaked raw diagnostics into reading.Error: %q", got.Error)
			}
		})
	}

	// Bare SupportsQuota=true or declarative-only QuotaProbe on Copilot (without
	// QuotaProvider or QuotaPluginID) stays on the audited built-in Copilot
	// reader and remains excluded from automatic refreshes.
	for _, tc := range []struct {
		name string
		file management.AuthFile
	}{
		{
			name: "bare supports_quota copilot preserves built-in reader",
			file: management.AuthFile{AuthIndex: "copilot-bare", Name: "copilot.json", Type: "copilot", Provider: "copilot", SupportsQuota: true},
		},
		{
			name: "probe-only copilot preserves built-in reader and disables auto-refresh",
			file: management.AuthFile{AuthIndex: "copilot-probe-only", Name: "copilot.json", Type: "copilot", Provider: "copilot", SupportsQuota: true, QuotaProbe: json.RawMessage(`{"kind":"declarative"}`)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if IsPluginQuotaFile(tc.file) {
				t.Fatal("Copilot file without executable plugin route must not be classified as plugin quota")
			}
			if IsAutoRefreshFile(tc.file) {
				t.Fatal("built-in Copilot file must remain excluded from auto-refresh")
			}
			downloaded := false
			c := &storedQuotaClient{
				files: []management.AuthFile{tc.file},
				download: func(context.Context, string) ([]byte, management.ResponseMeta, error) {
					downloaded = true
					return []byte(`{"type":"copilot","refresh_token":"private-github"}`), management.ResponseMeta{}, nil
				},
			}
			c.apiCallFunc = func(context.Context, management.ApiCallRequest) (management.ApiCallResponse, error) {
				return management.ApiCallResponse{
					StatusCode: 200,
					Body:       json.RawMessage(`{"quota_snapshots":{"premium_interactions":{"percent_remaining":75}}}`),
				}, nil
			}
			got, err := NewService(c).RefreshCredentialQuota(t.Context(), tc.file, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !downloaded || got.Status != "healthy" || len(got.Windows) != 1 || got.Windows[0].ID != "copilot_premium" {
				t.Fatalf("expected built-in Copilot read to succeed, downloaded=%t reading=%+v", downloaded, got)
			}
			if HasRestoredCapacity(got, got.ObservedAtMS) {
				t.Fatal("display-only built-in Copilot Premium window must not claim restored capacity")
			}
		})
	}

	// Multi-group plugin-hosted Copilot credentials evaluate pools independently:
	// exhausting Group A while Group B stays at 80% reports warning with only
	// Group A in ExhaustedPools and allows capacity-based cooldown recovery.
	t.Run("multi-group plugin copilot uses independent pools", func(t *testing.T) {
		pluginFile := management.AuthFile{
			AuthIndex:     "copilot-multi-pool",
			Name:          "copilot-plugin.json",
			Type:          "copilot",
			Provider:      "copilot",
			SupportsQuota: true,
			QuotaPluginID: "copilot-quota-plugin",
		}
		c := &storedQuotaClient{
			files: []management.AuthFile{pluginFile},
			download: func(context.Context, string) ([]byte, management.ResponseMeta, error) {
				t.Fatal("plugin-hosted Copilot must not download stored credential file")
				return nil, management.ResponseMeta{}, nil
			},
		}
		c.pluginQuotaFn = func(context.Context, string, string) (json.RawMessage, error) {
			return json.RawMessage(`{"groups":[
				{"displayName":"Group A","buckets":[{"bucketId":"a_monthly","displayName":"Monthly","window":"monthly","remainingFraction":0}]},
				{"displayName":"Group B","buckets":[{"bucketId":"b_monthly","displayName":"Monthly","window":"monthly","remainingFraction":0.8}]}
			]}`), nil
		}
		got, err := NewService(c).RefreshCredentialQuota(t.Context(), pluginFile, nil)
		if err != nil {
			t.Fatal(err)
		}
		if policy := ResolveQuotaEvaluationPolicy(got); policy.Mode != QuotaPoolModeIndependentPools {
			t.Fatalf("ResolveQuotaEvaluationPolicy(plugin copilot).Mode = %q, want %q", policy.Mode, QuotaPoolModeIndependentPools)
		}
		if got.Status != "warning" {
			t.Fatalf("status = %q, want warning when Group A is 0%% and Group B is 80%% (reading=%+v)", got.Status, got)
		}
		if len(got.ExhaustedPools) != 1 || got.ExhaustedPools[0] != "Group A" {
			t.Fatalf("exhausted_pools = %v, want [Group A]", got.ExhaustedPools)
		}
		if !HasRestoredCapacity(got, got.ObservedAtMS) {
			t.Fatal("HasRestoredCapacity = false, want true while Group B still states positive capacity")
		}
	})

	// Raw plugin group names containing display separators (such as " · ") must
	// remain distinct pools on both live reads and JSON snapshot round-trips.
	t.Run("plugin groups sharing separator prefix stay distinct across snapshot round-trip", func(t *testing.T) {
		pluginFile := management.AuthFile{
			AuthIndex:     "copilot-sep-pools",
			Name:          "copilot-plugin.json",
			Type:          "copilot",
			Provider:      "copilot",
			SupportsQuota: true,
			QuotaPluginID: "copilot-quota-plugin",
		}
		c := &storedQuotaClient{files: []management.AuthFile{pluginFile}}
		c.pluginQuotaFn = func(context.Context, string, string) (json.RawMessage, error) {
			return json.RawMessage(`{"groups":[
				{"displayName":"Alpha · Fast","buckets":[{"bucketId":"fast_monthly","displayName":"Monthly","window":"monthly","remainingFraction":0}]},
				{"displayName":"Alpha · Slow","buckets":[{"bucketId":"slow_monthly","displayName":"Monthly","window":"monthly","remainingFraction":0.8}]}
			]}`), nil
		}
		live, err := NewService(c).RefreshCredentialQuota(t.Context(), pluginFile, nil)
		if err != nil {
			t.Fatal(err)
		}
		if live.Status != "warning" || len(live.ExhaustedPools) != 1 || live.ExhaustedPools[0] != "Alpha · Fast" {
			t.Fatalf("live reading merged separator-prefixed groups: status=%q exhausted=%v windows=%+v", live.Status, live.ExhaustedPools, live.Windows)
		}
		if !HasRestoredCapacity(live, live.ObservedAtMS) {
			t.Fatal("live reading must report restored capacity while Alpha · Slow is at 80%")
		}

		// Simulate SQLite windows_json round-trip and re-evaluation.
		encodedWindows, err := json.Marshal(live.Windows)
		if err != nil {
			t.Fatal(err)
		}
		var restoredWindows []QuotaWindow
		if err := json.Unmarshal(encodedWindows, &restoredWindows); err != nil {
			t.Fatal(err)
		}
		reloaded := &NormalizedQuota{
			AuthIndex:    live.AuthIndex,
			Provider:     "copilot",
			ObservedAtMS: live.ObservedAtMS,
			Windows:      restoredWindows,
		}
		EvaluateStatusAndRecommendation(reloaded, live.ObservedAtMS)
		if reloaded.Status != "warning" || len(reloaded.ExhaustedPools) != 1 || reloaded.ExhaustedPools[0] != "Alpha · Fast" {
			t.Fatalf("snapshot round-trip merged separator-prefixed groups: status=%q exhausted=%v windows=%+v", reloaded.Status, reloaded.ExhaustedPools, reloaded.Windows)
		}
		if !HasRestoredCapacity(reloaded, reloaded.ObservedAtMS) {
			t.Fatal("reloaded reading must still report restored capacity while Alpha · Slow is at 80%")
		}
	})

	// Distinct upstream groups whose names collide after TrimSpace and case-folding
	// (e.g. "Pro" and " pro ") must stay separate pools on both live reads and
	// JSON snapshot round-trips rather than collapsing into one exhausted pool.
	t.Run("colliding normalized plugin group names stay distinct across snapshot round-trip", func(t *testing.T) {
		pluginFile := management.AuthFile{
			AuthIndex:     "copilot-colliding-groups",
			Name:          "copilot-plugin.json",
			Type:          "copilot",
			Provider:      "copilot",
			SupportsQuota: true,
			QuotaPluginID: "copilot-quota-plugin",
		}
		c := &storedQuotaClient{files: []management.AuthFile{pluginFile}}
		c.pluginQuotaFn = func(context.Context, string, string) (json.RawMessage, error) {
			return json.RawMessage(`{"groups":[
				{"displayName":"Pro","buckets":[{"bucketId":"m1","displayName":"Monthly","window":"monthly","remainingFraction":0}]},
				{"displayName":" pro ","buckets":[{"bucketId":"m2","displayName":"Monthly","window":"monthly","remainingFraction":0.8}]}
			]}`), nil
		}
		live, err := NewService(c).RefreshCredentialQuota(t.Context(), pluginFile, nil)
		if err != nil {
			t.Fatal(err)
		}
		if live.Status != "warning" || len(live.ExhaustedPools) != 1 || live.ExhaustedPools[0] != "Pro" {
			t.Fatalf("colliding plugin groups merged on live read: status=%q exhausted=%v windows=%+v", live.Status, live.ExhaustedPools, live.Windows)
		}
		if !HasRestoredCapacity(live, live.ObservedAtMS) {
			t.Fatal("live reading must report restored capacity while second Pro group is at 80%")
		}
		encodedWindows, err := json.Marshal(live.Windows)
		if err != nil {
			t.Fatal(err)
		}
		var restoredWindows []QuotaWindow
		if err := json.Unmarshal(encodedWindows, &restoredWindows); err != nil {
			t.Fatal(err)
		}
		reloaded := &NormalizedQuota{
			AuthIndex:    live.AuthIndex,
			Provider:     "copilot",
			ObservedAtMS: live.ObservedAtMS,
			Windows:      restoredWindows,
		}
		EvaluateStatusAndRecommendation(reloaded, live.ObservedAtMS)
		if reloaded.Status != "warning" || len(reloaded.ExhaustedPools) != 1 || reloaded.ExhaustedPools[0] != "Pro" {
			t.Fatalf("colliding plugin groups merged after snapshot round-trip: status=%q exhausted=%v windows=%+v", reloaded.Status, reloaded.ExhaustedPools, reloaded.Windows)
		}
		if !HasRestoredCapacity(reloaded, reloaded.ObservedAtMS) {
			t.Fatal("reloaded reading must still report restored capacity while second Pro group is at 80%")
		}
	})

	// Whitespace-only colliding groups beside a literal "#2" group must normalize
	// candidate suffix keys before checking reservations so they never collide.
	t.Run("whitespace colliding groups avoid literal reserved suffix #2", func(t *testing.T) {
		pluginFile := management.AuthFile{
			AuthIndex:     "copilot-ws-groups",
			Name:          "copilot-plugin.json",
			Type:          "copilot",
			Provider:      "copilot",
			SupportsQuota: true,
			QuotaPluginID: "copilot-quota-plugin",
		}
		c := &storedQuotaClient{files: []management.AuthFile{pluginFile}}
		c.pluginQuotaFn = func(context.Context, string, string) (json.RawMessage, error) {
			return json.RawMessage(`{"groups":[
				{"displayName":" ","buckets":[{"bucketId":"w1","displayName":"Monthly","window":"monthly","remainingFraction":0}]},
				{"displayName":"  ","buckets":[{"bucketId":"w2","displayName":"Monthly","window":"monthly","remainingFraction":0.8}]},
				{"displayName":"#2","buckets":[{"bucketId":"w3","displayName":"Monthly","window":"monthly","remainingFraction":0.6}]}
			]}`), nil
		}
		live, err := NewService(c).RefreshCredentialQuota(t.Context(), pluginFile, nil)
		if err != nil {
			t.Fatal(err)
		}
		eval := EvaluateWindowPools(live)
		if len(eval.Pools) != 3 || eval.IsAllExhausted || !eval.IsPartiallyExhausted || len(eval.ExhaustedPools) != 1 || !eval.HasCapacity {
			t.Fatalf("expected 3 distinct pools with only first exhausted, got eval=%+v windows=%+v", eval, live.Windows)
		}
		if live.Status != "warning" {
			t.Fatalf("status=%q, want warning", live.Status)
		}

		// Repeated collisions with the same base advance suffixes sequentially (#2, #3, #4).
		c.pluginQuotaFn = func(context.Context, string, string) (json.RawMessage, error) {
			return json.RawMessage(`{"groups":[
				{"displayName":"Pro","buckets":[{"bucketId":"p1","displayName":"Monthly","window":"monthly","remainingFraction":0}]},
				{"displayName":" pro ","buckets":[{"bucketId":"p2","displayName":"Monthly","window":"monthly","remainingFraction":0.5}]},
				{"displayName":"PRO","buckets":[{"bucketId":"p3","displayName":"Monthly","window":"monthly","remainingFraction":0.6}]},
				{"displayName":"pro","buckets":[{"bucketId":"p4","displayName":"Monthly","window":"monthly","remainingFraction":0.7}]}
			]}`), nil
		}
		multi, err := NewService(c).RefreshCredentialQuota(t.Context(), pluginFile, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(multi.Windows) != 4 || multi.Windows[0].Group != "Pro" || multi.Windows[1].Group != "pro #2" || multi.Windows[2].Group != "PRO #3" || multi.Windows[3].Group != "pro #4" {
			t.Fatalf("expected sequential disambiguation suffixes, got %+v", multi.Windows)
		}
	})

	// A single whitespace-only group name must still receive a non-empty pool key
	// so its multiple windows remain in one pool instead of splitting by label,
	// while avoiding any literal "#1" group name in the same payload.
	t.Run("single whitespace-only group stays one pool and avoids literal #1", func(t *testing.T) {
		pluginFile := management.AuthFile{
			AuthIndex:     "copilot-single-ws-group",
			Name:          "copilot-plugin.json",
			Type:          "copilot",
			Provider:      "copilot",
			SupportsQuota: true,
			QuotaPluginID: "copilot-quota-plugin",
		}
		c := &storedQuotaClient{files: []management.AuthFile{pluginFile}}
		c.pluginQuotaFn = func(context.Context, string, string) (json.RawMessage, error) {
			return json.RawMessage(`{"groups":[
				{"displayName":" ","buckets":[
					{"bucketId":"d","displayName":"Daily","window":"daily","remainingFraction":0},
					{"bucketId":"w","displayName":"Weekly","window":"weekly","remainingFraction":0.8}
				]}
			]}`), nil
		}
		live, err := NewService(c).RefreshCredentialQuota(t.Context(), pluginFile, nil)
		if err != nil {
			t.Fatal(err)
		}
		eval := EvaluateWindowPools(live)
		if len(eval.Pools) != 1 || !eval.IsAllExhausted || eval.HasCapacity || live.Status != "exhausted" {
			t.Fatalf("single whitespace group with daily=0%% and weekly=80%% must stay one exhausted pool, got status=%q eval=%+v windows=%+v", live.Status, eval, live.Windows)
		}

		// When a literal "#1" group is also present, the whitespace-only group skips "#1".
		c.pluginQuotaFn = func(context.Context, string, string) (json.RawMessage, error) {
			return json.RawMessage(`{"groups":[
				{"displayName":" ","buckets":[{"bucketId":"w1","displayName":"Monthly","window":"monthly","remainingFraction":0}]},
				{"displayName":"#1","buckets":[{"bucketId":"w2","displayName":"Monthly","window":"monthly","remainingFraction":0.7}]}
			]}`), nil
		}
		withLiteral, err := NewService(c).RefreshCredentialQuota(t.Context(), pluginFile, nil)
		if err != nil {
			t.Fatal(err)
		}
		evalWithLiteral := EvaluateWindowPools(withLiteral)
		if len(evalWithLiteral.Pools) != 2 || evalWithLiteral.IsAllExhausted || !evalWithLiteral.IsPartiallyExhausted || !evalWithLiteral.HasCapacity || withLiteral.Status != "warning" {
			t.Fatalf("whitespace group beside literal #1 must stay 2 distinct pools, got status=%q eval=%+v windows=%+v", withLiteral.Status, evalWithLiteral, withLiteral.Windows)
		}
	})

	// Cooled-down plugin credentials report Unavailable == true in CPA's listing
	// and must still keep valid plugin quota readings instead of failing verify.
	t.Run("cooled-down unavailable plugin credential preserves quota reading", func(t *testing.T) {
		pluginFile := management.AuthFile{
			AuthIndex:     "copilot-cooled-down",
			Name:          "copilot-plugin.json",
			Type:          "copilot",
			Provider:      "copilot",
			Label:         "octoalice",
			Unavailable:   true,
			SupportsQuota: true,
			QuotaPluginID: "copilot-quota-plugin",
		}
		c := &storedQuotaClient{files: []management.AuthFile{pluginFile}}
		c.pluginQuotaFn = func(context.Context, string, string) (json.RawMessage, error) {
			return json.RawMessage(`{"groups":[{"displayName":"Copilot","buckets":[{"bucketId":"premium","displayName":"Premium","window":"monthly","remainingFraction":0.75}]}],"subscription":{"plan":"Pro","tierName":"pro"}}`), nil
		}
		got, err := NewService(c).RefreshCredentialQuota(t.Context(), pluginFile, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != "healthy" || len(got.Windows) != 1 || got.Plan == nil || got.Plan.PlanLabel != "Pro" {
			t.Fatalf("cooled-down plugin credential dropped valid reading: %+v", got)
		}
	})

	// If CPA replaces or withdraws the plugin credential while fetchPluginQuota is
	// in flight, RefreshCredentialQuota must reject and withhold the reading.
	t.Run("plugin quota read rejects credential swapped during fetch", func(t *testing.T) {
		pluginFile := management.AuthFile{
			AuthIndex:     "copilot-swap-read",
			Name:          "copilot-plugin.json",
			Type:          "copilot",
			Provider:      "copilot",
			Label:         "octoalice",
			SupportsQuota: true,
			QuotaPluginID: "copilot-quota-plugin",
		}
		// Control case: live listing unchanged -> succeeds.
		controlClient := &storedQuotaClient{files: []management.AuthFile{pluginFile}}
		controlClient.pluginQuotaFn = func(context.Context, string, string) (json.RawMessage, error) {
			return json.RawMessage(`{"groups":[{"displayName":"Copilot","buckets":[{"bucketId":"premium","displayName":"Premium","window":"monthly","remainingFraction":0.7}]}]}`), nil
		}
		control, err := NewService(controlClient).RefreshCredentialQuota(t.Context(), pluginFile, nil)
		if err != nil || control.Status != "healthy" || len(control.Windows) != 1 {
			t.Fatalf("control plugin refresh failed: reading=%+v err=%v", control, err)
		}

		// Swapped case: live listing switches label to octobob during fetchPluginQuota -> withheld.
		liveFiles := []management.AuthFile{pluginFile}
		swappedClient := &storedQuotaClient{}
		swappedClient.authFilesFunc = func(context.Context) (management.AuthFilesResponse, error) {
			return management.AuthFilesResponse{Files: liveFiles}, nil
		}
		swappedClient.pluginQuotaFn = func(context.Context, string, string) (json.RawMessage, error) {
			replaced := pluginFile
			replaced.Label = "octobob"
			liveFiles = []management.AuthFile{replaced}
			return json.RawMessage(`{"groups":[{"displayName":"Copilot","buckets":[{"bucketId":"premium","displayName":"Premium","window":"monthly","remainingFraction":0.7}]}]}`), nil
		}
		swapped, err := NewService(swappedClient).RefreshCredentialQuota(t.Context(), pluginFile, control)
		if err != nil {
			t.Fatal(err)
		}
		if swapped.Status != "error" || len(swapped.Windows) != 0 || swapped.Plan != nil || !strings.Contains(swapped.Error, "plugin quota credential changed during refresh") {
			t.Fatalf("expected swapped plugin refresh to fail closed without windows/plan, got %+v", swapped)
		}
	})
}

func TestResolvePluginQuotaID(t *testing.T) {
	t.Parallel()
	plugins := pluginTestItems()

	for _, testCase := range []struct {
		name     string
		provider string
		plugins  []management.PluginItem
		want     string
		wantErr  bool
	}{
		{name: "quota provider", provider: "codebuddy", plugins: plugins, want: "fixture-limiter"},
		{name: "plugin id", provider: "fixture-limiter", plugins: plugins, want: "fixture-limiter"},
		{name: "case insensitive", provider: "CodeBuddy", plugins: plugins, want: "fixture-limiter"},
		{
			name:     "oauth provider",
			provider: "codebuddy-oauth",
			plugins:  []management.PluginItem{{ID: "fixture-oauth", Registered: true, SupportsQuota: true, OAuthProvider: "codebuddy-oauth"}},
			want:     "fixture-oauth",
		},
		{
			name:     "unmatched single candidate refused",
			provider: "something-else",
			plugins:  []management.PluginItem{{ID: "only-one", Registered: true, SupportsQuota: true, QuotaProvider: "other"}},
			wantErr:  true,
		},
		{name: "empty provider", provider: "", plugins: plugins, wantErr: true},
		{name: "no match", provider: "unknown-provider", plugins: plugins, wantErr: true},
		{name: "unregistered ignored", provider: "ghost", plugins: []management.PluginItem{{ID: "ghost", SupportsQuota: true, QuotaProvider: "ghost"}}, wantErr: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			got, err := resolvePluginQuotaID(testCase.plugins, testCase.provider)
			if testCase.wantErr && err == nil {
				t.Fatalf("resolvePluginQuotaID(%q) succeeded, want an error", testCase.provider)
			}
			if !testCase.wantErr && (err != nil || got != testCase.want) {
				t.Fatalf("resolvePluginQuotaID(%q) = %q, %v; want %q", testCase.provider, got, err, testCase.want)
			}
		})
	}
}

// Declarative quota_probe credentials have no v8 management route: the failure
// names the gap instead of fetching against the wrong endpoint.
func TestPluginQuotaTargetRefusesDeclarativeProbe(t *testing.T) {
	t.Parallel()
	svc := &mockCPAClient{}
	_, err := ResolvePluginQuotaTarget(context.Background(), svc.Plugins, management.AuthFile{
		AuthIndex:  "auth-probe",
		Type:       "codebuddy",
		QuotaProbe: json.RawMessage(`{"kind":"declarative"}`),
	})
	if err == nil || !strings.Contains(err.Error(), "quota probe") {
		t.Fatalf("ResolvePluginQuotaTarget(probe) = %v, want the probe-unsupported error", err)
	}
}

// CPA's quota_plugin_id is the plugin it actually routes quota to. A name match
// would pick fixture-limiter here, which CPA may have fused; the target follows
// CPA without listing plugins at all.
func TestPluginQuotaTargetPrefersCPASelection(t *testing.T) {
	t.Parallel()
	svc := &mockCPAClient{pluginsFunc: func(context.Context) ([]management.PluginItem, error) {
		t.Fatal("plugins listed although CPA named the quota plugin")
		return nil, nil
	}}
	got, err := ResolvePluginQuotaTarget(context.Background(), svc.Plugins, management.AuthFile{
		AuthIndex:     "auth-selected",
		Type:          "codebuddy",
		SupportsQuota: true,
		QuotaProvider: "codebuddy",
		QuotaPluginID: "fixture-healthy",
	})
	if err != nil || got != "fixture-healthy" {
		t.Fatalf("ResolvePluginQuotaTarget = %q, %v; want fixture-healthy", got, err)
	}
}

const pluginQuotaFixture = `{
	"groups": [{
		"displayName": "Code models",
		"buckets": [{"bucketId": "5h", "displayName": "5 hour", "window": "5h", "remainingFraction": 0.4}]
	}],
	"subscription": {"plan": "Team", "tierName": "team-tier", "tierId": "team"}
}`

// A full refresh through the plugin branch projects groups onto windows and the
// subscription onto a plan, and advertises refresh support.
func TestRefreshCredentialQuotaPluginBranch(t *testing.T) {
	t.Parallel()
	var calledPlugin, calledIndex string
	pluginFile := management.AuthFile{
		AuthIndex:     "auth-plugin-1",
		Name:          "codebuddy.json",
		Type:          "codebuddy",
		Provider:      "codebuddy",
		SupportsQuota: true,
		QuotaProvider: "codebuddy",
	}
	client := &mockCPAClient{
		authFilesFunc: func(ctx context.Context) (management.AuthFilesResponse, error) {
			return management.AuthFilesResponse{Files: []management.AuthFile{pluginFile}}, nil
		},
		pluginsFunc: func(ctx context.Context) ([]management.PluginItem, error) {
			return pluginTestItems(), nil
		},
		pluginQuotaFn: func(ctx context.Context, pluginID, authIndex string) (json.RawMessage, error) {
			calledPlugin, calledIndex = pluginID, authIndex
			return json.RawMessage(pluginQuotaFixture), nil
		},
	}

	result, err := NewService(client).RefreshCredentialQuota(context.Background(), pluginFile, nil)
	if err != nil {
		t.Fatalf("RefreshCredentialQuota error: %v", err)
	}
	if calledPlugin != "fixture-limiter" || calledIndex != "auth-plugin-1" {
		t.Fatalf("fetch = (%q, %q), want (fixture-limiter, auth-plugin-1)", calledPlugin, calledIndex)
	}
	if !result.Capabilities.RefreshSupported || result.Capabilities.ResetCreditSupported {
		t.Fatalf("capabilities = %+v, want refresh without reset credit", result.Capabilities)
	}
	if len(result.Windows) != 1 || result.Windows[0].UsedPercent == nil || *result.Windows[0].UsedPercent != 60 {
		t.Fatalf("windows = %+v, want one window at 60%% used", result.Windows)
	}
	if result.Plan == nil || result.Plan.PlanLabel != "Team" {
		t.Fatalf("plan = %+v, want the Team label", result.Plan)
	}
	if result.Status != "healthy" && result.Status != "warning" {
		t.Fatalf("status = %q, want a successful reading", result.Status)
	}
}

func TestWorkBuddyQuotaAvailability(t *testing.T) {
	t.Parallel()
	const total = `{"window":"Total credits","remainingFraction":0.129366106080207,"description":"100 / 773 credits left"}`
	const spentTotal = `{"window":"Total credits","remainingFraction":0}`
	const base = `{"window":"Credits","remainingFraction":0,"description":"0 / 500 credits left"}`
	const extra = `{"window":"Extra credits","remainingFraction":0.3663003663003663,"description":"100 / 273 credits left"}`
	const spentExtra = `{"window":"Extra credits","remainingFraction":0}`
	const prepaid = `{"window":"Prepaid credits","remainingFraction":1,"description":"25 / 1 credits left"}`
	for _, tt := range []struct {
		name, plugin, buckets, status string
		count                         int
		available                     bool
	}{
		{"extra remaining", "omc-workbuddy-oauth", base + "," + extra + "," + total, "warning", 3, true},
		{"fully spent", "omc-workbuddy-oauth", spentTotal + "," + base + "," + spentExtra, "exhausted", 3, false},
		{"single bucket", "omc-workbuddy-oauth", base, "exhausted", 1, false},
		{"prepaid fallback", "omc-workbuddy-oauth", spentTotal + "," + base + "," + spentExtra + "," + prepaid, "healthy", 4, true},
		{"unreadable prepaid cannot hide a spent total", "omc-workbuddy-oauth", spentTotal + "," + base + "," + spentExtra + `,{"window":"Prepaid credits"}`, "exhausted", 4, false},
		{"prepaid only", "omc-workbuddy-oauth", prepaid, "healthy", 1, true},
		{"unreadable total", "omc-workbuddy-oauth", base + "," + extra + `,{"window":"Total credits"}`, "idle", 3, false},
		{"missing total with breakdown", "omc-workbuddy-oauth", base + "," + extra, "idle", 2, false},
		{"different plugin with the same provider", "another-workbuddy", total + "," + base + "," + extra, "exhausted", 3, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			wbFile := management.AuthFile{
				AuthIndex: "workbuddy-index", Type: "workbuddy", QuotaPluginID: tt.plugin, SupportsQuota: true,
			}
			client := &mockCPAClient{
				authFilesFunc: func(context.Context) (management.AuthFilesResponse, error) {
					return management.AuthFilesResponse{Files: []management.AuthFile{wbFile}}, nil
				},
				pluginQuotaFn: func(_ context.Context, pluginID, _ string) (json.RawMessage, error) {
					if pluginID != tt.plugin {
						t.Fatalf("plugin = %q, want %q", pluginID, tt.plugin)
					}
					return json.RawMessage(`{"groups":[{"displayName":"WorkBuddy","buckets":[` + tt.buckets + `]}]}`), nil
				},
			}
			reading, err := NewService(client).RefreshCredentialQuota(context.Background(), wbFile, nil)
			if err != nil || reading == nil {
				t.Fatalf("refresh = %+v, %v", reading, err)
			}
			if capacity := HasRestoredCapacity(reading, reading.ObservedAtMS); reading.Status != tt.status || capacity != tt.available || len(reading.Windows) != tt.count {
				t.Fatalf("status = %q, capacity = %t, windows = %d; want %q, %t, %d", reading.Status, capacity, len(reading.Windows), tt.status, tt.available, tt.count)
			}
			if len(reading.ExhaustedPools) != 0 || reading.Capabilities.AutoPauseSupported {
				t.Fatalf("WorkBuddy quota changed model-pool or auto-pause state: %+v", reading)
			}
			if tt.available {
				reading.ActiveCooldown = &ActiveCooldown{IsActive: true}
				EvaluateStatusAndRecommendation(reading, reading.ObservedAtMS)
				if reading.Status != "cooldown" {
					t.Fatalf("quota overrode the active cooldown: %s", reading.Status)
				}
			}
		})
	}
}

// An unresolvable plugin reads as an error, never as an empty success.
func TestRefreshCredentialQuotaPluginUnresolvable(t *testing.T) {
	t.Parallel()
	client := &mockCPAClient{
		pluginsFunc: func(ctx context.Context) ([]management.PluginItem, error) {
			return nil, nil
		},
	}
	result, err := NewService(client).RefreshCredentialQuota(context.Background(), management.AuthFile{
		AuthIndex:     "auth-plugin-9",
		Type:          "codebuddy",
		SupportsQuota: true,
		QuotaProvider: "codebuddy",
	}, nil)
	if err != nil {
		t.Fatalf("RefreshCredentialQuota error: %v", err)
	}
	if result.Status != "error" || result.Error == "" {
		t.Fatalf("result = %+v, want an error reading", result)
	}
}

func TestCapabilitiesForFileFollowsTheQuotaReader(t *testing.T) {
	t.Parallel()
	plugin := management.AuthFile{Type: "codebuddy", Provider: "codebuddy", SupportsQuota: true, QuotaProvider: "codebuddy"}
	if caps := CapabilitiesForFile(plugin); !caps.RefreshSupported {
		t.Fatalf("plugin capabilities = %+v, want refresh supported", caps)
	}
	if caps := CapabilitiesForFile(plugin); caps.AutoPauseSupported {
		t.Fatalf("plugin capabilities = %+v, want no auto-pause", caps)
	}
	builtIn := management.AuthFile{Type: "codex", Provider: "codex"}
	if caps := CapabilitiesForFile(builtIn); !caps.RefreshSupported || !caps.ResetCreditSupported || !caps.AutoPauseSupported {
		t.Fatalf("codex capabilities = %+v, want refresh, reset credit and auto-pause", caps)
	}
	plain := management.AuthFile{Type: "codebuddy", Provider: "codebuddy"}
	if caps := CapabilitiesForFile(plain); caps.RefreshSupported {
		t.Fatalf("unadvertised capabilities = %+v, want no refresh", caps)
	}
}

// TestAutoPauseSupportedProviders pins which providers may be paused at all: those
// whose quota is an account-wide 5-hour, weekly, or monthly window. Pausing anything
// else would disable capacity it still has, because CPA has no per-model or per-pool
// scheduling write.
func TestAutoPauseSupportedProviders(t *testing.T) {
	t.Parallel()
	cases := map[string]bool{
		"codex":        true,
		"claude":       true,
		"kimi":         true,
		"xai":          true,
		"devin":        true,
		"meta":         true,
		"google-ultra": true,
		"antigravity":  false,
		"codebuddy":    false,
	}
	for provider, want := range cases {
		if got := CapabilitiesForProvider(provider).AutoPauseSupported; got != want {
			t.Errorf("CapabilitiesForProvider(%q).AutoPauseSupported = %v, want %v", provider, got, want)
		}
	}
}

func TestRefreshCredentialQuotaRejectsUnrelatedPlugin(t *testing.T) {
	t.Parallel()
	hasCalledQuotaPlugin := false
	client := &mockCPAClient{
		pluginsFunc: func(ctx context.Context) ([]management.PluginItem, error) {
			return []management.PluginItem{{ID: "unrelated", Registered: true, SupportsQuota: true, QuotaProvider: "other"}}, nil
		},
		pluginQuotaFn: func(ctx context.Context, pluginID, authIndex string) (json.RawMessage, error) {
			hasCalledQuotaPlugin = true
			return json.RawMessage(pluginQuotaFixture), nil
		},
	}
	result, err := NewService(client).RefreshCredentialQuota(context.Background(), management.AuthFile{
		AuthIndex: "auth-plugin-unmatched", Type: "codebuddy", SupportsQuota: true, QuotaProvider: "codebuddy",
	}, nil)
	if err != nil {
		t.Fatalf("RefreshCredentialQuota error: %v", err)
	}
	if hasCalledQuotaPlugin {
		t.Fatal("unrelated plugin received the credential auth index")
	}
	if result.Status != "error" || result.Error == "" || len(result.Windows) != 0 || result.Plan != nil {
		t.Fatalf("result = %+v, want an error without unrelated windows or plan", result)
	}
}
