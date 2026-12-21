package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/statecoord"
)

type patchProviderStatusRequest struct {
	beforeWrite  func(context.Context) error
	isConnection bool
	Family       string `json:"family"`
	Index        int    `json:"index"`
	Disabled     bool   `json:"disabled"`
	// ExpectedAuthIndex optionally guards unique native targets against stale
	// positions. When a native credential shares its runtime auth_index or
	// toggle selector with another sibling, raw expected_auth_index alone is
	// insufficient and expected_auth_indexes must carry the returned
	// membership_tokens.
	ExpectedAuthIndex string `json:"expected_auth_index,omitempty"`
	// ExpectedAuthIndexes carries the ordered membership_tokens returned by
	// GET /v1/management/providers (with or without connection=true). Optional
	// for unique targets, but required for ambiguous native targets whose
	// runtime auth_index or toggle selector is shared with another sibling
	// (otherwise returns 409 provider_stale_identity).
	ExpectedAuthIndexes []string `json:"expected_auth_indexes,omitempty"`
	ExpectedName        string   `json:"expected_name,omitempty"`
}

// verifyAuthIndex refuses the write when the caller named the provider it meant
// and the entry at that position is not it.
//
// The client retries a transient failure, and positions shift when a provider is
// deleted; comparing the identity the operator actually saw turns a retry that
// would have toggled a different provider into an explicit conflict.
func (req patchProviderStatusRequest) verifyAuthIndex(actual string) error {
	expected := strings.TrimSpace(req.ExpectedAuthIndex)
	if expected == "" {
		return nil
	}
	if strings.TrimSpace(actual) != expected {
		return newProviderWriteErrorWithCode(
			http.StatusConflict,
			"the provider at this position changed since it was read; refresh and try again",
			providerStaleIdentityCode,
		)
	}
	return nil
}

// verifyName is the same precondition for the family that has no auth index:
// openai-compatibility entries are identified by their configured name.
func (req patchProviderStatusRequest) verifyName(actual string) error {
	expected := strings.TrimSpace(req.ExpectedName)
	if expected == "" {
		return nil
	}
	if strings.TrimSpace(actual) != expected {
		return newProviderWriteErrorWithCode(
			http.StatusConflict,
			"the provider at this position changed since it was read; refresh and try again",
			providerStaleIdentityCode,
		)
	}
	return nil
}

// PatchProviderStatusResponseDTO reports the updated disabled state of a provider entry.
type PatchProviderStatusResponseDTO struct {
	Status   string `json:"status"`
	Family   string `json:"family"`
	Index    int    `json:"index"`
	Disabled bool   `json:"disabled"`
	Version  uint64 `json:"version,omitempty"`
}

// @Summary Enable or disable a provider entry
// @Description Toggle the disabled status of a configured provider entry. Stale-position guards are optional for unique targets, but native credentials sharing a runtime auth_index or toggle selector with another sibling require expected_auth_indexes carrying the returned membership_tokens (not raw shared auth_index values), failing with 409 provider_stale_identity otherwise.
// @Tags Providers
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param body body patchProviderStatusRequest true "Provider status update"
// @Param connection query boolean false "Enable or disable all credentials in the CPA configuration group"
// @Success 200 {object} PatchProviderStatusResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/providers/status [patch]
func (h *Handler) patchManagementProviderStatus(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	var req patchProviderStatusRequest
	if err := decodeManagementJSON(writer, request, 8*1024, &req); err != nil {
		return
	}
	// A negative index is rejected here rather than by the bounds check below,
	// which compares against a length and would accept it.
	if req.Index < 0 {
		writeError(writer, http.StatusBadRequest, "provider index must not be negative")
		return
	}

	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}

	ctx := request.Context()
	targetID := fmt.Sprintf("%s-%d", req.Family, req.Index)

	if auditErr := h.recordAudit(request, "provider.toggle_status", "provider", targetID, "attempt", map[string]any{"disabled": req.Disabled}); auditErr != nil {
		writeError(writer, http.StatusInternalServerError, "audit failure; status update aborted")
		return
	}

	_, isConfigFamily := lookupProviderConfigFamily(req.Family)
	req.isConnection = isConfigFamily && isConnectionRequest(request)
	if h.stateCoord != nil && req.beforeWrite == nil && !req.isConnection {
		version, handled, mutErr := h.mutateProviderStatusOptimistic(request, req, targetID)
		if handled {
			if mutErr != nil {
				_ = h.recordAudit(request, "provider.toggle_status", "provider", targetID, "failure", map[string]any{"error": mutErr.Error()})
				writeProviderWriteError(writer, mutErr)
				return
			}
			setStateVersionHeader(writer, version)
			writeJSON(writer, http.StatusOK, PatchProviderStatusResponseDTO{
				Status:   "ok",
				Family:   req.Family,
				Index:    req.Index,
				Disabled: req.Disabled,
				Version:  version,
			})
			return
		}
	}

	if err := h.writeProviderStatus(ctx, client, req); err != nil {
		_ = h.recordAudit(request, "provider.toggle_status", "provider", targetID, "failure", map[string]any{"error": err.Error()})
		writeProviderWriteError(writer, err)
		return
	}

	_ = h.recordAudit(request, "provider.toggle_status", "provider", targetID, "success", map[string]any{"disabled": req.Disabled})
	if h.pricing != nil {
		h.pricing.NotifyModelsChanged()
	}

	writeJSON(writer, http.StatusOK, PatchProviderStatusResponseDTO{
		Status:   "ok",
		Family:   req.Family,
		Index:    req.Index,
		Disabled: req.Disabled,
	})
}

