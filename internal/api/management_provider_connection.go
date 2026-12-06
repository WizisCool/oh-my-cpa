package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

type pendingRemapKind string

const (
	pendingRemapUpdate pendingRemapKind = "update"
	pendingRemapCreate pendingRemapKind = "create"
	pendingRemapMove   pendingRemapKind = "move"
)

// pendingRemapKeySpec matches one committed credential on readback using only
// keyed-HMAC fingerprints, so no raw API keys or endpoint credentials are ever
// stored in SQLite.
type pendingRemapKeySpec struct {
	KeyFingerprint      string `json:"key_fingerprint"`
	EndpointFingerprint string `json:"endpoint_fingerprint,omitempty"`
}

type pendingVertexModelExpectation struct {
	Name    string `json:"name"`
	Alias   string `json:"alias,omitempty"`
	OpenAPI *bool  `json:"openapi,omitempty"`
}

type pendingVertexKeyExpectation struct {
	KeyFingerprint  string                          `json:"key_fingerprint"`
	OpenAPI         *bool                           `json:"openapi,omitempty"`
	OpenAPILocation string                          `json:"openapi_location,omitempty"`
	Models          []pendingVertexModelExpectation `json:"models,omitempty"`
}

type persistedMetadataEdit struct {
	Name              string  `json:"name,omitempty"`
	Website           string  `json:"website,omitempty"`
	IsWebsiteProvided bool    `json:"is_website_provided,omitempty"`
	TestModel         *string `json:"test_model,omitempty"`
	SealedBalanceKey  *string `json:"sealed_balance_key,omitempty"`
}

func persistedEditFrom(edit providerMetadataEdit) persistedMetadataEdit {
	out := persistedMetadataEdit{
		Name:              edit.name,
		Website:           edit.website,
		IsWebsiteProvided: edit.isWebsiteProvided,
	}
	if edit.testModel != nil {
		v := *edit.testModel
		out.TestModel = &v
	}
	if edit.sealedBalanceKey != nil {
		v := *edit.sealedBalanceKey
		out.SealedBalanceKey = &v
	}
	return out
}

func (p persistedMetadataEdit) toMetadataEdit() providerMetadataEdit {
	out := providerMetadataEdit{
		name:              p.Name,
		website:           p.Website,
		isWebsiteProvided: p.IsWebsiteProvided,
	}
	if p.TestModel != nil {
		v := *p.TestModel
		out.testModel = &v
	}
	if p.SealedBalanceKey != nil {
		v := *p.SealedBalanceKey
		out.sealedBalanceKey = &v
	}
	return out
}

type pendingConnectionRemap struct {
	ID                 string                        `json:"id"`
	Kind               pendingRemapKind              `json:"kind"`
	SourceFamily       string                        `json:"source_family,omitempty"`
	SourceID           string                        `json:"source_id,omitempty"`
	SourceCount        int                           `json:"source_count,omitempty"`
	TargetFamily       string                        `json:"target_family"`
	ExpectedIndex      int                           `json:"expected_index,omitempty"`
	OldSize            int                           `json:"old_size,omitempty"`
	ExpectedCompatName string                        `json:"expected_compat_name,omitempty"`
	ExpectedKeys       []pendingRemapKeySpec         `json:"expected_keys"`
	ExpectedVertex     []pendingVertexKeyExpectation `json:"expected_vertex,omitempty"`
	IsGroupedMove      bool                          `json:"is_grouped_move,omitempty"`
	Positions          map[int]int                   `json:"positions,omitempty"`
	Edit               persistedMetadataEdit         `json:"edit"`
}

func (r pendingConnectionRemap) affectsFamily(family string) bool {
	norm := strings.ToLower(strings.TrimSpace(family))
	if norm == "" {
		return true
	}
	return strings.EqualFold(r.TargetFamily, norm) || (r.SourceFamily != "" && strings.EqualFold(r.SourceFamily, norm))
}

func (r pendingConnectionRemap) affectsAny(families []string) bool {
	if len(families) == 0 {
		return true
	}
	for _, family := range families {
		if r.affectsFamily(family) {
			return true
		}
	}
	return false
}

func providerConnectionError(err error) error {
	switch {
	case errors.Is(err, management.ErrProviderNotFound):
		return newProviderWriteError(http.StatusNotFound, err.Error())
	case errors.Is(err, management.ErrProviderSourceConflict):
		return newProviderWriteErrorWithCode(http.StatusConflict, "the full provider group could not be matched to its stored keys", providerStaleIdentityCode)
	default:
		return err
	}
}

// providerMemberToken derives one secret-free membership identity token for a
// single configured key: CPA's live runtime auth_index when present, or the
// instance's keyed-HMAC stored-key fingerprint when CPA omits a live index
// (e.g. a disabled OpenAI-compatible provider or an unindexed native key).
// Archived auth_indexes are never accepted here.
func providerMemberToken(cipher security.Fingerprinter, family, upstreamName, liveAuthIndex, apiKey string) string {
	if trimmed := strings.TrimSpace(liveAuthIndex); trimmed != "" {
		return trimmed
	}
	return providerKeyFingerprint(cipher, family, upstreamName, apiKey)
}

func providerEndpointFingerprint(cipher security.Fingerprinter, family management.ConfigKeyFamily, baseURL string) string {
	canonical := management.CanonicalFamilyEndpoint(family, baseURL)
	if canonical == "" || cipher == nil {
		return ""
	}
	fp, err := security.Fingerprint(cipher, "provider-endpoint-identity", canonical)
	if err != nil || !strings.HasPrefix(fp, "hmac:") {
		return ""
	}
	return fp
}

// verifyConnectionMembership is the single identity-precondition check shared
// by connection-mode updates, deletes, family moves, status toggles, and renames.
//
// actualTokens carries one entry per stored credential in group order (its live
// runtime auth_index when indexed, or its keyed-HMAC stored-key fingerprint when
// unindexed). Whenever requireFullList is true or the caller supplied
// expectedAuthIndexes, every stored credential must have a non-empty identity
// token matching expectedAuthIndexes in order; blank tokens are never accepted.
func verifyConnectionMembership(actualTokens []string, expectedAuthIndex string, expectedAuthIndexes []string, requireFullList bool) error {
	stale := func() error {
		return newProviderWriteErrorWithCode(
			http.StatusConflict,
			"the connection's credentials changed; reload the provider",
			providerStaleIdentityCode,
		)
	}
	if expected := strings.TrimSpace(expectedAuthIndex); expected != "" {
		if len(actualTokens) == 0 || strings.TrimSpace(actualTokens[0]) != expected {
			return stale()
		}
	}
	if !requireFullList && len(expectedAuthIndexes) == 0 {
		return nil
	}
	if len(actualTokens) == 0 {
		if len(expectedAuthIndexes) == 0 {
			return nil
		}
		return stale()
	}
	if len(expectedAuthIndexes) == 0 || len(actualTokens) != len(expectedAuthIndexes) {
		return stale()
	}
	for i, actual := range actualTokens {
		actualTrimmed := strings.TrimSpace(actual)
		expectedTrimmed := strings.TrimSpace(expectedAuthIndexes[i])
		if actualTrimmed == "" || expectedTrimmed == "" || actualTrimmed != expectedTrimmed {
			return stale()
		}
	}
	return nil
}

func (h *Handler) configKeysMemberTokens(family management.ConfigKeyFamily, keys []management.ConfigAPIKey) []string {
	var cipher security.Fingerprinter
	if h != nil {
		cipher = h.cipher
	}
	tokens := make([]string, len(keys))
	for i, key := range keys {
		tokens[i] = providerMemberToken(cipher, string(family), "", key.AuthIndex, key.APIKey)
	}
	return tokens
}

