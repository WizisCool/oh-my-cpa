package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/operations"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
	"github.com/oh-my-cpa/oh-my-cpa/internal/statecoord"
)

// The routing board is a configuration surface: CPA's priority tiers, weights and
// routing settings as one arrangement the operator rearranges and applies as a
// plan. It reads what CPA is configured to do; the dashboard's live routing panel
// shows what it did.

// ROUTING_MODELS_BUDGET bounds the per-credential model reads behind the model
// lens. A credential not read within it is reported unknown, never ineligible.
const ROUTING_MODELS_BUDGET = 10 * time.Second

type routingWeightDTO struct {
	Index     int    `json:"index"`
	AuthIndex string `json:"auth_index,omitempty"`
	Weight    *int64 `json:"weight"`
}

type routingMemberDTO struct {
	Key           string             `json:"key"`
	Kind          string             `json:"kind"`
	ID            string             `json:"id"`
	Family        string             `json:"family"`
	OAuthProvider string             `json:"oauth_provider,omitempty"`
	Name          string             `json:"name"`
	Prefix        string             `json:"prefix,omitempty"`
	Priority      int                `json:"priority"`
	Weights       []routingWeightDTO `json:"weights"`
	KeyCount      int                `json:"key_count"`
	IsDisabled    bool               `json:"is_disabled"`
	IsUnavailable bool               `json:"is_unavailable"`
	IsRuntimeOnly bool               `json:"is_runtime_only"`
}

type routingSettingsDTO struct {
	Strategy                      string `json:"strategy"`
	SessionAffinity               bool   `json:"session_affinity"`
	SessionAffinityTTL            string `json:"session_affinity_ttl"`
	RequestRetry                  int64  `json:"request_retry"`
	MaxRetryCredentials           int64  `json:"max_retry_credentials"`
	MaxRetryInterval              int64  `json:"max_retry_interval"`
	DisableCooling                bool   `json:"disable_cooling"`
	TransientErrorCooldownSeconds int64  `json:"transient_error_cooldown_seconds"`
	CooldownStatusCode            int64  `json:"cooldown_status_code"`
	ForceModelPrefix              bool   `json:"force_model_prefix"`
}

type routingBoardDTO struct {
	Revision string             `json:"revision"`
	Settings routingSettingsDTO `json:"settings"`
	Members  []routingMemberDTO `json:"members"`
	Partial  []string           `json:"partial"`
}

type routingResultDTO struct {
	Key    string `json:"key"`
	Status string `json:"status"`
	Code   string `json:"code,omitempty"`
}

type routingOutcomeDTO struct {
	IsComplete bool               `json:"is_complete"`
	Results    []routingResultDTO `json:"results"`
	Board      *routingBoardDTO   `json:"board,omitempty"`
}

type routingModelsDTO struct {
	// Models lists, per member key, the model names a client can request from it.
	Models map[string][]string `json:"models"`
	// Unknown names the members whose models could not be read.
	Unknown []string `json:"unknown"`
}

// SessionAffinityReleaseResponseDTO reports how many sticky session-affinity bindings were released.
type SessionAffinityReleaseResponseDTO struct {
	Status       string `json:"status"`
	SessionID    string `json:"session_id,omitempty"`
	AuthIndex    string `json:"auth_index,omitempty"`
	Removed      int    `json:"removed"`
	CacheRemoved int    `json:"cache_removed"`
	LCPRemoved   int    `json:"lcp_removed"`
	Active       bool   `json:"active"`
}

func projectRoutingBoard(board operations.RoutingBoard) routingBoardDTO {
	settings := board.Settings
	dto := routingBoardDTO{
		Revision: board.Revision,
		Settings: routingSettingsDTO{
			Strategy:                      settings.Strategy,
			SessionAffinity:               settings.SessionAffinity,
			SessionAffinityTTL:            settings.SessionAffinityTTL,
			RequestRetry:                  settings.RequestRetry,
			MaxRetryCredentials:           settings.MaxRetryCredentials,
			MaxRetryInterval:              settings.MaxRetryInterval,
			DisableCooling:                settings.DisableCooling,
			TransientErrorCooldownSeconds: settings.TransientErrorCooldownSeconds,
			CooldownStatusCode:            settings.CooldownStatusCode,
			ForceModelPrefix:              settings.ForceModelPrefix,
		},
		Members: make([]routingMemberDTO, 0, len(board.Members)),
		Partial: append([]string{}, board.Partial...),
	}
	for _, member := range board.Members {
		weights := make([]routingWeightDTO, 0, len(member.Weights))
		for _, weight := range member.Weights {
			weights = append(weights, routingWeightDTO{Index: weight.Index, AuthIndex: weight.AuthIndex, Weight: weight.Weight})
		}
		dto.Members = append(dto.Members, routingMemberDTO{
			Key: member.Key, Kind: member.Kind, ID: member.ID, Family: member.Family, OAuthProvider: member.OAuthProvider, Name: member.Name,
			Prefix: member.Prefix, Priority: member.Priority, Weights: weights, KeyCount: member.KeyCount,
			IsDisabled: member.IsDisabled, IsUnavailable: member.IsUnavailable, IsRuntimeOnly: member.IsRuntimeOnly,
		})
	}
	return dto
}

func projectRoutingOutcome(outcome operations.RoutingOutcome) routingOutcomeDTO {
	dto := routingOutcomeDTO{IsComplete: outcome.IsComplete, Results: make([]routingResultDTO, 0, len(outcome.Results))}
	for _, result := range outcome.Results {
		dto.Results = append(dto.Results, routingResultDTO(result))
	}
	if outcome.Board != nil {
		board := projectRoutingBoard(*outcome.Board)
		dto.Board = &board
	}
	return dto
}

func priorityValue(priority *int) int {
	if priority == nil {
		return 0
	}
	return *priority
}

func weightValue(weight *int) *int64 {
	if weight == nil {
		return nil
	}
	value := int64(*weight)
	return &value
}

