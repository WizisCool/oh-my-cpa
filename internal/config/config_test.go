package config

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestNormalizeBasePath(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "default", in: "", want: ""},
		{name: "plain", in: "omc", want: "/omc"},
		{name: "trailing", in: "/omc/", want: "/omc"},
		{name: "nested", in: "/tools/omc/", want: "/tools/omc"},
		{name: "root", in: "/", want: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := NormalizeBasePath(test.in)
			if err != nil {
				t.Fatalf("NormalizeBasePath(%q): %v", test.in, err)
			}
			if got != test.want {
				t.Fatalf("NormalizeBasePath(%q) = %q, want %q", test.in, got, test.want)
			}
		})
	}
}

func TestLoadReadsAuthenticationConfiguration(t *testing.T) {
	t.Setenv("OMCPA_BASE_PATH", "/omc")

	t.Setenv("OMCPA_MASTER_KEY", "01234567890123456789012345678901")
	t.Setenv("OMCPA_PUBLIC_URL", "https://example.test/omc")
	for _, name := range []string{"OMCPA_DATA_DIR", "OMCPA_LISTEN_ADDR", "OMCPA_CPA_BASE_URL", "OMCPA_CPA_USAGE_ADDR", "OMCPA_REQUEST_TIMEOUT", "OMCPA_CPA_TLS_SKIP_VERIFY", "OMCPA_CPA_MANAGEMENT_KEY", "OMCPA_VERSION"} {
		prev, had := os.LookupEnv(name)
		t.Cleanup(func() {
			if had {
				_ = os.Setenv(name, prev)
			} else {
				_ = os.Unsetenv(name)
			}
		})
		_ = os.Unsetenv(name)
	}
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PublicURL != "https://example.test/omc" {
		t.Fatalf("authentication config = %#v", cfg)
	}
	if cfg.BasePath != "/omc" {
		t.Fatalf("an explicitly configured legacy sub-path changed: %#v", cfg)
	}
}

func TestNormalizeBasePathRejectsURLSyntax(t *testing.T) {
	for _, value := range []string{"/omc?x=1", "/omc#fragment", "/../omc"} {
		if _, err := NormalizeBasePath(value); err == nil {
			t.Fatalf("NormalizeBasePath(%q) unexpectedly succeeded", value)
		}
	}
}

// clearConfigEnv removes every variable Load reads, so the demo assertions below
// observe the defaults under test rather than the machine's own environment.
func clearConfigEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"OMCPA_BASE_PATH", "OMCPA_DATA_DIR", "OMCPA_LISTEN_ADDR", "OMCPA_MASTER_KEY",
		"OMCPA_PUBLIC_URL", "OMCPA_VERSION", "OMCPA_CPA_BASE_URL", "OMCPA_CPA_USAGE_ADDR",
		"OMCPA_CPA_MANAGEMENT_KEY", "OMCPA_TRUSTED_PROXY_CIDRS", DemoModeEnv, "PORT",
		"OMCPA_UPDATE_CHECK_ENABLED", "OMCPA_OMC_REPO", "OMCPA_CPA_REPO", DefaultLanguageEnv,
		"OMCPA_RANKING_SERVICE_URL", "OMCPA_SQLITE_CACHE_SIZE_MB", "OMCPA_SQLITE_MMAP_SIZE_MB",
		"OMCPA_MODEL_PROVENANCE_INTERVAL", "OMCPA_PRICING_CATALOG_INTERVAL", "OMCPA_CATALOG_REFRESH_COOLDOWN",
	} {
		t.Setenv(name, "")
	}
}

