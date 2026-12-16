package management

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// configGateway records the configuration requests a client sends and serves a
// stored file of the given layout.
type configGateway struct {
	mu       sync.Mutex
	stored   string
	requests []string
	bodies   map[string]string
	answer   func(method, path string) (int, string)
}

func (g *configGateway) handler() http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		g.mu.Lock()
		defer g.mu.Unlock()
		key := request.Method + " " + request.URL.EscapedPath()
		g.requests = append(g.requests, key)
		if g.bodies == nil {
			g.bodies = map[string]string{}
		}
		g.bodies[key] = string(body)
		if g.answer != nil {
			if status, answer := g.answer(request.Method, request.URL.Path); status != 0 {
				writer.WriteHeader(status)
				_, _ = writer.Write([]byte(answer))
				return
			}
		}
		if request.Method == http.MethodGet && request.URL.Path == "/v8/management/config.yaml" && request.URL.Query().Get("raw") == "true" {
			writer.Header().Set("Content-Type", "application/yaml")
			writer.Header().Set("ETag", storedConfigVersion(g.stored))
			_, _ = writer.Write([]byte(g.stored))
			return
		}
		_, _ = writer.Write([]byte(`{"status":"ok","config-version":8}`))
	})
}

func (g *configGateway) sent() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.requests...)
}

type recordingBackup struct {
	documents []string
	snapshots []ConfigSnapshot
	err       error
}

func (b *recordingBackup) KeepConfig(_ context.Context, snapshot ConfigSnapshot) error {
	b.documents = append(b.documents, snapshot.YAML)
	b.snapshots = append(b.snapshots, snapshot)
	return b.err
}

