package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

const (
	pendingRemapActionReconcile  = "reconcile"
	pendingRemapActionApplyShift = "apply_shift"
	pendingRemapActionDiscard    = "discard"

	pendingRemapStatusPending            = "pending"
	pendingRemapStatusReadyForReconcile  = "ready_for_reconcile"
	pendingRemapStatusAmbiguousDelete    = "ambiguous_delete"
	pendingRemapStatusGatewayUnavailable = "gateway_unavailable"
)

// PendingProviderRemapDTO exposes secret-free operational metadata and live
// gateway diagnostics for a pending provider metadata remap awaiting
// reconciliation.
type PendingProviderRemapDTO struct {
	ID                              string   `json:"id"`
	Kind                            string   `json:"kind"`
	Committed                       bool     `json:"committed"`
	TargetFamily                    string   `json:"target_family"`
	SourceFamily                    string   `json:"source_family,omitempty"`
	SourceID                        string   `json:"source_id,omitempty"`
	ExpectedIndex                   int      `json:"expected_index"`
	OldSize                         int      `json:"old_size,omitempty"`
	ExpectedFamilyLen               *int     `json:"expected_family_len,omitempty"`
	WasTailGroup                    bool     `json:"was_tail_group,omitempty"`
	PreparedAtUnixMS                int64    `json:"prepared_at_unix_ms,omitempty"`
	ManualResolutionReady           bool     `json:"manual_resolution_ready"`
	ManualResolutionAllowedAtUnixMS int64    `json:"manual_resolution_allowed_at_unix_ms,omitempty"`
	Status                          string   `json:"status"`
	ConfigVersion                   string   `json:"config_version,omitempty"`
	LiveFamilyCount                 *int     `json:"live_family_count,omitempty"`
	SourcePresent                   *bool    `json:"source_present,omitempty"`
	PrefixMatches                   *bool    `json:"prefix_matches,omitempty"`
	NextMatches                     *bool    `json:"next_matches,omitempty"`
	LiveMembershipTokens            []string `json:"live_membership_tokens,omitempty"`
}

// PendingProviderRemapListResponseDTO lists pending provider metadata remaps
// blocking positional writes on affected provider families.
type PendingProviderRemapListResponseDTO struct {
	Remaps []PendingProviderRemapDTO `json:"remaps"`
	Total  int                       `json:"total"`
}

type resolvePendingProviderRemapRequest struct {
	// Action chooses how the operator resolves the pending metadata remap:
	// "reconcile" runs automatic readback verification; "apply_shift" (delete
	// intents only, once any uncommitted write is past its waiting window and
	// fenced by a newer CPA config revision, the source is absent, and
	// preceding positions and the entire surviving suffix whose overlays will
	// shift match in order) atomically shifts local overlays while removing the
	// intent; "discard" (once any uncommitted write is past its waiting window
	// and fenced by a newer CPA config revision) removes the intent without
	// shifting local overlays.
	Action string `json:"action"`
	// ExpectedConfigVersion optionally pins CPA's current strong config ETag
	// reported by GET /v1/management/providers/pending-remaps (required for
	// apply_shift and discard when the target family is empty or contains
	// indistinguishable siblings whose live_membership_tokens entry is empty).
	ExpectedConfigVersion string `json:"expected_config_version,omitempty"`
	// ExpectedMembershipTokens confirms the ordered remaining membership tokens
	// in the target family reported by GET /v1/management/providers/pending-remaps
	// (required for apply_shift and discard when the target family has
	// distinguishable live credentials; omit when live_membership_tokens
	// contains empty entries and confirm via expected_config_version instead).
	ExpectedMembershipTokens []string `json:"expected_membership_tokens,omitempty"`
}