func (h *Handler) openAICompatMemberTokens(entry management.OpenAICompatibility) []string {
	var cipher security.Fingerprinter
	if h != nil {
		cipher = h.cipher
	}
	tokens := make([]string, 0, len(entry.APIKeyEntries)+len(entry.LegacyAPIKeys))
	for _, key := range entry.APIKeyEntries {
		tokens = append(tokens, providerMemberToken(cipher, openAICompatibilityFamily, entry.Name, key.AuthIndex, key.APIKey))
	}
	for _, key := range entry.LegacyAPIKeys {
		tokens = append(tokens, providerMemberToken(cipher, openAICompatibilityFamily, entry.Name, "", key))
	}
	return tokens
}

func (h *Handler) mutateConfigKeyConnection(
	ctx context.Context,
	client *management.Client,
	spec providerConfigFamilySpec,
	index int,
	mutate func([]management.ConfigAPIKey, management.StoredConfigKeyGroup, []management.ConfigAPIKey) (*management.StoredConfigKeyGroup, error),
	afterUpdate func(context.Context) error,
) error {
	return gatedProviderListWrite(h, ctx, []string{string(spec.Family)},
		func(context.Context) (struct{}, error) { return struct{}{}, nil },
		func(ctx context.Context, _ struct{}) error {
			return providerConnectionError(client.MutateConfigKeyGroup(ctx, spec.Family, index, mutate))
		},
		func(*struct{}) error { return nil },
		func(ctx context.Context, _ struct{}) error {
			if afterUpdate != nil {
				return afterUpdate(ctx)
			}
			return nil
		})
}

func (h *Handler) updateConfigKeyConnection(
	ctx context.Context,
	client *management.Client,
	spec providerConfigFamilySpec,
	index int,
	req SaveProviderRequest,
	meta providerMetadataEdit,
	models []editedProviderModel,
	policy providerPolicyEdit,
) ([]string, error) {
	var ids []string
	var expectedKeys []pendingRemapKeySpec
	var expectedVertex []pendingVertexKeyExpectation
	var oldSize int
	var positions map[int]int

	err := h.mutateConfigKeyConnection(ctx, client, spec, index, func(liveGroup []management.ConfigAPIKey, storedGroup management.StoredConfigKeyGroup, others []management.ConfigAPIKey) (*management.StoredConfigKeyGroup, error) {
		actualTokens := h.configKeysMemberTokens(spec.Family, liveGroup)
		if err := verifyConnectionMembership(actualTokens, req.ExpectedAuthIndex, req.ExpectedAuthIndexes, false); err != nil {
			return nil, err
		}
		nextGroup, builtEntries, builtPositions, requiresConfirmation, err := editStoredConfigKeyGroup(string(spec.Family), req, liveGroup, storedGroup, models, policy)
		if err != nil {
			return nil, err
		}
		if requiresConfirmation {
			if err := verifyConnectionMembership(actualTokens, req.ExpectedAuthIndex, req.ExpectedAuthIndexes, true); err != nil {
				return nil, err
			}
		}
		if err := verifyConfigProviderKeys(others, builtEntries, -1); err != nil {
			return nil, err
		}
		oldSize = len(liveGroup)
		positions = builtPositions
		expectedKeys = buildPendingRemapKeysForNative(h.cipher, spec.Family, builtEntries)
		expectedVertex = buildPendingVertexExpectations(h.cipher, spec.Family, builtEntries)
		ids = make([]string, len(builtEntries))
		for pos := range builtEntries {
			ids[pos] = fmt.Sprintf("%s%d", spec.IDPrefix, index+pos)
		}
		return &nextGroup, nil
	}, func(ctx context.Context) error {
		applied, isReadErr, matched := h.verifyUpdateConnectionReadback(ctx, client, spec, index, expectedKeys, expectedVertex)
		if !matched && isReadErr {
			applied, _, matched = h.verifyUpdateConnectionReadback(ctx, client, spec, index, expectedKeys, expectedVertex)
		}
		if !matched {
			h.recordPendingConnectionRemap(ctx, pendingConnectionRemap{
				Kind:           pendingRemapUpdate,
				TargetFamily:   string(spec.Family),
				ExpectedIndex:  index,
				OldSize:        oldSize,
				ExpectedKeys:   expectedKeys,
				ExpectedVertex: expectedVertex,
				Positions:      maps.Clone(positions),
				Edit:           persistedEditFrom(meta),
			})
			return newProviderWriteErrorWithCode(http.StatusBadGateway, "the saved connection could not be matched to the credentials CPA reports; reload before retrying", providerMetadataUnverifiedCode)
		}
		ids = make([]string, len(applied))
		for pos := range ids {
			ids[pos] = fmt.Sprintf("%s%d", spec.IDPrefix, index+pos)
		}
		sources := composeSourceMoves(positions, invertIndexMap(applied))
		return h.rekeyProviderConnectionMetadata(ctx, spec.IDPrefix, index, oldSize, ids, sources, meta)
	})
	return ids, err
}

func (h *Handler) deleteConfigKeyConnection(
	ctx context.Context,
	client *management.Client,
	spec providerConfigFamilySpec,
	index int,
	id, expectedAuthIndex string,
	expectedAuthIndexes []string,
	audit providerAudit,
) (map[string]any, error) {
	if err := audit("provider.delete", "provider", id, "attempt", nil); err != nil {
		return nil, newProviderWriteError(http.StatusInternalServerError, "audit failure; provider deletion aborted")
	}
	var count int
	err := h.mutateConfigKeyConnection(ctx, client, spec, index, func(liveGroup []management.ConfigAPIKey, _ management.StoredConfigKeyGroup, _ []management.ConfigAPIKey) (*management.StoredConfigKeyGroup, error) {
		if err := verifyConnectionMembership(h.configKeysMemberTokens(spec.Family, liveGroup), expectedAuthIndex, expectedAuthIndexes, true); err != nil {
			return nil, err
		}
		if err := h.snapshotProvidersBeforeDelete(ctx, client); err != nil {
			return nil, err
		}
		count = len(liveGroup)
		return nil, nil
	}, func(ctx context.Context) error {
		return h.rekeyProviderConnectionMetadata(ctx, spec.IDPrefix, index, count, nil, nil, providerMetadataEdit{})
	})
	if err != nil {
		h.notifyPricingAfterPartialCommit(err)
		_ = audit("provider.delete", "provider", id, "failure", map[string]any{"error": err.Error()})
		return nil, err
	}
	_ = audit("provider.delete", "provider", id, "success", nil)
	if h.pricing != nil {
		h.pricing.NotifyModelsChanged()
	}
	ids := make([]string, count)
	for offset := range ids {
		ids[offset] = fmt.Sprintf("%s%d", spec.IDPrefix, index+offset)
	}
	return map[string]any{"status": "ok", "deleted": id, "ids": ids}, nil
}

func buildPendingRemapKeysForNative(cipher security.Fingerprinter, family management.ConfigKeyFamily, entries []management.ConfigAPIKey) []pendingRemapKeySpec {
	out := make([]pendingRemapKeySpec, len(entries))
	for i, entry := range entries {
		out[i] = pendingRemapKeySpec{
			KeyFingerprint:      providerKeyFingerprint(cipher, string(family), "", entry.APIKey),
			EndpointFingerprint: providerEndpointFingerprint(cipher, family, entry.BaseURL),
		}
	}
	return out
}

func buildPendingRemapKeysForCompat(cipher security.Fingerprinter, compatName string, entry management.OpenAICompatibility) []pendingRemapKeySpec {
	out := make([]pendingRemapKeySpec, 0, len(entry.APIKeyEntries)+len(entry.LegacyAPIKeys))
	for _, k := range entry.APIKeyEntries {
		out = append(out, pendingRemapKeySpec{
			KeyFingerprint: providerKeyFingerprint(cipher, openAICompatibilityFamily, compatName, k.APIKey),
		})
	}
	for _, k := range entry.LegacyAPIKeys {
		out = append(out, pendingRemapKeySpec{
			KeyFingerprint: providerKeyFingerprint(cipher, openAICompatibilityFamily, compatName, k),
		})
	}
	return out
}

