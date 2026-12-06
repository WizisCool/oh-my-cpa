package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/oh-my-cpa/oh-my-cpa/internal/providerid"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

func (h *Handler) loadProviderNames(ctx context.Context) map[string]string {
	names, err := h.loadProviderNamesStrict(ctx)
	if err != nil {
		return nil
	}
	return names
}

func (h *Handler) loadProviderNamesStrict(ctx context.Context) (map[string]string, error) {
	return h.loadStringPreference(ctx, repository.PreferenceProviderNames)
}

// providerMetadataEdit is the console-owned metadata a provider save writes beside CPA's row,
// keyed by the row's positional id. A nil or unprovided field leaves the stored value alone.
type providerMetadataEdit struct {
	name              string
	website           string
	isWebsiteProvided bool
	testModel         *string
	// sealedBalanceKey is the encrypted balance key; a present empty string clears it.
	sealedBalanceKey *string
}

func (edit providerMetadataEdit) isEmpty() bool {
	return edit.name == "" && !edit.isWebsiteProvided && edit.testModel == nil && edit.sealedBalanceKey == nil
}

// modifies reports whether the edit explicitly supplies a value for preference.
func (edit providerMetadataEdit) modifies(preference string) bool {
	switch preference {
	case repository.PreferenceProviderNames:
		return edit.name != ""
	case repository.PreferenceProviderWebsites:
		return edit.isWebsiteProvided
	case repository.PreferenceProviderTestModels:
		return edit.testModel != nil
	case repository.PreferenceProviderBalanceKeys:
		return edit.sealedBalanceKey != nil
	default:
		return false
	}
}

// value returns what the edit writes into one overlay, starting from the stored value.
func (edit providerMetadataEdit) value(preference, stored string) string {
	switch {
	case preference == repository.PreferenceProviderNames && edit.name != "":
		return edit.name
	case preference == repository.PreferenceProviderWebsites && edit.isWebsiteProvided:
		return edit.website
	case preference == repository.PreferenceProviderTestModels && edit.testModel != nil:
		return strings.TrimSpace(*edit.testModel)
	case preference == repository.PreferenceProviderBalanceKeys && edit.sealedBalanceKey != nil:
		return *edit.sealedBalanceKey
	}
	return stored
}

// resolveProviderMetadataEdit validates and seals the console-owned fields of a save before any
// CPA write, so a refused value cannot leave the console and CPA disagreeing.
func (h *Handler) resolveProviderMetadataEdit(name string, req SaveProviderRequest) (providerMetadataEdit, error) {
	website, isWebsiteProvided, isWebsiteValid := resolveProviderWebsite(req.Website)
	if !isWebsiteValid {
		return providerMetadataEdit{}, newProviderWriteError(http.StatusBadRequest, "website must be an absolute http or https URL")
	}
	edit := providerMetadataEdit{name: name, website: website, isWebsiteProvided: isWebsiteProvided, testModel: req.TestModel}
	spec, isOfficial := providerid.RecognizeEndpoint(req.BaseURL)
	if !isOfficial || !spec.RequiresBalanceKey {
		// An endpoint that reads no balance key keeps none: a key left from an earlier endpoint
		// is cleared by whichever client saved the move, the editor or an Agent alike.
		if req.BalanceKey != nil && strings.TrimSpace(*req.BalanceKey) != "" {
			return providerMetadataEdit{}, newProviderWriteError(http.StatusBadRequest, "balance_key does not apply to this provider")
		}
		cleared := ""
		edit.sealedBalanceKey = &cleared
		return edit, nil
	}
	if req.BalanceKey != nil {
		key, err := normalizeProviderBalanceKey(*req.BalanceKey)
		if err != nil {
			return providerMetadataEdit{}, newProviderWriteError(http.StatusBadRequest, err.Error())
		}
		sealed := ""
		if key != "" {
			if sealed, err = h.sealProviderBalanceKey(key); err != nil {
				return providerMetadataEdit{}, newProviderWriteError(http.StatusServiceUnavailable, err.Error())
			}
		}
		edit.sealedBalanceKey = &sealed
	}
	return edit, nil
}

