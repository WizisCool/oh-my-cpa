package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/agent"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/operations"
	"github.com/oh-my-cpa/oh-my-cpa/internal/statecoord"
)

// routingFixtureCPA is a stand-in gateway holding one Claude key group, two OAuth
// credentials and the routing settings, and applying the writes the board makes
// so the read back after a plan reflects them.
type routingFixtureCPA struct {
	mu                 sync.Mutex
	strategy           string
	cooldownStatusCode *int64
	groups             []map[string]any
	files              []map[string]any
	// isDroppingFields makes the gateway accept a credential patch without
	// persisting it, the way an older CPA drops a field it does not know.
	isDroppingFields bool
	configWrites     []map[string]any
	fieldWrites      []map[string]any
}

func newRoutingFixtureCPA() *routingFixtureCPA {
	return &routingFixtureCPA{
		strategy: "round-robin",
		groups: []map[string]any{{
			"name":            "team",
			"x-operator-note": "keep me",
			"keys": []any{
				map[string]any{"api-key": "sk-a", "prefix": "team", "excluded-models": []any{"*-b"}},
				map[string]any{"api-key": "sk-b", "weight": float64(2), "models": []any{map[string]any{"name": "claude-up", "alias": "claude-pin"}}},
			},
		}},
		files: []map[string]any{
			{"name": "codex-a.json", "auth_index": "auth-a", "provider": "codex", "priority": float64(5), "weight": float64(3)},
			{"name": "codex-b.json", "auth_index": "auth-b", "provider": "codex"},
		},
	}
}

// groupsWithAuthIndex clones stored groups and injects CPA v8's runtime auth_index on each key.
func (f *routingFixtureCPA) groupsWithAuthIndex() []map[string]any {
	data, _ := json.Marshal(f.groups)
	var cloned []map[string]any
	_ = json.Unmarshal(data, &cloned)
	for _, group := range cloned {
		keys, _ := group["keys"].([]any)
		for _, raw := range keys {
			if key, ok := raw.(map[string]any); ok {
				if apiKey, ok := key["api-key"].(string); ok {
					key["auth_index"] = "key-" + apiKey
				}
			}
		}
	}
	return cloned
}

func (f *routingFixtureCPA) serve(writer http.ResponseWriter, request *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := request.URL.Path
	switch {
	case request.Method == http.MethodGet && path == "/v8/management/config":
		routing := map[string]any{"strategy": f.strategy}
		if f.cooldownStatusCode != nil {
			routing["cooldown"] = map[string]any{"status-code": *f.cooldownStatusCode}
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{"routing": routing})
	case request.Method == http.MethodGet && path == "/v8/management/config/api-keys/claude":
		_ = json.NewEncoder(writer).Encode(f.groupsWithAuthIndex())
	case request.Method == http.MethodGet && strings.HasPrefix(path, "/v8/management/config/api-keys/"):
		_, _ = writer.Write([]byte(`[]`))
	case request.Method == http.MethodPatch && path == "/v8/management/config":
		var body map[string]any
		_ = json.NewDecoder(request.Body).Decode(&body)
		f.configWrites = append(f.configWrites, body)
		if routing, ok := body["routing"].(map[string]any); ok {
			if strategy, ok := routing["strategy"].(string); ok {
				f.strategy = strategy
			}
			if cooldown, ok := routing["cooldown"].(map[string]any); ok {
				if rawCode, ok := cooldown["status-code"].(float64); ok {
					code := int64(rawCode)
					f.cooldownStatusCode = &code
				}
			}
		}
		if apiKeys, ok := body["api-keys"].(map[string]any); ok {
			if raw, ok := apiKeys["claude"].([]any); ok {
				f.groups = nil
				for _, group := range raw {
					f.groups = append(f.groups, group.(map[string]any))
				}
			}
		}
		writer.WriteHeader(http.StatusOK)
	case request.Method == http.MethodGet && path == "/v8/management/routing/model-definitions/claude":
		_, _ = writer.Write([]byte(`{"models":[{"id":"claude-a"},{"id":"claude-b"}]}`))
	case request.Method == http.MethodGet && path == "/v8/management/credentials/models":
		if request.URL.Query().Get("name") != "codex-a.json" {
			writer.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = writer.Write([]byte(`{"models":[{"id":"gpt-x"},{"id":"gpt-x"}]}`))
	case request.Method == http.MethodGet && path == "/v8/management/credentials":
		_ = json.NewEncoder(writer).Encode(map[string]any{"files": f.files})
	case request.Method == http.MethodPatch && path == "/v8/management/credentials/fields":
		var body map[string]any
		_ = json.NewDecoder(request.Body).Decode(&body)
		f.fieldWrites = append(f.fieldWrites, body)
		if !f.isDroppingFields {
			for _, file := range f.files {
				if file["name"] != body["name"] {
					continue
				}
				for _, field := range []string{"priority", "weight"} {
					if value, ok := body[field]; ok {
						if value == nil {
							delete(file, field)
						} else {
							file[field] = value
						}
					}
				}
			}
		}
		_, _ = writer.Write([]byte(`{"status":"ok"}`))
	default:
		writer.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(writer, `{"error":"not_found"}`)
	}
}

type routingBoardReply struct {
	Revision string `json:"revision"`
	Settings struct {
		Strategy           string `json:"strategy"`
		CooldownStatusCode int64  `json:"cooldown_status_code"`
	} `json:"settings"`
	Members []struct {
		Key      string `json:"key"`
		Priority int    `json:"priority"`
		Weights  []struct {
			Weight *int64 `json:"weight"`
		} `json:"weights"`
	} `json:"members"`
}

type routingOutcomeReply struct {
	IsComplete bool `json:"is_complete"`
	Results    []struct {
		Key    string `json:"key"`
		Status string `json:"status"`
		Code   string `json:"code"`
	} `json:"results"`
	Board *routingBoardReply `json:"board"`
}

func readRoutingBoardReply(t *testing.T, client *http.Client, baseURL string) routingBoardReply {
	t.Helper()
	response, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/routing")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("board status = %d body %s", response.StatusCode, payload)
	}
	var board routingBoardReply
	if err := json.Unmarshal(payload, &board); err != nil {
		t.Fatal(err)
	}
	return board
}

