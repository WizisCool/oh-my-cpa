package api

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

// Insights windows.
//
// The Insights page answers two questions the dashboard's sliding presets cannot:
// "how did today go" and "how does that compare". A calendar window is a fact of the
// deployment's calendar - local midnight, the Monday a week starts on, the first of
// the month - so it is placed here, on the server's clock and in the OMC Time Zone,
// never in the browser.

// insightsRelativePresets slide with the clock, like the dashboard's.
var insightsRelativePresets = map[string]time.Duration{
	"24h": 24 * time.Hour,
	"7d":  7 * 24 * time.Hour,
	"30d": 30 * 24 * time.Hour,
	"90d": 90 * 24 * time.Hour,
}

// insightsCalendarPresets are civil units: the current one grows with the clock,
// the previous one is closed.
var insightsCalendarPresets = map[string]struct {
	unit     string
	previous int
}{
	"today": {"day", 0}, "yesterday": {"day", 1},
	"this_week": {"week", 0}, "last_week": {"week", 1},
	"this_month": {"month", 0}, "last_month": {"month", 1},
}

const insightsPresetMessage = "preset must be one of today, yesterday, this_week, last_week, this_month, last_month, 24h, 7d, 30d, 90d, all"

// insightsBucket is the granularity a read is drawn at. Month is folded from local
// days in Go: a month has no fixed width the SQL could divide by.
type insightsBucket string

const (
	insightsBucketHour  insightsBucket = "hour"
	insightsBucketDay   insightsBucket = "day"
	insightsBucketWeek  insightsBucket = "week"
	insightsBucketMonth insightsBucket = "month"
)

// insightsCoarser is the order an automatic granularity coarsens in when a read
// would carry too many rows.
var insightsCoarser = map[insightsBucket]insightsBucket{
	insightsBucketHour: insightsBucketDay, insightsBucketDay: insightsBucketWeek, insightsBucketWeek: insightsBucketMonth,
}

// maxInsightsHourSpan bounds hourly buckets: past two weeks an hourly bar is
// thinner than a pixel on the widest layout.
const maxInsightsHourSpan = 14 * 24 * time.Hour

const (
	insightsHourLimitCode    = "insights_bucket_hour_limit"
	insightsHourLimitMessage = "hour buckets cover at most 14 days"
)

func writeInsightsRangeError(writer http.ResponseWriter, message string) {
	if message == insightsHourLimitMessage {
		writeErrorCode(writer, http.StatusBadRequest, insightsHourLimitCode, message)
		return
	}
	writeError(writer, http.StatusBadRequest, message)
}

// insightsWindow is the window a read covers, as resolved.
type insightsWindow struct {
	Preset string `json:"preset"`
	FromMS int64  `json:"from"`
	// ToMS is inclusive, like the dashboard's.
	ToMS int64 `json:"to"`
	// OpenEnd marks a window whose end follows the clock: a sliding preset, the
	// current calendar unit, or an open custom range. Only those are polled.
	OpenEnd  bool           `json:"open_end"`
	Bucket   insightsBucket `json:"bucket"`
	Timezone string         `json:"timezone"`
	// Widened reports that request records behind the retention horizon could not
	// split an edge bucket, so the window read was widened to whole fact buckets.
	Widened bool `json:"widened"`
	// Clipped reports that a client filter started the read at the request-record
	// horizon: client attribution is kept only as long as the records.
	Clipped bool `json:"clipped"`
}

// insightsCompareWindow is the period a window is compared against.
type insightsCompareWindow struct {
	FromMS int64 `json:"from"`
	ToMS   int64 `json:"to"`
}

type insightsRange struct {
	window  insightsWindow
	compare *insightsCompareWindow
	// zone is the single resolved OMC timezone used for this range's bucket grid and cache keys.
	zone *time.Location
	// isAutoBucket lets an oversized read coarsen instead of failing.
	isAutoBucket bool
}

