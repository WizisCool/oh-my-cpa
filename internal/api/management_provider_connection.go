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
	"time"

	"github.com/google/uuid"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

type pendingRemapKind string

const (
	pendingRemapUpdate       pendingRemapKind = "update"
	pendingRemapCompatUpdate pendingRemapKind = "compat_update"
	pendingRemapCreate       pendingRemapKind = "create"
	pendingRemapMove         pendingRemapKind = "move"
	pendingRemapDelete       pendingRemapKind = "delete"

	providerLayoutRevisionHeader = "X-OMC-Provider-Layout-Revision"

	// pendingPreparedRestartGrace bounds how long after a process restart an
	// uncommitted write-ahead intent whose CPA version did not advance waits
	// before assuming the crashed process's PATCH never reached CPA.
	pendingPreparedRestartGrace = 10 * time.Second
	// pendingPreparedInFlightTTL bounds how long a same-process uncommitted
	// intent whose CPA If-Match version has not advanced stays pending before
	// assuming an ambiguous transport error permanently dropped the PATCH.
	pendingPreparedInFlightTTL = 2 * time.Minute
)

// pendingRemapKeySpec matches one committed credential on readback using only
// keyed-HMAC fingerprints, so no raw API keys or endpoint credentials are ever
// stored in SQLite. IdentityFingerprint hashes the full normalized routing
// identity (including prefix, proxy, headers, and connection pool), while
// MemberIdentityFingerprint hashes the exact runtime-distinguishing member
// scope (raw trimmed base-url, priority, weight, models) for unchanged delete
// or resize successors so lagged readback cannot mistake a deleted sibling for
// its successor even when routing fields match.
type pendingRemapKeySpec struct {
	KeyFingerprint            string `json:"key_fingerprint"`
	EndpointFingerprint       string `json:"endpoint_fingerprint,omitempty"`
	IdentityFingerprint       string `json:"identity_fingerprint,omitempty"`
	MemberIdentityFingerprint string `json:"member_identity_fingerprint,omitempty"`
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

type pendingCompatExpectation struct {
	Name                string                `json:"name"`
	EndpointFingerprint string                `json:"endpoint_fingerprint,omitempty"`
	GroupFingerprint    string                `json:"group_fingerprint,omitempty"`
	Keys                []pendingRemapKeySpec `json:"keys,omitempty"`
}

type pendingConnectionRemap struct {
	ID                                    string                        `json:"id"`
	Kind                                  pendingRemapKind              `json:"kind"`
	Committed                             bool                          `json:"committed,omitempty"`
	BootID                                string                        `json:"boot_id,omitempty"`
	BaseConfigVersion                     string                        `json:"base_config_version,omitempty"`
	PreparedAtUnixMS                      int64                         `json:"prepared_at_unix_ms,omitempty"`
	BeforeGroupFingerprint                string                        `json:"before_group_fingerprint,omitempty"`
	BeforeSourceGroupFingerprint          string                        `json:"before_source_group_fingerprint,omitempty"`
	AfterGroupFingerprint                 string                        `json:"after_group_fingerprint,omitempty"`
	SourceFamily                          string                        `json:"source_family,omitempty"`
	SourceID                              string                        `json:"source_id,omitempty"`
	SourceCount                           int                           `json:"source_count,omitempty"`
	TargetFamily                          string                        `json:"target_family"`
	ExpectedIndex                         int                           `json:"expected_index,omitempty"`
	OldSize                               int                           `json:"old_size,omitempty"`
	ExpectedFamilyLen                     *int                          `json:"expected_family_len,omitempty"`
	ExpectedBeforeKeys                    []pendingRemapKeySpec         `json:"expected_before_keys,omitempty"`
	ExpectedAfterKeys                     []pendingRemapKeySpec         `json:"expected_after_keys,omitempty"`
	ExpectedBeforeCompat                  []pendingCompatExpectation    `json:"expected_before_compat,omitempty"`
	ExpectedAfterCompat                   []pendingCompatExpectation    `json:"expected_after_compat,omitempty"`
	ExpectedNextKey                       *pendingRemapKeySpec          `json:"expected_next_key,omitempty"`
	ExpectedNextCompat                    *pendingCompatExpectation     `json:"expected_next_compat,omitempty"`
	WasTailGroup                          bool                          `json:"was_tail_group,omitempty"`
	RequireManualUncommittedDeleteConfirm bool                          `json:"require_manual_uncommitted_delete_confirm,omitempty"`
	ExpectedCompatName                    string                        `json:"expected_compat_name,omitempty"`
	ExpectedCompatEndpointFingerprint     string                        `json:"expected_compat_endpoint_fingerprint,omitempty"`
	ExpectedCompatGroupFingerprint        string                        `json:"expected_compat_group_fingerprint,omitempty"`
	ExpectedKeys                          []pendingRemapKeySpec         `json:"expected_keys"`
	ExpectedVertex                        []pendingVertexKeyExpectation `json:"expected_vertex,omitempty"`
	IsGroupedMove                         bool                          `json:"is_grouped_move,omitempty"`
	HasKeyEdits                           bool                          `json:"has_key_edits,omitempty"`
	Positions                             map[int]int                   `json:"positions,omitempty"`
	Edit                                  persistedMetadataEdit         `json:"edit"`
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
	case errors.Is(err, management.ErrProviderHiddenDuplicateConflict):
		return newProviderWriteErrorWithCode(
			http.StatusConflict,
			"this credential has a hidden duplicate in CPA's stored configuration; remove the duplicate in config.yaml before making this change",
			providerHiddenDuplicateConflictCode,
		)
	case errors.Is(err, management.ErrProviderSourceConflict):
		return newProviderWriteErrorWithCode(http.StatusConflict, "the full provider group could not be matched to its stored keys", providerStaleIdentityCode)
	default:
		return err
	}
}

// providerNativeScopedMemberToken derives one secret-free membership identity
// token for a native config API-key credential: CPA's live runtime auth_index
// when present and unique within its family, or a keyed-HMAC fingerprint
// (binding live auth_index plus exact runtime-distinguishing member scope)
// when CPA omits a live auth_index or assigns the same auth_index to multiple
// sibling credentials in the same family.
func providerNativeScopedMemberToken(cipher security.Fingerprinter, family management.ConfigKeyFamily, liveAuthIndex, memberScope string, disambiguateShared bool) string {
	trimmedIdx := strings.TrimSpace(liveAuthIndex)
	if trimmedIdx != "" && !disambiguateShared {
		return trimmedIdx
	}
	if cipher == nil || memberScope == "" {
		return ""
	}
	scope := strings.ToLower(strings.TrimSpace(string(family))) + "\x00" + trimmedIdx + "\x00" + memberScope
	fp, err := security.Fingerprint(cipher, "provider-native-member-identity", scope)
	if err != nil || !strings.HasPrefix(fp, "hmac:") {
		return ""
	}
	return fp
}

// providerNativeMemberToken derives one secret-free membership identity token
// for a native config API-key credential: CPA's live runtime auth_index when
// present, or an endpoint-scoped keyed-HMAC fingerprint when CPA omits a live
// auth_index. Including the resolved endpoint keeps unindexed credentials using
// the same API key at different endpoints distinct.
func providerNativeMemberToken(cipher security.Fingerprinter, family management.ConfigKeyFamily, liveAuthIndex, apiKey, baseURL string) string {
	if trimmed := strings.TrimSpace(liveAuthIndex); trimmed != "" {
		return trimmed
	}
	trimmedKey := strings.TrimSpace(apiKey)
	if cipher == nil || trimmedKey == "" {
		return ""
	}
	canonicalEndpoint := management.CanonicalFamilyEndpoint(family, baseURL)
	scope := strings.ToLower(strings.TrimSpace(string(family))) + "\x00" + canonicalEndpoint + "\x00" + trimmedKey
	fp, err := security.Fingerprint(cipher, "provider-native-member-identity", scope)
	if err != nil || !strings.HasPrefix(fp, "hmac:") {
		return ""
	}
	return fp
}

// providerCompatStoredKeyFingerprint hashes an OpenAI-compatible credential's
// upstream name, API key, proxy URL, and weight under the instance cipher so
// duplicate unindexed keys routed through different proxies or weights receive
// distinct secret-free tokens.
func providerCompatStoredKeyFingerprint(cipher security.Fingerprinter, upstreamName, apiKey, proxyURL string, weight *int) string {
	trimmedKey := strings.TrimSpace(apiKey)
	if cipher == nil || trimmedKey == "" {
		return ""
	}
	weightPart := ""
	if weight != nil {
		weightPart = strconv.Itoa(*weight)
	}
	scope := strings.ToLower(strings.TrimSpace(upstreamName)) + "\x00" + trimmedKey + "\x00" + strings.TrimSpace(proxyURL) + "\x00" + weightPart
	fp, err := security.Fingerprint(cipher, "provider-compat-member-identity", scope)
	if err != nil || !strings.HasPrefix(fp, "hmac:") {
		return ""
	}
	return fp
}

// providerCompatUnindexedMemberToken hashes an unindexed OpenAI-compatible
// credential's identity plus its trimmed account-id (when non-empty) so
// unindexed sibling keys that differ only by account-id receive distinct
// membership confirmation tokens while leaving credential fingerprints unchanged.
func providerCompatUnindexedMemberToken(cipher security.Fingerprinter, upstreamName, apiKey, proxyURL string, weight *int, accountID string) string {
	trimmedAccount := strings.TrimSpace(accountID)
	if trimmedAccount == "" {
		return providerCompatStoredKeyFingerprint(cipher, upstreamName, apiKey, proxyURL, weight)
	}
	trimmedKey := strings.TrimSpace(apiKey)
	if cipher == nil || trimmedKey == "" {
		return ""
	}
	weightPart := ""
	if weight != nil {
		weightPart = strconv.Itoa(*weight)
	}
	scope := strings.ToLower(strings.TrimSpace(upstreamName)) + "\x00" + trimmedKey + "\x00" + strings.TrimSpace(proxyURL) + "\x00" + weightPart + "\x00account:" + trimmedAccount
	fp, err := security.Fingerprint(cipher, "provider-compat-member-identity", scope)
	if err != nil || !strings.HasPrefix(fp, "hmac:") {
		return ""
	}
	return fp
}

