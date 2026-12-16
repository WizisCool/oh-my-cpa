package management

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"testing"
	"time"
)

func TestMoveProviderFamilyKeepsUnrelatedStoredGroupsAndUsesOneGuardedWrite(t *testing.T) {
	t.Parallel()
	const sourceJSON = `[
	 {"name":"hidden","base-url":"https://hidden.test","keys":[{"api-key":"unusable-key","auth_index":"hidden-index","operator-setting":true}]},
	 {"name":"team","base-url":"https://relay.test","priority":3,"keys":[{"api-key":"first","auth_index":"first-index"},{"api-key":"moved","auth_index":"move-index","weight":2},{"api-key":"last","auth_index":"last-index"}]}
	]`
	const targetJSON = `[{"name":"codex-1","base-url":"https://dest.test","keys":[{"api-key":"dest","auth_index":"dest-index","websockets":true}]}]`
	const storedYAML = "config-version: 8\n# exact operator document\n"
	before := stripAuthIndexesFromGroups(decodeGroups(t, sourceJSON))
	targetBefore := stripAuthIndexesFromGroups(decodeGroups(t, targetJSON))
	var written map[string][]map[string]any
	writes := 0
	backup := &recordingBackup{}
	server := newV8Server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v8/management/config.yaml":
			if r.URL.Query().Get("raw") != "true" {
				t.Errorf("expected raw=true on stored config read, got query %q", r.URL.RawQuery)
			}
			w.Header().Set("ETag", storedConfigVersion(storedYAML))
			_, _ = w.Write([]byte(storedYAML))
		case "GET /v8/management/config/api-keys/claude":
			_, _ = w.Write([]byte(sourceJSON))
		case "GET /v8/management/config/api-keys/codex":
			_, _ = w.Write([]byte(targetJSON))
		case "PATCH /v8/management/config":
			writes++
			if len(backup.documents) != 1 || backup.documents[0] != storedYAML {
				t.Error("write did not retain the exact pre-move backup")
			}
			if r.Header.Get("If-Match") != storedConfigVersion(storedYAML) {
				t.Error("move did not guard the read/modify/write snapshot")
			}
			var merge struct {
				APIKeys map[string][]map[string]any `json:"api-keys"`
			}
			if err := json.NewDecoder(r.Body).Decode(&merge); err != nil {
				t.Error(err)
			}
			written = merge.APIKeys
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	t.Cleanup(server.Close)
	client, err := NewClient(server.URL, "fixture-management", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	client.WithConfigBackup(backup)
	start, count, err := client.MoveProviderFamily(context.Background(), "claude", "codex", 2, false, func(source ProviderFamilyEntry) (ProviderFamilyEntry, error) {
		if source.Keys[0].APIKey != "moved" || source.Keys[0].AuthIndex != "move-index" || *source.Keys[0].Priority != 3 {
			t.Errorf("wrong source identity: %+v", source.Keys[0])
		}
		return ProviderFamilyEntry{Keys: []ConfigAPIKey{{APIKey: source.Keys[0].APIKey, BaseURL: "https://relay.test"}}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if start != 1 || count != 1 || writes != 1 || len(written) != 2 {
		t.Fatal("move was not one two-family patch")
	}
	wantSource := stripAuthIndexesFromGroups(decodeGroups(t, sourceJSON))
	wantSource[1]["keys"] = []any{wantSource[1]["keys"].([]any)[0], wantSource[1]["keys"].([]any)[2]}
	if !reflect.DeepEqual(written["claude"], wantSource) || !reflect.DeepEqual(written["codex"][0], targetBefore[0]) {
		t.Fatalf("move changed unrelated stored settings or leaked auth_index:\nclaude=%#v\nwant=%#v\ncodex0=%#v\nwant0=%#v", written["claude"], wantSource, written["codex"][0], targetBefore[0])
	}
	if written["codex"][1]["name"] == "codex-1" {
		t.Fatal("destination group name collided")
	}
	if !reflect.DeepEqual(before[0], written["claude"][0]) {
		t.Fatal("unrelated source group was lost")
	}
}

func TestMoveProviderFamilyRefusesAHiddenSourceDuplicate(t *testing.T) {
	t.Parallel()
	gateway := &groupsGateway{
		family: "claude",
		stored: `[{"name":"team","base-url":"https://relay.test","keys":[{"api-key":"duplicate"},{"api-key":"duplicate"}]}]`,
	}
	client := newGroupsClient(t, gateway)
	_, _, err := client.MoveProviderFamily(context.Background(), "claude", "codex", 0, false,
		func(source ProviderFamilyEntry) (ProviderFamilyEntry, error) {
			t.Fatal("ambiguous source reached conversion")
			return source, nil
		})
	if !errors.Is(err, ErrProviderSourceConflict) {
		t.Fatalf("duplicate source = %v", err)
	}
	if gateway.written != nil || gateway.removed {
		t.Fatal("a source duplicate activated while moving its visible twin")
	}
}

func TestMoveProviderFamilyBackupFailureAndRevisionConflict(t *testing.T) {
	t.Parallel()
	for _, failBackup := range []bool{true, false} {
		t.Run(map[bool]string{true: "backup", false: "revision"}[failBackup], func(t *testing.T) {
			writes := 0
			backup := &recordingBackup{}
			if failBackup {
				backup.err = errors.New("storage unavailable")
			}
			server := newV8Server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/v8/management/config.yaml" && r.URL.Query().Get("raw") == "true":
					const rawYAML = "config-version: 8\n"
					w.Header().Set("ETag", storedConfigVersion(rawYAML))
					_, _ = w.Write([]byte(rawYAML))
				case r.URL.Path == "/v8/management/config/api-keys/claude":
					_, _ = w.Write([]byte(`[{"name":"entry","base-url":"https://relay.test","keys":[{"api-key":"move-key"}]}]`))
				case r.URL.Path == "/v8/management/config/api-keys/codex":
					_, _ = w.Write([]byte(`[]`))
				case r.Method == http.MethodPatch:
					writes++
					w.WriteHeader(http.StatusPreconditionFailed)
					_, _ = w.Write([]byte(`{"error":"config_changed"}`))
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					w.WriteHeader(500)
				}
			}))
			t.Cleanup(server.Close)
			client, err := NewClient(server.URL, "fixture-management", time.Second, false)
			if err != nil {
				t.Fatal(err)
			}
			client.WithConfigBackup(backup)
			_, _, err = client.MoveProviderFamily(context.Background(), "claude", "codex", 0, false, func(source ProviderFamilyEntry) (ProviderFamilyEntry, error) {
				return ProviderFamilyEntry{Keys: []ConfigAPIKey{{APIKey: "new-key", BaseURL: "https://relay.test"}}}, nil
			})
			if failBackup {
				if err == nil || writes != 0 {
					t.Fatal("backup failure did not block the write")
				}
			} else if !errors.Is(err, ErrConfigChanged) || writes != 1 {
				t.Fatalf("revision refusal=%v writes=%d", err, writes)
			}
		})
	}
}