// assembleRoutingBoard builds the routing board from pre-loaded CPA slices and local display names.
func (h *Handler) assembleRoutingBoard(
	ctx context.Context,
	settings management.RoutingSettings,
	familyEntries [][]management.ConfigAPIKey,
	familyPartial []string,
	compat []management.OpenAICompatibility,
	compatFailed bool,
	authFiles []management.AuthFile,
	authFilesFailed bool,
) operations.RoutingBoard {
	customNames := h.loadProviderNames(ctx)
	members := make([]operations.RoutingMember, 0, len(compat)+len(authFiles)+8)
	partial := make([]string, 0, len(familyPartial)+2)
	partial = append(partial, familyPartial...)

	for idx, spec := range providerConfigFamilies {
		entries := familyEntries[idx]
		if len(entries) == 0 {
			continue
		}
		// The rows are the provider list's rows, so a card carries the same id and
		// name the provider page shows.
		for index, item := range configKeyProviderItems(spec, entries, customNames) {
			entry := entries[index]
			members = append(members, operations.RoutingMember{
				Key: operations.RoutingKey(operations.ROUTING_MEMBER_PROVIDER, item.ID), Kind: operations.ROUTING_MEMBER_PROVIDER,
				ID: item.ID, Family: item.Family, Name: item.Name, Prefix: entry.Prefix, Priority: priorityValue(entry.Priority),
				Weights: []operations.RoutingWeight{{
					Index:         0,
					AuthIndex:     entry.AuthIndex,
					IdentityToken: h.routingNativeKeyToken(spec.Family, entry),
					Weight:        weightValue(entry.Weight),
				}},
				KeyCount:   1,
				IsDisabled: item.Disabled,
			})
		}
	}

	if compatFailed {
		partial = append(partial, openAICompatibilityFamily)
	} else {
		for index, entry := range compat {
			id := fmt.Sprintf("%s%d", openAICompatIDPrefix, index)
			name := firstNonEmpty(customNames[id], entry.Name, "OpenAI Compatible")
			weights := make([]operations.RoutingWeight, 0, len(entry.APIKeyEntries))
			for keyIndex, key := range entry.APIKeyEntries {
				weights = append(weights, operations.RoutingWeight{
					Index:         keyIndex,
					AuthIndex:     key.AuthIndex,
					IdentityToken: h.routingCompatKeyToken(entry.Name, key),
					Weight:        weightValue(key.Weight),
				})
			}
			members = append(members, operations.RoutingMember{
				Key: operations.RoutingKey(operations.ROUTING_MEMBER_PROVIDER, id), Kind: operations.ROUTING_MEMBER_PROVIDER,
				ID: id, Family: openAICompatibilityFamily, Name: name, Prefix: entry.Prefix, Priority: priorityValue(entry.Priority),
				Weights: weights, KeyCount: len(entry.APIKeyEntries) + len(entry.LegacyAPIKeys), IsDisabled: entry.Disabled,
			})
		}
	}

	if authFilesFailed {
		partial = append(partial, "auth-files")
	} else {
		displayNames := map[string]string{}
		if h.repo != nil {
			if stored, err := h.repo.ListCredentialDisplayNames(ctx, defaultInstanceID()); err == nil {
				for name, entry := range stored {
					displayNames[name] = entry.DisplayName
				}
			}
		}
		for _, file := range authFiles {
			if strings.TrimSpace(file.Name) == "" {
				continue
			}
			members = append(members, operations.RoutingMember{
				Key: operations.RoutingKey(operations.ROUTING_MEMBER_CREDENTIAL, file.Name), Kind: operations.ROUTING_MEMBER_CREDENTIAL,
				ID:            file.Name,
				Family:        strings.ToLower(firstNonEmpty(file.Provider, file.Type)),
				OAuthProvider: projectOAuthEntryIdentifier(file.OAuthProvider),
				Name:          boundedText(firstNonEmpty(displayNames[file.Name], file.Label, file.Name), managementAuthFileFieldLimit),
				// CPA reports no priority as absent, which it runs as 0.
				Priority:      file.Priority,
				Weights:       []operations.RoutingWeight{{Index: 0, AuthIndex: file.AuthIndex, Weight: file.Weight}},
				KeyCount:      1,
				IsDisabled:    file.Disabled,
				IsUnavailable: file.Unavailable,
				IsRuntimeOnly: file.RuntimeOnly,
			})
		}
	}
	return operations.NewRoutingBoard(settings, members, partial)
}

// readRoutingBoard assembles every schedulable credential with its priority and
// weights from live CPA endpoints in parallel.
func (h *Handler) readRoutingBoard(ctx context.Context, client *management.Client) (operations.RoutingBoard, error) {
	board, _, _, err := h.readRoutingBoardWithRaw(ctx, client)
	return board, err
}

// readRoutingBoardWithRaw fetches the live routing board together with the raw
// editable provider slices so patchRouting can build its ConfigChanges without
// re-reading every edited provider family from CPA. On real CPA v8 gateways it
// collapses 10 parallel requests (9 ConfigV8 locks) into 2 parallel requests
// (ConfigView + AuthFiles, 1 ConfigV8 lock).
func (h *Handler) readRoutingBoardWithRaw(
	ctx context.Context,
	client *management.Client,
) (operations.RoutingBoard, [][]management.ConfigAPIKey, []management.OpenAICompatibility, error) {
	fetchCtx, cancelFetch := context.WithCancel(ctx)
	defer cancelFetch()

	var (
		configView map[string]any
		configMeta management.ResponseMeta
		configErr  error
		files      management.AuthFilesResponse
		filesErr   error
		firstWG    sync.WaitGroup
	)
	firstWG.Go(func() {
		configView, configMeta, configErr = client.ConfigView(fetchCtx)
		if configErr != nil {
			cancelFetch()
		}
	})
	firstWG.Go(func() {
		files, filesErr = client.AuthFiles(management.WithFreshAuthFiles(fetchCtx))
	})
	firstWG.Wait()
	if configErr != nil {
		return operations.RoutingBoard{}, nil, nil, configErr
	}

	settings := management.RoutingSettingsFromView(configView)
	familyEntries := make([][]management.ConfigAPIKey, len(providerConfigFamilies))
	familyPartial := make([]string, 0)
	var (
		compat    []management.OpenAICompatibility
		compatErr error
	)

	if apiKeysView, configETag, ok := client.ResolveAuthoritativeAPIKeysView(fetchCtx, configView, configMeta.Header.Get("ETag")); ok {
		for idx, spec := range providerConfigFamilies {
			entries, err := management.EditableConfigAPIKeysFromView(apiKeysView, configETag, spec.Family)
			if err != nil {
				familyPartial = append(familyPartial, string(spec.Family))
				continue
			}
			familyEntries[idx] = entries
		}
		compat, compatErr = management.EditableOpenAICompatibilityFromView(apiKeysView, configETag)
	} else {
		// Legacy or partial mock gateway: fetch subpath slices in parallel while
		// reusing settings and auth files already retrieved above.
		familyErrs := make([]error, len(providerConfigFamilies))
		var subWG sync.WaitGroup
		subWG.Add(1 + len(providerConfigFamilies))
		for idx, spec := range providerConfigFamilies {
			go func(i int, fam management.ConfigKeyFamily) {
				defer subWG.Done()
				familyEntries[i], familyErrs[i] = client.EditableConfigAPIKeys(fetchCtx, fam)
			}(idx, spec.Family)
		}
		go func() {
			defer subWG.Done()
			compat, compatErr = client.EditableOpenAICompatibility(fetchCtx)
		}()
		subWG.Wait()
		for idx, spec := range providerConfigFamilies {
			if familyErrs[idx] != nil {
				if !management.IsMissingCapability(familyErrs[idx]) {
					familyPartial = append(familyPartial, string(spec.Family))
				}
				familyEntries[idx] = nil
			}
		}
	}

	board := h.assembleRoutingBoard(ctx, settings, familyEntries, familyPartial, compat, compatErr != nil, files.Files, filesErr != nil)
	if compatErr != nil {
		compat = nil
	}
	return board, familyEntries, compat, nil
}

