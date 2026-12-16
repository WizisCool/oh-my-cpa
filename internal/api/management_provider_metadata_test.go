package api

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"testing"

	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

// The overlay maps must not record an intent the gateway refused.
//
// `provider_names` and `provider_websites` are what this console renders - the
// row, the request list's provider label and the name resolver all read them - so
// an overlay written before the CPA write leaves the console naming a credential
// a way the gateway never accepted, and nothing tells the operator. The website
// half was already written on the success path; this pins that the name half is
// too, and that a refused write moves neither.
func TestProviderUpdateWritesBothOverlaysOnlyAfterTheWrite(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)

	// The config API-key families and openai-compatibility have separate write
	// paths, so both are exercised rather than one standing in for the other. The
	// refusal is an out-of-range position: the index check runs inside the gated
	// read-modify-write, so the request never reaches CPA at all.
	for _, testCase := range []struct {
		family     string
		refusedID  string
		acceptedID string
	}{
		{family: "codex", refusedID: "codex-99", acceptedID: "codex-0"},
		{family: "openai-compatibility", refusedID: "openai-compat-99", acceptedID: "openai-compat-0"},
	} {
		body := func(name, website string) string {
			return fmt.Sprintf(`{"family":%q,"name":%q,"base_url":"https://relay.example.test/v1","website":%q}`,
				testCase.family, name, website)
		}

		resp, payload := doJSON(t, fixture.client, http.MethodPut,
			fixture.baseURL+"/omc/api/v1/management/providers/"+testCase.refusedID,
			body("Ghost Name", "https://ghost.example.test"))
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s: an out-of-range index must be refused, got %d body %s", testCase.family, resp.StatusCode, payload)
		}
		assertNoProviderOverlay(t, fixture, testCase.family, testCase.refusedID)

		// The same save against a credential that does exist records both overlays,
		// asserted through the list the console renders rather than through storage,
		// so the test fails if either map stops being read back.
		resp, payload = doJSON(t, fixture.client, http.MethodPut,
			fixture.baseURL+"/omc/api/v1/management/providers/"+testCase.acceptedID,
			body("Named Provider", "https://named.example.test"))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: update status = %d body %s", testCase.family, resp.StatusCode, payload)
		}
		stored := websiteOfProvider(t, fixture.client, fixture.baseURL, testCase.acceptedID)
		if stored.Name != "Named Provider" || stored.Website != "https://named.example.test" {
			t.Fatalf("%s: an accepted write must record both overlays, got name=%q website=%q",
				testCase.family, stored.Name, stored.Website)
		}
	}
}

// assertNoProviderOverlay reads the two preference documents directly, so it can
// tell "this id was never written" from "this write was refused".
func assertNoProviderOverlay(t *testing.T, fixture providerTestFixture, family, id string) {
	t.Helper()
	ctx := context.Background()
	for _, key := range []string{repository.PreferenceProviderNames, repository.PreferenceProviderWebsites} {
		raw, found, err := fixture.handler.repo.GetPreference(ctx, key)
		if err != nil {
			t.Fatalf("%s: read %s: %v", family, key, err)
		}
		stored := map[string]string{}
		if found && raw != "" {
			if err := json.Unmarshal([]byte(raw), &stored); err != nil {
				t.Fatalf("%s: %s is not a string map: %s", family, key, raw)
			}
		}
		if value, present := stored[id]; present {
			t.Fatalf("%s: a refused write recorded %s[%s]=%q; the console would name a provider CPA never accepted",
				family, key, id, value)
		}
	}
}

