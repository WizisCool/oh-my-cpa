package pricing

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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
	mu    sync.RWMutex
	years map[int]ChinaHolidayYear
}

func NewChinaHolidayReference() *ChinaHolidayReference {
	return &ChinaHolidayReference{years: make(map[int]ChinaHolidayYear)}
}

// Available returns immutable calendar snapshots for this Beijing year and the next.
func (c *ChinaHolidayReference) Available(now time.Time) []ChinaHolidayYear {
	year := now.In(beijing).Year()
	c.mu.RLock()
	defer c.mu.RUnlock()
	var result []ChinaHolidayYear
	for _, number := range []int{year, year + 1} {
		if data, ok := c.years[number]; ok {
			result = append(result, data)
		} else if days := bundledChinaOffDays(number); len(days) > 0 {
			result = append(result, ChinaHolidayYear{Number: number, OffDays: days})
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
	c.years[year] = data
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
		date, err := time.Parse(time.DateOnly, day.Date)
		if err != nil || day.IsOffDay == nil {
			return ChinaHolidayYear{}, fmt.Errorf("invalid holiday calendar entry for %d", year)
		}
		// The source can include dates on either side of a New Year break.
		if *day.IsOffDay && date.Year() == year {
			data.OffDays = append(data.OffDays, day.Date)
		}
	}
	if len(data.OffDays) == 0 {
		return ChinaHolidayYear{}, fmt.Errorf("no holidays in calendar for %d", year)
	}
	return data, nil
}
