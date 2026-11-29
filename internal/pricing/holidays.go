package pricing

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// HolidayCalendarCN excludes official Chinese statutory public holiday off-days
// published by the General Office of the State Council (notices 2024/12, 2025/7,
// and 2026/10). Weekend makeup workdays are intentionally excluded here: Saturday
// and Sunday remain ISO weekdays 6 and 7 so weekday schedules treat every weekend
// day as off-peak.
const HolidayCalendarCN = "cn"

// maxExcludeDatesPerTier bounds one tier's custom excluded date/range list.
const maxExcludeDatesPerTier = 64

// chinaHolidayRanges lists the official off-day intervals for HolidayCalendarCN.
// Keep this table in lockstep with web/src/types/pricingHolidays.ts (enforced
// by web/tests/logic/pricing-display.test.ts). Historical years are append-only
// so recomputing locked historical request costs remains deterministic.
var chinaHolidayRanges = []string{
	// 2025 (State Council General Office notice 2024/12)
	"2025-01-01",
	"2025-01-28..2025-02-04",
	"2025-04-04..2025-04-06",
	"2025-05-01..2025-05-05",
	"2025-05-31..2025-06-02",
	"2025-10-01..2025-10-08",
	// 2026 (State Council General Office notice 2025/7)
	"2026-01-01..2026-01-03",
	"2026-02-15..2026-02-23",
	"2026-04-04..2026-04-06",
	"2026-05-01..2026-05-05",
	"2026-06-19..2026-06-21",
	"2026-09-25..2026-09-27",
	"2026-10-01..2026-10-07",
	// 2027 (State Council General Office notice 2026/10)
	"2027-01-01..2027-01-03",
	"2027-02-05..2027-02-13",
	"2027-04-03..2027-04-05",
	"2027-05-01..2027-05-05",
	"2027-06-09",
	"2027-09-15",
	"2027-10-01..2027-10-07",
}

type civilDateRange struct {
	start int // YYYYMMDD
	end   int // YYYYMMDD, inclusive
}

var compiledHolidayCalendars = map[string][]civilDateRange{
	HolidayCalendarCN: mustCompileDateRanges(chinaHolidayRanges),
}

func mustCompileDateRanges(specs []string) []civilDateRange {
	compiled := make([]civilDateRange, 0, len(specs))
	for _, spec := range specs {
		parsed, ok := parseExcludeDateSpec(spec)
		if !ok {
			panic(fmt.Sprintf("pricing: invalid built-in holiday range %q", spec))
		}
		compiled = append(compiled, parsed)
	}
	return mergeCivilDateRanges(compiled)
}

// NormalizeHolidayCalendar is the canonical spelling stored for holiday_calendar.
func NormalizeHolidayCalendar(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

// IsValidHolidayCalendar reports whether value names a supported built-in
// offline holiday calendar.
func IsValidHolidayCalendar(value string) bool {
	_, ok := compiledHolidayCalendars[NormalizeHolidayCalendar(value)]
	return ok
}

func civilYMD(year, month, day int) int {
	return year*10000 + month*100 + day
}

func nextCivilYMD(ymd int) int {
	year := ymd / 10000
	month := time.Month((ymd / 100) % 100)
	day := ymd % 100
	next := time.Date(year, month, day+1, 0, 0, 0, 0, time.UTC)
	return civilYMD(next.Year(), int(next.Month()), next.Day())
}

func formatCivilYMD(ymd int) string {
	return fmt.Sprintf("%04d-%02d-%02d", ymd/10000, (ymd/100)%100, ymd%100)
}

func parseCivilDate(value string) (int, bool) {
	if len(value) != 10 || value[4] != '-' || value[7] != '-' {
		return 0, false
	}
	for _, index := range []int{0, 1, 2, 3, 5, 6, 8, 9} {
		if value[index] < '0' || value[index] > '9' {
			return 0, false
		}
	}
	parsed, err := time.Parse("2006-01-02", value)
	if err != nil {
		return 0, false
	}
	year := parsed.Year()
	if year < 1000 || year > 9999 {
		return 0, false
	}
	return civilYMD(year, int(parsed.Month()), parsed.Day()), true
}

func parseExcludeDateSpec(raw string) (civilDateRange, bool) {
	spec := strings.TrimSpace(raw)
	if spec == "" {
		return civilDateRange{}, false
	}
	if startText, endText, isRange := strings.Cut(spec, ".."); isRange {
		if strings.Contains(endText, "..") {
			return civilDateRange{}, false
		}
		start, ok := parseCivilDate(startText)
		if !ok {
			return civilDateRange{}, false
		}
		end, ok := parseCivilDate(endText)
		if !ok || start > end {
			return civilDateRange{}, false
		}
		return civilDateRange{start: start, end: end}, true
	}
	day, ok := parseCivilDate(spec)
	if !ok {
		return civilDateRange{}, false
	}
	return civilDateRange{start: day, end: day}, true
}

func mergeCivilDateRanges(ranges []civilDateRange) []civilDateRange {
	if len(ranges) <= 1 {
		return ranges
	}
	slices.SortFunc(ranges, func(a, b civilDateRange) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return a.end - b.end
	})
	merged := ranges[:1]
	for _, cur := range ranges[1:] {
		last := &merged[len(merged)-1]
		if cur.start <= nextCivilYMD(last.end) {
			if cur.end > last.end {
				last.end = cur.end
			}
			continue
		}
		merged = append(merged, cur)
	}
	return merged
}