// applyProviderMetadata persists the console-owned overlays atomically after CPA accepted the
// write.
func (h *Handler) applyProviderMetadata(ctx context.Context, id string, edit providerMetadataEdit) error {
	if id == "" || edit.isEmpty() {
		return nil
	}
	return h.applyProviderMetadataForIDs(ctx, "", []string{id}, edit)
}

// Appended credential rows inherit the edited row's identity without re-keying
// any neighbour. All overlays describe the same accepted CPA write and commit in
// one local transaction, including inherited icons when a save expands a row.
func (h *Handler) applyProviderMetadataForIDs(ctx context.Context, sourceID string, ids []string, edit providerMetadataEdit) error {
	return h.applyProviderMetadataForIDsWithExtras(ctx, sourceID, ids, edit, nil)
}

func (h *Handler) applyProviderMetadataForIDsWithExtras(ctx context.Context, sourceID string, ids []string, edit providerMetadataEdit, extraDocs map[string]string) error {
	updates := make(map[string]map[string]string, len(positionalProviderOverlays))
	for _, preference := range positionalProviderOverlays {
		if preference == repository.PreferenceProviderNames {
			if edit.name == "" && sourceID == "" {
				continue
			}
			if edit.name != "" && h.beforeProviderNamesSave != nil {
				h.beforeProviderNamesSave()
			}
		}
		if preference == repository.PreferenceProviderWebsites && !edit.isWebsiteProvided && sourceID == "" {
			continue
		}
		if preference == repository.PreferenceProviderTestModels && edit.testModel == nil && sourceID == "" {
			continue
		}
		if preference == repository.PreferenceProviderBalanceKeys && edit.sealedBalanceKey == nil && sourceID == "" {
			continue
		}
		// The console-written overlays follow the edited row only when a save expands it into
		// several rows; a plain edit keeps the row's own id, so they already describe it.
		if isConsoleOverlay(preference) && (sourceID == "" || len(ids) < 2) {
			continue
		}
		values, err := h.loadStringPreference(ctx, preference)
		if err != nil {
			return fmt.Errorf("read provider metadata: %w", err)
		}
		keyPrefix := overlayKeyPrefix[preference]
		value := edit.value(preference, values[keyPrefix+sourceID])
		targetIDs := ids
		if preference == repository.PreferenceProviderBalanceKeys && sourceID == "" && len(ids) > 1 {
			// A new multi-key connection owns one account balance key on its anchor ID.
			targetIDs = ids[:1]
		}
		for _, id := range targetIDs {
			key := keyPrefix + id
			previous, hasValue := values[key]
			if value == "" {
				if hasValue {
					delete(values, key)
					updates[preference] = values
				}
			} else if previous != value {
				values[key] = value
				updates[preference] = values
			}
		}
	}
	if len(updates) == 0 && len(extraDocs) == 0 {
		return nil
	}
	if h.repo == nil {
		return errors.New("repository is not initialized")
	}
	encoded := make(map[string]string, len(updates)+len(extraDocs))
	for key, value := range updates {
		document, err := json.Marshal(value)
		if err != nil {
			return fmt.Errorf("encode preference %q: %w", key, err)
		}
		encoded[key] = string(document)
	}
	for key, raw := range extraDocs {
		encoded[key] = raw
	}
	if err := h.repo.PutPreferences(ctx, encoded); err != nil {
		return fmt.Errorf("persist provider metadata: %w", err)
	}
	return nil
}

// positionalProviderOverlays are the operator documents keyed by a provider's positional id.
var positionalProviderOverlays = []string{
	repository.PreferenceProviderNames,
	repository.PreferenceProviderWebsites,
	repository.PreferenceProviderTestModels,
	repository.PreferenceProviderBalanceKeys,
	repository.PreferenceProviderBalancePins,
	repository.PreferenceProviderIcons,
	repository.PreferenceProviderOrder,
	repository.PreferenceRoutingCardOrder,
	repository.PreferenceDashboardProviderOrder,
}

