package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// credentialPolicyUpstream is a CPA holding one credential whose stored file a
// fields patch edits the way CPA does: keys are canonicalised first, and a null
// retry count removes the key.
type credentialPolicyUpstream struct {
	mu            sync.Mutex
	stored        map[string]any
	refreshStatus int
}

func (u *credentialPolicyUpstream) serve(t *testing.T) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		u.mu.Lock()
		defer u.mu.Unlock()
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/v8/management/credentials":
			_, _ = writer.Write([]byte(`{"files":[{"name":"codex.json","auth_index":"idx-1","type":"codex","provider":"codex","status":"ok"}]}`))
		case "/v8/management/credentials/download":
			_ = json.NewEncoder(writer).Encode(u.stored)
		case "/v8/management/credentials/fields":
			var patch map[string]any
			if err := json.NewDecoder(request.Body).Decode(&patch); err != nil {
				t.Errorf("decode fields patch: %v", err)
			}
			delete(patch, "name")
			// CPA rewrites a file's hyphenated keys to their canonical names before patching it.
			for key, value := range u.stored {
				if canonical := strings.ReplaceAll(key, "-", "_"); canonical != key {
					delete(u.stored, key)
					u.stored[canonical] = value
				}
			}
			for key, value := range patch {
				if value == nil {
					delete(u.stored, key)
				} else {
					u.stored[key] = value
				}
			}
			_, _ = writer.Write([]byte(`{"status":"ok"}`))
		case "/v8/management/credentials/refresh":
			if u.refreshStatus != http.StatusOK {
				writer.WriteHeader(u.refreshStatus)
				_, _ = writer.Write([]byte(`{"error":"token endpoint said: invalid_grant for PROVIDER-SIDE-DETAIL"}`))
				return
			}
			_, _ = writer.Write([]byte(`{"ok":true,"auth":{"id":"codex.json","metadata":{"refresh_token":"RENEWED-TOKEN-SECRET"}}}`))
		default:
			_, _ = writer.Write([]byte(`{"status":"ok"}`))
		}
	}
}

func TestCredentialPolicyFieldsRoundTrip(t *testing.T) {
	t.Parallel()
	upstream := &credentialPolicyUpstream{stored: map[string]any{
		"type": "codex", "refresh_token": "STORED-TOKEN-SECRET", "request-retry": float64(4),
		"request-scoped-errors": []any{map[string]any{"status": float64(500), "match": []any{" boom "}, "action": "continue"}},
	}}
	client, baseURL, recorder := startAuthFilesTestServer(t, "management-secret-value", upstream.serve(t))
	base := baseURL + "/omc/api/v1/management/auth-files"

	// A file CPA wrote with its own hyphenated names reads the same as a patched one.
	response, raw := doJSON(t, client, http.MethodGet, base+"/safe-fields?name=codex.json&auth_index=idx-1", "")
	var safe managementAuthFileSafeFields
	if err := json.Unmarshal(raw, &safe); err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("safe fields = %d %s", response.StatusCode, raw)
	}
	if safe.RequestRetry == nil || *safe.RequestRetry != 4 || len(safe.ErrorRules) != 1 || safe.ErrorRules[0].Match[0] != " boom " {
		t.Fatalf("stored policy = %+v, want the retry count and the rule with its pattern verbatim", safe)
	}

	body := `{"name":"codex.json","auth_index":"idx-1","request_retry":0,"request_scoped_errors":[
		{"status":429,"match":["quota"],"match_regex":["rate.?limit"],"action":" Stop-And-Cooldown "}]}`
	response, raw = doJSON(t, client, http.MethodPatch, base+"/fields", body)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("fields patch = %d %s", response.StatusCode, raw)
	}
	var forwarded map[string]any
	if err := json.Unmarshal([]byte(recorder.last(t, http.MethodPatch, "/v8/management/credentials/fields").Body), &forwarded); err != nil {
		t.Fatal(err)
	}
	rule := anyList(forwarded["request_scoped_errors"])[0].(map[string]any)
	if forwarded["request_retry"] != float64(0) || rule["action"] != "stop-and-cooldown" || fmt.Sprint(rule["match-regexr"]) != "[rate.?limit]" {
		t.Fatalf("forwarded = %#v, want an explicit 0 and the rule under CPA's field names", forwarded)
	}
	if _, hasConsoleName := rule["match_regex"]; hasConsoleName {
		t.Fatalf("forwarded rule = %#v, want only CPA's field names", rule)
	}
	var mutation struct {
		Fields managementAuthFileSafeFields `json:"fields"`
	}
	if err := json.Unmarshal(raw, &mutation); err != nil {
		t.Fatal(err)
	}
	if mutation.Fields.RequestRetry == nil || *mutation.Fields.RequestRetry != 0 || len(mutation.Fields.ErrorRules) != 1 || mutation.Fields.ErrorRules[0].MatchRegex[0] != "rate.?limit" {
		t.Fatalf("read back = %+v, want the saved policy", mutation.Fields)
	}
	if strings.Contains(string(raw), "STORED-TOKEN-SECRET") {
		t.Fatalf("fields patch leaked the stored token: %s", raw)
	}

	// Null inherits the retry count and an empty list clears the rules.
	response, raw = doJSON(t, client, http.MethodPatch, base+"/fields", `{"name":"codex.json","auth_index":"idx-1","request_retry":null,"request_scoped_errors":[]}`)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("clearing patch = %d %s", response.StatusCode, raw)
	}
	var cleared struct {
		Fields managementAuthFileSafeFields `json:"fields"`
	}
	if err := json.Unmarshal(raw, &cleared); err != nil {
		t.Fatal(err)
	}
	if cleared.Fields.RequestRetry != nil || len(cleared.Fields.ErrorRules) != 0 {
		t.Fatalf("read back = %+v, want the policy cleared", cleared.Fields)
	}
}