// A provider's operator metadata is keyed by its position in the family, so a
// delete has to move every later entry's metadata down with it. The icon overlay
// is written by the console through the preferences API rather than by a provider
// save, which is exactly why it is easy to leave out: without it the deleted
// provider's brand mark stays behind on the id and reappears on whichever
// credential inherits that index.
func TestProviderDeleteShiftsEveryPositionalOverlay(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	client, baseURL := fixture.client, fixture.baseURL
	ctx := context.Background()

	// Two more codex credentials, so the delete has entries below it to move.
	// The create response names the row it added; without that id a client can
	// only key an override by display name, which the row's own id key shadows.
	for index, name := range []string{"Codex Two", "Codex Three"} {
		body := fmt.Sprintf(`{"family":"codex","name":%q,"base_url":"https://api.openai.com","api_key":"fixture-codex-extra-%d"}`, name, index)
		resp, payload := doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/providers", body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("create codex provider status = %d body %s", resp.StatusCode, payload)
		}
		var created struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(payload, &created); err != nil {
			t.Fatalf("create response is not JSON: %s", payload)
		}
		wantID := fmt.Sprintf("codex-%d", index+1)
		if created.ID != wantID {
			t.Fatalf("create response id = %q, want %q (body %s)", created.ID, wantID, payload)
		}
	}

	// One entry per family beyond the one being deleted, so the shift is shown to
	// touch only the deleted entry's own family.
	seeded := map[string]string{
		"codex-0": "Zero",
		"codex-1": "One",
		"codex-2": "Two",
		"meta-0":  "Untouched",
	}
	encoded, err := json.Marshal(seeded)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		repository.PreferenceProviderNames,
		repository.PreferenceProviderWebsites,
		repository.PreferenceProviderTestModels,
		repository.PreferenceProviderIcons,
		repository.PreferenceProviderOrder,
	} {
		if err := fixture.handler.repo.PutPreference(ctx, key, string(encoded)); err != nil {
			t.Fatalf("seed %s: %v", key, err)
		}
	}
	// The routing board's and the dashboard's orders name providers by row key, beside rows they
	// must not touch.
	prefixedOrders := map[string]struct{ seeded, want string }{
		repository.PreferenceRoutingCardOrder: {
			`{"provider:codex-0":"0","provider:codex-2":"1","credential:codex-9.json":"2","provider:meta-0":"3"}`,
			`{"provider:codex-1":"1","credential:codex-9.json":"2","provider:meta-0":"3"}`,
		},
		repository.PreferenceDashboardProviderOrder: {
			`{"configured:codex-0":"0","configured:codex-2":"1","oauth:codex":"2","configured:meta-0":"3"}`,
			`{"configured:codex-1":"1","oauth:codex":"2","configured:meta-0":"3"}`,
		},
	}
	for key, order := range prefixedOrders {
		if err := fixture.handler.repo.PutPreference(ctx, key, order.seeded); err != nil {
			t.Fatalf("seed %s: %v", key, err)
		}
	}

	resp, payload := doJSON(t, client, http.MethodDelete, baseURL+"/omc/api/v1/management/providers/codex-0", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete codex provider status = %d body %s", resp.StatusCode, payload)
	}

	want := map[string]string{
		"codex-0": "One",
		"codex-1": "Two",
		"meta-0":  "Untouched",
	}
	for _, key := range []string{
		repository.PreferenceProviderNames,
		repository.PreferenceProviderWebsites,
		repository.PreferenceProviderTestModels,
		repository.PreferenceProviderIcons,
		repository.PreferenceProviderOrder,
	} {
		raw, found, err := fixture.handler.repo.GetPreference(ctx, key)
		if err != nil || !found {
			t.Fatalf("%s not persisted: found=%v err=%v", key, found, err)
		}
		var stored map[string]string
		if err := json.Unmarshal([]byte(raw), &stored); err != nil {
			t.Fatalf("%s is not a string map: %s", key, raw)
		}
		if len(stored) != len(want) {
			t.Fatalf("%s = %v after delete, want exactly %v", key, stored, want)
		}
		for id, value := range want {
			if stored[id] != value {
				t.Fatalf("%s[%s] = %q after delete, want %q (whole map %v)", key, id, stored[id], value, stored)
			}
		}
	}
	for key, order := range prefixedOrders {
		raw, _, err := fixture.handler.repo.GetPreference(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		var stored, want map[string]string
		if err := json.Unmarshal([]byte(raw), &stored); err != nil {
			t.Fatalf("%s is not a string map: %s", key, raw)
		}
		if err := json.Unmarshal([]byte(order.want), &want); err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(stored, want) {
			t.Fatalf("%s = %v after delete, want %v", key, stored, want)
		}
	}
}