// overlayKeyPrefix names the overlays that key a provider by more than its positional id: the
// routing board and the dashboard order providers beside other rows in one document, so a
// provider's entry carries its row kind in front of the id.
var overlayKeyPrefix = map[string]string{
	repository.PreferenceRoutingCardOrder:       "provider:",
	repository.PreferenceDashboardProviderOrder: "configured:",
}

func isPositionalProviderOverlay(preference string) bool {
	for _, overlay := range positionalProviderOverlays {
		if overlay == preference {
			return true
		}
	}
	return false
}

// isConsoleOverlay reports whether the console writes the overlay through the preferences API
// rather than a provider save writing it with the row.
func isConsoleOverlay(preference string) bool {
	switch preference {
	case repository.PreferenceProviderIcons, repository.PreferenceProviderOrder, repository.PreferenceProviderBalancePins,
		repository.PreferenceRoutingCardOrder, repository.PreferenceDashboardProviderOrder:
		return true
	}
	return false
}

// shiftProviderMetadataAfterDelete re-keys the operator metadata of every entry
// that moved down one position when an entry was deleted. The overlay documents
// are replaced in one transaction, so a delete cannot leave names, websites,
// icons and the display order describing different positions.
func (h *Handler) shiftProviderMetadataAfterDelete(ctx context.Context, idPrefix string, deletedIndex int) error {
	return h.shiftProviderMetadataAfterDeleteWithExtras(ctx, idPrefix, deletedIndex, nil)
}

func (h *Handler) shiftProviderMetadataAfterDeleteWithExtras(ctx context.Context, idPrefix string, deletedIndex int, extraDocs map[string]string) error {
	if idPrefix == "" {
		return nil
	}
	// The icon and order overlays are written by the console through the preferences API instead
	// of by a provider save, but they are keyed by the same positional id, so a delete has to move
	// them here too. Leaving the icons alone is what made a deleted provider's brand mark reappear
	// on whichever credential inherited its index.
	updates := make(map[string]map[string]string, len(positionalProviderOverlays))
	for _, preference := range positionalProviderOverlays {
		values, err := h.loadStringPreference(ctx, preference)
		if err != nil {
			return err
		}
		if len(values) > 0 {
			updates[preference] = shiftPositionalProviderIDs(values, overlayKeyPrefix[preference]+idPrefix, deletedIndex)
		}
	}
	encoded := make(map[string]string, len(updates)+len(extraDocs)+1)
	for key, value := range updates {
		document, err := json.Marshal(value)
		if err != nil {
			return err
		}
		encoded[key] = string(document)
	}
	encoded[repository.PreferenceProviderLayoutRevision] = h.nextProviderLayoutRevision(ctx)
	for key, raw := range extraDocs {
		encoded[key] = raw
	}
	return h.repo.PutProviderPreferencesAfterDelete(ctx, encoded, idPrefix, deletedIndex)
}

// applyOpenAICompatibilityMetadata persists metadata edits and atomically
// remaps the provider's balance pin index when keys were reordered or removed.
func (h *Handler) applyOpenAICompatibilityMetadata(ctx context.Context, id string, edit providerMetadataEdit, keyMoves map[int]int, layoutChanged bool) error {
	return h.applyOpenAICompatibilityMetadataWithExtras(ctx, id, edit, keyMoves, layoutChanged, nil)
}