func TestCredentialHTTPToWebsocketsRoundTripAndCodexGating(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	codexStored := map[string]any{"type": "codex", "http-to-websockets": true, "websockets": false, "refresh_token": "SYNTHETIC-SECRET"}
	claudeStored := map[string]any{"type": "claude", "http_to_websockets": true, "websockets": true}
	shouldDropWrite := false
	client, baseURL, recorder := startAuthFilesTestServer(t, "management-secret-value", func(writer http.ResponseWriter, request *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/v8/management/credentials":
			_, _ = writer.Write([]byte(`{"files":[{"name":"codex.json","auth_index":"cx-1","type":"codex","provider":"codex","status":"ok"},{"name":"claude.json","auth_index":"cl-1","type":"claude","provider":"claude","status":"ok"}]}`))
		case "/v8/management/credentials/download":
			if request.URL.Query().Get("name") == "claude.json" {
				_ = json.NewEncoder(writer).Encode(claudeStored)
				return
			}
			_ = json.NewEncoder(writer).Encode(codexStored)
		case "/v8/management/credentials/fields":
			var patch map[string]any
			if err := json.NewDecoder(request.Body).Decode(&patch); err != nil {
				t.Errorf("decode patch: %v", err)
			}
			if !shouldDropWrite && patch["name"] == "codex.json" {
				if v, ok := patch["http_to_websockets"]; ok {
					delete(codexStored, "http-to-websockets")
					codexStored["http_to_websockets"] = v
				}
			}
			_, _ = writer.Write([]byte(`{"status":"ok"}`))
		default:
			_, _ = writer.Write([]byte(`{"status":"ok"}`))
		}
	})
	base := baseURL + "/omc/api/v1/management/auth-files"

	// Codex credential projects http_to_websockets (including kebab-case stored form).
	response, raw := doJSON(t, client, http.MethodGet, base+"/safe-fields?name=codex.json&auth_index=cx-1", "")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("codex safe-fields = %d %s", response.StatusCode, raw)
	}
	var codexSafe managementAuthFileSafeFields
	if err := json.Unmarshal(raw, &codexSafe); err != nil {
		t.Fatal(err)
	}
	if codexSafe.HTTPToWebsockets == nil || !*codexSafe.HTTPToWebsockets {
		t.Fatalf("codex safe fields = %+v, want http_to_websockets=true", codexSafe)
	}

	// Legacy CPA string booleans ("true" / "false") project the same as native booleans;
	// an explicitly present canonical key wins even when unparseable.
	for _, tc := range []struct {
		name string
		raw  string
		want bool
	}{
		{"snake_string_true", `{"type":"codex","http_to_websockets":"true"}`, true},
		{"kebab_string_true", `{"type":"codex","http-to-websockets":" TRUE "}`, true},
		{"snake_string_false_overrides_kebab_true", `{"type":"codex","http_to_websockets":"false","http-to-websockets":"true"}`, false},
		{"invalid_canonical_blocks_kebab_alias", `{"type":"codex","http_to_websockets":"maybe","http-to-websockets":"true"}`, false},
	} {
		projected, err := projectManagementAuthFileSafeFields("codex.json", []byte(tc.raw))
		if err != nil {
			t.Fatalf("%s: unexpected err %v", tc.name, err)
		}
		if projected.HTTPToWebsockets == nil || *projected.HTTPToWebsockets != tc.want {
			t.Fatalf("%s: projected = %+v, want http_to_websockets=%v", tc.name, projected, tc.want)
		}
	}

	// Non-Codex provider takes precedence over a stale type=codex, matching CredentialPolicyFieldsApplicable.
	mismatched, err := projectManagementAuthFileSafeFields("claude-with-codex-type.json", []byte(`{"provider":"claude","type":"codex","use_siwc":true,"http_to_websockets":true}`))
	if err != nil {
		t.Fatalf("mismatched provider/type err = %v", err)
	}
	if mismatched.UseSIWC != nil || mismatched.HTTPToWebsockets != nil {
		t.Fatalf("mismatched provider=claude/type=codex leaked Codex-only fields: %+v", mismatched)
	}

	// Non-Codex credential omits http_to_websockets from projection even if raw file carries it.
	response, raw = doJSON(t, client, http.MethodGet, base+"/safe-fields?name=claude.json&auth_index=cl-1", "")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("claude safe-fields = %d %s", response.StatusCode, raw)
	}
	if strings.Contains(string(raw), `"http_to_websockets"`) {
		t.Fatalf("claude safe-fields leaked http_to_websockets: %s", raw)
	}

	// Patching codex credential with kebab-case alias canonicalises to http_to_websockets and verifies readback.
	response, raw = doJSON(t, client, http.MethodPatch, base+"/fields", `{"name":"codex.json","auth_index":"cx-1","http-to-websockets":false}`)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("codex disable patch = %d %s", response.StatusCode, raw)
	}
	var forwarded map[string]any
	if err := json.Unmarshal([]byte(recorder.last(t, http.MethodPatch, "/v8/management/credentials/fields").Body), &forwarded); err != nil {
		t.Fatal(err)
	}
	if _, hasKebab := forwarded["http-to-websockets"]; hasKebab || forwarded["http_to_websockets"] != false {
		t.Fatalf("forwarded = %#v, want canonical http_to_websockets=false", forwarded)
	}
	var mutation struct {
		Fields managementAuthFileSafeFields `json:"fields"`
	}
	if err := json.Unmarshal(raw, &mutation); err != nil {
		t.Fatal(err)
	}
	if mutation.Fields.HTTPToWebsockets == nil || *mutation.Fields.HTTPToWebsockets {
		t.Fatalf("readback fields = %+v, want http_to_websockets=false", mutation.Fields)
	}

	// Dropped write on older CPA fails closed with 502 instead of claiming saved.
	mu.Lock()
	shouldDropWrite = true
	mu.Unlock()
	response, raw = doJSON(t, client, http.MethodPatch, base+"/fields", `{"name":"codex.json","auth_index":"cx-1","http_to_websockets":true}`)
	if response.StatusCode != http.StatusBadGateway {
		t.Fatalf("unverified write = %d %s, want 502", response.StatusCode, raw)
	}

	// Non-Codex credential, null, non-boolean, and duplicate alias spellings are rejected with 400 before CPA writes.
	beforeCount := len(recorder.all())
	for _, payload := range []string{
		`{"name":"claude.json","auth_index":"cl-1","http_to_websockets":true}`,
		`{"name":"codex.json","auth_index":"cx-1","http_to_websockets":null}`,
		`{"name":"codex.json","auth_index":"cx-1","http_to_websockets":"true"}`,
		`{"name":"codex.json","auth_index":"cx-1","http_to_websockets":true,"http-to-websockets":false}`,
	} {
		response, raw = doJSON(t, client, http.MethodPatch, base+"/fields", payload)
		if response.StatusCode != http.StatusBadRequest {
			t.Fatalf("invalid payload %s = %d %s, want 400", payload, response.StatusCode, raw)
		}
	}
	for _, req := range recorder.all()[beforeCount:] {
		if req.Method == http.MethodPatch {
			t.Fatalf("rejected payload reached CPA PATCH: %#v", req)
		}
	}
}