// A local overlay write can fail after CPA has accepted the provider change.
// That is a partial commit: the response must not claim success, and its stable
// code must stop a client from treating the operation as a blind retry.
func TestProviderOverlayFailureReportsPartialCommit(t *testing.T) {
	t.Parallel()
	assertPartialCommit := func(t *testing.T, resp *http.Response, payload []byte, pricing *fakePricing) {
		t.Helper()
		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("partial provider commit status = %d body %s", resp.StatusCode, payload)
		}
		var refusal struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		if err := json.Unmarshal(payload, &refusal); err != nil {
			t.Fatalf("partial provider commit response is not JSON: %v (%s)", err, payload)
		}
		if refusal.Error != providerPartialCommitMessage {
			t.Fatalf("partial provider commit error = %q, want %q", refusal.Error, providerPartialCommitMessage)
		}
		if refusal.Code != providerPartialCommitCode {
			t.Fatalf("partial provider commit code = %q, want %q", refusal.Code, providerPartialCommitCode)
		}
		if got := pricing.notifyCount.Load(); got != 1 {
			t.Fatalf("pricing notifications after a partial commit = %d, want 1", got)
		}
	}

	t.Run("update", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		pricing := &fakePricing{}
		fixture.handler.SetPricing(pricing)
		if _, err := fixture.handler.repo.SQL().Exec("DROP TABLE ui_preferences"); err != nil {
			t.Fatalf("drop ui_preferences: %v", err)
		}

		resp, payload := doJSON(t, fixture.client, http.MethodPut,
			fixture.baseURL+"/omc/api/v1/management/providers/codex-0",
			`{"family":"codex","name":"Partial Update","base_url":"https://partial.example.test"}`)
		assertPartialCommit(t, resp, payload, pricing)

		fixture.state.mu.Lock()
		storedBaseURL := fixture.state.codexProviders[0]["base-url"]
		fixture.state.mu.Unlock()
		if storedBaseURL != "https://partial.example.test" {
			t.Fatalf("CPA base URL = %v after a partial commit, want the accepted update", storedBaseURL)
		}
	})

	t.Run("create", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		pricing := &fakePricing{}
		fixture.handler.SetPricing(pricing)
		if _, err := fixture.handler.repo.SQL().Exec("DROP TABLE ui_preferences"); err != nil {
			t.Fatalf("drop ui_preferences: %v", err)
		}

		resp, payload := doJSON(t, fixture.client, http.MethodPost,
			fixture.baseURL+"/omc/api/v1/management/providers",
			`{"family":"openai-compatibility","name":"Partial Create","base_url":"https://partial.example.test"}`)
		assertPartialCommit(t, resp, payload, pricing)

		fixture.state.mu.Lock()
		count := len(fixture.state.oaiProviders)
		lastName := fixture.state.oaiProviders[count-1]["name"]
		fixture.state.mu.Unlock()
		if count != 2 || lastName != "Partial Create" {
			t.Fatalf("CPA providers after a partial create = count %d last name %v, want the accepted row", count, lastName)
		}
	})

	t.Run("delete", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		pricing := &fakePricing{}
		fixture.handler.SetPricing(pricing)
		if _, err := fixture.handler.repo.SQL().Exec("DROP TABLE ui_preferences"); err != nil {
			t.Fatalf("drop ui_preferences: %v", err)
		}

		resp, payload := doJSON(t, fixture.client, http.MethodDelete,
			fixture.baseURL+"/omc/api/v1/management/providers/codex-0", "")
		assertPartialCommit(t, resp, payload, pricing)

		fixture.state.mu.Lock()
		count := len(fixture.state.codexProviders)
		fixture.state.mu.Unlock()
		if count != 0 {
			t.Fatalf("CPA providers after a partial delete = %d, want 0", count)
		}
	})
}

