package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/configyaml"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/pluginregistry"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/statecoord"
)

/**
 * The OMC-Community plugin registry as a managed store source.
 *
 * CPA lists the built-in official registry and every `plugins.store-sources` entry.
 * The OMC-Community registry is not in the file because an operator put it there: it is
 * enabled by default in this console, so the store reconciles the file with the
 * operator's preference before it is read, and a configuration save that drops the
 * address is repaired in the same transaction. The preference
 * (`omc_plugin_source_enabled`) is the only switch; the URL is compiled in.
 *
 * A source CPA cannot see would be a source whose entries cannot be installed, so
 * the rule is kept in one direction only: the address is present exactly when the
 * preference says it is.
 */

// isOMCPluginStoreURL reports whether a registry URL or a store entry's source URL is
// the OMC-Community plugin registry.
func isOMCPluginStoreURL(raw string) bool {
	return strings.TrimSpace(raw) == pluginregistry.OMCSourceURL
}

// omcPluginSourceEnabled reads the operator's choice. Unset means on: a fresh
// installation has the registry without anyone configuring it.
func (h *Handler) omcPluginSourceEnabled(ctx context.Context) (bool, error) {
	if h.repo == nil {
		return true, nil
	}
	raw, found, err := h.repo.GetPreference(ctx, repository.PreferenceOMCPluginSource)
	if err != nil {
		return false, err
	}
	if !found {
		return true, nil
	}
	var enabled *bool
	if json.Unmarshal([]byte(raw), &enabled) != nil || enabled == nil {
		// A document this build cannot parse - or a JSON null, which decodes into
		// the zero value rather than failing - was not written by this build; the
		// source's documented default is the state a fresh installation is in.
		return true, nil
	}
	return *enabled, nil
}

// errPluginSourcePreferenceUnavailable marks a switch that could not be read. It
// wraps the repository's error so errors.Is can still reach the cause; the response
// is chosen by this condition, never by its text, because a database failure can name
// tables and values that must not reach a caller.
var errPluginSourcePreferenceUnavailable = errors.New("the plugin source preference could not be read")

// errPluginSourceAuditUnavailable marks a repair refused because its audit record
// could not be written. A sentinel rather than a message, so the response stays a
// fixed sentence however the audit implementation words its failure.
var errPluginSourceAuditUnavailable = errors.New("the plugin source repair could not be audited")

// pluginSourceEnabled reads the switch through the condition the response writer
// recognises. The requirement that makes the caller fail closed - no repair without a
// readable switch - is also what keeps the repository's error out of the response.
func (h *Handler) pluginSourceEnabled(ctx context.Context) (bool, error) {
	enabled, err := h.omcPluginSourceEnabled(ctx)
	if err != nil {
		return false, fmt.Errorf("%w: %w", errPluginSourcePreferenceUnavailable, err)
	}
	return enabled, nil
}

// reconcileOMCPluginSource makes CPA's store-source list agree with the preference
// and reports whether the source is on. It takes the same gate and mutex a
// configuration save does, so it can never interleave with one.
func (h *Handler) reconcileOMCPluginSource(ctx context.Context, request *http.Request, client *management.Client) (bool, error) {
	enabled, _, err := h.reconcileOMCPluginSourceWithYAML(ctx, request, client)
	return enabled, err
}