// providerCompatMemberToken derives one secret-free membership identity token
// for an OpenAI-compatible credential: CPA's live runtime auth_index when
// present, or providerCompatUnindexedMemberToken when CPA omits a live index
// (e.g. a disabled OpenAI-compatible provider).
func providerCompatMemberToken(cipher security.Fingerprinter, upstreamName, liveAuthIndex, apiKey, proxyURL string, weight *int, accountID string) string {
	if trimmed := strings.TrimSpace(liveAuthIndex); trimmed != "" {
		return trimmed
	}
	return providerCompatUnindexedMemberToken(cipher, upstreamName, apiKey, proxyURL, weight, accountID)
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

func providerNativeIdentityFingerprint(cipher security.Fingerprinter, family management.ConfigKeyFamily, entry management.ConfigAPIKey) string {
	if cipher == nil {
		return ""
	}
	scope := management.ConfigKeyReadbackScope(family, entry)
	if scope == "" {
		return ""
	}
	fp, err := security.Fingerprint(cipher, "provider-native-routing-identity", string(family)+"\x00"+scope)
	if err != nil || !strings.HasPrefix(fp, "hmac:") {
		return ""
	}
	return fp
}

func providerNativeMemberIdentityFingerprint(cipher security.Fingerprinter, family management.ConfigKeyFamily, entry management.ConfigAPIKey) string {
	if cipher == nil {
		return ""
	}
	scope := management.ConfigKeyMemberIdentityScope(family, entry)
	if scope == "" {
		return ""
	}
	fp, err := security.Fingerprint(cipher, "provider-native-member-readback", string(family)+"\x00"+scope)
	if err != nil || !strings.HasPrefix(fp, "hmac:") {
		return ""
	}
	return fp
}

func buildPendingRemapKeySpecForNative(cipher security.Fingerprinter, family management.ConfigKeyFamily, entry management.ConfigAPIKey) pendingRemapKeySpec {
	return pendingRemapKeySpec{
		KeyFingerprint:      providerKeyFingerprint(cipher, string(family), "", entry.APIKey),
		EndpointFingerprint: providerEndpointFingerprint(cipher, family, entry.BaseURL),
		IdentityFingerprint: providerNativeIdentityFingerprint(cipher, family, entry),
	}
}

func buildPendingRemapExactKeySpecForNative(cipher security.Fingerprinter, family management.ConfigKeyFamily, entry management.ConfigAPIKey) pendingRemapKeySpec {
	spec := buildPendingRemapKeySpecForNative(cipher, family, entry)
	spec.MemberIdentityFingerprint = providerNativeMemberIdentityFingerprint(cipher, family, entry)
	return spec
}

func buildPendingRemapExactKeysForNative(cipher security.Fingerprinter, family management.ConfigKeyFamily, entries []management.ConfigAPIKey) []pendingRemapKeySpec {
	out := make([]pendingRemapKeySpec, len(entries))
	for i, entry := range entries {
		out[i] = buildPendingRemapExactKeySpecForNative(cipher, family, entry)
	}
	return out
}

// buildPendingRemapNextKeySpecForNative builds the readback expectation for the
// immediate successor entry after a grouped edit or delete. It pins the full
// member fingerprint when either the mutated group or any other surviving entry
// in the family shares the successor's API key and routing readback scope (e.g.
// keyless or priority-distinct Claude siblings); otherwise it matches by key,
// endpoint, and routing identity so an unrelated external priority edit on an
// otherwise-unique successor cannot stall readback reconciliation.
func buildPendingRemapNextKeySpecForNative(
	cipher security.Fingerprinter,
	family management.ConfigKeyFamily,
	nextNeighbor management.ConfigAPIKey,
	groupEntries, otherSurvivors []management.ConfigAPIKey,
) pendingRemapKeySpec {
	spec := buildPendingRemapKeySpecForNative(cipher, family, nextNeighbor)
	nextScope := management.ConfigKeyReadbackScope(family, nextNeighbor)
	for _, member := range slices.Concat(groupEntries, otherSurvivors) {
		if strings.TrimSpace(member.APIKey) == strings.TrimSpace(nextNeighbor.APIKey) &&
			management.ConfigKeyReadbackScope(family, member) == nextScope {
			spec.MemberIdentityFingerprint = providerNativeMemberIdentityFingerprint(cipher, family, nextNeighbor)
			break
		}
	}
	return spec
}

func survivorsExcludingSuccessor(others []management.ConfigAPIKey, successorIdx int) []management.ConfigAPIKey {
	if successorIdx < 0 || successorIdx >= len(others) {
		return others
	}
	out := make([]management.ConfigAPIKey, 0, len(others)-1)
	out = append(out, others[:successorIdx]...)
	out = append(out, others[successorIdx+1:]...)
	return out
}

func matchesNativePrefixSpecs(
	cipher security.Fingerprinter,
	family management.ConfigKeyFamily,
	entries []management.ConfigAPIKey,
	expectedBefore []pendingRemapKeySpec,
) bool {
	if len(expectedBefore) == 0 {
		return true
	}
	if len(entries) < len(expectedBefore) {
		return false
	}
	for pos, want := range expectedBefore {
		if !matchesPendingKeySpec(cipher, family, entries[pos], want) {
			return false
		}
	}
	return true
}

func matchesNativeSuffixSpecs(
	cipher security.Fingerprinter,
	family management.ConfigKeyFamily,
	entries []management.ConfigAPIKey,
	expectedIndex int,
	expectedAfter []pendingRemapKeySpec,
) bool {
	if len(expectedAfter) == 0 {
		return true
	}
	if expectedIndex < 0 || len(entries) < expectedIndex+len(expectedAfter) {
		return false
	}
	for offset, want := range expectedAfter {
		if !matchesPendingKeySpec(cipher, family, entries[expectedIndex+offset], want) {
			return false
		}
	}
	return true
}

func storedConfigKeyGroupFingerprint(cipher security.Fingerprinter, group management.StoredConfigKeyGroup) string {
	if cipher == nil {
		return ""
	}
	canonical := group.ToMap()
	delete(canonical, "name")
	data, err := json.Marshal(canonical)
	if err != nil {
		return ""
	}
	fp, err := security.Fingerprint(cipher, "provider-stored-group-state", string(data))
	if err != nil || !strings.HasPrefix(fp, "hmac:") {
		return ""
	}
	return fp
}

func rawKeyHasBaseURLOverride(rawKey map[string]any) bool {
	if rawKey == nil {
		return false
	}
	rawURL, _ := rawKey["base-url"].(string)
	return strings.TrimSpace(rawURL) != ""
}

// verifyDistinctUnindexedMembers refuses destructive credential edits when two
// or more unindexed entries produce identical HMAC fallback tokens and therefore
// cannot prove which entry is at each source_index.
func verifyDistinctUnindexedMembers(actualTokens []string) error {
	seen := make(map[string]bool, len(actualTokens))
	for _, token := range actualTokens {
		trimmed := strings.TrimSpace(token)
		if !strings.HasPrefix(trimmed, "hmac:") {
			continue
		}
		if seen[trimmed] {
			return newProviderWriteErrorWithCode(
				http.StatusConflict,
				"duplicate unindexed credentials cannot be unambiguously identified for destructive edit; reload or enable the connection first",
				providerStaleIdentityCode,
			)
		}
		seen[trimmed] = true
	}
	return nil
}

// isSelfToggleTokenTransition reports whether every mismatching token pair
// between actual and expected is purely an auth_index <-> hmac transition
// caused by enabling or disabling the same provider.
func isSelfToggleTokenTransition(actual, expected []string) bool {
	if len(actual) != len(expected) {
		return false
	}
	for i := range actual {
		a := strings.TrimSpace(actual[i])
		e := strings.TrimSpace(expected[i])
		if a == "" || e == "" {
			return false
		}
		if a == e {
			continue
		}
		aHMAC := strings.HasPrefix(a, "hmac:")
		eHMAC := strings.HasPrefix(e, "hmac:")
		if aHMAC == eHMAC {
			return false
		}
	}
	return true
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

// verifyNativeConnectionMembership verifies connection-mode preconditions for a
// native config API-key group, binding shared runtime auth_indexes to each
// credential's complete runtime-distinguishing member scope so concurrent
// sibling reorders or shifts cannot mutate the wrong group. Whenever any
// credential in liveGroup shares its runtime auth_index with another sibling
// (hasSharedAuthIndex), full routing-bound expected_auth_indexes confirmation
// is required even for edits, toggles, renames, and key-preserving protocol
// moves. If another visible sibling in the same family has an identical member
// scope (hasIndistinguishableSibling), neither confirmation tokens nor lagged
// readback can tell the two groups apart, so the mutation fails closed before
// touching CPA.
func verifyNativeConnectionMembership(
	actualTokens, scopedTokens, liveAuthIndexes []string,
	hasSharedAuthIndex, hasIndistinguishableSibling bool,
	expectedAuthIndex string,
	expectedAuthIndexes []string,
	requireFullList bool,
) error {
	if hasIndistinguishableSibling {
		return newProviderWriteErrorWithCode(
			http.StatusConflict,
			"another visible connection in this family has identical credentials and settings; disambiguate or remove the duplicate in config.yaml before making this change",
			providerStaleIdentityCode,
		)
	}
	stale := func() error {
		return newProviderWriteErrorWithCode(
			http.StatusConflict,
			"the connection's credentials changed; reload the provider",
			providerStaleIdentityCode,
		)
	}
	if hasSharedAuthIndex {
		requireFullList = true
	}
	hasFullExpected := len(expectedAuthIndexes) > 0
	if expected := strings.TrimSpace(expectedAuthIndex); expected != "" {
		if len(actualTokens) == 0 {
			return stale()
		}
		if hasFullExpected {
			anchor := ""
			if len(liveAuthIndexes) > 0 {
				anchor = strings.TrimSpace(liveAuthIndexes[0])
			}
			if anchor == "" {
				anchor = strings.TrimSpace(actualTokens[0])
			}
			if anchor != expected && strings.TrimSpace(actualTokens[0]) != expected {
				return stale()
			}
		} else if strings.TrimSpace(actualTokens[0]) != expected {
			return stale()
		}
	}
	if !requireFullList && !hasFullExpected {
		return nil
	}
	if len(actualTokens) == 0 {
		if !hasFullExpected {
			return nil
		}
		return stale()
	}
	if !hasFullExpected || len(actualTokens) != len(expectedAuthIndexes) {
		return stale()
	}
	for i, actual := range actualTokens {
		actualTrimmed := strings.TrimSpace(actual)
		expectedTrimmed := strings.TrimSpace(expectedAuthIndexes[i])
		if actualTrimmed == "" || expectedTrimmed == "" {
			return stale()
		}
		if actualTrimmed == expectedTrimmed {
			continue
		}
		// Keep a routing-scoped HMAC token captured while a sibling shared this
		// auth_index valid for the exact same credential even after the sibling
		// is removed, while still rejecting any shifted sibling whose routing
		// scope differs.
		scopedTrimmed := ""
		if i < len(scopedTokens) {
			scopedTrimmed = strings.TrimSpace(scopedTokens[i])
		}
		if strings.HasPrefix(expectedTrimmed, "hmac:") && scopedTrimmed != "" && expectedTrimmed == scopedTrimmed {
			continue
		}
		return stale()
	}
	return nil
}

func (h *Handler) loadSharedProviderAuthIndexesOnStartup() {
	if h == nil {
		return
	}
	_ = h.ensureSharedProviderAuthIndexesLoaded()
}

func (h *Handler) ensureSharedProviderAuthIndexesLoaded() error {
	if h == nil {
		return nil
	}
	h.sharedAuthIndexMu.Lock()
	if h.sharedAuthIndexesLoaded {
		h.sharedAuthIndexMu.Unlock()
		return nil
	}
	h.sharedAuthIndexMu.Unlock()

	h.sharedAuthIndexPersistMu.Lock()
	defer h.sharedAuthIndexPersistMu.Unlock()

	h.sharedAuthIndexMu.Lock()
	if h.sharedAuthIndexesLoaded {
		h.sharedAuthIndexMu.Unlock()
		return nil
	}
	repo := h.repo
	h.sharedAuthIndexMu.Unlock()

	var persisted map[string][]string
	if repo != nil {
		readCtx, cancel := context.WithTimeout(context.Background(), providerMetadataWriteTimeout)
		raw, found, err := repo.GetPreference(readCtx, repository.PreferenceSharedProviderAuthIndexes)
		cancel()
		if err != nil {
			if h.logger != nil {
				h.logger.Warn("failed to restore shared provider auth indexes on startup", "error", err.Error())
			}
			return err
		}
		if found && strings.TrimSpace(raw) != "" {
			if err := json.Unmarshal([]byte(raw), &persisted); err != nil {
				if h.logger != nil {
					h.logger.Warn("failed to decode shared provider auth indexes on startup", "error", err.Error())
				}
				return err
			}
		}
	}

	h.sharedAuthIndexMu.Lock()
	defer h.sharedAuthIndexMu.Unlock()
	if h.sharedAuthIndexes == nil && len(persisted) > 0 {
		h.sharedAuthIndexes = make(map[management.ConfigKeyFamily]map[string]struct{}, len(persisted))
	}
	for family, indexes := range persisted {
		fam := management.ConfigKeyFamily(strings.TrimSpace(family))
		if fam == "" {
			continue
		}
		set := h.sharedAuthIndexes[fam]
		if set == nil {
			set = make(map[string]struct{}, len(indexes))
			h.sharedAuthIndexes[fam] = set
		}
		for _, idx := range indexes {
			if trimmed := strings.TrimSpace(idx); trimmed != "" {
				set[trimmed] = struct{}{}
			}
		}
	}
	h.sharedAuthIndexesLoaded = true
	return nil
}

func (h *Handler) recordSharedAuthIndex(family management.ConfigKeyFamily, authIndex string) {
	trimmed := strings.TrimSpace(authIndex)
	if h == nil || family == "" || trimmed == "" {
		return
	}
	h.sharedAuthIndexMu.Lock()
	defer h.sharedAuthIndexMu.Unlock()
	if h.sharedAuthIndexes == nil {
		h.sharedAuthIndexes = make(map[management.ConfigKeyFamily]map[string]struct{})
	}
	set := h.sharedAuthIndexes[family]
	if set == nil {
		set = make(map[string]struct{})
		h.sharedAuthIndexes[family] = set
	}
	if _, exists := set[trimmed]; exists {
		return
	}
	set[trimmed] = struct{}{}
	h.sharedAuthIndexesGen++
}

func (h *Handler) wasSharedAuthIndex(family management.ConfigKeyFamily, authIndex string) bool {
	trimmed := strings.TrimSpace(authIndex)
	if h == nil || family == "" || trimmed == "" {
		return false
	}
	h.sharedAuthIndexMu.Lock()
	defer h.sharedAuthIndexMu.Unlock()
	_, ok := h.sharedAuthIndexes[family][trimmed]
	return ok
}

func (h *Handler) persistSharedAuthIndexes(ctx context.Context) error {
	if h == nil || h.repo == nil || h.cfg.IsDemoMode {
		return nil
	}
	if err := h.ensureSharedProviderAuthIndexesLoaded(); err != nil {
		return newProviderWriteError(http.StatusInternalServerError, "failed to load shared provider auth index tracking before gateway write")
	}
	h.sharedAuthIndexMu.Lock()
	dirty := h.sharedAuthIndexesGen != h.sharedAuthIndexesPersisted && len(h.sharedAuthIndexes) > 0
	h.sharedAuthIndexMu.Unlock()
	if !dirty {
		return nil
	}
	h.sharedAuthIndexPersistMu.Lock()
	defer h.sharedAuthIndexPersistMu.Unlock()

	h.sharedAuthIndexMu.Lock()
	gen := h.sharedAuthIndexesGen
	if gen == h.sharedAuthIndexesPersisted || len(h.sharedAuthIndexes) == 0 {
		h.sharedAuthIndexMu.Unlock()
		return nil
	}
	snapshot := make(map[string][]string, len(h.sharedAuthIndexes))
	for fam, set := range h.sharedAuthIndexes {
		if len(set) == 0 {
			continue
		}
		list := make([]string, 0, len(set))
		for idx := range set {
			list = append(list, idx)
		}
		slices.Sort(list)
		snapshot[string(fam)] = list
	}
	h.sharedAuthIndexMu.Unlock()
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		return newProviderWriteError(http.StatusInternalServerError, "failed to encode shared provider auth index tracking")
	}
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
	err = h.repo.PutPreference(persistCtx, repository.PreferenceSharedProviderAuthIndexes, string(encoded))
	cancel()
	if err != nil {
		return newProviderWriteError(http.StatusInternalServerError, "failed to persist shared provider auth index tracking before gateway write")
	}
	h.sharedAuthIndexMu.Lock()
	if gen > h.sharedAuthIndexesPersisted {
		h.sharedAuthIndexesPersisted = gen
	}
	h.sharedAuthIndexMu.Unlock()
	return nil
}

func (h *Handler) configKeysMemberTokens(
	family management.ConfigKeyFamily,
	liveGroup, others []management.ConfigAPIKey,
) (tokens, scopedTokens, liveAuthIndexes []string, hasSharedAuthIndex, hasIndistinguishableSibling bool) {
	var cipher security.Fingerprinter
	if h != nil {
		cipher = h.cipher
	}
	authCounts := make(map[string]int, len(liveGroup)+len(others))
	otherScopes := make(map[string]struct{}, len(others))
	for _, entry := range liveGroup {
		if idx := strings.TrimSpace(entry.AuthIndex); idx != "" {
			authCounts[idx]++
		}
	}
	for _, entry := range others {
		if idx := strings.TrimSpace(entry.AuthIndex); idx != "" {
			authCounts[idx]++
		}
		if otherScope := management.ConfigKeyMemberIdentityScope(family, entry); otherScope != "" {
			otherScopes[otherScope] = struct{}{}
		}
	}
	for idx, count := range authCounts {
		if count > 1 {
			h.recordSharedAuthIndex(family, idx)
		}
	}
	tokens = make([]string, len(liveGroup))
	scopedTokens = make([]string, len(liveGroup))
	liveAuthIndexes = make([]string, len(liveGroup))
	for i, key := range liveGroup {
		idx := strings.TrimSpace(key.AuthIndex)
		shared := idx != "" && (authCounts[idx] > 1 || h.wasSharedAuthIndex(family, idx))
		if shared {
			hasSharedAuthIndex = true
		}
		scope := management.ConfigKeyMemberIdentityScope(family, key)
		if scope != "" {
			if _, dup := otherScopes[scope]; dup {
				hasIndistinguishableSibling = true
			}
		}
		liveAuthIndexes[i] = idx
		scopedTokens[i] = providerNativeScopedMemberToken(cipher, family, idx, scope, true)
		tokens[i] = providerNativeScopedMemberToken(cipher, family, idx, scope, shared)
	}
	return tokens, scopedTokens, liveAuthIndexes, hasSharedAuthIndex, hasIndistinguishableSibling
}

func (h *Handler) openAICompatMemberTokens(entry management.OpenAICompatibility) []string {
	var cipher security.Fingerprinter
	if h != nil {
		cipher = h.cipher
	}
	tokens := make([]string, 0, len(entry.APIKeyEntries)+len(entry.LegacyAPIKeys))
	for _, key := range entry.APIKeyEntries {
		tokens = append(tokens, providerCompatMemberToken(cipher, entry.Name, key.AuthIndex, key.APIKey, key.ProxyURL, key.Weight, key.AccountID))
	}
	for _, key := range entry.LegacyAPIKeys {
		tokens = append(tokens, providerCompatMemberToken(cipher, entry.Name, "", key, "", nil, ""))
	}
	return tokens
}

func (h *Handler) openAICompatStoredKeyFingerprints(entry management.OpenAICompatibility) []string {
	var cipher security.Fingerprinter
	if h != nil {
		cipher = h.cipher
	}
	fps := make([]string, 0, len(entry.APIKeyEntries)+len(entry.LegacyAPIKeys))
	for _, key := range entry.APIKeyEntries {
		fps = append(fps, providerCompatStoredKeyFingerprint(cipher, entry.Name, key.APIKey, key.ProxyURL, key.Weight))
	}
	for _, key := range entry.LegacyAPIKeys {
		fps = append(fps, providerCompatStoredKeyFingerprint(cipher, entry.Name, key, "", nil))
	}
	return fps
}

func (h *Handler) instanceBootID() string {
	if h == nil {
		return ""
	}
	h.pendingRemapMu.Lock()
	defer h.pendingRemapMu.Unlock()
	if h.bootID == "" {
		h.bootID = uuid.NewString()
	}
	return h.bootID
}

func parseProviderLayoutRevision(raw string) uint64 {
	rev, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0
	}
	return rev
}

