package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/oh-my-cpa/oh-my-cpa/internal/pricing"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
)

// lockedPrice is what the insert transaction stores beside a usage event.
type lockedPrice struct {
	cost              *int64
	version           *int64
	channelVersion    *int64
	tier              *int64
	status            string
	serviceTier       string
	serviceTierSource string
}

// rowScanner is a single row or the current row of a result set.
type rowScanner interface {
	Scan(dest ...any) error
}

const priceVersionSelect = `SELECT id, available, effective_from_ms, model, prompt_price_per_1m, completion_price_per_1m,
 cache_read_price_per_1m, cache_write_price_per_1m, price_multiplier, source, tiers_json, upstream_id, channel
 FROM model_price_versions`

const priceVersionSelectWithEndpoint = `SELECT id, available, effective_from_ms, model, prompt_price_per_1m, completion_price_per_1m,
 cache_read_price_per_1m, cache_write_price_per_1m, price_multiplier, source, tiers_json, upstream_id, endpoint_provider, endpoint_tag, channel
 FROM model_price_versions`

func (r *Repository) priceVersionQuery(ctx context.Context) (string, bool, error) {
	withEndpoint, err := r.hasEndpointProvenance(ctx)
	if err != nil {
		return "", false, err
	}
	if withEndpoint {
		return priceVersionSelectWithEndpoint, true, nil
	}
	return priceVersionSelect, false, nil
}

// PriceVersion is one immutable price snapshot. Price carries only what a version
// records; the bookkeeping fields of a current row (when it was synced or edited)
// do not exist on a version and are left out of its JSON.
type PriceVersion struct {
	ID              int64        `json:"id"`
	Available       bool         `json:"available"`
	EffectiveFromMS int64        `json:"effective_from_ms"`
	Price           VersionPrice `json:"price"`
}

// VersionPrice is the price a version locked.
type VersionPrice struct {
	pricing.ModelPrice
	MatchKind   string `json:"match_kind,omitempty"`
	Mode        string `json:"mode,omitempty"`
	SyncedAtMS  int64  `json:"synced_at_ms,omitempty"`
	UpdatedAtMS int64  `json:"updated_at_ms,omitempty"`
}

// errCorruptTiers marks a stored version whose tier list cannot be read, which
// prices as invalid rather than failing the insert.
var errCorruptTiers = errors.New("stored price tiers are unreadable")

func scanPriceVersion(row rowScanner, withEndpoint bool) (PriceVersion, error) {
	var version PriceVersion
	var tiers string
	p := &version.Price
	var err error
	if withEndpoint {
		err = row.Scan(&version.ID, &version.Available, &version.EffectiveFromMS, &p.Model, &p.PromptPricePer1M, &p.CompletionPer1M,
			&p.CacheReadPer1M, &p.CacheWritePer1M, &p.PriceMultiplier, &p.Source, &tiers, &p.UpstreamID, &p.EndpointProvider, &p.EndpointTag, &p.Channel)
	} else {
		err = row.Scan(&version.ID, &version.Available, &version.EffectiveFromMS, &p.Model, &p.PromptPricePer1M, &p.CompletionPer1M,
			&p.CacheReadPer1M, &p.CacheWritePer1M, &p.PriceMultiplier, &p.Source, &tiers, &p.UpstreamID, &p.Channel)
	}
	if err != nil {
		return version, err
	}
	if p.Tiers, err = pricing.DecodeTiers(tiers); err != nil {
		return version, fmt.Errorf("%w: %v", errCorruptTiers, err)
	}
	return version, nil
}

// ChannelVersion is one immutable channel multiplier snapshot.
type ChannelVersion struct {
	ID              int64   `json:"id"`
	Channel         string  `json:"channel"`
	Available       bool    `json:"available"`
	EffectiveFromMS int64   `json:"effective_from_ms"`
	Multiplier      float64 `json:"multiplier"`
}

func scanChannelVersion(row rowScanner) (ChannelVersion, error) {
	var version ChannelVersion
	err := row.Scan(&version.ID, &version.Channel, &version.Available, &version.EffectiveFromMS, &version.Multiplier)
	return version, err
}

const channelVersionSelect = `SELECT id, channel, available, effective_from_ms, multiplier FROM pricing_channel_versions`

