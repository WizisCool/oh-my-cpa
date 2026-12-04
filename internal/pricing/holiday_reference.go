package pricing

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/remotedata"
)

const chinaHolidaySource = "https://raw.githubusercontent.com/NateScarlet/holiday-cn/master/"
const ChinaHolidayRefreshInterval = 24 * time.Hour

var beijing = time.FixedZone("Beijing", 8*60*60)

type ChinaHolidayYear struct {
	Number  int
	OffDays []string // ISO Gregorian dates; weekend makeup workdays are not included.
}

// ChinaHolidayReference is a best-effort calendar for the live display only. The
// immutable, bundled calendar still governs saved price tiers and historical costs.
type ChinaHolidayReference struct {
	mu      sync.RWMutex
	notices map[int]ChinaHolidayYear // keyed by the source notice's year, whose dates may cross years.
}

func NewChinaHolidayReference() *ChinaHolidayReference {
	return &ChinaHolidayReference{notices: make(map[int]ChinaHolidayYear)}
}

// Available returns immutable calendar snapshots for this Beijing year and the next.
func (c *ChinaHolidayReference) Available(now time.Time) []ChinaHolidayYear {
	year := now.In(beijing).Year()
	c.mu.RLock()
	defer c.mu.RUnlock()
	var result []ChinaHolidayYear
	for _, number := range []int{year, year + 1} {
		if days := c.offDays(number); len(days) > 0 {
			result = append(result, ChinaHolidayYear{Number: number, OffDays: days})
		}
	}
	return result
}

// offDays resolves one civil year from its own notice when that exists, the bundled calendar when
// it does not, and every adjacent notice that published a date in that year. A New Year break can
// be announced by either side, so refreshing one notice must not discard the other's contribution.
func (c *ChinaHolidayReference) offDays(year int) []string {
	var days []string
	if notice, ok := c.notices[year]; ok {
		days = append(days, offDaysInYear(notice.OffDays, year)...)
		// A notice that carries only the next New Year break says nothing about this year's
		// coverage, so the bundled calendar remains the annual base.
		if len(days) == 0 {
			days = append(days, bundledChinaOffDays(year)...)
		}
	} else {
		days = append(days, bundledChinaOffDays(year)...)
	}
	// An adjacent notice can contribute a New Year date, but one date is not an annual calendar:
	// without this year's own notice or bundled fallback the frontend must keep reporting unknown.
	if len(days) == 0 {
		return nil
	}
	for noticeYear, notice := range c.notices {
		if noticeYear == year {
			continue
		}
		days = append(days, offDaysInYear(notice.OffDays, year)...)
	}
	slices.Sort(days)
	return slices.Compact(days)
}

func offDaysInYear(days []string, year int) []string {
	var result []string
	for _, day := range days {
		date, err := time.Parse(time.DateOnly, day)
		if err == nil && date.Year() == year {
			result = append(result, day)
		}
	}
	return result
}

func bundledChinaOffDays(year int) []string {
	var days []string
	first := civilYMD(year, 1, 1)
	last := civilYMD(year, 12, 31)
	for _, interval := range compiledHolidayCalendars[HolidayCalendarCN] {
		for day := max(first, interval.start); day <= min(last, interval.end); day = nextCivilYMD(day) {
			days = append(days, formatCivilYMD(day))
		}
	}
	return days
}

// Refresh runs off the request path. A future calendar might not have been announced yet.
func (c *ChinaHolidayReference) Refresh(ctx context.Context, transport http.RoundTripper, now time.Time) error {
	client := &http.Client{
		Transport: transport,
		Timeout:   10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	local := now.In(beijing)
	year := local.Year()
	err := c.refreshYear(ctx, client, year)
	if local.Month() == time.December && ctx.Err() == nil {
		_ = c.refreshYear(ctx, client, year+1)
	}
	return err
}

func (c *ChinaHolidayReference) refreshYear(ctx context.Context, client *http.Client, year int) error {
	body, err := remotedata.Fetch(ctx, client, fmt.Sprintf("%s%d.json", chinaHolidaySource, year), "oh-my-cpa", 64*1024)
	if err != nil {
		return err
	}
	data, err := decodeChinaHolidayYear(body, year)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.notices[year] = data
	c.mu.Unlock()
	return nil
}

func decodeChinaHolidayYear(body []byte, year int) (ChinaHolidayYear, error) {
	var payload struct {
		Year int
		Days []struct {
			Date     string
			IsOffDay *bool
		}
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ChinaHolidayYear{}, fmt.Errorf("decode holiday calendar: %w", err)
	}
	if payload.Year != year || len(payload.Days) == 0 {
		return ChinaHolidayYear{}, fmt.Errorf("missing holiday calendar for %d", year)
	}
	data := ChinaHolidayYear{Number: year}
	for _, day := range payload.Days {
		if _, err := time.Parse(time.DateOnly, day.Date); err != nil || day.IsOffDay == nil {
			return ChinaHolidayYear{}, fmt.Errorf("invalid holiday calendar entry for %d", year)
		}
		// The source can include dates on either side of a New Year break. Keep every off-day:
		// Available folds a notice's cross-year dates into the civil year they belong to.
		if *day.IsOffDay {
			data.OffDays = append(data.OffDays, day.Date)
		}
	}
	if len(data.OffDays) == 0 {
		return ChinaHolidayYear{}, fmt.Errorf("no holidays in calendar for %d", year)
	}
	return data, nil
}
