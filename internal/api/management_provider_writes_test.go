package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
)

// TestConcurrentProviderTogglesDoNotLoseAWrite is the regression for a lost
// update between two toggles of *different* rows in the same family.
//
// The defect: CPA exposes no per-entry write, so a toggle reads the family's
// whole list, edits one element, and PUTs the whole list back. Two toggles that
// read before either wrote submit the same baseline, and the later PUT discards
// the earlier one - the earlier click is silently reverted while both requests
// report success. The frontend queue cannot help here: the two clicks are on
// different providers, and it deliberately runs those concurrently.
//
// Both halves of the property are asserted, and each catches a different way of
// getting this wrong:
//
//   - No two read-modify-write windows overlap, counted at the fake gateway. A
//     fix that merely serialised the frontend, or locked something narrower than
//     the read, still overlaps here.
//   - Both toggles' values survive. A fix that serialised the writes but dropped
//     a request on the busy path keeps the windows disjoint and still fails this.
//
// The read is deliberately slowed on the serving goroutine so the second toggle
// really arrives while the first is inside its window, rather than relying on the
// two goroutines happening to collide.
func TestConcurrentProviderTogglesDoNotLoseAWrite(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	client, baseURL, state := fixture.client, fixture.baseURL, fixture.state

	state.mu.Lock()
	state.codexProviders = []map[string]any{
		{"api-key": "sk-codex-first", "auth-index": "c-1", "base-url": "https://api.openai.com"},
		{"api-key": "sk-codex-second", "auth-index": "c-2", "base-url": "https://api.openai.com"},
	}
	state.mu.Unlock()

	firstInRead := make(chan struct{})
	releaseFirst := make(chan struct{})
	var firstOnce sync.Once
	state.setBeforeCodexRead(func() {
		firstOnce.Do(func() {
			close(firstInRead)
			<-releaseFirst
		})
	})

	toggle := func(index int) (int, string) {
		body := fmt.Sprintf(`{"family":"codex","index":%d,"disabled":true}`, index)
		resp, payload := doJSON(t, client, http.MethodPatch, baseURL+"/omc/api/v1/management/providers/status", body)
		return resp.StatusCode, string(payload)
	}

	results := make(chan string, 2)
	go func() {
		status, payload := toggle(0)
		results <- fmt.Sprintf("index 0 -> %d %s", status, payload)
	}()
	<-firstInRead
	go func() {
		status, payload := toggle(1)
		results <- fmt.Sprintf("index 1 -> %d %s", status, payload)
	}()
	time.Sleep(5 * time.Millisecond)
	close(releaseFirst)
	first := <-results
	second := <-results
	t.Logf("toggle results: %s | %s", first, second)

	if peak := state.codexSectionPeak(); peak > 1 {
		t.Fatalf(
			"two provider read-modify-write windows overlapped (%d at once), so a whole-list write could discard another",
			peak,
		)
	}

	state.mu.Lock()
	firstDisabled := isExcludedAll(state.codexProviders[0])
	secondDisabled := isExcludedAll(state.codexProviders[1])
	state.mu.Unlock()
	if !firstDisabled || !secondDisabled {
		t.Fatalf(
			"a toggle was silently reverted: index 0 disabled=%t, index 1 disabled=%t (both clicks asked for disabled)",
			firstDisabled, secondDisabled,
		)
	}
}

// TestProviderUpdateHoldsOverlayInsideAdmission is the regression for the
// ordering gap between CPA's accepted list write and the console's local name
// overlay.
//
// The first request is held inside the provider metadata transaction after CPA
// has accepted its list write. A second update is then issued. With the overlay outside the write
// window, that second request can finish first and be overwritten by the paused
// first request's overlay; with the overlay inside the window, the second request
// cannot pass the gate until the first overlay is stored. The final name must be
// the last admitted request's name, Second.
func TestProviderUpdateHoldsOverlayInsideAdmission(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)

	firstOverlayEntered := make(chan struct{})
	releaseFirstOverlay := make(chan struct{})
	var releaseOnce sync.Once
	releaseFirst := func() {
		releaseOnce.Do(func() { close(releaseFirstOverlay) })
	}
	t.Cleanup(releaseFirst)

	var saveCalls atomic.Int32
	fixture.handler.beforeProviderNamesSave = func() {
		if saveCalls.Add(1) != 1 {
			return
		}
		close(firstOverlayEntered)
		<-releaseFirstOverlay
	}

	type updateResult struct {
		name   string
		status int
		body   string
	}
	results := make(chan updateResult, 2)
	update := func(name string) {
		body := fmt.Sprintf(`{"family":"codex","name":%q,"base_url":"https://api.openai.com"}`, name)
		resp, payload := doJSON(t, fixture.client, http.MethodPut,
			fixture.baseURL+"/omc/api/v1/management/providers/codex-0", body)
		results <- updateResult{name: name, status: resp.StatusCode, body: string(payload)}
	}

	go update("First")
	select {
	case <-firstOverlayEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("first provider update never reached its overlay write")
	}

	secondAcquireReached := make(chan struct{})
	var acquireOnce sync.Once
	fixture.handler.providerWrites.beforeAcquire = func() {
		acquireOnce.Do(func() { close(secondAcquireReached) })
	}
	go update("Second")
	select {
	case <-secondAcquireReached:
	case <-time.After(2 * time.Second):
		t.Fatal("second provider update never reached the provider write gate")
	}
	select {
	case result := <-results:
		releaseFirst()
		t.Fatalf("second provider update completed while the first overlay write was held: %s -> %d %s",
			result.name, result.status, result.body)
	case <-time.After(500 * time.Millisecond):
	}

	releaseFirst()
	first := <-results
	second := <-results
	for _, result := range []updateResult{first, second} {
		if result.status != http.StatusOK {
			t.Fatalf("%s provider update status = %d body %s", result.name, result.status, result.body)
		}
	}

	resp, payload := getJSON(t, fixture.client, fixture.baseURL+"/omc/api/v1/management/providers?include_keys=true")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("provider list status = %d body %s", resp.StatusCode, payload)
	}
	var providers struct {
		Providers []ProviderItemDTO `json:"providers"`
	}
	if err := json.Unmarshal(payload, &providers); err != nil {
		t.Fatalf("provider list is not JSON: %v (%s)", err, payload)
	}
	for _, provider := range providers.Providers {
		if provider.ID == "codex-0" {
			if provider.Name != "Second" {
				t.Fatalf("provider codex-0 name = %q after the last admitted update, want Second", provider.Name)
			}
			return
		}
	}
	t.Fatal("provider codex-0 was not present in the provider list")
}