func TestCredentialPolicyFieldsRefuseWhatCPAWouldSkip(t *testing.T) {
	t.Parallel()
	upstream := &credentialPolicyUpstream{stored: map[string]any{"type": "codex"}}
	client, baseURL, recorder := startAuthFilesTestServer(t, "management-secret-value", upstream.serve(t))
	base := baseURL + "/omc/api/v1/management/auth-files"

	cases := map[string]string{
		`"request_retry":-1`:                                                                  "request_retry",
		`"request_retry":1.5`:                                                                 "request_retry",
		`"request_retry":"3"`:                                                                 "request_retry",
		`"request_scoped_errors":null`:                                                        "cannot be null",
		`"request_scoped_errors":{"status":429}`:                                              "array of rules",
		`"request_scoped_errors":[{"status":429,"action":"stop"}]`:                            "at least one",
		`"request_scoped_errors":[{"status":42,"match":["x"],"action":"stop"}]`:               "status",
		`"request_scoped_errors":[{"status":429,"match":["x"],"action":"retry"}]`:             "action",
		`"request_scoped_errors":[{"status":429,"match_regex":["("],"action":"stop"}]`:        "regular expression",
		`"request_scoped_errors":[{"status":429,"match":["x"],"action":"stop","headers":{}}]`: "array of rules",
		`"request_retry":1,"request-retry":2`:                                                 "same field",
		`"model_aliases":null`:                                                                "cannot be null",
		`"model_aliases":[{"name":"gpt-5","alias":""}]`:                                       "both required",
		`"model_aliases":[{"name":"gpt-5","alias":"gpt-5"}]`:                                  "must differ",
		`"model_aliases":[{"name":"a","alias":"x"},{"name":"b","alias":"X"}]`:                 "already used",
		`"model_aliases":[{"name":"a","alias":"x","headers":{}}]`:                             "array of aliases",
	}
	for fields, reason := range cases {
		response, raw := doJSON(t, client, http.MethodPatch, base+"/fields", `{"name":"codex.json","auth_index":"idx-1",`+fields+`}`)
		if response.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), reason) {
			t.Errorf("%s = %d %s, want 400 naming %q", fields, response.StatusCode, raw, reason)
		}
	}
	if count := recorder.count(http.MethodPatch, "/v8/management/credentials/fields"); count != 0 {
		t.Fatalf("CPA received %d field patches, want a refused one to send nothing", count)
	}
}