// civilDayStart returns the earliest instant on civil calendar date (year, month, day) in zone.
// When midnight does not exist due to a midnight spring-forward transition (e.g. America/Havana),
// Go's time.Date resolves 00:00 backwards onto the previous local day, so advance in 15-minute
// steps until the wall clock enters the target date.
func civilDayStart(year int, month time.Month, day int, zone *time.Location) time.Time {
	target := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	t := time.Date(target.Year(), target.Month(), target.Day(), 0, 0, 0, 0, zone)
	if local := t.In(zone); local.Year() != target.Year() || local.Month() != target.Month() || local.Day() != target.Day() {
		for minute := 15; minute <= 240; minute += 15 {
			candidate := t.Add(time.Duration(minute) * time.Minute)
			cl := candidate.In(zone)
			if cl.Year() == target.Year() && cl.Month() == target.Month() && cl.Day() == target.Day() {
				return candidate
			}
		}
		return time.Date(target.Year(), target.Month(), target.Day(), 1, 0, 0, 0, zone)
	}
	return t
}

// civilStart is the local start of the unit holding `at`, stepped back by `previous` units.
func civilStart(at time.Time, zone *time.Location, unit string, previous int) time.Time {
	local := at.In(zone)
	switch unit {
	case "day":
		return civilDayStart(local.Year(), local.Month(), local.Day()-previous, zone)
	case "week":
		sinceMonday := (int(local.Weekday()) + 6) % 7
		return civilDayStart(local.Year(), local.Month(), local.Day()-sinceMonday-7*previous, zone)
	default:
		monthStart := time.Date(local.Year(), local.Month()-time.Month(previous), 1, 0, 0, 0, 0, time.UTC)
		return civilDayStart(monthStart.Year(), monthStart.Month(), 1, zone)
	}
}

// resolveInsightsRange reads the window, its comparison and its granularity from a
// request. firstUsageMS places the all-time window and is only called for it.
func resolveInsightsRange(query url.Values, now time.Time, zone *time.Location, firstUsageMS func() (*int64, error)) (insightsRange, string, error) {
	preset := strings.ToLower(strings.TrimSpace(query.Get("preset")))
	rawFrom, rawTo := strings.TrimSpace(query.Get("from")), strings.TrimSpace(query.Get("to"))
	nowMS := now.UnixMilli()
	result := insightsRange{window: insightsWindow{Timezone: zone.String()}}
	window := &result.window

	switch {
	case rawFrom != "" || rawTo != "":
		if rawFrom == "" {
			return result, "from is required when to is set", nil
		}
		fromMS, err := parseMilli(rawFrom)
		if err != nil {
			return result, "from and to must be epoch milliseconds", nil
		}
		toMS := nowMS
		if rawTo != "" {
			if toMS, err = parseMilli(rawTo); err != nil {
				return result, "from and to must be epoch milliseconds", nil
			}
			toMS = min(toMS, nowMS)
		} else {
			window.OpenEnd = true
		}
		if fromMS >= toMS {
			return result, "from must be earlier than to", nil
		}
		if toMS-fromMS > maxDashboardWindow.Milliseconds() {
			return result, fmt.Sprintf("custom range must not exceed %s", maxDashboardWindow), nil
		}
		window.Preset, window.FromMS, window.ToMS = "custom", fromMS, toMS
		span := toMS - fromMS
		result.compare = &insightsCompareWindow{FromMS: fromMS - span - 1, ToMS: fromMS - 1}
	case preset == "all":
		fromMS := nowMS - dashboardAllFallback.Milliseconds()
		first, err := firstUsageMS()
		if err != nil {
			return result, "", err
		}
		if first != nil && *first < fromMS {
			fromMS = *first
		}
		*window = insightsWindow{Preset: preset, FromMS: fromMS, ToMS: nowMS, OpenEnd: true, Timezone: zone.String()}
	default:
		if preset == "" {
			preset = "7d"
		}
		if span, isRelative := insightsRelativePresets[preset]; isRelative {
			fromMS := nowMS - span.Milliseconds()
			*window = insightsWindow{Preset: preset, FromMS: fromMS, ToMS: nowMS, OpenEnd: true, Timezone: zone.String()}
			result.compare = &insightsCompareWindow{FromMS: fromMS - span.Milliseconds(), ToMS: fromMS - 1}
			break
		}
		calendar, isCalendar := insightsCalendarPresets[preset]
		if !isCalendar {
			return result, insightsPresetMessage, nil
		}
		start := civilStart(now, zone, calendar.unit, calendar.previous)
		window.Preset, window.FromMS = preset, start.UnixMilli()
		comparisonStart := civilStart(now, zone, calendar.unit, calendar.previous+1)
		if calendar.previous == 0 {
			// Running units compare against the complete previous calendar unit so the
			// robust average baseline represents the entire prior cycle rather than one
			// wall-clock slice of it.
			window.ToMS, window.OpenEnd = nowMS, true
			result.compare = &insightsCompareWindow{FromMS: comparisonStart.UnixMilli(), ToMS: start.UnixMilli() - 1}
		} else {
			window.ToMS = civilStart(now, zone, calendar.unit, calendar.previous-1).UnixMilli() - 1
			result.compare = &insightsCompareWindow{FromMS: comparisonStart.UnixMilli(), ToMS: window.FromMS - 1}
		}
	}

	span := time.Duration(window.ToMS-window.FromMS) * time.Millisecond
	switch bucket := insightsBucket(strings.ToLower(strings.TrimSpace(query.Get("bucket")))); bucket {
	case "", "auto":
		result.isAutoBucket = true
		switch {
		case span <= 2*24*time.Hour:
			window.Bucket = insightsBucketHour
		case span <= 92*24*time.Hour:
			window.Bucket = insightsBucketDay
		case span <= 400*24*time.Hour:
			window.Bucket = insightsBucketWeek
		default:
			window.Bucket = insightsBucketMonth
		}
	case insightsBucketHour:
		if span > maxInsightsHourSpan {
			return result, insightsHourLimitMessage, nil
		}
		window.Bucket = bucket
	case insightsBucketDay, insightsBucketWeek, insightsBucketMonth:
		window.Bucket = bucket
	default:
		return result, "bucket must be one of auto, hour, day, week, month", nil
	}
	return result, "", nil
}