func TestLoadLeavesSelfHostDefaultsAlone(t *testing.T) {
	clearConfigEnv(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.IsDemoMode {
		t.Fatal("demo mode must be off unless it is asked for")
	}
	if cfg.BasePath != "" {
		t.Fatalf("base path = %q, want the site root", cfg.BasePath)
	}
	if cfg.DataDir != "data" {
		t.Fatalf("data dir = %q, want ./data", cfg.DataDir)
	}
	if cfg.DatabasePath != filepath.Join("data", "oh-my-cpa.db") {
		t.Fatalf("database = %q, want the self-hosted file", cfg.DatabasePath)
	}
	if cfg.ListenAddr != ":8080" {
		t.Fatalf("listen addr = %q, want :8080", cfg.ListenAddr)
	}
	if cfg.MasterKey != "" {
		t.Fatalf("self-hosted start must not invent a master key, got %d chars", len(cfg.MasterKey))
	}
	if !cfg.Usage.Enabled {
		t.Fatal("self-hosted capture must stay enabled")
	}
	if len(cfg.TrustedProxyCIDRs) != 0 {
		t.Fatalf("trusted proxies defaulted to %v, want none", cfg.TrustedProxyCIDRs)
	}
	if cfg.SQLite.CacheSizeMB != DefaultSQLiteCacheSizeMB || cfg.SQLite.MmapSizeMB != DefaultSQLiteMmapSizeMB {
		t.Fatalf("sqlite defaults = %+v, want cache=%d mmap=%d", cfg.SQLite, DefaultSQLiteCacheSizeMB, DefaultSQLiteMmapSizeMB)
	}
}

func TestLoadSQLiteConfig(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("OMCPA_SQLITE_CACHE_SIZE_MB", "64")
	t.Setenv("OMCPA_SQLITE_MMAP_SIZE_MB", "256")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("load valid sqlite config: %v", err)
	}
	if cfg.SQLite.CacheSizeMB != 64 || cfg.SQLite.MmapSizeMB != 256 {
		t.Fatalf("sqlite config = %+v, want cache=64 mmap=256", cfg.SQLite)
	}

	for _, invalid := range []struct {
		env, value string
		wantErr    error
	}{
		{"OMCPA_SQLITE_CACHE_SIZE_MB", "1", nil},
		{"OMCPA_SQLITE_CACHE_SIZE_MB", "2048", nil},
		{"OMCPA_SQLITE_CACHE_SIZE_MB", "abc", strconv.ErrSyntax},
		{"OMCPA_SQLITE_MMAP_SIZE_MB", "-1", nil},
		{"OMCPA_SQLITE_MMAP_SIZE_MB", "4096", nil},
		{"OMCPA_SQLITE_MMAP_SIZE_MB", "64m", strconv.ErrSyntax},
	} {
		clearConfigEnv(t)
		t.Setenv(invalid.env, invalid.value)
		_, err := Load()
		if err == nil || !strings.Contains(err.Error(), invalid.env) {
			t.Fatalf("%s=%q error = %v, want error naming %s", invalid.env, invalid.value, err, invalid.env)
		}
		if invalid.wantErr != nil && !errors.Is(err, invalid.wantErr) {
			t.Fatalf("%s=%q error = %v, want errors.Is(_, %v)", invalid.env, invalid.value, err, invalid.wantErr)
		}
	}
}

func TestLoadRankingServiceURL(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("OMCPA_RANKING_SERVICE_URL", " https://ranking.example/ ")
	cfg, err := Load()
	if err != nil || cfg.RankingServiceURL != "https://ranking.example/" {
		t.Fatalf("ranking endpoint = %q, err = %v", cfg.RankingServiceURL, err)
	}
}

func TestLoadParsesTrustedProxyCIDRs(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("OMCPA_TRUSTED_PROXY_CIDRS", "172.18.0.0/16, 2001:db8::/32")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.TrustedProxyCIDRs) != 2 || cfg.TrustedProxyCIDRs[0] != "172.18.0.0/16" || cfg.TrustedProxyCIDRs[1] != "2001:db8::/32" {
		t.Fatalf("trusted proxies = %v", cfg.TrustedProxyCIDRs)
	}

	t.Setenv("OMCPA_TRUSTED_PROXY_CIDRS", "not-a-cidr")
	if _, err := Load(); err == nil {
		t.Fatal("invalid trusted proxy CIDR was accepted")
	}
}

// A platform export is a convenience for the demo only. A self-hosted process
// that happens to inherit PORT must ignore it.
func TestLoadIgnoresPlatformVariablesOutsideIsDemoMode(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("PORT", "4711")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ListenAddr != ":8080" {
		t.Fatalf("listen addr = %q, want :8080", cfg.ListenAddr)
	}
	if cfg.PublicURL != "" {
		t.Fatalf("public URL = %q, want empty", cfg.PublicURL)
	}
}

