package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/testkit"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
)

const providersDashboardPath = "/omc/api/v1/management/dashboard/providers"

func TestDashboardProvidersRequiresAuthentication(t *testing.T) {
	t.Parallel()
	_, baseURL, _ := startDashboardTestServer(t, nil)
	response, err := http.Get(baseURL + providersDashboardPath)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", response.StatusCode)
	}
}

// The fold canonicalises the labels CPA wrote into the identities the console displays.
//
// One gateway name can arrive in several spellings across a window, and the raw label is not the
// identity: a list that treated each spelling as its own row would report one provider twice, with
// the traffic split between them and each rate computed over part of the window. Blank labels are
// the query's own "unknown" bucket, and must fold with everything else rather than becoming a row.
func TestFoldProviderTrafficCanonicalisesLabels(t *testing.T) {
	t.Parallel()
	rows := []repository.UsageProviderBucketRow{
		// Same channel, three spellings: only one row may come out.
		{Provider: "openai-compatible-cline", Requests: 10, Failures: 1},
		{Provider: "cline", Requests: 4, Failures: 0},
		// The query has already collapsed blank labels into "unknown".
		{Provider: "unknown", Requests: 2, Failures: 2},
		// A genuinely different channel, so the assertion is not just "everything folds together".
		{Provider: "antigravity", Requests: 8, Failures: 0},
	}

	traffic, _ := foldProviderTraffic(rows)
	if len(traffic) != 3 {
		t.Fatalf("got %d providers, want 3: %#v", len(traffic), traffic)
	}

	var cline, antigravity, unknown *dashboardProviderTraffic
	for index := range traffic {
		switch traffic[index].ID {
		case "cline":
			cline = &traffic[index]
		case "antigravity":
			antigravity = &traffic[index]
		case "unknown":
			unknown = &traffic[index]
		}
	}

	if cline == nil || cline.Total != 14 || cline.Success != 13 || cline.Failure != 1 {
		t.Fatalf("the two cline spellings did not fold into one row: %#v", cline)
	}
	if cline.SuccessRate == nil || *cline.SuccessRate != float64(13)/float64(14)*100 {
		t.Fatalf("cline rate = %v, want the rate over the whole window", cline.SuccessRate)
	}
	if antigravity == nil || antigravity.Total != 8 {
		t.Fatalf("antigravity must stay its own row: %#v", antigravity)
	}
	if unknown == nil || unknown.Total != 2 || unknown.Success != 0 {
		t.Fatalf("the unknown bucket must be a row of its own: %#v", unknown)
	}
	if unknown.SuccessRate == nil || *unknown.SuccessRate != 0 {
		t.Fatalf("a fully failed window has a real rate of 0, not nil: %v", unknown.SuccessRate)
	}

	// Ranked by volume: a provider with more traffic leads, so the busiest channel is read first.
	for index := 1; index < len(traffic); index++ {
		if traffic[index-1].Total < traffic[index].Total {
			t.Fatalf("rows are not ranked by volume: %#v", traffic)
		}
	}
}

// A provider with no requests in the window has no rate, and must report null rather than zero.
//
// "0%" is a claim that traffic failed; a window with no traffic at all has no rate to report, and
// the console distinguishes the two - an absent rate reads neutral, a measured zero reads red. The
// fold is where that distinction is made, so it is asserted here rather than left to the client.
func TestFoldProviderTrafficReportsNoRateForAnEmptyRow(t *testing.T) {
	t.Parallel()
	traffic, _ := foldProviderTraffic([]repository.UsageProviderBucketRow{
		{Provider: "silent", Requests: 0, Failures: 0},
	})
	if len(traffic) != 1 {
		t.Fatalf("got %d providers, want 1", len(traffic))
	}
	if traffic[0].SuccessRate != nil {
		t.Fatalf("a provider with no requests must report no rate, got %v", *traffic[0].SuccessRate)
	}
	if traffic[0].Total != 0 {
		t.Fatalf("empty row total = %d, want 0", traffic[0].Total)
	}
}

