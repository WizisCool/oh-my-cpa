package quota

import (
	"fmt"
	"slices"
	"strings"
)

// EvaluateStatusAndRecommendation calculates the lifecycle status and actionable
// guidance. The checks are exclusive and ordered by how much they constrain the
// operator: an active cooldown outranks a disabled credential, which outranks a
// transport error, which outranks window arithmetic, and only a credential that
// fails none of them is reported as idle.
func EvaluateStatusAndRecommendation(q *NormalizedQuota, nowMS int64) {
	q.ExhaustedPools = nil
	if q.ActiveCooldown != nil && q.ActiveCooldown.IsActive && activeCooldownExpired(q.ActiveCooldown, nowMS) {
		q.ActiveCooldown.IsActive = false
	}
	if q.ActiveCooldown != nil && q.ActiveCooldown.IsActive {
		q.Status = "cooldown"
		reason := "CPA 冷却保护生效中"
		if q.ActiveCooldown.Reason != "" {
			reason = q.ActiveCooldown.Reason
		}
		q.Recommendation = QuotaRecommendation{
			Status:   "cooldown",
			Priority: "high",
			Action:   "clear_cooldown",
			Reason:   reason,
		}
		return
	}

	if q.Disabled {
		q.Status = "idle"
		q.Recommendation = QuotaRecommendation{
			Status:   "idle",
			Priority: "none",
			Action:   "none",
			Reason:   "凭据已禁用",
		}
		return
	}

	if q.Error != "" {
		errLower := strings.ToLower(q.Error)
		if looksLikeAuthFailure(errLower) {
			q.Status = "error"
			q.Recommendation = QuotaRecommendation{
				Status:   "needs_reauth",
				Priority: "critical",
				Action:   "reauth",
				Reason:   "上游认证失败或凭据失效，建议重新配置密钥或登录授权",
			}
			return
		}

		// Non-auth transient error: keep stale status if preserved from previous snapshot
		if q.Status != "stale" {
			q.Status = "error"
		}
		q.Recommendation = QuotaRecommendation{
			Status:   "warning",
			Priority: "medium",
			Action:   "refresh",
			Reason:   "上游刷新超时或响应异常，已保留最近快照，可尝试重新刷新",
		}
		return
	}

	if len(q.Windows) > 0 {
		// Built-in Copilot publishes only the display-only Premium allowance;
		// spending it does not stop the credential from serving included models.
		// Plugin-hosted Copilot credentials carry grouped non-display-only buckets
		// and evaluate through the independent-pool policy below.
		if DetectProvider(q.Type, q.Provider) == "copilot" && !slices.ContainsFunc(q.Windows, func(w QuotaWindow) bool { return !w.IsDisplayOnly }) {
			q.Status = "healthy"
			q.Recommendation = QuotaRecommendation{Status: "healthy", Priority: "none", Action: "none"}
			return
		}
		eval := EvaluateWindowPools(q)
		if eval.HasReadable {
			hasCredits := q.ResetCredits != nil && q.ResetCredits.AvailableCount > 0

			if eval.IsAllExhausted {
				q.Status = "exhausted"
				if hasCredits {
					q.Recommendation = QuotaRecommendation{
						Status:   "credits_available",
						Priority: "high",
						Action:   "redeem_credit",
						Reason:   "当前窗口配额已耗尽，有可用 Codex 重置积分，可立即重置恢复容量",
					}
				} else {
					q.Recommendation = QuotaRecommendation{
						Status:   "exhausted",
						Priority: "medium",
						Action:   "none",
						Reason:   "配额已耗尽，请等待重置时间窗口或切换其他可用凭据",
					}
				}
				return
			}

			if eval.IsPartiallyExhausted {
				q.Status = "warning"
				q.ExhaustedPools = eval.ExhaustedPools
				exhaustedText := strings.Join(eval.ExhaustedPools, "、")
				if hasCredits {
					q.Recommendation = QuotaRecommendation{
						Status:   "credits_available",
						Priority: "medium",
						Action:   "redeem_credit",
						Reason:   fmt.Sprintf("部分模型组配额已耗尽（%s），检测到有可用重置积分储备", exhaustedText),
					}
				} else if len(eval.AvailablePools) > 0 && eval.AvailableMinRemaining < 20 {
					q.Recommendation = QuotaRecommendation{
						Status:   "warning",
						Priority: "medium",
						Action:   "none",
						Reason:   fmt.Sprintf("部分模型组配额已耗尽（%s），其余可用模型组余量不足 20%%", exhaustedText),
					}
				} else if !eval.HasCapacity {
					q.Recommendation = QuotaRecommendation{
						Status:   "warning",
						Priority: "low",
						Action:   "none",
						Reason:   fmt.Sprintf("部分模型组配额已耗尽（%s），其余模型组余量未知", exhaustedText),
					}
				} else {
					q.Recommendation = QuotaRecommendation{
						Status:   "warning",
						Priority: "low",
						Action:   "none",
						Reason:   fmt.Sprintf("部分模型组配额已耗尽（%s），其余模型组仍可正常使用", exhaustedText),
					}
				}
				return
			}

			if eval.AvailableMinRemaining < 20 {
				q.Status = "warning"
				if hasCredits {
					q.Recommendation = QuotaRecommendation{
						Status:   "credits_available",
						Priority: "medium",
						Action:   "redeem_credit",
						Reason:   "配额余量低于 20%，检测到有可用重置积分储备",
					}
				} else {
					q.Recommendation = QuotaRecommendation{
						Status:   "warning",
						Priority: "low",
						Action:   "none",
						Reason:   "配额余量偏低（不足 20%），请注意流量消耗",
					}
				}
				return
			}

			q.Status = "healthy"
			q.Recommendation = QuotaRecommendation{
				Status:   "healthy",
				Priority: "none",
				Action:   "none",
				Reason:   "配额健康充足，服务运行正常",
			}
			return
		}
	}

	// A provider that answered without publishing a window is a different observation from a
	// credential nobody has read yet. The caller seeds the marker from the last reading, and it
	// survives here because the console would otherwise report the credential as never read and
	// invite the operator to repeat a read that just succeeded.
	if q.Status == QuotaStatusUnpublished {
		q.Status = QuotaStatusUnpublished
		q.Recommendation = QuotaRecommendation{
			Status:   QuotaStatusUnpublished,
			Priority: "low",
			Action:   "none",
			Reason:   "上游未发布配额窗口，读取本身已成功",
		}
		return
	}

	q.Status = "idle"
	q.Recommendation = QuotaRecommendation{
		Status:   "idle",
		Priority: "none",
		Action:   "refresh",
		Reason:   "暂无实时配额数据，可点击刷新获取上游最新额度",
	}
}

func looksLikeAuthFailure(text string) bool {
	for _, marker := range []string{
		"unauthorized",
		"forbidden",
		"invalid_api_key",
		"invalid api key",
		"authentication failed",
		"auth failed",
		"token expired",
		"credential expired",
	} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	for _, token := range strings.FieldsFunc(text, func(r rune) bool {
		return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9')
	}) {
		if token == "401" || token == "403" {
			return true
		}
	}
	return false
}

func activeCooldownExpired(cooldown *ActiveCooldown, nowMS int64) bool {
	if cooldown == nil {
		return false
	}
	if cooldown.RecoverAtMS != nil || cooldown.RetryAtMS != nil {
		return (cooldown.RecoverAtMS == nil || *cooldown.RecoverAtMS <= nowMS) &&
			(cooldown.RetryAtMS == nil || *cooldown.RetryAtMS <= nowMS)
	}
	return false
}