// writeProviderStatus is the whole-list read-modify-write behind one toggle. It
// reports the outcome instead of replying, because the caller records the audit
// result and composes the response only after the write window is released.
func (h *Handler) writeProviderStatus(ctx context.Context, client *management.Client, req patchProviderStatusRequest) error {
	if spec, ok := lookupProviderConfigFamily(req.Family); ok {
		if req.isConnection {
			return h.mutateConfigKeyConnection(ctx, client, spec, req.Index, func(liveGroup []management.ConfigAPIKey, storedGroup management.StoredConfigKeyGroup, others []management.ConfigAPIKey, _ *management.ConfigAPIKey, _ string) (*management.StoredConfigKeyGroup, error) {
				if req.beforeWrite != nil {
					if err := req.beforeWrite(ctx); err != nil {
						return nil, err
					}
				}
				actualTokens, scopedTokens, liveAuthIndexes, hasSharedAuthIndex, hasIndistinguishableSibling := h.configKeysMemberTokens(spec.Family, liveGroup, others)
				if err := verifyNativeConnectionMembership(actualTokens, scopedTokens, liveAuthIndexes, hasSharedAuthIndex, hasIndistinguishableSibling, req.ExpectedAuthIndex, req.ExpectedAuthIndexes, false); err != nil {
					return nil, err
				}
				toggled := management.CloneConfigAPIKeys(liveGroup)
				for i := range toggled {
					toggled[i].ExcludedModels = management.SetExcludedAll(toggled[i].ExcludedModels, req.Disabled)
				}
				if hasIndistinguishableVisibleSibling(spec.Family, toggled, others) {
					return nil, newProviderWriteErrorWithCode(
						http.StatusConflict,
						"this status change would make two visible connections in this family identical; disambiguate them before toggling",
						providerStaleIdentityCode,
					)
				}
				management.ApplyGroupDisabledState(&storedGroup, req.Disabled)
				return &storedGroup, nil
			}, nil, nil)
		}
		return h.writeConfigKeyProviderStatus(ctx, client, spec, req)
	}
	switch req.Family {
	case openAICompatibilityFamily:
		return gatedProviderListWrite(h, ctx, []string{openAICompatibilityFamily},
			func(ctx context.Context) ([]management.OpenAICompatibility, error) {
				return client.EditableOpenAICompatibility(ctx)
			},
			func(ctx context.Context, list []management.OpenAICompatibility) error {
				return client.UpdateOpenAICompatibility(ctx, list)
			},
			func(list *[]management.OpenAICompatibility) error {
				if req.beforeWrite != nil {
					if err := req.beforeWrite(ctx); err != nil {
						return err
					}
				}
				if req.Index >= len(*list) {
					return newProviderWriteError(http.StatusNotFound, "provider index out of bounds")
				}
				if err := req.verifyName((*list)[req.Index].Name); err != nil {
					return err
				}
				if len(req.ExpectedAuthIndexes) > 0 {
					if err := verifyConnectionMembership(h.openAICompatMemberTokens((*list)[req.Index]), "", req.ExpectedAuthIndexes, false); err != nil {
						return err
					}
				}
				(*list)[req.Index].Disabled = req.Disabled
				return nil
			},
			nil)
	default:
		return newProviderWriteError(http.StatusBadRequest, "provider family does not support status toggle")
	}
}