// readRoutingBoardProjected reads the routing board from StateCoordinator in <1ms
// when all provider families loaded cleanly, avoiding 10 upstream CPA round trips
// on every Routing page load. When any provider family failed in the projection,
// it falls back to readRoutingBoard so GET and PATCH apply identical
// IsMissingCapability classification and produce matching board revisions.
func (h *Handler) readRoutingBoardProjected(ctx context.Context, client *management.Client) (operations.RoutingBoard, error) {
	if h.stateCoord != nil {
		envelope, err := statecoord.ProjectTyped(ctx, h.stateCoord, func(state projectedConfigState, _ uint64) (operations.RoutingBoard, error) {
			if state.IsBaselineUnknown || state.ProviderSliceFailed || len(state.FailedProviderFamilies) > 0 {
				return operations.RoutingBoard{}, errStateSliceUnavailable
			}
			familyEntries := make([][]management.ConfigAPIKey, len(providerConfigFamilies))
			for idx, spec := range providerConfigFamilies {
				familyEntries[idx] = state.ConfigFamilies[spec.Family]
			}
			return h.assembleRoutingBoard(
				ctx,
				state.RoutingSettings,
				familyEntries,
				nil,
				state.OpenAICompat,
				state.OpenAISliceFailed,
				state.AuthFiles,
				state.AuthFilesUnavailable,
			), nil
		})
		if err == nil {
			return envelope.Data, nil
		}
	}
	return h.readRoutingBoard(ctx, client)
}

// @Summary Get routing board
// @Description Return CPA routing settings, provider/credential priorities and weights, and board revision.
// @Tags Routing
// @Produce json
// @Security CookieAuth
// @Param fresh query bool false "Bypass projected state cache and read routing board directly from CPA"
// @Param If-None-Match header string false "ETag from a previous response"
// @Success 200 {object} routingBoardDTO
// @Success 304 "Not Modified"
// @Failure 401 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/routing [get]
func (h *Handler) getRouting(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	freshParam := strings.TrimSpace(request.URL.Query().Get("fresh"))
	wantFresh := strings.EqualFold(freshParam, "1") || strings.EqualFold(freshParam, "true")
	var (
		board operations.RoutingBoard
		err   error
	)
	if wantFresh {
		board, err = h.readRoutingBoard(request.Context(), client)
	} else {
		board, err = h.readRoutingBoardProjected(request.Context(), client)
	}
	if err != nil {
		writeCPAFacadeError(writer, err)
		return
	}
	dto := projectRoutingBoard(board)
	if len(board.Partial) > 0 {
		writeJSON(writer, http.StatusOK, dto)
		return
	}
	h.writePrivateCachedJSON(writer, request, "management-routing", dto)
}

// managementRoutingBodyLimit bounds one routing rearrangement plan.
const managementRoutingBodyLimit = 2 * 1024 * 1024

// @Summary Apply routing plan
// @Description Apply updated routing settings, provider weights/priorities, and credential priorities under revision guard.
// @Tags Routing
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param body body operations.RoutingPlan true "Routing rearrangement plan"
// @Success 200 {object} routingOutcomeDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/routing [patch]
func (h *Handler) patchRouting(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	var submitted operations.RoutingPlan
	if err := decodeManagementJSON(writer, request, managementRoutingBodyLimit, &submitted); err != nil {
		return
	}
	plan, err := operations.NormalizeRoutingPlan(submitted)
	if err != nil {
		writeRoutingError(writer, err)
		return
	}
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	outcome, err := h.applyRoutingPlan(request.Context(), client, plan, func(action, targetType, targetID, result string, details map[string]any) error {
		return h.recordAudit(request, action, targetType, targetID, result, details)
	})
	if err != nil {
		writeRoutingError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, projectRoutingOutcome(outcome))
}

func writeRoutingError(writer http.ResponseWriter, err error) {
	var detailed interface{ FailureDetail() string }
	switch {
	case errors.As(err, &detailed):
		writeJSON(writer, http.StatusBadRequest, map[string]string{"error": detailed.FailureDetail(), "code": "invalid_parameters"})
	case errors.Is(err, operations.ErrRoutingConflict):
		writeJSON(writer, http.StatusConflict, map[string]string{"error": "the routing board changed; reload and arrange again", "code": "routing_conflict"})
	case errors.Is(err, operations.ErrRoutingNoChanges):
		writeJSON(writer, http.StatusBadRequest, map[string]string{"error": "the plan matches the current routing", "code": "routing_no_changes"})
	case errors.Is(err, management.ErrInvalidConfigChange):
		writeJSON(writer, http.StatusBadRequest, map[string]string{"error": err.Error(), "code": "config_invalid_change"})
	default:
		writeProviderWriteError(writer, err)
	}
}