// calendarUnit is the repository's unit for a bucket; months are read as days.
func (bucket insightsBucket) calendarUnit() repository.UsageCalendarUnit {
	switch bucket {
	case insightsBucketHour:
		return repository.UsageCalendarHour
	case insightsBucketWeek:
		return repository.UsageCalendarWeek
	default:
		return repository.UsageCalendarDay
	}
}

// bucketStart is the local start of the bucket holding an instant.
func (bucket insightsBucket) bucketStart(at time.Time, zone *time.Location) time.Time {
	local := at.In(zone)
	switch bucket {
	case insightsBucketHour:
		return time.Date(local.Year(), local.Month(), local.Day(), local.Hour(), 0, 0, 0, zone)
	case insightsBucketDay:
		return civilStart(at, zone, "day", 0)
	case insightsBucketWeek:
		return civilStart(at, zone, "week", 0)
	default:
		return civilStart(at, zone, "month", 0)
	}
}

// next is the start of the bucket after the one starting at `start`.
func (bucket insightsBucket) next(start time.Time, zone *time.Location) time.Time {
	local := start.In(zone)
	switch bucket {
	case insightsBucketHour:
		// Hours step on the wall clock, as the repository buckets them: a repeated
		// local hour is one bucket, and a skipped one resolves onto the hour after
		// it, which the next step must then pass.
		for hours := 1; ; hours++ {
			next := time.Date(local.Year(), local.Month(), local.Day(), local.Hour()+hours, 0, 0, 0, zone)
			if next.After(start) {
				return next
			}
		}
	case insightsBucketDay:
		next := civilDayStart(local.Year(), local.Month(), local.Day()+1, zone)
		if !next.After(start) {
			return start.Add(24 * time.Hour)
		}
		return next
	case insightsBucketWeek:
		next := civilDayStart(local.Year(), local.Month(), local.Day()+7, zone)
		if !next.After(start) {
			return start.Add(7 * 24 * time.Hour)
		}
		return next
	default:
		monthStart := time.Date(local.Year(), local.Month()+1, 1, 0, 0, 0, 0, time.UTC)
		next := civilDayStart(monthStart.Year(), monthStart.Month(), 1, zone)
		if !next.After(start) {
			return start.Add(28 * 24 * time.Hour)
		}
		return next
	}
}

// bucketStarts lists every bucket the window touches, so a series can be drawn
// zero-filled across quiet stretches.
func (bucket insightsBucket) bucketStarts(fromMS, toMS int64, zone *time.Location) []int64 {
	starts := []int64{}
	for at := bucket.bucketStart(time.UnixMilli(fromMS), zone); at.UnixMilli() <= toMS; {
		starts = append(starts, at.UnixMilli())
		next := bucket.next(at, zone)
		if !next.After(at) {
			break
		}
		at = next
	}
	return starts
}
