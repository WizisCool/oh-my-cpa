package quota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/pluginregistry"
)

// builtInQuotaProviders are the credentials whose built-in reader always takes
// precedence over a plugin advertisement in RefreshCredentialQuota. Copilot is
// intentionally excluded so CPA plugin-hosted Copilot credentials keep using
// their plugin quota endpoint (without downloading GitHub OAuth tokens), while
// unadvertised Copilot credentials fall back to the built-in Premium reader.
var builtInQuotaProviders = map[string]bool{
	"codex": true, "claude": true, "antigravity": true, "kimi": true,
	"xai": true, "meta": true, "devin": true, "google-ultra": true,
}

// pluginQuotaCapabilities is what a plugin-provided credential supports: live
// refresh and cooldown clearing, but no reset credit and no probe of its own. A
// plugin quota payload does not declare account-wide scheduling windows, so it
// never supports auto-pause.
func pluginQuotaCapabilities() QuotaCapabilities {
	return QuotaCapabilities{
		RefreshSupported:       true,
		ClearCooldownSupported: true,
		ResetCreditSupported:   false,
	}
}

// IsPluginQuotaFile reports a credential whose quota comes from a plugin: a
// non-built-in provider carrying CPA's quota advertisement (`supports_quota`,
// `quota_provider`, `quota_plugin_id`, or a declarative `quota_probe` that
// resolves to an explicit unsupported message instead of a fetch). For Copilot,
// only an executable plugin quota route (`quota_provider` or `quota_plugin_id`)
// classifies as plugin-hosted; bare `supports_quota` and declarative-only
// `quota_probe` stay on the audited built-in reader so reads, auto-refresh, and
// warmup stay aligned.
func IsPluginQuotaFile(file management.AuthFile) bool {
	provider := DetectProvider(file.Type, file.Provider)
	if builtInQuotaProviders[provider] {
		return false
	}
	if strings.TrimSpace(file.QuotaProvider) != "" || strings.TrimSpace(file.QuotaPluginID) != "" {
		return true
	}
	if provider == "copilot" {
		return false
	}
	if len(nonNullJSON(file.QuotaProbe)) > 0 {
		return true
	}
	return file.SupportsQuota
}

func nonNullJSON(raw json.RawMessage) json.RawMessage {
	if len(strings.TrimSpace(string(raw))) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return nil
	}
	return raw
}

var errNoMatchingQuotaPlugin = errors.New("no enabled plugin provides quota")

// PluginQuotaRoute records the resolved plugin-vs-built-in routing decision for
// a single credential read. When Err is non-nil, IsPlugin is true so callers
// fail closed without falling back to downloading a stored credential file.
type PluginQuotaRoute struct {
	IsPlugin bool
	PluginID string
	Err      error
}

// resolvePluginQuotaID maps a credential's advertised quota provider to the
// installed plugin that serves it (quota identifier, plugin id, then auth
// provider). An unmatched credential must not be sent to an unrelated plugin,
// even when it is the only registered quota plugin.
func resolvePluginQuotaID(plugins []management.PluginItem, provider string) (string, error) {
	target := strings.ToLower(strings.TrimSpace(provider))
	if target == "" {
		return "", errors.New("credential does not advertise a quota provider")
	}
	candidates := make([]management.PluginItem, 0)
	for _, plugin := range plugins {
		if plugin.Registered && plugin.SupportsQuota {
			candidates = append(candidates, plugin)
		}
	}
	matchID := func(want func(management.PluginItem) string) string {
		for _, plugin := range candidates {
			if strings.ToLower(strings.TrimSpace(want(plugin))) == target {
				return plugin.ID
			}
		}
		return ""
	}
	if id := matchID(func(plugin management.PluginItem) string { return plugin.QuotaProvider }); id != "" {
		return id, nil
	}
	if id := matchID(func(plugin management.PluginItem) string { return plugin.ID }); id != "" {
		return id, nil
	}
	if id := matchID(func(plugin management.PluginItem) string { return plugin.OAuthProvider }); id != "" {
		return id, nil
	}
	return "", fmt.Errorf("%w for %q", errNoMatchingQuotaPlugin, provider)
}

// ResolvePluginQuotaTarget resolves the plugin id serving a plugin-quota
// credential. CPA's own selection wins when the gateway reports it: matching
// names here cannot see which plugin CPA has fused, so it could pick one CPA
// bypasses. Gateways older than v8.0.25 report no selection and fall back to
// matching the installed plugin catalog. Declarative quota_probe credentials
// have no v8 management route and report an explicit unsupported message.
func ResolvePluginQuotaTarget(ctx context.Context, listPlugins func(context.Context) ([]management.PluginItem, error), file management.AuthFile) (string, error) {
	if pluginID := strings.TrimSpace(file.QuotaPluginID); pluginID != "" {
		return pluginID, nil
	}
	if listPlugins == nil {
		return "", errors.New("CPA client is not configured")
	}
	if len(nonNullJSON(file.QuotaProbe)) > 0 && strings.TrimSpace(file.QuotaProvider) == "" {
		return "", errors.New("declarative quota probes are not available through the v8 management API")
	}
	plugins, err := listPlugins(ctx)
	if err != nil {
		return "", sanitizedCauseError{
			message: "failed to verify plugin quota route",
			cause:   err,
		}
	}
	return resolvePluginQuotaID(plugins, file.QuotaProvider)
}

