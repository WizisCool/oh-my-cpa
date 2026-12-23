package operations

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/oh-my-cpa/oh-my-cpa/internal/capability"
	appcrypto "github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

func TestTpsCalculationCapabilitiesSharePreference(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	database, err := repository.Open(ctx, filepath.Join(t.TempDir(), "tps.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	repo := repository.New(database)
	registry := capability.NewRegistry()
	svc := &Service{Repo: repo}
	if err := svc.registerOverview(registry); err != nil {
		t.Fatal(err)
	}
	if err := svc.registerSettingsUpdate(registry); err != nil {
		t.Fatal(err)
	}
	cipher, err := appcrypto.New(strings.Repeat("t", 32))
	if err != nil {
		t.Fatal(err)
	}
	executor := &capability.Executor{Registry: registry, Store: repository.AgentStore{Repo: repo, Cipher: cipher}}
	for _, adapter := range []string{"agent", "mcp"} {
		t.Run(adapter, func(t *testing.T) {
			if err := repo.PutPreference(ctx, repository.PreferenceTpsCalculationMode, `null`); err != nil {
				t.Fatal(err)
			}
			principal := capability.Principal{ID: "administrator", Adapter: adapter, IsAdmin: true}
			readMode := func(want repository.TpsCalculationMode) {
				t.Helper()
				result, err := executor.Invoke(ctx, principal, "omc_overview", json.RawMessage(`{"sections":["settings"]}`), "")
				var ov OverviewOutput
				if err != nil || result.Status != "success" || json.Unmarshal(result.Data, &ov) != nil || ov.Settings == nil || ov.Settings.TPSMode != string(want) {
					t.Fatalf("read: %+v err=%v", result, err)
				}
			}
			for _, raw := range []string{`null`, `"future_mode"`, `{}`, `true`} {
				if err := repo.PutPreference(ctx, repository.PreferenceTpsCalculationMode, raw); err != nil {
					t.Fatal(err)
				}
				readMode(repository.TpsIncludeTTFT)
			}
			for _, mode := range []repository.TpsCalculationMode{repository.TpsIncludeTTFT, repository.TpsExcludeTTFT} {
				input, _ := json.Marshal(map[string]any{"setting": "tps_calculation", "tps_mode": mode})
				result, err := executor.Invoke(ctx, principal, "omc_settings_update", input, "")
				var out SettingsUpdateOutput
				if err != nil || result.Status != "success" || !slices.Contains(result.Invalidates, "preferences") || json.Unmarshal(result.Data, &out) != nil || out.TPSMode != string(mode) {
					t.Fatalf("write: %+v err=%v", result, err)
				}
				stored, isStored, err := repo.GetPreference(ctx, repository.PreferenceTpsCalculationMode)
				if err != nil || !isStored || stored != `"`+string(mode)+`"` {
					t.Fatalf("stored=%s found=%t err=%v", stored, isStored, err)
				}
				readMode(mode)
			}
			for _, input := range []string{`{"setting":"tps_calculation","tps_mode":"unknown"}`, `{"setting":"tps_calculation","tps_mode":""}`, `{"setting":"tps_calculation"}`} {
				result, err := executor.Invoke(ctx, principal, "omc_settings_update", json.RawMessage(input), "")
				if err != nil || result.Status != "error" || result.Code != "invalid_parameters" {
					t.Fatalf("invalid: %+v err=%v", result, err)
				}
				readMode(repository.TpsExcludeTTFT)
			}
			principal.IsAdmin = false
			for _, name := range []string{"omc_overview", "omc_settings_update"} {
				result, err := executor.Invoke(ctx, principal, name, json.RawMessage(`{}`), "")
				if err == nil || err.Error() != "capability_forbidden" {
					t.Fatalf("unauthorized: %+v err=%v", result, err)
				}
			}
		})
	}
}