// ResolvePendingProviderRemapResponseDTO reports the audited outcome of
// resolving a pending provider metadata remap.
type ResolvePendingProviderRemapResponseDTO struct {
	Status    string `json:"status"`
	ID        string `json:"id"`
	Action    string `json:"action"`
	Outcome   string `json:"outcome"`
	Remaining int    `json:"remaining"`
}

type livePendingRemapFamilySnapshot struct {
	family         string
	groups         []management.StoredConfigKeyGroup
	nativeEntries  []management.ConfigAPIKey
	compatEntries  []management.OpenAICompatibility
	configVersion  string
	liveTokens     []string
	scopedTokens   []string
	hasBlankTokens bool
}

func (s livePendingRemapFamilySnapshot) liveCount() int {
	if s.family == openAICompatibilityFamily {
		return len(s.compatEntries)
	}
	return len(s.nativeEntries)
}

// openAICompatPendingRemapGroupToken hashes the full canonical stored
// OpenAI-compatible group (name, endpoint, prefix, headers, models, policies,
// extras, and ordered keys) under the instance cipher so compatibility groups
// sharing name/key/proxy/weight with distinct endpoints or routing fields
// produce distinct secret-free confirmation tokens.
func openAICompatPendingRemapGroupToken(cipher security.Fingerprinter, entry management.OpenAICompatibility) string {
	if cipher == nil {
		return ""
	}
	group, err := management.StoredOpenAICompatibilityGroup(entry)
	if err != nil {
		return ""
	}
	data, err := json.Marshal(group.ToMap())
	if err != nil {
		return ""
	}
	fp, err := security.Fingerprint(cipher, "provider-compat-group-identity", string(data))
	if err != nil || !strings.HasPrefix(fp, "hmac:") {
		return ""
	}
	return fp
}

func (h *Handler) readLivePendingRemapFamilySnapshot(
	ctx context.Context,
	client *management.Client,
	family string,
) (livePendingRemapFamilySnapshot, error) {
	readCtx, cancel := context.WithTimeout(ctx, providerReconcileReadTimeout)
	defer cancel()

	fam := strings.TrimSpace(family)
	// Always use only the strong ETag bound to this exact StoredKeyGroups
	// response; never attach an ETag from a separate follow-up request, which
	// could bind a newer config version to an older group list.
	groups, etag, err := client.StoredKeyGroupsWithETag(readCtx, management.ConfigKeyFamily(fam))
	if err != nil {
		return livePendingRemapFamilySnapshot{}, err
	}
	snap := livePendingRemapFamilySnapshot{
		family:        fam,
		groups:        groups,
		configVersion: etag,
	}
	if fam == openAICompatibilityFamily {
		entries, projErr := management.EditableOpenAICompatibilityFromStoredGroups(groups)
		if projErr != nil {
			return livePendingRemapFamilySnapshot{}, projErr
		}
		snap.compatEntries = entries
		rawTokens := make([]string, len(entries))
		tokenCounts := make(map[string]int, len(entries))
		for i, entry := range entries {
			tok := openAICompatPendingRemapGroupToken(h.cipher, entry)
			rawTokens[i] = tok
			if tok != "" {
				tokenCounts[tok]++
			}
		}
		snap.liveTokens = make([]string, len(entries))
		snap.scopedTokens = make([]string, len(entries))
		for i, tok := range rawTokens {
			if tok == "" || tokenCounts[tok] > 1 {
				snap.liveTokens[i] = ""
				snap.scopedTokens[i] = ""
				snap.hasBlankTokens = true
				continue
			}
			snap.liveTokens[i] = tok
			snap.scopedTokens[i] = tok
		}
		return snap, nil
	}
	spec, ok := lookupProviderConfigFamily(fam)
	if !ok {
		return livePendingRemapFamilySnapshot{}, newProviderWriteError(http.StatusBadRequest, "unsupported provider family")
	}
	entries, projErr := management.EditableConfigAPIKeysFromStoredGroups(spec.Family, groups)
	if projErr != nil {
		return livePendingRemapFamilySnapshot{}, projErr
	}
	snap.nativeEntries = entries
	historyUnavailable := h.ensureSharedProviderAuthIndexesLoaded() != nil
	authCounts := make(map[string]int, len(entries))
	scopeCounts := make(map[string]int, len(entries))
	for _, entry := range entries {
		if idx := strings.TrimSpace(entry.AuthIndex); idx != "" {
			authCounts[idx]++
		}
		if scope := management.ConfigKeyMemberIdentityScope(spec.Family, entry); scope != "" {
			scopeCounts[scope]++
		}
	}
	snap.liveTokens = make([]string, len(entries))
	snap.scopedTokens = make([]string, len(entries))
	for i, entry := range entries {
		scope := management.ConfigKeyMemberIdentityScope(spec.Family, entry)
		if scope != "" && scopeCounts[scope] > 1 {
			snap.liveTokens[i] = ""
			snap.scopedTokens[i] = ""
			snap.hasBlankTokens = true
			continue
		}
		idx := strings.TrimSpace(entry.AuthIndex)
		shared := idx != "" && (historyUnavailable || authCounts[idx] > 1 || h.wasSharedAuthIndex(spec.Family, idx))
		scopedTok := providerNativeScopedMemberToken(h.cipher, spec.Family, idx, scope, true)
		tok := providerNativeScopedMemberToken(h.cipher, spec.Family, idx, scope, shared)
		if strings.TrimSpace(tok) == "" {
			snap.hasBlankTokens = true
		}
		snap.liveTokens[i] = strings.TrimSpace(tok)
		snap.scopedTokens[i] = strings.TrimSpace(scopedTok)
	}
	return snap, nil
}