func isExcludedAll(entry map[string]any) bool {
	raw, ok := entry["excluded-models"]
	if !ok {
		return false
	}
	models, ok := raw.([]any)
	if !ok {
		return false
	}
	for _, model := range models {
		if text, ok := model.(string); ok && text == "*" {
			return true
		}
	}
	return false
}

// TestProviderStatusToggleRejectsNegativeIndex pins the lower end of the bounds
// check. The upper-end comparison is against a list length, which a negative
// index passes, so without an explicit rejection a negative index would be
// treated as a valid selection.
func TestProviderStatusToggleRejectsNegativeIndex(t *testing.T) {
	t.Parallel()
	client, baseURL, _ := startProviderTestServer(t)
	resp, payload := doJSON(t, client, http.MethodPatch, baseURL+"/omc/api/v1/management/providers/status",
		`{"family":"codex","index":-1,"disabled":true}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("negative index must be refused, got %d body %s", resp.StatusCode, payload)
	}
}

func TestProviderStatusToggleRefreshesPricing(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	priceSync := &fakePricing{acceptSync: true}
	fixture.handler.SetPricing(priceSync)

	fixture.state.mu.Lock()
	fixture.state.codexProviders = []map[string]any{{"api-key": "sk-codex-first", "base-url": "https://codex.example.test/v1", "auth-index": "c-1"}}
	fixture.state.mu.Unlock()

	resp, payload := doJSON(t, fixture.client, http.MethodPatch,
		fixture.baseURL+"/omc/api/v1/management/providers/status",
		`{"family":"codex","index":0,"disabled":true}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status toggle failed: %d body %s", resp.StatusCode, payload)
	}
	if !priceSync.started {
		t.Fatal("a provider status change must refresh the pricing catalog")
	}
}

// TestProviderWritesAreBusyRefusedWhenGateIsHeld documents the refusal the
// client retries: while another write holds the gate, a request that cannot be
// admitted answers 503 with a machine-readable code, and no CPA write is
// attempted on its behalf.
func TestProviderWritesAreBusyRefusedWhenGateIsHeld(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)

	fixture.handler.providerWrites.permits <- struct{}{}
	previousTimeout := fixture.handler.providerWrites.acquireTimeout
	fixture.handler.providerWrites.acquireTimeout = 50 * time.Millisecond
	t.Cleanup(func() {
		fixture.handler.providerWrites.acquireTimeout = previousTimeout
		<-fixture.handler.providerWrites.permits
	})

	before := countProviderWrites(fixture.state)
	resp, payload := doJSON(t, fixture.client, http.MethodPatch, fixture.baseURL+"/omc/api/v1/management/providers/status",
		`{"family":"codex","index":0,"disabled":true}`)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("a refused admission must answer 503, got %d body %s", resp.StatusCode, payload)
	}
	var body struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(payload, &body)
	if body.Code != providerWriteBusyCode {
		t.Fatalf("refusal must carry code %q, got %q (%s)", providerWriteBusyCode, body.Code, payload)
	}
	if after := countProviderWrites(fixture.state); after != before {
		t.Fatalf("a refused write must not reach CPA: writes before=%d after=%d", before, after)
	}
}

func countProviderWrites(state *providerFakeServerState) int {
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.putCount
}

// TestProviderStatusToggleChecksIdentityBeforeWriting pins the precondition that
// makes retrying an index-addressed write safe.
//
// A provider is addressed by its position, and a retry repeats that position. If
// another session deletes a provider while the console is waiting to retry, every
// later position shifts and the repeated index now names a different provider: the
// retry would toggle the wrong credential while reporting success. Sending the
// identity the operator actually saw turns that into a refusal.
func TestProviderStatusToggleChecksIdentityBeforeWriting(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	state := fixture.state

	state.mu.Lock()
	state.codexProviders = []map[string]any{
		{"api-key": "sk-codex-first", "base-url": "https://codex.example.test/v1", "auth-index": "c-1"},
		{"api-key": "sk-codex-second", "base-url": "https://codex.example.test/v1", "auth-index": "c-2"},
	}
	state.mu.Unlock()

	// The click was on position 1, which was c-2 when the operator saw it.
	// Position 1 is now c-1, because a provider ahead of it was removed.
	state.mu.Lock()
	state.codexProviders = []map[string]any{{"api-key": "sk-codex-first", "base-url": "https://codex.example.test/v1", "auth-index": "c-1"}}
	state.mu.Unlock()
	state.mu.Lock()
	state.codexProviders = append(state.codexProviders, map[string]any{"api-key": "sk-codex-third", "base-url": "https://codex.example.test/v1", "auth-index": "c-3"})
	state.mu.Unlock()

	before := countProviderWrites(state)
	resp, payload := doJSON(t, fixture.client, http.MethodPatch,
		fixture.baseURL+"/omc/api/v1/management/providers/status",
		`{"family":"codex","index":0,"disabled":true,"expected_auth_index":"c-9"}`)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("a stale identity must be refused with 409, got %d body %s", resp.StatusCode, payload)
	}
	if after := countProviderWrites(state); after != before {
		t.Fatalf("a refused identity check must not reach CPA: before=%d after=%d", before, after)
	}

	// The same request with the identity that is actually there succeeds, so the
	// precondition refuses only the mismatch rather than the whole path.
	resp, payload = doJSON(t, fixture.client, http.MethodPatch,
		fixture.baseURL+"/omc/api/v1/management/providers/status",
		`{"family":"codex","index":0,"disabled":true,"expected_auth_index":"c-1"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("a matching identity must be accepted, got %d body %s", resp.StatusCode, payload)
	}

	// Omitting the precondition keeps the endpoint working for a caller that has
	// no identity to send.
	resp, payload = doJSON(t, fixture.client, http.MethodPatch,
		fixture.baseURL+"/omc/api/v1/management/providers/status",
		`{"family":"codex","index":0,"disabled":false}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("an omitted precondition must not be treated as a mismatch, got %d body %s", resp.StatusCode, payload)
	}
}