func TestCredentialRefreshReportsOnlyTheOutcome(t *testing.T) {
	t.Parallel()
	upstream := &credentialPolicyUpstream{stored: map[string]any{"type": "codex"}, refreshStatus: http.StatusOK}
	client, baseURL, recorder := startAuthFilesTestServer(t, "management-secret-value", upstream.serve(t))
	endpoint := baseURL + "/omc/api/v1/management/auth-files/refresh"

	response, raw := doJSON(t, client, http.MethodPost, endpoint, `{"name":"codex.json","auth_index":"idx-1"}`)
	if response.StatusCode != http.StatusOK || strings.TrimSpace(string(raw)) != `{"status":"ok"}` {
		t.Fatalf("refresh = %d %s, want the outcome alone", response.StatusCode, raw)
	}
	var forwarded map[string]any
	if err := json.Unmarshal([]byte(recorder.last(t, http.MethodPost, "/v8/management/credentials/refresh").Body), &forwarded); err != nil {
		t.Fatal(err)
	}
	if forwarded["name"] != "codex.json" || forwarded["auth_index"] != "idx-1" || forwarded["all"] != nil {
		t.Fatalf("forwarded = %#v, want the one credential and never all", forwarded)
	}

	// A selector that names no single credential never reaches CPA, which would
	// otherwise match by name alone.
	response, raw = doJSON(t, client, http.MethodPost, endpoint, `{"name":"codex.json","auth_index":"idx-9"}`)
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown credential = %d %s, want 404", response.StatusCode, raw)
	}
	if count := recorder.count(http.MethodPost, "/v8/management/credentials/refresh"); count != 1 {
		t.Fatalf("CPA received %d refreshes, want only the resolved one", count)
	}

	upstream.mu.Lock()
	upstream.refreshStatus = http.StatusInternalServerError
	upstream.mu.Unlock()
	response, raw = doJSON(t, client, http.MethodPost, endpoint, `{"name":"codex.json","auth_index":"idx-1"}`)
	if response.StatusCode < 500 {
		t.Fatalf("failed refresh = %d %s, want a gateway failure", response.StatusCode, raw)
	}
	if strings.Contains(string(raw), "PROVIDER-SIDE-DETAIL") {
		t.Fatalf("failed refresh leaked the provider's reason: %s", raw)
	}
}

