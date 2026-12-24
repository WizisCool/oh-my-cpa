package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// PreferenceDashboardRange and PreferenceLogFilters are the stored console
// settings. Named here so the API and every page agree on the key instead of
// each hardcoding its own string.
const (
	PreferenceDashboardRange = "dashboard_range"
	// PreferenceInsightsRange is the Insights page's window, kept apart from the
	// dashboard's: the two pages answer different questions over different spans.
	PreferenceInsightsRange      = "insights_range"
	PreferenceLogFilters         = "log_filters"
	PreferenceServiceLogFilters  = "service_log_filters"
	PreferenceProviderIcons      = "provider_icons"
	PreferenceModelIcons         = "model_icons"
	PreferenceProviderNames      = "provider_names"
	PreferenceProviderWebsites   = "provider_websites"
	PreferenceProviderTestModels = "provider_test_models"
	PreferenceProviderBalances   = "omc_provider_balances"
	// PreferenceProviderBalanceKeys holds, per positional provider id, the account key a
	// provider's balance is read with (OpenRouter's management key). Values are sealed with
	// the instance cipher; the key is never on the preferences API's allowlist.
	PreferenceProviderBalanceKeys = "provider_balance_keys"
	// PreferencePendingProviderRemaps stores uncommitted local metadata remap intents after
	// CPA accepts a provider write whose post-write readback was unavailable or lagged.
	// Credentials are matched only by keyed-HMAC fingerprints, never plaintext keys; this key
	// is never on the preferences API's allowlist.
	PreferencePendingProviderRemaps = "omc_pending_provider_remaps"
	// PreferenceProviderLayoutRevision holds a monotonic decimal counter bumped atomically in
	// SQLite whenever a provider create, resize, move, or delete changes positional provider
	// IDs, so stale positional preference PUTs can be rejected under the provider write gate.
	PreferenceProviderLayoutRevision = "omc_provider_layout_revision"
	// PreferenceSharedProviderAuthIndexes remembers native CPA runtime auth_index values
	// observed shared across multiple visible siblings in a family. Once an auth_index has
	// been shared, raw expected_auth_index alone cannot disambiguate a surviving sibling
	// after another sibling is deleted or moved, even across a restart. Never on the
	// preferences API's allowlist.
	PreferenceSharedProviderAuthIndexes = "omc_shared_provider_auth_indexes"
	PreferenceUsageEventsView           = "usage_events_view"
	PreferenceUsageEventsColumns        = "usage_events_columns"
	PreferenceOAuthManagementView       = "oauth_management_view_v1"

	// PreferenceProviderOrder is the API Connections list's display order: each provider's positional
	// id mapped to a rank, as a decimal string so it shares the names', websites' and icons' shape
	// and is re-keyed with them when a delete moves later entries down. It is presentation only;
	// which provider serves a request is the routing arrangement's business, never this order.
	PreferenceProviderOrder = "provider_order"

	// PreferenceProviderListView is the API Connections list's stored view: the order it is drawn in,
	// the custom order above or CPA's routing priority. It only reads priority; it never writes it.
	PreferenceProviderListView = "provider_list_view"

	// PreferenceProviderBalancePins is which credential each API connection's balance tag reports,
	// as its positional id mapped to a key index. A connection it does not name shows the tag's
	// automatic choice, so a replaced or removed key needs no rewrite.
	PreferenceProviderBalancePins = "provider_balance_pins"

	// PreferenceCredentialOrder is the OAuth list's display order: each provider section mapped
	// to its credential file names in the order the operator arranged them. A credential the
	// document does not name follows the named ones, so an added credential needs no rewrite.
	PreferenceCredentialOrder = "omc_credential_order"

	// PreferenceOAuthSectionOrder is the OAuth list's section display order: the list's name mapped
	// to the provider keys in the order the operator dragged the sections into. A provider the
	// document does not name follows the named ones in the console's fixed section order, so a
	// provider whose first credential arrives later needs no rewrite. It is presentation only; which
	// credential serves a request is CPA's priority and routing arrangement's business.
	PreferenceOAuthSectionOrder = "omc_oauth_section_order"

	// PreferencePluginOrder stores installed plugin IDs in display order, independent of
	// the gateway's plugin loading order.
	PreferencePluginOrder = "omc_plugin_order"

	// PreferenceWarmupTaskOrder stores quota warmup task IDs in display order.
	PreferenceWarmupTaskOrder = "omc_warmup_task_order"

	// PreferenceRoutingCardOrder is the routing board's display order of the members inside each
	// tier: a member key mapped to a rank, as a decimal string. Provider members are keyed by
	// "provider:" and their positional id, so the document is re-keyed with the other provider
	// overlays when a delete moves later entries down. Priority decides the tiers; this order only
	// decides where a member is drawn within its tier and is never written to the gateway.
	PreferenceRoutingCardOrder = "routing_card_order"

	// PreferenceDashboardProviderOrder is the dashboard provider widget's display order: a row key
	// mapped to a rank, as a decimal string. A configured provider's row is keyed by "configured:"
	// and its positional id, so the document is re-keyed with the other provider overlays when a
	// delete or move shifts later entries.
	PreferenceDashboardProviderOrder = "dashboard_provider_order"

	// PreferenceDisplayCurrency, PreferenceTokenStyle, PreferenceTpsCalculationMode, PreferenceModelView, PreferenceTheme and PreferenceReducedMotion
	// are Oh My CPA's own display settings: how token counts are abbreviated across the
	// console, which currency displays USD costs, how TPS accounts for first-token latency, how the dashboard's model panels group their series (by call point or by
	// upstream model), which palette each theme mode uses along with any palette the operator
	// authored, and whether console animation is reduced. They
	// are preferences rather than configuration because they describe how the operator reads
	// the console, not how anything is served.
	PreferenceDisplayCurrency     = "omc_display_currency"
	PreferenceTokenStyle          = "omc_token_style"
	PreferenceTpsCalculationMode  = "omc_tps_calculation_mode"
	PreferenceModelView           = "omc_models_view"
	PreferenceHeatmapView         = "omc_heatmap_view"
	PreferenceRequestModelIcons   = "omc_request_model_icons"
	PreferenceDashboardComparison = "omc_dashboard_comparison"
	PreferenceTheme               = "omc_theme"
	PreferenceReducedMotion       = "omc_reduced_motion"

	// PreferenceNavHidden is the console rail entries the operator has hidden, as an
	// array of route keys. Storing the hidden set rather than the visible one is what
	// makes a destination a later release adds appear without anyone re-enabling it.
	PreferenceNavHidden = "omc_nav_hidden"

	// PreferenceNavOrder is the console rail's order, as each group key mapped to its route keys in
	// the order the operator arranged them. A group the document does not name keeps the console's
	// own order, so a release that adds a group or an entry needs no rewrite of what is stored.
	PreferenceNavOrder = "omc_nav_order"

	// PreferenceNavFolded is the console rail's folded groups, as an array of group keys. A folded
	// group shows only its heading; an absent document leaves the console's own default folds.
	PreferenceNavFolded = "omc_nav_folded"

	// PreferenceDashboardOrder is the display order of the dashboard's own lists: each list's name
	// mapped to its row keys in the order the operator dragged them into. A row the document does
	// not name follows the named ones in the list's own order, so new rows need no rewrite, and a
	// list a later release makes sortable only adds a name. It is presentation only. Row keys here
	// must outlive a provider delete: a list keyed by positional ids belongs in a rank document the
	// server re-keys, as the provider widget's does.
	PreferenceDashboardOrder = "omc_dashboard_order"

	// PreferenceSidebarCollapsed remembers the desktop rail independently of the transient phone drawer.
	PreferenceSidebarCollapsed = "omc_sidebar_collapsed"

	// PreferenceSidebarWidth is the width in pixels the operator dragged the expanded desktop rail
	// to. The console pulls it into the rail's own range when it draws, so a later release that
	// changes the range needs no rewrite.
	PreferenceSidebarWidth = "omc_sidebar_width"

	// PreferenceDrawerWidths maps a side panel's width key to the width in pixels the operator
	// dragged it to. It records the width asked for; the console clamps it to the window when it
	// draws the panel, so a narrower window does not overwrite a wide monitor's choice.
	PreferenceDrawerWidths = "omc_drawer_widths"

	// PreferenceDashboardLayout is the dashboard's widget arrangement: every widget the console
	// knows, in reading order, with its width and whether it is hidden. A widget a later release
	// adds is missing from an older document, and the console places and shows it by default.
	PreferenceDashboardLayout = "omc_dashboard_layout"

	// PreferenceFonts maps a typographic role - `ui` for the interface, `mono` for every
	// data value - to a built-in typeface or a library family (`font:<id>`), the choices
	// every device can draw. A family on one reader's device is kept by that browser alone.
	// A role left out uses the console's default. References to library families are
	// checked on write, and deleting a family clears the roles that used it.
	PreferenceFonts = "omc_fonts"

	// PreferencePlaygroundSession persists the single latest playground session:
	// the target key's usage fingerprint and call point, the generation parameters
	// and the latest conversation's bounded turns. It never stores the key secret,
	// and starting a new conversation clears the stored turns.
	PreferencePlaygroundSession = "playground_session"

	// PreferencePlaygroundPresets stores up to 20 operator-saved Playground parameter presets
	// (system prompt, sampling parameters, user-agent, custom body, optional endpoint).
	PreferencePlaygroundPresets = "playground_presets"

	// PreferenceAgentTarget remembers the Agent's selector: the key's usage fingerprint, the call
	// point and the reasoning effort. It is the operator's current choice, kept apart from the
	// stored conversation's target, which records what a turn actually ran with.
	PreferenceAgentTarget = "agent_target"

	// PreferenceUpdateDismissals maps a release product to the one published tag the operator
	// chose to stop being reminded about. It names a version rather than recording a switch, so
	// a release newer than the dismissed one is announced again without anyone re-enabling it.
	PreferenceUpdateDismissals = "update_dismissals"

	// PreferenceQuotaAutoRefresh is the deployment-wide automatic quota refresh policy. Unlike
	// the display settings it is read by the server: the background loop consults it on every
	// tick, so a change takes effect without a restart. It is a preference rather than
	// environment configuration because it is an operator's running decision about how often
	// credentials are read, made from the console that shows the readings.
	PreferenceQuotaAutoRefresh = "omc_quota_auto_refresh"

	// PreferenceQuotaAutoPause stores the proactive quota threshold auto-pause policy and
	// per-credential overrides (global and per-auth_index 5h / weekly / monthly max used percent).
	PreferenceQuotaAutoPause = "omc_quota_auto_pause"

	// PreferenceUpdateCheck is the deployment-wide scheduled update check intervals for
	// OMC/CPA releases and the plugin store. The background refresh scheduler reads it on
	// every wake/tick so changes in OMC Settings take effect without a restart.
	PreferenceUpdateCheck = "omc_update_check"

	// PreferenceExchangeRateRefresh is the deployment-wide scheduled exchange-rate refresh
	// interval in hours (0 disables scheduled refreshes while keeping manual refresh working).
	PreferenceExchangeRateRefresh = "omc_exchange_rate_refresh"

	// PreferenceOMCPluginSource is whether the OMC-Community plugin registry is listed in
	// the plugin store. The server reads it: the store reconciles CPA's
	// `plugins.store-sources` with it, which is what keeps the registry present without
	// anyone configuring it and removes it when the operator switches it off. A
	// preference rather than configuration because the address is compiled in and only
	// the running decision is the operator's.
	PreferenceOMCPluginSource = "omc_plugin_source_enabled"
)