func (h *Handler) applyOpenAICompatibilityMetadataWithExtras(ctx context.Context, id string, edit providerMetadataEdit, keyMoves map[int]int, layoutChanged bool, extraDocs map[string]string) error {
	if id == "" {
		return nil
	}
	if keyMoves == nil {
		return h.applyProviderMetadataForIDsWithExtras(ctx, "", []string{id}, edit, extraDocs)
	}
	updates := make(map[string]map[string]string, len(positionalProviderOverlays))
	for _, preference := range positionalProviderOverlays {
		if preference == repository.PreferenceProviderBalancePins {
			values, err := h.loadStringPreference(ctx, preference)
			if err != nil {
				return fmt.Errorf("read provider metadata: %w", err)
			}
			oldPin, hadPin := values[id]
			if !hadPin {
				continue
			}
			if nextPin, keep := remapBalancePinValue(oldPin, keyMoves); keep {
				if nextPin != oldPin {
					values[id] = nextPin
					updates[preference] = values
				}
			} else {
				delete(values, id)
				updates[preference] = values
			}
			continue
		}
		if !edit.modifies(preference) {
			continue
		}
		if preference == repository.PreferenceProviderNames && edit.name != "" && h.beforeProviderNamesSave != nil {
			h.beforeProviderNamesSave()
		}
		values, err := h.loadStringPreference(ctx, preference)
		if err != nil {
			return fmt.Errorf("read provider metadata: %w", err)
		}
		keyPrefix := overlayKeyPrefix[preference]
		key := keyPrefix + id
		value := edit.value(preference, values[key])
		previous, hasValue := values[key]
		if value == "" {
			if hasValue {
				delete(values, key)
				updates[preference] = values
			}
		} else if previous != value {
			values[key] = value
			updates[preference] = values
		}
	}
	bumpRevision := layoutChanged || updates[repository.PreferenceProviderBalancePins] != nil
	if len(updates) == 0 && len(extraDocs) == 0 && !bumpRevision {
		return nil
	}
	if h.repo == nil {
		return errors.New("repository is not initialized")
	}
	encoded := make(map[string]string, len(updates)+len(extraDocs)+1)
	for key, value := range updates {
		document, err := json.Marshal(value)
		if err != nil {
			return fmt.Errorf("encode preference %q: %w", key, err)
		}
		encoded[key] = string(document)
	}
	if bumpRevision {
		encoded[repository.PreferenceProviderLayoutRevision] = h.nextProviderLayoutRevision(ctx)
	}
	for key, raw := range extraDocs {
		encoded[key] = raw
	}
	if err := h.repo.PutPreferences(ctx, encoded); err != nil {
		return fmt.Errorf("persist provider metadata: %w", err)
	}
	return nil
}