func TestProviderAccountIDCreateReadUpdateAndTrim(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	fixture.state.mu.Lock()
	fixture.state.claudeProviders = nil
	fixture.state.storedGroups = map[string][]map[string]any{}
	fixture.state.mu.Unlock()
	providersURL := fixture.baseURL + "/omc/api/v1/management/providers"

	// 1. Native family (claude): per-key account-id is trimmed on write, exposed on
	// both revealed key_entries and sanitized key_account_ids, preserved when omitted,
	// and cleared when set to empty string.
	resp, payload := doJSON(t, fixture.client, http.MethodPost, providersURL, `{
		"family":"claude",
		"name":"Team Claude",
		"base_url":"https://relay.example.test/v1",
		"keys":[
			{"api_key":"sk-cl-1","account_id":"  acct-alpha  "},
			{"api_key":"sk-cl-2","account_id":"  acct-beta  "}
		]
	}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create claude with account_id = %d %s", resp.StatusCode, payload)
	}

	// Sanitized list (!include_keys) exposes key_account_ids without revealing keys.
	sanitizedResp, err := fixture.client.Get(providersURL + "?connection=true")
	if err != nil {
		t.Fatal(err)
	}
	var sanitizedList ManagementProviderListResponseDTO
	if err := json.NewDecoder(sanitizedResp.Body).Decode(&sanitizedList); err != nil {
		t.Fatal(err)
	}
	sanitizedResp.Body.Close()
	var claudeSanitized *ProviderItemDTO
	for i := range sanitizedList.Providers {
		if sanitizedList.Providers[i].Family == "claude" {
			claudeSanitized = &sanitizedList.Providers[i]
			break
		}
	}
	if claudeSanitized == nil || len(claudeSanitized.KeyEntries) != 0 ||
		len(claudeSanitized.KeyAccountIDs) != 2 || claudeSanitized.KeyAccountIDs[0] != "acct-alpha" || claudeSanitized.KeyAccountIDs[1] != "acct-beta" {
		t.Fatalf("sanitized claude provider = %+v", claudeSanitized)
	}

	// Revealed list (include_keys=true) returns per-key trimmed account_id.
	revealedResp, err := fixture.client.Get(providersURL + "?connection=true&include_keys=true")
	if err != nil {
		t.Fatal(err)
	}
	var revealedList ManagementProviderListResponseDTO
	if err := json.NewDecoder(revealedResp.Body).Decode(&revealedList); err != nil {
		t.Fatal(err)
	}
	revealedResp.Body.Close()
	var claudeRevealed *ProviderItemDTO
	for i := range revealedList.Providers {
		if revealedList.Providers[i].Family == "claude" {
			claudeRevealed = &revealedList.Providers[i]
			break
		}
	}
	if claudeRevealed == nil || len(claudeRevealed.KeyEntries) != 2 ||
		claudeRevealed.KeyEntries[0].AccountID != "acct-alpha" || claudeRevealed.KeyEntries[1].AccountID != "acct-beta" {
		t.Fatalf("revealed claude provider = %+v", claudeRevealed)
	}

	// Update: omit key 0 account_id (preserves acct-alpha), clear key 1 with "" (removes it).
	resp, payload = doJSON(t, fixture.client, http.MethodPut, providersURL+"/"+claudeRevealed.ID+"?connection=true", `{
		"family":"claude",
		"name":"Team Claude",
		"base_url":"https://relay.example.test/v1",
		"keys":[
			{"source_index":0,"api_key":"sk-cl-1"},
			{"source_index":1,"api_key":"sk-cl-2","account_id":"   "}
		]
	}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update claude account_id = %d %s", resp.StatusCode, payload)
	}
	fixture.state.mu.Lock()
	claudeGroupKeys := fixture.state.storedGroups["claude"][0]["keys"].([]any)
	k0 := claudeGroupKeys[0].(map[string]any)
	k1 := claudeGroupKeys[1].(map[string]any)
	fixture.state.mu.Unlock()
	if k0["account-id"] != "acct-alpha" {
		t.Fatalf("omitted key 0 account-id was not preserved: %#v", k0)
	}
	if _, exists := k1["account-id"]; exists {
		t.Fatalf("cleared key 1 account-id should be omitted: %#v", k1)
	}

	// 2. OpenAI compatibility: provider-level default + per-key override, trimmed on write,
	// with effective key_account_ids falling back to provider default.
	resp, payload = doJSON(t, fixture.client, http.MethodPost, providersURL, `{
		"family":"openai-compatibility",
		"name":"Multi Account Relay",
		"account_id":"  org-default  ",
		"base_url":"https://oai.example.test/v1",
		"keys":[
			{"api_key":"sk-oai-1"},
			{"api_key":"sk-oai-2","account_id":"  org-override  "}
		]
	}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create compat with account_id = %d %s", resp.StatusCode, payload)
	}

	revealedResp, err = fixture.client.Get(providersURL + "?connection=true&include_keys=true")
	if err != nil {
		t.Fatal(err)
	}
	var compatList ManagementProviderListResponseDTO
	if err := json.NewDecoder(revealedResp.Body).Decode(&compatList); err != nil {
		t.Fatal(err)
	}
	revealedResp.Body.Close()
	var compatItem *ProviderItemDTO
	for i := range compatList.Providers {
		if compatList.Providers[i].Family == openAICompatibilityFamily && compatList.Providers[i].Name == "Multi Account Relay" {
			compatItem = &compatList.Providers[i]
			break
		}
	}
	if compatItem == nil || compatItem.AccountID != "org-default" ||
		len(compatItem.KeyEntries) != 2 || compatItem.KeyEntries[0].AccountID != "" || compatItem.KeyEntries[1].AccountID != "org-override" ||
		len(compatItem.KeyAccountIDs) != 2 || compatItem.KeyAccountIDs[0] != "org-default" || compatItem.KeyAccountIDs[1] != "org-override" {
		t.Fatalf("compat provider = %+v", compatItem)
	}

	// Invalid control characters in account_id are rejected before reaching CPA.
	beforeWrites := countProviderWrites(fixture.state)
	resp, payload = doJSON(t, fixture.client, http.MethodPut, providersURL+"/"+compatItem.ID+"?connection=true", `{
		"family":"openai-compatibility",
		"name":"Multi Account Relay",
		"account_id":"bad\nvalue",
		"base_url":"https://oai.example.test/v1",
		"keys":[{"source_index":0,"api_key":"sk-oai-1"}]
	}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid account_id status = %d %s, want 400", resp.StatusCode, payload)
	}
	if countProviderWrites(fixture.state) != beforeWrites {
		t.Fatalf("invalid account_id unexpectedly wrote to CPA")
	}
}