func buildPendingVertexExpectations(cipher security.Fingerprinter, family management.ConfigKeyFamily, entries []management.ConfigAPIKey) []pendingVertexKeyExpectation {
	if family != management.ConfigFamilyVertex {
		return nil
	}
	out := make([]pendingVertexKeyExpectation, len(entries))
	for i, entry := range entries {
		var openAPICopy *bool
		if entry.OpenAPI != nil {
			v := *entry.OpenAPI
			openAPICopy = &v
		}
		models := make([]pendingVertexModelExpectation, len(entry.Models))
		for mIdx, model := range entry.Models {
			var modelOpenAPI *bool
			if model.OpenAPI != nil {
				v := *model.OpenAPI
				modelOpenAPI = &v
			}
			models[mIdx] = pendingVertexModelExpectation{
				Name:    model.Name,
				Alias:   model.Alias,
				OpenAPI: modelOpenAPI,
			}
		}
		out[i] = pendingVertexKeyExpectation{
			KeyFingerprint:  providerKeyFingerprint(cipher, string(family), "", entry.APIKey),
			OpenAPI:         openAPICopy,
			OpenAPILocation: strings.TrimSpace(entry.OpenAPILocation),
			Models:          models,
		}
	}
	return out
}

func matchesPendingVertexExpectation(actual management.ConfigAPIKey, expected pendingVertexKeyExpectation) bool {
	if !equalOptionalBool(actual.OpenAPI, expected.OpenAPI) ||
		strings.TrimSpace(actual.OpenAPILocation) != strings.TrimSpace(expected.OpenAPILocation) ||
		len(actual.Models) != len(expected.Models) {
		return false
	}
	for idx, wantModel := range expected.Models {
		got := actual.Models[idx]
		if got.Name != wantModel.Name || got.Alias != wantModel.Alias || !equalOptionalBool(got.OpenAPI, wantModel.OpenAPI) {
			return false
		}
	}
	return true
}

func matchNativeKeySlice(
	cipher security.Fingerprinter,
	family management.ConfigKeyFamily,
	slice []management.ConfigAPIKey,
	expectedKeys []pendingRemapKeySpec,
	expectedVertex []pendingVertexKeyExpectation,
) (map[int]int, bool) {
	if len(expectedKeys) == 0 || len(slice) != len(expectedKeys) {
		return nil, false
	}
	checkVertex := family == management.ConfigFamilyVertex && len(expectedVertex) == len(expectedKeys)
	used := make([]bool, len(expectedKeys))
	applied := make(map[int]int, len(expectedKeys))
	for pos, entry := range slice {
		keyFP := providerKeyFingerprint(cipher, string(family), "", entry.APIKey)
		if keyFP == "" {
			return nil, false
		}
		endpointFP := providerEndpointFingerprint(cipher, family, entry.BaseURL)
		found := -1
		for candidate, want := range expectedKeys {
			if used[candidate] || want.KeyFingerprint == "" {
				continue
			}
			if keyFP != want.KeyFingerprint || endpointFP != want.EndpointFingerprint {
				continue
			}
			if checkVertex && !matchesPendingVertexExpectation(entry, expectedVertex[candidate]) {
				continue
			}
			found = candidate
			used[candidate] = true
			break
		}
		if found < 0 {
			return nil, false
		}
		applied[pos] = found
	}
	return applied, true
}

// verifyUpdateConnectionReadback reads the family back from CPA after a
// committed grouped edit and verifies both that the complete group anchored at
// index matches the exact keyed-HMAC credentials written and (for Vertex) that
// Vertex OpenAPI settings were preserved intact.
func (h *Handler) verifyUpdateConnectionReadback(
	ctx context.Context,
	client *management.Client,
	spec providerConfigFamilySpec,
	index int,
	expectedKeys []pendingRemapKeySpec,
	expectedVertex []pendingVertexKeyExpectation,
) (applied map[int]int, isReadErr bool, matched bool) {
	stored, err := client.EditableConfigAPIKeys(ctx, spec.Family)
	if err != nil {
		return nil, true, false
	}
	start, end, complete := management.ConfigKeyGroupSpan(stored, index)
	if !complete || start != index || end-start != len(expectedKeys) {
		return nil, false, false
	}
	applied, ok := matchNativeKeySlice(h.cipher, spec.Family, stored[start:end], expectedKeys, expectedVertex)
	return applied, false, ok
}

// verifyNativeTailReadback reads the target native family back after a create
// or cross-family move and locates the exact verified runtime span [start,
// start+len(expectedKeys)) matching the committed credentials (and Vertex
// OpenAPI policy when applicable). Scanning backwards from the tail ensures
// earlier stored groups becoming visible during reload never mis-assign IDs.
func (h *Handler) verifyNativeTailReadback(
	ctx context.Context,
	client *management.Client,
	spec providerConfigFamilySpec,
	expectedKeys []pendingRemapKeySpec,
	expectedVertex []pendingVertexKeyExpectation,
	allowFlatGroups bool,
) (actualStart int, applied map[int]int, isReadErr bool, matched bool) {
	stored, err := client.EditableConfigAPIKeys(ctx, spec.Family)
	if err != nil {
		return 0, nil, true, false
	}
	wantLen := len(expectedKeys)
	if wantLen == 0 || len(stored) < wantLen {
		return 0, nil, false, false
	}
	// Pass 1: locate a single complete CPA v8 group span matching every key.
	for pos := len(stored) - 1; pos >= 0; {
		start, end, complete := management.ConfigKeyGroupSpan(stored, pos)
		if complete && end-start == wantLen {
			if match, ok := matchNativeKeySlice(h.cipher, spec.Family, stored[start:end], expectedKeys, expectedVertex); ok {
				return start, match, false, true
			}
		}
		if start < pos {
			pos = start - 1
		} else {
			pos--
		}
	}
	// Pass 2: fallback for legacy ungrouped multi-key moves (and flat test
	// fixtures without stored group metadata) where each key is a 1-key group.
	if allowFlatGroups && wantLen > 1 {
		for start := len(stored) - wantLen; start >= 0; start-- {
			allSingleton := true
			for offset := 0; offset < wantLen; offset++ {
				gStart, gEnd, complete := management.ConfigKeyGroupSpan(stored, start+offset)
				if !complete || gStart != start+offset || gEnd != start+offset+1 {
					allSingleton = false
					break
				}
			}
			if !allSingleton {
				continue
			}
			if match, ok := matchNativeKeySlice(h.cipher, spec.Family, stored[start:start+wantLen], expectedKeys, expectedVertex); ok {
				return start, match, false, true
			}
		}
	}
	return 0, nil, false, false
}

// verifyCompatTailReadback reads the OpenAI-compatible list back after a family
// move and locates the exact runtime index matching the committed provider name
// and keyed-HMAC credentials.
func (h *Handler) verifyCompatTailReadback(
	ctx context.Context,
	client *management.Client,
	expectedName string,
	expectedKeys []pendingRemapKeySpec,
) (actualStart int, isReadErr bool, matched bool) {
	stored, err := client.EditableOpenAICompatibility(ctx)
	if err != nil {
		return 0, true, false
	}
	wantName := strings.TrimSpace(expectedName)
	for idx := len(stored) - 1; idx >= 0; idx-- {
		if strings.TrimSpace(stored[idx].Name) != wantName {
			continue
		}
		gotSpecs := buildPendingRemapKeysForCompat(h.cipher, wantName, stored[idx])
		if len(gotSpecs) != len(expectedKeys) {
			continue
		}
		used := make([]bool, len(expectedKeys))
		allMatch := true
		for _, got := range gotSpecs {
			if got.KeyFingerprint == "" {
				allMatch = false
				break
			}
			found := -1
			for candidate, want := range expectedKeys {
				if !used[candidate] && want.KeyFingerprint != "" && got.KeyFingerprint == want.KeyFingerprint {
					found = candidate
					used[candidate] = true
					break
				}
			}
			if found < 0 {
				allMatch = false
				break
			}
		}
		if allMatch {
			return idx, false, true
		}
	}
	return 0, false, false
}