// reconcileOMCPluginSourceWithYAML behaves like reconcileOMCPluginSource and
// additionally returns the current config YAML when no repair write was needed,
// letting read callers (such as getPluginSettings) avoid a second ConfigYAML call.
func (h *Handler) reconcileOMCPluginSourceWithYAML(ctx context.Context, request *http.Request, client *management.Client) (bool, string, error) {
	if h.cfg.IsDemoMode {
		// The demonstration serves a fixture and refuses configuration writes; its
		// dataset already lists the registry.
		enabled, err := h.pluginSourceEnabled(ctx)
		return enabled, "", err
	}
	// Fast path: when StateCoordinator holds a clean baseline whose plugins
	// section already matches the operator's preference (and contains no retired
	// legacy URL), skip acquiring the write gate and avoid a ConfigYAML round trip.
	if h.stateCoord != nil && !h.stateCoord.IsDirty() {
		enabled, prefErr := h.pluginSourceEnabled(ctx)
		if prefErr != nil {
			return false, "", prefErr
		}
		if env, ready, peekErr := statecoord.PeekTyped(h.stateCoord, func(state projectedConfigState, _ uint64) (string, error) {
			if state.IsBaselineUnknown || state.ViewYAML == "" {
				return "", errStateSliceUnavailable
			}
			return state.ViewYAML, nil
		}); peekErr == nil && ready {
			if settings, parseErr := configyaml.ReadPluginSettings(env.Data); parseErr == nil {
				sources := configyaml.StoreSourcesWith(settings.StoreSources, pluginregistry.LegacyOMCSourceURL, false)
				sources = configyaml.StoreSourcesWith(sources, pluginregistry.OMCSourceURL, enabled)
				if slices.Equal(settings.StoreSources, sources) {
					return enabled, env.Data, nil
				}
			}
		}
	}
	if err := h.providerWrites.acquire(ctx); err != nil {
		return false, "", err
	}
	defer h.providerWrites.release()
	h.configMu.Lock()
	defer h.configMu.Unlock()
	if err := h.flushCoordinatorWithinGate(ctx); err != nil {
		return false, "", err
	}
	enabled, rawYAML, _, err := h.reconcileOMCPluginSourceLockedWithYAML(ctx, request, client)
	return enabled, rawYAML, err
}

// reconcileOMCPluginSourceLockedWithYAML assumes the caller already holds the
// provider write gate and the configuration mutex, and returns the read
// ConfigYAML and its response metadata when no repair write was required (empty
// string after a repair write, signalling the caller to read back the
// post-repair YAML if needed).
func (h *Handler) reconcileOMCPluginSourceLockedWithYAML(ctx context.Context, request *http.Request, client *management.Client) (bool, string, management.ResponseMeta, error) {
	enabled, err := h.pluginSourceEnabled(ctx)
	if err != nil {
		return false, "", management.ResponseMeta{}, err
	}
	rawYAML, yamlMeta, err := client.ConfigYAMLWithMeta(ctx)
	if err != nil {
		return false, "", management.ResponseMeta{}, err
	}
	settings, err := configyaml.ReadPluginSettings(rawYAML)
	if err != nil {
		return false, "", management.ResponseMeta{}, err
	}
	// The old address was inserted by OMC, not by the operator. Retire it even
	// when the current address already agrees with the source switch.
	sources := configyaml.StoreSourcesWith(settings.StoreSources, pluginregistry.LegacyOMCSourceURL, false)
	sources = configyaml.StoreSourcesWith(sources, pluginregistry.OMCSourceURL, enabled)
	if slices.Equal(settings.StoreSources, sources) {
		return enabled, rawYAML, yamlMeta, nil
	}

	details := map[string]any{"source": pluginregistry.OMCSourceURL, "enabled": enabled}
	if auditErr := h.recordAudit(request, "plugin.source", "config", "plugins.store-sources", "attempt", details); auditErr != nil {
		return false, "", management.ResponseMeta{}, errPluginSourceAuditUnavailable
	}
	change := management.ConfigChange{Path: []string{"plugins", "store-sources"}, Value: sources}
	if len(sources) == 0 {
		// An empty list is how CPA spells "none": the key itself is removed.
		change = management.ConfigChange{Path: []string{"plugins", "store-sources"}, Remove: true}
	}
	if err := client.ApplyConfigChanges(management.WithBackupReason(ctx, management.BackupReasonPluginSettings), []management.ConfigChange{change}); err != nil {
		if errors.Is(err, management.ErrConfigPartiallyApplied) {
			h.afterConfigWrite()
		}
		_ = h.recordAudit(request, "plugin.source", "config", "plugins.store-sources", "failure", map[string]any{"error": publicCPAErrorMessage(err)})
		return false, "", management.ResponseMeta{}, err
	}
	h.afterConfigWrite()
	_ = h.recordAudit(request, "plugin.source", "config", "plugins.store-sources", "success", details)
	return enabled, "", management.ResponseMeta{}, nil
}