func TestProviderAccountIDDistinguishesSiblingGroupsOnRenameAndToggle(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	fixture.state.mu.Lock()
	fixture.state.storedGroups = map[string][]map[string]any{
		"claude": {
			{
				"name":     "claude-a",
				"base-url": "https://relay.example.test/v1",
				"keys": []any{
					map[string]any{"api-key": "sk-shared", "account-id": "acct-a"},
				},
			},
			{
				"name":     "claude-b",
				"base-url": "https://relay.example.test/v1",
				"keys": []any{
					map[string]any{"api-key": "sk-shared", "account-id": "acct-b"},
				},
			},
		},
	}
	fixture.state.claudeProviders = flattenGroups("claude", fixture.state.storedGroups["claude"], []map[string]any{
		{"api-key": "sk-shared", "auth-index": "shared-idx"},
	})
	fixture.state.mu.Unlock()

	providersURL := fixture.baseURL + "/omc/api/v1/management/providers"
	listResp, listBody := getJSON(t, fixture.client, providersURL+"?connection=true")
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("list connections = %d %s", listResp.StatusCode, listBody)
	}
	var list ManagementProviderListResponseDTO
	if err := json.Unmarshal(listBody, &list); err != nil {
		t.Fatal(err)
	}
	var itemA, itemB *ProviderItemDTO
	for i := range list.Providers {
		switch list.Providers[i].ID {
		case "claude-0":
			itemA = &list.Providers[i]
		case "claude-1":
			itemB = &list.Providers[i]
		}
	}
	if itemA == nil || itemB == nil || len(itemA.MembershipTokens) != 1 || len(itemB.MembershipTokens) != 1 {
		t.Fatalf("expected both sibling groups with membership tokens, got A=%+v B=%+v", itemA, itemB)
	}
	if itemA.MembershipTokens[0] == itemB.MembershipTokens[0] {
		t.Fatalf("sibling groups differing only in account-id collided on membership token %q", itemA.MembershipTokens[0])
	}

	// Rename second sibling group without 409 indistinguishable-sibling conflict.
	resp, payload := doJSON(t, fixture.client, http.MethodPut, providersURL+"/claude-1/name?connection=true",
		fmt.Sprintf(`{"name":"Claude Account B","expected_auth_indexes":[%q]}`, itemB.MembershipTokens[0]))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename claude-1 = %d %s", resp.StatusCode, payload)
	}

	// Toggle second sibling group disabled without affecting the first sibling.
	resp, payload = doJSON(t, fixture.client, http.MethodPatch, providersURL+"/status?connection=true",
		fmt.Sprintf(`{"family":"claude","index":1,"disabled":true,"expected_auth_indexes":[%q]}`, itemB.MembershipTokens[0]))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("toggle claude-1 = %d %s", resp.StatusCode, payload)
	}

	fixture.state.mu.Lock()
	groupA := fixture.state.storedGroups["claude"][0]
	groupB := fixture.state.storedGroups["claude"][1]
	liveA := fixture.state.claudeProviders[0]
	liveB := fixture.state.claudeProviders[1]
	fixture.state.mu.Unlock()
	if isExcludedAll(groupA) || isExcludedAll(liveA) {
		t.Fatalf("sibling group A was unexpectedly disabled: group=%#v live=%#v", groupA, liveA)
	}
	if !isExcludedAll(groupB) || !isExcludedAll(liveB) {
		t.Fatalf("sibling group B was not disabled: group=%#v live=%#v", groupB, liveB)
	}
}

