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

func TestCalendarRefreshFollowsBeijingYear(t *testing.T) {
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