func TestRoutingBoardPreservesCredentialOAuthPortalIdentity(t *testing.T) {
	t.Parallel()
	fixture := newRoutingFixtureCPA()
	fixture.files = []map[string]any{
		{"name": "qoder-global.json", "provider": "qoder", "oauth_provider": "Qoder"},
		{"name": "qoder-cn.json", "provider": "qoder", "oauth_provider": " Qoder-CN "},
		{"name": "qoder-legacy.json", "provider": "qoder"},
		{"name": "qoder-invalid.json", "provider": "qoder", "oauth_provider": "bad/portal"},
	}
	client, baseURL, _ := startDashboardTestServer(t, fixture.serve)
	response, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/routing")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("board status = %d body %s", response.StatusCode, payload)
	}
	var board struct {
		Members []map[string]any `json:"members"`
	}
	if err := json.Unmarshal(payload, &board); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"qoder-global.json": "qoder", "qoder-cn.json": "qoder-cn"}
	for _, member := range board.Members {
		id, _ := member["id"].(string)
		portal, hasPortal := member["oauth_provider"]
		if expected, ok := want[id]; ok {
			if member["family"] != "qoder" || portal != expected {
				t.Fatalf("credential %q lost its family or portal: %+v", id, member)
			}
			delete(want, id)
		} else if hasPortal {
			t.Fatalf("member %q must omit an absent or invalid portal: %+v", id, member)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing credentials: %v", want)
	}
}

func patchRoutingPlan(t *testing.T, client *http.Client, baseURL string, plan map[string]any) (*http.Response, []byte) {
	t.Helper()
	body, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	return doJSON(t, client, http.MethodPatch, baseURL+"/omc/api/v1/management/routing", string(body))
}

func effectiveKeyPriority(group, key map[string]any) float64 {
	if value, ok := key["priority"].(float64); ok {
		return value
	}
	value, _ := group["priority"].(float64)
	return value
}