// moveProviderMetadataWithExtras shifts the source family's positional overlays
// and moves metadata (plus any extra preference documents such as the cleared
// pending-remap list) to the destination in one local SQLite transaction.
//
// When keyMoves is nil (ungrouped legacy move), every destination ID receives
// the source row's metadata, preserving existing API behavior.
// When keyMoves is non-nil (grouped connection move):
//   - connection-anchor overlays (icons, orders, balance pins) always land on
//     newIDs[0] regardless of credential reordering or removal, and balance pin
//     indexes are remapped through keyMoves (clearing the pin if its credential
//     was removed or keyMoves is empty);
//   - names live on newIDs[0] (and every destination member when explicitly
//     named so flat views also resolve the label);
//   - credential-owned overlays (websites, test models, balance keys) preserve
//     each retained source credential's value onto newIDs[keyMoves[k]] after
//     clearing destination slots, then apply any explicit edit on newIDs[0].
func (h *Handler) moveProviderMetadataWithExtras(ctx context.Context, oldID string, sourceCount int, newIDs []string, keyMoves map[int]int, edit providerMetadataEdit, extraDocs map[string]string) error {
	family, index, err := parseProviderID(oldID)
	if err != nil {
		return err
	}
	if sourceCount < 1 {
		sourceCount = 1
	}
	prefix := idPrefixForFamily(family)
	shiftSource := func(pos int) (int, bool) {
		switch {
		case pos < index:
			return pos, true
		case pos >= index+sourceCount:
			return pos - sourceCount, true
		default:
			return 0, false
		}
	}
	encoded := make(map[string]string, len(positionalProviderOverlays)+len(extraDocs))
	for _, preference := range positionalProviderOverlays {
		if preference == repository.PreferenceProviderNames && edit.name != "" && h.beforeProviderNamesSave != nil {
			h.beforeProviderNamesSave()
		}
		values, err := h.loadStringPreference(ctx, preference)
		if err != nil {
			return err
		}
		keyPrefix := overlayKeyPrefix[preference]
		oldAnchorVal := values[keyPrefix+oldID]

		if keyMoves == nil {
			value := edit.value(preference, oldAnchorVal)
			values = remapProviderPositions(values, keyPrefix+prefix, shiftSource)
			for _, id := range newIDs {
				delete(values, keyPrefix+id)
				if value != "" {
					values[keyPrefix+id] = value
				}
			}
		} else {
			rawBeforeShift := values
			// Capture per-credential values BEFORE source positions are dropped.
			// Single-slot sources (such as openai-compatibility, where all keys live
			// under one positional ID) have only oldAnchorVal; never index past
			// sourceCount into a neighbouring provider's slot.
			retainedVals := make(map[int]string, len(keyMoves))
			if sourceCount > 1 && !isConnectionAnchorOverlay(preference) {
				for srcOffset := range keyMoves {
					if srcOffset < 0 || srcOffset >= sourceCount {
						continue
					}
					srcID := fmt.Sprintf("%s%d", prefix, index+srcOffset)
					if v := rawBeforeShift[keyPrefix+srcID]; v != "" {
						retainedVals[srcOffset] = v
					}
				}
			}
			values = remapProviderPositions(rawBeforeShift, keyPrefix+prefix, shiftSource)
			for _, id := range newIDs {
				delete(values, keyPrefix+id)
			}
			if len(newIDs) > 0 {
				destAnchor := newIDs[0]
				switch {
				case preference == repository.PreferenceProviderBalancePins:
					if nextPin, keep := remapBalancePinValue(oldAnchorVal, keyMoves); keep {
						values[keyPrefix+destAnchor] = nextPin
					}
				case preference == repository.PreferenceProviderBalanceKeys:
					if edit.modifies(preference) {
						if value := edit.value(preference, oldAnchorVal); value != "" {
							values[keyPrefix+destAnchor] = value
						}
					} else {
						h.preserveGroupedSealedBalanceKeys(rawBeforeShift, prefix, index, sourceCount, newIDs, keyMoves, values)
					}
				case isConnectionAnchorOverlay(preference):
					if oldAnchorVal != "" {
						values[keyPrefix+destAnchor] = oldAnchorVal
					}
				case preference == repository.PreferenceProviderNames:
					if edit.name != "" {
						for _, destID := range newIDs {
							values[keyPrefix+destID] = edit.name
						}
					} else {
						for srcOffset, destOffset := range keyMoves {
							if destOffset >= 0 && destOffset < len(newIDs) {
								if v := retainedVals[srcOffset]; v != "" {
									values[keyPrefix+newIDs[destOffset]] = v
								}
							}
						}
						if values[keyPrefix+destAnchor] == "" && oldAnchorVal != "" {
							values[keyPrefix+destAnchor] = oldAnchorVal
						}
					}
				default:
					for srcOffset, destOffset := range keyMoves {
						if destOffset >= 0 && destOffset < len(newIDs) {
							if v := retainedVals[srcOffset]; v != "" {
								values[keyPrefix+newIDs[destOffset]] = v
							}
						}
					}
					if edit.modifies(preference) {
						value := edit.value(preference, oldAnchorVal)
						if value == "" {
							delete(values, keyPrefix+destAnchor)
						} else {
							values[keyPrefix+destAnchor] = value
						}
					} else if values[keyPrefix+destAnchor] == "" && oldAnchorVal != "" {
						values[keyPrefix+destAnchor] = oldAnchorVal
					}
				}
			}
		}
		document, err := json.Marshal(values)
		if err != nil {
			return err
		}
		encoded[preference] = string(document)
	}
	encoded[repository.PreferenceProviderLayoutRevision] = h.nextProviderLayoutRevision(ctx)
	for key, raw := range extraDocs {
		encoded[key] = raw
	}
	return h.repo.PutProviderPreferencesAfterRemap(ctx, encoded, prefix, shiftSource)
}