// priceBook answers the price lookups of one insert transaction. modernc's SQLite
// parses a statement on every execution, prepared or not, so three lookups per event
// cost more than the insert itself; the book reads each (channel, model) history and
// each channel's multipliers once and chooses by request time in memory. The insert
// transaction writes no versions, so the history it read stays the one in effect.
type priceBook struct {
	tx       *sql.Tx
	prices   map[[2]string][]bookedPrice
	channels map[string][]ChannelVersion
}

// bookedPrice keeps a row whose tier list cannot be read: it still decides the
// lookup, as an invalid price, exactly as a direct read of that row would.
type bookedPrice struct {
	version PriceVersion
	err     error
}

func newPriceBook(tx *sql.Tx) *priceBook {
	return &priceBook{tx: tx, prices: map[[2]string][]bookedPrice{}, channels: map[string][]ChannelVersion{}}
}

// price is the version of model on channel in effect at atMS: the latest
// effective_from_ms not after it, the highest id among equals. It returns
// sql.ErrNoRows when there is none.
func (book *priceBook) price(ctx context.Context, channel, model string, atMS int64) (PriceVersion, error) {
	key := [2]string{channel, model}
	history, ok := book.prices[key]
	if !ok {
		rows, err := book.tx.QueryContext(ctx, priceVersionSelect+`
 WHERE channel = ? AND model = ? ORDER BY effective_from_ms DESC, id DESC`, channel, model)
		if err != nil {
			return PriceVersion{}, err
		}
		defer rows.Close()
		for rows.Next() {
			version, errScan := scanPriceVersion(rows, false)
			if errScan != nil && !errors.Is(errScan, errCorruptTiers) {
				return PriceVersion{}, errScan
			}
			history = append(history, bookedPrice{version: version, err: errScan})
		}
		if err := rows.Err(); err != nil {
			return PriceVersion{}, err
		}
		book.prices[key] = history
	}
	for _, entry := range history {
		if entry.version.EffectiveFromMS <= atMS {
			return entry.version, entry.err
		}
	}
	return PriceVersion{}, sql.ErrNoRows
}

// channel is the multiplier version of channel in effect at atMS, by the same rule.
func (book *priceBook) channel(ctx context.Context, channel string, atMS int64) (ChannelVersion, error) {
	history, ok := book.channels[channel]
	if !ok {
		rows, err := book.tx.QueryContext(ctx, channelVersionSelect+`
 WHERE channel = ? ORDER BY effective_from_ms DESC, id DESC`, channel)
		if err != nil {
			return ChannelVersion{}, err
		}
		defer rows.Close()
		for rows.Next() {
			version, errScan := scanChannelVersion(rows)
			if errScan != nil {
				return ChannelVersion{}, errScan
			}
			history = append(history, version)
		}
		if err := rows.Err(); err != nil {
			return ChannelVersion{}, err
		}
		book.channels[channel] = history
	}
	for _, version := range history {
		if version.EffectiveFromMS <= atMS {
			return version, nil
		}
	}
	return ChannelVersion{}, sql.ErrNoRows
}

// lockUsagePrice runs inside the event insert transaction. Both the price and
// the channel multiplier are selected by request time, not ingestion time, so
// delayed queue delivery cannot reprice an older request. A tombstone stops a
// removed price from leaking forward; a missing or tombstoned channel is 1x.
func lockUsagePrice(ctx context.Context, book *priceBook, event usage.Event) (lockedPrice, error) {
	serviceTier, source := pricing.ResolveServiceTier(event.Provider, event.ExecutorType, event.ResponseServiceTier, event.ServiceTier, event.EffectiveServiceTier)
	locked, err := lockUsageCost(ctx, book, event, serviceTier, event.TimestampMS)
	locked.serviceTier, locked.serviceTierSource = serviceTier, source
	return locked, err
}