func (h *Handler) inspectDeleteRemapAgainstSnapshot(
	item pendingConnectionRemap,
	snap livePendingRemapFamilySnapshot,
) (sourcePresent bool, prefixMatches bool, nextMatches bool) {
	if item.BeforeGroupFingerprint != "" && h.storedGroupsMatchFingerprint(snap.groups, item.BeforeGroupFingerprint) {
		sourcePresent = true
	} else if item.TargetFamily == openAICompatibilityFamily {
		sourcePresent = h.compatEntriesContainDeleteSource(snap.compatEntries, item)
	} else if spec, ok := lookupProviderConfigFamily(item.TargetFamily); ok {
		sourcePresent = h.storedGroupsContainNativeKeys(spec.Family, snap.groups, item.ExpectedKeys, true)
	}

	if item.TargetFamily == openAICompatibilityFamily {
		prefixMatches = h.matchesCompatPrefixSpecs(snap.compatEntries, item.ExpectedBeforeCompat)
		if len(item.ExpectedAfterCompat) > 0 {
			nextMatches = h.matchesCompatSuffixSpecs(snap.compatEntries, item.ExpectedIndex, item.ExpectedAfterCompat)
		} else if item.ExpectedNextCompat != nil {
			if item.ExpectedIndex >= 0 && item.ExpectedIndex < len(snap.compatEntries) {
				nextMatches = h.matchCompatExpectation(snap.compatEntries[item.ExpectedIndex], *item.ExpectedNextCompat)
			}
		} else {
			nextMatches = len(snap.compatEntries) == item.ExpectedIndex
		}
		return sourcePresent, prefixMatches, nextMatches
	}

	spec, ok := lookupProviderConfigFamily(item.TargetFamily)
	if !ok {
		return sourcePresent, false, false
	}
	prefixMatches = matchesNativePrefixSpecs(h.cipher, spec.Family, snap.nativeEntries, item.ExpectedBeforeKeys)
	if len(item.ExpectedAfterKeys) > 0 {
		nextMatches = matchesNativeSuffixSpecs(h.cipher, spec.Family, snap.nativeEntries, item.ExpectedIndex, item.ExpectedAfterKeys)
	} else if item.ExpectedNextKey != nil {
		if item.ExpectedIndex >= 0 && item.ExpectedIndex < len(snap.nativeEntries) {
			nextMatches = matchesPendingKeySpec(h.cipher, spec.Family, snap.nativeEntries[item.ExpectedIndex], *item.ExpectedNextKey)
		}
	} else {
		nextMatches = len(snap.nativeEntries) == item.ExpectedIndex
	}
	return sourcePresent, prefixMatches, nextMatches
}