// routingCredentialEdit is one credential's changed fields, in plan order.
type routingCredentialEdit struct {
	member operations.RoutingMember
	fields map[string]any
}

// applyRoutingPlan applies a plan prepared against the board's revision.
//
// The provider priorities and weights and the routing settings are one
// configuration change set: one encrypted pre-write copy and one CPA write
// guarded by the stored file's version. Credentials live in their own files, so
// each is patched and read back in turn. The two halves cannot be one upstream
// transaction; the outcome reports each target separately and stops at the
// first credential that fails, rather than promising a rollback CPA cannot do.
func (h *Handler) applyRoutingPlan(ctx context.Context, client *management.Client, plan operations.NormalizedRoutingPlan, audit providerAudit) (operations.RoutingOutcome, error) {
	if err := h.providerWrites.acquire(ctx); err != nil {
		return operations.RoutingOutcome{}, err
	}
	defer h.providerWrites.release()
	h.configMu.Lock()
	defer h.configMu.Unlock()

	if err := h.flushCoordinatorWithinGate(ctx); err != nil {
		return operations.RoutingOutcome{}, err
	}

	board, rawFamilies, rawCompat, err := h.readRoutingBoardWithRaw(ctx, client)
	if err != nil {
		return operations.RoutingOutcome{}, err
	}
	if !strings.EqualFold(board.Revision, plan.Revision) {
		// Invalidate cached projections when CPA has moved ahead so subsequent
		// routing GET reads reconcile immediately against live upstream state.
		h.invalidateCoordinator(stateConfigScopes...)
		return operations.RoutingOutcome{}, operations.ErrRoutingConflict
	}

	settingKeys := make([]string, 0, len(plan.Settings))
	for key, value := range plan.Settings {
		if value != operations.RoutingSettingValue(board.Settings, key) {
			settingKeys = append(settingKeys, key)
		}
	}
	sort.Strings(settingKeys)

	providerEdits := map[string]map[int]operations.RoutingMemberEdit{}
	providerKeys := make([]string, 0)
	credentialEdits := make([]routingCredentialEdit, 0)
	for _, edit := range plan.Members {
		member, ok := board.Member(edit.Key)
		if !ok {
			return operations.RoutingOutcome{}, operations.ErrRoutingConflict
		}
		edit = effectiveRoutingEdit(member, edit)
		if edit.Priority == nil && len(edit.Weights) == 0 {
			continue
		}
		for _, weight := range edit.Weights {
			if weight.Index >= len(member.Weights) {
				return operations.RoutingOutcome{}, operations.ErrRoutingConflict
			}
		}
		if member.Kind == operations.ROUTING_MEMBER_CREDENTIAL {
			if member.IsRuntimeOnly {
				return operations.RoutingOutcome{}, routingInvalid("credential " + member.ID + " has no file to store routing in")
			}
			fields := map[string]any{}
			if edit.Priority != nil {
				fields["priority"] = *edit.Priority
			}
			if len(edit.Weights) > 0 {
				if weight := edit.Weights[0].Weight; weight != nil {
					fields["weight"] = *weight
				} else {
					fields["weight"] = nil
				}
			}
			credentialEdits = append(credentialEdits, routingCredentialEdit{member: member, fields: fields})
			continue
		}
		family, index, err := parseProviderID(member.ID)
		if err != nil {
			return operations.RoutingOutcome{}, operations.ErrRoutingConflict
		}
		if providerEdits[family] == nil {
			providerEdits[family] = map[int]operations.RoutingMemberEdit{}
		}
		providerEdits[family][index] = edit
		providerKeys = append(providerKeys, member.Key)
	}
	if len(settingKeys) == 0 && len(providerKeys) == 0 && len(credentialEdits) == 0 {
		return operations.RoutingOutcome{}, operations.ErrRoutingNoChanges
	}

	changes, err := h.routingConfigChanges(ctx, client, board, rawFamilies, rawCompat, providerEdits)
	if err != nil {
		return operations.RoutingOutcome{}, err
	}
	for _, key := range settingKeys {
		path := management.ROUTING_SETTING_PATHS[key]
		if value := plan.Settings[key]; value == nil {
			changes = append(changes, management.ConfigChange{Path: path, Remove: true})
		} else {
			changes = append(changes, management.ConfigChange{Path: path, Value: value})
		}
	}
	paths := make([]string, 0, len(changes))
	for _, change := range changes {
		paths = append(paths, strings.Join(change.Path, "."))
	}
	credentialNames := make([]string, 0, len(credentialEdits))
	for _, edit := range credentialEdits {
		credentialNames = append(credentialNames, edit.member.ID)
	}
	if auditErr := audit("routing.apply", "routing", "board", "attempt", map[string]any{"revision": board.Revision, "paths": paths, "credentials": credentialNames}); auditErr != nil {
		return operations.RoutingOutcome{}, newProviderWriteError(http.StatusInternalServerError, "audit failure; routing plan aborted")
	}

	results := make([]operations.RoutingResult, 0, len(providerKeys)+len(credentialEdits)+1)
	configKeys := append([]string{}, providerKeys...)
	if len(settingKeys) > 0 {
		configKeys = append([]string{operations.ROUTING_SETTINGS_KEY}, configKeys...)
	}
	markAll := func(keys []string, status, code string) {
		for _, key := range keys {
			results = append(results, operations.RoutingResult{Key: key, Status: status, Code: code})
		}
	}
	pendingCredentials := func(from int) []string {
		keys := make([]string, 0, len(credentialEdits)-from)
		for _, edit := range credentialEdits[from:] {
			keys = append(keys, edit.member.Key)
		}
		return keys
	}

	isComplete := true
	if len(changes) > 0 {
		err := client.ApplyConfigChanges(management.WithBackupReason(ctx, management.BackupReasonRoutingPlan), changes)
		switch {
		case err == nil:
			h.afterConfigWriteSideEffects()
			markAll(configKeys, operations.ROUTING_APPLIED, "")
		case errors.Is(err, management.ErrConfigPartiallyApplied):
			// Part of the change set landed; which part is not knowable from here.
			h.afterConfigWrite()
			isComplete = false
			markAll(configKeys, operations.ROUTING_UNCERTAIN, "config_partially_applied")
			markAll(pendingCredentials(0), operations.ROUTING_NOT_ATTEMPTED, "")
			credentialEdits = nil
		default:
			// Nothing was written, so this is a refusal rather than an outcome.
			_ = audit("routing.apply", "routing", "board", "failure", configWriteFailureDetail(err, map[string]any{"paths": paths}))
			return operations.RoutingOutcome{}, err
		}
	}
	for position, edit := range credentialEdits {
		_, err := h.applyManagementAuthFileFields(ctx, client, edit.member.ID, edit.member.Weights[0].AuthIndex, edit.fields)
		if err == nil {
			results = append(results, operations.RoutingResult{Key: edit.member.Key, Status: operations.ROUTING_APPLIED})
			continue
		}
		isComplete = false
		switch {
		case errors.Is(err, errAuthFileIdentityStale):
			results = append(results, operations.RoutingResult{Key: edit.member.Key, Status: operations.ROUTING_FAILED, Code: "routing_conflict"})
		case errors.Is(err, errAuthFileFieldsNotVerified):
			// CPA accepted the write but did not read back as requested.
			results = append(results, operations.RoutingResult{Key: edit.member.Key, Status: operations.ROUTING_UNCERTAIN, Code: "not_verified"})
		default:
			results = append(results, operations.RoutingResult{Key: edit.member.Key, Status: operations.ROUTING_FAILED, Code: "upstream_error"})
		}
		markAll(pendingCredentials(position+1), operations.ROUTING_NOT_ATTEMPTED, "")
		break
	}

	outcomeDetail := map[string]any{"paths": paths, "credentials": credentialNames}
	outcome := operations.RoutingOutcome{IsComplete: isComplete, Results: results}
	h.invalidateReadCachesForScopes()
	if h.stateCoord != nil && h.refreshCoordinatorAfterDirectWrite(ctx, "", management.ResponseMeta{}) {
		// Refresh and replace the coordinator baseline once in parallel so both
		// the immediate response board and subsequent console reads stay warm.
		// If replacement fails or was skipped due to concurrent dirty domains,
		// fall back to a live read instead of projecting a pre-write baseline.
		if fresh, err := h.readRoutingBoardProjected(ctx, client); err == nil {
			outcome.Board = &fresh
			outcomeDetail["revision"] = fresh.Revision
		}
	} else if fresh, err := h.readRoutingBoard(ctx, client); err == nil {
		outcome.Board = &fresh
		outcomeDetail["revision"] = fresh.Revision
	}
	auditResult := "success"
	if !isComplete {
		auditResult = "failure"
		outcomeDetail["results"] = results
	}
	// The writes have landed; an audit failure here is logged by recordAudit and
	// cannot undo them, so the operator still receives the outcome.
	_ = audit("routing.apply", "routing", "board", auditResult, outcomeDetail)
	return outcome, nil
}