// lockUsageCost prices event with the price and channel multiplier in effect at
// priceAtMS. Recording passes the request time; pricing a request that found no
// price passes the moment the operator asked. Time-of-day tiers always read the
// request time, since that is when the tokens were spent.
func lockUsageCost(ctx context.Context, book *priceBook, event usage.Event, serviceTier string, priceAtMS int64) (lockedPrice, error) {
	// A supplied but unresolved partition cannot be turned into a billable one by
	// guessing its dialect. Legacy records retain the established raw-count policy.
	if event.Accounting != nil && event.Accounting.Status != "complete" {
		return lockedPrice{status: "unpriced"}, nil
	}
	version, err := book.price(ctx, event.Provider, event.Model, priceAtMS)
	// A channel tombstone restores the shared price effective at the same instant.
	if event.Provider != "" && (errors.Is(err, sql.ErrNoRows) || err == nil && !version.Available) {
		version, err = book.price(ctx, "", event.Model, priceAtMS)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return lockedPrice{status: "unpriced"}, nil
	}
	if errors.Is(err, errCorruptTiers) {
		// A corrupt stored tier list is an invalid price, not a lost event.
		return lockedPrice{version: &version.ID, status: "invalid_price"}, nil
	}
	if err != nil {
		return lockedPrice{}, fmt.Errorf("read request price: %w", err)
	}
	if !version.Available {
		return lockedPrice{status: "unpriced"}, nil
	}
	locked := lockedPrice{version: &version.ID}
	multiplier := 1.0
	if event.Provider != "" {
		channel, err := book.channel(ctx, event.Provider, priceAtMS)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return lockedPrice{}, fmt.Errorf("read request channel multiplier: %w", err)
		case channel.Available:
			multiplier = channel.Multiplier
			locked.channelVersion = &channel.ID
		}
	}
	breakdown, err := pricing.Quote(version.Price.ModelPrice, multiplier, eventTokens(event.InputTokens, event.OutputTokens, event.CacheReadTokens, event.CacheCreationTokens), event.TimestampMS, serviceTier)
	// Invalid or overflowing prices must not lose usage telemetry or look free.
	if err != nil {
		locked.channelVersion = nil
		locked.status = "invalid_price"
		return locked, nil
	}
	locked.cost = &breakdown.TotalNanos
	locked.status = "priced"
	if breakdown.TierIndex != nil {
		tier := int64(*breakdown.TierIndex)
		locked.tier = &tier
	}
	return locked, nil
}

func eventTokens(input, output, cacheRead, cacheWrite int64) pricing.Tokens {
	return pricing.Tokens{Input: input, Output: output, CacheRead: cacheRead, CacheWrite: cacheWrite}
}

// RequestCostBreakdown explains one stored request cost. The stored amount is
// authoritative; Quote is the same computation re-run from the immutable
// versions the request locked, and RecomputedMatches says whether it agrees.
// A disagreement would mean the pricing rules changed after the request was
// stored, which the stored amount survives unchanged.
type RequestCostBreakdown struct {
	AccountingStatus  string                 `json:"accounting_status"`
	Accounting        *usage.TokenAccounting `json:"token_accounting,omitempty"`
	Status            string                 `json:"status"`
	StoredNanos       *int64                 `json:"stored_nanos,omitempty"`
	StoredTier        *int64                 `json:"stored_tier,omitempty"`
	ServiceTier       string                 `json:"service_tier,omitempty"`
	ServiceTierSource string                 `json:"service_tier_source,omitempty"`
	Version           *PriceVersion          `json:"price_version,omitempty"`
	Channel           *ChannelVersion        `json:"channel,omitempty"`
	Quote             *pricing.Breakdown     `json:"quote,omitempty"`
	RecomputedMatches bool                   `json:"recomputed_matches"`
	InvalidReason     string                 `json:"invalid_reason,omitempty"`
}