func verifyPendingRemapResolvePreconditions(
	req resolvePendingProviderRemapRequest,
	snap livePendingRemapFamilySnapshot,
) error {
	if wantVer := strings.TrimSpace(req.ExpectedConfigVersion); wantVer != "" {
		if snap.configVersion == "" || !strings.EqualFold(wantVer, snap.configVersion) {
			return newProviderWriteErrorWithCode(
				http.StatusConflict,
				"CPA configuration changed since pending remaps were inspected; reload and confirm again",
				providerStaleIdentityCode,
			)
		}
	}
	if len(req.ExpectedMembershipTokens) > 0 {
		if len(req.ExpectedMembershipTokens) != len(snap.liveTokens) {
			return newProviderWriteErrorWithCode(
				http.StatusConflict,
				"remaining credentials in this provider family changed since inspection; reload and confirm again",
				providerStaleIdentityCode,
			)
		}
		for i, actual := range snap.liveTokens {
			want := strings.TrimSpace(req.ExpectedMembershipTokens[i])
			if want == "" || actual == "" {
				return newProviderWriteErrorWithCode(
					http.StatusConflict,
					"remaining credentials in this provider family changed or contain indistinguishable siblings; reload and confirm again",
					providerStaleIdentityCode,
				)
			}
			if want == actual {
				continue
			}
			scoped := ""
			if i < len(snap.scopedTokens) {
				scoped = snap.scopedTokens[i]
			}
			if strings.HasPrefix(want, "hmac:") && scoped != "" && want == scoped {
				continue
			}
			return newProviderWriteErrorWithCode(
				http.StatusConflict,
				"remaining credentials in this provider family changed since inspection; reload and confirm again",
				providerStaleIdentityCode,
			)
		}
	}
	return nil
}

func hasExplicitPendingRemapConfirmation(
	req resolvePendingProviderRemapRequest,
	snap livePendingRemapFamilySnapshot,
) bool {
	if len(snap.liveTokens) == 0 {
		return strings.TrimSpace(req.ExpectedConfigVersion) != "" && snap.configVersion != ""
	}
	if snap.hasBlankTokens {
		// Indistinguishable live siblings cannot be confirmed by tokens alone;
		// require pinning the live CPA config version ETag.
		return strings.TrimSpace(req.ExpectedConfigVersion) != "" && snap.configVersion != ""
	}
	return len(req.ExpectedMembershipTokens) > 0
}