// effectiveRoutingEdit drops the parts of an edit that already hold the
// requested value, so an unchanged member writes nothing.
func effectiveRoutingEdit(member operations.RoutingMember, edit operations.RoutingMemberEdit) operations.RoutingMemberEdit {
	if edit.Priority != nil && *edit.Priority == member.Priority {
		edit.Priority = nil
	}
	weights := make([]operations.RoutingWeightEdit, 0, len(edit.Weights))
	for _, weight := range edit.Weights {
		if weight.Index < len(member.Weights) && equalWeight(member.Weights[weight.Index].Weight, weight.Weight) {
			continue
		}
		weights = append(weights, weight)
	}
	edit.Weights = weights
	return edit
}

func equalWeight(left, right *int64) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func routingInvalid(detail string) error {
	return newProviderWriteErrorWithCode(http.StatusBadRequest, detail, "invalid_parameters")
}

// routingConfigChanges rewrites each edited provider family with only the
// priorities and weights changed. Every other setting, sibling key and group
// is carried through the family's editable list unchanged, reusing the raw
// slices already captured by readRoutingBoardWithRaw under the write gate.
func (h *Handler) routingConfigChanges(
	ctx context.Context,
	client *management.Client,
	board operations.RoutingBoard,
	rawFamilies [][]management.ConfigAPIKey,
	rawCompat []management.OpenAICompatibility,
	edits map[string]map[int]operations.RoutingMemberEdit,
) ([]management.ConfigChange, error) {
	families := make([]string, 0, len(edits))
	for family := range edits {
		families = append(families, family)
	}
	sort.Strings(families)
	changes := make([]management.ConfigChange, 0, len(families))
	for _, family := range families {
		familyEdits := edits[family]
		if family == openAICompatibilityFamily {
			var entries []management.OpenAICompatibility
			if rawCompat != nil {
				entries = cloneOpenAICompatEntries(rawCompat)
			} else {
				var err error
				entries, err = client.EditableOpenAICompatibility(ctx)
				if err != nil {
					return nil, err
				}
			}
			for index, edit := range familyEdits {
				if index >= len(entries) {
					return nil, operations.ErrRoutingConflict
				}
				member, _ := board.Member(edit.Key)
				entry := &entries[index]
				if len(entry.APIKeyEntries) != len(member.Weights) {
					return nil, operations.ErrRoutingConflict
				}
				for keyIndex, weight := range member.Weights {
					if !routingWeightIdentityMatches(weight, h.routingCompatKeyToken(entry.Name, entry.APIKeyEntries[keyIndex])) {
						return nil, operations.ErrRoutingConflict
					}
				}
				if edit.Priority != nil {
					priority := *edit.Priority
					entry.Priority = &priority
				}
				for _, weight := range edit.Weights {
					entry.APIKeyEntries[weight.Index].Weight = intWeight(weight.Weight)
				}
			}
			change, err := management.OpenAICompatibilityChange(entries)
			if err != nil {
				return nil, err
			}
			changes = append(changes, change)
			continue
		}
		spec, ok := lookupProviderConfigFamily(family)
		if !ok {
			return nil, operations.ErrRoutingConflict
		}
		var entries []management.ConfigAPIKey
		familyIdx := -1
		for idx, candidate := range providerConfigFamilies {
			if candidate.Family == spec.Family {
				familyIdx = idx
				break
			}
		}
		if familyIdx >= 0 && familyIdx < len(rawFamilies) && rawFamilies[familyIdx] != nil {
			entries = cloneConfigAPIKeys(rawFamilies[familyIdx])
		} else {
			var err error
			entries, err = client.EditableConfigAPIKeys(ctx, spec.Family)
			if err != nil {
				return nil, err
			}
		}
		for index, edit := range familyEdits {
			member, _ := board.Member(edit.Key)
			if index >= len(entries) || len(member.Weights) == 0 || !routingWeightIdentityMatches(member.Weights[0], h.routingNativeKeyToken(spec.Family, entries[index])) {
				return nil, operations.ErrRoutingConflict
			}
			if edit.Priority != nil {
				priority := *edit.Priority
				entries[index].Priority = &priority
			}
			for _, weight := range edit.Weights {
				entries[index].Weight = intWeight(weight.Weight)
			}
		}
		change, err := management.ConfigAPIKeysChange(spec.Family, entries)
		if err != nil {
			return nil, err
		}
		changes = append(changes, change)
	}
	return changes, nil
}