// GetUsageEventCostBreakdown loads the versions a stored request locked. An
// unpriced request has nothing to explain and returns only its status.
func (r *Repository) GetUsageEventCostBreakdown(ctx context.Context, id int64) (RequestCostBreakdown, error) {
	var result RequestCostBreakdown
	if err := r.requirePricingSchema(ctx); err != nil {
		return result, err
	}
	var versionID, channelID, storedNanos, storedTier sql.NullInt64
	var timestampMS int64
	var input, output, cacheRead, cacheWrite int64
	var requestedTier, responseTier string
	var billedTier, billedTierSource, accounting sql.NullString
	err := r.SQL().QueryRowContext(ctx, `SELECT pricing_status, cost_nanos, price_version_id, channel_version_id, price_tier,
 timestamp_ms, input_tokens, output_tokens, cache_read_tokens, cache_creation_tokens, service_tier, response_service_tier, billed_service_tier, billed_service_tier_source, token_accounting
 FROM usage_events WHERE id = ?`, id).Scan(
		&result.Status, &storedNanos, &versionID, &channelID, &storedTier, &timestampMS, &input, &output, &cacheRead, &cacheWrite,
		&requestedTier, &responseTier, &billedTier, &billedTierSource, &accounting)
	if errors.Is(err, sql.ErrNoRows) {
		return result, ErrNotFound
	}
	if err != nil {
		return result, fmt.Errorf("read request cost: %w", err)
	}
	result.Accounting, err = decodeStoredTokenAccounting(accounting)
	result.AccountingStatus = "legacy"
	if result.Accounting != nil {
		result.AccountingStatus = result.Accounting.Status
	}
	if err != nil {
		return result, err
	}
	if storedNanos.Valid {
		result.StoredNanos = &storedNanos.Int64
	}
	if storedTier.Valid {
		result.StoredTier = &storedTier.Int64
	}
	// NULL marks records predating the selection snapshot. Their explanation
	// retains the original policy, even when current observability resolves a
	// Codex request differently. Empty non-NULL is a recorded selection of none.
	if billedTier.Valid {
		result.ServiceTier, result.ServiceTierSource = billedTier.String, billedTierSource.String
	} else {
		result.ServiceTier, result.ServiceTierSource = pricing.BilledServiceTier(responseTier, requestedTier)
	}
	if !versionID.Valid {
		return result, nil
	}
	versionQuery, withEndpoint, err := r.priceVersionQuery(ctx)
	if err != nil {
		return result, err
	}
	version, err := scanPriceVersion(r.SQL().QueryRowContext(ctx, versionQuery+` WHERE id = ?`, versionID.Int64), withEndpoint)
	if errors.Is(err, errCorruptTiers) {
		result.Version = &version
		result.InvalidReason = err.Error()
		return result, nil
	}
	if err != nil {
		return result, fmt.Errorf("read request price version: %w", err)
	}
	result.Version = &version
	multiplier := 1.0
	if channelID.Valid {
		channel, err := scanChannelVersion(r.SQL().QueryRowContext(ctx, channelVersionSelect+` WHERE id = ?`, channelID.Int64))
		if err != nil {
			return result, fmt.Errorf("read request channel version: %w", err)
		}
		result.Channel = &channel
		multiplier = channel.Multiplier
	}
	quote, err := pricing.Quote(version.Price.ModelPrice, multiplier, eventTokens(input, output, cacheRead, cacheWrite), timestampMS, result.ServiceTier)
	if err != nil {
		result.InvalidReason = err.Error()
		return result, nil
	}
	result.Quote = &quote
	result.RecomputedMatches = storedNanos.Valid && storedNanos.Int64 == quote.TotalNanos
	return result, nil
}