// A plan moves provider keys and changes settings in one backed-up config write
// that keeps every field it did not name, then patches each credential in turn.
func TestRoutingPlanAppliesAsOneConfigWriteAndVerifiedCredentialPatches(t *testing.T) {
	t.Parallel()
	fixture := newRoutingFixtureCPA()
	client, baseURL, repo := startDashboardTestServer(t, fixture.serve)

	board := readRoutingBoardReply(t, client, baseURL)
	if len(board.Members) != 4 || board.Settings.Strategy != "round-robin" {
		t.Fatalf("board = %+v", board)
	}
	response, payload := patchRoutingPlan(t, client, baseURL, map[string]any{
		"revision": board.Revision,
		"settings": map[string]any{"strategy": "ff"},
		"members": []any{
			map[string]any{"key": "provider:claude-0", "priority": 10},
			// Unchanged values write nothing for this member.
			map[string]any{"key": "provider:claude-1", "priority": 0, "weights": []any{map[string]any{"index": 0, "weight": 2}}},
			map[string]any{"key": "credential:codex-a.json", "weights": []any{map[string]any{"index": 0, "weight": nil}}},
			map[string]any{"key": "credential:codex-b.json", "priority": 7},
		},
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("plan status = %d body %s", response.StatusCode, payload)
	}
	var outcome routingOutcomeReply
	if err := json.Unmarshal(payload, &outcome); err != nil {
		t.Fatal(err)
	}
	if !outcome.IsComplete || len(outcome.Results) != 4 || outcome.Board == nil || outcome.Board.Settings.Strategy != "fill-first" {
		t.Fatalf("outcome = %s", payload)
	}
	for _, result := range outcome.Results {
		if result.Status != "applied" {
			t.Fatalf("result %+v in %s", result, payload)
		}
	}

	if len(fixture.configWrites) != 1 {
		t.Fatalf("config writes = %d, want one change set", len(fixture.configWrites))
	}
	groups := fixture.groups
	if len(groups) == 0 || groups[0]["x-operator-note"] != "keep me" {
		t.Fatalf("written groups lost an unnamed field: %+v", groups)
	}
	priorities := map[string]float64{}
	weights := map[string]any{}
	for _, group := range groups {
		for _, raw := range group["keys"].([]any) {
			key := raw.(map[string]any)
			priorities[key["api-key"].(string)] = effectiveKeyPriority(group, key)
			weights[key["api-key"].(string)] = key["weight"]
		}
	}
	if priorities["sk-a"] != 10 || priorities["sk-b"] != 0 || weights["sk-b"] != float64(2) {
		t.Fatalf("written keys: priorities %v weights %v", priorities, weights)
	}

	if len(fixture.fieldWrites) != 2 {
		t.Fatalf("credential writes = %+v", fixture.fieldWrites)
	}
	if first := fixture.fieldWrites[0]; first["name"] != "codex-a.json" || first["weight"] != nil || len(first) != 2 {
		t.Fatalf("first credential write = %+v", first)
	}
	if second := fixture.fieldWrites[1]; second["name"] != "codex-b.json" || second["priority"] != float64(7) {
		t.Fatalf("second credential write = %+v", second)
	}

	_, backups := getJSON(t, client, baseURL+"/omc/api/v1/management/config/backups")
	if !strings.Contains(string(backups), `"reason":"routing_plan"`) {
		t.Fatalf("backups = %s", backups)
	}
	events, err := repo.ListAuditEvents(t.Context(), 20)
	if err != nil {
		t.Fatal(err)
	}
	results := []string{}
	for _, event := range events {
		if event.Action == "routing.apply" {
			results = append(results, event.Result)
		}
	}
	if strings.Join(results, ",") != "success,attempt" && strings.Join(results, ",") != "attempt,success" {
		t.Fatalf("routing audit = %v", results)
	}
}

// A plan quoting a board that has since changed, or one whose audit cannot be
// recorded, writes nothing at all.
func TestRoutingPlanRefusesStaleRevisionAndUnauditedWrite(t *testing.T) {
	t.Parallel()
	fixture := newRoutingFixtureCPA()
	client, baseURL, repo := startDashboardTestServer(t, fixture.serve)
	board := readRoutingBoardReply(t, client, baseURL)

	response, payload := patchRoutingPlan(t, client, baseURL, map[string]any{
		"revision": strings.Repeat("0", 64),
		"members":  []any{map[string]any{"key": "provider:claude-0", "priority": 10}},
	})
	if response.StatusCode != http.StatusConflict || !strings.Contains(string(payload), `"routing_conflict"`) {
		t.Fatalf("stale plan = %d body %s", response.StatusCode, payload)
	}

	response, payload = patchRoutingPlan(t, client, baseURL, map[string]any{
		"revision": board.Revision,
		"members":  []any{map[string]any{"key": "provider:claude-0", "priority": 0}},
	})
	if response.StatusCode != http.StatusBadRequest || !strings.Contains(string(payload), `"routing_no_changes"`) {
		t.Fatalf("no-op plan = %d body %s", response.StatusCode, payload)
	}

	if _, err := repo.SQL().Exec("DROP TABLE audit_events"); err != nil {
		t.Fatal(err)
	}
	response, payload = patchRoutingPlan(t, client, baseURL, map[string]any{
		"revision": board.Revision,
		"members":  []any{map[string]any{"key": "credential:codex-b.json", "priority": 4}},
	})
	if response.StatusCode != http.StatusInternalServerError {
		t.Fatalf("unaudited plan = %d body %s", response.StatusCode, payload)
	}
	if len(fixture.configWrites) != 0 || len(fixture.fieldWrites) != 0 {
		t.Fatalf("refused plans wrote: config %d credentials %d", len(fixture.configWrites), len(fixture.fieldWrites))
	}
}

// A credential write the gateway accepts but does not persist is reported as
// uncertain, and the credentials after it are not attempted.
func TestRoutingPlanReportsUnverifiedCredentialAndStops(t *testing.T) {
	t.Parallel()
	fixture := newRoutingFixtureCPA()
	fixture.isDroppingFields = true
	client, baseURL, _ := startDashboardTestServer(t, fixture.serve)
	board := readRoutingBoardReply(t, client, baseURL)

	response, payload := patchRoutingPlan(t, client, baseURL, map[string]any{
		"revision": board.Revision,
		"members": []any{
			map[string]any{"key": "credential:codex-a.json", "priority": 9},
			map[string]any{"key": "credential:codex-b.json", "priority": 8},
		},
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("plan status = %d body %s", response.StatusCode, payload)
	}
	var outcome routingOutcomeReply
	if err := json.Unmarshal(payload, &outcome); err != nil {
		t.Fatal(err)
	}
	if outcome.IsComplete || len(outcome.Results) != 2 ||
		outcome.Results[0].Status != "uncertain" || outcome.Results[0].Code != "not_verified" ||
		outcome.Results[1].Key != "credential:codex-b.json" || outcome.Results[1].Status != "not_attempted" {
		t.Fatalf("outcome = %s", payload)
	}
	if len(fixture.fieldWrites) != 1 || len(fixture.configWrites) != 0 {
		t.Fatalf("writes: credentials %d config %d", len(fixture.fieldWrites), len(fixture.configWrites))
	}
}

// The model lens reads what each member can be asked for: a key's own models or
// its family's built-in list, minus exclusions, under its prefix; a credential's
// registered models; and a credential that cannot be read is unknown, not empty.
func TestRoutingModelsNamesEachMembersCallableModels(t *testing.T) {
	t.Parallel()
	fixture := newRoutingFixtureCPA()
	for index := 0; index < 2000; index++ {
		fixture.files = append(fixture.files, map[string]any{
			"name": fmt.Sprintf("inline-%04d.json", index), "provider": "codex",
			"models": []map[string]any{{"id": "gpt-x"}},
		})
	}
	fixture.files = append(fixture.files, map[string]any{"name": "disabled.json", "disabled": true})
	client, baseURL, _ := startDashboardTestServer(t, fixture.serve)

	response, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/routing/models")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("models status = %d body %s", response.StatusCode, payload)
	}
	var models struct {
		Models  map[string][]string `json:"models"`
		Unknown []string            `json:"unknown"`
	}
	if err := json.Unmarshal(payload, &models); err != nil {
		t.Fatal(err)
	}
	expected := map[string]string{
		"provider:claude-0":           "claude-a,team/claude-a",
		"provider:claude-1":           "claude-pin",
		"credential:codex-a.json":     "gpt-x",
		"credential:inline-0000.json": "gpt-x",
		"credential:inline-1999.json": "gpt-x",
		"credential:disabled.json":    "",
	}
	for key, want := range expected {
		if got := strings.Join(models.Models[key], ","); got != want {
			t.Fatalf("%s = %q, want %q (body %s)", key, got, want, payload)
		}
	}
	if len(models.Models) != 2004 {
		t.Fatalf("model entries = %d, want every known provider and credential", len(models.Models))
	}
	if strings.Join(models.Unknown, ",") != "credential:codex-b.json" {
		t.Fatalf("unknown = %v", models.Unknown)
	}
}

func TestRoutingModelsRefusesUnreadableSources(t *testing.T) {
	t.Parallel()
	for _, endpoint := range []string{
		"/v8/management/config/api-keys/claude",
		"/v8/management/config/api-keys/openai-compatibility",
		"/v8/management/credentials",
	} {
		t.Run(endpoint, func(t *testing.T) {
			fixture := newRoutingFixtureCPA()
			client, baseURL, _ := startDashboardTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
				if request.URL.Path == endpoint {
					writer.WriteHeader(http.StatusBadGateway)
					return
				}
				fixture.serve(writer, request)
			})
			response, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/routing/models")
			if response.StatusCode != http.StatusBadGateway || !strings.Contains(string(payload), `"code":"cpa_unavailable"`) {
				t.Fatalf("unreadable source = %d %s; want an explicit source failure", response.StatusCode, payload)
			}
		})
	}
}