func TestCompatSingleKeyRotationPreservesAccountIDWithoutCopyingMultiKey(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	fixture.state.mu.Lock()
	fixture.state.oaiProviders = []map[string]any{
		{
			"name":       "solo-relay",
			"base-url":   "https://solo.example.test/v1",
			"account-id": "org-default",
			"api-key-entries": []map[string]any{
				{
					"api-key":    "sk-solo-old",
					"auth-index": "solo-ax-1",
					"account-id": "acct-sole-key",
					"proxy-url":  "http://proxy-solo.test",
					"weight":     float64(7),
					"connection-pool": map[string]any{
						"max-idle-conns-per-host": float64(4),
					},
				},
			},
		},
		{
			"name":     "multi-relay",
			"base-url": "https://multi.example.test/v1",
			"api-key-entries": []map[string]any{
				{"api-key": "sk-multi-1", "auth-index": "multi-ax-1", "account-id": "acct-first", "proxy-url": "http://proxy-1.test", "weight": float64(3)},
				{"api-key": "sk-multi-2", "auth-index": "multi-ax-2", "account-id": "acct-second"},
			},
		},
	}
	fixture.state.mu.Unlock()
	providersURL := fixture.baseURL + "/omc/api/v1/management/providers"

	// 1. Rotating the sole key via top-level api_key preserves its per-key settings.
	resp, payload := doJSON(t, fixture.client, http.MethodPut, providersURL+"/openai-compat-0?connection=true", `{
		"family":"openai-compatibility",
		"name":"Solo Relay",
		"expected_name":"solo-relay",
		"expected_auth_indexes":["solo-ax-1"],
		"base_url":"https://solo.example.test/v1",
		"api_key":"sk-solo-rotated"
	}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("single-key rotation = %d %s", resp.StatusCode, payload)
	}
	fixture.state.mu.Lock()
	soloEntries := anyList(fixture.state.oaiProviders[0]["api-key-entries"])
	fixture.state.mu.Unlock()
	if len(soloEntries) != 1 {
		t.Fatalf("solo rotated keys = %#v, want 1 entry", soloEntries)
	}
	soloFirst := soloEntries[0].(map[string]any)
	soloPool, _ := soloFirst["connection-pool"].(map[string]any)
	if soloFirst["api-key"] != "sk-solo-rotated" ||
		soloFirst["account-id"] != "acct-sole-key" ||
		soloFirst["proxy-url"] != "http://proxy-solo.test" ||
		soloFirst["weight"] != float64(7) ||
		soloPool["max-idle-conns-per-host"] != float64(4) {
		t.Fatalf("solo rotated key = %#v, want preserved account-id, proxy-url, weight, and connection-pool", soloFirst)
	}

	// 2. Replacing a multi-key compat provider via top-level api_key does not copy another key's account-id.
	resp, payload = doJSON(t, fixture.client, http.MethodPut, providersURL+"/openai-compat-1?connection=true", `{
		"family":"openai-compatibility",
		"name":"Multi Relay",
		"expected_name":"multi-relay",
		"expected_auth_indexes":["multi-ax-1","multi-ax-2"],
		"base_url":"https://multi.example.test/v1",
		"api_key":"sk-multi-replacement"
	}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("multi-key replacement = %d %s", resp.StatusCode, payload)
	}
	fixture.state.mu.Lock()
	multiEntries := anyList(fixture.state.oaiProviders[1]["api-key-entries"])
	fixture.state.mu.Unlock()
	if len(multiEntries) != 1 {
		t.Fatalf("multi replaced keys = %#v, want 1 entry", multiEntries)
	}
	multiFirst := multiEntries[0].(map[string]any)
	if multiFirst["api-key"] != "sk-multi-replacement" {
		t.Fatalf("multi replaced key = %#v", multiFirst)
	}
	if got, ok := multiFirst["account-id"]; ok && got != "" {
		t.Fatalf("multi-key replacement unexpectedly copied account-id: %#v", multiFirst)
	}

	// 3. Unconfirmed legacy (non-connection, no expected_auth_indexes) sole-key replacement stays
	// key-only rather than inheriting the live key's proxy, pool, weight, or account-id.
	resp, payload = doJSON(t, fixture.client, http.MethodPut, providersURL+"/openai-compat-0", `{
		"family":"openai-compatibility",
		"name":"Solo Relay",
		"base_url":"https://solo.example.test/v1",
		"api_key":"sk-solo-unconfirmed"
	}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unconfirmed legacy single-key replacement = %d %s", resp.StatusCode, payload)
	}
	fixture.state.mu.Lock()
	unconfirmedEntries := anyList(fixture.state.oaiProviders[0]["api-key-entries"])
	fixture.state.mu.Unlock()
	if len(unconfirmedEntries) != 1 {
		t.Fatalf("unconfirmed replaced keys = %#v, want 1 entry", unconfirmedEntries)
	}
	unconfirmedFirst := unconfirmedEntries[0].(map[string]any)
	if unconfirmedFirst["api-key"] != "sk-solo-unconfirmed" {
		t.Fatalf("unconfirmed replaced key = %#v", unconfirmedFirst)
	}
	for _, field := range []string{"account-id", "proxy-url", "weight", "connection-pool"} {
		if val, exists := unconfirmedFirst[field]; exists && val != "" && val != nil {
			t.Fatalf("unconfirmed legacy replacement inherited %s: %#v", field, unconfirmedFirst)
		}
	}

	// 4. Same-family keys-array rotation: an unconfirmed legacy caller rotating a key via
	// source_index without expected_auth_indexes does not inherit another credential's
	// account-id when account_id is omitted, whereas a confirmed caller preserves it and
	// an explicit account_id still applies.
	fixture.state.mu.Lock()
	fixture.state.oaiProviders[0]["api-key-entries"] = []map[string]any{
		{"api-key": "sk-live-a", "auth-index": "live-ax-a", "account-id": "acct-live-a"},
		{"api-key": "sk-live-b", "auth-index": "live-ax-b", "account-id": "acct-live-b"},
	}
	fixture.state.mu.Unlock()

	resp, payload = doJSON(t, fixture.client, http.MethodPut, providersURL+"/openai-compat-0", `{
		"family":"openai-compatibility",
		"name":"Solo Relay",
		"base_url":"https://solo.example.test/v1",
		"keys":[
			{"source_index":0,"api_key":"sk-rotated-unconfirmed"},
			{"source_index":1,"api_key":"sk-rotated-explicit","account_id":"acct-explicit"}
		]
	}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unconfirmed legacy keys-array rotation = %d %s", resp.StatusCode, payload)
	}
	fixture.state.mu.Lock()
	rotatedEntries := anyList(fixture.state.oaiProviders[0]["api-key-entries"])
	fixture.state.mu.Unlock()
	if len(rotatedEntries) != 2 {
		t.Fatalf("rotated keys = %#v, want 2 entries", rotatedEntries)
	}
	rot0 := rotatedEntries[0].(map[string]any)
	rot1 := rotatedEntries[1].(map[string]any)
	if got, exists := rot0["account-id"]; exists && got != "" {
		t.Fatalf("unconfirmed legacy keys-array rotation inherited account-id: %#v", rot0)
	}
	if rot1["account-id"] != "acct-explicit" {
		t.Fatalf("explicit account-id on legacy keys-array rotation = %#v, want acct-explicit", rot1)
	}

	// Confirmed keys-array rotation (with expected_auth_indexes) preserves account-id when omitted.
	fixture.state.mu.Lock()
	fixture.state.oaiProviders[0]["api-key-entries"] = []map[string]any{
		{"api-key": "sk-live-c", "auth-index": "live-ax-c", "account-id": "acct-live-c"},
	}
	fixture.state.mu.Unlock()

	resp, payload = doJSON(t, fixture.client, http.MethodPut, providersURL+"/openai-compat-0", `{
		"family":"openai-compatibility",
		"name":"Solo Relay",
		"expected_auth_indexes":["live-ax-c"],
		"base_url":"https://solo.example.test/v1",
		"keys":[{"source_index":0,"api_key":"sk-rotated-confirmed"}]
	}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("confirmed legacy keys-array rotation = %d %s", resp.StatusCode, payload)
	}
	fixture.state.mu.Lock()
	confirmedEntries := anyList(fixture.state.oaiProviders[0]["api-key-entries"])
	fixture.state.mu.Unlock()
	confirmedFirst := confirmedEntries[0].(map[string]any)
	if confirmedFirst["api-key"] != "sk-rotated-confirmed" || confirmedFirst["account-id"] != "acct-live-c" {
		t.Fatalf("confirmed keys-array rotation = %#v, want preserved acct-live-c", confirmedFirst)
	}

	// 5. Legacy native same-family rotation without expected_auth_index(es) does not inherit
	// the previous credential's account-id when omitted, while confirmed rotation preserves it.
	fixture.state.mu.Lock()
	fixture.state.storedGroups = map[string][]map[string]any{
		"claude": {
			{
				"name":     "claude-rot",
				"base-url": "https://relay.example.test/v1",
				"keys": []any{
					map[string]any{"api-key": "sk-cl-orig", "account-id": "acct-cl-orig"},
				},
			},
		},
	}
	fixture.state.claudeProviders = flattenGroups("claude", fixture.state.storedGroups["claude"], []map[string]any{
		{"api-key": "sk-cl-orig", "auth-index": "cl-ax-orig"},
	})
	fixture.state.mu.Unlock()

	resp, payload = doJSON(t, fixture.client, http.MethodPut, providersURL+"/claude-0", `{
		"family":"claude",
		"name":"claude-rot",
		"base_url":"https://relay.example.test/v1",
		"api_key":"sk-cl-unconfirmed"
	}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unconfirmed legacy native rotation = %d %s", resp.StatusCode, payload)
	}
	fixture.state.mu.Lock()
	clAfterUnconfirmed := fixture.state.claudeProviders[0]
	fixture.state.mu.Unlock()
	if got, exists := clAfterUnconfirmed["account-id"]; exists && got != "" {
		t.Fatalf("unconfirmed legacy native rotation inherited account-id: %#v", clAfterUnconfirmed)
	}

	// Confirmed native rotation preserves account-id when omitted.
	fixture.state.mu.Lock()
	fixture.state.storedGroups["claude"][0]["keys"] = []any{
		map[string]any{"api-key": "sk-cl-confirmed-src", "account-id": "acct-cl-keep"},
	}
	fixture.state.claudeProviders = flattenGroups("claude", fixture.state.storedGroups["claude"], []map[string]any{
		{"api-key": "sk-cl-confirmed-src", "auth-index": "cl-ax-keep"},
	})
	fixture.state.mu.Unlock()

	resp, payload = doJSON(t, fixture.client, http.MethodPut, providersURL+"/claude-0", `{
		"family":"claude",
		"name":"claude-rot",
		"expected_auth_index":"cl-ax-keep",
		"base_url":"https://relay.example.test/v1",
		"api_key":"sk-cl-confirmed-next"
	}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("confirmed legacy native rotation = %d %s", resp.StatusCode, payload)
	}
	fixture.state.mu.Lock()
	clAfterConfirmed := fixture.state.claudeProviders[0]
	fixture.state.mu.Unlock()
	if clAfterConfirmed["account-id"] != "acct-cl-keep" {
		t.Fatalf("confirmed legacy native rotation = %#v, want acct-cl-keep", clAfterConfirmed)
	}

	// 6. Unindexed compat entries differing only in account-id produce distinct membership tokens,
	// so stale expected_auth_indexes after shifting entries are refused on rotation (409).
	fixture.state.mu.Lock()
	fixture.state.oaiProviders[0]["api-key-entries"] = []map[string]any{
		{"api-key": "sk-unindexed-dup", "account-id": "acct-first"},
		{"api-key": "sk-unindexed-dup", "account-id": "acct-second"},
	}
	fixture.state.mu.Unlock()

	listResp, listBody := getJSON(t, fixture.client, providersURL+"?connection=true")
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("list unindexed compat = %d %s", listResp.StatusCode, listBody)
	}
	var unindexedList ManagementProviderListResponseDTO
	if err := json.Unmarshal(listBody, &unindexedList); err != nil {
		t.Fatal(err)
	}
	var soloTokens []string
	for _, p := range unindexedList.Providers {
		if p.ID == "openai-compat-0" {
			soloTokens = p.MembershipTokens
			break
		}
	}
	if len(soloTokens) != 2 || soloTokens[0] == "" || soloTokens[1] == "" || soloTokens[0] == soloTokens[1] {
		t.Fatalf("expected distinct unindexed compat membership_tokens for distinct account-ids, got %#v", soloTokens)
	}
	// Simulate concurrent swap of the two entries before a stale rotation arrives.
	fixture.state.mu.Lock()
	fixture.state.oaiProviders[0]["api-key-entries"] = []map[string]any{
		{"api-key": "sk-unindexed-dup", "account-id": "acct-second"},
		{"api-key": "sk-unindexed-dup", "account-id": "acct-first"},
	}
	fixture.state.mu.Unlock()

	assertStaleIdentityRefusal := func(label string, resp *http.Response, payload []byte) {
		t.Helper()
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("%s = %d %s, want 409", label, resp.StatusCode, payload)
		}
		var errBody struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		if err := json.Unmarshal(payload, &errBody); err != nil {
			t.Fatalf("%s decode refusal %q: %v", label, payload, err)
		}
		if errBody.Code != providerStaleIdentityCode || strings.TrimSpace(errBody.Error) == "" {
			t.Fatalf("%s refusal body = %+v, want code=%q and nonempty error", label, errBody, providerStaleIdentityCode)
		}
	}

	resp, payload = doJSON(t, fixture.client, http.MethodPut, providersURL+"/openai-compat-0", fmt.Sprintf(`{
		"family":"openai-compatibility",
		"name":"Solo Relay",
		"expected_auth_indexes":[%q,%q],
		"base_url":"https://solo.example.test/v1",
		"keys":[
			{"source_index":0,"api_key":"sk-rotated-stale"},
			{"source_index":1,"api_key":""}
		]
	}`, soloTokens[0], soloTokens[1]))
	assertStaleIdentityRefusal("stale unindexed compat rotation", resp, payload)

	// Duplicate unindexed entries with identical account-id are also refused on legacy confirmed rotation.
	fixture.state.mu.Lock()
	fixture.state.oaiProviders[0]["api-key-entries"] = []map[string]any{
		{"api-key": "sk-unindexed-same", "account-id": "acct-same"},
		{"api-key": "sk-unindexed-same", "account-id": "acct-same"},
	}
	fixture.state.mu.Unlock()
	listResp, listBody = getJSON(t, fixture.client, providersURL+"?connection=true")
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("list duplicate unindexed compat = %d %s", listResp.StatusCode, listBody)
	}
	unindexedList = ManagementProviderListResponseDTO{}
	if err := json.Unmarshal(listBody, &unindexedList); err != nil {
		t.Fatal(err)
	}
	soloTokens = nil
	for _, p := range unindexedList.Providers {
		if p.ID == "openai-compat-0" {
			soloTokens = p.MembershipTokens
			break
		}
	}
	resp, payload = doJSON(t, fixture.client, http.MethodPut, providersURL+"/openai-compat-0", fmt.Sprintf(`{
		"family":"openai-compatibility",
		"name":"Solo Relay",
		"expected_auth_indexes":[%q,%q],
		"base_url":"https://solo.example.test/v1",
		"keys":[
			{"source_index":0,"api_key":"sk-rotated-dup"},
			{"source_index":1,"api_key":""}
		]
	}`, soloTokens[0], soloTokens[1]))
	assertStaleIdentityRefusal("ambiguous duplicate unindexed compat rotation", resp, payload)

	// 7. Legacy positional account-id relabel with omitted api_key requires membership confirmation.
	fixture.state.mu.Lock()
	fixture.state.oaiProviders[0]["api-key-entries"] = []map[string]any{
		{"api-key": "sk-relabel-live", "auth-index": "rel-ax-1", "account-id": "acct-before"},
	}
	fixture.state.mu.Unlock()

	resp, payload = doJSON(t, fixture.client, http.MethodPut, providersURL+"/openai-compat-0", `{
		"family":"openai-compatibility",
		"name":"Solo Relay",
		"base_url":"https://solo.example.test/v1",
		"keys":[{"source_index":0,"api_key":"","account_id":"acct-after"}]
	}`)
	assertStaleIdentityRefusal("unconfirmed positional compat account-id relabel", resp, payload)

	resp, payload = doJSON(t, fixture.client, http.MethodPut, providersURL+"/openai-compat-0", `{
		"family":"openai-compatibility",
		"name":"Solo Relay",
		"expected_auth_indexes":["rel-ax-1"],
		"base_url":"https://solo.example.test/v1",
		"keys":[{"source_index":0,"api_key":"","account_id":"acct-after"}]
	}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("confirmed positional compat account-id relabel = %d %s", resp.StatusCode, payload)
	}
	fixture.state.mu.Lock()
	relabelledCompat := anyList(fixture.state.oaiProviders[0]["api-key-entries"])[0].(map[string]any)
	fixture.state.mu.Unlock()
	if relabelledCompat["account-id"] != "acct-after" {
		t.Fatalf("confirmed positional relabel = %#v, want acct-after", relabelledCompat)
	}

	// Legacy native positional account-id relabel without api_key also requires confirmation.
	resp, payload = doJSON(t, fixture.client, http.MethodPut, providersURL+"/claude-0", `{
		"family":"claude",
		"name":"claude-rot",
		"base_url":"https://relay.example.test/v1",
		"keys":[{"api_key":"","account_id":"acct-cl-relabel"}]
	}`)
	assertStaleIdentityRefusal("unconfirmed positional native account-id relabel", resp, payload)

	// 8. Native connection (?connection=true) secretless positional account-id relabels require
	// membership confirmation (both explicit source_index and implicit sole-key fallback), while
	// unchanged labels and confirmed relabels succeed.
	fixture.state.mu.Lock()
	fixture.state.storedGroups["claude"] = []map[string]any{
		{
			"name":     "claude-conn-relabel",
			"base-url": "https://relay.example.test/v1",
			"keys": []any{
				map[string]any{"api-key": "sk-cl-conn-1", "account-id": "acct-before"},
			},
		},
	}
	fixture.state.claudeProviders = flattenGroups("claude", fixture.state.storedGroups["claude"], []map[string]any{
		{"api-key": "sk-cl-conn-1", "auth-index": "cl-conn-ax-1"},
	})
	fixture.state.mu.Unlock()

	// Explicit source_index + blank api_key + changed account_id without membership tokens -> 409.
	resp, payload = doJSON(t, fixture.client, http.MethodPut, providersURL+"/claude-0?connection=true", `{
		"family":"claude",
		"name":"claude-conn-relabel",
		"base_url":"https://relay.example.test/v1",
		"keys":[{"source_index":0,"api_key":"","account_id":"acct-after"}]
	}`)
	assertStaleIdentityRefusal("unconfirmed native connection source_index account-id relabel", resp, payload)

	// Implicit sole-key fallback (no source_index) + blank api_key + changed account_id -> 409.
	resp, payload = doJSON(t, fixture.client, http.MethodPut, providersURL+"/claude-0?connection=true", `{
		"family":"claude",
		"name":"claude-conn-relabel",
		"base_url":"https://relay.example.test/v1",
		"keys":[{"api_key":"","account_id":"acct-after"}]
	}`)
	assertStaleIdentityRefusal("unconfirmed native connection sole-key account-id relabel", resp, payload)

	// Unchanged label without membership tokens succeeds.
	resp, payload = doJSON(t, fixture.client, http.MethodPut, providersURL+"/claude-0?connection=true", `{
		"family":"claude",
		"name":"claude-conn-relabel",
		"base_url":"https://relay.example.test/v1",
		"keys":[{"source_index":0,"api_key":"","account_id":"acct-before"}]
	}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unchanged native connection account-id save = %d %s", resp.StatusCode, payload)
	}

	// Confirmed relabel with expected_auth_indexes succeeds.
	resp, payload = doJSON(t, fixture.client, http.MethodPut, providersURL+"/claude-0?connection=true", `{
		"family":"claude",
		"name":"claude-conn-relabel",
		"expected_auth_indexes":["cl-conn-ax-1"],
		"base_url":"https://relay.example.test/v1",
		"keys":[{"source_index":0,"api_key":"","account_id":"acct-after"}]
	}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("confirmed native connection account-id relabel = %d %s", resp.StatusCode, payload)
	}

	// 9. Routing credential identity token stays invariant to account-id changes.
	tokNoAcct := fixture.handler.routingCompatKeyToken("Solo Relay", management.APIKeyEntry{APIKey: "sk-route-1"})
	tokWithAcct := fixture.handler.routingCompatKeyToken("Solo Relay", management.APIKeyEntry{APIKey: "sk-route-1", AccountID: "acct-route-a"})
	if tokNoAcct == "" || tokNoAcct != tokWithAcct {
		t.Fatalf("routingCompatKeyToken changed with account-id: %q vs %q", tokNoAcct, tokWithAcct)
	}
}