func newConfigClient(t *testing.T, gateway *configGateway) *Client {
	t.Helper()
	server := newV8Server(gateway.handler())
	t.Cleanup(server.Close)
	client, err := NewClient(server.URL, "management-secret", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestApplyConfigChangesSendsOnlyTheChangedSettings(t *testing.T) {
	t.Parallel()
	gateway := &configGateway{stored: "config-version: 8\n"}
	client := newConfigClient(t, gateway)
	err := client.ApplyConfigChanges(context.Background(), []ConfigChange{
		{Path: []string{"routing", "retry", "request-retry"}, Value: 0},
		{Path: []string{"observability", "logs", "debug"}, Value: true},
		{Path: []string{"access", "api-keys"}, Value: []string{"k1"}},
		{Path: []string{"plugins", "configs", "demo plugin"}, Value: map[string]any{"level": "info"}},
		{Path: []string{"requests", "streaming", "keepalive-seconds"}, Remove: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"GET /v8/management/config.yaml",
		"PATCH /v8/management/config",
		"PUT /v8/management/config/plugins/configs/demo%20plugin",
		"DELETE /v8/management/config/requests/streaming/keepalive-seconds",
	}
	if got := gateway.sent(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("requests = %v, want %v", got, want)
	}
	// Scalars and lists are merged into one PATCH, so CPA validates them together;
	// a zero value is sent, not dropped.
	var merged map[string]any
	if err := json.Unmarshal([]byte(gateway.bodies["PATCH /v8/management/config"]), &merged); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(merged)
	if string(encoded) != `{"access":{"api-keys":["k1"]},"observability":{"logs":{"debug":true}},"routing":{"retry":{"request-retry":0}}}` {
		t.Fatalf("PATCH body = %s", encoded)
	}
	// A mapping is replaced on its own path: merging it would keep removed keys.
	if body := gateway.bodies["PUT /v8/management/config/plugins/configs/demo%20plugin"]; body != `{"level":"info"}` {
		t.Fatalf("PUT body = %s", body)
	}
}

func TestConfigWritesCannotRotateTheManagementKey(t *testing.T) {
	t.Parallel()
	stored := "config-version: 8\nmanagement:\n  secret-key: deployment-secret\n"
	tests := map[string][]ConfigChange{
		"scalar replacement": {{Path: []string{"management", "secret-key"}, Value: "new-secret"}},
		"mapping replacement": {{
			Path:  []string{"management"},
			Value: map[string]any{"secret-key": "new-secret"},
		}},
		"mapping removal": {{Path: []string{"management"}, Remove: true}},
	}
	for name, changes := range tests {
		t.Run(name, func(t *testing.T) {
			gateway := &configGateway{stored: stored}
			client := newConfigClient(t, gateway)
			backup := &recordingBackup{}
			client.WithConfigBackup(backup)
			err := client.ApplyConfigChanges(context.Background(), changes)
			if !errors.Is(err, ErrManagementSecretKeyChange) {
				t.Fatalf("err = %v, want ErrManagementSecretKeyChange", err)
			}
			if got := gateway.sent(); len(got) != 1 || got[0] != "GET /v8/management/config.yaml" {
				t.Fatalf("refused write reached CPA: %v", got)
			}
			if len(backup.snapshots) != 0 {
				t.Fatalf("refused write kept a misleading backup: %v", backup.snapshots)
			}
		})
	}

	for name, candidate := range map[string]string{
		"new value":        "config-version: 8\nmanagement:\n  secret-key: new-secret\n",
		"non-scalar value": "config-version: 8\nmanagement:\n  secret-key: [new-secret]\n",
		"duplicate key":    "config-version: 8\nmanagement:\n  secret-key: first\n  secret-key: second\n",
	} {
		t.Run("whole document "+name, func(t *testing.T) {
			gateway := &configGateway{stored: stored}
			client := newConfigClient(t, gateway)
			backup := &recordingBackup{}
			client.WithConfigBackup(backup)
			err := client.UpdateConfigYAML(context.Background(), candidate)
			if !errors.Is(err, ErrManagementSecretKeyChange) {
				t.Fatalf("err = %v, want ErrManagementSecretKeyChange", err)
			}
			if got := gateway.sent(); len(got) != 1 || got[0] != "GET /v8/management/config.yaml" {
				t.Fatalf("refused write reached CPA: %v", got)
			}
			if len(backup.snapshots) != 0 {
				t.Fatalf("refused write kept a misleading backup: %v", backup.snapshots)
			}
		})
	}
}

func TestConfigWritesAllowAnUnchangedManagementKey(t *testing.T) {
	t.Parallel()
	gateway := &configGateway{stored: "config-version: 8\nmanagement:\n  secret-key: deployment-secret\n"}
	client := newConfigClient(t, gateway)
	if err := client.ApplyConfigChanges(context.Background(), []ConfigChange{{
		Path:  []string{"management"},
		Value: map[string]any{"secret-key": "deployment-secret", "allow-remote": true},
	}}); err != nil {
		t.Fatal(err)
	}
	if got := gateway.sent(); len(got) != 2 || got[1] != "PUT /v8/management/config/management" {
		t.Fatalf("requests = %v", got)
	}
}

func TestApplyConfigChangesToleratesRemovingAnAbsentKey(t *testing.T) {
	t.Parallel()
	gateway := &configGateway{stored: "config-version: 8\n", answer: func(method, _ string) (int, string) {
		if method == http.MethodDelete {
			return http.StatusNotFound, `{"error":"not_found"}`
		}
		return 0, ""
	}}
	client := newConfigClient(t, gateway)
	if err := client.ApplyConfigChanges(context.Background(), []ConfigChange{{Path: []string{"requests", "proxy-url"}, Remove: true}}); err != nil {
		t.Fatalf("removing an absent key: %v", err)
	}
}

func TestApplyConfigChangesRefusesAmbiguousPaths(t *testing.T) {
	t.Parallel()
	client := newConfigClient(t, &configGateway{stored: "config-version: 8\n"})
	for _, changes := range [][]ConfigChange{
		{{Path: nil, Value: 1}},
		{{Path: []string{"routing", ""}, Value: 1}},
		{{Path: []string{"routing/retry"}, Value: 1}},
		{{Path: []string{"routing"}, Value: 1}, {Path: []string{"routing", "strategy"}, Value: "x"}},
		{{Path: []string{"a", "b"}, Value: 1}, {Path: []string{"a", "b"}, Remove: true}},
		// Neither a value nor a removal would be sent as null, a zero value.
		{{Path: []string{"routing", "strategy"}}},
	} {
		if err := client.ApplyConfigChanges(context.Background(), changes); !errors.Is(err, ErrInvalidConfigChange) {
			t.Errorf("%v: err = %v, want ErrInvalidConfigChange", changes, err)
		}
	}
}

func TestApplyConfigChangesComparesPathsKeyByKey(t *testing.T) {
	t.Parallel()
	client := newConfigClient(t, &configGateway{stored: "config-version: 8\n"})
	// A mapping key may contain a dot; joined with dots these two would collide.
	err := client.ApplyConfigChanges(context.Background(), []ConfigChange{
		{Path: []string{"plugins", "configs", "a.b"}, Value: map[string]any{"x": 1}},
		{Path: []string{"plugins", "configs", "a", "b"}, Value: 2},
	})
	if err != nil {
		t.Fatalf("distinct paths refused: %v", err)
	}
}

func TestApplyConfigChangesReportsAPartialWrite(t *testing.T) {
	t.Parallel()
	gateway := &configGateway{stored: "config-version: 8\n", answer: func(method, _ string) (int, string) {
		if method == http.MethodPut {
			return http.StatusUnprocessableEntity, `{"error":"invalid_config","message":"bad value"}`
		}
		return 0, ""
	}}
	client := newConfigClient(t, gateway)
	err := client.ApplyConfigChanges(context.Background(), []ConfigChange{
		{Path: []string{"observability", "logs", "debug"}, Value: true},
		{Path: []string{"plugins", "configs", "demo"}, Value: map[string]any{"level": "info"}},
	})
	// The PATCH landed before the PUT was refused, so this is not the refusal
	// that leaves the file unchanged.
	if !errors.Is(err, ErrConfigPartiallyApplied) {
		t.Fatalf("err = %v, want ErrConfigPartiallyApplied", err)
	}
	if _, rejected := IsConfigRejected(err); rejected {
		t.Fatal("a partial write must not read as a refusal")
	}
	// The same refusal on the first request changed nothing.
	err = client.ApplyConfigChanges(context.Background(), []ConfigChange{
		{Path: []string{"plugins", "configs", "demo"}, Value: map[string]any{"level": "info"}},
	})
	if errors.Is(err, ErrConfigPartiallyApplied) {
		t.Fatalf("err = %v, want a plain refusal", err)
	}
	if _, rejected := IsConfigRejected(err); !rejected {
		t.Fatalf("err = %v, want a refusal", err)
	}
}

func TestEveryWriteKeepsTheStoredFileFirst(t *testing.T) {
	t.Parallel()
	stored := "config-version: 8\n"
	gateway := &configGateway{stored: stored}
	client := newConfigClient(t, gateway)
	backup := &recordingBackup{}
	client.WithConfigBackup(backup)
	if err := client.UpdateConfigScalar(context.Background(), "debug", true); err != nil {
		t.Fatal(err)
	}
	// The operator puts a legacy file back by hand right after a write to the v8 one.
	legacy := "port: 8317\ndebug: false\n"
	gateway.mu.Lock()
	gateway.stored = legacy
	gateway.mu.Unlock()
	if err := client.UpdateConfigScalar(context.Background(), "debug", false); err != nil {
		t.Fatal(err)
	}
	if len(backup.snapshots) != 2 {
		t.Fatalf("snapshots = %+v", backup.snapshots)
	}
	if first := backup.snapshots[0]; first.YAML != stored || !first.IsV8 || first.Reason != BackupReasonConfigChanges || first.BaseURL != client.BaseURL() {
		t.Fatalf("first snapshot = %+v", first)
	}
	if second := backup.snapshots[1]; second.YAML != legacy || second.IsV8 {
		t.Fatalf("second snapshot = %+v", second)
	}
}

func TestSnapshotsNameTheOperationTheyPrecede(t *testing.T) {
	t.Parallel()
	gateway := &configGateway{stored: "config-version: 8\n"}
	client := newConfigClient(t, gateway)
	backup := &recordingBackup{}
	client.WithConfigBackup(backup)
	ctx := context.Background()
	if err := client.UpdateConfigYAML(ctx, "config-version: 8\n"); err != nil {
		t.Fatal(err)
	}
	if err := client.UpdateClientAPIKeys(ctx, []string{"sk-a"}); err != nil {
		t.Fatal(err)
	}
	// An outer operation keeps its own name over the method it calls.
	if err := client.UpdateConfigYAML(WithBackupReason(ctx, BackupReasonRestore), "config-version: 8\n"); err != nil {
		t.Fatal(err)
	}
	var reasons []string
	for _, snapshot := range backup.snapshots {
		reasons = append(reasons, snapshot.Reason)
	}
	if got := strings.Join(reasons, ","); got != "config_source,client_keys,restore" {
		t.Fatalf("reasons = %s", got)
	}
}

func TestFirstV8WriteKeepsTheLegacyFileFirst(t *testing.T) {
	t.Parallel()
	legacy := "port: 8317\ndebug: false\n"
	gateway := &configGateway{stored: legacy}
	client := newConfigClient(t, gateway)
	backup := &recordingBackup{}
	client.WithConfigBackup(backup)
	if err := client.UpdateConfigScalar(context.Background(), "debug", true); err != nil {
		t.Fatal(err)
	}
	if len(backup.documents) != 1 || backup.documents[0] != legacy {
		t.Fatalf("backup = %q", backup.documents)
	}
	if got := gateway.sent(); len(got) != 2 || got[0] != "GET /v8/management/config.yaml" || got[1] != "PATCH /v8/management/config" {
		t.Fatalf("requests = %v", got)
	}
}

func TestAV8FileIsWrittenOnlyAfterItsCopyIsKept(t *testing.T) {
	t.Parallel()
	gateway := &configGateway{stored: "config-version: 8\n"}
	client := newConfigClient(t, gateway).WithConfigBackup(&recordingBackup{err: errors.New("disk full")})
	if err := client.UpdateConfigYAML(context.Background(), "config-version: 8\n"); !errors.Is(err, ErrConfigBackupUnavailable) {
		t.Fatalf("err = %v, want ErrConfigBackupUnavailable", err)
	}
	for _, request := range gateway.sent() {
		if !strings.HasPrefix(request, "GET ") {
			t.Fatalf("a write was sent without a backup: %v", gateway.sent())
		}
	}
	// Without a store configured at all, nothing CPA does to a v8 file is
	// irreversible, so the write goes ahead.
	client.WithConfigBackup(nil)
	if err := client.UpdateConfigYAML(context.Background(), "config-version: 8\n"); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyFileIsNotConvertedWithoutABackup(t *testing.T) {
	t.Parallel()
	for name, backup := range map[string]ConfigBackup{
		"no store":      nil,
		"store failure": &recordingBackup{err: errors.New("disk full")},
	} {
		t.Run(name, func(t *testing.T) {
			gateway := &configGateway{stored: "port: 8317\n"}
			client := newConfigClient(t, gateway).WithConfigBackup(backup)
			err := client.UpdateConfigYAML(context.Background(), "config-version: 8\n")
			if !errors.Is(err, ErrConfigBackupUnavailable) {
				t.Fatalf("err = %v, want ErrConfigBackupUnavailable", err)
			}
			for _, request := range gateway.sent() {
				if !strings.HasPrefix(request, "GET ") {
					t.Fatalf("a write was sent without a backup: %v", gateway.sent())
				}
			}
		})
	}
}

func TestConfigScalarsApplyCPARuntimeDefaults(t *testing.T) {
	t.Parallel()
	gateway := &configGateway{answer: func(method, path string) (int, string) {
		if method == http.MethodGet && path == "/v8/management/config" {
			return http.StatusOK, `{"routing":{"retry":{"request-retry":2}},"access":{"api-keys":["a","b"]}}`
		}
		return 0, ""
	}}
	client := newConfigClient(t, gateway)
	scalars, err := client.ConfigScalars(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// The v8 view omits what the file omits; the two non-zero runtime defaults
	// are what CPA runs with then.
	if scalars.RequestRetry != 2 || !scalars.WSAuth || scalars.ErrorLogsMaxFiles != 10 || scalars.RoutingStrategy != "round-robin" {
		t.Fatalf("scalars = %#v", scalars)
	}
	keys, err := client.ClientAPIKeys(context.Background())
	if err != nil || strings.Join(keys, ",") != "a,b" {
		t.Fatalf("client keys = %v, %v", keys, err)
	}
}

func TestIsConfigRejectedReadsCPAsExplanation(t *testing.T) {
	t.Parallel()
	rejected := &HTTPError{StatusCode: http.StatusBadRequest, Body: `{"error":"invalid_config","message":"legacy field debug is not accepted by v8; use observability.logs.debug"}`}
	if reason, ok := IsConfigRejected(rejected); !ok || !strings.Contains(reason, "observability.logs.debug") {
		t.Fatalf("reason = %q, %v", reason, ok)
	}
	// A value of the wrong type is refused with 422 and the same body.
	mistyped := &HTTPError{StatusCode: http.StatusUnprocessableEntity, Body: `{"error":"invalid_config","message":"parse config payload: cannot unmarshal !!str into []config.PayloadRule"}`}
	if reason, ok := IsConfigRejected(mistyped); !ok || !strings.Contains(reason, "PayloadRule") {
		t.Fatalf("reason = %q, %v", reason, ok)
	}
	for _, err := range []error{
		&HTTPError{StatusCode: http.StatusBadRequest, Body: `{"error":"other"}`},
		&HTTPError{StatusCode: http.StatusInternalServerError, Body: `{"error":"invalid_config"}`},
		errors.New("connection refused"),
	} {
		if _, ok := IsConfigRejected(err); ok {
			t.Errorf("%v is not a configuration rejection", err)
		}
	}
}

// taggedGateway stands in for CPA v8.0.31+: it tags the stored file with the
// SHA-256 of its bytes, refuses a write whose If-Match names another version,
// and reports the saved file's tag. Each accepted write changes the file.
type taggedGateway struct {
	mu       sync.Mutex
	stored   string
	ifMatch  []string
	onStored func(g *taggedGateway)
}

func (g *taggedGateway) handler() http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = io.Copy(io.Discard, request.Body)
		g.mu.Lock()
		defer g.mu.Unlock()
		if request.Method == http.MethodGet && request.URL.Path == "/v8/management/config.yaml" && request.URL.Query().Get("raw") == "true" {
			writer.Header().Set("Content-Type", "application/yaml")
			writer.Header().Set("ETag", storedConfigVersion(g.stored))
			_, _ = writer.Write([]byte(g.stored))
			if g.onStored != nil {
				g.onStored(g)
			}
			return
		}
		tag := request.Header.Get("If-Match")
		g.ifMatch = append(g.ifMatch, tag)
		if tag != "" && tag != storedConfigVersion(g.stored) {
			writer.Header().Set("ETag", storedConfigVersion(g.stored))
			writer.WriteHeader(http.StatusPreconditionFailed)
			_, _ = writer.Write([]byte(`{"error":"precondition_failed"}`))
			return
		}
		g.stored += "# " + request.Method + " " + request.URL.Path + "\n"
		writer.Header().Set("ETag", storedConfigVersion(g.stored))
		_, _ = writer.Write([]byte(`{"status":"ok","config-version":8}`))
	})
}

func newTaggedClient(t *testing.T, gateway *taggedGateway) *Client {
	t.Helper()
	server := newV8Server(gateway.handler())
	t.Cleanup(server.Close)
	client, err := NewClient(server.URL, "management-secret", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// Every request of a change set names the version it replaces: the first the
// file that was read for its backup, each later one the file CPA reported
// saving, so a writer slipping in between any two is refused.
func TestConfigWritesNameTheVersionTheyReplace(t *testing.T) {
	t.Parallel()
	gateway := &taggedGateway{stored: "config-version: 8\n"}
	client := newTaggedClient(t, gateway)
	err := client.ApplyConfigChanges(context.Background(), []ConfigChange{
		{Path: []string{"observability", "logs", "debug"}, Value: true},
		{Path: []string{"plugins", "configs", "demo"}, Value: map[string]any{"level": "info"}},
		{Path: []string{"requests", "proxy-url"}, Remove: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(gateway.ifMatch) != 3 {
		t.Fatalf("If-Match headers = %v, want one per write", gateway.ifMatch)
	}
	if gateway.ifMatch[0] != storedConfigVersion("config-version: 8\n") {
		t.Fatalf("first If-Match = %q, want the tag of the file read before writing", gateway.ifMatch[0])
	}
	for index, tag := range gateway.ifMatch {
		if tag == "" {
			t.Fatalf("write %d sent no If-Match", index)
		}
	}
	if err := client.UpdateConfigYAML(context.Background(), "config-version: 8\n"); err != nil {
		t.Fatal(err)
	}
	if last := gateway.ifMatch[len(gateway.ifMatch)-1]; last == "" {
		t.Fatal("the source save sent no If-Match")
	}
}

// A writer that saves after the file was read and backed up makes CPA refuse
// the first request: nothing landed, so it is a conflict, not a partial write,
// and the other writer's file is left as it saved it.
func TestConfigWriteAfterAnotherWriterIsRefused(t *testing.T) {
	t.Parallel()
	gateway := &taggedGateway{stored: "config-version: 8\n"}
	gateway.onStored = func(g *taggedGateway) { g.stored += "# another writer\n" }
	client := newTaggedClient(t, gateway)
	err := client.ApplyConfigChanges(context.Background(), []ConfigChange{
		{Path: []string{"observability", "logs", "debug"}, Value: true},
	})
	if !errors.Is(err, ErrConfigChanged) || errors.Is(err, ErrConfigPartiallyApplied) {
		t.Fatalf("err = %v, want ErrConfigChanged alone", err)
	}
	if gateway.stored != "config-version: 8\n# another writer\n" {
		t.Fatalf("stored = %q, want the other writer's file untouched", gateway.stored)
	}
	err = client.UpdateConfigYAML(context.Background(), "config-version: 8\n")
	if !errors.Is(err, ErrConfigChanged) {
		t.Fatalf("source save err = %v, want ErrConfigChanged", err)
	}
}

// A gateway that reports no tag (older than v8.0.31) leaves later requests
// unconditional; the first still carries the tag, which such a gateway ignores.
func TestConfigWritesWithoutReportedTagsStayUnconditional(t *testing.T) {
	t.Parallel()
	var tags []string
	gateway := &configGateway{stored: "config-version: 8\n"}
	server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet {
			tags = append(tags, request.Header.Get("If-Match"))
		}
		gateway.handler().ServeHTTP(writer, request)
	}))
	t.Cleanup(server.Close)
	client, err := NewClient(server.URL, "management-secret", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	err = client.ApplyConfigChanges(context.Background(), []ConfigChange{
		{Path: []string{"observability", "logs", "debug"}, Value: true},
		{Path: []string{"plugins", "configs", "demo"}, Value: map[string]any{"level": "info"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) != 2 || tags[0] == "" || tags[1] != "" {
		t.Fatalf("If-Match headers = %q, want a tag first and none after an untagged answer", tags)
	}
}

func TestStoredConfigYAMLRequestsRawBytesAndObservesETag(t *testing.T) {
	t.Parallel()
	const rawDoc = "# operator comment\nport: 8317\ndebug: true\n"
	const projectedDoc = "config-version: 8\nserver:\n  port: 8317\n"
	var seenQueries []string
	server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodGet && request.URL.Path == "/v8/management/config.yaml" {
			seenQueries = append(seenQueries, request.URL.RawQuery)
			writer.Header().Set("Content-Type", "application/yaml")
			writer.Header().Set("ETag", storedConfigVersion(rawDoc))
			if request.URL.Query().Get("raw") == "true" || request.URL.Query().Get("raw") == "1" {
				_, _ = writer.Write([]byte(rawDoc))
				return
			}
			_, _ = writer.Write([]byte(projectedDoc))
			return
		}
		http.NotFound(writer, request)
	}))
	defer server.Close()

	client, err := NewClient(server.URL, "management-secret", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	isV8, gotRaw, err := client.IsStoredConfigV8(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if gotRaw != rawDoc {
		t.Fatalf("StoredConfigYAML = %q, want %q", gotRaw, rawDoc)
	}
	if isV8 {
		t.Fatal("raw pre-v8 YAML must be recognized as non-v8")
	}
	gotProjected, err := client.ConfigYAML(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if gotProjected != projectedDoc {
		t.Fatalf("ConfigYAML = %q, want %q", gotProjected, projectedDoc)
	}
	if strings.Join(seenQueries, "|") != "raw=true|" {
		t.Fatalf("config.yaml queries = %v, want [raw=true, \"\"]", seenQueries)
	}
}

func TestApplyConfigChangesValidatesServerID(t *testing.T) {
	t.Parallel()
	invalidCases := map[string][]ConfigChange{
		"empty string":           {{Path: []string{"server", "server-id"}, Value: ""}},
		"nil uuid":               {{Path: []string{"server", "server-id"}, Value: "00000000-0000-0000-0000-000000000000"}},
		"non-hyphenated uuid":    {{Path: []string{"server", "server-id"}, Value: "20fb88e473ab44dbb5b54e7120ba3368"}},
		"garbage string":         {{Path: []string{"server", "server-id"}, Value: "not-a-uuid"}},
		"non-string value":       {{Path: []string{"server", "server-id"}, Value: 12345}},
		"removal forbidden":      {{Path: []string{"server", "server-id"}, Remove: true}},
		"nested child forbidden": {{Path: []string{"server", "server-id", "nested"}, Value: "20fb88e4-73ab-44db-b5b5-4e7120ba3368"}},
		"invalid inside server":  {{Path: []string{"server"}, Value: map[string]any{"port": 8317, "server-id": "bad"}}},
	}

	for name, changes := range invalidCases {
		t.Run(name, func(t *testing.T) {
			gateway := &configGateway{stored: "config-version: 8\n"}
			client := newConfigClient(t, gateway)
			err := client.ApplyConfigChanges(context.Background(), changes)
			if !errors.Is(err, ErrInvalidConfigChange) {
				t.Fatalf("err = %v, want ErrInvalidConfigChange", err)
			}
			if got := gateway.sent(); len(got) != 0 {
				t.Fatalf("invalid server.server-id reached CPA: %v", got)
			}
		})
	}

	// Valid nonzero hyphenated UUID and server map without server-id (when stored has no server-id) pass.
	gateway := &configGateway{stored: "config-version: 8\n"}
	client := newConfigClient(t, gateway)
	if err := client.ApplyConfigChanges(context.Background(), []ConfigChange{
		{Path: []string{"server", "server-id"}, Value: "20FB88E4-73AB-44DB-B5B5-4E7120BA3368"},
	}); err != nil {
		t.Fatalf("valid server.server-id failed: %v", err)
	}
	if err := client.ApplyConfigChanges(context.Background(), []ConfigChange{
		{Path: []string{"server"}, Value: map[string]any{"port": 8318}},
	}); err != nil {
		t.Fatalf("server map without server-id failed when stored has none: %v", err)
	}

	// When stored YAML already holds server.server-id, ancestor replacements/removals
	// on `server` cannot omit or delete it, while leaf edits and explicit valid replacements pass.
	const storedWithID = "config-version: 8\nserver:\n  server-id: 11111111-1111-4111-8111-111111111111\n  port: 8317\n"
	ancestorRefusals := map[string][]ConfigChange{
		"server map omitting server-id": {{Path: []string{"server"}, Value: map[string]any{"port": 8318}}},
		"server removal":                {{Path: []string{"server"}, Remove: true}},
		"server non-map replacement":    {{Path: []string{"server"}, Value: "invalid"}},
	}
	for name, changes := range ancestorRefusals {
		t.Run("stored identity/"+name, func(t *testing.T) {
			gw := &configGateway{stored: storedWithID}
			c := newConfigClient(t, gw)
			err := c.ApplyConfigChanges(context.Background(), changes)
			if !errors.Is(err, ErrInvalidConfigChange) {
				t.Fatalf("err = %v, want ErrInvalidConfigChange", err)
			}
			for _, req := range gw.sent() {
				if !strings.HasPrefix(req, "GET ") {
					t.Fatalf("ancestor change that drops server.server-id wrote to CPA: %v", gw.sent())
				}
			}
		})
	}

	// YAML merge keys (`<<`) that supply server.server-id are also protected.
	t.Run("stored identity via yaml merge", func(t *testing.T) {
		gw := &configGateway{stored: "config-version: 8\nserver: {<<: {server-id: 11111111-1111-4111-8111-111111111111}, port: 8317}\n"}
		c := newConfigClient(t, gw)
		err := c.ApplyConfigChanges(context.Background(), []ConfigChange{
			{Path: []string{"server"}, Value: map[string]any{"port": 8318}},
		})
		if !errors.Is(err, ErrInvalidConfigChange) {
			t.Fatalf("err = %v, want ErrInvalidConfigChange", err)
		}
	})

	// When an earlier PATCH in the same batch causes CPA to allocate a server-id
	// (reported via X-CPA-SERVER-ID), a subsequent `server` replacement carries
	// that ID forward so CPA does not drop and rotate it.
	t.Run("preserve id allocated during earlier patch in batch", func(t *testing.T) {
		const allocated = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
		var putBody string
		server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			body, _ := io.ReadAll(request.Body)
			switch {
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config.yaml" && request.URL.Query().Get("raw") == "true":
				const rawYAML = "config-version: 8\nserver:\n  port: 8317\n"
				writer.Header().Set("ETag", storedConfigVersion(rawYAML))
				_, _ = writer.Write([]byte(rawYAML))
			case request.Method == http.MethodPatch && request.URL.Path == "/v8/management/config":
				writer.Header().Set(ServerIDHeader, allocated)
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{"status":"ok"}`))
			case request.Method == http.MethodPut && request.URL.Path == "/v8/management/config/server":
				putBody = string(body)
				writer.Header().Set(ServerIDHeader, allocated)
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{"status":"ok"}`))
			default:
				http.NotFound(writer, request)
			}
		}))
		t.Cleanup(server.Close)
		c, err := NewClient(server.URL, "management-secret", time.Second, false)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.ApplyConfigChanges(context.Background(), []ConfigChange{
			{Path: []string{"observability", "logs", "debug"}, Value: true},
			{Path: []string{"server"}, Value: map[string]any{"port": 8318}},
		}); err != nil {
			t.Fatalf("ApplyConfigChanges failed: %v", err)
		}
		if !strings.Contains(putBody, allocated) {
			t.Fatalf("PUT /config/server body = %q, want allocated server-id %q preserved", putBody, allocated)
		}
	})

	gw := &configGateway{stored: storedWithID}
	c := newConfigClient(t, gw)
	if err := c.ApplyConfigChanges(context.Background(), []ConfigChange{
		{Path: []string{"server", "port"}, Value: 8318},
	}); err != nil {
		t.Fatalf("leaf port edit failed with stored server.server-id: %v", err)
	}
	if err := c.ApplyConfigChanges(context.Background(), []ConfigChange{
		{Path: []string{"server"}, Value: map[string]any{"port": 8318, "server-id": "20fb88e4-73ab-44db-b5b5-4e7120ba3368"}},
	}); err != nil {
		t.Fatalf("server replacement preserving valid server-id failed: %v", err)
	}
}

func TestConfigETagCheck(t *testing.T) {
	t.Parallel()
	t.Run("strong ETag validation", func(t *testing.T) {
		for _, valid := range []string{`"abc123"`, `"deadbeef"`} {
			if !IsStrongETag(valid) {
				t.Errorf("IsStrongETag(%q) = false, want true", valid)
			}
		}
		for _, invalid := range []string{"", `""`, `"   "`, `"a b"`, "\"a\tb\"", "\"a\x7fb\"", `W/"abc123"`, `w/"abc123"`, `abc123`, `"abc`, `"a"b"`} {
			if IsStrongETag(invalid) {
				t.Errorf("IsStrongETag(%q) = true, want false", invalid)
			}
		}
	})

	cases := []struct {
		name            string
		expectedETag    string
		status          int
		responseETag    string
		responseBody    string
		wantIfNoneMatch string
		wantChanged     bool
		wantReliable    bool
		wantErrStatus   int
	}{
		{
			name:            "200 matching strong ETag",
			expectedETag:    `"sha256-aaa"`,
			status:          http.StatusOK,
			responseETag:    `"sha256-aaa"`,
			responseBody:    "8",
			wantIfNoneMatch: `"sha256-aaa"`,
			wantChanged:     false,
			wantReliable:    true,
		},
		{
			name:            "200 changed strong ETag",
			expectedETag:    `"sha256-aaa"`,
			status:          http.StatusOK,
			responseETag:    `"sha256-bbb"`,
			responseBody:    "8",
			wantIfNoneMatch: `"sha256-aaa"`,
			wantChanged:     true,
			wantReliable:    true,
		},
		{
			name:            "304 Not Modified without ETag",
			expectedETag:    `"sha256-aaa"`,
			status:          http.StatusNotModified,
			wantIfNoneMatch: `"sha256-aaa"`,
			wantChanged:     false,
			wantReliable:    true,
		},
		{
			name:            "304 Not Modified with matching strong ETag",
			expectedETag:    `"sha256-aaa"`,
			status:          http.StatusNotModified,
			responseETag:    `"sha256-aaa"`,
			wantIfNoneMatch: `"sha256-aaa"`,
			wantChanged:     false,
			wantReliable:    true,
		},
		{
			name:            "304 with weak ETag degrades to unreliable",
			expectedETag:    `"sha256-aaa"`,
			status:          http.StatusNotModified,
			responseETag:    `W/"sha256-aaa"`,
			wantIfNoneMatch: `"sha256-aaa"`,
			wantReliable:    false,
		},
		{
			name:            "304 with conflicting ETag degrades to unreliable",
			expectedETag:    `"sha256-aaa"`,
			status:          http.StatusNotModified,
			responseETag:    `"sha256-bbb"`,
			wantIfNoneMatch: `"sha256-aaa"`,
			wantReliable:    false,
		},
		{
			name:            "200 missing ETag degrades to unreliable",
			expectedETag:    `"sha256-aaa"`,
			status:          http.StatusOK,
			responseBody:    "8",
			wantIfNoneMatch: `"sha256-aaa"`,
			wantReliable:    false,
		},
		{
			name:            "200 weak ETag degrades to unreliable",
			expectedETag:    `"sha256-aaa"`,
			status:          http.StatusOK,
			responseETag:    `W/"sha256-aaa"`,
			responseBody:    "8",
			wantIfNoneMatch: `"sha256-aaa"`,
			wantReliable:    false,
		},
		{
			name:            "200 non-v8 body degrades to unreliable",
			expectedETag:    `"sha256-aaa"`,
			status:          http.StatusOK,
			responseETag:    `"sha256-aaa"`,
			responseBody:    "<html>proxy</html>",
			wantIfNoneMatch: `"sha256-aaa"`,
			wantReliable:    false,
		},
		{
			name:            "empty expected ETag omits If-None-Match and degrades",
			expectedETag:    "",
			status:          http.StatusOK,
			responseETag:    `"sha256-aaa"`,
			responseBody:    "8",
			wantIfNoneMatch: "",
			wantReliable:    false,
		},
		{
			name:            "404 Not Found degrades to unreliable",
			expectedETag:    `"sha256-aaa"`,
			status:          http.StatusNotFound,
			responseBody:    `{"error":"not_found"}`,
			wantIfNoneMatch: `"sha256-aaa"`,
			wantReliable:    false,
		},
		{
			name:            "405 Method Not Allowed degrades to unreliable",
			expectedETag:    `"sha256-aaa"`,
			status:          http.StatusMethodNotAllowed,
			responseBody:    `{"error":"method_not_allowed"}`,
			wantIfNoneMatch: `"sha256-aaa"`,
			wantReliable:    false,
		},
		{
			name:            "501 Not Implemented degrades to unreliable",
			expectedETag:    `"sha256-aaa"`,
			status:          http.StatusNotImplemented,
			responseBody:    `{"error":"not_implemented"}`,
			wantIfNoneMatch: `"sha256-aaa"`,
			wantReliable:    false,
		},
		{
			name:            "503 propagates HTTP error",
			expectedETag:    `"sha256-aaa"`,
			status:          http.StatusServiceUnavailable,
			responseBody:    `{"error":"unavailable"}`,
			wantIfNoneMatch: `"sha256-aaa"`,
			wantErrStatus:   http.StatusServiceUnavailable,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var (
				mu              sync.Mutex
				v8ProbeDone     bool
				seenPath        string
				seenIfNoneMatch string
			)
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				mu.Lock()
				isGateProbe := !v8ProbeDone
				v8ProbeDone = true
				mu.Unlock()
				if isGateProbe {
					// Answer the initial requireManagementV8 probe cleanly so each
					// subtest exercises ConfigETagCheck itself.
					_, _ = writer.Write([]byte("8"))
					return
				}
				mu.Lock()
				seenPath = request.URL.Path
				seenIfNoneMatch = request.Header.Get("If-None-Match")
				mu.Unlock()
				if tc.responseETag != "" {
					writer.Header().Set("ETag", tc.responseETag)
				}
				writer.WriteHeader(tc.status)
				if tc.status != http.StatusNotModified {
					_, _ = writer.Write([]byte(tc.responseBody))
				}
			}))
			t.Cleanup(server.Close)

			client, err := NewClient(server.URL, "management-secret", time.Second, false)
			if err != nil {
				t.Fatal(err)
			}
			isolateManagementCache(t, client)
			// Warm the v8 gate cache once (matching production after Bootstrap).
			if ok, err := client.SupportsManagementV8(context.Background()); err != nil || !ok {
				t.Fatalf("SupportsManagementV8 = (%t, %v), want (true, nil)", ok, err)
			}

			res, err := client.ConfigETagCheck(context.Background(), tc.expectedETag)
			mu.Lock()
			gotPath, gotINM := seenPath, seenIfNoneMatch
			mu.Unlock()
			if gotPath != "/v8/management/config/config-version" {
				t.Fatalf("path = %q, want /v8/management/config/config-version", gotPath)
			}
			if gotINM != tc.wantIfNoneMatch {
				t.Fatalf("If-None-Match = %q, want %q", gotINM, tc.wantIfNoneMatch)
			}
			if tc.wantErrStatus != 0 {
				var httpErr *HTTPError
				if !errors.As(err, &httpErr) || httpErr.StatusCode != tc.wantErrStatus {
					t.Fatalf("err = %v, want *HTTPError status %d", err, tc.wantErrStatus)
				}
				return
			}
			if err != nil {
				t.Fatalf("ConfigETagCheck failed: %v", err)
			}
			if res.Changed != tc.wantChanged || res.Reliable != tc.wantReliable {
				t.Fatalf("result = %+v, want changed=%t reliable=%t", res, tc.wantChanged, tc.wantReliable)
			}
		})
	}

	t.Run("202 Accepted returns unreliable without reading stalled body", func(t *testing.T) {
		releaseBody := make(chan struct{})
		t.Cleanup(func() { close(releaseBody) })
		var v8ProbeDone bool
		var mu sync.Mutex
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			mu.Lock()
			isProbe := !v8ProbeDone
			v8ProbeDone = true
			mu.Unlock()
			if isProbe {
				_, _ = writer.Write([]byte("8"))
				return
			}
			writer.Header().Set("ETag", `"sha256-aaa"`)
			writer.WriteHeader(http.StatusAccepted)
			if flusher, ok := writer.(http.Flusher); ok {
				flusher.Flush()
			}
			select {
			case <-releaseBody:
			case <-request.Context().Done():
			}
		}))
		t.Cleanup(server.Close)

		client, err := NewClient(server.URL, "management-secret", 300*time.Millisecond, false)
		if err != nil {
			t.Fatal(err)
		}
		isolateManagementCache(t, client)
		if ok, err := client.SupportsManagementV8(context.Background()); err != nil || !ok {
			t.Fatalf("SupportsManagementV8 = (%t, %v), want (true, nil)", ok, err)
		}

		res, err := client.ConfigETagCheck(context.Background(), `"sha256-aaa"`)
		if err != nil {
			t.Fatalf("ConfigETagCheck timed out or erred on 202: %v", err)
		}
		if res.Reliable {
			t.Fatalf("202 Accepted result = %+v, want Reliable=false", res)
		}
	})

	t.Run("405 or 501 on conditional probe preserves v8 capability cache without extra probe", func(t *testing.T) {
		for _, status := range []int{http.StatusMethodNotAllowed, http.StatusNotImplemented} {
			t.Run(http.StatusText(status), func(t *testing.T) {
				var plainProbeCount, condProbeCount int
				var mu sync.Mutex
				server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
					switch request.URL.Path {
					case "/v8/management/config/config-version":
						mu.Lock()
						if request.Header.Get("If-None-Match") != "" {
							condProbeCount++
							mu.Unlock()
							writer.WriteHeader(status)
							return
						}
						plainProbeCount++
						mu.Unlock()
						_, _ = writer.Write([]byte("8"))
					case "/v8/management/config.yaml":
						_, _ = writer.Write([]byte("config-version: 8\n"))
					default:
						http.NotFound(writer, request)
					}
				}))
				t.Cleanup(server.Close)

				client, err := NewClient(server.URL, "management-secret", time.Second, false)
				if err != nil {
					t.Fatal(err)
				}
				isolateManagementCache(t, client)
				if ok, err := client.SupportsManagementV8(context.Background()); err != nil || !ok {
					t.Fatalf("SupportsManagementV8 = (%t, %v), want (true, nil)", ok, err)
				}

				res, err := client.ConfigETagCheck(context.Background(), `"sha256-aaa"`)
				if err != nil || res.Reliable {
					t.Fatalf("ConfigETagCheck = (%+v, %v), want (Reliable=false, nil)", res, err)
				}
				if _, err := client.ConfigYAML(context.Background()); err != nil {
					t.Fatalf("fallback ConfigYAML failed: %v", err)
				}
				mu.Lock()
				gotPlain, gotCond := plainProbeCount, condProbeCount
				mu.Unlock()
				if gotPlain != 1 || gotCond != 1 {
					t.Fatalf("plain probes=%d cond probes=%d, want 1/1 (no redundant capability re-probe)", gotPlain, gotCond)
				}
			})
		}
	})
}