func (h *Handler) routingNativeKeyToken(family management.ConfigKeyFamily, entry management.ConfigAPIKey) string {
	var cipher security.Fingerprinter
	if h != nil {
		cipher = h.cipher
	}
	return providerNativeMemberToken(cipher, family, entry.AuthIndex, entry.APIKey, entry.ProviderRuntimeView().BaseURL)
}

func (h *Handler) routingCompatKeyToken(upstreamName string, entry management.APIKeyEntry) string {
	var cipher security.Fingerprinter
	if h != nil {
		cipher = h.cipher
	}
	if trimmed := strings.TrimSpace(entry.AuthIndex); trimmed != "" {
		return trimmed
	}
	// Keep routing credential identity invariant to account-id.
	return providerCompatStoredKeyFingerprint(cipher, upstreamName, entry.APIKey, entry.ProxyURL, entry.Weight)
}

// routingWeightIdentityMatches verifies that the planned routing target and the
// live config entry share the same non-empty credential identity (live
// auth_index or keyed-HMAC stored-key fingerprint). Two empty identities never
// match, preventing stale plans from mutating a replaced unindexed credential.
func routingWeightIdentityMatches(planned operations.RoutingWeight, actualToken string) bool {
	expectedToken := strings.TrimSpace(planned.IdentityToken)
	if expectedToken == "" {
		expectedToken = strings.TrimSpace(planned.AuthIndex)
	}
	actualToken = strings.TrimSpace(actualToken)
	return expectedToken != "" && actualToken != "" && expectedToken == actualToken
}

func intWeight(weight *int64) *int {
	if weight == nil {
		return nil
	}
	value := int(*weight)
	return &value
}

// getRoutingModels answers which model names each member can serve, for the
// board's model lens. Configured providers are read from their model lists (or
// CPA's built-in list for a family entry that names none); a credential is read
// from CPA's registry, which already applies its aliases, prefix and exclusions.
//
// @Summary Get callable models per routing member
// @Description Resolve the callable model IDs for every provider and credential on the routing board.
// @Tags Routing
// @Produce json
// @Security CookieAuth
// @Param If-None-Match header string false "ETag from a previous response"
// @Success 200 {object} routingModelsDTO
// @Success 304 "Not Modified"
// @Failure 401 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/routing/models [get]
func (h *Handler) getRoutingModels(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	loadModels := func(loadCtx context.Context) (routingModelsDTO, error) {
		ctx, cancel := context.WithTimeout(loadCtx, ROUTING_MODELS_BUDGET)
		defer cancel()
		return h.computeRoutingModels(ctx, client)
	}
	var (
		result routingModelsDTO
		err    error
	)
	if h.readCaches != nil {
		key := h.readCacheStateKey(h.readCaches.authFilesGen.Load(), client.AuthFilesCacheGen()) + "|" + client.CacheScope()
		result, err = h.readCaches.routingModels.GetOrLoad(request.Context(), key, h.readCacheTTL(5*time.Second), loadModels)
	} else {
		result, err = loadModels(request.Context())
	}
	if err != nil {
		writeCPAFacadeError(writer, err)
		return
	}
	if len(result.Unknown) > 0 {
		writeJSON(writer, http.StatusOK, result)
		return
	}
	h.writePrivateCachedJSON(writer, request, "management-routing-models", result)
}

