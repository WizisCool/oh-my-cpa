package quota

import "strings"

// QuotaPoolMode controls how multiple quota pools within one credential combine
// into credential-level availability and exhaustion.
type QuotaPoolMode string

const (
	// QuotaPoolModeAllRequired treats every non-display-only window as gating the whole
	// credential: exhausting any readable window marks the credential exhausted.
	QuotaPoolModeAllRequired QuotaPoolMode = "all_required"

	// QuotaPoolModeIndependentPools partitions windows into independent pools
	// (such as separate model groups). Exhausting one pool keeps other pools
	// available; the credential is exhausted only once every evaluated pool has
	// no remaining capacity.
	QuotaPoolModeIndependentPools QuotaPoolMode = "independent_pools"
)

// QuotaPoolResolver maps a QuotaWindow to a canonical grouping key and a human-
// readable pool label. Returning an empty key omits the window from pool-level
// evaluation.
type QuotaPoolResolver func(window QuotaWindow) (key, label string)

// QuotaEvaluationPolicy defines how a provider's subscription windows combine
// into credential-level status, warnings, and partial exhaustion.
//
// Policies are evaluated in registration order and fall back to
// QuotaPoolModeAllRequired when no entry matches. Add, adjust, or remove entries
// in quotaEvaluationPolicies to update provider subscription strategies without
// changing the core status or capacity evaluators.
type QuotaEvaluationPolicy struct {
	Provider string
	Mode     QuotaPoolMode
	PoolOf   QuotaPoolResolver
	Matches  func(q *NormalizedQuota) bool
}

// quotaGroupLabelSeparator matches the " · " delimiter written by parseGroupedQuota.
const quotaGroupLabelSeparator = " \u00b7 "

// quotaEvaluationPolicies registers provider-specific subscription quota
// aggregation strategies. Remove or add entries here as upstream subscription
// policies evolve.
var quotaEvaluationPolicies = []QuotaEvaluationPolicy{
	{
		Provider: "antigravity",
		Mode:     QuotaPoolModeIndependentPools,
		PoolOf:   GroupScopeQuotaPool,
	},
	{
		Provider: "google-ultra",
		Mode:     QuotaPoolModeIndependentPools,
		PoolOf:   GroupScopeQuotaPool,
		// Keep independent-pool evaluation only for stored legacy per-model
		// group readings until a refresh replaces them with the pooled monthly window.
		Matches: hasOnlyGroupWindows,
	},
	{
		Provider: "copilot",
		Mode:     QuotaPoolModeIndependentPools,
		PoolOf:   GroupScopeQuotaPool,
		// Plugin-hosted Copilot credentials emit grouped pools via parseGroupedQuota
		// (Scope == "group"), whereas built-in Copilot emits only the display-only
		// standard Premium window. Evaluating grouped Copilot pools independently
		// prevents exhausting one model group from marking healthy groups exhausted
		// or blocking cooldown recovery while another pool still has capacity.
		Matches: hasOnlyGroupWindows,
	},
}

func hasOnlyGroupWindows(q *NormalizedQuota) bool {
	if q == nil {
		return false
	}
	hasGroup := false
	for _, w := range q.Windows {
		if w.IsDisplayOnly {
			continue
		}
		scope := strings.ToLower(strings.TrimSpace(w.Scope))
		if scope == "standard" {
			return false
		}
		if scope == "group" {
			hasGroup = true
		}
	}
	return hasGroup
}

// GroupScopeQuotaPool partitions grouped windows by their model group,
// model-scoped windows by their model, and everything else by scope.
func GroupScopeQuotaPool(window QuotaWindow) (key, label string) {
	switch strings.ToLower(strings.TrimSpace(window.Scope)) {
	case "group":
		group := strings.TrimSpace(window.Group)
		if group == "" {
			if idx := strings.Index(window.Label, quotaGroupLabelSeparator); idx >= 0 {
				group = strings.TrimSpace(window.Label[:idx])
			} else {
				group = strings.TrimSpace(window.Label)
			}
		}
		if group == "" && len(window.ModelFamilies) > 0 {
			group = strings.Join(window.ModelFamilies, ", ")
		}
		if group == "" {
			group = strings.TrimSpace(window.ID)
		}
		if group == "" {
			return "", ""
		}
		return "group:" + strings.ToLower(group), group
	case "model":
		name := strings.TrimSpace(window.Model)
		if name == "" {
			name = strings.TrimSpace(window.Label)
		}
		if name == "" {
			name = strings.TrimSpace(window.ID)
		}
		if name == "" {
			return "", ""
		}
		return "model:" + strings.ToLower(name), name
	default:
		scope := strings.TrimSpace(window.Scope)
		if scope == "" {
			scope = "standard"
		}
		return "scope:" + strings.ToLower(scope), scope
	}
}

// QuotaPoolState summarizes the evaluation of one logical pool.
type QuotaPoolState struct {
	Key          string
	Label        string
	MinRemaining float64
	HasReadable  bool
	HasUnstated  bool
	IsExhausted  bool
	HasCapacity  bool
}