func inCivilDateRanges(ymd int, ranges []civilDateRange) bool {
	for _, r := range ranges {
		if ymd < r.start {
			return false
		}
		if ymd <= r.end {
			return true
		}
	}
	return false
}

// canonicalWeekdays sorts and deduplicates ISO weekdays 1..7, collapsing a full
// seven-day week to nil so default all-day windows keep their exact prior
// tiers_json spelling. Invalid inputs (explicit empty slice, out-of-range days,
// oversized slices) are preserved untouched so ValidateTiers still rejects them.
func canonicalWeekdays(weekdays []int) []int {
	if weekdays == nil {
		return nil
	}
	if len(weekdays) == 0 {
		return []int{}
	}
	if len(weekdays) > 7 {
		return slices.Clone(weekdays)
	}
	for _, day := range weekdays {
		if day < 1 || day > 7 {
			return slices.Clone(weekdays)
		}
	}
	sorted := slices.Clone(weekdays)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	if len(sorted) == 7 {
		return nil
	}
	return sorted
}

// canonicalExcludeDates validates, sorts, and merges overlapping or adjacent
// civil-date exclusions so semantically identical sets serialize byte-identically.
// Invalid or oversized inputs are preserved so ValidateTiers rejects them.
func canonicalExcludeDates(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	if len(raw) > maxExcludeDatesPerTier {
		return slices.Clone(raw)
	}
	parsed := make([]civilDateRange, 0, len(raw))
	for _, entry := range raw {
		spec, ok := parseExcludeDateSpec(entry)
		if !ok {
			return slices.Clone(raw)
		}
		parsed = append(parsed, spec)
	}
	merged := mergeCivilDateRanges(parsed)
	out := make([]string, len(merged))
	for i, r := range merged {
		if r.start == r.end {
			out[i] = formatCivilYMD(r.start)
		} else {
			out[i] = formatCivilYMD(r.start) + ".." + formatCivilYMD(r.end)
		}
	}
	return out
}

func matchesWeekday(wd time.Weekday, weekdays []int) bool {
	if weekdays == nil {
		return true
	}
	if len(weekdays) == 0 {
		return false
	}
	iso := int(wd)
	if iso == 0 {
		iso = 7
	}
	return slices.Contains(weekdays, iso)
}

// excludeDatesAllow reports whether local's civil date is permitted by the
// tier's holiday calendar and custom exclude_dates. Unrecognized calendars or
// malformed stored specs fail closed (return false) rather than silently
// ignoring an exclusion rule.
func excludeDatesAllow(local time.Time, holidayCalendar string, excludeDates []string) bool {
	if holidayCalendar == "" && len(excludeDates) == 0 {
		return true
	}
	ymd := civilYMD(local.Year(), int(local.Month()), local.Day())
	if holidayCalendar != "" {
		ranges, ok := compiledHolidayCalendars[NormalizeHolidayCalendar(holidayCalendar)]
		if !ok {
			return false
		}
		if inCivilDateRanges(ymd, ranges) {
			return false
		}
	}
	for _, raw := range excludeDates {
		spec, ok := parseExcludeDateSpec(raw)
		if !ok {
			return false
		}
		if ymd >= spec.start && ymd <= spec.end {
			return false
		}
	}
	return true
}