func (h *Handler) computeRoutingModels(ctx context.Context, client *management.Client) (routingModelsDTO, error) {
	familyEntries := make([][]management.ConfigAPIKey, len(providerConfigFamilies))
	familyErrs := make([]error, len(providerConfigFamilies))
	var (
		settings  management.RoutingSettings
		setErr    error
		compat    []management.OpenAICompatibility
		compatErr error
		files     management.AuthFilesResponse
		filesErr  error
	)
	usedCoordinator := false
	if h.stateCoord != nil {
		type coordSnapshot struct {
			settings management.RoutingSettings
			families [][]management.ConfigAPIKey
			compat   []management.OpenAICompatibility
			files    []management.AuthFile
		}
		if env, coordErr := statecoord.ProjectTyped(ctx, h.stateCoord, func(state projectedConfigState, _ uint64) (coordSnapshot, error) {
			if state.IsBaselineUnknown || state.ProviderSliceFailed || state.OpenAISliceFailed || state.AuthFilesUnavailable {
				return coordSnapshot{}, errStateSliceUnavailable
			}
			fams := make([][]management.ConfigAPIKey, len(providerConfigFamilies))
			for idx, spec := range providerConfigFamilies {
				fams[idx] = state.ConfigFamilies[spec.Family]
			}
			return coordSnapshot{
				settings: state.RoutingSettings,
				families: fams,
				compat:   state.OpenAICompat,
				files:    management.CloneAuthFiles(state.AuthFiles),
			}, nil
		}); coordErr == nil {
			settings = env.Data.settings
			familyEntries = env.Data.families
			compat = env.Data.compat
			files = management.AuthFilesResponse{Files: env.Data.files}
			usedCoordinator = true
		}
	}
	if !usedCoordinator {
		// Read RoutingSettings, every config API-key family, OpenAI-compatibility,
		// and AuthFiles concurrently; cancel sibling reads immediately if
		// RoutingSettings fails so a stalled provider read cannot delay the error.
		fetchCtx, cancelFetch := context.WithCancel(ctx)
		defer cancelFetch()
		var fetchWG sync.WaitGroup
		fetchWG.Add(3 + len(providerConfigFamilies))
		go func() {
			defer fetchWG.Done()
			settings, setErr = client.RoutingSettings(fetchCtx)
			if setErr != nil {
				cancelFetch()
			}
		}()
		for idx, spec := range providerConfigFamilies {
			go func(i int, fam management.ConfigKeyFamily) {
				defer fetchWG.Done()
				familyEntries[i], familyErrs[i] = client.EditableConfigAPIKeys(fetchCtx, fam)
			}(idx, spec.Family)
		}
		go func() {
			defer fetchWG.Done()
			compat, compatErr = client.EditableOpenAICompatibility(fetchCtx)
		}()
		go func() {
			defer fetchWG.Done()
			var rawFiles []management.AuthFile
			rawFiles, filesErr = h.readCachedAuthFiles(fetchCtx, client)
			if filesErr == nil {
				files = management.AuthFilesResponse{Files: rawFiles}
			}
		}()
		fetchWG.Wait()
	}
	if setErr != nil {
		return routingModelsDTO{}, setErr
	}
	result := routingModelsDTO{Models: map[string][]string{}, Unknown: []string{}}
	callable := func(names []string, prefix string, excluded []string) []string {
		ids := make([]string, 0, len(names)*2)
		prefix = strings.Trim(strings.TrimSpace(prefix), "/")
		for _, name := range names {
			name = strings.TrimSpace(name)
			if name == "" || operations.IsModelExcluded(name, excluded) {
				continue
			}
			// A prefixed credential also answers the bare name unless prefixes
			// are forced, in which case only a prefix equal to the model is bare.
			if prefix == "" || !settings.ForceModelPrefix || prefix == name {
				ids = append(ids, name)
			}
			if prefix != "" {
				ids = append(ids, prefix+"/"+name)
			}
		}
		sort.Strings(ids)
		return compactStrings(ids)
	}
	// Pre-fetch static model definitions across all needed provider families in parallel
	// instead of calling CPA sequentially per family.
	neededFamilies := map[string]struct{}{}
	for idx, spec := range providerConfigFamilies {
		entries, err := familyEntries[idx], familyErrs[idx]
		if err != nil {
			if management.IsMissingCapability(err) {
				continue
			}
			return routingModelsDTO{}, err
		}
		for _, entry := range entries {
			if management.IsExcludedAll(entry.ExcludedModels) || len(entry.Models) > 0 {
				continue
			}
			neededFamilies[string(spec.Family)] = struct{}{}
		}
	}
	builtIn := map[string][]string{}
	if len(neededFamilies) > 0 {
		var builtInMu sync.Mutex
		var builtInWG sync.WaitGroup
		for family := range neededFamilies {
			builtInWG.Add(1)
			go func(fam string) {
				defer builtInWG.Done()
				definitions, err := h.readCachedStaticModelDefinitions(ctx, client, fam)
				var ids []string
				if err == nil {
					ids = make([]string, 0, len(definitions))
					for _, definition := range definitions {
						ids = append(ids, definition.ID)
					}
				}
				builtInMu.Lock()
				builtIn[fam] = ids
				builtInMu.Unlock()
			}(family)
		}
		builtInWG.Wait()
	}
	for idx, spec := range providerConfigFamilies {
		entries, err := familyEntries[idx], familyErrs[idx]
		if err != nil {
			if management.IsMissingCapability(err) {
				continue
			}
			return routingModelsDTO{}, err
		}
		for index, entry := range entries {
			key := operations.RoutingKey(operations.ROUTING_MEMBER_PROVIDER, fmt.Sprintf("%s%d", spec.IDPrefix, index))
			if management.IsExcludedAll(entry.ExcludedModels) {
				result.Models[key] = []string{}
				continue
			}
			names := make([]string, 0, len(entry.Models))
			for _, model := range entry.Models {
				names = append(names, firstNonEmpty(strings.TrimSpace(model.Alias), model.Name))
			}
			if len(names) == 0 {
				family := string(spec.Family)
				if builtIn[family] == nil {
					result.Unknown = append(result.Unknown, key)
					continue
				}
				names = builtIn[family]
			}
			result.Models[key] = callable(names, entry.Prefix, entry.ExcludedModels)
		}
	}
	if compatErr != nil {
		return routingModelsDTO{}, compatErr
	}
	for index, entry := range compat {
		key := operations.RoutingKey(operations.ROUTING_MEMBER_PROVIDER, fmt.Sprintf("%s%d", openAICompatIDPrefix, index))
		if entry.Disabled {
			result.Models[key] = []string{}
			continue
		}
		names := make([]string, 0, len(entry.Models))
		for _, model := range entry.Models {
			names = append(names, firstNonEmpty(strings.TrimSpace(model.Alias), model.Name))
		}
		if len(names) == 0 {
			result.Unknown = append(result.Unknown, key)
			continue
		}
		result.Models[key] = callable(names, entry.Prefix, nil)
	}
	if filesErr != nil {
		return routingModelsDTO{}, filesErr
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 12)
	for _, file := range files.Files {
		if strings.TrimSpace(file.Name) == "" {
			continue
		}
		key := operations.RoutingKey(operations.ROUTING_MEMBER_CREDENTIAL, file.Name)
		if file.Disabled {
			mu.Lock()
			result.Models[key] = []string{}
			mu.Unlock()
			continue
		}
		if len(file.Models) > 0 {
			mu.Lock()
			result.Models[key] = authModelIDs(file.Models)
			mu.Unlock()
			continue
		}
		wg.Add(1)
		go func(key string, file management.AuthFile) {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				mu.Lock()
				result.Unknown = append(result.Unknown, key)
				mu.Unlock()
				return
			}
			defer func() { <-slots }()
			models, err := client.AuthFileModelsForFile(ctx, file)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				result.Unknown = append(result.Unknown, key)
				return
			}
			result.Models[key] = authModelIDs(models)
		}(key, file)
	}
	wg.Wait()
	sort.Strings(result.Unknown)
	return result, nil
}