func TestStoredConfigYAMLRefusesProjectedResponseFromOlderV8Gateway(t *testing.T) {
	t.Parallel()
	const (
		legacyOnDisk = "# operator v7 file\ndebug: false\n"
		projectedV8  = "config-version: 8\nobservability:\n  logs:\n    debug: false\n"
	)
	onDiskETag := storedConfigVersion(legacyOnDisk)

	for _, tc := range []struct {
		name string
		etag string
		body string
	}{
		{
			name: "mismatched_sha256_etag_projected_yaml",
			etag: onDiskETag,
			body: projectedV8,
		},
		{
			name: "missing_etag",
			etag: "",
			body: legacyOnDisk,
		},
		{
			name: "weak_etag",
			etag: "W/" + onDiskETag,
			body: legacyOnDisk,
		},
		{
			name: "non_sha256_strong_etag",
			etag: `"etag-v1"`,
			body: legacyOnDisk,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var writeCounts int
			server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if request.Method == http.MethodGet && request.URL.Path == "/v8/management/config.yaml" {
					writer.Header().Set("Content-Type", "application/yaml")
					if tc.etag != "" {
						writer.Header().Set("ETag", tc.etag)
					}
					_, _ = writer.Write([]byte(tc.body))
					return
				}
				writeCounts++
				writer.WriteHeader(http.StatusOK)
				_, _ = writer.Write([]byte(`{"status":"ok"}`))
			}))
			t.Cleanup(server.Close)

			backup := &recordingBackup{}
			client, err := NewClient(server.URL, "management-secret", time.Second, false)
			if err != nil {
				t.Fatal(err)
			}
			client.WithConfigBackup(backup)

			if _, err := client.StoredConfigYAML(context.Background()); !errors.Is(err, ErrManagementV8Required) {
				t.Fatalf("StoredConfigYAML(%s) = %v, want ErrManagementV8Required", tc.name, err)
			}
			if err := client.UpdateConfigScalar(context.Background(), "debug", true); !errors.Is(err, ErrManagementV8Required) {
				t.Fatalf("UpdateConfigScalar(%s) = %v, want ErrManagementV8Required", tc.name, err)
			}
			if len(backup.documents) != 0 {
				t.Fatalf("unverified YAML must not be saved as a backup, got %d backups", len(backup.documents))
			}
			if writeCounts != 0 {
				t.Fatalf("gateway without verified raw-YAML ETag received %d write requests, want 0", writeCounts)
			}
		})
	}

	t.Run("exact_matching_sha256_etag_accepted", func(t *testing.T) {
		t.Parallel()
		server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if request.Method == http.MethodGet && request.URL.Path == "/v8/management/config.yaml" && request.URL.Query().Get("raw") == "true" {
				writer.Header().Set("Content-Type", "application/yaml")
				writer.Header().Set("ETag", onDiskETag)
				_, _ = writer.Write([]byte(legacyOnDisk))
				return
			}
			http.NotFound(writer, request)
		}))
		t.Cleanup(server.Close)

		client, err := NewClient(server.URL, "management-secret", time.Second, false)
		if err != nil {
			t.Fatal(err)
		}
		got, err := client.StoredConfigYAML(context.Background())
		if err != nil {
			t.Fatalf("StoredConfigYAML on v8.1.29+ gateway failed: %v", err)
		}
		if got != legacyOnDisk {
			t.Fatalf("StoredConfigYAML = %q, want exact legacy bytes %q", got, legacyOnDisk)
		}
	})
}