// ResolvePluginQuotaRoute determines whether file routes through CPA's plugin
// quota endpoint or a built-in reader.
//
// For non-Copilot credentials this matches IsPluginQuotaFile. For Copilot:
//   - Explicit QuotaPluginID always routes to that plugin (never falls back to
//     downloading the stored GitHub OAuth token).
//   - A QuotaProvider hint without QuotaPluginID queries CPA's installed plugin
//     catalog: a matching registered quota plugin routes through that plugin; a
//     clean catalog miss returns IsPlugin=false so authorized manual refreshes
//     may use the audited built-in Copilot reader while automatic refreshes
//     remain excluded; transient plugin-listing errors fail closed (IsPlugin=true,
//     Err!=nil) without ever downloading stored credentials.
//   - Bare supports_quota or declarative-only quota_probe without QuotaPluginID
//     or QuotaProvider returns IsPlugin=false.
func ResolvePluginQuotaRoute(ctx context.Context, listPlugins func(context.Context) ([]management.PluginItem, error), file management.AuthFile) PluginQuotaRoute {
	provider := DetectProvider(file.Type, file.Provider)
	if builtInQuotaProviders[provider] {
		return PluginQuotaRoute{}
	}
	if provider != "copilot" {
		if !IsPluginQuotaFile(file) {
			return PluginQuotaRoute{}
		}
		id, err := ResolvePluginQuotaTarget(ctx, listPlugins, file)
		return PluginQuotaRoute{IsPlugin: true, PluginID: id, Err: err}
	}
	if id := strings.TrimSpace(file.QuotaPluginID); id != "" {
		return PluginQuotaRoute{IsPlugin: true, PluginID: id}
	}
	if strings.TrimSpace(file.QuotaProvider) == "" {
		return PluginQuotaRoute{}
	}
	if listPlugins == nil {
		return PluginQuotaRoute{IsPlugin: true, Err: errors.New("CPA client is not configured")}
	}
	plugins, err := listPlugins(ctx)
	if err != nil {
		return PluginQuotaRoute{
			IsPlugin: true,
			Err: sanitizedCauseError{
				message: "failed to verify plugin quota route",
				cause:   err,
			},
		}
	}
	id, err := resolvePluginQuotaID(plugins, file.QuotaProvider)
	if err != nil {
		if errors.Is(err, errNoMatchingQuotaPlugin) {
			return PluginQuotaRoute{}
		}
		return PluginQuotaRoute{IsPlugin: true, Err: err}
	}
	return PluginQuotaRoute{IsPlugin: true, PluginID: id}
}

// fetchPluginQuota reads a plugin quota payload and projects it onto the
// shared windows/plan shape. Plugin quotas reuse the Antigravity summary
// shape (groups of buckets) with a plan/tier subscription beside it.
func (s *Service) fetchPluginQuota(ctx context.Context, pluginID, authIndex string, nowMS int64) ([]QuotaWindow, *QuotaPlan, error) {
	if s.client == nil {
		return nil, nil, errors.New("CPA client is not configured")
	}
	raw, err := s.client.FetchPluginQuota(ctx, pluginID, authIndex)
	if err != nil {
		return nil, nil, err
	}
	windows, err := parseGroupedQuota(raw, nowMS, 0, true)
	if err != nil {
		return nil, nil, err
	}
	applyPluginQuotaAvailability(windows, pluginID)
	return windows, parsePluginQuotaPlan(raw), nil
}

// RestorePluginQuotaAvailability projects legacy snapshot windows using the
// same quota owner selection as a live read. Older CPA versions report only
// quota_provider; consult the plugin catalog only for the known WorkBuddy family.
func RestorePluginQuotaAvailability(file management.AuthFile, windows []QuotaWindow, plugins func() []management.PluginItem) {
	if len(windows) == 0 || !IsPluginQuotaFile(file) || slices.ContainsFunc(windows, func(w QuotaWindow) bool { return w.IsDisplayOnly }) {
		return // New snapshots already carry the roles observed on their live read.
	}
	id := strings.TrimSpace(file.QuotaPluginID)
	if id == "" && len(windows) > 1 && strings.EqualFold(strings.TrimSpace(file.QuotaProvider), "workbuddy") {
		id, _ = resolvePluginQuotaID(plugins(), file.QuotaProvider)
	}
	applyPluginQuotaAvailability(windows, id)
}