func authModelIDs(models []management.AuthModel) []string {
	ids := make([]string, 0, len(models))
	for _, model := range models {
		if id := strings.TrimSpace(model.ID); id != "" {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return compactStrings(ids)
}

func compactStrings(sorted []string) []string {
	kept := sorted[:0]
	for index, value := range sorted {
		if index == 0 || value != sorted[index-1] {
			kept = append(kept, value)
		}
	}
	return kept
}

const (
	sessionAffinityCredentialNotFoundCode = "credential_not_found"
	sessionAffinityUnsupportedCode        = "session_affinity_release_unsupported"
	sessionAffinityFailedCode             = "session_affinity_release_failed"
)

// @Summary Release session-affinity bindings
// @Description Release CPA sticky session-affinity bindings for one explicit session_id or for all sessions pinned to one credential (auth_index and/or name).
// @Tags Routing
// @Produce json
// @Security CookieAuth
// @Param session_id query string false "Explicit session ID to unbind (mutually exclusive with auth_index/name)"
// @Param auth_index query string false "Target credential auth_index (mutually exclusive with session_id)"
// @Param name query string false "Target credential name (mutually exclusive with session_id)"
// @Success 200 {object} SessionAffinityReleaseResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 501 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/routing/session-affinity [delete]
func (h *Handler) deleteRoutingSessionAffinity(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	query := request.URL.Query()
	selector, err := operations.NormalizeSessionAffinityRelease(operations.SessionAffinityReleaseInput{
		SessionID: query.Get("session_id"),
		AuthIndex: query.Get("auth_index"),
		Name:      query.Get("name"),
	})
	if err != nil {
		writeRoutingError(writer, err)
		return
	}
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	outcome, err := h.releaseSessionAffinity(request.Context(), client, selector, func(action, targetType, targetID, result string, details map[string]any) error {
		return h.recordAudit(request, action, targetType, targetID, result, details)
	})
	if err != nil {
		writeProviderWriteError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, SessionAffinityReleaseResponseDTO{
		Status:       "ok",
		SessionID:    outcome.SessionID,
		AuthIndex:    outcome.AuthIndex,
		Removed:      outcome.Removed,
		CacheRemoved: outcome.CacheRemoved,
		LCPRemoved:   outcome.LCPRemoved,
		Active:       outcome.Active,
	})
}

func (h *Handler) releaseSessionAffinity(
	ctx context.Context,
	client *management.Client,
	selector management.SessionAffinityReleaseSelector,
	audit providerAudit,
) (operations.SessionAffinityReleaseOutcome, error) {
	if err := h.providerWrites.acquire(ctx); err != nil {
		return operations.SessionAffinityReleaseOutcome{}, err
	}
	defer h.providerWrites.release()
	if err := h.flushCoordinatorUnderProviderGate(ctx); err != nil {
		return operations.SessionAffinityReleaseOutcome{}, err
	}

	selectorKind := "credential"
	targetID := boundedText(firstNonEmpty(selector.AuthIndex, selector.Name), 128)
	if selector.SessionID != "" {
		selectorKind = "session"
		targetID = boundedText(selector.SessionID, 128)
	}
	attemptDetails := map[string]any{"selector_kind": selectorKind}
	if auditErr := audit("routing.release_session_affinity", "routing", targetID, "attempt", attemptDetails); auditErr != nil {
		return operations.SessionAffinityReleaseOutcome{}, newProviderWriteError(http.StatusInternalServerError, "audit failure; session-affinity release aborted")
	}

	result, err := client.ReleaseSessionAffinity(ctx, selector)
	if err != nil {
		mapped := mapSessionAffinityReleaseError(err)
		failureDetails := map[string]any{"selector_kind": selectorKind}
		var refusal *providerWriteError
		if errors.As(mapped, &refusal) && refusal.code != "" {
			failureDetails["code"] = refusal.code
		}
		_ = audit("routing.release_session_affinity", "routing", targetID, "failure", failureDetails)
		return operations.SessionAffinityReleaseOutcome{}, mapped
	}

	outcome := operations.SessionAffinityReleaseOutcome{
		SessionID:    result.SessionID,
		AuthIndex:    result.AuthIndex,
		Removed:      result.Removed,
		CacheRemoved: result.CacheRemoved,
		LCPRemoved:   result.LCPRemoved,
		Active:       result.Active,
	}
	_ = audit("routing.release_session_affinity", "routing", targetID, "success", map[string]any{
		"selector_kind": selectorKind,
		"removed":       outcome.Removed,
		"cache_removed": outcome.CacheRemoved,
		"lcp_removed":   outcome.LCPRemoved,
		"active":        outcome.Active,
	})
	return outcome, nil
}

func mapSessionAffinityReleaseError(err error) error {
	if errors.Is(err, management.ErrManagementV8Required) || errors.Is(err, management.ErrManagementDisabled) {
		return err
	}
	if errors.Is(err, management.ErrInvalidSessionAffinitySelector) {
		return newProviderWriteErrorWithCode(http.StatusBadRequest, "specify either session_id or auth_index/name", "invalid_parameters")
	}
	if errors.Is(err, management.ErrSessionAffinityCredentialNotFound) {
		return newProviderWriteErrorWithCode(http.StatusNotFound, "credential not found", sessionAffinityCredentialNotFoundCode)
	}
	if management.IsMissingCapability(err) {
		return newProviderWriteErrorWithCode(http.StatusNotImplemented, "CPA does not support releasing session-affinity bindings", sessionAffinityUnsupportedCode)
	}
	var httpErr *management.HTTPError
	if errors.As(err, &httpErr) {
		switch httpErr.StatusCode {
		case http.StatusBadRequest:
			return newProviderWriteErrorWithCode(http.StatusBadRequest, "invalid session-affinity release selector", "invalid_parameters")
		case http.StatusServiceUnavailable:
			return newProviderWriteErrorWithCode(http.StatusServiceUnavailable, "CPA routing manager is unavailable", "upstream_unavailable")
		}
	}
	return newProviderWriteErrorWithCode(http.StatusBadGateway, "CPA session-affinity release failed", sessionAffinityFailedCode)
}