func (h *Handler) loadProviderLayoutRevision(ctx context.Context) uint64 {
	if h == nil || h.repo == nil {
		return 0
	}
	raw, found, err := h.repo.GetPreference(ctx, repository.PreferenceProviderLayoutRevision)
	if err != nil || !found {
		return 0
	}
	return parseProviderLayoutRevision(raw)
}

func (h *Handler) nextProviderLayoutRevision(ctx context.Context) string {
	return strconv.FormatUint(h.loadProviderLayoutRevision(ctx)+1, 10)
}

func setProviderLayoutRevisionHeader(writer http.ResponseWriter, revision uint64) {
	if writer == nil {
		return
	}
	writer.Header().Set(providerLayoutRevisionHeader, strconv.FormatUint(revision, 10))
}

func openAICompatGroupFingerprint(cipher security.Fingerprinter, entry management.OpenAICompatibility) string {
	group, err := management.StoredOpenAICompatibilityGroup(entry)
	if err != nil {
		return ""
	}
	return storedConfigKeyGroupFingerprint(cipher, group)
}

func (h *Handler) mutateConfigKeyConnection(
	ctx context.Context,
	client *management.Client,
	spec providerConfigFamilySpec,
	index int,
	mutate func([]management.ConfigAPIKey, management.StoredConfigKeyGroup, []management.ConfigAPIKey, *management.ConfigAPIKey, string) (*management.StoredConfigKeyGroup, error),
	onUpdateResult func(context.Context, error),
	afterUpdate func(context.Context) error,
) error {
	return gatedProviderListWrite(h, ctx, []string{string(spec.Family)},
		func(context.Context) (struct{}, error) { return struct{}{}, nil },
		func(ctx context.Context, _ struct{}) error {
			err := providerConnectionError(client.MutateConfigKeyGroup(ctx, spec.Family, index, mutate))
			if onUpdateResult != nil {
				onUpdateResult(ctx, err)
			}
			return err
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
	var intent pendingConnectionRemap

	err := h.mutateConfigKeyConnection(ctx, client, spec, index, func(liveGroup []management.ConfigAPIKey, storedGroup management.StoredConfigKeyGroup, others []management.ConfigAPIKey, nextNeighbor *management.ConfigAPIKey, baseConfigVersion string) (*management.StoredConfigKeyGroup, error) {
		actualTokens, scopedTokens, liveAuthIndexes, hasSharedAuthIndex, hasIndistinguishableSibling := h.configKeysMemberTokens(spec.Family, liveGroup, others)
		if err := verifyNativeConnectionMembership(actualTokens, scopedTokens, liveAuthIndexes, hasSharedAuthIndex, hasIndistinguishableSibling, req.ExpectedAuthIndex, req.ExpectedAuthIndexes, false); err != nil {
			return nil, err
		}
		nextGroup, builtEntries, builtPositions, requiresConfirmation, err := editStoredConfigKeyGroup(string(spec.Family), req, liveGroup, storedGroup, models, policy)
		if err != nil {
			return nil, err
		}
		if requiresConfirmation {
			if err := verifyNativeConnectionMembership(actualTokens, scopedTokens, liveAuthIndexes, hasSharedAuthIndex, hasIndistinguishableSibling, req.ExpectedAuthIndex, req.ExpectedAuthIndexes, true); err != nil {
				return nil, err
			}
			if err := verifyDistinctUnindexedMembers(actualTokens); err != nil {
				return nil, err
			}
		}
		if err := verifyConfigProviderKeys(spec.Family, others, builtEntries, -1); err != nil {
			return nil, err
		}
		if hasIndistinguishableVisibleSibling(spec.Family, builtEntries, others) {
			return nil, newProviderWriteErrorWithCode(
				http.StatusConflict,
				"this change would make two visible connections in this family identical; disambiguate them before saving",
				providerStaleIdentityCode,
			)
		}
		if management.GroupWouldRevealHiddenDuplicateTwin(spec.Family, liveGroup, builtEntries) {
			return nil, providerConnectionError(management.ErrProviderHiddenDuplicateConflict)
		}
		if err := h.verifyGroupedBalanceKeyAmbiguityPreserved(ctx, spec.IDPrefix, index, len(liveGroup), len(builtEntries), builtPositions, meta); err != nil {
			return nil, err
		}
		if hasSharedAuthIndex {
			if err := h.persistSharedAuthIndexes(ctx); err != nil {
				return nil, err
			}
		}
		var expectedNext *pendingRemapKeySpec
		wasTailGroup := false
		if nextNeighbor != nil {
			specNext := buildPendingRemapNextKeySpecForNative(h.cipher, spec.Family, *nextNeighbor, slices.Concat(liveGroup, builtEntries), survivorsExcludingSuccessor(others, index))
			expectedNext = &specNext
		} else {
			wasTailGroup = true
		}
		candidate := pendingConnectionRemap{
			Kind:                   pendingRemapUpdate,
			Committed:              false,
			BaseConfigVersion:      baseConfigVersion,
			BeforeGroupFingerprint: storedConfigKeyGroupFingerprint(h.cipher, storedGroup),
			AfterGroupFingerprint:  storedConfigKeyGroupFingerprint(h.cipher, nextGroup),
			TargetFamily:           string(spec.Family),
			ExpectedIndex:          index,
			OldSize:                len(liveGroup),
			ExpectedNextKey:        expectedNext,
			WasTailGroup:           wasTailGroup,
			ExpectedKeys:           buildPendingRemapKeysForNative(h.cipher, spec.Family, builtEntries),
			ExpectedVertex:         buildPendingVertexExpectations(h.cipher, spec.Family, builtEntries),
			Positions:              maps.Clone(builtPositions),
			Edit:                   persistedEditFrom(meta),
		}
		if err := h.preparePendingConnectionRemap(ctx, &candidate); err != nil {
			return nil, err
		}
		intent = candidate
		ids = make([]string, len(builtEntries))
		for pos := range builtEntries {
			ids[pos] = fmt.Sprintf("%s%d", spec.IDPrefix, index+pos)
		}
		return &nextGroup, nil
	}, func(ctx context.Context, writeErr error) {
		if intent.ID == "" {
			return
		}
		if writeErr == nil {
			h.markPendingConnectionRemapCommittedInMemory(intent.ID)
			return
		}
		if isDefinitiveCPARefusal(writeErr) {
			h.discardPendingConnectionRemap(ctx, intent.ID)
		}
	}, func(ctx context.Context) error {
		readCtx, readCancel := context.WithTimeout(ctx, providerReconcileReadTimeout)
		applied, isReadErr, matched := h.verifyUpdateConnectionReadback(readCtx, client, spec, index, intent.OldSize, intent.ExpectedKeys, intent.ExpectedVertex, intent.ExpectedNextKey, intent.WasTailGroup)
		if !matched && isReadErr {
			applied, _, matched = h.verifyUpdateConnectionReadback(readCtx, client, spec, index, intent.OldSize, intent.ExpectedKeys, intent.ExpectedVertex, intent.ExpectedNextKey, intent.WasTailGroup)
		}
		readCancel()
		if !matched {
			h.persistPendingConnectionRemapCommittedBestEffort(ctx, intent.ID)
			return newProviderWriteErrorWithCode(http.StatusBadGateway, "the saved connection could not be matched to the credentials CPA reports; reload before retrying", providerMetadataUnverifiedCode)
		}
		ids = make([]string, len(applied))
		for pos := range ids {
			ids[pos] = fmt.Sprintf("%s%d", spec.IDPrefix, index+pos)
		}
		sources := composeSourceMoves(intent.Positions, invertIndexMap(applied))
		extraDocs, err := h.pendingRemapsDocExcluding(intent.ID)
		if err != nil {
			return err
		}
		sqliteCtx, sqliteCancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
		defer sqliteCancel()
		if err := h.rekeyProviderConnectionMetadataWithExtras(sqliteCtx, spec.IDPrefix, index, intent.OldSize, ids, sources, meta, extraDocs); err != nil {
			h.persistPendingConnectionRemapCommittedBestEffort(ctx, intent.ID)
			return err
		}
		h.removePendingConnectionRemapInMemory(intent.ID)
		return nil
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
	var intent pendingConnectionRemap
	err := h.mutateConfigKeyConnection(ctx, client, spec, index, func(liveGroup []management.ConfigAPIKey, storedGroup management.StoredConfigKeyGroup, others []management.ConfigAPIKey, nextNeighbor *management.ConfigAPIKey, baseConfigVersion string) (*management.StoredConfigKeyGroup, error) {
		actualTokens, scopedTokens, liveAuthIndexes, hasSharedAuthIndex, hasIndistinguishableSibling := h.configKeysMemberTokens(spec.Family, liveGroup, others)
		if err := verifyNativeConnectionMembership(actualTokens, scopedTokens, liveAuthIndexes, hasSharedAuthIndex, hasIndistinguishableSibling, expectedAuthIndex, expectedAuthIndexes, true); err != nil {
			return nil, err
		}
		if management.GroupHasHiddenDuplicateTwin(spec.Family, liveGroup) {
			return nil, providerConnectionError(management.ErrProviderHiddenDuplicateConflict)
		}
		if err := h.snapshotProvidersBeforeDelete(ctx, client); err != nil {
			return nil, err
		}
		if hasSharedAuthIndex {
			if err := h.persistSharedAuthIndexes(ctx); err != nil {
				return nil, err
			}
		}
		var expectedNext *pendingRemapKeySpec
		wasTailGroup := false
		if nextNeighbor != nil {
			specNext := buildPendingRemapNextKeySpecForNative(h.cipher, spec.Family, *nextNeighbor, liveGroup, survivorsExcludingSuccessor(others, index))
			expectedNext = &specNext
		} else {
			wasTailGroup = true
		}
		var expectedBefore []pendingRemapKeySpec
		if index > 0 && index <= len(others) {
			expectedBefore = make([]pendingRemapKeySpec, index)
			for pos := 0; pos < index; pos++ {
				expectedBefore[pos] = buildPendingRemapNextKeySpecForNative(
					h.cipher,
					spec.Family,
					others[pos],
					liveGroup,
					survivorsExcludingSuccessor(others, pos),
				)
			}
		}
		var expectedAfter []pendingRemapKeySpec
		if index >= 0 && index < len(others) {
			expectedAfter = make([]pendingRemapKeySpec, len(others)-index)
			for pos := index; pos < len(others); pos++ {
				expectedAfter[pos-index] = buildPendingRemapNextKeySpecForNative(
					h.cipher,
					spec.Family,
					others[pos],
					liveGroup,
					survivorsExcludingSuccessor(others, pos),
				)
			}
		}
		expectedFamilyLen := len(others)
		requireManualUncommittedDelete := hasSharedAuthIndex
		if !requireManualUncommittedDelete {
			otherKeySet := make(map[string]struct{}, len(others))
			for _, other := range others {
				if k := strings.TrimSpace(other.APIKey); k != "" {
					otherKeySet[k] = struct{}{}
				}
			}
			for _, member := range liveGroup {
				k := strings.TrimSpace(member.APIKey)
				if k == "" {
					requireManualUncommittedDelete = true
					break
				}
				if _, shared := otherKeySet[k]; shared {
					requireManualUncommittedDelete = true
					break
				}
			}
		}
		candidate := pendingConnectionRemap{
			Kind:                                  pendingRemapDelete,
			Committed:                             false,
			BaseConfigVersion:                     baseConfigVersion,
			BeforeGroupFingerprint:                storedConfigKeyGroupFingerprint(h.cipher, storedGroup),
			TargetFamily:                          string(spec.Family),
			ExpectedIndex:                         index,
			OldSize:                               len(liveGroup),
			ExpectedFamilyLen:                     &expectedFamilyLen,
			ExpectedBeforeKeys:                    expectedBefore,
			ExpectedAfterKeys:                     expectedAfter,
			ExpectedNextKey:                       expectedNext,
			WasTailGroup:                          wasTailGroup,
			RequireManualUncommittedDeleteConfirm: requireManualUncommittedDelete,
			ExpectedKeys:                          buildPendingRemapExactKeysForNative(h.cipher, spec.Family, liveGroup),
		}
		if err := h.preparePendingConnectionRemap(ctx, &candidate); err != nil {
			return nil, err
		}
		intent = candidate
		count = len(liveGroup)
		return nil, nil
	}, func(ctx context.Context, writeErr error) {
		if intent.ID == "" {
			return
		}
		if writeErr == nil {
			h.markPendingConnectionRemapCommittedInMemory(intent.ID)
			return
		}
		if isDefinitiveCPARefusal(writeErr) {
			h.discardPendingConnectionRemap(ctx, intent.ID)
		}
	}, func(ctx context.Context) error {
		readCtx, readCancel := context.WithTimeout(ctx, providerReconcileReadTimeout)
		isReadErr, matched := h.verifyDeleteConnectionReadback(readCtx, client, spec, index, intent.ExpectedBeforeKeys, intent.ExpectedAfterKeys, intent.ExpectedNextKey, intent.WasTailGroup)
		if !matched && isReadErr {
			_, matched = h.verifyDeleteConnectionReadback(readCtx, client, spec, index, intent.ExpectedBeforeKeys, intent.ExpectedAfterKeys, intent.ExpectedNextKey, intent.WasTailGroup)
		}
		readCancel()
		if !matched {
			h.persistPendingConnectionRemapCommittedBestEffort(ctx, intent.ID)
			return newProviderWriteErrorWithCode(http.StatusBadGateway, "the deleted connection could not be verified against the credentials CPA reports; reload before retrying", providerMetadataUnverifiedCode)
		}
		extraDocs, err := h.pendingRemapsDocExcluding(intent.ID)
		if err != nil {
			return err
		}
		sqliteCtx, sqliteCancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
		defer sqliteCancel()
		if err := h.rekeyProviderConnectionMetadataWithExtras(sqliteCtx, spec.IDPrefix, index, count, nil, nil, providerMetadataEdit{}, extraDocs); err != nil {
			h.persistPendingConnectionRemapCommittedBestEffort(ctx, intent.ID)
			return err
		}
		h.removePendingConnectionRemapInMemory(intent.ID)
		return nil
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
		out[i] = buildPendingRemapKeySpecForNative(cipher, family, entry)
	}
	return out
}

func buildPendingRemapKeyForCompatKey(cipher security.Fingerprinter, compatName, apiKey, proxyURL string, weight *int) pendingRemapKeySpec {
	if strings.TrimSpace(apiKey) != "" {
		return pendingRemapKeySpec{
			KeyFingerprint: providerCompatStoredKeyFingerprint(cipher, compatName, apiKey, proxyURL, weight),
		}
	}
	if cipher == nil {
		return pendingRemapKeySpec{}
	}
	weightPart := ""
	if weight != nil {
		weightPart = strconv.Itoa(*weight)
	}
	scope := strings.ToLower(strings.TrimSpace(compatName)) + "\x00" + strings.TrimSpace(proxyURL) + "\x00" + weightPart
	fp, err := security.Fingerprint(cipher, "provider-compat-keyless-member", scope)
	if err != nil || !strings.HasPrefix(fp, "hmac:") {
		return pendingRemapKeySpec{}
	}
	return pendingRemapKeySpec{IdentityFingerprint: fp}
}

func compatKeySpecMatches(got, want pendingRemapKeySpec) bool {
	if want.KeyFingerprint != "" {
		return got.KeyFingerprint != "" && got.KeyFingerprint == want.KeyFingerprint
	}
	return got.KeyFingerprint == "" && want.IdentityFingerprint != "" && got.IdentityFingerprint == want.IdentityFingerprint
}

func buildPendingRemapKeysForCompat(cipher security.Fingerprinter, compatName string, entry management.OpenAICompatibility) []pendingRemapKeySpec {
	out := make([]pendingRemapKeySpec, 0, len(entry.APIKeyEntries)+len(entry.LegacyAPIKeys))
	for _, k := range entry.APIKeyEntries {
		out = append(out, buildPendingRemapKeyForCompatKey(cipher, compatName, k.APIKey, k.ProxyURL, k.Weight))
	}
	for _, k := range entry.LegacyAPIKeys {
		out = append(out, buildPendingRemapKeyForCompatKey(cipher, compatName, k, "", nil))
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

func matchesPendingKeySpec(cipher security.Fingerprinter, family management.ConfigKeyFamily, entry management.ConfigAPIKey, want pendingRemapKeySpec) bool {
	if want.KeyFingerprint == "" {
		// Keyless URL-only credentials (e.g. Gemini/Interactions/Claude groups
		// with base-url and no api-key) have no key fingerprint; require a
		// nonempty routing/member identity fingerprint and confirm the candidate
		// is also keyless.
		if (want.IdentityFingerprint == "" && want.MemberIdentityFingerprint == "") || strings.TrimSpace(entry.APIKey) != "" {
			return false
		}
	} else {
		keyFP := providerKeyFingerprint(cipher, string(family), "", entry.APIKey)
		if keyFP == "" || keyFP != want.KeyFingerprint {
			return false
		}
	}
	endpointFP := providerEndpointFingerprint(cipher, family, entry.BaseURL)
	if endpointFP != want.EndpointFingerprint {
		return false
	}
	if want.EndpointFingerprint != "" {
		runtimeEndpointFP := providerEndpointFingerprint(cipher, family, entry.ProviderRuntimeView().BaseURL)
		if runtimeEndpointFP != want.EndpointFingerprint {
			return false
		}
	}
	if want.IdentityFingerprint != "" {
		if providerNativeIdentityFingerprint(cipher, family, entry) != want.IdentityFingerprint {
			return false
		}
	}
	if want.MemberIdentityFingerprint != "" {
		if providerNativeMemberIdentityFingerprint(cipher, family, entry) != want.MemberIdentityFingerprint {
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
		runtimeView := entry.ProviderRuntimeView()
		found := -1
		for candidate, want := range expectedKeys {
			if used[candidate] {
				continue
			}
			if !matchesPendingKeySpec(cipher, family, entry, want) {
				continue
			}
			if checkVertex && (!matchesPendingVertexExpectation(entry, expectedVertex[candidate]) ||
				!matchesPendingVertexExpectation(runtimeView, expectedVertex[candidate])) {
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
// committed grouped edit and verifies:
//  1. the complete group anchored at index matches the exact keyed-HMAC
//     credentials and resolved runtime endpoints written (and for Vertex, both
//     stored and runtime OpenAPI settings match);
//  2. affected runtime positions immediately following the edited group reflect
//     the updated span without requiring unrelated neighbor groups to be
//     complete in runtime.
func (h *Handler) verifyUpdateConnectionReadback(
	ctx context.Context,
	client *management.Client,
	spec providerConfigFamilySpec,
	index int,
	oldSize int,
	expectedKeys []pendingRemapKeySpec,
	expectedVertex []pendingVertexKeyExpectation,
	expectedNextKey *pendingRemapKeySpec,
	wasTailGroup bool,
) (applied map[int]int, isReadErr bool, matched bool) {
	stored, err := client.EditableConfigAPIKeys(ctx, spec.Family)
	if err != nil {
		return nil, true, false
	}
	start, end, complete := management.ConfigKeyGroupSpan(stored, index)
	if !complete || start != index || end-start != len(expectedKeys) {
		return nil, false, false
	}
	if expectedNextKey != nil {
		if end >= len(stored) || !matchesPendingKeySpec(h.cipher, spec.Family, stored[end], *expectedNextKey) {
			return nil, false, false
		}
	} else if wasTailGroup {
		if end != len(stored) {
			return nil, false, false
		}
	} else if oldSize > len(expectedKeys) && end < len(stored) {
		if nStart, _, nComplete := management.ConfigKeyGroupSpan(stored, end); !nComplete || nStart != end {
			return nil, false, false
		}
	}
	applied, ok := matchNativeKeySlice(h.cipher, spec.Family, stored[start:end], expectedKeys, expectedVertex)
	return applied, false, ok
}

func (h *Handler) verifyNativeDeleteLayout(
	family management.ConfigKeyFamily,
	entries []management.ConfigAPIKey,
	index int,
	expectedBeforeKeys []pendingRemapKeySpec,
	expectedAfterKeys []pendingRemapKeySpec,
	expectedNextKey *pendingRemapKeySpec,
	wasTailGroup bool,
) (prefixMatches, suffixMatches bool) {
	if index < 0 {
		return false, false
	}
	if index == 0 {
		prefixMatches = len(expectedBeforeKeys) == 0
	} else {
		// Require complete preceding-position coverage when deleting at index > 0;
		// legacy intents lacking ExpectedBeforeKeys cannot prove earlier slots
		// did not shift.
		prefixMatches = len(expectedBeforeKeys) == index &&
			matchesNativePrefixSpecs(h.cipher, family, entries, expectedBeforeKeys)
	}
	switch {
	case len(expectedAfterKeys) > 0:
		suffixMatches = matchesNativeSuffixSpecs(h.cipher, family, entries, index, expectedAfterKeys)
	case wasTailGroup:
		suffixMatches = len(entries) == index
	case expectedNextKey != nil:
		// Legacy non-tail intents recorded only the immediate successor. Only a
		// single-survivor layout (len == index+1) is completely proven by that
		// single expectation; additional later survivors cannot be verified.
		suffixMatches = len(entries) == index+1 &&
			matchesPendingKeySpec(h.cipher, family, entries[index], *expectedNextKey)
	default:
		suffixMatches = false
	}
	return prefixMatches, suffixMatches
}

// verifyDeleteConnectionReadback verifies that CPA's runtime list reflects a
// deleted native group before shifting later positional overlays down.
// Committed deletes (and uncommitted intents already confirmed by
// resolvePreparedIntentStatus) require complete prefix coverage [0..index) and
// full surviving suffix verification (all entries whose positional overlays
// shift down), allowing an unrelated concurrent tail append only when the full
// recorded suffix is present.
func (h *Handler) verifyDeleteConnectionReadback(
	ctx context.Context,
	client *management.Client,
	spec providerConfigFamilySpec,
	index int,
	expectedBeforeKeys []pendingRemapKeySpec,
	expectedAfterKeys []pendingRemapKeySpec,
	expectedNextKey *pendingRemapKeySpec,
	wasTailGroup bool,
) (isReadErr bool, matched bool) {
	stored, err := client.EditableConfigAPIKeys(ctx, spec.Family)
	if err != nil {
		return true, false
	}
	prefixOK, suffixOK := h.verifyNativeDeleteLayout(spec.Family, stored, index, expectedBeforeKeys, expectedAfterKeys, expectedNextKey, wasTailGroup)
	return false, prefixOK && suffixOK
}

func (h *Handler) matchCompatExpectation(entry management.OpenAICompatibility, want pendingCompatExpectation) bool {
	if _, ok := h.matchCompatRuntimeEntry(entry, want.Name, want.EndpointFingerprint, want.Keys, true); !ok {
		return false
	}
	if want.GroupFingerprint != "" {
		return openAICompatPendingRemapGroupToken(h.cipher, entry) == want.GroupFingerprint
	}
	return true
}

func (h *Handler) matchesCompatPrefixSpecs(
	entries []management.OpenAICompatibility,
	expectedBefore []pendingCompatExpectation,
) bool {
	if len(expectedBefore) == 0 {
		return true
	}
	if len(entries) < len(expectedBefore) {
		return false
	}
	for pos, want := range expectedBefore {
		if !h.matchCompatExpectation(entries[pos], want) {
			return false
		}
	}
	return true
}

func (h *Handler) matchesCompatSuffixSpecs(
	entries []management.OpenAICompatibility,
	expectedIndex int,
	expectedAfter []pendingCompatExpectation,
) bool {
	if len(expectedAfter) == 0 {
		return true
	}
	if expectedIndex < 0 || len(entries) < expectedIndex+len(expectedAfter) {
		return false
	}
	for offset, want := range expectedAfter {
		if !h.matchCompatExpectation(entries[expectedIndex+offset], want) {
			return false
		}
	}
	return true
}

func (h *Handler) verifyCompatDeleteLayout(
	entries []management.OpenAICompatibility,
	index int,
	expectedBefore []pendingCompatExpectation,
	expectedAfter []pendingCompatExpectation,
	expectedNext *pendingCompatExpectation,
	wasTailGroup bool,
) (prefixMatches, suffixMatches bool) {
	if index < 0 {
		return false, false
	}
	if index == 0 {
		prefixMatches = len(expectedBefore) == 0
	} else {
		prefixMatches = len(expectedBefore) == index &&
			h.matchesCompatPrefixSpecs(entries, expectedBefore)
	}
	switch {
	case len(expectedAfter) > 0:
		suffixMatches = h.matchesCompatSuffixSpecs(entries, index, expectedAfter)
	case wasTailGroup:
		suffixMatches = len(entries) == index
	case expectedNext != nil:
		suffixMatches = len(entries) == index+1 &&
			h.matchCompatExpectation(entries[index], *expectedNext)
	default:
		suffixMatches = false
	}
	return prefixMatches, suffixMatches
}

func (h *Handler) verifyCompatDeleteReadback(
	ctx context.Context,
	client *management.Client,
	index int,
	expectedBefore []pendingCompatExpectation,
	expectedAfter []pendingCompatExpectation,
	expectedNext *pendingCompatExpectation,
	wasTailGroup bool,
) (isReadErr bool, matched bool) {
	entries, err := client.EditableOpenAICompatibility(ctx)
	if err != nil {
		return true, false
	}
	prefixOK, suffixOK := h.verifyCompatDeleteLayout(entries, index, expectedBefore, expectedAfter, expectedNext, wasTailGroup)
	return false, prefixOK && suffixOK
}

func (h *Handler) matchCompatRuntimeEntry(
	entry management.OpenAICompatibility,
	expectedName string,
	expectedEndpointFP string,
	expectedKeys []pendingRemapKeySpec,
	requireOrder bool,
) (map[int]int, bool) {
	wantName := strings.TrimSpace(expectedName)
	if strings.TrimSpace(entry.Name) != wantName {
		return nil, false
	}
	if expectedEndpointFP != "" {
		gotEndpointFP := providerEndpointFingerprint(h.cipher, management.ConfigKeyFamily(openAICompatibilityFamily), entry.BaseURL)
		if gotEndpointFP != expectedEndpointFP {
			return nil, false
		}
	}
	gotSpecs := buildPendingRemapKeysForCompat(h.cipher, wantName, entry)
	if len(gotSpecs) != len(expectedKeys) {
		return nil, false
	}
	posMap := make(map[int]int, len(expectedKeys))
	if requireOrder {
		// In-place updates and delete readbacks require exact positional key
		// matching so a lagged runtime order [A,B] never finalizes [B,A].
		for pos, got := range gotSpecs {
			want := expectedKeys[pos]
			if !compatKeySpecMatches(got, want) {
				return nil, false
			}
			posMap[pos] = pos
		}
		return posMap, true
	}
	used := make([]bool, len(expectedKeys))
	for pos, got := range gotSpecs {
		if got.KeyFingerprint == "" && got.IdentityFingerprint == "" {
			return nil, false
		}
		found := -1
		for candidate, want := range expectedKeys {
			if !used[candidate] && compatKeySpecMatches(got, want) {
				found = candidate
				used[candidate] = true
				break
			}
		}
		if found < 0 {
			return nil, false
		}
		posMap[pos] = found
	}
	return posMap, true
}

// verifyCompatUpdateReadback reads CPA's live OpenAI-compatible runtime row at
// index after a grouped update and returns the runtime-key-offset ->
// submitted-key-index map so balance pins follow CPA's applied key order.
func (h *Handler) verifyCompatUpdateReadback(
	ctx context.Context,
	client *management.Client,
	index int,
	expectedName string,
	expectedEndpointFP string,
	expectedKeys []pendingRemapKeySpec,
) (applied map[int]int, isReadErr bool, matched bool) {
	entries, err := client.EditableOpenAICompatibility(ctx)
	if err != nil {
		return nil, true, false
	}
	if index < 0 || index >= len(entries) {
		return nil, false, false
	}
	posMap, ok := h.matchCompatRuntimeEntry(entries[index], expectedName, expectedEndpointFP, expectedKeys, true)
	return posMap, false, ok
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

// verifyCompatTailReadback reads CPA's live OpenAI-compatible runtime list
// after a family move, verifying the runtime row's own name, canonical endpoint
// fingerprint, and runtime credentials, and returning both the runtime row
// index and the runtime-key-offset -> submitted-key-index mapping so balance
// pins follow CPA's actual runtime order.
func (h *Handler) verifyCompatTailReadback(
	ctx context.Context,
	client *management.Client,
	expectedName string,
	expectedEndpointFP string,
	expectedKeys []pendingRemapKeySpec,
) (actualStart int, applied map[int]int, isReadErr bool, matched bool) {
	entries, err := client.EditableOpenAICompatibility(ctx)
	if err != nil {
		return 0, nil, true, false
	}
	for idx := len(entries) - 1; idx >= 0; idx-- {
		if posMap, ok := h.matchCompatRuntimeEntry(entries[idx], expectedName, expectedEndpointFP, expectedKeys, false); ok {
			return idx, posMap, false, true
		}
	}
	return 0, nil, false, false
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

// preparePendingConnectionRemap durably persists a write-ahead remap intent in
// SQLite BEFORE issuing a CPA PATCH. Failing here aborts the provider write
// before CPA is touched so an accepted upstream change can never lose its
// restart-recovery record if SQLite later fails or OMC restarts.
func (h *Handler) preparePendingConnectionRemap(ctx context.Context, remap *pendingConnectionRemap) error {
	if remap == nil {
		return nil
	}
	if remap.ID == "" {
		remap.ID = uuid.NewString()
	}
	if remap.BootID == "" {
		remap.BootID = h.instanceBootID()
	}
	if remap.PreparedAtUnixMS == 0 {
		remap.PreparedAtUnixMS = h.now().UnixMilli()
	}
	h.pendingRemapMu.Lock()
	if err := h.ensurePendingRemapsLoadedLocked(ctx); err != nil {
		h.pendingRemapMu.Unlock()
		return newProviderWriteError(http.StatusInternalServerError, "failed to load pending provider metadata reconciliations")
	}
	nextSnapshot := append(slices.Clone(h.pendingRemaps), *remap)
	h.pendingRemapMu.Unlock()

	if h.repo != nil {
		encoded, err := encodePendingRemaps(nextSnapshot)
		if err != nil {
			return newProviderWriteError(http.StatusInternalServerError, "failed to encode pending provider metadata reconciliation")
		}
		persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
		err = h.repo.PutPreference(persistCtx, repository.PreferencePendingProviderRemaps, encoded)
		cancel()
		if err != nil {
			return newProviderWriteError(http.StatusInternalServerError, "failed to persist pending provider metadata reconciliation before gateway write")
		}
	}

	h.pendingRemapMu.Lock()
	h.pendingRemaps = append(h.pendingRemaps, *remap)
	h.pendingRemapMu.Unlock()
	return nil
}

// discardPendingConnectionRemap removes a write-ahead intent after CPA
// definitively refused the write (or a pre-PATCH check failed).
func (h *Handler) discardPendingConnectionRemap(ctx context.Context, id string) {
	if id == "" {
		return
	}
	h.pendingRemapMu.Lock()
	next := make([]pendingConnectionRemap, 0, len(h.pendingRemaps))
	for _, item := range h.pendingRemaps {
		if item.ID != id {
			next = append(next, item)
		}
	}
	h.pendingRemaps = next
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
		h.logger.Warn("failed to clear refused pending provider metadata remap", "error", err.Error(), "id", id)
	}
}

func (h *Handler) markPendingConnectionRemapCommittedInMemory(id string) {
	if id == "" {
		return
	}
	h.pendingRemapMu.Lock()
	for i := range h.pendingRemaps {
		if h.pendingRemaps[i].ID == id {
			h.pendingRemaps[i].Committed = true
			break
		}
	}
	h.pendingRemapMu.Unlock()
}

func (h *Handler) persistPendingConnectionRemapCommittedBestEffort(ctx context.Context, id string) {
	if id == "" {
		return
	}
	h.pendingRemapMu.Lock()
	for i := range h.pendingRemaps {
		if h.pendingRemaps[i].ID == id {
			h.pendingRemaps[i].Committed = true
			break
		}
	}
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
		h.logger.Warn("failed to mark pending provider metadata remap committed", "error", err.Error(), "id", id)
	}
}

func (h *Handler) pendingRemapsDocExcluding(id string) (map[string]string, error) {
	h.pendingRemapMu.Lock()
	remaining := make([]pendingConnectionRemap, 0, len(h.pendingRemaps))
	for _, item := range h.pendingRemaps {
		if item.ID != id {
			remaining = append(remaining, item)
		}
	}
	h.pendingRemapMu.Unlock()
	encoded, err := encodePendingRemaps(remaining)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		repository.PreferencePendingProviderRemaps: encoded,
	}, nil
}

func (h *Handler) removePendingConnectionRemapInMemory(id string) {
	if id == "" {
		return
	}
	h.pendingRemapMu.Lock()
	remaining := make([]pendingConnectionRemap, 0, len(h.pendingRemaps))
	for _, item := range h.pendingRemaps {
		if item.ID != id {
			remaining = append(remaining, item)
		}
	}
	h.pendingRemaps = remaining
	h.pendingRemapMu.Unlock()
}

func isDefinitiveCPARefusal(err error) bool {
	if err == nil {
		return false
	}
	var httpErr *management.HTTPError
	var writeErr *providerWriteError
	return errors.Is(err, management.ErrProviderNotFound) ||
		errors.Is(err, management.ErrProviderHiddenDuplicateConflict) ||
		errors.Is(err, management.ErrProviderSourceConflict) ||
		errors.Is(err, management.ErrProviderDestinationConflict) ||
		errors.Is(err, management.ErrConfigChanged) ||
		errors.Is(err, management.ErrConfigRevisionProofMissing) ||
		errors.As(err, &writeErr) ||
		(errors.As(err, &httpErr) && httpErr.StatusCode >= 400 && httpErr.StatusCode < 500)
}

func (h *Handler) recordPendingConnectionRemap(ctx context.Context, remap pendingConnectionRemap) {
	if remap.ID == "" {
		remap.ID = uuid.NewString()
	}
	remap.Committed = true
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
	_, err := h.reconcilePendingConnectionRemapsWithStatusLocked(ctx, affectedFamilies...)
	return err
}

// reconcilePendingConnectionRemapsWithStatusLocked drains ready pending remaps
// under h.providerWrites and reports whether any pending remap actually applied
// positional metadata changes during this pass.
func (h *Handler) reconcilePendingConnectionRemapsWithStatusLocked(ctx context.Context, affectedFamilies ...string) (bool, error) {
	h.pendingRemapMu.Lock()
	loadErr := h.ensurePendingRemapsLoadedLocked(ctx)
	hasAny := len(h.pendingRemaps) > 0
	h.pendingRemapMu.Unlock()
	if loadErr != nil {
		return false, newProviderWriteError(http.StatusInternalServerError, "failed to load pending provider metadata reconciliations")
	}
	if !hasAny {
		return false, nil
	}
	didReconcile := false
	if client, err := h.capabilityClient(ctx); err == nil && client != nil {
		didReconcile = h.reconcilePendingConnectionRemapsWithClient(ctx, client)
	}
	h.pendingRemapMu.Lock()
	defer h.pendingRemapMu.Unlock()
	for _, item := range h.pendingRemaps {
		if item.affectsAny(affectedFamilies) {
			return didReconcile, newProviderWriteErrorWithCode(
				http.StatusServiceUnavailable,
				"a previous provider change is awaiting gateway readback reconciliation; retry shortly",
				providerMetadataUnverifiedCode,
			)
		}
	}
	return didReconcile, nil
}

type pendingRemapOutcome uint8

const (
	remapKeepPending pendingRemapOutcome = iota
	remapApplied
	remapDiscarded
)

func (h *Handler) reconcilePendingConnectionRemapsWithClient(ctx context.Context, client *management.Client) bool {
	h.pendingRemapMu.Lock()
	if err := h.ensurePendingRemapsLoadedLocked(ctx); err != nil || len(h.pendingRemaps) == 0 {
		h.pendingRemapMu.Unlock()
		return false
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

		outcome, commitErr := h.tryCommitPendingRemap(ctx, client, item, extraDocs)
		switch outcome {
		case remapApplied:
			if commitErr != nil {
				markBlocked(item)
				remaining = append(remaining, item)
				continue
			}
			appliedAny = true
		case remapDiscarded:
			if h.repo != nil {
				sqliteCtx, sqliteCancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
				err := h.repo.PutPreference(sqliteCtx, repository.PreferencePendingProviderRemaps, nextPendingJSON)
				sqliteCancel()
				if err != nil {
					markBlocked(item)
					remaining = append(remaining, item)
					continue
				}
			}
		default:
			markBlocked(item)
			remaining = append(remaining, item)
		}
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
	return appliedAny
}

func (h *Handler) storedGroupsMatchFingerprint(groups []management.StoredConfigKeyGroup, wantFP string) bool {
	if wantFP == "" {
		return false
	}
	for _, group := range groups {
		if storedConfigKeyGroupFingerprint(h.cipher, group) == wantFP {
			return true
		}
	}
	return false
}

func (h *Handler) storedGroupsContainNativeKeys(family management.ConfigKeyFamily, groups []management.StoredConfigKeyGroup, expectedKeys []pendingRemapKeySpec, requireSingleGroup bool) bool {
	if len(expectedKeys) == 0 {
		return false
	}
	matchSpecs := func(entries []management.ConfigAPIKey) bool {
		if len(entries) < len(expectedKeys) {
			return false
		}
		used := make([]bool, len(entries))
		for _, want := range expectedKeys {
			found := false
			for i, entry := range entries {
				if !used[i] && matchesPendingKeySpec(h.cipher, family, entry, want) {
					used[i] = true
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		return true
	}
	var allEntries []management.ConfigAPIKey
	for _, group := range groups {
		groupEntries := make([]management.ConfigAPIKey, 0, len(group.RawKeys))
		for _, rk := range group.RawKeys {
			eff, err := effectiveConfigAPIKeyFromRaw(group.RawGroup, rk)
			if err != nil {
				continue
			}
			groupEntries = append(groupEntries, eff)
		}
		if len(groupEntries) == len(expectedKeys) && matchSpecs(groupEntries) {
			return true
		}
		allEntries = append(allEntries, groupEntries...)
	}
	if !requireSingleGroup {
		return matchSpecs(allEntries)
	}
	return false
}

func (h *Handler) storedGroupsContainCompatEntry(groups []management.StoredConfigKeyGroup, expectedName, expectedEndpointFP string, expectedKeys []pendingRemapKeySpec) bool {
	wantName := strings.TrimSpace(expectedName)
	for _, group := range groups {
		name, _ := group.RawGroup["name"].(string)
		if strings.TrimSpace(name) != wantName {
			continue
		}
		if expectedEndpointFP != "" {
			rawURL, _ := group.RawGroup["base-url"].(string)
			if providerEndpointFingerprint(h.cipher, management.ConfigKeyFamily(openAICompatibilityFamily), rawURL) != expectedEndpointFP {
				continue
			}
		}
		if len(group.RawKeys) != len(expectedKeys) {
			continue
		}
		allMatch := true
		for pos, rk := range group.RawKeys {
			apiKey, _ := rk["api-key"].(string)
			proxyURL, _ := rk["proxy-url"].(string)
			var weight *int
			switch w := rk["weight"].(type) {
			case float64:
				v := int(w)
				weight = &v
			case int:
				v := w
				weight = &v
			}
			gotSpec := buildPendingRemapKeyForCompatKey(h.cipher, wantName, apiKey, proxyURL, weight)
			if !compatKeySpecMatches(gotSpec, expectedKeys[pos]) {
				allMatch = false
				break
			}
		}
		if allMatch {
			return true
		}
	}
	return false
}

func (h *Handler) compatEntryMatchesDeleteSource(entry management.OpenAICompatibility, item pendingConnectionRemap) bool {
	if item.ExpectedCompatGroupFingerprint != "" {
		return openAICompatPendingRemapGroupToken(h.cipher, entry) == item.ExpectedCompatGroupFingerprint
	}
	_, ok := h.matchCompatRuntimeEntry(entry, item.ExpectedCompatName, item.ExpectedCompatEndpointFingerprint, item.ExpectedKeys, true)
	return ok
}

func (h *Handler) compatEntriesContainDeleteSource(entries []management.OpenAICompatibility, item pendingConnectionRemap) bool {
	for _, entry := range entries {
		if h.compatEntryMatchesDeleteSource(entry, item) {
			return true
		}
	}
	return false
}

func (h *Handler) pendingPreparedInFlightWindow() time.Duration {
	ttl := pendingPreparedInFlightTTL
	if h != nil && h.cfg.RequestTimeout > 0 {
		if reqBound := h.cfg.RequestTimeout + pendingPreparedRestartGrace; reqBound > ttl {
			ttl = reqBound
		}
	}
	return ttl
}

// pendingIntentTerminalAtUnixMS returns the Unix timestamp in milliseconds
// after which an uncommitted write-ahead intent's original CPA PATCH is
// considered terminal (no longer able to land). Returns 0 when the intent is
// already committed or immediately terminal, and -1 when the intent has no
// valid timestamp from the current process and cannot prove termination.
func (h *Handler) pendingIntentTerminalAtUnixMS(item pendingConnectionRemap) int64 {
	if item.Committed {
		return 0
	}
	if item.BootID != "" && item.BootID != h.instanceBootID() {
		// Measure the post-restart grace period from the later of intent
		// preparation and current process startup so an intent prepared long
		// before a crash still waits a full grace period after the old
		// process exits.
		anchor := item.PreparedAtUnixMS
		if h != nil && !h.startTime.IsZero() {
			if startMS := h.startTime.UnixMilli(); startMS > anchor {
				anchor = startMS
			}
		}
		if anchor <= 0 {
			return 0
		}
		return anchor + pendingPreparedRestartGrace.Milliseconds()
	}
	if item.PreparedAtUnixMS <= 0 {
		return -1
	}
	return item.PreparedAtUnixMS + h.pendingPreparedInFlightWindow().Milliseconds()
}

// canDiscardUncommittedIntent determines whether an uncommitted write-ahead
// intent whose expected post-write state is absent in CPA is past its possible
// in-flight window and safe to discard.
func (h *Handler) canDiscardUncommittedIntent(item pendingConnectionRemap) bool {
	if item.Committed {
		return true
	}
	terminalAt := h.pendingIntentTerminalAtUnixMS(item)
	if terminalAt < 0 {
		return false
	}
	if terminalAt == 0 {
		return true
	}
	return h.now().UnixMilli() >= terminalAt
}

// canManuallyResolveUncommittedIntent checks whether an operator may manually
// resolve (discard or apply_shift) an uncommitted write-ahead intent. In
// addition to the local in-flight / post-restart waiting window, whenever the
// intent recorded CPA's pre-write If-Match config revision it requires CPA's
// live config revision to have moved past BaseConfigVersion so CPA's own
// If-Match check fences any delayed delivery of the original PATCH.
func (h *Handler) canManuallyResolveUncommittedIntent(item pendingConnectionRemap, liveConfigVersion string) (bool, string) {
	if item.Committed {
		return true, ""
	}
	if !h.canDiscardUncommittedIntent(item) {
		return false, "cannot manually resolve an uncommitted pending remap while the original gateway write may still be in flight; wait until the waiting window elapses and re-inspect CPA"
	}
	if baseVer := strings.TrimSpace(item.BaseConfigVersion); baseVer != "" {
		liveVer := strings.TrimSpace(liveConfigVersion)
		if liveVer == "" || strings.EqualFold(liveVer, baseVer) {
			return false, "cannot manually resolve an uncommitted pending remap while CPA's config revision still matches the original If-Match precondition; use reconcile if CPA is unchanged or wait until CPA's config revision advances"
		}
	}
	return true, ""
}

// resolvePreparedIntentStatus checks CPA's stored v8 configuration for a
// write-ahead intent whose PATCH outcome was interrupted (Committed == false).
// It distinguishes:
//   - confirmed: CPA definitely persisted the write -> wait for runtime readback and apply;
//   - discard:   CPA did not persist the write AND it can no longer land -> discard safely;
//   - neither:   CPA unreachable or in-flight PATCH could still land -> keep pending.
func (h *Handler) resolvePreparedIntentStatus(ctx context.Context, client *management.Client, item pendingConnectionRemap) (confirmed bool, discard bool) {
	if item.Committed {
		return true, false
	}
	var appliedInStored bool
	switch item.Kind {
	case pendingRemapCreate:
		spec, ok := lookupProviderConfigFamily(item.TargetFamily)
		if !ok {
			return false, false
		}
		groups, err := client.StoredKeyGroups(ctx, spec.Family)
		if err != nil {
			return false, false
		}
		appliedInStored = (item.AfterGroupFingerprint != "" && h.storedGroupsMatchFingerprint(groups, item.AfterGroupFingerprint)) ||
			h.storedGroupsContainNativeKeys(spec.Family, groups, item.ExpectedKeys, true)

	case pendingRemapUpdate:
		spec, ok := lookupProviderConfigFamily(item.TargetFamily)
		if !ok {
			return false, false
		}
		if item.BeforeGroupFingerprint != "" && item.BeforeGroupFingerprint == item.AfterGroupFingerprint {
			return false, h.canDiscardUncommittedIntent(item)
		}
		groups, err := client.StoredKeyGroups(ctx, spec.Family)
		if err != nil {
			return false, false
		}
		if item.AfterGroupFingerprint != "" && h.storedGroupsMatchFingerprint(groups, item.AfterGroupFingerprint) {
			appliedInStored = true
		} else if item.BeforeGroupFingerprint != "" && h.storedGroupsMatchFingerprint(groups, item.BeforeGroupFingerprint) {
			appliedInStored = false
		} else {
			appliedInStored = h.storedGroupsContainNativeKeys(spec.Family, groups, item.ExpectedKeys, true)
		}

	case pendingRemapCompatUpdate:
		if item.BeforeGroupFingerprint != "" && item.BeforeGroupFingerprint == item.AfterGroupFingerprint {
			return false, h.canDiscardUncommittedIntent(item)
		}
		groups, err := client.StoredKeyGroups(ctx, management.ConfigKeyFamily(openAICompatibilityFamily))
		if err != nil {
			return false, false
		}
		if item.AfterGroupFingerprint != "" && h.storedGroupsMatchFingerprint(groups, item.AfterGroupFingerprint) {
			appliedInStored = true
		} else if item.BeforeGroupFingerprint != "" && h.storedGroupsMatchFingerprint(groups, item.BeforeGroupFingerprint) {
			appliedInStored = false
		} else {
			appliedInStored = h.storedGroupsContainCompatEntry(groups, item.ExpectedCompatName, item.ExpectedCompatEndpointFingerprint, item.ExpectedKeys)
		}

	case pendingRemapDelete:
		groups, err := client.StoredKeyGroups(ctx, management.ConfigKeyFamily(item.TargetFamily))
		if err != nil {
			return false, false
		}
		if item.TargetFamily == openAICompatibilityFamily {
			visible, visErr := management.EditableOpenAICompatibilityFromStoredGroups(groups)
			if visErr != nil {
				return false, false
			}
			sourcePresent := (item.BeforeGroupFingerprint != "" && h.storedGroupsMatchFingerprint(groups, item.BeforeGroupFingerprint)) ||
				h.compatEntriesContainDeleteSource(visible, item)
			if sourcePresent {
				// Only auto-discard when the source still sits at its original
				// position and the family count has not shrunk; otherwise an
				// identical surviving twin or external removal makes the
				// outcome ambiguous and must stay pending for operator review.
				if item.ExpectedFamilyLen != nil && len(visible) != *item.ExpectedFamilyLen+item.OldSize {
					return false, false
				}
				if item.ExpectedIndex < 0 || item.ExpectedIndex >= len(visible) || !h.compatEntryMatchesDeleteSource(visible[item.ExpectedIndex], item) {
					return false, false
				}
				appliedInStored = false
			} else {
				if item.RequireManualUncommittedDeleteConfirm {
					return false, false
				}
				if item.ExpectedFamilyLen != nil && len(visible) != *item.ExpectedFamilyLen {
					return false, false
				}
				prefixOK, suffixOK := h.verifyCompatDeleteLayout(visible, item.ExpectedIndex, item.ExpectedBeforeCompat, item.ExpectedAfterCompat, item.ExpectedNextCompat, item.WasTailGroup)
				if !prefixOK || !suffixOK {
					return false, false
				}
				appliedInStored = true
			}
		} else if spec, ok := lookupProviderConfigFamily(item.TargetFamily); ok {
			visible, visErr := management.EditableConfigAPIKeysFromStoredGroups(spec.Family, groups)
			if visErr != nil {
				return false, false
			}
			sourcePresent := (item.BeforeGroupFingerprint != "" && h.storedGroupsMatchFingerprint(groups, item.BeforeGroupFingerprint)) ||
				h.storedGroupsContainNativeKeys(spec.Family, groups, item.ExpectedKeys, true)
			if sourcePresent {
				if item.ExpectedFamilyLen != nil && len(visible) != *item.ExpectedFamilyLen+item.OldSize {
					return false, false
				}
				if item.OldSize > 0 {
					end := item.ExpectedIndex + item.OldSize
					if item.ExpectedIndex < 0 || end > len(visible) {
						return false, false
					}
					if _, ok := matchNativeKeySlice(h.cipher, spec.Family, visible[item.ExpectedIndex:end], item.ExpectedKeys, nil); !ok {
						return false, false
					}
				}
				appliedInStored = false
			} else {
				if item.RequireManualUncommittedDeleteConfirm {
					// Newly admitted same-key or keyless sibling deletes cannot
					// distinguish an applied delete from an external removal of
					// another sibling plus an in-place edit of the surviving
					// target purely from post-hoc layout. Hold pending for
					// explicit audited operator inspection and resolution.
					return false, false
				}
				if item.ExpectedFamilyLen != nil && len(visible) != *item.ExpectedFamilyLen {
					// The exact source is absent, yet the family count does not
					// equal the expected post-delete length. Retain the pending
					// record without shifting overlays or expiring the owed remap.
					return false, false
				}
				prefixOK, suffixOK := h.verifyNativeDeleteLayout(spec.Family, visible, item.ExpectedIndex, item.ExpectedBeforeKeys, item.ExpectedAfterKeys, item.ExpectedNextKey, item.WasTailGroup)
				if !prefixOK || !suffixOK {
					// Preceding positions or surviving suffix entries cannot be
					// completely verified (including legacy intents missing
					// prefix/suffix expectations). Hold pending for explicit
					// operator inspection rather than shifting overlays at the
					// wrong positions.
					return false, false
				}
				appliedInStored = true
			}
		}

	case pendingRemapMove:
		targetGroups, err := client.StoredKeyGroups(ctx, management.ConfigKeyFamily(item.TargetFamily))
		if err != nil {
			return false, false
		}
		var targetPresent bool
		if item.TargetFamily == openAICompatibilityFamily {
			targetPresent = h.storedGroupsContainCompatEntry(targetGroups, item.ExpectedCompatName, item.ExpectedCompatEndpointFingerprint, item.ExpectedKeys)
		} else if spec, ok := lookupProviderConfigFamily(item.TargetFamily); ok {
			targetPresent = (item.AfterGroupFingerprint != "" && h.storedGroupsMatchFingerprint(targetGroups, item.AfterGroupFingerprint)) ||
				h.storedGroupsContainNativeKeys(spec.Family, targetGroups, item.ExpectedKeys, item.IsGroupedMove)
		}
		if targetPresent && item.BeforeSourceGroupFingerprint != "" && item.SourceFamily != "" {
			sourceGroups, srcErr := client.StoredKeyGroups(ctx, management.ConfigKeyFamily(item.SourceFamily))
			if srcErr != nil {
				return false, false
			}
			// Require BOTH the destination addition AND source removal to have
			// taken effect so a pre-existing destination entry can never be
			// mistaken for a committed move.
			if h.storedGroupsMatchFingerprint(sourceGroups, item.BeforeSourceGroupFingerprint) {
				targetPresent = false
			}
		}
		appliedInStored = targetPresent

	default:
		return false, false
	}

	if appliedInStored {
		return true, false
	}
	return false, h.canDiscardUncommittedIntent(item)
}

func (h *Handler) tryCommitPendingRemap(
	ctx context.Context,
	client *management.Client,
	item pendingConnectionRemap,
	extraDocs map[string]string,
) (pendingRemapOutcome, error) {
	readCtx, readCancel := context.WithTimeout(ctx, providerReconcileReadTimeout)
	defer readCancel()

	if !item.Committed {
		confirmed, discard := h.resolvePreparedIntentStatus(readCtx, client, item)
		if discard {
			return remapDiscarded, nil
		}
		if !confirmed {
			return remapKeepPending, nil
		}
	}

	switch item.Kind {
	case pendingRemapUpdate:
		spec, ok := lookupProviderConfigFamily(item.TargetFamily)
		if !ok {
			return remapKeepPending, nil
		}
		applied, _, matched := h.verifyUpdateConnectionReadback(readCtx, client, spec, item.ExpectedIndex, item.OldSize, item.ExpectedKeys, item.ExpectedVertex, item.ExpectedNextKey, item.WasTailGroup)
		if !matched {
			return remapKeepPending, nil
		}
		ids := make([]string, len(applied))
		for pos := range ids {
			ids[pos] = fmt.Sprintf("%s%d", spec.IDPrefix, item.ExpectedIndex+pos)
		}
		sources := composeSourceMoves(item.Positions, invertIndexMap(applied))
		overlayCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
		defer cancel()
		return remapApplied, h.rekeyProviderConnectionMetadataWithExtras(overlayCtx, spec.IDPrefix, item.ExpectedIndex, item.OldSize, ids, sources, item.Edit.toMetadataEdit(), extraDocs)

	case pendingRemapCompatUpdate:
		applied, _, matched := h.verifyCompatUpdateReadback(readCtx, client, item.ExpectedIndex, item.ExpectedCompatName, item.ExpectedCompatEndpointFingerprint, item.ExpectedKeys)
		if !matched {
			return remapKeepPending, nil
		}
		var effectiveMoves map[int]int
		if item.HasKeyEdits || item.Positions != nil {
			effectiveMoves = composeSourceMoves(item.Positions, invertIndexMap(applied))
		}
		layoutChanged := effectiveMoves != nil && (len(item.ExpectedKeys) != item.OldSize || !isIdentityKeyMoveMap(effectiveMoves, item.OldSize))
		overlayCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
		defer cancel()
		return remapApplied, h.applyOpenAICompatibilityMetadataWithExtras(overlayCtx, fmt.Sprintf("%s%d", openAICompatIDPrefix, item.ExpectedIndex), item.Edit.toMetadataEdit(), effectiveMoves, layoutChanged, extraDocs)

	case pendingRemapDelete:
		if item.TargetFamily == openAICompatibilityFamily {
			_, matched := h.verifyCompatDeleteReadback(readCtx, client, item.ExpectedIndex, item.ExpectedBeforeCompat, item.ExpectedAfterCompat, item.ExpectedNextCompat, item.WasTailGroup)
			if !matched {
				return remapKeepPending, nil
			}
			overlayCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
			defer cancel()
			return remapApplied, h.shiftProviderMetadataAfterDeleteWithExtras(overlayCtx, openAICompatIDPrefix, item.ExpectedIndex, extraDocs)
		}
		spec, ok := lookupProviderConfigFamily(item.TargetFamily)
		if !ok {
			return remapKeepPending, nil
		}
		_, matched := h.verifyDeleteConnectionReadback(readCtx, client, spec, item.ExpectedIndex, item.ExpectedBeforeKeys, item.ExpectedAfterKeys, item.ExpectedNextKey, item.WasTailGroup)
		if !matched {
			return remapKeepPending, nil
		}
		overlayCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
		defer cancel()
		return remapApplied, h.rekeyProviderConnectionMetadataWithExtras(overlayCtx, spec.IDPrefix, item.ExpectedIndex, item.OldSize, nil, nil, providerMetadataEdit{}, extraDocs)

	case pendingRemapCreate:
		spec, ok := lookupProviderConfigFamily(item.TargetFamily)
		if !ok {
			return remapKeepPending, nil
		}
		start, applied, _, matched := h.verifyNativeTailReadback(readCtx, client, spec, item.ExpectedKeys, item.ExpectedVertex, false)
		if !matched {
			return remapKeepPending, nil
		}
		ids := make([]string, len(applied))
		for pos := range ids {
			ids[pos] = fmt.Sprintf("%s%d", spec.IDPrefix, start+pos)
		}
		overlayCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
		defer cancel()
		return remapApplied, h.applyProviderMetadataForIDsWithExtras(overlayCtx, "", ids, item.Edit.toMetadataEdit(), extraDocs)

	case pendingRemapMove:
		if item.TargetFamily == openAICompatibilityFamily {
			start, applied, _, matched := h.verifyCompatTailReadback(readCtx, client, item.ExpectedCompatName, item.ExpectedCompatEndpointFingerprint, item.ExpectedKeys)
			if !matched {
				return remapKeepPending, nil
			}
			ids := []string{fmt.Sprintf("%s%d", openAICompatIDPrefix, start)}
			var keyMoves map[int]int
			if item.IsGroupedMove {
				keyMoves = composeSourceMoves(item.Positions, invertIndexMap(applied))
			}
			overlayCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
			defer cancel()
			return remapApplied, h.moveProviderMetadataWithExtras(overlayCtx, item.SourceID, item.SourceCount, ids, keyMoves, item.Edit.toMetadataEdit(), extraDocs)
		}
		spec, ok := lookupProviderConfigFamily(item.TargetFamily)
		if !ok {
			return remapKeepPending, nil
		}
		start, applied, _, matched := h.verifyNativeTailReadback(readCtx, client, spec, item.ExpectedKeys, item.ExpectedVertex, !item.IsGroupedMove)
		if !matched {
			return remapKeepPending, nil
		}
		ids := make([]string, len(applied))
		for pos := range ids {
			ids[pos] = fmt.Sprintf("%s%d", spec.IDPrefix, start+pos)
		}
		var keyMoves map[int]int
		if item.IsGroupedMove {
			keyMoves = composeSourceMoves(item.Positions, invertIndexMap(applied))
		}
		overlayCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), providerMetadataWriteTimeout)
		defer cancel()
		return remapApplied, h.moveProviderMetadataWithExtras(overlayCtx, item.SourceID, item.SourceCount, ids, keyMoves, item.Edit.toMetadataEdit(), extraDocs)
	default:
		return remapKeepPending, nil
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
		updateRawKeyAccountID(rawKey, "", item.AccountID, true)
		updateRawKeyProxyURL(rawKey, "", item.ProxyURL, true)
		if item.Weight != nil {
			rawKey["weight"] = *item.Weight
		}
		if err := applyRawConnectionPoolEdit(rawKey, item.ConnectionPool); err != nil {
			return management.StoredConfigKeyGroup{}, nil, err
		}
		applyRawKeyDisableImageGeneration(rawKey, item.DisableImageGeneration, policy.capabilities)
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
	// explicit base-url and the form sent back the family's default unchanged,
	// even if key 0 itself carries a distinct per-key base-url override.
	storedBaseURL, _ := rawGroup["base-url"].(string)
	nextBaseURL := strings.TrimSpace(req.BaseURL)
	if strings.TrimSpace(storedBaseURL) == "" && nextBaseURL != "" {
		familyDefault := management.CanonicalFamilyEndpoint(management.ConfigKeyFamily(family), "")
		if familyDefault != "" && management.CanonicalFamilyEndpoint(management.ConfigKeyFamily(family), nextBaseURL) == familyDefault {
			nextBaseURL = ""
		} else if len(liveGroup) > 0 && (len(storedGroup.RawKeys) == 0 || !rawKeyHasBaseURLOverride(storedGroup.RawKeys[0])) &&
			strings.TrimSpace(liveGroup[0].SubmittedBaseURL(nextBaseURL)) == "" {
			nextBaseURL = ""
		}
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
	groupAccountID, _ := rawGroup["account-id"].(string)
	allDisabled := len(liveGroup) > 0
	for _, key := range liveGroup {
		allDisabled = allDisabled && management.IsExcludedAll(key.ExcludedModels)
	}

	positions := make(map[int]int, len(liveGroup))
	rawKeys := make([]map[string]any, 0, max(len(req.Keys), len(liveGroup)))
	secretRotated := false
	secretlessAccountRelabeled := false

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
			if keyVal != "" {
				if seen[keyVal] {
					return management.StoredConfigKeyGroup{}, nil, nil, false, newProviderWriteErrorWithCode(http.StatusBadRequest, "duplicate API keys are not allowed", providerDuplicateKeyCode)
				}
				seen[keyVal] = true
			}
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
			if apiKey != "" {
				if seen[apiKey] {
					return management.StoredConfigKeyGroup{}, nil, nil, false, newProviderWriteErrorWithCode(http.StatusBadRequest, "duplicate API keys are not allowed", providerDuplicateKeyCode)
				}
				seen[apiKey] = true
				rawKey["api-key"] = apiKey
			} else if _, existed := rawKey["api-key"]; existed {
				// Preserve retained keyless URL-only credentials (blank or
				// omitted api-key) without dropping the member or breaking
				// source-position accounting.
				rawKey["api-key"] = ""
			}
			if !isNewKey && submittedKey == "" && item.AccountID != nil &&
				strings.TrimSpace(*item.AccountID) != strings.TrimSpace(liveGroup[source].AccountID) {
				secretlessAccountRelabeled = true
			}
			updateRawKeyAccountID(rawKey, groupAccountID, item.AccountID, isNewKey)
			updateRawKeyProxyURL(rawKey, groupProxy, item.ProxyURL, isNewKey)
			if item.Weight != nil {
				rawKey["weight"] = *item.Weight
			} else {
				delete(rawKey, "weight")
			}
			if err := applyRawConnectionPoolEdit(rawKey, item.ConnectionPool); err != nil {
				return management.StoredConfigKeyGroup{}, nil, nil, false, err
			}
			applyRawKeyDisableImageGeneration(rawKey, item.DisableImageGeneration, policy.capabilities)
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

	spec, _ := lookupProviderConfigFamily(family)
	effectiveEntries := make([]management.ConfigAPIKey, 0, len(nextGroup.RawKeys))
	for _, rk := range nextGroup.RawKeys {
		effective, err := effectiveConfigAPIKeyFromRaw(nextGroup.RawGroup, rk)
		if err != nil {
			return management.StoredConfigKeyGroup{}, nil, nil, false, err
		}
		if spec.RequiresBaseURL && strings.TrimSpace(effective.BaseURL) == "" {
			return management.StoredConfigKeyGroup{}, nil, nil, false, newProviderWriteError(http.StatusBadRequest, "base URL is required for this provider family")
		}
		effectiveEntries = append(effectiveEntries, effective)
	}
	requiresConfirmation := len(positions) < len(liveGroup) || secretRotated || secretlessAccountRelabeled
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
	if policy.behavior != nil && policy.behavior.StreamFunctionCallArguments != nil && policy.capabilities.hasStreamFunctionCallArguments {
		if *policy.behavior.StreamFunctionCallArguments {
			rawGroup["stream-function-call-arguments"] = true
		} else {
			delete(rawGroup, "stream-function-call-arguments")
		}
	}
	if policy.behavior != nil && policy.behavior.Websockets != nil && !*policy.behavior.Websockets {
		delete(rawGroup, "websockets")
	}
	if policy.behavior != nil && policy.behavior.HTTPToWebsockets != nil && !*policy.behavior.HTTPToWebsockets {
		delete(rawGroup, "http-to-websockets")
	}
	if policy.behavior != nil && policy.behavior.DisableImageGeneration != "" && policy.capabilities.hasDisableImageGeneration {
		if mode, ok := parseDisableImageGenerationOverride(policy.behavior.DisableImageGeneration); ok {
			if mode == nil {
				delete(rawGroup, "disable-image-generation")
			} else {
				rawGroup["disable-image-generation"] = mode.WireValue()
			}
		}
	}
	return nil
}

func applyRawKeyDisableImageGeneration(rawKey map[string]any, submitted string, caps providerPolicyCapabilities) {
	if submitted == "" || !caps.hasDisableImageGeneration {
		return
	}
	mode, ok := parseDisableImageGenerationOverride(submitted)
	if !ok {
		return
	}
	if mode == nil {
		delete(rawKey, "disable-image-generation")
		return
	}
	rawKey["disable-image-generation"] = mode.WireValue()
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
		"http-to-websockets",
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
	if behavior.HTTPToWebsockets != nil {
		if *behavior.HTTPToWebsockets {
			rawKey["http-to-websockets"] = true
		} else {
			delete(rawKey, "http-to-websockets")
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

// updateRawKeyAccountID applies a trimmed per-key account-id edit on native
// config API-key groups. Leaving submitted nil preserves any stored value.
func updateRawKeyAccountID(rawKey map[string]any, groupAccountID string, submitted *string, isNewKey bool) {
	if submitted == nil {
		return
	}
	trimmed := strings.TrimSpace(*submitted)
	ga := strings.TrimSpace(groupAccountID)
	if isNewKey {
		if trimmed == "" {
			if ga == "" {
				delete(rawKey, "account-id")
			} else {
				rawKey["account-id"] = ""
			}
			return
		}
		if ga != "" && trimmed == ga {
			delete(rawKey, "account-id")
		} else {
			rawKey["account-id"] = trimmed
		}
		return
	}
	rawVal, hasOwn := rawKey["account-id"]
	effective := ga
	if hasOwn && rawVal != nil {
		own, _ := rawVal.(string)
		effective = strings.TrimSpace(own)
	}
	if trimmed == effective {
		return
	}
	switch {
	case trimmed == "":
		if ga == "" {
			delete(rawKey, "account-id")
		} else {
			rawKey["account-id"] = ""
		}
	case ga != "" && trimmed == ga:
		delete(rawKey, "account-id")
	default:
		rawKey["account-id"] = trimmed
	}
}

func effectiveConfigAPIKeyFromRaw(rawGroup, rawKey map[string]any) (management.ConfigAPIKey, error) {
	return management.EffectiveConfigAPIKeyFromRaw(rawGroup, rawKey)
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

// verifyGroupedBalanceKeyAmbiguityPreserved checks before writing to CPA that
// an unrelated grouped edit or family move (one that does not explicitly set or
// clear balance_key) will not silently collapse conflicting legacy account
// balance keys into an unambiguous single key (e.g. by swapping a conflicting
// legacy member into the anchor slot or dropping one of two conflicting slots).
func (h *Handler) verifyGroupedBalanceKeyAmbiguityPreserved(
	ctx context.Context,
	srcPrefix string,
	srcStart, srcCount, destCount int,
	keyMoves map[int]int,
	edit providerMetadataEdit,
) error {
	if edit.modifies(repository.PreferenceProviderBalanceKeys) || srcCount <= 1 || h.repo == nil {
		return nil
	}
	rawValues, err := h.loadStringPreference(ctx, repository.PreferenceProviderBalanceKeys)
	if err != nil {
		return newProviderWriteError(http.StatusInternalServerError, "failed to read provider balance keys")
	}
	srcAnchor := fmt.Sprintf("%s%d", srcPrefix, srcStart)
	if rawValues[srcAnchor] != "" {
		return nil
	}
	opened := make(map[string]string, srcCount)
	memberIDs := make([]string, srcCount)
	for offset := 0; offset < srcCount; offset++ {
		memberID := fmt.Sprintf("%s%d", srcPrefix, srcStart+offset)
		memberIDs[offset] = memberID
		if sealed := rawValues[memberID]; sealed != "" {
			if plain, ok := h.openProviderBalanceKey(sealed); ok {
				opened[memberID] = plain
			}
		}
	}
	_, ambiguous := resolveGroupedBalanceKey(memberIDs, opened)
	if !ambiguous {
		return nil
	}
	survivingDistinct := make(map[string]struct{}, srcCount)
	if keyMoves != nil {
		for offset := 1; offset < srcCount; offset++ {
			plain := opened[memberIDs[offset]]
			if plain == "" {
				continue
			}
			if destOffset, kept := keyMoves[offset]; kept && destOffset > 0 && destOffset < destCount {
				survivingDistinct[plain] = struct{}{}
			}
		}
	}
	if len(survivingDistinct) < 2 {
		return newProviderWriteErrorWithCode(
			http.StatusConflict,
			"multiple legacy account balance keys exist on this connection; set or clear the balance key explicitly before changing its credentials",
			providerBalanceKeyAmbiguousCode,
		)
	}
	return nil
}

// preserveGroupedSealedBalanceKeys preserves an existing OpenRouter account key
// across an unrelated grouped save or move when no explicit balance_key edit
// was supplied. An authoritative anchor key stays on the destination anchor; a
// single unambiguous legacy continuation key is promoted onto the destination
// anchor; distinct conflicting legacy keys are NOT silently resolved and instead
// stay on their surviving non-anchor member positions.
func (h *Handler) preserveGroupedSealedBalanceKeys(
	rawValues map[string]string,
	srcPrefix string,
	srcStart, srcCount int,
	destIDs []string,
	keyMoves map[int]int,
	shifted map[string]string,
) {
	if len(destIDs) == 0 || srcCount < 1 {
		return
	}
	srcAnchor := fmt.Sprintf("%s%d", srcPrefix, srcStart)
	destAnchor := destIDs[0]
	if anchorVal := rawValues[srcAnchor]; anchorVal != "" {
		shifted[destAnchor] = anchorVal
		return
	}
	if srcCount <= 1 {
		return
	}
	opened := make(map[string]string, srcCount)
	memberIDs := make([]string, srcCount)
	sealedByID := make(map[string]string, srcCount)
	for offset := 0; offset < srcCount; offset++ {
		memberID := fmt.Sprintf("%s%d", srcPrefix, srcStart+offset)
		memberIDs[offset] = memberID
		if sealed := rawValues[memberID]; sealed != "" {
			sealedByID[memberID] = sealed
			if plain, ok := h.openProviderBalanceKey(sealed); ok {
				opened[memberID] = plain
			}
		}
	}
	resolvedPlain, ambiguous := resolveGroupedBalanceKey(memberIDs, opened)
	if !ambiguous && resolvedPlain != "" {
		for _, memberID := range memberIDs[1:] {
			if opened[memberID] == resolvedPlain && sealedByID[memberID] != "" {
				shifted[destAnchor] = sealedByID[memberID]
				return
			}
		}
		return
	}
	if ambiguous && keyMoves != nil {
		// Preserve conflicting legacy keys on their surviving non-anchor slots
		// so an unrelated save never silently picks one or erases them.
		for offset := 1; offset < srcCount; offset++ {
			sealed := sealedByID[memberIDs[offset]]
			if sealed == "" {
				continue
			}
			destOffset, kept := keyMoves[offset]
			if kept && destOffset > 0 && destOffset < len(destIDs) {
				shifted[destIDs[destOffset]] = sealed
			}
		}
	}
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

	documents := make(map[string]string, len(positionalProviderOverlays)+len(extraDocs)+1)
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
					} else {
						h.preserveGroupedSealedBalanceKeys(values, prefix, start, oldSize, ids, sources, shifted)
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
	if len(ids) != oldSize || !isIdentityKeyMoveMap(sources, oldSize) {
		documents[repository.PreferenceProviderLayoutRevision] = h.nextProviderLayoutRevision(ctx)
	}
	for key, raw := range extraDocs {
		documents[key] = raw
	}
	return h.repo.PutProviderPreferencesAfterRemap(ctx, documents, prefix, remap)
}

func isIdentityKeyMoveMap(sources map[int]int, oldSize int) bool {
	if len(sources) != oldSize {
		return false
	}
	for i := 0; i < oldSize; i++ {
		if next, ok := sources[i]; !ok || next != i {
			return false
		}
	}
	return true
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
