package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

// PutProviderNameRequestDTO sets or clears Oh My CPA's display name for a provider row.
type PutProviderNameRequestDTO struct {
	Name                string   `json:"name"`
	ExpectedAuthIndex   string   `json:"expected_auth_index,omitempty"`
	ExpectedAuthIndexes []string `json:"expected_auth_indexes,omitempty"`
	ExpectedName        string   `json:"expected_name,omitempty"`
}

// PutProviderNameResponseDTO returns the persisted provider ID and display name.
type PutProviderNameResponseDTO struct {
	Status string `json:"status"`
	ID     string `json:"id"`
	Name   string `json:"name"`
}

// putManagementProviderName names one provider row or clears its name.
//
// The name is Oh My CPA's own overlay, so this never writes CPA's configuration:
// renaming a row from the list must not rewrite the gateway's entry, which for an
// OpenAI-compatible provider is the label CPA's usage records carry. A cleared
// name falls back to the gateway's own name or the family's default.
//
// Rows are addressed by position, so the write is admitted through the same
// window as provider saves and deletes, and the row must still be the one the
// operator saw: a delete that shifted it turns the rename into a conflict rather
// than relabelling its neighbour. Like a credential rename it is audited
// fail-closed, and the name stays out of the audit details.
//
// @Summary Set provider display name
// @Description Set or clear Oh My CPA's local display name overlay for a configured provider row.
// @Tags Providers
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param id path string true "Provider ID"
// @Param connection query boolean false "Rename all member credentials of the CPA configuration group"
// @Param body body PutProviderNameRequestDTO true "Provider display name and stale-index guard"
// @Success 200 {object} PutProviderNameResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/providers/{id}/name [put]
func (h *Handler) putManagementProviderName(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	if h.repo == nil {
		writeError(writer, http.StatusServiceUnavailable, "database is unavailable")
		return
	}
	var payload PutProviderNameRequestDTO
	if err := decodeManagementJSON(writer, request, 8*1024, &payload); err != nil {
		return
	}
	id := strings.TrimSpace(chi.URLParam(request, "id"))
	family, index, err := parseProviderID(id)
	if err != nil || index < 0 {
		writeError(writer, http.StatusBadRequest, "invalid provider id")
		return
	}
	name, err := repository.NormalizeCredentialDisplayName(payload.Name)
	if err != nil {
		writeError(writer, http.StatusBadRequest, err.Error())
		return
	}
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}

	action := "provider.name_set"
	if name == "" {
		action = "provider.name_clear"
	}
	if auditErr := h.recordAudit(request, action, "provider", id, "attempt", nil); auditErr != nil {
		writeAuditFailure(writer, "audit log failure; rename aborted")
		return
	}
	precondition := patchProviderStatusRequest{
		isConnection:        isConnectionRequest(request),
		ExpectedAuthIndex:   payload.ExpectedAuthIndex,
		ExpectedAuthIndexes: payload.ExpectedAuthIndexes,
		ExpectedName:        payload.ExpectedName,
	}
	if err := h.writeProviderName(request.Context(), client, id, family, index, name, precondition); err != nil {
		_ = h.recordAudit(request, action, "provider", id, "failure", map[string]any{"error": err.Error()})
		writeProviderWriteError(writer, err)
		return
	}
	_ = h.recordAudit(request, action, "provider", id, "success", nil)
	writeJSON(writer, http.StatusOK, PutProviderNameResponseDTO{Status: "ok", ID: id, Name: name})
}

// writeProviderName checks the row still exists as the operator saw it and then
// replaces its entry in the name overlay, all inside the provider write window.
func (h *Handler) writeProviderName(ctx context.Context, client *management.Client, id, family string, index int, name string, precondition patchProviderStatusRequest) error {
	if err := h.providerWrites.acquire(ctx); err != nil {
		return err
	}
	defer h.providerWrites.release()
	if err := h.flushCoordinatorUnderProviderGate(ctx); err != nil {
		return err
	}
	if err := h.reconcilePendingConnectionRemapsLocked(ctx, family); err != nil {
		return err
	}
	if err := h.ensureSharedProviderAuthIndexesLoaded(); err != nil {
		return newProviderWriteError(http.StatusInternalServerError, "failed to load shared provider auth index tracking")
	}

	ids := []string{id}
	if spec, ok := lookupProviderConfigFamily(family); ok {
		entries, err := client.EditableConfigAPIKeys(ctx, spec.Family)
		if err != nil {
			return err
		}
		if index >= len(entries) {
			return newProviderWriteError(http.StatusNotFound, "provider index out of bounds")
		}
		if precondition.isConnection {
			start, end, complete := management.ConfigKeyGroupSpan(entries, index)
			if start != index || !complete {
				return providerConnectionError(management.ErrProviderSourceConflict)
			}
			others := make([]management.ConfigAPIKey, 0, len(entries)-(end-start))
			others = append(others, entries[:start]...)
			others = append(others, entries[end:]...)
			actualTokens, scopedTokens, liveAuthIndexes, hasSharedAuthIndex, hasIndistinguishableSibling := h.configKeysMemberTokens(spec.Family, entries[start:end], others)
			if err := verifyNativeConnectionMembership(actualTokens, scopedTokens, liveAuthIndexes, hasSharedAuthIndex, hasIndistinguishableSibling, precondition.ExpectedAuthIndex, precondition.ExpectedAuthIndexes, false); err != nil {
				return err
			}
			for pos := start + 1; pos < end; pos++ {
				ids = append(ids, fmt.Sprintf("%s%d", spec.IDPrefix, pos))
			}
		} else if err := h.verifyFlatNativeIdentity(spec.Family, entries, index, precondition.ExpectedAuthIndex, precondition.ExpectedAuthIndexes); err != nil {
			return err
		}
	} else {
		entries, err := client.EditableOpenAICompatibility(ctx)
		if err != nil {
			return err
		}
		if index >= len(entries) {
			return newProviderWriteError(http.StatusNotFound, "provider index out of bounds")
		}
		if err := precondition.verifyName(entries[index].Name); err != nil {
			return err
		}
		if len(precondition.ExpectedAuthIndexes) > 0 {
			if err := verifyConnectionMembership(h.openAICompatMemberTokens(entries[index]), "", precondition.ExpectedAuthIndexes, false); err != nil {
				return err
			}
		}
	}

	// A local failure is reported as one, not through the CPA facade's translation.
	names, err := h.loadProviderNamesStrict(ctx)
	if err != nil {
		return newProviderWriteError(http.StatusInternalServerError, "failed to read provider names")
	}
	changed := false
	for _, targetID := range ids {
		if names[targetID] == name {
			continue
		}
		changed = true
		if name == "" {
			delete(names, targetID)
		} else {
			names[targetID] = name
		}
	}
	if !changed {
		return nil
	}
	if err := h.saveStringPreferences(ctx, map[string]map[string]string{repository.PreferenceProviderNames: names}); err != nil {
		return newProviderWriteError(http.StatusInternalServerError, "failed to store the name")
	}
	h.identityArchive.reset()
	refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), providerPostWriteRefreshTimeout)
	_ = h.readProviderItems(refreshCtx, client)
	cancel()
	h.publishStateSync("management-providers", "management-providers-sanitized", stateScopeIdentityDirectory)
	return nil
}