func TestLoadIsDemoModeIsSelfContained(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv(DemoModeEnv, "true")
	t.Setenv("OMCPA_CPA_BASE_URL", "http://10.0.0.9:8317")
	t.Setenv("OMCPA_CPA_MANAGEMENT_KEY", "inherited-management-key")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.IsDemoMode {
		t.Fatal("demo mode was not read from the environment")
	}
	if cfg.BasePath != "" {
		t.Fatalf("base path = %q, want the site root", cfg.BasePath)
	}
	if cfg.DataDir != filepath.Join(os.TempDir(), "oh-my-cpa-demo") {
		t.Fatalf("data dir = %q, want a temporary directory", cfg.DataDir)
	}
	if cfg.DatabasePath != filepath.Join(cfg.DataDir, "oh-my-cpa-demo.db") {
		t.Fatalf("demo database = %q, want the demo's own file", cfg.DatabasePath)
	}
	if len(cfg.MasterKey) != 64 {
		t.Fatalf("demo master key = %q, want 32 generated bytes as hex", cfg.MasterKey)
	}
	if cfg.CPA != (CPAConfig{}) {
		t.Fatalf("demo must not carry an inherited CPA endpoint: %#v", cfg.CPA)
	}
	if cfg.Usage.Enabled || cfg.Usage.Mode != "off" {
		t.Fatalf("demo capture must be off, got enabled=%v mode=%q", cfg.Usage.Enabled, cfg.Usage.Mode)
	}
}

func TestLoadIsDemoModeHonoursExplicitOverrides(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv(DemoModeEnv, "true")
	t.Setenv("OMCPA_BASE_PATH", "/omc")
	t.Setenv("OMCPA_DATA_DIR", "/data")
	t.Setenv("OMCPA_MASTER_KEY", "01234567890123456789012345678901")
	t.Setenv("OMCPA_LISTEN_ADDR", "127.0.0.1:9000")
	t.Setenv("OMCPA_PUBLIC_URL", "https://demo.example.test")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BasePath != "/omc" || cfg.DataDir != filepath.Clean("/data") || cfg.ListenAddr != "127.0.0.1:9000" {
		t.Fatalf("explicit configuration was overridden: %#v", cfg)
	}
	if cfg.MasterKey != "01234567890123456789012345678901" || cfg.PublicURL != "https://demo.example.test" {
		t.Fatalf("explicit secrets were overridden: %#v", cfg)
	}
}

func TestLoadIsDemoModeAdoptsThePlatformPort(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv(DemoModeEnv, "true")
	t.Setenv("PORT", "3000")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ListenAddr != ":3000" {
		t.Fatalf("listen addr = %q, want the announced :3000", cfg.ListenAddr)
	}
}

// The origin is stated rather than discovered, so a demo deployment records the one it
// was given instead of guessing at the host's.
func TestLoadIsDemoModeUsesTheConfiguredOrigin(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv(DemoModeEnv, "true")
	t.Setenv("OMCPA_PUBLIC_URL", "https://demo.example.test")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PublicURL != "https://demo.example.test" {
		t.Fatalf("public URL = %q, want the configured origin", cfg.PublicURL)
	}
}

func TestLoadRejectsNonBooleanIsDemoMode(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv(DemoModeEnv, "yes")
	if _, err := Load(); err == nil {
		t.Fatal("a non-boolean demo switch was accepted")
	}
}

// Demo keys must differ per process: a fixed one would let any visitor decrypt
// another instance's stored rows if the platform ever reused a volume.
func TestRandomDemoMasterKeyIsUnique(t *testing.T) {
	first, err := randomDemoMasterKey()
	if err != nil {
		t.Fatal(err)
	}
	second, err := randomDemoMasterKey()
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("two demo master keys were identical")
	}
}