// API-key traffic is credited by the key that served it, never by the family label.
//
// CPA labels a codex API-key request "codex", as it does a Codex OAuth request, so a provider
// list that joined on the label credited every codex API-key provider - one just created and
// never used included - with the OAuth channel's traffic.
func TestFoldProviderTrafficSeparatesAPIKeyTrafficByAuthIndex(t *testing.T) {
	t.Parallel()
	providers, credentials := foldProviderTraffic([]repository.UsageProviderBucketRow{
		{Provider: "codex", Requests: 7, Failures: 2},
		{Provider: "codex", CredentialIndex: "key-a", Requests: 3, Failures: 1},
		{Provider: "codex", CredentialIndex: "key-b", Requests: 1, Failures: 0},
	})
	if len(providers) != 1 || providers[0].ID != "codex" || providers[0].Total != 7 || providers[0].Failure != 2 {
		t.Fatalf("the codex label must carry only the traffic no API key answered: %#v", providers)
	}
	if len(credentials) != 2 ||
		!reflect.DeepEqual(credentials[0], dashboardCredentialTraffic{AuthIndex: "key-a", Total: 3, Failure: 1, Buckets: []dashboardTrafficBucket{{Total: 3, Failure: 1}}}) ||
		!reflect.DeepEqual(credentials[1], dashboardCredentialTraffic{AuthIndex: "key-b", Total: 1, Buckets: []dashboardTrafficBucket{{Total: 1}}}) {
		t.Fatalf("API-key traffic must be reported per auth index: %#v", credentials)
	}
}

func TestDashboardProvidersWindowAggregation(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)

	baseTime := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	toMS := baseTime.Add(10 * time.Minute).UnixMilli()
	events := []usage.Event{
		{
			InstanceID:  "default",
			EventKey:    "evt-1",
			Provider:    "codex",
			Model:       "gpt-4o",
			TimestampMS: baseTime.UnixMilli(),
			Failed:      false,
			TotalTokens: 100,
		},
		{
			InstanceID:  "default",
			EventKey:    "evt-2",
			Provider:    "codex",
			Model:       "gpt-4o",
			TimestampMS: baseTime.Add(time.Minute).UnixMilli(),
			Failed:      true,
			TotalTokens: 50,
		},
		{
			InstanceID:  "default",
			EventKey:    "evt-3",
			Provider:    "openai-compatible-cline",
			Model:       "claude-3-5-sonnet",
			TimestampMS: baseTime.Add(2 * time.Minute).UnixMilli(),
			Failed:      false,
			TotalTokens: 200,
		},
		{
			InstanceID:  "default",
			EventKey:    "evt-4",
			Provider:    "antigravity",
			Model:       "claude-3-5-sonnet",
			TimestampMS: baseTime.Add(3 * time.Minute).UnixMilli(),
			Failed:      false,
			TotalTokens: 150,
		},
		// Answered by an API key: credited to its auth index, not to the codex label.
		{
			InstanceID:  "default",
			EventKey:    "evt-5",
			Provider:    "codex",
			Model:       "gpt-4o",
			AuthType:    "apikey",
			AuthIndex:   "codex-key-1",
			TimestampMS: baseTime.Add(4 * time.Minute).UnixMilli(),
			Failed:      true,
			TotalTokens: 10,
		},
		// The dashboard window is inclusive at both ends. A request at the closing
		// instant belongs to the same totals as every other request in the window.
		{
			InstanceID:  "default",
			EventKey:    "evt-window-end",
			Provider:    "codex",
			Model:       "gpt-4o",
			TimestampMS: toMS,
			Failed:      true,
			TotalTokens: 25,
		},
		// Outside window
		{
			InstanceID:  "default",
			EventKey:    "evt-old",
			Provider:    "codex",
			Model:       "gpt-4o",
			TimestampMS: baseTime.Add(-2 * time.Hour).UnixMilli(),
			Failed:      false,
			TotalTokens: 500,
		},
	}

	if _, err := repo.InsertUsageEvents(context.Background(), events); err != nil {
		t.Fatal(err)
	}

	fromMS := baseTime.Add(-10 * time.Minute).UnixMilli()
	query := fmt.Sprintf("?from=%d&to=%d", fromMS, toMS)

	resp, body := getJSON(t, client, baseURL+providersDashboardPath+query)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
	}

	// The wire is one contract: the window, its activity grid, every row's totals and sparse
	// buckets, and the credentials split are reviewed together as one response.
	var actual any
	if err := json.Unmarshal(body, &actual); err != nil {
		t.Fatal(err)
	}
	testkit.Golden(t, "testdata/golden/dashboard-providers/window.golden.json", actual)
}