func TestPatchRoutingBodyLimitAcceptsBetween1MiBAnd2MiBAndRejectsAbove2MiB(t *testing.T) {
	t.Parallel()
	fixture := newRoutingFixtureCPA()
	client, baseURL, _ := startDashboardTestServer(t, fixture.serve)

	board := readRoutingBoardReply(t, client, baseURL)
	basePlan, err := json.Marshal(map[string]any{
		"revision": board.Revision,
		"settings": map[string]any{"strategy": "fill-first"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// A valid PATCH body between 1 MiB and 2 MiB exceeds the old 1 MiB cap and
	// must be decoded and applied under managementRoutingBodyLimit (2 MiB).
	paddedPlan := string(basePlan[:len(basePlan)-1]) + strings.Repeat(" ", 1200*1024) + "}"
	if len(paddedPlan) <= 1024*1024 || len(paddedPlan) >= managementRoutingBodyLimit {
		t.Fatalf("expected padded plan between 1 MiB and 2 MiB, got %d bytes", len(paddedPlan))
	}
	response, payload := doJSON(t, client, http.MethodPatch, baseURL+"/omc/api/v1/management/routing", paddedPlan)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("1.2 MiB routing plan status = %d body %s, want 200", response.StatusCode, payload)
	}
	var outcome routingOutcomeReply
	if err := json.Unmarshal(payload, &outcome); err != nil {
		t.Fatal(err)
	}
	if !outcome.IsComplete || outcome.Board == nil || outcome.Board.Settings.Strategy != "fill-first" {
		t.Fatalf("routing plan was not applied: %s", payload)
	}

	// A body exceeding managementRoutingBodyLimit (2 MiB) returns 413 request_too_large.
	response, payload = patchRoutingPlan(t, client, baseURL, map[string]any{
		"revision": strings.Repeat("r", managementRoutingBodyLimit+64),
	})
	if response.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(string(payload), requestTooLargeCode) {
		t.Fatalf("oversized routing plan status = %d body %s, want 413 request_too_large", response.StatusCode, payload)
	}
}

func TestDeleteRoutingSessionAffinity(t *testing.T) {
	t.Parallel()
	t.Run("success_and_validation_and_error_mapping", func(t *testing.T) {
		var mode string
		var seenQuery string
		client, baseURL, _ := startDashboardTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
			if request.URL.Path == "/v8/management/config/config-version" {
				_, _ = writer.Write([]byte("8"))
				return
			}
			if request.Method == http.MethodDelete && request.URL.Path == "/v8/management/routing/session-affinity" {
				seenQuery = request.URL.RawQuery
				writer.Header().Set("Content-Type", "application/json")
				switch mode {
				case "session":
					_, _ = writer.Write([]byte(`{"status":"ok","session_id":"sess-9","removed":1,"cache_removed":1,"lcp_removed":0,"active":true}`))
				case "credential":
					_, _ = writer.Write([]byte(`{"status":"ok","auth_index":"idx-a","removed":4,"cache_removed":2,"lcp_removed":2,"active":true}`))
				case "inactive":
					_, _ = writer.Write([]byte(`{"status":"ok","auth_index":"idx-a","removed":0,"cache_removed":0,"lcp_removed":0,"active":false}`))
				case "not_found":
					writer.WriteHeader(http.StatusNotFound)
					_, _ = writer.Write([]byte(`{"error":"auth not found"}`))
				case "unsupported":
					writer.WriteHeader(http.StatusNotFound)
					_, _ = writer.Write([]byte("404 page not found"))
				}
				return
			}
			writer.WriteHeader(http.StatusNotFound)
		})

		// Validation: empty or mutually exclusive selectors are refused with 400.
		for _, query := range []string{"", "?session_id=s1&auth_index=a1", "?session_id=s1&name=a.json"} {
			resp, payload := doJSON(t, client, http.MethodDelete, baseURL+"/omc/api/v1/management/routing/session-affinity"+query, "")
			if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(payload), `"code":"invalid_parameters"`) {
				t.Fatalf("query %q: got %d %s, want 400 invalid_parameters", query, resp.StatusCode, payload)
			}
		}

		// Single session release.
		mode = "session"
		resp, payload := doJSON(t, client, http.MethodDelete, baseURL+"/omc/api/v1/management/routing/session-affinity?session_id=sess-9", "")
		if resp.StatusCode != http.StatusOK || seenQuery != "session_id=sess-9" {
			t.Fatalf("session release = %d %s (query=%q)", resp.StatusCode, payload, seenQuery)
		}
		var dto SessionAffinityReleaseResponseDTO
		if err := json.Unmarshal(payload, &dto); err != nil {
			t.Fatal(err)
		}
		if dto.Status != "ok" || dto.SessionID != "sess-9" || dto.Removed != 1 || dto.CacheRemoved != 1 || !dto.Active {
			t.Fatalf("session dto = %+v", dto)
		}

		// Credential release.
		mode = "credential"
		resp, payload = doJSON(t, client, http.MethodDelete, baseURL+"/omc/api/v1/management/routing/session-affinity?auth_index=idx-a&name=codex-a.json", "")
		if resp.StatusCode != http.StatusOK || seenQuery != "auth_index=idx-a&name=codex-a.json" {
			t.Fatalf("credential release = %d %s (query=%q)", resp.StatusCode, payload, seenQuery)
		}
		if err := json.Unmarshal(payload, &dto); err != nil {
			t.Fatal(err)
		}
		if dto.AuthIndex != "idx-a" || dto.Removed != 4 || dto.LCPRemoved != 2 || !dto.Active {
			t.Fatalf("credential dto = %+v", dto)
		}

		// Inactive affinity returns 200 with active=false, removed=0.
		mode = "inactive"
		resp, payload = doJSON(t, client, http.MethodDelete, baseURL+"/omc/api/v1/management/routing/session-affinity?auth_index=idx-a", "")
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(payload), `"active":false`) {
			t.Fatalf("inactive = %d %s", resp.StatusCode, payload)
		}

		// Unknown credential maps to 404 credential_not_found.
		mode = "not_found"
		resp, payload = doJSON(t, client, http.MethodDelete, baseURL+"/omc/api/v1/management/routing/session-affinity?auth_index=missing", "")
		if resp.StatusCode != http.StatusNotFound || !strings.Contains(string(payload), sessionAffinityCredentialNotFoundCode) {
			t.Fatalf("not found = %d %s", resp.StatusCode, payload)
		}

		// Older CPA predating the v8 route maps to 501 session_affinity_release_unsupported.
		mode = "unsupported"
		resp, payload = doJSON(t, client, http.MethodDelete, baseURL+"/omc/api/v1/management/routing/session-affinity?auth_index=idx-a", "")
		if resp.StatusCode != http.StatusNotImplemented || !strings.Contains(string(payload), sessionAffinityUnsupportedCode) {
			t.Fatalf("unsupported = %d %s", resp.StatusCode, payload)
		}
	})

	t.Run("agent_wiring_preserves_capability_unavailable_on_older_cpa", func(t *testing.T) {
		oldCPA := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if request.URL.Path == "/v8/management/config/config-version" {
				_, _ = writer.Write([]byte("8"))
				return
			}
			writer.WriteHeader(http.StatusNotFound)
			_, _ = writer.Write([]byte("404 page not found"))
		}))
		defer oldCPA.Close()

		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		instance, err := fixture.handler.repo.GetInstance(ctx, defaultInstanceID())
		if err != nil {
			t.Fatal(err)
		}
		instance.BaseURL = oldCPA.URL
		if err := fixture.handler.repo.UpsertInstance(ctx, instance); err != nil {
			t.Fatal(err)
		}
		if err := fixture.handler.ensureAgent(); err != nil {
			t.Fatal(err)
		}
		res, err := fixture.handler.agent.executor.Invoke(ctx, agent.PRINCIPAL, "routing_mutate", json.RawMessage(`{"action":"release_session_affinity","release":{"session_id":"sess-old"}}`), "")
		if err != nil || res.Status != "pending" || res.OperationID == "" {
			t.Fatalf("prepare: res=%+v err=%v", res, err)
		}
		op, err := fixture.handler.agent.executor.Decide(ctx, agent.PRINCIPAL, res.OperationID, true, "")
		if err != nil || op.Result.Status != "error" || op.Result.Code != "capability_unavailable" {
			t.Fatalf("older CPA refusal = %+v (err=%v), want definite error capability_unavailable", op.Result, err)
		}
	})

	t.Run("fail_closed_when_audit_fails", func(t *testing.T) {
		h := &Handler{}
		_, err := h.releaseSessionAffinity(
			context.Background(),
			nil,
			management.SessionAffinityReleaseSelector{SessionID: "sess-1"},
			func(string, string, string, string, map[string]any) error {
				return errors.New("audit unavailable")
			},
		)
		var refusal *providerWriteError
		if !errors.As(err, &refusal) || refusal.status != http.StatusInternalServerError {
			t.Fatalf("audit failure must abort before calling CPA: %v", err)
		}
	})
}

