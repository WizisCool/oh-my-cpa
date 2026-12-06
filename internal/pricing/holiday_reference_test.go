package pricing

import (
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

type calendarTransport func(*http.Request) (*http.Response, error)

func (transport calendarTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestCalendarKeepsOffDaysFromAdjacentNoticeYears(t *testing.T) {
	t.Parallel()
	calendar := NewChinaHolidayReference()
	refresh := func(year int, body string) {
		t.Helper()
		client := &http.Client{Transport: calendarTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		if err := calendar.refreshYear(t.Context(), client, year); err != nil {
			t.Fatalf("refresh %d: %v", year, err)
		}
	}

	refresh(2018, `{"year":2018,"days":[{"date":"2018-01-01","isOffDay":true},{"date":"2019-01-01","isOffDay":true}]}`)
	refresh(2019, `{"year":2019,"days":[{"date":"2018-12-31","isOffDay":true},{"date":"2019-01-01","isOffDay":true}]}`)
	want := []ChinaHolidayYear{
		{Number: 2018, OffDays: []string{"2018-01-01", "2018-12-31"}},
		{Number: 2019, OffDays: []string{"2019-01-01"}},
	}
	now := time.Date(2018, time.June, 1, 0, 0, 0, 0, beijing)
	if got := calendar.Available(now); !reflect.DeepEqual(got, want) {
		t.Fatalf("adjacent notice dates were not folded into their civil years: %v", got)
	}

	// Refreshing the earlier notice must preserve the later notice's contribution to 2018.
	refresh(2018, `{"year":2018,"days":[{"date":"2018-01-01","isOffDay":true}]}`)
	if got := calendar.Available(now); !reflect.DeepEqual(got, want) {
		t.Fatalf("refreshing one notice discarded the adjacent contribution: %v", got)
	}
}

func TestCalendarFallsBackWhenANoticeHasNoOwnYearDates(t *testing.T) {
	t.Parallel()
	calendar := NewChinaHolidayReference()
	client := &http.Client{Transport: calendarTransport(func(*http.Request) (*http.Response, error) {
		body := `{"year":2027,"days":[{"date":"2028-01-01","isOffDay":true}]}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	if err := calendar.refreshYear(t.Context(), client, 2027); err != nil {
		t.Fatalf("refresh 2027: %v", err)
	}

	got := calendar.offDays(2027)
	want := bundledChinaOffDays(2027)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("an adjacent-only notice hid the bundled calendar: got %v want %v", got, want)
	}
}

func TestCalendarDoesNotPublishAnAdjacentDateAsACompleteYear(t *testing.T) {
	t.Parallel()
	calendar := NewChinaHolidayReference()
	client := &http.Client{Transport: calendarTransport(func(*http.Request) (*http.Response, error) {
		body := `{"year":2028,"days":[{"date":"2028-01-03","isOffDay":true},{"date":"2029-01-01","isOffDay":true}]}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	if err := calendar.refreshYear(t.Context(), client, 2028); err != nil {
		t.Fatalf("refresh 2028: %v", err)
	}

	now := time.Date(2028, time.June, 1, 0, 0, 0, 0, beijing)
	got := calendar.Available(now)
	want := []ChinaHolidayYear{{Number: 2028, OffDays: []string{"2028-01-03"}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("an adjacent date published an incomplete annual calendar: %v", got)
	}
}

func TestCalendarRefreshFollowsBeijingYear(t *testing.T) {
	t.Parallel()
	calendar := NewChinaHolidayReference()
	december := time.Date(2027, time.December, 31, 15, 59, 0, 0, time.UTC)
	january := december.Add(time.Minute)
	initial := calendar.Available(december)
	if len(initial) != 1 || initial[0].Number != 2027 || !slices.Contains(initial[0].OffDays, "2027-01-01") || slices.Contains(initial[0].OffDays, "2027-02-14") {
		t.Fatalf("expected bundled 2027 holidays, without makeup workdays: %+v", initial)
	}
	var paths []string
	isInvalid := false
	transport := calendarTransport(func(request *http.Request) (*http.Response, error) {
		paths = append(paths, request.URL.String())
		status, body := http.StatusNotFound, "not found"
		if request.URL.String() == chinaHolidaySource+"2028.json" {
			status, body = http.StatusOK, `{"year":2028,"days":[{"date":"2028-01-03","isOffDay":true}]}`
			if isInvalid {
				body = `{"year":2028,"days":[{"date":"2028-01-03"}]}`
			}
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	if err := calendar.Refresh(t.Context(), transport, december); err == nil {
		t.Fatal("expected current-year download failure")
	}
	if !slices.Equal(paths, []string{chinaHolidaySource + "2027.json", chinaHolidaySource + "2028.json"}) {
		t.Fatalf("December refresh did not prefetch the next year: %v", paths)
	}
	want := []ChinaHolidayYear{{Number: 2028, OffDays: []string{"2028-01-03"}}}
	if got := calendar.Available(january); !reflect.DeepEqual(got, want) {
		t.Fatalf("did not roll into prefetched data at Beijing midnight: %v", got)
	}
	paths = nil
	isInvalid = true
	if err := calendar.Refresh(t.Context(), transport, january); err == nil {
		t.Fatal("invalid data should be rejected")
	}
	if !slices.Equal(paths, []string{chinaHolidaySource + "2028.json"}) {
		t.Fatalf("January refresh requested the wrong year: %v", paths)
	}
	if got := calendar.Available(january); !reflect.DeepEqual(got, want) {
		t.Fatalf("failed refresh replaced the last valid data: %v", got)
	}
}

// A notice also lists the dates of the New Year break after its own year: 2019.json announces
// 2018-12-31, which 2018.json omits. Those dates still belong to the earlier calendar.
func TestCalendarKeepsDatesAnnouncedByTheNextNotice(t *testing.T) {
	t.Parallel()
	calendar := NewChinaHolidayReference()
	december := time.Date(2018, time.December, 31, 2, 0, 0, 0, time.UTC) // 10:00 in Beijing, inside the peak window
	transport := calendarTransport(func(request *http.Request) (*http.Response, error) {
		body, isPublished := map[string]string{
			chinaHolidaySource + "2018.json": `{"year":2018,"days":[{"date":"2018-12-30","isOffDay":true},{"date":"2019-01-01","isOffDay":true}]}`,
			chinaHolidaySource + "2019.json": `{"year":2019,"days":[{"date":"2018-12-31","isOffDay":true},{"date":"2019-01-01","isOffDay":true},{"date":"2019-02-04","isOffDay":true}]}`,
		}[request.URL.String()]
		if !isPublished {
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("not found"))}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	want := []ChinaHolidayYear{
		{Number: 2018, OffDays: []string{"2018-12-30", "2018-12-31"}},
		{Number: 2019, OffDays: []string{"2019-01-01", "2019-02-04"}},
	}
	if err := calendar.Refresh(t.Context(), transport, december); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if got := calendar.Available(december); !reflect.DeepEqual(got, want) {
		t.Fatalf("dropped a date announced by the next year's notice: %v", got)
	}
	// Refreshing the current year replaces only its own notice, so the carried-over date survives.
	if err := calendar.Refresh(t.Context(), transport, december.AddDate(0, 1, 0)); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if got := calendar.Available(december); !reflect.DeepEqual(got, want) {
		t.Fatalf("a current-year refresh dropped the carried-over date: %v", got)
	}
}