// @Summary List pending provider metadata remaps
// @Description Inspect durable provider metadata remap intents awaiting gateway readback reconciliation, together with secret-free live CPA layout diagnostics so operators can verify state before resolving an ambiguous remap.
// @Tags Providers
// @Produce json
// @Security CookieAuth
// @Success 200 {object} PendingProviderRemapListResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Router /v1/management/providers/pending-remaps [get]
func (h *Handler) listPendingProviderRemaps(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")

	h.pendingRemapMu.Lock()
	loadErr := h.ensurePendingRemapsLoadedLocked(request.Context())
	queue := slices.Clone(h.pendingRemaps)
	h.pendingRemapMu.Unlock()
	if loadErr != nil {
		writeError(writer, http.StatusInternalServerError, "failed to load pending provider metadata reconciliations")
		return
	}

	remaps := make([]PendingProviderRemapDTO, 0, len(queue))
	if len(queue) == 0 {
		writeJSON(writer, http.StatusOK, PendingProviderRemapListResponseDTO{
			Remaps: remaps,
			Total:  0,
		})
		return
	}

	client, clientErr := h.capabilityClient(request.Context())
	snapshots := make(map[string]livePendingRemapFamilySnapshot)
	snapshotErrs := make(map[string]error)
	for _, item := range queue {
		famKey := strings.ToLower(strings.TrimSpace(item.TargetFamily))
		if _, seen := snapshots[famKey]; !seen {
			if _, hadErr := snapshotErrs[famKey]; !hadErr {
				if clientErr != nil || client == nil {
					snapshotErrs[famKey] = clientErr
				} else if snap, err := h.readLivePendingRemapFamilySnapshot(request.Context(), client, item.TargetFamily); err != nil {
					snapshotErrs[famKey] = err
				} else {
					snapshots[famKey] = snap
				}
			}
		}

		snap, ok := snapshots[famKey]
		manualReady := item.Committed
		if !manualReady && ok {
			manualReady, _ = h.canManuallyResolveUncommittedIntent(item, snap.configVersion)
		}
		var manualAllowedAt int64
		if !item.Committed && !h.canDiscardUncommittedIntent(item) {
			if ts := h.pendingIntentTerminalAtUnixMS(item); ts > 0 {
				manualAllowedAt = ts
			}
		}
		dto := PendingProviderRemapDTO{
			ID:                              item.ID,
			Kind:                            string(item.Kind),
			Committed:                       item.Committed,
			TargetFamily:                    item.TargetFamily,
			SourceFamily:                    item.SourceFamily,
			SourceID:                        item.SourceID,
			ExpectedIndex:                   item.ExpectedIndex,
			OldSize:                         item.OldSize,
			ExpectedFamilyLen:               item.ExpectedFamilyLen,
			WasTailGroup:                    item.WasTailGroup,
			PreparedAtUnixMS:                item.PreparedAtUnixMS,
			ManualResolutionReady:           manualReady,
			ManualResolutionAllowedAtUnixMS: manualAllowedAt,
			Status:                          pendingRemapStatusPending,
		}
		if !ok {
			dto.Status = pendingRemapStatusGatewayUnavailable
			remaps = append(remaps, dto)
			continue
		}

		liveCount := snap.liveCount()
		dto.ConfigVersion = snap.configVersion
		dto.LiveFamilyCount = &liveCount
		dto.LiveMembershipTokens = slices.Clone(snap.liveTokens)

		if item.Kind == pendingRemapDelete {
			srcPresent, prefixOK, nextOK := h.inspectDeleteRemapAgainstSnapshot(item, snap)
			dto.SourcePresent = &srcPresent
			dto.PrefixMatches = &prefixOK
			dto.NextMatches = &nextOK
			oversized := item.ExpectedFamilyLen != nil && liveCount > *item.ExpectedFamilyLen
			requiresManual := !item.Committed && item.RequireManualUncommittedDeleteConfirm
			switch {
			case !srcPresent && !requiresManual && prefixOK && nextOK && (item.Committed || !oversized):
				dto.Status = pendingRemapStatusReadyForReconcile
			case !srcPresent && (requiresManual || oversized || !prefixOK || !nextOK):
				dto.Status = pendingRemapStatusAmbiguousDelete
			default:
				dto.Status = pendingRemapStatusPending
			}
		}
		remaps = append(remaps, dto)
	}

	writeJSON(writer, http.StatusOK, PendingProviderRemapListResponseDTO{
		Remaps: remaps,
		Total:  len(remaps),
	})
}