// hasIndistinguishableVisibleSibling reports whether any credential in
// candidates shares an identical ConfigKeyMemberIdentityScope with another
// visible credential in others.
func hasIndistinguishableVisibleSibling(family management.ConfigKeyFamily, candidates, others []management.ConfigAPIKey) bool {
	if len(candidates) == 0 || len(others) == 0 {
		return false
	}
	otherScopes := make(map[string]struct{}, len(others))
	for _, entry := range others {
		if scope := management.ConfigKeyMemberIdentityScope(family, entry); scope != "" {
			otherScopes[scope] = struct{}{}
		}
	}
	for _, entry := range candidates {
		if scope := management.ConfigKeyMemberIdentityScope(family, entry); scope != "" {
			if _, dup := otherScopes[scope]; dup {
				return true
			}
		}
	}
	return false
}

// verifyFlatNativeIdentity guards single-credential (non-connection) native
// provider writes (edit, delete, rename) using the same routing-bound member
// check as grouped writes and flat status toggles.
func (h *Handler) verifyFlatNativeIdentity(
	family management.ConfigKeyFamily,
	entries []management.ConfigAPIKey,
	index int,
	expectedAuthIndex string,
	expectedAuthIndexes []string,
) error {
	others := make([]management.ConfigAPIKey, 0, len(entries)-1)
	others = append(others, entries[:index]...)
	others = append(others, entries[index+1:]...)
	actualTokens, scopedTokens, liveAuthIndexes, hasSharedAuthIndex, hasIndistinguishableSibling := h.configKeysMemberTokens(family, entries[index:index+1], others)
	return verifyNativeConnectionMembership(actualTokens, scopedTokens, liveAuthIndexes, hasSharedAuthIndex, hasIndistinguishableSibling, expectedAuthIndex, expectedAuthIndexes, false)
}

// verifyFlatNativeStatusIdentity guards single-credential (non-connection)
// status toggles for native config API-key families. When the targeted entry
// shares its runtime auth_index or toggle selector with another sibling in the
// same family, raw expected_auth_index alone is ambiguous after sibling
// reorders, so full routing-bound expected_auth_indexes confirmation is
// required. It also refuses toggles that would leave two visible siblings with
// identical member scopes, which would make subsequent reversals ambiguous.
func (h *Handler) verifyFlatNativeStatusIdentity(
	family management.ConfigKeyFamily,
	entries []management.ConfigAPIKey,
	index int,
	disabled bool,
	expectedAuthIndex string,
	expectedAuthIndexes []string,
) error {
	others := make([]management.ConfigAPIKey, 0, len(entries)-1)
	others = append(others, entries[:index]...)
	others = append(others, entries[index+1:]...)
	actualTokens, scopedTokens, liveAuthIndexes, hasSharedAuthIndex, hasIndistinguishableSibling := h.configKeysMemberTokens(family, entries[index:index+1], others)
	requireFullList := hasSharedAuthIndex
	if !requireFullList {
		selector := familyToggleSelector(index, entries[index].AuthIndex, entries[index].APIKey)
		for idx := range entries {
			if idx != index && familyToggleSelector(idx, entries[idx].AuthIndex, entries[idx].APIKey) == selector {
				requireFullList = true
				break
			}
		}
	}
	if err := verifyNativeConnectionMembership(actualTokens, scopedTokens, liveAuthIndexes, hasSharedAuthIndex, hasIndistinguishableSibling, expectedAuthIndex, expectedAuthIndexes, requireFullList); err != nil {
		return err
	}
	candidate := entries[index].Clone()
	candidate.ExcludedModels = management.SetExcludedAll(candidate.ExcludedModels, disabled)
	if hasIndistinguishableVisibleSibling(family, []management.ConfigAPIKey{candidate}, others) {
		return newProviderWriteErrorWithCode(
			http.StatusConflict,
			"this status change would make two visible connections in this family identical; disambiguate them before toggling",
			providerStaleIdentityCode,
		)
	}
	return nil
}

