package operations

import (
	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
)

// QuotaSubscription exposes only the account's plan reading, never provider
// response objects or credential metadata.
type QuotaSubscription struct {
	PlanType             string `json:"plan_type"`
	PlanLabel            string `json:"plan_label"`
	Tier                 string `json:"tier"`
	IsSubscriptionActive *bool  `json:"subscription_active,omitempty"`
}

type Quota struct {
	Plan           *QuotaSubscription        `json:"plan,omitempty"`
	AuthIndex      string                    `json:"auth_index"`
	Name           string                    `json:"name"`
	Provider       string                    `json:"provider"`
	Status         string                    `json:"status"`
	ObservedAtMS   int64                     `json:"observed_at_ms"`
	Windows        []quota.QuotaWindow       `json:"windows"`
	ExhaustedPools []string                  `json:"exhausted_pools,omitempty"`
	Recommendation quota.QuotaRecommendation `json:"recommendation"`
}

func SafeQuota(value *quota.NormalizedQuota) Quota {
	windows := value.Windows
	if windows == nil {
		windows = []quota.QuotaWindow{}
	}
	result := Quota{
		AuthIndex:      value.AuthIndex,
		Name:           safeLabel(value.Name),
		Provider:       value.Provider,
		Status:         value.Status,
		ObservedAtMS:   value.ObservedAtMS,
		Windows:        windows,
		ExhaustedPools: value.ExhaustedPools,
		Recommendation: value.Recommendation,
	}
	if value.Plan != nil {
		result.Plan = &QuotaSubscription{PlanType: safeLabel(value.Plan.PlanType), PlanLabel: safeLabel(value.Plan.PlanLabel), Tier: value.Plan.Tier, IsSubscriptionActive: value.Plan.IsSubscriptionActive}
	}
	return result
}