func encodePendingRemaps(items []pendingConnectionRemap) (string, error) {
	if len(items) == 0 {
		return "[]", nil
	}
	data, err := json.Marshal(items)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func (h *Handler) loadPendingConnectionRemapsOnStartup() {
	if h == nil {
		return
	}
	h.pendingRemapMu.Lock()
	defer h.pendingRemapMu.Unlock()
	if err := h.ensurePendingRemapsLoadedLocked(context.Background()); err != nil && h.logger != nil {
		h.logger.Warn("failed to restore pending provider metadata remaps on startup", "error", err.Error())
	}
}

// ensurePendingRemapsLoadedLocked hydrates persisted pending remaps from SQLite
// once on first access after startup. Caller holds h.pendingRemapMu.
func (h *Handler) ensurePendingRemapsLoadedLocked(ctx context.Context) error {
	if h.pendingRemapsLoaded {
		return nil
	}
	if h.repo == nil {
		h.pendingRemapsLoaded = true
		return nil
	}
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
	defer cancel()
	raw, found, err := h.repo.GetPreference(readCtx, repository.PreferencePendingProviderRemaps)
	if err != nil {
		return err
	}
	if found && strings.TrimSpace(raw) != "" {
		var persisted []pendingConnectionRemap
		if err := json.Unmarshal([]byte(raw), &persisted); err != nil {
			return err
		}
		if len(persisted) > 0 {
			existingIDs := make(map[string]bool, len(h.pendingRemaps))
			for _, item := range h.pendingRemaps {
				if item.ID != "" {
					existingIDs[item.ID] = true
				}
			}
			merged := make([]pendingConnectionRemap, 0, len(persisted)+len(h.pendingRemaps))
			for _, item := range persisted {
				if item.ID == "" || !existingIDs[item.ID] {
					merged = append(merged, item)
				}
			}
			merged = append(merged, h.pendingRemaps...)
			h.pendingRemaps = merged
		}
	}
	h.pendingRemapsLoaded = true
	return nil
}

func (h *Handler) recordPendingConnectionRemap(ctx context.Context, remap pendingConnectionRemap) {
	if remap.ID == "" {
		remap.ID = uuid.NewString()
	}
	h.pendingRemapMu.Lock()
	_ = h.ensurePendingRemapsLoadedLocked(ctx)
	h.pendingRemaps = append(h.pendingRemaps, remap)
	snapshot := slices.Clone(h.pendingRemaps)
	h.pendingRemapMu.Unlock()

	if h.repo == nil {
		return
	}
	encoded, err := encodePendingRemaps(snapshot)
	if err != nil {
		return
	}
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
	defer cancel()
	if err := h.repo.PutPreference(persistCtx, repository.PreferencePendingProviderRemaps, encoded); err != nil && h.logger != nil {
		h.logger.Warn("failed to persist pending provider metadata remap", "error", err.Error(), "family", remap.TargetFamily)
	}
}

func (h *Handler) hasPendingConnectionRemaps(ctx context.Context) bool {
	return h.hasPendingConnectionRemapsFor(ctx)
}

func (h *Handler) hasPendingConnectionRemapsFor(ctx context.Context, families ...string) bool {
	h.pendingRemapMu.Lock()
	defer h.pendingRemapMu.Unlock()
	if err := h.ensurePendingRemapsLoadedLocked(ctx); err != nil {
		// Fail closed so write paths acquire the gate and surface the load error.
		return true
	}
	for _, item := range h.pendingRemaps {
		if item.affectsAny(families) {
			return true
		}
	}
	return false
}

// tryReconcilePendingConnectionRemaps retries any pending metadata remap once
// CPA is readable again, serialized under the provider write gate without
// blocking a caller that already holds the gate.
func (h *Handler) tryReconcilePendingConnectionRemaps(ctx context.Context, client *management.Client) {
	if client == nil || !h.hasPendingConnectionRemaps(ctx) {
		return
	}
	if !h.providerWrites.tryAcquire() {
		return
	}
	defer h.providerWrites.release()
	h.reconcilePendingConnectionRemapsWithClient(ctx, client)
}

// reconcilePendingConnectionRemapsLocked drains ready pending remaps under
// h.providerWrites and refuses positional writes targeting any family that
// still has an unresolved remap.
func (h *Handler) reconcilePendingConnectionRemapsLocked(ctx context.Context, affectedFamilies ...string) error {
	h.pendingRemapMu.Lock()
	loadErr := h.ensurePendingRemapsLoadedLocked(ctx)
	hasAny := len(h.pendingRemaps) > 0
	h.pendingRemapMu.Unlock()
	if loadErr != nil {
		return newProviderWriteError(http.StatusInternalServerError, "failed to load pending provider metadata reconciliations")
	}
	if !hasAny {
		return nil
	}
	if client, err := h.capabilityClient(ctx); err == nil && client != nil {
		h.reconcilePendingConnectionRemapsWithClient(ctx, client)
	}
	h.pendingRemapMu.Lock()
	defer h.pendingRemapMu.Unlock()
	for _, item := range h.pendingRemaps {
		if item.affectsAny(affectedFamilies) {
			return newProviderWriteErrorWithCode(
				http.StatusServiceUnavailable,
				"a previous provider change is awaiting gateway readback reconciliation; retry shortly",
				providerMetadataUnverifiedCode,
			)
		}
	}
	return nil
}

func (h *Handler) reconcilePendingConnectionRemapsWithClient(ctx context.Context, client *management.Client) {
	h.pendingRemapMu.Lock()
	if err := h.ensurePendingRemapsLoadedLocked(ctx); err != nil || len(h.pendingRemaps) == 0 {
		h.pendingRemapMu.Unlock()
		return
	}
	queue := slices.Clone(h.pendingRemaps)
	h.pendingRemapMu.Unlock()

	var remaining []pendingConnectionRemap
	blockedFamilies := make(map[string]bool)
	markBlocked := func(item pendingConnectionRemap) {
		if f := strings.ToLower(strings.TrimSpace(item.TargetFamily)); f != "" {
			blockedFamilies[f] = true
		}
		if f := strings.ToLower(strings.TrimSpace(item.SourceFamily)); f != "" {
			blockedFamilies[f] = true
		}
	}
	isBlocked := func(item pendingConnectionRemap) bool {
		if f := strings.ToLower(strings.TrimSpace(item.TargetFamily)); f != "" && blockedFamilies[f] {
			return true
		}
		if f := strings.ToLower(strings.TrimSpace(item.SourceFamily)); f != "" && blockedFamilies[f] {
			return true
		}
		return false
	}

	appliedAny := false
	for idx, item := range queue {
		if isBlocked(item) {
			remaining = append(remaining, item)
			continue
		}
		nextPending := make([]pendingConnectionRemap, 0, len(remaining)+len(queue)-idx-1)
		nextPending = append(nextPending, remaining...)
		nextPending = append(nextPending, queue[idx+1:]...)
		nextPendingJSON, encodeErr := encodePendingRemaps(nextPending)
		if encodeErr != nil {
			markBlocked(item)
			remaining = append(remaining, item)
			continue
		}
		extraDocs := map[string]string{
			repository.PreferencePendingProviderRemaps: nextPendingJSON,
		}

		commitErr, matched := h.tryCommitPendingRemap(ctx, client, item, extraDocs)
		if !matched || commitErr != nil {
			markBlocked(item)
			remaining = append(remaining, item)
			continue
		}
		appliedAny = true
	}

	h.pendingRemapMu.Lock()
	if len(h.pendingRemaps) > len(queue) {
		remaining = append(remaining, h.pendingRemaps[len(queue):]...)
	}
	h.pendingRemaps = remaining
	h.pendingRemapMu.Unlock()

	if appliedAny {
		h.providerKeyMasks.invalidate()
		h.identityArchive.reset()
		h.invalidateCoordinator("management-providers", "management-providers-sanitized", "management-routing", "management-config", stateScopeIdentityDirectory)
		if h.pricing != nil {
			h.pricing.NotifyModelsChanged()
		}
	}
}

func (h *Handler) tryCommitPendingRemap(
	ctx context.Context,
	client *management.Client,
	item pendingConnectionRemap,
	extraDocs map[string]string,
) (error, bool) {
	overlayCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
	defer cancel()

	switch item.Kind {
	case pendingRemapUpdate:
		spec, ok := lookupProviderConfigFamily(item.TargetFamily)
		if !ok {
			return nil, false
		}
		applied, _, matched := h.verifyUpdateConnectionReadback(ctx, client, spec, item.ExpectedIndex, item.ExpectedKeys, item.ExpectedVertex)
		if !matched {
			return nil, false
		}
		ids := make([]string, len(applied))
		for pos := range ids {
			ids[pos] = fmt.Sprintf("%s%d", spec.IDPrefix, item.ExpectedIndex+pos)
		}
		sources := composeSourceMoves(item.Positions, invertIndexMap(applied))
		return h.rekeyProviderConnectionMetadataWithExtras(overlayCtx, spec.IDPrefix, item.ExpectedIndex, item.OldSize, ids, sources, item.Edit.toMetadataEdit(), extraDocs), true

	case pendingRemapCreate:
		spec, ok := lookupProviderConfigFamily(item.TargetFamily)
		if !ok {
			return nil, false
		}
		start, applied, _, matched := h.verifyNativeTailReadback(ctx, client, spec, item.ExpectedKeys, item.ExpectedVertex, true)
		if !matched {
			return nil, false
		}
		ids := make([]string, len(applied))
		for pos := range ids {
			ids[pos] = fmt.Sprintf("%s%d", spec.IDPrefix, start+pos)
		}
		return h.applyProviderMetadataForIDsWithExtras(overlayCtx, "", ids, item.Edit.toMetadataEdit(), extraDocs), true

	case pendingRemapMove:
		if item.TargetFamily == openAICompatibilityFamily {
			start, _, matched := h.verifyCompatTailReadback(ctx, client, item.ExpectedCompatName, item.ExpectedKeys)
			if !matched {
				return nil, false
			}
			ids := []string{fmt.Sprintf("%s%d", openAICompatIDPrefix, start)}
			var keyMoves map[int]int
			if item.IsGroupedMove {
				keyMoves = item.Positions
				if keyMoves == nil {
					keyMoves = map[int]int{}
				}
			}
			return h.moveProviderMetadataWithExtras(overlayCtx, item.SourceID, item.SourceCount, ids, keyMoves, item.Edit.toMetadataEdit(), extraDocs), true
		}
		spec, ok := lookupProviderConfigFamily(item.TargetFamily)
		if !ok {
			return nil, false
		}
		start, applied, _, matched := h.verifyNativeTailReadback(ctx, client, spec, item.ExpectedKeys, item.ExpectedVertex, true)
		if !matched {
			return nil, false
		}
		ids := make([]string, len(applied))
		for pos := range ids {
			ids[pos] = fmt.Sprintf("%s%d", spec.IDPrefix, start+pos)
		}
		var keyMoves map[int]int
		if item.IsGroupedMove {
			keyMoves = composeSourceMoves(item.Positions, invertIndexMap(applied))
		}
		return h.moveProviderMetadataWithExtras(overlayCtx, item.SourceID, item.SourceCount, ids, keyMoves, item.Edit.toMetadataEdit(), extraDocs), true
	default:
		return nil, false
	}
}

func composeSourceMoves(oldToSubmitted, submittedToApplied map[int]int) map[int]int {
	moves := make(map[int]int, len(oldToSubmitted))
	for old, submitted := range oldToSubmitted {
		if applied, kept := submittedToApplied[submitted]; kept {
			moves[old] = applied
		}
	}
	return moves
}

func invertIndexMap(m map[int]int) map[int]int {
	inv := make(map[int]int, len(m))
	for k, v := range m {
		inv[v] = k
	}
	return inv
}

// buildNewConfigKeyGroup constructs one CPA v8 configuration group for a new
// native provider connection, keeping shared settings on the group and per-key
// credentials, proxies, weights, pool overrides, and key-only behaviour on each
// key entry.
func buildNewConfigKeyGroup(
	family string,
	req SaveProviderRequest,
	models []editedProviderModel,
	policy providerPolicyEdit,
) (management.StoredConfigKeyGroup, []management.ConfigAPIKey, error) {
	rawGroup := map[string]any{}
	baseURL := strings.TrimSpace(req.BaseURL)
	if baseURL != "" {
		rawGroup["base-url"] = baseURL
	}
	if prefix := strings.TrimSpace(req.Prefix); prefix != "" {
		rawGroup["prefix"] = prefix
	}
	if req.Priority != nil {
		rawGroup["priority"] = *req.Priority
	}
	if len(req.Headers) > 0 {
		rawGroup["headers"] = req.Headers
	}
	mergedModels := withoutImageFlag(newProviderModels(models))
	if len(mergedModels) > 0 {
		wireModels, err := management.WireValue(mergedModels)
		if err != nil {
			return management.StoredConfigKeyGroup{}, nil, err
		}
		rawGroup["models"] = wireModels
	}
	if err := applyRawGroupPolicy(rawGroup, policy, req.DisableCooling); err != nil {
		return management.StoredConfigKeyGroup{}, nil, err
	}
	if err := applyRawConnectionPoolEdit(rawGroup, req.ConnectionPool); err != nil {
		return management.StoredConfigKeyGroup{}, nil, err
	}
	if req.Disabled {
		rawGroup["excluded-models"] = []any{management.ExcludedAllPattern}
	}

	submitted := req.Keys
	if len(submitted) == 0 {
		submitted = []SaveProviderKeyEntry{{APIKey: req.APIKey}}
	}
	rawKeys := make([]map[string]any, 0, len(submitted))
	effectiveEntries := make([]management.ConfigAPIKey, 0, len(submitted))
	seen := make(map[string]bool, len(submitted))
	for pos, item := range submitted {
		apiKey := strings.TrimSpace(item.APIKey)
		if pos == 0 && apiKey == "" {
			apiKey = strings.TrimSpace(req.APIKey)
		}
		if apiKey == "" {
			continue
		}
		if seen[apiKey] {
			return management.StoredConfigKeyGroup{}, nil, newProviderWriteErrorWithCode(http.StatusBadRequest, "duplicate API keys are not allowed", providerDuplicateKeyCode)
		}
		seen[apiKey] = true

		rawKey := map[string]any{"api-key": apiKey}
		updateRawKeyProxyURL(rawKey, "", item.ProxyURL, true)
		if item.Weight != nil {
			rawKey["weight"] = *item.Weight
		}
		if err := applyRawConnectionPoolEdit(rawKey, item.ConnectionPool); err != nil {
			return management.StoredConfigKeyGroup{}, nil, err
		}
		applyRawKeyBehavior(rawKey, policy)
		rawKeys = append(rawKeys, rawKey)

		effective, err := effectiveConfigAPIKeyFromRaw(rawGroup, rawKey)
		if err != nil {
			return management.StoredConfigKeyGroup{}, nil, err
		}
		effectiveEntries = append(effectiveEntries, effective)
	}
	if len(rawKeys) == 0 {
		return management.StoredConfigKeyGroup{}, nil, newProviderWriteErrorWithCode(http.StatusBadRequest, "an API key is required", providerKeyRequiredCode)
	}
	_ = family
	return management.StoredConfigKeyGroup{RawGroup: rawGroup, RawKeys: rawKeys}, effectiveEntries, nil
}

// editStoredConfigKeyGroup mutates an existing CPA v8 configuration group in
// place. Group-level fields update only RawGroup; retained keys start from a
// deep clone of their stored raw key object so unedited per-key overrides and
// unknown fields survive verbatim; newly added keys start from an empty key
// object so they inherit group defaults cleanly.
func editStoredConfigKeyGroup(
	family string,
	req SaveProviderRequest,
	liveGroup []management.ConfigAPIKey,
	storedGroup management.StoredConfigKeyGroup,
	models []editedProviderModel,
	policy providerPolicyEdit,
) (management.StoredConfigKeyGroup, []management.ConfigAPIKey, map[int]int, bool, error) {
	rawGroup := management.DeepCloneJSONMap(storedGroup.RawGroup)
	if rawGroup == nil {
		rawGroup = map[string]any{}
	}

	// Preserve an implicit family default endpoint when the stored group had no
	// explicit base-url and the form sent back the runtime default unchanged.
	storedBaseURL, _ := rawGroup["base-url"].(string)
	nextBaseURL := strings.TrimSpace(req.BaseURL)
	if strings.TrimSpace(storedBaseURL) == "" && len(liveGroup) > 0 &&
		strings.TrimSpace(liveGroup[0].SubmittedBaseURL(nextBaseURL)) == "" {
		nextBaseURL = ""
	}
	if nextBaseURL == "" {
		delete(rawGroup, "base-url")
	} else {
		rawGroup["base-url"] = nextBaseURL
	}

	if prefix := strings.TrimSpace(req.Prefix); prefix == "" {
		delete(rawGroup, "prefix")
	} else {
		rawGroup["prefix"] = prefix
	}
	if req.Priority == nil {
		delete(rawGroup, "priority")
	} else {
		rawGroup["priority"] = *req.Priority
	}
	// Omitting headers (nil) preserves stored group headers; an explicit empty
	// object ({}) clears them.
	if req.Headers != nil {
		if len(req.Headers) == 0 {
			delete(rawGroup, "headers")
		} else {
			rawGroup["headers"] = req.Headers
		}
	}

	storedGroupModels, err := decodeRawModelAliases(rawGroup["models"])
	if err != nil {
		return management.StoredConfigKeyGroup{}, nil, nil, false, err
	}
	mergedModels, err := mergeModelEdits(storedGroupModels, models)
	if err != nil {
		return management.StoredConfigKeyGroup{}, nil, nil, false, err
	}
	mergedModels = withoutImageFlag(mergedModels)
	if len(mergedModels) == 0 {
		delete(rawGroup, "models")
	} else {
		wireModels, err := management.WireValue(mergedModels)
		if err != nil {
			return management.StoredConfigKeyGroup{}, nil, nil, false, err
		}
		rawGroup["models"] = wireModels
	}

	if err := applyRawGroupPolicy(rawGroup, policy, req.DisableCooling); err != nil {
		return management.StoredConfigKeyGroup{}, nil, nil, false, err
	}
	if err := applyRawConnectionPoolEdit(rawGroup, req.ConnectionPool); err != nil {
		return management.StoredConfigKeyGroup{}, nil, nil, false, err
	}

	groupProxy, _ := rawGroup["proxy-url"].(string)
	allDisabled := len(liveGroup) > 0
	for _, key := range liveGroup {
		allDisabled = allDisabled && management.IsExcludedAll(key.ExcludedModels)
	}

	positions := make(map[int]int, len(liveGroup))
	rawKeys := make([]map[string]any, 0, max(len(req.Keys), len(liveGroup)))
	secretRotated := false

	if len(req.Keys) == 0 {
		// Metadata/settings-only save: retain every stored key verbatim.
		topAPIKey := strings.TrimSpace(req.APIKey)
		seen := make(map[string]bool, len(storedGroup.RawKeys))
		for i, storedKey := range storedGroup.RawKeys {
			cloned := management.DeepCloneJSONMap(storedKey)
			if i == 0 && topAPIKey != "" {
				if topAPIKey != strings.TrimSpace(liveGroup[0].APIKey) {
					secretRotated = true
				}
				cloned["api-key"] = topAPIKey
			}
			keyVal, _ := cloned["api-key"].(string)
			keyVal = strings.TrimSpace(keyVal)
			if seen[keyVal] {
				return management.StoredConfigKeyGroup{}, nil, nil, false, newProviderWriteErrorWithCode(http.StatusBadRequest, "duplicate API keys are not allowed", providerDuplicateKeyCode)
			}
			seen[keyVal] = true
			applyRawKeyBehavior(cloned, policy)
			positions[i] = len(rawKeys)
			rawKeys = append(rawKeys, cloned)
		}
	} else {
		seen := make(map[string]bool, len(req.Keys))
		for pos, item := range req.Keys {
			source := -1
			submittedKey := strings.TrimSpace(item.APIKey)
			if item.SourceIndex != nil {
				source = *item.SourceIndex
				if source < 0 || source >= len(liveGroup) {
					return management.StoredConfigKeyGroup{}, nil, nil, false, newProviderWriteErrorWithCode(http.StatusConflict, "the source key changed; reload the provider", providerStaleIdentityCode)
				}
			} else if submittedKey == "" && len(liveGroup) == 1 && pos == 0 {
				source = 0
			} else if submittedKey != "" {
				for idx, existing := range liveGroup {
					if strings.TrimSpace(existing.APIKey) == submittedKey {
						if _, alreadyUsed := positions[idx]; !alreadyUsed {
							source = idx
						}
						break
					}
				}
			}

			var rawKey map[string]any
			isNewKey := source < 0
			apiKey := submittedKey
			if !isNewKey {
				if _, duplicate := positions[source]; duplicate {
					return management.StoredConfigKeyGroup{}, nil, nil, false, newProviderWriteErrorWithCode(http.StatusBadRequest, "duplicate source keys are not allowed", providerDuplicateKeyCode)
				}
				if apiKey == "" {
					apiKey = strings.TrimSpace(liveGroup[source].APIKey)
				} else if apiKey != strings.TrimSpace(liveGroup[source].APIKey) {
					secretRotated = true
				}
				rawKey = management.DeepCloneJSONMap(storedGroup.RawKeys[source])
				if rawKey == nil {
					rawKey = map[string]any{}
				}
				positions[source] = len(rawKeys)
			} else {
				if apiKey == "" {
					continue
				}
				rawKey = map[string]any{}
				if len(storedGroup.RawKeys) > 0 {
					inheritRawKeyBehavior(rawKey, storedGroup.RawKeys[0])
				}
			}
			if apiKey == "" {
				continue
			}
			if seen[apiKey] {
				return management.StoredConfigKeyGroup{}, nil, nil, false, newProviderWriteErrorWithCode(http.StatusBadRequest, "duplicate API keys are not allowed", providerDuplicateKeyCode)
			}
			seen[apiKey] = true

			rawKey["api-key"] = apiKey
			updateRawKeyProxyURL(rawKey, groupProxy, item.ProxyURL, isNewKey)
			if item.Weight != nil {
				rawKey["weight"] = *item.Weight
			} else {
				delete(rawKey, "weight")
			}
			if err := applyRawConnectionPoolEdit(rawKey, item.ConnectionPool); err != nil {
				return management.StoredConfigKeyGroup{}, nil, nil, false, err
			}
			applyRawKeyBehavior(rawKey, policy)

			// A newly added key in an already-disabled group whose disabled state
			// was carried on individual keys rather than on the group inherits
			// disabled status without rewriting existing keys' exclusions.
			if isNewKey && req.Disabled && allDisabled && !rawGroupHasExcludedAll(rawGroup) {
				rawKey["excluded-models"] = []any{management.ExcludedAllPattern}
			}
			rawKeys = append(rawKeys, rawKey)
		}
	}

	if len(rawKeys) == 0 {
		return management.StoredConfigKeyGroup{}, nil, nil, false, newProviderWriteErrorWithCode(http.StatusBadRequest, "an API key is required", providerKeyRequiredCode)
	}

	nextGroup := management.StoredConfigKeyGroup{RawGroup: rawGroup, RawKeys: rawKeys}
	if req.Disabled != allDisabled {
		management.ApplyGroupDisabledState(&nextGroup, req.Disabled)
	}

	effectiveEntries := make([]management.ConfigAPIKey, 0, len(nextGroup.RawKeys))
	for _, rk := range nextGroup.RawKeys {
		effective, err := effectiveConfigAPIKeyFromRaw(nextGroup.RawGroup, rk)
		if err != nil {
			return management.StoredConfigKeyGroup{}, nil, nil, false, err
		}
		effectiveEntries = append(effectiveEntries, effective)
	}
	requiresConfirmation := len(positions) < len(liveGroup) || secretRotated
	_ = family
	return nextGroup, effectiveEntries, positions, requiresConfirmation, nil
}

func rawGroupHasExcludedAll(rawGroup map[string]any) bool {
	var excl []string
	raw, ok := rawGroup["excluded-models"]
	if !ok || raw == nil {
		return false
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return false
	}
	if err := json.Unmarshal(data, &excl); err != nil {
		return false
	}
	return management.IsExcludedAll(excl)
}

func decodeRawModelAliases(raw any) ([]management.ModelAlias, error) {
	if raw == nil {
		return nil, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var models []management.ModelAlias
	if err := json.Unmarshal(data, &models); err != nil {
		return nil, err
	}
	return models, nil
}

func decodeRawErrorRules(raw any) ([]management.RequestScopedErrorRule, error) {
	if raw == nil {
		return nil, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var rules []management.RequestScopedErrorRule
	if err := json.Unmarshal(data, &rules); err != nil {
		return nil, err
	}
	return rules, nil
}

func decodeRawOptionalBool(raw any) *bool {
	b, ok := raw.(bool)
	if !ok {
		return nil
	}
	return &b
}

func applyRawGroupPolicy(rawGroup map[string]any, policy providerPolicyEdit, legacyDisableCooling bool) error {
	if policy.policy == nil {
		nextCooling := editedDisableCooling(decodeRawOptionalBool(rawGroup["disable-cooling"]), legacyDisableCooling)
		if nextCooling == nil {
			delete(rawGroup, "disable-cooling")
		} else {
			rawGroup["disable-cooling"] = *nextCooling
		}
	} else {
		storedRules, err := decodeRawErrorRules(rawGroup["request-scoped-errors"])
		if err != nil {
			return err
		}
		rules, err := editedErrorRules(storedRules, policy.policy.ErrorRules)
		if err != nil {
			return err
		}
		if cooling, _ := overrideValue(policy.policy.Cooling); cooling == nil {
			delete(rawGroup, "disable-cooling")
		} else {
			rawGroup["disable-cooling"] = *cooling
		}
		if policy.policy.RequestRetry == nil {
			delete(rawGroup, "request-retry")
		} else {
			rawGroup["request-retry"] = *policy.policy.RequestRetry
		}
		if len(rules) == 0 {
			delete(rawGroup, "request-scoped-errors")
		} else {
			wireRules, err := management.WireValue(rules)
			if err != nil {
				return err
			}
			rawGroup["request-scoped-errors"] = wireRules
		}
	}
	if policy.behavior != nil && policy.behavior.AllowVertexSignatures != nil && policy.capabilities.hasAllowVertexSignatures {
		if *policy.behavior.AllowVertexSignatures {
			rawGroup["allow-vertex-signatures"] = true
		} else {
			delete(rawGroup, "allow-vertex-signatures")
		}
	}
	return nil
}

// inheritRawKeyBehavior seeds a newly added key in an existing group with the
// anchor key's dialect behavior switches before applying any explicit edits,
// so adding a key without toggling switches keeps the connection's behavior.
func inheritRawKeyBehavior(dst, anchor map[string]any) {
	if anchor == nil {
		return
	}
	for _, field := range []string{
		"alpha-search",
		"websockets",
		"disable-codex-cloaking",
		"rebuild-mid-system-message",
		"native-tool-search",
		"interactions",
		"openapi",
		"openapi-location",
	} {
		if val, ok := anchor[field]; ok && val != nil {
			dst[field] = val
		}
	}
}

func applyRawKeyBehavior(rawKey map[string]any, policy providerPolicyEdit) {
	behavior := policy.behavior
	if behavior == nil {
		return
	}
	if behavior.AlphaSearch != nil {
		if *behavior.AlphaSearch {
			rawKey["alpha-search"] = true
		} else {
			delete(rawKey, "alpha-search")
		}
	}
	if behavior.Websockets != nil {
		if *behavior.Websockets {
			rawKey["websockets"] = true
		} else {
			delete(rawKey, "websockets")
		}
	}
	if behavior.CodexCloaking != "" {
		if v, _ := overrideValue(behavior.CodexCloaking); v == nil {
			delete(rawKey, "disable-codex-cloaking")
		} else {
			rawKey["disable-codex-cloaking"] = *v
		}
	}
	if behavior.RebuildMidSystemMessage != nil {
		if *behavior.RebuildMidSystemMessage {
			rawKey["rebuild-mid-system-message"] = true
		} else {
			delete(rawKey, "rebuild-mid-system-message")
		}
	}
	if behavior.NativeToolSearch != nil {
		if *behavior.NativeToolSearch {
			rawKey["native-tool-search"] = true
		} else {
			delete(rawKey, "native-tool-search")
		}
	}
	if behavior.Interactions != nil {
		if *behavior.Interactions {
			rawKey["interactions"] = true
		} else {
			delete(rawKey, "interactions")
		}
	}
	if behavior.OpenAPI != "" {
		if v := openAPIOverrideValue(behavior.OpenAPI); v == nil {
			delete(rawKey, "openapi")
		} else {
			rawKey["openapi"] = *v
		}
	}
	if behavior.OpenAPILocation != nil {
		loc := strings.TrimSpace(*behavior.OpenAPILocation)
		if loc == "" {
			delete(rawKey, "openapi-location")
		} else {
			rawKey["openapi-location"] = loc
		}
	}
}

func applyRawConnectionPoolEdit(target map[string]any, raw json.RawMessage) error {
	pool, isSet, err := parseProviderPoolEdit(raw)
	if err != nil || !isSet {
		return err
	}
	if pool == nil {
		delete(target, "connection-pool")
		return nil
	}
	var existing *management.ConnectionPoolConfig
	if cur, ok := target["connection-pool"]; ok && cur != nil {
		data, err := json.Marshal(cur)
		if err != nil {
			return err
		}
		var decoded management.ConnectionPoolConfig
		if err := json.Unmarshal(data, &decoded); err != nil {
			return err
		}
		existing = &decoded
	}
	replaced := management.ReplaceConnectionPoolSettings(existing, pool)
	wire, err := management.WireObject(replaced)
	if err != nil {
		return err
	}
	target["connection-pool"] = wire
	return nil
}

// updateRawKeyProxyURL preserves exact proxy ownership on existing keys and
// ensures new keys with a blank proxy inherit the group default.
func updateRawKeyProxyURL(rawKey map[string]any, groupProxy, submittedProxy string, isNewKey bool) {
	submitted := strings.TrimSpace(submittedProxy)
	gp := strings.TrimSpace(groupProxy)
	if isNewKey {
		if submitted == "" || submitted == gp {
			delete(rawKey, "proxy-url")
		} else {
			rawKey["proxy-url"] = submitted
		}
		return
	}
	rawVal, hasOwn := rawKey["proxy-url"]
	effective := gp
	if hasOwn && rawVal != nil {
		own, _ := rawVal.(string)
		effective = strings.TrimSpace(own)
	}
	if submitted == effective {
		// Unchanged in the form: preserve whether this key owns the override
		// (even when equal to the group default) or inherits from the group.
		return
	}
	switch {
	case submitted == "":
		if gp == "" {
			delete(rawKey, "proxy-url")
		} else {
			// Explicit empty override clears the non-empty group proxy for this key.
			rawKey["proxy-url"] = ""
		}
	case gp != "" && submitted == gp:
		// Explicitly edited to match the group default: restore inheritance so
		// future group proxy edits apply to this key.
		delete(rawKey, "proxy-url")
	default:
		rawKey["proxy-url"] = submitted
	}
}

func effectiveConfigAPIKeyFromRaw(rawGroup, rawKey map[string]any) (management.ConfigAPIKey, error) {
	merged := map[string]any{}
	for k, v := range rawGroup {
		if k == "name" || k == "keys" {
			continue
		}
		merged[k] = v
	}
	for k, v := range rawKey {
		if v != nil {
			merged[k] = v
		}
	}
	data, err := json.Marshal(merged)
	if err != nil {
		return management.ConfigAPIKey{}, err
	}
	var entry management.ConfigAPIKey
	if err := json.Unmarshal(data, &entry); err != nil {
		return management.ConfigAPIKey{}, err
	}
	return entry, nil
}

// isConnectionAnchorOverlay reports whether an overlay document belongs to the
// connection as a whole (anchored at its first positional ID) rather than
// carrying independent entries per runtime credential.
func isConnectionAnchorOverlay(preference string) bool {
	switch preference {
	case repository.PreferenceProviderIcons,
		repository.PreferenceProviderOrder,
		repository.PreferenceProviderBalanceKeys,
		repository.PreferenceProviderBalancePins,
		repository.PreferenceRoutingCardOrder,
		repository.PreferenceDashboardProviderOrder:
		return true
	}
	return false
}

// remapBalancePinValue translates a stored connection balance pin index using
// keyMoves (oldKeyIndex -> newKeyIndex). When keyMoves is nil (ungrouped legacy
// moves), the stored pin is kept unchanged; when keyMoves is non-nil (including
// empty when every key was replaced), the pin follows its surviving credential
// and is cleared when that credential was removed.
func remapBalancePinValue(stored string, keyMoves map[int]int) (string, bool) {
	if stored == "" {
		return "", false
	}
	if keyMoves == nil {
		return stored, true
	}
	oldIdx, err := strconv.Atoi(strings.TrimSpace(stored))
	if err != nil || oldIdx < 0 {
		return "", false
	}
	nextIdx, kept := keyMoves[oldIdx]
	if !kept || nextIdx < 0 {
		return "", false
	}
	return strconv.Itoa(nextIdx), true
}

// rekeyProviderConnectionMetadata atomically remaps all positional overlays
// (including connection balance pins) and pricing catalog provider IDs after a
// verified grouped connection edit or delete.
func (h *Handler) rekeyProviderConnectionMetadata(
	ctx context.Context,
	prefix string,
	start, oldSize int,
	ids []string,
	sources map[int]int,
	edit providerMetadataEdit,
) error {
	return h.rekeyProviderConnectionMetadataWithExtras(ctx, prefix, start, oldSize, ids, sources, edit, nil)
}

func (h *Handler) rekeyProviderConnectionMetadataWithExtras(
	ctx context.Context,
	prefix string,
	start, oldSize int,
	ids []string,
	sources map[int]int,
	edit providerMetadataEdit,
	extraDocs map[string]string,
) error {
	anchor := fmt.Sprintf("%s%d", prefix, start)
	remap := func(index int) (int, bool) {
		switch {
		case index < start:
			return index, true
		case index >= start+oldSize:
			return index + len(ids) - oldSize, true
		default:
			if sources == nil {
				return 0, false
			}
			position, keep := sources[index-start]
			return start + position, keep
		}
	}
	onAnchor := func(index int) (int, bool) {
		switch {
		case index < start:
			return index, true
		case index >= start+oldSize:
			return index + len(ids) - oldSize, true
		default:
			return index, index == start && len(ids) > 0
		}
	}

	documents := make(map[string]string, len(positionalProviderOverlays)+len(extraDocs))
	for _, preference := range positionalProviderOverlays {
		if preference == repository.PreferenceProviderNames && edit.name != "" && h.beforeProviderNamesSave != nil {
			h.beforeProviderNamesSave()
		}
		values, err := h.loadStringPreference(ctx, preference)
		if err != nil {
			return err
		}
		keyPrefix := overlayKeyPrefix[preference]
		oldAnchorVal := values[keyPrefix+anchor]

		if isConnectionAnchorOverlay(preference) {
			shifted := remapProviderPositions(values, keyPrefix+prefix, onAnchor)
			if len(ids) > 0 {
				switch preference {
				case repository.PreferenceProviderBalancePins:
					if nextPin, keep := remapBalancePinValue(oldAnchorVal, sources); keep {
						shifted[keyPrefix+anchor] = nextPin
					} else {
						delete(shifted, keyPrefix+anchor)
					}
				case repository.PreferenceProviderBalanceKeys:
					if edit.modifies(preference) {
						if value := edit.value(preference, oldAnchorVal); value == "" {
							delete(shifted, keyPrefix+anchor)
						} else {
							shifted[keyPrefix+anchor] = value
						}
					}
				}
			}
			data, err := json.Marshal(shifted)
			if err != nil {
				return err
			}
			documents[preference] = string(data)
			continue
		}

		shifted := remapProviderPositions(values, keyPrefix+prefix, remap)
		if len(ids) > 0 {
			if preference == repository.PreferenceProviderNames && edit.name != "" {
				for _, memberID := range ids {
					shifted[keyPrefix+memberID] = edit.name
				}
			} else if edit.modifies(preference) {
				value := edit.value(preference, oldAnchorVal)
				if value == "" {
					delete(shifted, keyPrefix+anchor)
				} else {
					shifted[keyPrefix+anchor] = value
				}
			} else if shifted[keyPrefix+anchor] == "" && oldAnchorVal != "" {
				// Preserve the connection's anchor metadata when an unedited
				// field's original key 0 moved to another slot or was removed.
				shifted[keyPrefix+anchor] = oldAnchorVal
			}
		}
		data, err := json.Marshal(shifted)
		if err != nil {
			return err
		}
		documents[preference] = string(data)
	}
	for key, raw := range extraDocs {
		documents[key] = raw
	}
	return h.repo.PutProviderPreferencesAfterRemap(ctx, documents, prefix, remap)
}

func remapProviderPositions(values map[string]string, prefix string, remap func(int) (int, bool)) map[string]string {
	shifted := make(map[string]string, len(values))
	for id, value := range values {
		if strings.HasPrefix(id, prefix) {
			if position, err := strconv.Atoi(strings.TrimPrefix(id, prefix)); err == nil {
				if next, keep := remap(position); keep {
					shifted[fmt.Sprintf("%s%d", prefix, next)] = value
				}
				continue
			}
		}
		shifted[id] = value
	}
	return shifted
}