// writeConfigKeyProviderStatus flips one config API-key credential's enable state.
//
// These entries have no disabled field in CPA's schema, so the gateway cannot see
// a local preference. CPA's own disable mechanism is the excluded-all marker in
// excluded-models; anything else only repaints the UI while the gateway keeps
// routing — that is exactly the fallback leak this used to cause.
func (h *Handler) writeConfigKeyProviderStatus(ctx context.Context, client *management.Client, spec providerConfigFamilySpec, req patchProviderStatusRequest) error {
	return gatedProviderListWrite(h, ctx, []string{string(spec.Family)},
		func(ctx context.Context) ([]management.ConfigAPIKey, error) {
			return client.EditableConfigAPIKeys(ctx, spec.Family)
		},
		func(ctx context.Context, list []management.ConfigAPIKey) error {
			return client.UpdateConfigAPIKeys(ctx, spec.Family, list)
		},
		func(list *[]management.ConfigAPIKey) error {
			if req.beforeWrite != nil {
				if err := req.beforeWrite(ctx); err != nil {
					return err
				}
			}
			if req.Index >= len(*list) {
				return newProviderWriteError(http.StatusNotFound, "provider index out of bounds")
			}
			if err := h.verifyFlatNativeStatusIdentity(spec.Family, *list, req.Index, req.Disabled, req.ExpectedAuthIndex, req.ExpectedAuthIndexes); err != nil {
				return err
			}
			(*list)[req.Index].ExcludedModels = management.SetExcludedAll((*list)[req.Index].ExcludedModels, req.Disabled)
			return nil
		},
		nil)
}