func TestRoutingModelsReusesWatermarkCache(t *testing.T) {
	t.Parallel()
	var modelReads atomic.Int64
	upstream := newFakeCPA(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v8/management/config":
			w.Header().Set("ETag", `"routing-etag-1"`)
			_, _ = w.Write([]byte(`{"routing":{"force-model-prefix":false}}`))
		case "/v8/management/credentials":
			_, _ = w.Write([]byte(`{"files":[{"name":"a.json","auth_index":"a","provider":"codex","updated_at":"2026-04-01T00:00:00Z"},{"name":"b.json","auth_index":"b","provider":"codex","updated_at":"2026-04-01T00:00:00Z"}]}`))
		case "/v8/management/credentials/models":
			modelReads.Add(1)
			switch r.URL.Query().Get("name") {
			case "a.json":
				_, _ = w.Write([]byte(`{"models":[{"id":"gpt-5-a"}]}`))
			case "b.json":
				_, _ = w.Write([]byte(`{"models":[{"id":"gpt-5-b"}]}`))
			default:
				http.NotFound(w, r)
			}
		default:
			if strings.HasPrefix(r.URL.Path, "/v8/management/config/api-keys/") {
				_, _ = w.Write([]byte(`[]`))
			} else {
				_, _ = w.Write([]byte(`{}`))
			}
		}
	}))
	defer upstream.Close()

	fixture := newProviderTestFixture(t)
	pointPlaygroundAt(t, fixture.handler, upstream.URL)

	for range 2 {
		resp, payload := getJSON(t, fixture.client, fixture.baseURL+"/omc/api/v1/management/routing/models")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /routing/models status=%d body=%s", resp.StatusCode, payload)
		}
		var dto routingModelsDTO
		if err := json.Unmarshal(payload, &dto); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(dto.Models["credential:a.json"], []string{"gpt-5-a"}) ||
			!slices.Equal(dto.Models["credential:b.json"], []string{"gpt-5-b"}) {
			t.Fatalf("unexpected routing models: %+v", dto)
		}
	}
	if modelReads.Load() != 2 {
		t.Fatalf("routing models fetched %d times across 2 calls, want 2 (1 per credential)", modelReads.Load())
	}
}