func applyPluginQuotaAvailability(windows []QuotaWindow, pluginID string) {
	if pluginID != pluginregistry.WorkBuddyOAuthID {
		return
	}

	var total, credits, prepaid *QuotaWindow
	hasBreakdown := false
	for i := range windows {
		w := &windows[i]
		w.IsDisplayOnly = true
		// WorkBuddy's SDK bucket has a `window` name and no separate bucket
		// `displayName`, so the normalized label preserves that name.
		group := strings.TrimSpace(w.Group)
		bucket := ""
		if group != "" && strings.HasPrefix(w.Label, group+quotaGroupLabelSeparator) {
			bucket = w.Label[len(group)+len(quotaGroupLabelSeparator):]
		} else {
			group, bucket, _ = strings.Cut(w.Label, quotaGroupLabelSeparator)
		}
		if group != "WorkBuddy" || w.Scope != "group" {
			continue
		}
		switch bucket {
		case "Total credits":
			total = w
		case "Credits":
			credits = w
		case "Extra credits":
			hasBreakdown = true
		case "Prepaid credits":
			prepaid = w
		}
	}

	binding := total
	if binding == nil && !hasBreakdown {
		binding = credits // Single-pool and enterprise responses have no total bucket.
		if binding == nil {
			binding = prepaid
		}
	}
	// Prepaid credit is a separate balance, not part of Total credits. It can
	// keep the credential available after the cycle allowance is used up.
	if prepaid != nil && prepaid.RemainingPercent != nil && *prepaid.RemainingPercent > 0 &&
		(binding == nil || binding.RemainingPercent == nil || *binding.RemainingPercent <= 0) {
		binding = prepaid
	}
	if binding != nil {
		binding.IsDisplayOnly = false
	}
}

// Bounds on what a plugin's quota payload can put in front of an operator: the
// text is the plugin's, so it is cut to a line's worth and stripped of control
// characters rather than trusted.
const (
	maxPluginDescriptionRunes = 160
	maxPluginMetricLabelRunes = 48
	maxPluginMetricTokenRunes = 24
	maxPluginMetrics          = 8
)

// pluginDisplayText is plugin-supplied text made fit for one line: control
// characters become spaces, runs of space collapse, and it is cut at limit.
func pluginDisplayText(value string, limit int) string {
	cleaned := strings.Join(strings.FieldsFunc(value, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	if runes := []rune(cleaned); len(runes) > limit {
		return strings.TrimSpace(string(runes[:limit-1])) + "…"
	}
	return cleaned
}

// pluginCurrencyCode keeps an ISO 4217 code and drops anything else: a cut or
// guessed code would print an amount in the wrong money.
func pluginCurrencyCode(value string) string {
	code := strings.ToUpper(strings.TrimSpace(value))
	if len(code) != 3 {
		return ""
	}
	for _, r := range code {
		if r < 'A' || r > 'Z' {
			return ""
		}
	}
	return code
}

// parsePluginQuotaPlan projects a plugin quota subscription and summary onto a
// plan. The subscription carries display strings only (no active flag, no
// windows), so tier stays unknown rather than guessing elite/premium from a
// name. A payload with neither a subscription label nor a usable metric has no
// plan.
func parsePluginQuotaPlan(raw []byte) *QuotaPlan {
	var payload struct {
		Subscription *struct {
			Plan     string `json:"plan"`
			TierName string `json:"tierName"`
			TierID   string `json:"tierId"`
		} `json:"subscription"`
		Summary []struct {
			Key      string `json:"key"`
			Label    string `json:"label"`
			Value    any    `json:"value"`
			Unit     string `json:"unit"`
			Format   string `json:"format"`
			Currency string `json:"currency"`
		} `json:"summary"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return nil
	}
	label := ""
	if subscription := payload.Subscription; subscription != nil {
		for _, candidate := range []string{subscription.Plan, subscription.TierName, subscription.TierID} {
			if label = pluginDisplayText(candidate, maxPluginMetricLabelRunes); label != "" {
				break
			}
		}
	}
	metrics := make([]QuotaMetric, 0, len(payload.Summary))
	for _, entry := range payload.Summary {
		if len(metrics) == maxPluginMetrics {
			break
		}
		value, ok := toFloat(entry.Value)
		if !ok || math.IsNaN(value) || math.IsInf(value, 0) {
			continue
		}
		key := pluginDisplayText(entry.Key, maxPluginMetricTokenRunes)
		metricLabel := pluginDisplayText(entry.Label, maxPluginMetricLabelRunes)
		if metricLabel == "" {
			metricLabel = key
		}
		if metricLabel == "" {
			continue
		}
		metrics = append(metrics, QuotaMetric{
			Key:      key,
			Label:    metricLabel,
			Value:    value,
			Unit:     pluginDisplayText(entry.Unit, maxPluginMetricTokenRunes),
			Format:   strings.ToLower(pluginDisplayText(entry.Format, maxPluginMetricTokenRunes)),
			Currency: pluginCurrencyCode(entry.Currency),
		})
	}
	if label == "" && len(metrics) == 0 {
		return nil
	}
	plan := &QuotaPlan{PlanType: "unknown", PlanLabel: label, Tier: "unknown"}
	if len(metrics) > 0 {
		plan.Metrics = metrics
	}
	return plan
}