// ListModelPriceVersions returns a model's price history, newest first,
// tombstones included.
func (r *Repository) ListModelPriceVersions(ctx context.Context, model string, limit int, channels ...string) ([]PriceVersion, error) {
	if err := r.requirePricingSchema(ctx); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	channel := ""
	if len(channels) > 0 {
		channel = channels[0]
	}
	versionQuery, withEndpoint, err := r.priceVersionQuery(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := r.SQL().QueryContext(ctx, versionQuery+` WHERE channel = ? AND model = ? ORDER BY effective_from_ms DESC, id DESC LIMIT ?`, channel, model, limit)
	if err != nil {
		return nil, fmt.Errorf("list price versions: %w", err)
	}
	defer rows.Close()
	var versions []PriceVersion
	for rows.Next() {
		version, err := scanPriceVersion(rows, withEndpoint)
		if err != nil {
			return nil, fmt.Errorf("scan price version: %w", err)
		}
		versions = append(versions, version)
	}
	return versions, rows.Err()
}

type tokenAccountingValue struct{ accounting *usage.TokenAccounting }

func encodeTokenAccounting(accounting *usage.TokenAccounting) tokenAccountingValue {
	return tokenAccountingValue{accounting: accounting}
}

func (value tokenAccountingValue) Value() (driver.Value, error) {
	if value.accounting == nil {
		return nil, nil
	}
	encoded, err := json.Marshal(value.accounting)
	if err != nil {
		return nil, err
	}
	return string(encoded), nil
}

func decodeStoredTokenAccounting(stored sql.NullString) (*usage.TokenAccounting, error) {
	if !stored.Valid {
		return nil, nil
	}
	var accounting usage.TokenAccounting
	if err := json.Unmarshal([]byte(stored.String), &accounting); err != nil {
		return nil, fmt.Errorf("read stored token accounting: %w", err)
	}
	return &accounting, nil
}

// priceUnpricedBatch bounds one transaction of PriceUnpricedUsage, so pricing a
// long history yields the single writer to ingestion between batches.
var priceUnpricedBatch = 2000

// PriceUnpricedUsage prices the retained requests of model, or of every model
// when model is empty, that found no price when they happened, at the price and
// channel multiplier in effect at atMS, and returns how many it priced. It is
// the one exception to request-time locking and runs only when an operator asks:
// a request that already locked a price, or whose tokens could not be resolved,
// keeps what it has, and a request that still finds no usable price stays
// unpriced.
//
// Requests the facts already absorbed have their new cost added to every grain
// in the same transaction as the request, so a total never counts a request as
// both unpriced and priced. Requests past retention survive only in the facts
// and stay as they were recorded.
func (r *Repository) PriceUnpricedUsage(ctx context.Context, model string, atMS int64) (int64, error) {
	if r == nil || r.SQL() == nil {
		return 0, errors.New("repository is not initialized")
	}
	var total, after int64
	for {
		priced, last, more, err := r.priceUnpricedBatch(ctx, model, atMS, after)
		total += priced
		if err != nil || !more {
			return total, err
		}
		after = last
	}
}

// priceUnpricedBatch prices up to priceUnpricedBatch requests after the id
// cursor and returns how many it priced, the last id it read, and whether more
// may follow.
func (r *Repository) priceUnpricedBatch(ctx context.Context, model string, atMS, after int64) (int64, int64, bool, error) {
	tx, err := r.SQL().BeginTx(ctx, nil)
	if err != nil {
		return 0, after, false, fmt.Errorf("begin pricing unpriced usage: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, `
		SELECT id, model, timestamp_ms, COALESCE(provider, ''), COALESCE(executor_type, ''),
		       COALESCE(service_tier, ''), COALESCE(effective_service_tier, ''), COALESCE(response_service_tier, ''),
		       input_tokens, output_tokens, cache_read_tokens, cache_creation_tokens, billed_service_tier
		FROM usage_events
		WHERE id > ?1 AND (?2 = '' OR model = ?2) AND pricing_status = 'unpriced' AND cost_nanos IS NULL
		  AND (token_accounting IS NULL OR json_extract(token_accounting, '$.status') = 'complete')
		ORDER BY id ASC
		LIMIT ?3`, after, model, priceUnpricedBatch)
	if err != nil {
		return 0, after, false, fmt.Errorf("read unpriced usage: %w", err)
	}
	type pending struct {
		id         int64
		event      usage.Event
		billedTier sql.NullString
	}
	var events []pending
	for rows.Next() {
		var item pending
		e := &item.event
		if err := rows.Scan(&item.id, &e.Model, &e.TimestampMS, &e.Provider, &e.ExecutorType, &e.ServiceTier, &e.EffectiveServiceTier,
			&e.ResponseServiceTier, &e.InputTokens, &e.OutputTokens, &e.CacheReadTokens, &e.CacheCreationTokens, &item.billedTier); err != nil {
			_ = rows.Close()
			return 0, after, false, fmt.Errorf("scan unpriced usage: %w", err)
		}
		events = append(events, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, after, false, fmt.Errorf("read unpriced usage: %w", err)
	}
	if err := rows.Close(); err != nil {
		return 0, after, false, fmt.Errorf("read unpriced usage: %w", err)
	}
	if len(events) == 0 {
		return 0, after, false, nil
	}
	last := events[len(events)-1].id
	more := len(events) == priceUnpricedBatch

	var foldedThrough int64
	err = tx.QueryRowContext(ctx, `
		SELECT last_usage_event_id FROM usage_aggregation_checkpoints WHERE name = ?`, CheckpointFacts).Scan(&foldedThrough)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, after, false, fmt.Errorf("read usage fold checkpoint: %w", err)
	}

	book := newPriceBook(tx)
	var priced int64
	folded := make([]int64, 0, len(events))
	for _, item := range events {
		// Price on the tier the cost breakdown reads back: the recorded selection (empty is a
		// recorded choice of none), or for a record predating it, the original response-first policy.
		serviceTier := item.billedTier.String
		if !item.billedTier.Valid {
			serviceTier, _ = pricing.BilledServiceTier(item.event.ResponseServiceTier, item.event.ServiceTier)
		}
		locked, err := lockUsageCost(ctx, book, item.event, serviceTier, atMS)
		if err != nil {
			return 0, after, false, err
		}
		if locked.status != "priced" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE usage_events
			SET cost_nanos = ?, price_version_id = ?, channel_version_id = ?, price_tier = ?, pricing_status = 'priced'
			WHERE id = ?`,
			locked.cost, locked.version, locked.channelVersion, locked.tier, item.id); err != nil {
			return 0, after, false, fmt.Errorf("price unpriced usage: %w", err)
		}
		priced++
		if item.id <= foldedThrough {
			folded = append(folded, item.id)
		}
	}

	if len(folded) > 0 {
		if err := foldPricedCorrections(ctx, tx, folded); err != nil {
			return 0, after, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, after, false, fmt.Errorf("commit pricing unpriced usage: %w", err)
	}
	if priced > 0 {
		r.bumpAnalyticsMetaRevision()
	}
	return priced, last, more, nil
}

// foldPricedCorrections adds requests that moved from unpriced to priced to the
// facts that already counted them: their cost, and one priced and one costed
// request each. Every other measure was folded when they were recorded.
func foldPricedCorrections(ctx context.Context, tx *sql.Tx, ids []int64) error {
	if err := resetUsageFoldBuffer(ctx, tx); err != nil {
		return err
	}
	defer func() { _, _ = tx.ExecContext(ctx, `DELETE FROM temp._omc_usage_fold_15m`) }()
	measures := make([]string, 0, len(usageFactMeasures))
	for _, measure := range usageFactMeasures {
		switch measure {
		case "cost_nanos":
			measures = append(measures, "SUM(cost_nanos)")
		case "priced_requests", "costed_requests":
			measures = append(measures, "COUNT(1)")
		default:
			measures = append(measures, "0")
		}
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	var fromMS, toMS sql.NullInt64
	if err := tx.QueryRowContext(ctx, `
		SELECT MIN(timestamp_ms), MAX(timestamp_ms) FROM usage_events WHERE id IN (SELECT value FROM json_each(?))`,
		string(encoded)).Scan(&fromMS, &toMS); err != nil {
		return fmt.Errorf("bound priced usage corrections: %w", err)
	}
	// The key expressions are the fold's own, so each correction lands on the row
	// its request was folded into.
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO temp._omc_usage_fold_15m (instance_id, bucket_start_ms, `+usageFactDimensions+`, `+strings.Join(usageFactMeasures, ", ")+`)
		SELECT instance_id, (timestamp_ms / ?1) * ?1, api_group_key, model, COALESCE(model_alias, ''),
		       auth_index, provider, auth_type, `+strings.Join(measures, ", ")+`
		FROM usage_events
		WHERE id IN (SELECT value FROM json_each(?2))
		GROUP BY instance_id, (timestamp_ms / ?1) * ?1, api_group_key, model, COALESCE(model_alias, ''),
		         auth_index, provider, auth_type`,
		QuarterHourBucketMS, string(encoded)); err != nil {
		return fmt.Errorf("stage priced usage corrections: %w", err)
	}
	if err := foldUsageBuffer(ctx, tx, fromMS.Int64, toMS.Int64); err != nil {
		return err
	}
	if err := resetClientUsageFoldBuffer(ctx, tx); err != nil {
		return err
	}
	defer func() { _, _ = tx.ExecContext(ctx, `DELETE FROM temp._omc_usage_client_fold_15m`) }()
	clientMeasures := make([]string, 0, len(usageClientFactMeasures))
	for _, measure := range usageClientFactMeasures {
		switch measure {
		case "cost_nanos":
			clientMeasures = append(clientMeasures, "SUM(cost_nanos)")
		case "priced_requests", "costed_requests":
			clientMeasures = append(clientMeasures, "COUNT(1)")
		default:
			clientMeasures = append(clientMeasures, "0")
		}
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO temp._omc_usage_client_fold_15m (instance_id, bucket_start_ms, `+usageClientFactDimensions+`, `+strings.Join(usageClientFactMeasures, ", ")+`)
		SELECT instance_id, (timestamp_ms / ?1) * ?1, api_group_key, model, COALESCE(model_alias, ''),
		       auth_index, provider, auth_type,
		       CASE WHEN client_agent = '' THEN 'unknown' ELSE client_agent END, client_prefix,
		       `+strings.Join(clientMeasures, ", ")+`
		FROM usage_events
		WHERE id IN (SELECT value FROM json_each(?2)) AND generate = 1
		GROUP BY instance_id, (timestamp_ms / ?1) * ?1, api_group_key, model, COALESCE(model_alias, ''),
		         auth_index, provider, auth_type,
		         CASE WHEN client_agent = '' THEN 'unknown' ELSE client_agent END, client_prefix`,
		QuarterHourBucketMS, string(encoded)); err != nil {
		return fmt.Errorf("stage priced client usage corrections: %w", err)
	}
	return foldClientUsageBuffer(ctx, tx)
}