// QuotaPoolEvaluation captures the combined availability across a credential's
// evaluated quota pools.
type QuotaPoolEvaluation struct {
	Policy                QuotaEvaluationPolicy
	Pools                 []QuotaPoolState
	ExhaustedPools        []string
	AvailablePools        []string
	HasReadable           bool
	IsAllExhausted        bool
	IsPartiallyExhausted  bool
	AvailableMinRemaining float64
	OverallMinRemaining   float64
	HasCapacity           bool
}

// ResolveQuotaEvaluationPolicy selects the first matching strategy from the
// policy registry or returns the default all-required policy.
func ResolveQuotaEvaluationPolicy(q *NormalizedQuota) QuotaEvaluationPolicy {
	return resolveQuotaEvaluationPolicyFrom(q, quotaEvaluationPolicies)
}

func resolveQuotaEvaluationPolicyFrom(q *NormalizedQuota, policies []QuotaEvaluationPolicy) QuotaEvaluationPolicy {
	if q != nil {
		provider := DetectProvider(q.Type, q.Provider)
		for _, policy := range policies {
			target := strings.ToLower(strings.TrimSpace(policy.Provider))
			if target != "" && target != provider {
				continue
			}
			if policy.Matches != nil && !policy.Matches(q) {
				continue
			}
			return policy
		}
	}
	return QuotaEvaluationPolicy{Mode: QuotaPoolModeAllRequired}
}

// EvaluateWindowPools evaluates q.Windows using the matching policy from the
// global registry.
func EvaluateWindowPools(q *NormalizedQuota) QuotaPoolEvaluation {
	return EvaluateWindowPoolsWithPolicy(q, ResolveQuotaEvaluationPolicy(q))
}

// EvaluateWindowPoolsWithPolicy evaluates q.Windows under an explicit policy.
func EvaluateWindowPoolsWithPolicy(q *NormalizedQuota, policy QuotaEvaluationPolicy) QuotaPoolEvaluation {
	result := QuotaPoolEvaluation{Policy: policy}
	if q == nil || len(q.Windows) == 0 {
		return result
	}

	if policy.Mode != QuotaPoolModeIndependentPools {
		minRemaining := 100.0
		hasReadable := false
		hasUnstated := false
		for _, w := range q.Windows {
			if w.IsDisplayOnly {
				continue
			}
			if w.RemainingPercent == nil {
				hasUnstated = true
				continue
			}
			rem := *w.RemainingPercent
			if !hasReadable || rem < minRemaining {
				minRemaining = rem
			}
			hasReadable = true
		}
		if !hasReadable {
			return result
		}
		result.HasReadable = true
		result.IsAllExhausted = minRemaining <= 0
		result.AvailableMinRemaining = minRemaining
		result.OverallMinRemaining = minRemaining
		result.HasCapacity = !hasUnstated && minRemaining > 0
		return result
	}

	resolver := policy.PoolOf
	if resolver == nil {
		resolver = GroupScopeQuotaPool
	}

	pools := make([]QuotaPoolState, 0, len(q.Windows))
	poolIndex := make(map[string]int, len(q.Windows))
	for _, w := range q.Windows {
		if w.IsDisplayOnly {
			continue
		}
		key, label := resolver(w)
		if key == "" {
			continue
		}
		if label == "" {
			label = key
		}
		idx, exists := poolIndex[key]
		if !exists {
			idx = len(pools)
			poolIndex[key] = idx
			pools = append(pools, QuotaPoolState{
				Key:          key,
				Label:        label,
				MinRemaining: 100.0,
			})
		}
		pool := &pools[idx]
		if w.RemainingPercent == nil {
			pool.HasUnstated = true
			continue
		}
		rem := *w.RemainingPercent
		if !pool.HasReadable || rem < pool.MinRemaining {
			pool.MinRemaining = rem
		}
		pool.HasReadable = true
	}

	hasOverall := false
	hasAvail := false
	for i := range pools {
		pool := &pools[i]
		if !pool.HasReadable {
			continue
		}
		result.HasReadable = true
		if !hasOverall || pool.MinRemaining < result.OverallMinRemaining {
			result.OverallMinRemaining = pool.MinRemaining
			hasOverall = true
		}
		if pool.MinRemaining <= 0 {
			pool.IsExhausted = true
			result.ExhaustedPools = append(result.ExhaustedPools, pool.Label)
			continue
		}
		result.AvailablePools = append(result.AvailablePools, pool.Label)
		if !hasAvail || pool.MinRemaining < result.AvailableMinRemaining {
			result.AvailableMinRemaining = pool.MinRemaining
			hasAvail = true
		}
		if !pool.HasUnstated {
			pool.HasCapacity = true
			result.HasCapacity = true
		}
	}

	result.Pools = pools
	if result.HasReadable {
		// Only mark the entire credential exhausted when every independent pool has
		// explicit exhaustion evidence; an unreadable pool remains unknown.
		result.IsAllExhausted = len(pools) > 0 && len(result.ExhaustedPools) == len(pools)
		result.IsPartiallyExhausted = len(result.ExhaustedPools) > 0 && !result.IsAllExhausted
		if result.IsAllExhausted {
			result.AvailableMinRemaining = 0
		} else if !hasAvail {
			result.AvailableMinRemaining = 100
		}
	}
	return result
}
