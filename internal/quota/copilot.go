package quota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
)

var copilotOAuthToken = regexp.MustCompile(`^[A-Za-z0-9._~-]+$`)

func (s *Service) fetchCopilotQuota(ctx context.Context, file management.AuthFile) ([]QuotaWindow, error) {
	// CPA stores the GitHub OAuth token in refresh_token. Its access_token
	// authenticates model requests and cannot read GitHub's account endpoint.
	var credential struct {
		Type         string `json:"type"`
		RefreshToken string `json:"refresh_token"`
	}
	if err := s.readQuotaCredential(ctx, file, "Copilot", &credential); err != nil {
		return nil, err
	}
	if credential.Type != "copilot" || !copilotOAuthToken.MatchString(credential.RefreshToken) {
		return nil, errors.New("Copilot quota requires a valid GitHub OAuth token")
	}
	response, err := s.SafeApiCall(ctx, file.AuthIndex, http.MethodGet, CopilotUsageURL, map[string]string{
		"Authorization": "Bearer " + credential.RefreshToken,
		"Accept":        "application/json",
		"User-Agent":    "copilot/1.0.114",
	}, "")
	// Neither CPA errors nor GitHub response bodies are safe to persist.
	if err != nil {
		return nil, errors.New("Copilot quota request failed")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("Copilot quota request failed (HTTP %d)", response.StatusCode)
	}
	body, err := response.NormalizedBody()
	var payload struct {
		Snapshots struct {
			Premium *struct {
				Unlimited        bool `json:"unlimited"`
				PercentRemaining any  `json:"percent_remaining"`
				QuotaRemaining   any  `json:"quota_remaining"`
				Entitlement      any  `json:"entitlement"`
			} `json:"premium_interactions"`
		} `json:"quota_snapshots"`
	}
	if err != nil || json.Unmarshal(body, &payload) != nil {
		return nil, errors.New("invalid Copilot quota response")
	}
	premium := payload.Snapshots.Premium
	if premium == nil {
		return nil, nil
	}
	window := QuotaWindow{
		ID: "copilot_premium", Label: "Premium", Kind: "monthly", Scope: "standard",
		IsDisplayOnly: true, IsUnlimited: premium.Unlimited,
	}
	if premium.Unlimited {
		return []QuotaWindow{window}, nil
	}
	percent, ok := toFloat(premium.PercentRemaining)
	if !ok || percent < 0 || percent > 100 {
		return nil, errors.New("invalid Copilot Premium quota percentage")
	}
	used := 100 - percent
	window.RemainingPercent = &percent
	window.UsedPercent = &used
	remaining, hasRemaining := toFloat(premium.QuotaRemaining)
	entitlement, hasEntitlement := toFloat(premium.Entitlement)
	if hasRemaining && remaining >= 0 && hasEntitlement && entitlement > 0 {
		window.Description = fmt.Sprintf("%g / %g", remaining, entitlement)
	}
	return []QuotaWindow{window}, nil
}