// A rename from the list is the console's own overlay. It must leave CPA's entry
// alone - an OpenAI-compatible provider's configured name is the label its usage
// records carry - and it must refuse a row whose position now holds another
// provider, or a delete in another session would turn it into a relabel of the
// neighbour.
func TestProviderNameWritesOnlyTheOverlay(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	rename := func(id, body string) (*http.Response, []byte) {
		return doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+"/omc/api/v1/management/providers/"+id+"/name", body)
	}

	for _, testCase := range []struct {
		id, precondition, stale, fallback string
	}{
		{id: "codex-0", precondition: `"expected_auth_index":"c-1"`, stale: `"expected_auth_index":"c-9"`, fallback: "Codex (codex-line)"},
		{id: "openai-compat-0", precondition: `"expected_name":"relay-station"`, stale: `"expected_name":"other"`, fallback: "relay-station"},
	} {
		resp, payload := rename(testCase.id, `{"name":"Team relay",`+testCase.stale+`}`)
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("%s: a shifted row must be refused, got %d body %s", testCase.id, resp.StatusCode, payload)
		}
		var refusal struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(payload, &refusal); err != nil || refusal.Code != "provider_stale_identity" {
			t.Fatalf("%s: a shifted row must carry code provider_stale_identity, got body %s", testCase.id, payload)
		}
		assertNoProviderOverlay(t, fixture, testCase.id, testCase.id)

		resp, payload = rename(testCase.id, `{"name":" Team relay ",`+testCase.precondition+`}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: rename status = %d body %s", testCase.id, resp.StatusCode, payload)
		}
		if got := websiteOfProvider(t, fixture.client, fixture.baseURL, testCase.id).Name; got != "Team relay" {
			t.Fatalf("%s: renamed row reads %q", testCase.id, got)
		}

		resp, payload = rename(testCase.id, `{"name":"",`+testCase.precondition+`}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: clear status = %d body %s", testCase.id, resp.StatusCode, payload)
		}
		if got := websiteOfProvider(t, fixture.client, fixture.baseURL, testCase.id).Name; got != testCase.fallback {
			t.Fatalf("%s: a cleared name must fall back to %q, got %q", testCase.id, testCase.fallback, got)
		}
	}

	fixture.state.mu.Lock()
	upstream := fixture.state.oaiProviders[0]["name"]
	fixture.state.mu.Unlock()
	if upstream != "relay-station" {
		t.Fatalf("a rename must not rewrite CPA's entry, its name is now %v", upstream)
	}
	if resp, payload := rename("codex-9", `{"name":"Ghost"}`); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("an absent row must be refused, got %d body %s", resp.StatusCode, payload)
	}
	if resp, payload := rename("codex-0", `{"name":"line\nbreak"}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("a control character must be refused, got %d body %s", resp.StatusCode, payload)
	}
}

func TestProviderCustomNameDoesNotDriftOntoDroppedGeminiDuplicate(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	ctx := context.Background()
	fixture.state.mu.Lock()
	// Reproduce testdata/golden/key-groups/runtime-drops-a-duplicate:
	// two identical stored Gemini "dup" entries followed by "other".
	// Pre-upgrade customNames["gemini-1"] belonged to "other", never the second "dup".
	fixture.state.storedGroups = map[string][]map[string]any{
		"gemini": {
			{"name": "g-1", "keys": []any{map[string]any{"api-key": "dup", "auth_index": "a"}}},
			{"name": "g-2", "keys": []any{map[string]any{"api-key": "dup", "auth_index": "a"}}},
			{"name": "g-3", "keys": []any{map[string]any{"api-key": "other", "prefix": " Team ", "auth_index": "b"}}},
		},
	}
	fixture.state.geminiProviders = []map[string]any{
		{"api-key": "dup", "auth-index": "a"},
		{"api-key": "other", "prefix": " Team ", "auth-index": "b"},
	}
	fixture.state.mu.Unlock()

	if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderNames, `{"gemini-1":"Team Other"}`); err != nil {
		t.Fatal(err)
	}

	resp, payload := getJSON(t, fixture.client, fixture.baseURL+"/omc/api/v1/management/providers?include_keys=true")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /providers = %d %s", resp.StatusCode, payload)
	}
	var listed struct {
		Providers []ProviderItemDTO `json:"providers"`
	}
	if err := json.Unmarshal(payload, &listed); err != nil {
		t.Fatal(err)
	}
	var geminiRows []ProviderItemDTO
	for _, row := range listed.Providers {
		if row.Family == "gemini" {
			geminiRows = append(geminiRows, row)
		}
	}
	if len(geminiRows) != 2 {
		t.Fatalf("gemini rows = %d (%+v), want 2 (duplicate omitted)", len(geminiRows), geminiRows)
	}
	if geminiRows[0].ID != "gemini-0" || geminiRows[0].APIKey != "dup" || geminiRows[0].Name == "Team Other" {
		t.Fatalf("gemini-0 = %+v, want dup without Team Other name", geminiRows[0])
	}
	if geminiRows[1].ID != "gemini-1" || geminiRows[1].APIKey != "other" || geminiRows[1].AuthIndex != "b" || geminiRows[1].Name != "Team Other" {
		t.Fatalf("gemini-1 = %+v, want other (auth_index=b) keeping pre-upgrade name Team Other", geminiRows[1])
	}

	// Renaming gemini-1 with other's auth_index updates other cleanly.
	resp, payload = doJSON(t, fixture.client, http.MethodPut,
		fixture.baseURL+"/omc/api/v1/management/providers/gemini-1/name",
		`{"name":"Renamed Other","expected_auth_index":"b"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename gemini-1 = %d %s", resp.StatusCode, payload)
	}
	if got := websiteOfProvider(t, fixture.client, fixture.baseURL, "gemini-1"); got.Name != "Renamed Other" || got.AuthIndex != "b" {
		t.Fatalf("post-rename gemini-1 = %+v, want Renamed Other (auth_index=b)", got)
	}
}