// dropOMCPluginSource removes the managed registry and its entries from a store
// document. It runs when the switch is off but CPA still returned the source. Only a
// demonstration reaches that state - it never writes its fixture, so its fixed
// catalogue keeps listing the registry; a deployment's read repairs the file first and
// fails instead of serving entries the switch turned off.
func dropOMCPluginSource(store *management.PluginStore) {
	store.Plugins = slices.DeleteFunc(store.Plugins, func(item management.StorePluginItem) bool {
		return isOMCPluginStoreURL(item.SourceURL)
	})
	store.Sources = slices.DeleteFunc(store.Sources, func(source management.PluginStoreSource) bool {
		return isOMCPluginStoreURL(source.URL)
	})
	store.SourceErrors = slices.DeleteFunc(store.SourceErrors, func(sourceError management.PluginStoreSourceError) bool {
		return isOMCPluginStoreURL(sourceError.SourceURL)
	})
}

// writePluginSourceError reports that the managed registry could not be brought in
// line with the operator's choice. The message is chosen by condition, never by
// copying the error: a repository failure names tables, a transport failure names the
// gateway's URL, and a rejected configuration can quote the content that was refused.
//
// A busy write gate keeps its own retryable answer, local failures answer as local,
// and everything else is CPA's answer, which `publicCPAErrorMessage` reduces to its
// allowlisted sentences.
func writePluginSourceError(writer http.ResponseWriter, err error, isAfterConfigSave bool) {
	switch {
	case errors.Is(err, errProviderWriteBusy):
		writeProviderWriteError(writer, err)
		return
	case errors.Is(err, configyaml.ErrPluginSettingsUnreadable):
		if isAfterConfigSave {
			// The save landed before the repair read it back. Say so: the editor's
			// next save meets the revision conflict, and a message that read as a
			// plain refusal would make that follow-up inexplicable.
			writeJSON(writer, http.StatusUnprocessableEntity, map[string]any{
				"error": fmt.Sprintf("the configuration was saved, but its plugins section cannot be read: %v", err),
				"code":  "plugin_settings_unreadable",
			})
			return
		}
		writePluginSettingsUnreadable(writer, err)
		return
	case errors.Is(err, errPluginSourcePreferenceUnavailable):
		if isAfterConfigSave {
			// The save is durable; only the repair is missing. Saying so is what
			// keeps the editor's next save from reading as an unexplained conflict.
			// The cause goes to the log; the response stays fixed.
			slog.Error("the managed plugin source could not be restored after a configuration save", "error", err)
			writeJSON(writer, http.StatusInternalServerError, map[string]any{
				"error": "the configuration was saved, but the OMC-Community plugin source could not be restored",
				"code":  "plugin_source_reconcile_failed",
			})
			return
		}
		// A local failure with no safe detail to share. The repository's words go
		// to the log, which is where an operator can act on them.
		writeInternalError(writer, err)
		return
	case errors.Is(err, errPluginSourceAuditUnavailable):
		// Fail-closed: nothing was written, so the response says the repair was
		// refused rather than what the audit insert reported.
		message := "the OMC-Community plugin source could not be changed because its audit record could not be written"
		if isAfterConfigSave {
			message = "the configuration was saved, but the OMC-Community plugin source could not be restored because its audit record could not be written"
		}
		writeJSON(writer, http.StatusInternalServerError, map[string]any{
			"error": message,
			"code":  "plugin_source_reconcile_failed",
		})
		return
	}

	message := "the OMC-Community plugin source could not be written to the gateway configuration: "
	if isAfterConfigSave {
		message = "the configuration was saved, but the OMC-Community plugin source could not be restored: "
	}
	message += publicCPAErrorMessage(err)
	writeJSON(writer, http.StatusBadGateway, map[string]any{
		"error": message,
		"code":  "plugin_source_reconcile_failed",
	})
}

// pluginSourceReadError reports a preference read that failed, before any store or
// settings read depends on it.
func (h *Handler) pluginSourceReadError(writer http.ResponseWriter, err error) {
	writeInternalError(writer, fmt.Errorf("read the OMC-Community plugin source preference: %w", err))
}