func TestStateCoordinatorDisabledCompatAccountIDMembershipTokenRoundTrip(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	fixture.state.mu.Lock()
	fixture.state.oaiProviders = []map[string]any{
		{
			"name":       "disabled-acct-relay",
			"base-url":   "https://disabled.example.test/v1",
			"disabled":   true,
			"account-id": "org-default",
			"api-key-entries": []map[string]any{
				{"api-key": "sk-disabled-1", "account-id": "acct-disabled-a"},
				{"api-key": "sk-disabled-2"},
			},
		},
	}
	fixture.state.mu.Unlock()

	if err := fixture.handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
		RefreshInterval: time.Hour,
	}); err != nil {
		t.Fatalf("EnableStateCoordinator failed: %v", err)
	}
	t.Cleanup(func() { fixture.handler.CloseStateCoordinator(context.Background()) })

	providersURL := fixture.baseURL + "/omc/api/v1/management/providers"
	listResp, listBody := getJSON(t, fixture.client, providersURL+"?connection=true")
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("coordinator list = %d %s", listResp.StatusCode, listBody)
	}
	var list ManagementProviderListResponseDTO
	if err := json.Unmarshal(listBody, &list); err != nil {
		t.Fatal(err)
	}
	var item *ProviderItemDTO
	for i := range list.Providers {
		if list.Providers[i].ID == "openai-compat-0" {
			item = &list.Providers[i]
			break
		}
	}
	if item == nil || len(item.MembershipTokens) != 2 ||
		!strings.HasPrefix(item.MembershipTokens[0], "hmac:") ||
		!strings.HasPrefix(item.MembershipTokens[1], "hmac:") {
		t.Fatalf("coordinator disabled compat item = %+v, want 2 hmac membership tokens", item)
	}

	// Saving the disabled connection back with the coordinator-projected membership tokens must succeed
	// for both per-key override and inheriting keys.
	resp, payload := doJSON(t, fixture.client, http.MethodPut, providersURL+"/openai-compat-0?connection=true", fmt.Sprintf(`{
		"family":"openai-compatibility",
		"name":"disabled-acct-relay",
		"expected_name":"disabled-acct-relay",
		"expected_auth_indexes":[%q,%q],
		"base_url":"https://disabled.example.test/v1",
		"disabled":true,
		"keys":[
			{"source_index":0,"api_key":""},
			{"source_index":1,"api_key":""}
		]
	}`, item.MembershipTokens[0], item.MembershipTokens[1]))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save disabled compat with coordinator membership token = %d %s", resp.StatusCode, payload)
	}
	fixture.state.mu.Lock()
	savedKeys := anyList(fixture.state.oaiProviders[0]["api-key-entries"])
	fixture.state.mu.Unlock()
	savedKey0 := savedKeys[0].(map[string]any)
	savedKey1 := savedKeys[1].(map[string]any)
	if savedKey0["account-id"] != "acct-disabled-a" {
		t.Fatalf("saved disabled compat key 0 = %#v, want account-id=acct-disabled-a", savedKey0)
	}
	if got, exists := savedKey1["account-id"]; exists && got != "" {
		t.Fatalf("saved disabled compat inheriting key 1 = %#v, want omitted account-id", savedKey1)
	}
}
