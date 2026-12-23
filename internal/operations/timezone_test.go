package operations

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oh-my-cpa/oh-my-cpa/internal/capability"
	appcrypto "github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

func TestTimezoneCapabilitiesUseValidatedPreference(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	database, err := repository.Open(ctx, filepath.Join(t.TempDir(), "timezone.db"))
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
		principal := capability.Principal{ID: "administrator", Adapter: adapter, IsAdmin: true}
		result, err := executor.Invoke(ctx, principal, "omc_settings_update", json.RawMessage(`{"setting":"timezone","timezone":"Asia/Kathmandu"}`), "")
		if err != nil || result.Status != "success" {
			t.Fatalf("%+v %v", result, err)
		}
		result, err = executor.Invoke(ctx, principal, "omc_overview", json.RawMessage(`{"sections":["settings"]}`), "")
		var ov OverviewOutput
		if err != nil || result.Status != "success" || json.Unmarshal(result.Data, &ov) != nil || ov.Settings == nil || ov.Settings.Timezone.EffectiveTimezone != "Asia/Kathmandu" {
			t.Fatalf("%+v %v", result, err)
		}
		result, err = executor.Invoke(ctx, principal, "omc_settings_update", json.RawMessage(`{"setting":"timezone","timezone":"Invalid/Zone"}`), "")
		if err != nil || result.Status != "error" || result.Code != "invalid_timezone" {
			t.Fatalf("%+v %v", result, err)
		}
	}
}