// MaxPreferenceValueBytes bounds a stored value. Preferences are small UI
// state or playground session states; anything larger is a client bug or an attempt
// to use this table as an unbounded data dump.
const MaxPreferenceValueBytes = 1024 * 1024

// GetPreference returns the stored JSON for one key. The boolean is false when
// nothing has been saved yet, which is a normal state, not an error: the first
// run of a fresh install has no preferences at all.
func (r *Repository) GetPreference(ctx context.Context, key string) (string, bool, error) {
	if r == nil || r.SQL() == nil {
		return "", false, errors.New("repository is not initialized")
	}
	var value string
	err := r.ReadSQL().QueryRowContext(ctx,
		`SELECT pref_value FROM ui_preferences WHERE pref_key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read preference %q: %w", key, err)
	}
	return value, true, nil
}

// GetPreferencesByKeys returns the stored JSON for the specified keys from a
// single SQLite read snapshot, so paired keys such as a positional provider
// overlay and provider_layout_revision never skew across concurrent writes.
func (r *Repository) GetPreferencesByKeys(ctx context.Context, keys ...string) (map[string]string, error) {
	if r == nil || r.SQL() == nil {
		return nil, errors.New("repository is not initialized")
	}
	placeholders := make([]string, 0, len(keys))
	args := make([]any, 0, len(keys))
	for _, key := range keys {
		trimmed := strings.TrimSpace(key)
		if trimmed == "" {
			continue
		}
		placeholders = append(placeholders, "?")
		args = append(args, trimmed)
	}
	result := map[string]string{}
	if len(placeholders) == 0 {
		return result, nil
	}
	rows, err := r.ReadSQL().QueryContext(
		ctx,
		`SELECT pref_key, pref_value FROM ui_preferences WHERE pref_key IN (`+strings.Join(placeholders, ",")+`)`,
		args...,
	)
	if err != nil {
		return nil, fmt.Errorf("read preferences by keys: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if errScan := rows.Scan(&k, &v); errScan != nil {
			return nil, fmt.Errorf("scan preference by key: %w", errScan)
		}
		result[k] = v
	}
	if errRows := rows.Err(); errRows != nil {
		return nil, fmt.Errorf("iterate preferences by keys: %w", errRows)
	}
	return result, nil
}

// ListPreferences returns every stored preference, keyed by name.
func (r *Repository) ListPreferences(ctx context.Context) (map[string]string, error) {
	return r.ListPreferencesExcluding(ctx)
}

// ListPreferencesExcluding returns every stored preference except the excluded keys.
// Filtering in SQL avoids reading large blob pages (such as playground_session) on
// hot console bootstrap and reconciliation reads.
func (r *Repository) ListPreferencesExcluding(ctx context.Context, excludedKeys ...string) (map[string]string, error) {
	if r == nil || r.SQL() == nil {
		return nil, errors.New("repository is not initialized")
	}
	query := `SELECT pref_key, pref_value FROM ui_preferences`
	args := make([]any, 0, len(excludedKeys))
	if len(excludedKeys) > 0 {
		placeholders := make([]string, 0, len(excludedKeys))
		for _, key := range excludedKeys {
			trimmed := strings.TrimSpace(key)
			if trimmed == "" {
				continue
			}
			placeholders = append(placeholders, "?")
			args = append(args, trimmed)
		}
		if len(placeholders) > 0 {
			query += ` WHERE pref_key NOT IN (` + strings.Join(placeholders, ",") + `)`
		}
	}
	rows, err := r.ReadSQL().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list preferences: %w", err)
	}
	defer rows.Close()

	result := map[string]string{}
	for rows.Next() {
		var key, value string
		if errScan := rows.Scan(&key, &value); errScan != nil {
			return nil, fmt.Errorf("scan preference: %w", errScan)
		}
		result[key] = value
	}
	if errRows := rows.Err(); errRows != nil {
		return nil, fmt.Errorf("iterate preferences: %w", errRows)
	}
	return result, nil
}

// PutPreference stores one preference, overwriting any previous value.
func (r *Repository) PutPreference(ctx context.Context, key, value string) error {
	return r.PutPreferences(ctx, map[string]string{key: value})
}

// PutPreferences stores a set of preferences in one transaction. Callers use it
// when several preference documents describe one operator action: a failure or
// cancellation must leave the whole set at its previous revision rather than
// exposing a half-applied overlay.
func (r *Repository) PutPreferences(ctx context.Context, values map[string]string) error {
	return r.putPreferences(ctx, values, nil)
}

func (r *Repository) putPreferences(ctx context.Context, values map[string]string, beforeCommit func(*sql.Tx) error) error {
	if r == nil || r.SQL() == nil {
		return errors.New("repository is not initialized")
	}
	var zoneLocation *time.Location
	zoneRaw, hasTimezone := values[PreferenceTimezone]
	if hasTimezone {
		// Serialize timezone writes so the DB row and in-memory location stay linearizable
		// without forcing unrelated preference writes behind timezoneMu.
		r.timezoneMu.Lock()
		defer r.timezoneMu.Unlock()
		zoneName, err := parseTimezone(zoneRaw)
		if err != nil {
			return err
		}
		zoneLocation, err = r.timezone.Resolve(zoneName)
		if err != nil {
			return err
		}
	}
	for key, value := range values {
		if !validPreferenceKey(key) {
			return fmt.Errorf("invalid preference key %q", key)
		}
		if len(value) > MaxPreferenceValueBytes {
			return fmt.Errorf("preference %q exceeds %d bytes", key, MaxPreferenceValueBytes)
		}
	}
	if len(values) == 0 && beforeCommit == nil {
		return nil
	}

	tx, err := r.SQL().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin preference transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().UTC().UnixMilli()
	for key, value := range values {
		if key == PreferenceProviderIcons || key == PreferenceModelIcons {
			if err := validateCustomIconReferences(ctx, tx, value); err != nil {
				return err
			}
		}
		if key == PreferenceFonts {
			if err := validateFontReferences(ctx, tx, value); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO ui_preferences (pref_key, pref_value, updated_at_ms)
			VALUES (?, ?, ?)
			ON CONFLICT(pref_key) DO UPDATE SET pref_value = excluded.pref_value, updated_at_ms = excluded.updated_at_ms`,
			key, value, now); err != nil {
			return fmt.Errorf("write preference %q: %w", key, err)
		}
	}
	if beforeCommit != nil {
		if err := beforeCommit(tx); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit preference transaction: %w", err)
	}
	if len(values) > 0 {
		r.bumpPreferenceRevision()
	}
	if hasTimezone {
		r.timezone.Apply(zoneLocation)
	}
	if _, hasTpsMode := values[PreferenceTpsCalculationMode]; hasTimezone || hasTpsMode {
		r.bumpAnalyticsMetaRevision()
	}
	return nil
}

// validPreferenceKey keeps the table a flat namespace of known UI settings
// rather than an arbitrary blob store reachable through the API.
func validPreferenceKey(key string) bool {
	if key == "" || len(key) > 64 {
		return false
	}
	for _, char := range key {
		between := (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') || char == '_'
		if !between {
			return false
		}
	}
	return !strings.HasPrefix(key, "_")
}