func TestUsageIdleIntervals(t *testing.T) {
	for _, tc := range []struct {
		name, base, maximum string
		wantBase, wantMax   time.Duration
		invalid             bool
	}{
		{"defaults", "", "", time.Second, 10 * time.Second, false},
		{"custom", "2s", "5s", 2 * time.Second, 5 * time.Second, false},
		{"fixed", "1s", "1s", time.Second, time.Second, false},
		{"slow base", "30s", "", 30 * time.Second, 30 * time.Second, false},
		{"too small", "2s", "1s", 0, 0, true},
		{"zero", "1s", "0s", 0, 0, true},
		{"invalid", "1s", "abc", 0, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("OMCPA_USAGE_IDLE_INTERVAL", tc.base)
			t.Setenv("OMCPA_USAGE_MAX_IDLE_INTERVAL", tc.maximum)
			cfg, err := loadUsageConfig()
			if tc.invalid {
				if err == nil {
					t.Fatal("invalid interval accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.IdleInterval != tc.wantBase || cfg.MaxIdleInterval != tc.wantMax {
				t.Fatalf("intervals %v / %v", cfg.IdleInterval, cfg.MaxIdleInterval)
			}
		})
	}
}

// TestReleaseCheckConfigReportsAMalformedSwitch holds the release settings to the same rule as
// every other boolean in this file.
//
// Ignoring an unparsable value would be worse here than elsewhere: an operator who typed
// `OMCPA_UPDATE_CHECK_ENABLED=flase` asking to stop the process reaching the internet would get
// a deployment that keeps reaching it, with nothing to say the setting had not been understood.
func TestReleaseCheckConfigReportsAMalformedSwitch(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("OMCPA_UPDATE_CHECK_ENABLED", "flase")
	if _, err := Load(); err == nil {
		t.Fatal("a malformed OMCPA_UPDATE_CHECK_ENABLED was accepted")
	}

	// The defaults and the fork overrides still resolve.
	clearConfigEnv(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Release.Enabled {
		t.Fatal("checking must be ON when the switch is unset, which is the documented default")
	}
	if cfg.Release.OMCRepository != DefaultOMCRepository || cfg.Release.CPARepository != DefaultCPARepository {
		t.Fatalf("sources = %q / %q, want the documented defaults", cfg.Release.OMCRepository, cfg.Release.CPARepository)
	}

	clearConfigEnv(t)
	t.Setenv("OMCPA_UPDATE_CHECK_ENABLED", "false")
	t.Setenv("OMCPA_CPA_REPO", "someone/fork")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Release.Enabled {
		t.Fatal("an explicit false did not stop the sweep")
	}
	if cfg.Release.CPARepository != "someone/fork" {
		t.Fatalf("fork override = %q, want someone/fork", cfg.Release.CPARepository)
	}
}

// A deployment that pins no language leaves the reading language to each visitor's browser, so
// the console follows the reader instead of making them open the language menu.
func TestLoadReadsTheConsoleDefaultLanguage(t *testing.T) {
	clearConfigEnv(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DefaultLanguage != "" {
		t.Fatalf("default language = %q, want every visitor's browser", cfg.DefaultLanguage)
	}

	t.Setenv(DefaultLanguageEnv, "auto")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DefaultLanguage != "" {
		t.Fatalf("an explicit auto = %q, want every visitor's browser", cfg.DefaultLanguage)
	}

	t.Setenv(DefaultLanguageEnv, "en")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DefaultLanguage != "en" {
		t.Fatalf("configured default language = %q, want en", cfg.DefaultLanguage)
	}
	t.Setenv(DefaultLanguageEnv, "fa")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DefaultLanguage != "fa" {
		t.Fatalf("configured default language = %q, want fa", cfg.DefaultLanguage)
	}
}

// A configured language the console cannot read is an operator mistake the page would show to every
// visitor, so it stops the boot and names the variable rather than being ignored silently.
func TestLoadRejectsAnUnknownConsoleDefaultLanguage(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv(DefaultLanguageEnv, "english")
	_, err := Load()
	if err == nil {
		t.Fatal("an unregistered language was accepted")
	}
	if !strings.Contains(err.Error(), DefaultLanguageEnv) {
		t.Fatalf("error does not name the variable: %v", err)
	}
}

// The console's registry is authoritative for which ids exist, and the console keeps no copy of
// this list that could be checked from its own side. An operator may configure any language the
// console reads, so this list has to move with the registry instead of rejecting a new one at boot.
func TestConsoleLanguagesMatchTheConsoleRegistry(t *testing.T) {
	source, err := os.ReadFile("../../apps/web/src/shared/i18n/language.ts")
	if err != nil {
		t.Fatal(err)
	}
	matches := regexp.MustCompile(`\{ id: '([^']+)'`).FindAllStringSubmatch(string(source), -1)
	registered := make([]string, 0, len(matches))
	for _, match := range matches {
		registered = append(registered, match[1])
	}
	if !slices.Equal(registered, ConsoleLanguages) {
		t.Fatalf("console languages = %v, but the registry registers %v", ConsoleLanguages, registered)
	}
}

func TestLoadUsesBuildVersionUnlessOperatorOverridesIt(t *testing.T) {
	clearConfigEnv(t)
	previousVersion := BuildVersion
	BuildVersion = "v0.1.0"
	t.Cleanup(func() { BuildVersion = previousVersion })
	loaded, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Version != "v0.1.0" {
		t.Fatalf("version = %q, want embedded release", loaded.Version)
	}
	t.Setenv("OMCPA_VERSION", "v0.2.0-fork")
	loaded, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Version != "v0.2.0-fork" {
		t.Fatalf("version = %q, want operator override", loaded.Version)
	}
}

func TestResolveBuildInfo(t *testing.T) {
	noBuildInfo := func() (*debug.BuildInfo, bool) { return nil, false }

	injected := resolveBuildInfo(
		"v0.4.6",
		"7DF56074abcdef1234567890abcdef1234567890",
		"2026-11-17T10:10:49+08:00",
		noBuildInfo,
	)
	if want := "Oh My CPA Version: v0.4.6, Commit: 7df56074, BuiltAt: 2026-11-17T02:10:49Z"; injected.Banner() != want {
		t.Fatalf("injected Banner() = %q, want %q", injected.Banner(), want)
	}

	vcsClean := resolveBuildInfo("", "unknown", "", func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{
			Settings: []debug.BuildSetting{
				{Key: "vcs.revision", Value: "e8bb4f57d6c3de8beee632f53f0c0fa033eb34d0"},
				{Key: "vcs.time", Value: "2026-11-18T07:08:48Z"},
				{Key: "vcs.modified", Value: "false"},
			},
		}, true
	})
	if want := "Oh My CPA Version: " + BuildVersion + ", Commit: e8bb4f57, BuiltAt: 2026-11-18T07:08:48Z"; vcsClean.Banner() != want {
		t.Fatalf("vcsClean Banner() = %q, want %q", vcsClean.Banner(), want)
	}

	vcsDirty := resolveBuildInfo("v0.1.0-local", "", "", func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{
			Settings: []debug.BuildSetting{
				{Key: "vcs.revision", Value: "e8bb4f57d6c3de8beee632f53f0c0fa033eb34d0"},
				{Key: "vcs.time", Value: "2026-11-18T07:08:48Z"},
				{Key: "vcs.modified", Value: "true"},
			},
		}, true
	})
	if want := "Oh My CPA Version: v0.1.0-local, Commit: e8bb4f57-dirty, BuiltAt: 2026-11-18T07:08:48Z"; vcsDirty.Banner() != want {
		t.Fatalf("vcsDirty Banner() = %q, want %q", vcsDirty.Banner(), want)
	}

	missing := resolveBuildInfo("", "unknown", "unknown", noBuildInfo)
	if want := "Oh My CPA Version: " + BuildVersion + ", Commit: unknown, BuiltAt: unknown"; missing.Banner() != want {
		t.Fatalf("missing Banner() = %q, want %q", missing.Banner(), want)
	}

	multiline := resolveBuildInfo("v1.0.0\r\ninjected\x1b[31m", "7df56074", "2026-11-17T02:10:49Z", noBuildInfo)
	if want := `Oh My CPA Version: v1.0.0\r\ninjected[31m, Commit: 7df56074, BuiltAt: 2026-11-17T02:10:49Z`; multiline.Banner() != want {
		t.Fatalf("multiline Banner() = %q, want %q", multiline.Banner(), want)
	}
}

func TestLoadCatalogRefreshConfig(t *testing.T) {
	clearConfigEnv(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Catalog.IsConfigured ||
		cfg.Catalog.ModelProvenanceInterval != DefaultModelProvenanceInterval ||
		cfg.Catalog.PricingCatalogInterval != DefaultPricingCatalogInterval ||
		cfg.Catalog.RefreshCooldown != DefaultCatalogRefreshCooldown {
		t.Fatalf("defaults = %+v", cfg.Catalog)
	}

	t.Setenv("OMCPA_MODEL_PROVENANCE_INTERVAL", "0")
	t.Setenv("OMCPA_PRICING_CATALOG_INTERVAL", "45m")
	t.Setenv("OMCPA_CATALOG_REFRESH_COOLDOWN", "1m")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Catalog.ModelProvenanceInterval != 0 ||
		cfg.Catalog.PricingCatalogInterval != 45*time.Minute ||
		cfg.Catalog.RefreshCooldown != time.Minute {
		t.Fatalf("overrides = %+v", cfg.Catalog)
	}

	t.Setenv("OMCPA_CATALOG_REFRESH_COOLDOWN", "-5s")
	if _, err := Load(); err == nil {
		t.Fatal("negative cooldown unexpectedly accepted")
	}
}
