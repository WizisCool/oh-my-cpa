// Package pricing keeps the per-model USD price book and computes request costs.
// OpenRouter's public model list is the only automatic source. A price carries
// four rates per 1M tokens (prompt, completion, cache read, cache write), an
// optional list of tiers (service tiers, long-context thresholds and time-of-day
// windows)
// and one model multiplier; a channel multiplier per CPA provider is applied on
// top. A model without a price row is unpriced, never zero.
package pricing

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/timezone"
)

// ModelPrice is one price row. Source records who last wrote the rates; Mode is
// derived on read (custom for manual rows, linked when an operator pinned an
// OpenRouter model, auto otherwise) and is never stored.
type ModelPrice struct {
	Model            string      `json:"model"`
	Channel          string      `json:"channel,omitempty"`
	PromptPricePer1M float64     `json:"prompt_price_per_1m"`
	CompletionPer1M  float64     `json:"completion_price_per_1m"`
	CacheReadPer1M   float64     `json:"cache_read_price_per_1m"`
	CacheWritePer1M  float64     `json:"cache_write_price_per_1m"`
	PriceMultiplier  float64     `json:"price_multiplier"`
	Tiers            []PriceTier `json:"tiers"`
	Source           string      `json:"source"`
	UpstreamID       string      `json:"upstream_id"`
	EndpointProvider string      `json:"endpoint_provider,omitempty"`
	EndpointTag      string      `json:"endpoint_tag,omitempty"`
	MatchKind        string      `json:"match_kind"`
	Mode             string      `json:"mode,omitempty"`
	SyncedAtMS       int64       `json:"synced_at_ms"`
	UpdatedAtMS      int64       `json:"updated_at_ms"`
}

// Source values for ModelPrice. SourceModelsDev only survives on rows and price
// versions written before OpenRouter became the source: such rows stay priceable
// until a sync replaces them, and new writes can never carry it.
const (
	SourceManual     = "manual"
	SourceOpenRouter = "openrouter"
	SourceModelsDev  = "modelsdev"
)

// Price modes.
const (
	ModeAuto   = "auto"
	ModeLinked = "linked"
	ModeCustom = "custom"
)

// Match kinds, from most to least precise. MatchLinked marks a row whose
// upstream model an operator chose rather than one the matcher found.
const (
	MatchExact        = "exact"
	MatchCanonical    = "canonical"
	MatchNormalized   = "normalized"
	MatchDateStripped = "date_stripped"
	MatchAlias        = "alias"
	MatchLinked       = "linked"
)

// PriceTier is one conditional rate override. A tier applies when every
// condition it carries holds; rates it leaves nil inherit the base price.
//
// The window fields keep the names OpenRouter publishes them under, and a tier
// without a zone is stored exactly as before: the version trigger compares the
// stored text, so respelling existing windows would mint a version per price.
// TimeZone names the billing clock; empty means UTC. Weekdays may restrict
// a window or apply to whole days when the window is omitted.
//
// ServiceTiers limits a tier to requests billed on one of the named upstream
// service tiers (see BilledServiceTier). The list is explicit on purpose: which
// provider spellings share a rate, such as fast and priority, is the
// operator's statement about that provider, never a mapping built in here.
type PriceTier struct {
	ServiceTiers     []string `json:"service_tiers,omitempty" jsonschema:"Applies when the request was billed on one of these upstream service tiers, such as priority or fast; the response tier is used, and the requested tier when the response reports none"`
	MinPromptTokens  int64    `json:"min_prompt_tokens,omitempty" jsonschema:"Applies when the full prompt (cached tokens included) has at least this many tokens"`
	UTCStart         *int     `json:"utc_start,omitempty" jsonschema:"Window start as HHMM (830 is 08:30) on the time_zone clock; set with utc_end"`
	UTCEnd           *int     `json:"utc_end,omitempty" jsonschema:"Exclusive window end as HHMM on the time_zone clock; an end not after the start wraps past midnight"`
	TimeZone         string   `json:"time_zone,omitempty" jsonschema:"IANA billing zone for the schedule, such as Asia/Shanghai; omit for UTC"`
	Weekdays         []int    `json:"weekdays,omitempty" jsonschema:"ISO weekdays 1 (Mon) through 7 (Sun) on the time_zone clock; applies to whole days if utc_start and utc_end are omitted"`
	HolidayCalendar  string   `json:"holiday_calendar,omitempty" jsonschema:"Built-in offline public holiday calendar whose off-days are excluded on the time_zone clock (currently cn)"`
	ExcludeDates     []string `json:"exclude_dates,omitempty" jsonschema:"Excluded civil dates (YYYY-MM-DD) or inclusive ranges (YYYY-MM-DD..YYYY-MM-DD) on the time_zone clock"`
	PromptPricePer1M *float64 `json:"prompt_price_per_1m,omitempty" jsonschema:"USD per 1M tokens inside the tier; omit to inherit the base rate"`
	CompletionPer1M  *float64 `json:"completion_price_per_1m,omitempty"`
	CacheReadPer1M   *float64 `json:"cache_read_price_per_1m,omitempty"`
	CacheWritePer1M  *float64 `json:"cache_write_price_per_1m,omitempty"`
}