func TestRoutingRejectsReplacedOrUnidentifiableEmptyAuthIndexCredential(t *testing.T) {
	t.Parallel()
	var (
		mu          sync.Mutex
		currentKey  = "sk-unindexed-first"
		writeCounts int
	)
	upstream := newFakeCPA(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config":
			_, _ = w.Write([]byte(`{"routing":{"strategy":"round-robin"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/credentials":
			_, _ = w.Write([]byte(`{"files":[]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config/api-keys/claude":
			mu.Lock()
			apiKey := currentKey
			mu.Unlock()
			// Deliberately omit auth_index to simulate an unindexed duplicate/stored key.
			_, _ = fmt.Fprintf(w, `[{"name":"team","keys":[{"api-key":%q,"priority":1}]}]`, apiKey)
		case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/config":
			mu.Lock()
			writeCounts++
			mu.Unlock()
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		default:
			if strings.HasPrefix(r.URL.Path, "/v8/management/config/api-keys/") {
				_, _ = w.Write([]byte(`[]`))
				return
			}
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(upstream.Close)

	fixture := newProviderTestFixture(t)
	pointPlaygroundAt(t, fixture.handler, upstream.URL)

	// 1. Load routing board while claude-0 holds sk-unindexed-first with empty auth_index.
	resp, payload := getJSON(t, fixture.client, fixture.baseURL+"/omc/api/v1/management/routing")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /routing = %d %s", resp.StatusCode, payload)
	}
	var boardBefore routingBoardDTO
	if err := json.Unmarshal(payload, &boardBefore); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(payload), "sk-unindexed-first") || strings.Contains(string(payload), "hmac:") {
		t.Fatalf("routing board must not expose raw API key or internal HMAC token: %s", payload)
	}

	// 2. Externally replace claude-0 with another unindexed key carrying the exact
	// same priority/weight/disabled state. Both the board revision and write-time
	// check must detect the identity change and refuse the stale plan.
	mu.Lock()
	currentKey = "sk-unindexed-replaced"
	mu.Unlock()

	planBody := fmt.Sprintf(`{"revision":%q,"members":[{"key":"provider:claude-0","priority":9}]}`, boardBefore.Revision)
	resp, payload = doJSON(t, fixture.client, http.MethodPatch, fixture.baseURL+"/omc/api/v1/management/routing", planBody)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(payload), "routing_conflict") {
		t.Fatalf("stale plan against replaced unindexed key = %d %s, want 409 routing_conflict", resp.StatusCode, payload)
	}
	mu.Lock()
	gotWrites := writeCounts
	mu.Unlock()
	if gotWrites != 0 {
		t.Fatalf("stale plan wrote to CPA %d times, want 0", gotWrites)
	}

	// 3. Even when an entry carries neither auth_index nor a fingerprintable key,
	// two empty identities must never match on write.
	mu.Lock()
	currentKey = ""
	mu.Unlock()
	resp, payload = getJSON(t, fixture.client, fixture.baseURL+"/omc/api/v1/management/routing")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /routing with unidentifiable key = %d %s", resp.StatusCode, payload)
	}
	var boardUnidentifiable routingBoardDTO
	if err := json.Unmarshal(payload, &boardUnidentifiable); err != nil {
		t.Fatal(err)
	}
	planBody = fmt.Sprintf(`{"revision":%q,"members":[{"key":"provider:claude-0","priority":7}]}`, boardUnidentifiable.Revision)
	resp, payload = doJSON(t, fixture.client, http.MethodPatch, fixture.baseURL+"/omc/api/v1/management/routing", planBody)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(payload), "routing_conflict") {
		t.Fatalf("plan against unidentifiable empty auth_index = %d %s, want 409 routing_conflict", resp.StatusCode, payload)
	}
	mu.Lock()
	gotWrites = writeCounts
	mu.Unlock()
	if gotWrites != 0 {
		t.Fatalf("unidentifiable routing plan wrote to CPA %d times, want 0", gotWrites)
	}
	if routingWeightIdentityMatches(operations.RoutingWeight{}, "") {
		t.Fatal("two empty routing weight identities must never match")
	}
}