func (r *cpaRecorder) count(method, path string) int {
	matched := 0
	for _, request := range r.all() {
		if request.Method == method && request.Path == path {
			matched++
		}
	}
	return matched
}

func TestCredentialModelAliasesRoundTrip(t *testing.T) {
	t.Parallel()
	upstream := &credentialPolicyUpstream{stored: map[string]any{
		"type": "codex", "refresh_token": "STORED-TOKEN-SECRET",
		"model-aliases": []any{map[string]any{"name": "gpt-5", "alias": "fast", "force-mapping": true}, map[string]any{"name": "glm-5", "alias": "GLM-5"}, map[string]any{"name": "same", "alias": "same"}},
	}}
	client, baseURL, recorder := startAuthFilesTestServer(t, "management-secret-value", upstream.serve(t))
	base := baseURL + "/omc/api/v1/management/auth-files"

	response, raw := doJSON(t, client, http.MethodGet, base+"/safe-fields?name=codex.json&auth_index=idx-1", "")
	var safe managementAuthFileSafeFields
	if err := json.Unmarshal(raw, &safe); err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("safe fields = %d %s", response.StatusCode, raw)
	}
	if len(safe.ModelAliases) != 2 || safe.ModelAliases[0].Alias != "fast" || !safe.ModelAliases[0].ForceMapping || safe.ModelAliases[1].Name != "glm-5" || safe.ModelAliases[1].Alias != "GLM-5" {
		t.Fatalf("stored aliases = %+v, want the aliases CPA applies", safe.ModelAliases)
	}

	body := `{"name":"codex.json","auth_index":"idx-1","model_aliases":[
		{"name":" gpt-5 ","alias":"fast","fork":true,"display_name":"Fast","force_mapping":true},{"name":"glm-5","alias":"GLM-5","fork":true}]}`
	response, raw = doJSON(t, client, http.MethodPatch, base+"/fields", body)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("fields patch = %d %s", response.StatusCode, raw)
	}
	var forwarded map[string]any
	if err := json.Unmarshal([]byte(recorder.last(t, http.MethodPatch, "/v8/management/credentials/fields").Body), &forwarded); err != nil {
		t.Fatal(err)
	}
	first := anyList(forwarded["model_aliases"])[0].(map[string]any)
	if first["name"] != "gpt-5" || first["display-name"] != "Fast" || first["force-mapping"] != true || first["fork"] != true {
		t.Fatalf("forwarded alias = %#v, want trimmed values under CPA's field names", first)
	}
	if _, hasConsoleName := first["force_mapping"]; hasConsoleName {
		t.Fatalf("forwarded alias = %#v, want only CPA's field names", first)
	}
	var mutation struct {
		Fields managementAuthFileSafeFields `json:"fields"`
	}
	if err := json.Unmarshal(raw, &mutation); err != nil {
		t.Fatal(err)
	}
	if len(mutation.Fields.ModelAliases) != 2 || mutation.Fields.ModelAliases[0].DisplayName != "Fast" || mutation.Fields.ModelAliases[1].Name != "glm-5" || mutation.Fields.ModelAliases[1].Alias != "GLM-5" {
		t.Fatalf("read back = %+v, want both saved aliases", mutation.Fields.ModelAliases)
	}
	if strings.Contains(string(raw), "STORED-TOKEN-SECRET") {
		t.Fatalf("fields patch leaked the stored token: %s", raw)
	}

	response, raw = doJSON(t, client, http.MethodPatch, base+"/fields", `{"name":"codex.json","auth_index":"idx-1","model_aliases":[]}`)
	// A fresh value: the cleared list is omitted from the answer, and decoding into
	// the earlier one would keep its aliases.
	var cleared struct {
		Fields managementAuthFileSafeFields `json:"fields"`
	}
	if err := json.Unmarshal(raw, &cleared); err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("clearing patch = %d %s", response.StatusCode, raw)
	}
	if len(cleared.Fields.ModelAliases) != 0 {
		t.Fatalf("read back = %+v, want the aliases cleared", cleared.Fields.ModelAliases)
	}
}