// HasWindow reports whether the tier is limited to a time-of-day window.
func (t PriceTier) HasWindow() bool { return t.UTCStart != nil && t.UTCEnd != nil }

// hasSchedule reports whether matching depends on the tier's billing clock.
func (t PriceTier) hasSchedule() bool { return t.HasWindow() || t.Weekdays != nil }

// HasServiceTiers reports whether the tier is limited to named service tiers.
func (t PriceTier) HasServiceTiers() bool { return len(t.ServiceTiers) > 0 }

// hasCondition reports whether the tier can be told apart from the base price.
func (t PriceTier) hasCondition() bool {
	return t.MinPromptTokens > 0 || t.hasSchedule() || t.HasServiceTiers()
}

// tierLocations caches loaded zones: the request lock selects a tier for every
// ingested request, and the embedded zone database is parsed on each load.
var tierLocations sync.Map

// billingLocation resolves the clock a tier's schedule is read on.
func (t PriceTier) billingLocation() (*time.Location, error) {
	if t.TimeZone == "" {
		return time.UTC, nil
	}
	if cached, ok := tierLocations.Load(t.TimeZone); ok {
		return cached.(*time.Location), nil
	}
	location, err := timezone.Load(t.TimeZone)
	if err != nil {
		return nil, err
	}
	tierLocations.Store(t.TimeZone, location)
	return location, nil
}

// DeriveMode names how a row is maintained. A legacy row is automatic: the next
// sync that finds an OpenRouter match replaces it.
func DeriveMode(source string, hasLink bool) string {
	switch {
	case source == SourceManual:
		return ModeCustom
	case hasLink:
		return ModeLinked
	default:
		return ModeAuto
	}
}

// ValidateRates checks everything the cost calculation depends on. It ignores the
// source on purpose: a price version written under a retired source must keep
// pricing late-arriving requests stamped inside its effective period.
func (p *ModelPrice) ValidateRates() error {
	p.Model = strings.TrimSpace(p.Model)
	if p.Model == "" || len(p.Model) > 512 {
		return errors.New("model is required (max 512 chars)")
	}
	for _, value := range []struct {
		name  string
		price float64
	}{
		{"prompt_price_per_1m", p.PromptPricePer1M},
		{"completion_price_per_1m", p.CompletionPer1M},
		{"cache_read_price_per_1m", p.CacheReadPer1M},
		{"cache_write_price_per_1m", p.CacheWritePer1M},
	} {
		if !isValidRate(value.price) {
			return fmt.Errorf("%s must be a non-negative number", value.name)
		}
	}
	if math.IsNaN(p.PriceMultiplier) || math.IsInf(p.PriceMultiplier, 0) || p.PriceMultiplier <= 0 {
		return errors.New("price_multiplier must be a positive number")
	}
	return ValidateTiers(p.Tiers)
}