// idPrefixForFamily is the positional id prefix a family's rows carry.
func idPrefixForFamily(family string) string {
	if spec, ok := lookupProviderConfigFamily(family); ok {
		return spec.IDPrefix
	}
	if family == openAICompatibilityFamily {
		return openAICompatIDPrefix
	}
	return ""
}

// shiftPositionalProviderIDs re-keys one family's metadata after an entry was
// deleted, mapping a stored positional id onto the entry's new position.
//
// Provider rows are addressed by position, and an operator's name and website are
// stored under that same id. Deleting an entry moves every later entry down one,
// so without re-keying the name given to one credential would relabel whichever
// credential took its place — and the deleted entry's own name would survive on
// an unrelated row. Ids of other families are left untouched; the overlay is
// shared across families and only this one's positions moved.
func shiftPositionalProviderIDs(entries map[string]string, idPrefix string, deletedIndex int) map[string]string {
	if len(entries) == 0 {
		return entries
	}
	shifted := make(map[string]string, len(entries))
	for id, value := range entries {
		if !strings.HasPrefix(id, idPrefix) {
			shifted[id] = value
			continue
		}
		index, err := strconv.Atoi(strings.TrimPrefix(id, idPrefix))
		if err != nil {
			// An id this family cannot be addressed by is not ours to rewrite.
			shifted[id] = value
			continue
		}
		switch {
		case index == deletedIndex:
			// The entry this metadata described no longer exists.
		case index > deletedIndex:
			shifted[fmt.Sprintf("%s%d", idPrefix, index-1)] = value
		default:
			shifted[id] = value
		}
	}
	return shifted
}

// loadProviderWebsites reads the per-provider homepage map. It is keyed by the
// same positional provider id as provider_names, so the two move together when a
// provider is deleted and neither can be joined to the wrong entry.
func (h *Handler) loadProviderWebsites(ctx context.Context) map[string]string {
	websites, err := h.loadProviderWebsitesStrict(ctx)
	if err != nil {
		return nil
	}
	return websites
}

func (h *Handler) loadProviderWebsitesStrict(ctx context.Context) (map[string]string, error) {
	return h.loadStringPreference(ctx, repository.PreferenceProviderWebsites)
}

// loadProviderIcons reads the per-provider brand-icon overlay.
//
// The console owns this key: an icon is chosen in the picker and written
// through the preferences API rather than through a provider save, so there is
// no per-provider setter here. It is read and rewritten only to keep the map
// aligned with the positions it is keyed by - see
// shiftProviderMetadataAfterDelete.
func (h *Handler) loadProviderIcons(ctx context.Context) map[string]string {
	icons, err := h.loadProviderIconsStrict(ctx)
	if err != nil {
		return nil
	}
	return icons
}

func (h *Handler) loadProviderIconsStrict(ctx context.Context) (map[string]string, error) {
	return h.loadStringPreference(ctx, repository.PreferenceProviderIcons)
}

func (h *Handler) loadModelIcons(ctx context.Context) map[string]string {
	icons, err := h.loadStringPreference(ctx, repository.PreferenceModelIcons)
	if err != nil {
		return nil
	}
	return icons
}

func (h *Handler) loadStringPreference(ctx context.Context, key string) (map[string]string, error) {
	if h.repo == nil {
		return nil, errors.New("repository is not initialized")
	}
	raw, found, err := h.repo.GetPreference(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("read preference %q: %w", key, err)
	}
	if !found || strings.TrimSpace(raw) == "" {
		return map[string]string{}, nil
	}
	values := make(map[string]string)
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return nil, fmt.Errorf("decode preference %q: %w", key, err)
	}
	if values == nil {
		values = make(map[string]string)
	}
	return values, nil
}

func (h *Handler) saveStringPreferences(ctx context.Context, values map[string]map[string]string) error {
	if h.repo == nil {
		return errors.New("repository is not initialized")
	}
	encoded := make(map[string]string, len(values))
	for key, value := range values {
		document, err := json.Marshal(value)
		if err != nil {
			return fmt.Errorf("encode preference %q: %w", key, err)
		}
		encoded[key] = string(document)
	}
	return h.repo.PutPreferences(ctx, encoded)
}