func TestRoutingCooldownStatusCodeRoundTripAndValidation(t *testing.T) {
	t.Parallel()
	fixture := newRoutingFixtureCPA()
	client, baseURL, _ := startDashboardTestServer(t, fixture.serve)

	// Absent status-code reads as 0 (CPA default 429).
	board := readRoutingBoardReply(t, client, baseURL)
	if board.Settings.CooldownStatusCode != 0 {
		t.Fatalf("initial cooldown_status_code = %d, want 0", board.Settings.CooldownStatusCode)
	}

	// Out-of-range status codes are rejected before any upstream CPA write.
	for _, invalid := range []int{-1, 200, 399, 600} {
		response, payload := patchRoutingPlan(t, client, baseURL, map[string]any{
			"revision": board.Revision,
			"settings": map[string]any{"cooldown_status_code": invalid},
		})
		if response.StatusCode != http.StatusBadRequest || !strings.Contains(string(payload), `"code":"invalid_parameters"`) {
			t.Fatalf("invalid cooldown_status_code %d: status=%d body=%s", invalid, response.StatusCode, payload)
		}
	}
	if len(fixture.configWrites) != 0 {
		t.Fatalf("rejected plans must not write to CPA, got %d writes", len(fixture.configWrites))
	}

	// Setting 529 writes routing.cooldown.status-code and reads back 529.
	response, payload := patchRoutingPlan(t, client, baseURL, map[string]any{
		"revision": board.Revision,
		"settings": map[string]any{"cooldown_status_code": 529},
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("set 529 status = %d body %s", response.StatusCode, payload)
	}
	var outcome routingOutcomeReply
	if err := json.Unmarshal(payload, &outcome); err != nil {
		t.Fatal(err)
	}
	if !outcome.IsComplete || outcome.Board == nil || outcome.Board.Settings.CooldownStatusCode != 529 {
		t.Fatalf("set 529 outcome = %s", payload)
	}
	if len(fixture.configWrites) != 1 {
		t.Fatalf("configWrites = %d, want 1", len(fixture.configWrites))
	}
	writtenRouting, _ := fixture.configWrites[0]["routing"].(map[string]any)
	writtenCooldown, _ := writtenRouting["cooldown"].(map[string]any)
	if writtenCooldown["status-code"] != float64(529) {
		t.Fatalf("written routing.cooldown = %+v, want status-code 529", writtenCooldown)
	}

	// Resetting to 0 writes 0 back to CPA and updates the board readback.
	response, payload = patchRoutingPlan(t, client, baseURL, map[string]any{
		"revision": outcome.Board.Revision,
		"settings": map[string]any{"cooldown_status_code": 0},
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("reset 0 status = %d body %s", response.StatusCode, payload)
	}
	var resetOutcome routingOutcomeReply
	if err := json.Unmarshal(payload, &resetOutcome); err != nil {
		t.Fatal(err)
	}
	if !resetOutcome.IsComplete || resetOutcome.Board == nil || resetOutcome.Board.Settings.CooldownStatusCode != 0 {
		t.Fatalf("reset 0 outcome = %s", payload)
	}
}

func TestRoutingFreshReadAndConflictInvalidationBypassesStaleCoordinator(t *testing.T) {
	var (
		mu               sync.Mutex
		strategy         = "round-robin"
		forceModelPrefix = false
		rawYAML          = "routing:\n  strategy: round-robin\n"
	)

	var appHandler *Handler
	client, baseURL, _ := startDashboardTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		curStrategy := strategy
		curForcePrefix := forceModelPrefix
		curYAML := rawYAML
		mu.Unlock()
		switch {
		case r.URL.Path == "/v8/management/config/config-version":
			_, _ = w.Write([]byte(`8`))
		case r.URL.Path == "/v8/management/config.yaml":
			w.Header().Set("Content-Type", "application/yaml")
			w.Header().Set("ETag", rawConfigYAMLTag(curYAML))
			_, _ = w.Write([]byte(curYAML))
		case r.URL.Path == "/v8/management/config":
			_, _ = fmt.Fprintf(w, `{"routing":{"strategy":%q,"force-model-prefix":%t}}`, curStrategy, curForcePrefix)
		case r.URL.Path == "/v8/management/credentials":
			_, _ = w.Write([]byte(`{"files":[]}`))
		case r.URL.Path == "/v8/management/config/api-keys/claude":
			_, _ = w.Write([]byte(`[{"name":"team","keys":[{"api-key":"sk-ant-test","auth_index":"key-1","prefix":"team","models":[{"name":"claude-sonnet-4-5"}]}]}]`))
		default:
			if strings.HasPrefix(r.URL.Path, "/v8/management/config/api-keys/") {
				_, _ = w.Write([]byte(`[]`))
				return
			}
			_, _ = w.Write([]byte(`{}`))
		}
	}, func(h *Handler) {
		appHandler = h
	})
	if err := appHandler.EnableStateCoordinator(context.Background(), StateCoordinatorOptions{
		RefreshInterval: time.Hour,
	}); err != nil {
		t.Fatalf("EnableStateCoordinator failed: %v", err)
	}
	t.Cleanup(func() { appHandler.CloseStateCoordinator(context.Background()) })

	// 1. Prime coordinator baseline with strategy=round-robin.
	initial := readRoutingBoardReply(t, client, baseURL)
	if initial.Settings.Strategy != "round-robin" {
		t.Fatalf("initial strategy = %q, want round-robin", initial.Settings.Strategy)
	}

	// 2. Simulate an external CPA change while StateCoordinator holds the older ready baseline.
	mu.Lock()
	strategy = "fill-first"
	rawYAML = "routing:\n  strategy: fill-first\n"
	mu.Unlock()

	// 3. Explicit fresh reload (?fresh=1) must bypass the stale coordinator projection immediately.
	resp, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/routing?fresh=1")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /routing?fresh=1 = %d %s", resp.StatusCode, payload)
	}
	var freshBoard routingBoardReply
	if err := json.Unmarshal(payload, &freshBoard); err != nil {
		t.Fatal(err)
	}
	if freshBoard.Settings.Strategy != "fill-first" || freshBoard.Revision == initial.Revision {
		t.Fatalf("GET /routing?fresh=1 returned stale board: %+v (initial rev=%s)", freshBoard, initial.Revision)
	}

	// 4. Submitting a plan against the stale revision must return 409 routing_conflict AND
	// invalidate the coordinator so even a subsequent plain GET /routing reflects live CPA state.
	resp, payload = patchRoutingPlan(t, client, baseURL, map[string]any{
		"revision": initial.Revision,
		"settings": map[string]any{"request_retry": 2},
	})
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(payload), "routing_conflict") {
		t.Fatalf("stale PATCH /routing = %d %s, want 409 routing_conflict", resp.StatusCode, payload)
	}
	reconciled := readRoutingBoardReply(t, client, baseURL)
	if reconciled.Settings.Strategy != "fill-first" || reconciled.Revision != freshBoard.Revision {
		t.Fatalf("plain GET /routing after conflict returned stale board: %+v, want rev=%s strategy=fill-first", reconciled, freshBoard.Revision)
	}

	// 5. When the coordinator baseline is marked unknown, GET /routing/models must also
	// fall back to a live CPA read so wire-level prefix selection reflects live force-model-prefix.
	mu.Lock()
	forceModelPrefix = true
	mu.Unlock()
	appHandler.stateCoord.UpdateBaseline(func(state *projectedConfigState, _ []statecoord.DomainKey) {
		state.IsBaselineUnknown = true
	})
	resp, payload = getJSON(t, client, baseURL+"/omc/api/v1/management/routing/models")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /routing/models with unknown baseline = %d %s", resp.StatusCode, payload)
	}
	var modelsResp routingModelsDTO
	if err := json.Unmarshal(payload, &modelsResp); err != nil {
		t.Fatalf("decode routing models %s: %v", payload, err)
	}
	wantModels := []string{"team/claude-sonnet-4-5"}
	if !slices.Equal(modelsResp.Models["provider:claude-0"], wantModels) {
		t.Fatalf("GET /routing/models with unknown baseline = %+v, want %v from live CPA", modelsResp.Models, wantModels)
	}
}