// A credential's name is Oh My CPA's own: it is written without touching CPA, read
// back on the auth-file list, guarded by the version the writer read, and refused
// for a file CPA does not report.
func TestCredentialDisplayNameRoundTrip(t *testing.T) {
	t.Parallel()
	upstream := &credentialPolicyUpstream{stored: map[string]any{"type": "codex"}}
	client, baseURL, recorder := startAuthFilesTestServer(t, "management-secret-value", upstream.serve(t))
	base := baseURL + "/omc/api/v1/management/auth-files"

	response, raw := doJSON(t, client, http.MethodPut, base+"/display-name", `{"name":"codex.json","display_name":" Team seat ","version":0}`)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("rename = %d %s", response.StatusCode, raw)
	}
	_, raw = doJSON(t, client, http.MethodGet, base, "")
	var listed managementAuthFilesResponse
	if err := json.Unmarshal(raw, &listed); err != nil || len(listed.Files) != 1 {
		t.Fatalf("list = %s", raw)
	}
	if listed.Files[0].DisplayName != "Team seat" || listed.Files[0].DisplayNameVersion != 1 {
		t.Fatalf("listed file = %+v, want the name at version 1", listed.Files[0])
	}

	if response, raw = doJSON(t, client, http.MethodPut, base+"/display-name", `{"name":"codex.json","display_name":"Other","version":0}`); response.StatusCode != http.StatusConflict {
		t.Fatalf("stale rename = %d %s, want 409", response.StatusCode, raw)
	}
	if response, raw = doJSON(t, client, http.MethodPut, base+"/display-name", `{"name":"absent.json","display_name":"Ghost","version":0}`); response.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown file = %d %s, want 404", response.StatusCode, raw)
	}
	for _, request := range recorder.all() {
		if request.Method != http.MethodGet {
			t.Fatalf("naming a credential wrote to CPA: %+v", request)
		}
	}
}