// ValidateWrite is ValidateRates plus the rules a new write must satisfy: only
// the two live sources may be written.
func (p *ModelPrice) ValidateWrite() error {
	if err := p.ValidateRates(); err != nil {
		return err
	}
	switch p.Source {
	case SourceManual, SourceOpenRouter:
	default:
		return fmt.Errorf("unknown price source %q", p.Source)
	}
	if len(p.UpstreamID) > 256 {
		return errors.New("upstream_id is too long (max 256 chars)")
	}
	if len(p.EndpointProvider) > 128 {
		return errors.New("endpoint_provider is too long (max 128 chars)")
	}
	if len(p.EndpointTag) > 128 {
		return errors.New("endpoint_tag is too long (max 128 chars)")
	}
	switch p.MatchKind {
	case "", MatchExact, MatchCanonical, MatchNormalized, MatchDateStripped, MatchAlias, MatchLinked:
	default:
		return fmt.Errorf("unknown match kind %q", p.MatchKind)
	}
	return nil
}

// maxTiers bounds one price's override list. OpenRouter publishes at most two;
// the headroom is for service-tier lanes that each carry their own long-context
// steps.
const maxTiers = 16

// maxServiceTiersPerTier bounds one tier's service-tier list.
const maxServiceTiersPerTier = 8

// ValidateTiers rejects a tier that could never apply or that would poison
// every estimate it is selected for.
func ValidateTiers(tiers []PriceTier) error {
	if len(tiers) > maxTiers {
		return fmt.Errorf("at most %d tiers are allowed", maxTiers)
	}
	for i, tier := range tiers {
		if tier.MinPromptTokens < 0 {
			return fmt.Errorf("tier %d: min_prompt_tokens must be non-negative", i)
		}
		if (tier.UTCStart == nil) != (tier.UTCEnd == nil) {
			return fmt.Errorf("tier %d: utc_start and utc_end must be set together", i)
		}
		if tier.HasWindow() {
			if !isValidHHMM(*tier.UTCStart) || !isValidHHMM(*tier.UTCEnd) {
				return fmt.Errorf("tier %d: utc_start and utc_end must be HHMM between 0000 and 2359", i)
			}
			if *tier.UTCStart == *tier.UTCEnd {
				return fmt.Errorf("tier %d: an empty time window never applies", i)
			}
		}
		if tier.hasSchedule() {
			if _, err := tier.billingLocation(); err != nil {
				return fmt.Errorf("tier %d: time_zone must be an IANA time zone name such as Asia/Shanghai", i)
			}
			if tier.Weekdays != nil {
				if len(tier.Weekdays) == 0 || len(tier.Weekdays) > 7 {
					return fmt.Errorf("tier %d: weekdays must contain 1 to 7 ISO weekday numbers (1=Mon..7=Sun) or be omitted", i)
				}
				for _, day := range tier.Weekdays {
					if day < 1 || day > 7 {
						return fmt.Errorf("tier %d: weekdays must be ISO weekday numbers between 1 (Mon) and 7 (Sun)", i)
					}
				}
			}
			if tier.HolidayCalendar != "" && !IsValidHolidayCalendar(tier.HolidayCalendar) {
				return fmt.Errorf("tier %d: holiday_calendar %q is not supported (supported: %s)", i, tier.HolidayCalendar, HolidayCalendarCN)
			}
			if len(tier.ExcludeDates) > maxExcludeDatesPerTier {
				return fmt.Errorf("tier %d: at most %d exclude_dates entries are allowed", i, maxExcludeDatesPerTier)
			}
			for _, spec := range tier.ExcludeDates {
				if _, ok := parseExcludeDateSpec(spec); !ok {
					return fmt.Errorf("tier %d: exclude_dates entries must be YYYY-MM-DD or YYYY-MM-DD..YYYY-MM-DD", i)
				}
			}
		} else {
			if tier.TimeZone != "" {
				return fmt.Errorf("tier %d: time_zone needs weekdays or a time window", i)
			}
			if tier.HolidayCalendar != "" {
				return fmt.Errorf("tier %d: holiday_calendar needs weekdays or a time window", i)
			}
			if len(tier.ExcludeDates) > 0 {
				return fmt.Errorf("tier %d: exclude_dates needs weekdays or a time window", i)
			}
		}
		if len(tier.ServiceTiers) > maxServiceTiersPerTier {
			return fmt.Errorf("tier %d: at most %d service tiers are allowed", i, maxServiceTiersPerTier)
		}
		for _, name := range tier.ServiceTiers {
			if !isValidServiceTier(NormalizeServiceTier(name)) {
				return fmt.Errorf("tier %d: service tiers must be names such as priority or fast (letters, digits, '.', '_' or '-', at most 64)", i)
			}
		}
		if !tier.hasCondition() {
			return fmt.Errorf("tier %d: a tier needs service_tiers, min_prompt_tokens, weekdays or a time window", i)
		}
		for _, rate := range []*float64{tier.PromptPricePer1M, tier.CompletionPer1M, tier.CacheReadPer1M, tier.CacheWritePer1M} {
			if rate != nil && !isValidRate(*rate) {
				return fmt.Errorf("tier %d: rates must be non-negative numbers", i)
			}
		}
	}
	return nil
}