// @Summary Resolve a pending provider metadata remap
// @Description Operator-triggered audited resolution for a pending provider metadata remap. Re-reads CPA's stored groups and remaining membership under the provider write gate, validates optional config-version and membership-token preconditions, and either runs automatic reconciliation (`reconcile`), applies a delete overlay shift (`apply_shift`), or discards the intent (`discard`) atomically in SQLite.
// @Tags Providers
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param id path string true "Pending remap ID"
// @Param body body resolvePendingProviderRemapRequest true "Resolution action and optional preconditions"
// @Success 200 {object} ResolvePendingProviderRemapResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/providers/pending-remaps/{id}/resolve [post]
func (h *Handler) resolvePendingProviderRemap(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	remapID := strings.TrimSpace(chi.URLParam(request, "id"))
	if remapID == "" {
		writeError(writer, http.StatusBadRequest, "pending remap id is required")
		return
	}
	var req resolvePendingProviderRemapRequest
	if err := decodeManagementJSON(writer, request, 64*1024, &req); err != nil {
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case pendingRemapActionReconcile, pendingRemapActionApplyShift, pendingRemapActionDiscard:
	default:
		writeError(writer, http.StatusBadRequest, "action must be one of reconcile, apply_shift, or discard")
		return
	}

	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}

	auditDetails := map[string]any{
		"remap_id": remapID,
		"action":   action,
	}
	if err := h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "attempt", auditDetails); err != nil {
		writeAuditFailure(writer, "audit failure; pending remap resolution aborted")
		return
	}

	ctx := request.Context()
	if err := h.providerWrites.acquire(ctx); err != nil {
		_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
		writeProviderWriteError(writer, err)
		return
	}
	defer h.providerWrites.release()

	// Do not flush queued coordinator writes before resolving the pending remap
	// that may itself be gating the family; simply inspect the pending queue.
	h.pendingRemapMu.Lock()
	loadErr := h.ensurePendingRemapsLoadedLocked(ctx)
	queue := slices.Clone(h.pendingRemaps)
	h.pendingRemapMu.Unlock()
	if loadErr != nil {
		_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
		writeError(writer, http.StatusInternalServerError, "failed to load pending provider metadata reconciliations")
		return
	}

	targetIdx := -1
	for i := range queue {
		if queue[i].ID == remapID {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
		writeError(writer, http.StatusNotFound, "pending provider metadata remap not found")
		return
	}
	item := queue[targetIdx]
	auditDetails["kind"] = string(item.Kind)
	auditDetails["target_family"] = item.TargetFamily
	auditDetails["committed"] = item.Committed
	if item.SourceFamily != "" {
		auditDetails["source_family"] = item.SourceFamily
	}

	// Enforce FIFO resolution order per affected family so a later remap cannot
	// be resolved ahead of an earlier pending remap for the same family.
	affected := []string{item.TargetFamily}
	if item.SourceFamily != "" {
		affected = append(affected, item.SourceFamily)
	}
	for i := 0; i < targetIdx; i++ {
		if queue[i].affectsAny(affected) {
			_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
			writeProviderWriteError(writer, newProviderWriteErrorWithCode(
				http.StatusConflict,
				"an earlier pending remap for this provider family must be resolved first",
				providerMetadataUnverifiedCode,
			))
			return
		}
	}

	snap, err := h.readLivePendingRemapFamilySnapshot(ctx, client, item.TargetFamily)
	if err != nil {
		_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
		writeProviderWriteError(writer, err)
		return
	}
	if err := verifyPendingRemapResolvePreconditions(req, snap); err != nil {
		_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
		writeProviderWriteError(writer, err)
		return
	}

	nextPending := make([]pendingConnectionRemap, 0, len(queue)-1)
	nextPending = append(nextPending, queue[:targetIdx]...)
	nextPending = append(nextPending, queue[targetIdx+1:]...)
	nextPendingJSON, err := encodePendingRemaps(nextPending)
	if err != nil {
		_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
		writeError(writer, http.StatusInternalServerError, "failed to encode remaining pending provider metadata reconciliations")
		return
	}
	extraDocs := map[string]string{
		repository.PreferencePendingProviderRemaps: nextPendingJSON,
	}

	var outcome string
	switch action {
	case pendingRemapActionReconcile:
		res, commitErr := h.tryCommitPendingRemap(ctx, client, item, extraDocs)
		switch res {
		case remapApplied:
			if commitErr != nil {
				_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
				writeProviderWriteError(writer, commitErr)
				return
			}
			outcome = "applied"
		case remapDiscarded:
			if h.repo != nil {
				sqliteCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
				err = h.repo.PutPreference(sqliteCtx, repository.PreferencePendingProviderRemaps, nextPendingJSON)
				cancel()
				if err != nil {
					_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
					writeError(writer, http.StatusInternalServerError, "failed to clear pending provider metadata reconciliation")
					return
				}
			}
			outcome = "discarded"
		default:
			_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
			writeProviderWriteError(writer, newProviderWriteErrorWithCode(
				http.StatusConflict,
				"gateway layout still cannot be reconciled automatically; inspect live providers and explicitly resolve with apply_shift or discard",
				providerMetadataUnverifiedCode,
			))
			return
		}

	case pendingRemapActionApplyShift:
		if item.Kind != pendingRemapDelete {
			_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
			writeError(writer, http.StatusBadRequest, "apply_shift is only supported for pending delete remaps")
			return
		}
		if item.OldSize <= 0 {
			_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
			writeError(writer, http.StatusBadRequest, "pending delete remap has an invalid span")
			return
		}
		if okReady, reason := h.canManuallyResolveUncommittedIntent(item, snap.configVersion); !okReady {
			_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
			writeProviderWriteError(writer, newProviderWriteErrorWithCode(
				http.StatusConflict,
				reason,
				providerMetadataUnverifiedCode,
			))
			return
		}
		if !hasExplicitPendingRemapConfirmation(req, snap) {
			_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
			writeProviderWriteError(writer, newProviderWriteErrorWithCode(
				http.StatusConflict,
				"applying a delete overlay shift requires confirming the live layout via expected_membership_tokens (or expected_config_version when empty or indistinguishable)",
				providerStaleIdentityCode,
			))
			return
		}
		sourcePresent, prefixMatches, nextMatches := h.inspectDeleteRemapAgainstSnapshot(item, snap)
		if sourcePresent {
			_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
			writeProviderWriteError(writer, newProviderWriteErrorWithCode(
				http.StatusConflict,
				"cannot apply delete overlay shift while the original credential group is still present in CPA",
				providerStaleIdentityCode,
			))
			return
		}
		if !prefixMatches {
			_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
			writeProviderWriteError(writer, newProviderWriteErrorWithCode(
				http.StatusConflict,
				"preceding credentials before the recorded delete index changed or shifted; verify overlay alignment manually and discard this remap instead of shifting at the recorded index",
				providerStaleIdentityCode,
			))
			return
		}
		if !nextMatches {
			_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
			writeProviderWriteError(writer, newProviderWriteErrorWithCode(
				http.StatusConflict,
				"surviving credentials after the recorded delete index changed or reordered (or tail family length did not shrink); verify overlay alignment manually and use discard instead of shifting",
				providerStaleIdentityCode,
			))
			return
		}
		// Never allow a legacy delete intent that omitted ExpectedAfter* to
		// shift unverified positions beyond the single immediate successor.
		hasSuffixRecord := len(item.ExpectedAfterKeys) > 0
		if item.TargetFamily == openAICompatibilityFamily {
			hasSuffixRecord = len(item.ExpectedAfterCompat) > 0
		}
		if !hasSuffixRecord && !item.WasTailGroup && snap.liveCount() > item.ExpectedIndex+1 {
			_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
			writeProviderWriteError(writer, newProviderWriteErrorWithCode(
				http.StatusConflict,
				"this pending delete remap predates full-suffix tracking and cannot verify later surviving positions; verify overlay alignment manually and use discard instead of shifting",
				providerStaleIdentityCode,
			))
			return
		}
		if item.ExpectedFamilyLen != nil && snap.liveCount() > *item.ExpectedFamilyLen && snap.hasBlankTokens {
			_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
			writeProviderWriteError(writer, newProviderWriteErrorWithCode(
				http.StatusConflict,
				"live family did not shrink and contains indistinguishable siblings, so apply_shift cannot distinguish a real delete from an in-place edit; verify overlays manually and use discard",
				providerStaleIdentityCode,
			))
			return
		}
		if item.ExpectedIndex < 0 || item.ExpectedIndex > snap.liveCount() {
			_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
			writeProviderWriteError(writer, newProviderWriteErrorWithCode(
				http.StatusConflict,
				"recorded delete index exceeds the current live family size; inspect and discard or re-align overlays manually",
				providerStaleIdentityCode,
			))
			return
		}

		overlayCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
		var commitErr error
		if item.TargetFamily == openAICompatibilityFamily {
			commitErr = h.shiftProviderMetadataAfterDeleteWithExtras(overlayCtx, openAICompatIDPrefix, item.ExpectedIndex, extraDocs)
		} else if spec, ok := lookupProviderConfigFamily(item.TargetFamily); ok {
			commitErr = h.rekeyProviderConnectionMetadataWithExtras(overlayCtx, spec.IDPrefix, item.ExpectedIndex, item.OldSize, nil, nil, providerMetadataEdit{}, extraDocs)
		} else {
			commitErr = newProviderWriteError(http.StatusBadRequest, "unsupported provider family")
		}
		cancel()
		if commitErr != nil {
			_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
			writeProviderWriteError(writer, commitErr)
			return
		}
		outcome = "applied"

	case pendingRemapActionDiscard:
		if okReady, reason := h.canManuallyResolveUncommittedIntent(item, snap.configVersion); !okReady {
			_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
			writeProviderWriteError(writer, newProviderWriteErrorWithCode(
				http.StatusConflict,
				reason,
				providerMetadataUnverifiedCode,
			))
			return
		}
		if !hasExplicitPendingRemapConfirmation(req, snap) {
			_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
			writeProviderWriteError(writer, newProviderWriteErrorWithCode(
				http.StatusConflict,
				"discarding a pending remap requires confirming the live layout via expected_membership_tokens (or expected_config_version when empty or indistinguishable)",
				providerStaleIdentityCode,
			))
			return
		}
		if h.repo != nil {
			sqliteCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
			err = h.repo.PutPreference(sqliteCtx, repository.PreferencePendingProviderRemaps, nextPendingJSON)
			cancel()
			if err != nil {
				_ = h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "failure", auditDetails)
				writeError(writer, http.StatusInternalServerError, "failed to clear pending provider metadata reconciliation")
				return
			}
		}
		outcome = "discarded"
	}

	h.removePendingConnectionRemapInMemory(remapID)
	h.pendingRemapMu.Lock()
	remainingCount := len(h.pendingRemaps)
	h.pendingRemapMu.Unlock()
	h.providerKeyMasks.invalidate()
	h.identityArchive.reset()
	h.invalidateCoordinator("management-providers", "management-providers-sanitized", "management-routing", "management-config", stateScopeIdentityDirectory)
	if outcome == "applied" && h.pricing != nil {
		h.pricing.NotifyModelsChanged()
	}

	auditDetails["outcome"] = outcome
	if err := h.recordAudit(request, "provider.pending_remap.resolve", "provider_pending_remap", remapID, "success", auditDetails); err != nil && h.logger != nil {
		h.logger.Warn("failed to record pending remap resolution audit completion", "error", err.Error(), "id", remapID)
	}

	writeJSON(writer, http.StatusOK, ResolvePendingProviderRemapResponseDTO{
		Status:    "ok",
		ID:        remapID,
		Action:    action,
		Outcome:   outcome,
		Remaining: remainingCount,
	})
}
