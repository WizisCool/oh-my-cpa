package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
)

func (h *Handler) clearQuotaCooldown(ctx context.Context, client *management.Client, authIndex string, action string, audit providerAudit) (map[string]any, error) {
	filesResp, err := client.AuthFiles(management.WithFreshAuthFiles(ctx))
	if err != nil {
		return nil, err
	}
	var found bool
	for _, f := range filesResp.Files {
		if strings.TrimSpace(f.AuthIndex) == authIndex {
			found = true
			break
		}
	}
	if !found {
		return nil, newProviderWriteError(http.StatusNotFound, fmt.Sprintf("credential %q not found", authIndex))
	}

	if auditErr := audit(action, "quota", authIndex, "attempt", nil); auditErr != nil {
		return nil, newProviderWriteError(http.StatusInternalServerError, "audit failure; clear cooldown aborted")
	}

	if err := client.ResetQuota(ctx, authIndex); err != nil {
		_ = audit(action, "quota", authIndex, "failure", map[string]any{"error": err.Error()})
		return nil, err
	}

	// Durably clear local cooldown evidence from database
	if h.repo != nil {
		_ = h.repo.ClearCooldownEvidence(ctx, authIndex)
	}

	_ = audit(action, "quota", authIndex, "success", nil)

	return map[string]any{
		"status":     "ok",
		"auth_index": authIndex,
	}, nil
}

const (
	quotaResetCreditBankUnreadableCode = "reset_credit_bank_unreadable"
	quotaResetCreditUnavailableCode    = "reset_credit_unavailable"
	quotaResetCreditNotAvailableCode   = "reset_credit_not_available"
)

func (h *Handler) redeemQuotaCredit(ctx context.Context, client *management.Client, authIndex string, creditID string, audit providerAudit) (map[string]any, error) {
	filesResp, err := client.AuthFiles(management.WithFreshAuthFiles(ctx))
	if err != nil {
		return nil, err
	}

	filesByIndex, claims := indexAuthFilesByAuthIndex(filesResp.Files)
	foundFile, exists := filesByIndex[authIndex]
	if !exists {
		return nil, newProviderWriteError(http.StatusNotFound, fmt.Sprintf("credential %q not found", authIndex))
	}
	if claims[authIndex] != 1 {
		return nil, newProviderWriteErrorWithCode(http.StatusConflict, "credential identity is ambiguous", "resource_conflict")
	}
	if quota.DetectProvider(foundFile.Type, foundFile.Provider) != "codex" {
		return nil, newProviderWriteError(http.StatusBadRequest, "rate limit reset credit is only supported for Codex credentials")
	}

	requestedCreditID := strings.TrimSpace(creditID)
	var attemptDetails map[string]any
	if requestedCreditID != "" {
		attemptDetails = map[string]any{"credit_id": requestedCreditID}
	}
	if auditErr := audit("quota.redeem_credit", "quota", authIndex, "attempt", attemptDetails); auditErr != nil {
		return nil, newProviderWriteError(http.StatusInternalServerError, "audit failure; redeem credit aborted")
	}

	svc := h.newQuotaService(client)
	redeemedCreditID, err := svc.RedeemCodexCredit(ctx, foundFile, requestedCreditID)
	if err != nil {
		failureDetails := map[string]any{"error": err.Error()}
		if requestedCreditID != "" {
			failureDetails["credit_id"] = requestedCreditID
		}
		_ = audit("quota.redeem_credit", "quota", authIndex, "failure", failureDetails)
		if errors.Is(err, quota.ErrCodexResetCreditBankUnreadable) {
			return nil, newProviderWriteErrorWithCode(http.StatusBadGateway, fmt.Sprintf("redeem reset credit failed: %v", err), quotaResetCreditBankUnreadableCode)
		}
		if errors.Is(err, quota.ErrRequestedCodexResetCreditUnavailable) {
			return nil, newProviderWriteErrorWithCode(http.StatusConflict, fmt.Sprintf("redeem reset credit failed: %v", err), quotaResetCreditNotAvailableCode)
		}
		if errors.Is(err, quota.ErrNoEligibleCodexResetCredit) {
			return nil, newProviderWriteErrorWithCode(http.StatusConflict, fmt.Sprintf("redeem reset credit failed: %v", err), quotaResetCreditUnavailableCode)
		}
		return nil, newProviderWriteError(http.StatusBadGateway, fmt.Sprintf("redeem reset credit failed: %v", err))
	}

	// Reject delayed pre-redemption evidence from the instant CPA confirms redemption.
	cutoffMS := h.now().UnixMilli()
	h.quotaAutoPause.recordCreditResetCutoff(authIndex, cutoffMS)

	// A spent credit does not clear the gateway's own error cooldown: without
	// this second step the credential stays cooled down and the operator's next
	// click would spend another credit. A failed clear must never read as a
	// failed redemption, or the retry spends again; it reads as a redemption
	// that still needs the credential page's Clear cooldown action.
	cooldownCleared := true
	cooldownError := ""
	if err := client.ResetQuota(ctx, authIndex); err != nil {
		cooldownCleared = false
		cooldownError = "cooldown_clear_failed"
		// CPA errors can contain upstream bodies. Retain only the status in the
		// service diagnostic; the console localizes the stable error code.
		var httpError *management.HTTPError
		statusCode := 0
		if errors.As(err, &httpError) {
			statusCode = httpError.StatusCode
		}
		h.logger.Warn("redeemed quota credit but gateway cooldown clear failed", "status_code", statusCode)
	} else if h.repo != nil {
		_ = h.repo.ClearCooldownEvidence(ctx, authIndex)
	}

	// Only an OMC-owned pause allows an explicit post-redemption read of a disabled
	// credential. The copy permits the quota probe without touching CPA's status.
	prior := h.loadPriorNormalizedQuota(ctx, foundFile)
	probeFile := foundFile
	if probeFile.Disabled && h.isActiveAutoPauseForRedemption(ctx, probeFile) {
		probeFile.Disabled = false
	}
	refreshed, readErr := h.refreshQuotaReading(ctx, svc, probeFile, prior)
	if readErr == nil && refreshed != nil {
		_ = h.persistNormalizedQuotaSnapshotForFile(ctx, probeFile, refreshed)
	}
	isResumed := readErr == nil && h.releaseQuotaAutoPauseOnCreditRedemption(ctx, client, foundFile, refreshed, cutoffMS)
	if refreshed != nil && foundFile.Disabled && !isResumed {
		refreshed.Disabled = true
		quota.EvaluateStatusAndRecommendation(refreshed, h.now().UnixMilli())
	}
	h.attachQuotaCapacity(ctx, refreshed, h.now().UnixMilli())

	_ = audit("quota.redeem_credit", "quota", authIndex, "success", map[string]any{
		"credit_id":        redeemedCreditID,
		"cooldown_cleared": cooldownCleared,
	})

	result := map[string]any{
		"status":           "ok",
		"credit_id":        redeemedCreditID,
		"quota":            refreshed,
		"cooldown_cleared": cooldownCleared,
	}
	if !cooldownCleared {
		result["cooldown_error"] = cooldownError
	}
	return result, nil
}