// mutateProviderStatusOptimistic applies a provider enable/disable toggle directly
// onto the in-memory StateCoordinator projection in <1ms and schedules a 250ms
// debounced flush, attaching the deferred outcome audit atomically under the same lock.
func (h *Handler) mutateProviderStatusOptimistic(request *http.Request, req patchProviderStatusRequest, targetID string) (uint64, bool, error) {
	if h.hasPendingConnectionRemapsFor(request.Context(), req.Family) {
		return 0, false, nil
	}
	// Hold providerWrites non-blockingly across optimistic admission so a
	// toggle cannot race into PendingFamilyToggles while a structural write
	// (delete/edit/move) holds the gate. Explicit X-OMC-Sync requests already
	// acquire providerWrites inside mutateCoordinatorWithAudit.
	if !isSyncWriteRequested(request) {
		if !h.providerWrites.tryAcquire() {
			return 0, false, nil
		}
		defer h.providerWrites.release()
	}
	details := map[string]any{"disabled": req.Disabled}
	if spec, ok := lookupProviderConfigFamily(req.Family); ok {
		domain := statecoord.DomainKey(stateDomainProviderFamilyPrefix + string(spec.Family))
		version, err := h.mutateCoordinatorWithAudit(request, domain, "provider.toggle_status", "provider", targetID, details, func(state *projectedConfigState) error {
			if state.FailedProviderFamilies[spec.Family] {
				return errProviderToggleFallbackSync
			}
			entries := state.ConfigFamilies[spec.Family]
			if req.Index >= len(entries) {
				return newProviderWriteError(http.StatusNotFound, "provider index out of bounds")
			}
			if err := h.verifyFlatNativeStatusIdentity(spec.Family, entries, req.Index, req.Disabled, req.ExpectedAuthIndex, req.ExpectedAuthIndexes); err != nil {
				return err
			}
			selector := familyToggleSelector(req.Index, entries[req.Index].AuthIndex, entries[req.Index].APIKey)
			targetScope := familyToggleMemberScope(spec.Family, entries[req.Index])
			sameSelectorCount := 0
			sameScopeCount := 0
			for idx := range entries {
				if familyToggleSelector(idx, entries[idx].AuthIndex, entries[idx].APIKey) == selector {
					sameSelectorCount++
				}
				if targetScope != "" && familyToggleMemberScope(spec.Family, entries[idx]) == targetScope {
					sameScopeCount++
				}
			}
			if sameSelectorCount > 1 || sameScopeCount > 1 {
				// Distinct siblings (e.g. Gemini groups differentiated by prefix)
				// can share a runtime auth_index or toggle-invariant scope in CPA;
				// fall back to synchronous positional write so the debounced
				// selector cannot collide or mis-match on flush.
				return errProviderToggleFallbackSync
			}
			entries[req.Index].ExcludedModels = management.SetExcludedAll(entries[req.Index].ExcludedModels, req.Disabled)
			state.ConfigFamilies[spec.Family] = entries
			if state.PendingFamilyToggles == nil {
				state.PendingFamilyToggles = make(map[management.ConfigKeyFamily]map[string]pendingProviderToggle)
			}
			if state.PendingFamilyToggles[spec.Family] == nil {
				state.PendingFamilyToggles[spec.Family] = make(map[string]pendingProviderToggle)
			}
			state.ProviderToggleSeq++
			state.PendingFamilyToggles[spec.Family][selector] = pendingProviderToggle{
				Disabled:            req.Disabled,
				Seq:                 state.ProviderToggleSeq,
				ExpectedMemberScope: targetScope,
			}
			return nil
		})
		if errors.Is(err, errProviderToggleFallbackSync) {
			return 0, false, nil
		}
		if err == nil {
			h.providerKeyMasks.invalidate()
		}
		return version, true, err
	}

	if req.Family == openAICompatibilityFamily {
		version, err := h.mutateCoordinatorWithAudit(request, stateDomainOpenAICompat, "provider.toggle_status", "provider", targetID, details, func(state *projectedConfigState) error {
			if state.OpenAISliceFailed {
				return errProviderToggleFallbackSync
			}
			if req.Index >= len(state.OpenAICompat) {
				return newProviderWriteError(http.StatusNotFound, "provider index out of bounds")
			}
			if err := req.verifyName(state.OpenAICompat[req.Index].Name); err != nil {
				return err
			}
			if len(req.ExpectedAuthIndexes) > 0 {
				if err := verifyConnectionMembership(h.openAICompatMemberTokens(state.OpenAICompat[req.Index]), "", req.ExpectedAuthIndexes, false); err != nil {
					return err
				}
			}
			targetName := strings.TrimSpace(state.OpenAICompat[req.Index].Name)
			if targetName != "" {
				sameNameCount := 0
				for idx := range state.OpenAICompat {
					if strings.TrimSpace(state.OpenAICompat[idx].Name) == targetName {
						sameNameCount++
					}
				}
				if sameNameCount > 1 {
					return errProviderToggleFallbackSync
				}
			}
			state.OpenAICompat[req.Index].Disabled = req.Disabled
			if state.PendingOpenAIToggles == nil {
				state.PendingOpenAIToggles = make(map[string]pendingProviderToggle)
			}
			state.ProviderToggleSeq++
			selector := openAIToggleSelector(req.Index, state.OpenAICompat[req.Index].Name)
			var expectedKeyFPs []string
			var expectedEndpointFP string
			if len(req.ExpectedAuthIndexes) > 0 {
				expectedKeyFPs = h.openAICompatStoredKeyFingerprints(state.OpenAICompat[req.Index])
				expectedEndpointFP = providerEndpointFingerprint(h.cipher, management.ConfigKeyFamily(openAICompatibilityFamily), state.OpenAICompat[req.Index].BaseURL)
			}
			state.PendingOpenAIToggles[selector] = pendingProviderToggle{
				Disabled:                    req.Disabled,
				Seq:                         state.ProviderToggleSeq,
				ExpectedMembers:             slices.Clone(req.ExpectedAuthIndexes),
				ExpectedKeyFingerprints:     expectedKeyFPs,
				ExpectedEndpointFingerprint: expectedEndpointFP,
			}
			return nil
		})
		if errors.Is(err, errProviderToggleFallbackSync) {
			return 0, false, nil
		}
		if err == nil {
			h.providerKeyMasks.invalidate()
		}
		return version, true, err
	}

	return 0, true, newProviderWriteError(http.StatusBadRequest, "provider family does not support status toggle")
}