// ChannelMultiplier scales every request a CPA provider answered, on top of the
// model's own price: a relay that resells at 30% of list is 0.3.
type ChannelMultiplier struct {
	Channel     string  `json:"channel"`
	Multiplier  float64 `json:"multiplier"`
	Note        string  `json:"note"`
	UpdatedAtMS int64   `json:"updated_at_ms"`
}

// Validate bounds a channel write.
func (c *ChannelMultiplier) Validate() error {
	c.Channel = strings.TrimSpace(c.Channel)
	c.Note = strings.TrimSpace(c.Note)
	if c.Channel == "" || len(c.Channel) > 256 {
		return errors.New("channel is required (max 256 chars)")
	}
	if len(c.Note) > 512 {
		return errors.New("note is too long (max 512 chars)")
	}
	if math.IsNaN(c.Multiplier) || math.IsInf(c.Multiplier, 0) || c.Multiplier <= 0 || c.Multiplier > 100 {
		return errors.New("multiplier must be greater than 0 and at most 100")
	}
	return nil
}

func isValidRate(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0
}

func isValidHHMM(value int) bool {
	return value >= 0 && value <= 2359 && value%100 < 60
}

// CatalogProvider is model membership from the complete CPA discovery sweep.
// Display-name and icon overlays are resolved at read time by the facade.
type CatalogProvider struct {
	EndpointHost string   `json:"endpoint_host,omitempty"`
	ID           string   `json:"id"`
	Family       string   `json:"family"`
	Name         string   `json:"name"`
	Prefix       string   `json:"prefix,omitempty"`
	Channel      string   `json:"channel"`
	Priority     int      `json:"priority"`
	IsOAuth      bool     `json:"is_oauth"`
	Models       []string `json:"models"`
}

type ModelCatalogSnapshot struct {
	Models    map[string]string
	Providers []CatalogProvider
}

// ObservedPricingWindow matches the 30-day traffic window shown beside prices.
const ObservedPricingWindow = 30 * 24 * time.Hour

// ObservedModel summarizes real execution traffic observed for one model so
// runtime-selected variants not enumerated by CPA's static catalog can still be
// priced, shown in the book, scoped by channel, and kept synced while active.
type ObservedModel struct {
	Model          string
	HasUnpriced    bool
	HasRecentUsage bool
	Channels       []string
}
