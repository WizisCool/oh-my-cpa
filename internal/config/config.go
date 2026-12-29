package config

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// BuildVersion is injected by release builds; untagged source builds remain incomparable.
var BuildVersion = "v0.1.0-dev"

// BuildCommit and BuiltAt are injected by release and container builds via -ldflags.
// Untagged source builds fall back to Go VCS metadata when available.
var (
	BuildCommit = ""
	BuiltAt     = ""
)

// BuildInfo describes the running Oh My CPA binary for startup diagnostics.
type BuildInfo struct {
	Version string
	Commit  string
	BuiltAt string
}

// Banner formats the startup version line printed before service logs.
func (b BuildInfo) Banner() string {
	return fmt.Sprintf(
		"Oh My CPA Version: %s, Commit: %s, BuiltAt: %s",
		escapeBannerField(b.Version),
		escapeBannerField(b.Commit),
		escapeBannerField(b.BuiltAt),
	)
}

func escapeBannerField(value string) string {
	var builder strings.Builder
	builder.Grow(len(value))
	for _, r := range value {
		switch r {
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteByte(' ')
		default:
			if unicode.IsControl(r) {
				continue
			}
			builder.WriteRune(r)
		}
	}
	return builder.String()
}

// ResolveBuildInfo resolves the running version, commit, and build timestamp from
// explicit overrides, linker-injected metadata, and Go VCS build settings.
func ResolveBuildInfo(versionOverride string) BuildInfo {
	return resolveBuildInfo(versionOverride, BuildCommit, BuiltAt, debug.ReadBuildInfo)
}

func resolveBuildInfo(versionOverride, commitOverride, builtAtOverride string, readInfo func() (*debug.BuildInfo, bool)) BuildInfo {
	version := strings.TrimSpace(versionOverride)
	if version == "" {
		version = strings.TrimSpace(BuildVersion)
	}
	if version == "" {
		version = "unknown"
	}

	commit := normalizeCommit(commitOverride)
	builtAt := normalizeBuiltAt(builtAtOverride)

	if (commit == "" || builtAt == "") && readInfo != nil {
		if info, ok := readInfo(); ok && info != nil {
			var vcsRevision, vcsTime string
			var vcsModified bool
			for _, setting := range info.Settings {
				switch setting.Key {
				case "vcs.revision":
					vcsRevision = setting.Value
				case "vcs.time":
					vcsTime = setting.Value
				case "vcs.modified":
					vcsModified = setting.Value == "true"
				}
			}
			if commit == "" && vcsRevision != "" {
				commit = normalizeCommit(vcsRevision)
				if commit != "" && vcsModified {
					commit += "-dirty"
				}
			}
			if builtAt == "" && vcsTime != "" {
				builtAt = normalizeBuiltAt(vcsTime)
			}
		}
	}

	if commit == "" {
		commit = "unknown"
	}
	if builtAt == "" {
		builtAt = "unknown"
	}

	return BuildInfo{
		Version: version,
		Commit:  commit,
		BuiltAt: builtAt,
	}
}

func normalizeCommit(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "unknown") {
		return ""
	}
	if len(trimmed) > 8 && isHexString(trimmed) {
		return strings.ToLower(trimmed[:8])
	}
	return trimmed
}

func isHexString(value string) bool {
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return value != ""
}

func normalizeBuiltAt(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "unknown") {
		return ""
	}
	if parsed, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return parsed.UTC().Format(time.RFC3339)
	}
	return trimmed
}

// Config contains process configuration. Secrets are read once at startup and
// are never included in API responses.
type Config struct {
	ListenAddr     string
	BasePath       string
	DataDir        string
	DatabasePath   string
	CPA            CPAConfig
	MasterKey      string
	SQLite         SQLiteConfig
	Usage          UsageConfig
	Catalog        CatalogRefreshConfig
	PublicURL      string
	Version        string
	RequestTimeout time.Duration
	TLSSkipVerify  bool
	Release        ReleaseConfig
	Updater        UpdaterConfig
	// GoogleFontsURL is the stylesheet API the font library installs Google Fonts
	// families from (OMCPA_GOOGLE_FONTS_URL); a compatible mirror serves a deployment
	// that cannot reach Google. Validated when the installer is built.
	GoogleFontsURL string
	// RankingServiceURL selects the ranking endpoint at startup (OMCPA_RANKING_SERVICE_URL).
	RankingServiceURL string
	// TrustedProxyCIDRs are the direct peer networks whose forwarding headers
	// may be used for per-client login throttling. Empty means trust none.
	TrustedProxyCIDRs []string
	// DefaultLanguage pins the console's reading language for every visitor
	// (OMCPA_DEFAULT_LANGUAGE). Empty follows each visitor's browser, which is what a
	// deployment that configures nothing gets. The console's own registry
	// (apps/web/src/shared/i18n/language.ts) owns the set; a value outside it fails the boot rather
	// than leaving every visitor in a language the operator did not ask for.
	DefaultLanguage string
	// IsDemoMode turns this process into the public demonstration build: the
	// console is served from fixtures, so it needs no CPA, no management key and
	// no provider credential, and the server refuses every operator surface that
	// would touch real secret material. It is off unless OMCPA_DEMO_MODE is set,
	// which is what keeps the self-hosted default byte-for-byte unchanged.
	IsDemoMode bool
}

// DefaultUpdaterURL is the updater sidecar's address: the name both an installed
// sidecar and the Compose service answer to on a network shared with the console.
const DefaultUpdaterURL = "http://oh-my-cpa-updater:8090"

// UpdaterConfig locates the sidecar(s) and native self-update overrides used to
// apply console updates for OMC and CPA across Docker, native, hybrid, and remote
// deployments.
type UpdaterConfig struct {
	// Enabled is false when the operator turned console updates off; the page then
	// offers none and this process never contacts an updater or mutates binaries.
	Enabled bool
	URL     string
	// URLExplicit is true when OMCPA_UPDATER_URL was explicitly set in the environment,
	// allowing native deployments to delegate OMC updates to an external privileged daemon.
	URLExplicit bool
	// Token optionally overrides the bearer token derived from OMCPA_MASTER_KEY for URL.
	Token string
	// CPAURL optionally routes CLIProxyAPI updates to a dedicated Docker or native
	// updater (for hybrid Docker/native or remote CPA topologies).
	CPAURL string
	// CPAToken optionally overrides the bearer token for CPAURL.
	CPAToken string

	HealthTimeout     time.Duration
	OMCRestartMode    string
	OMCServiceName    string
	OMCRestartCommand string

	CPABinaryPath     string
	CPAContainer      string
	CPAWorkDir        string
	CPAArgs           string
	CPAReleaseVariant string
	CPARestartMode    string
	CPAServiceName    string
	CPARestartCommand string
}

func validateUpdaterHTTPURL(envName, address string) error {
	parsed, err := url.Parse(address)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return fmt.Errorf("%s must be an http(s) URL, got %q", envName, address)
	}
	return nil
}

func loadUpdaterConfig() (UpdaterConfig, error) {
	enabled, err := parseBoolEnv("OMCPA_UPDATER_ENABLED", true)
	if err != nil {
		return UpdaterConfig{}, err
	}
	rawURL := strings.TrimSpace(os.Getenv("OMCPA_UPDATER_URL"))
	urlExplicit := rawURL != ""
	address := DefaultUpdaterURL
	if urlExplicit {
		address = rawURL
	}
	if err := validateUpdaterHTTPURL("OMCPA_UPDATER_URL", address); err != nil {
		return UpdaterConfig{}, err
	}
	cpaURL := strings.TrimSpace(os.Getenv("OMCPA_CPA_UPDATER_URL"))
	if cpaURL != "" {
		if err := validateUpdaterHTTPURL("OMCPA_CPA_UPDATER_URL", cpaURL); err != nil {
			return UpdaterConfig{}, err
		}
	}
	var healthTimeout time.Duration
	if rawTimeout := strings.TrimSpace(os.Getenv("OMCPA_UPDATER_HEALTH_TIMEOUT")); rawTimeout != "" {
		parsed, err := time.ParseDuration(rawTimeout)
		if err != nil || parsed <= 0 {
			return UpdaterConfig{}, fmt.Errorf("OMCPA_UPDATER_HEALTH_TIMEOUT must be a positive duration, got %q", rawTimeout)
		}
		healthTimeout = parsed
	}
	return UpdaterConfig{
		Enabled:           enabled,
		URL:               address,
		URLExplicit:       urlExplicit,
		Token:             strings.TrimSpace(os.Getenv("OMCPA_UPDATER_TOKEN")),
		CPAURL:            cpaURL,
		CPAToken:          strings.TrimSpace(os.Getenv("OMCPA_CPA_UPDATER_TOKEN")),
		HealthTimeout:     healthTimeout,
		OMCRestartMode:    strings.TrimSpace(os.Getenv("OMCPA_UPDATER_RESTART_MODE")),
		OMCServiceName:    strings.TrimSpace(os.Getenv("OMCPA_UPDATER_SERVICE_NAME")),
		OMCRestartCommand: strings.TrimSpace(os.Getenv("OMCPA_UPDATER_RESTART_COMMAND")),
		CPABinaryPath:     strings.TrimSpace(os.Getenv("OMCPA_CPA_BINARY_PATH")),
		CPAContainer:      strings.TrimSpace(os.Getenv("OMCPA_UPDATER_CPA_CONTAINER")),
		CPAWorkDir:        strings.TrimSpace(os.Getenv("OMCPA_CPA_WORK_DIR")),
		CPAArgs:           strings.TrimSpace(os.Getenv("OMCPA_CPA_ARGS")),
		CPAReleaseVariant: strings.TrimSpace(os.Getenv("OMCPA_CPA_RELEASE_VARIANT")),
		CPARestartMode:    strings.TrimSpace(os.Getenv("OMCPA_CPA_RESTART_MODE")),
		CPAServiceName:    strings.TrimSpace(os.Getenv("OMCPA_CPA_SERVICE_NAME")),
		CPARestartCommand: strings.TrimSpace(os.Getenv("OMCPA_CPA_RESTART_COMMAND")),
	}, nil
}

// ReleaseConfig controls the release-observation surface: which published versions
// the console reports, and whether it looks for them on its own.
type ReleaseConfig struct {
	// Enabled gates the background sweep only. The page's own check and the manual
	// button keep working when it is false, because those are an operator asking a
	// question rather than the process deciding to talk to the internet.
	Enabled bool
	// AutoCheck gates the check the page performs when it is opened, independently of
	// Enabled. It exists because two questions are not one: "may this process reach the
	// internet on its own" and "may opening a page spend a request from a shared budget".
	// A self-hosted deployment wants the first disabled and the second enabled - the page
	// exists to answer "is there a newer version". A test suite wants both disabled, since
	// its page visits are not a reader asking anything. The manual button keeps working in
	// both cases, because that is an operator's explicit request.
	AutoCheck bool
	// OMCRepository and CPARepository name the published release sources as
	// "owner/name". Only the identifier is configurable: the host is fixed, so this
	// cannot become a way to make the server fetch an arbitrary address.
	OMCRepository string
	CPARepository string
}

// Default release sources. The gateway default is the upstream the project is built
// against; the console default is this project's own repository. A deployment that
// runs a fork overrides them rather than editing code.
const (
	DefaultOMCRepository = "WizisCool/oh-my-cpa"
	DefaultCPARepository = "router-for-me/CLIProxyAPI"
)

// DemoModeEnv is the switch that turns a self-hosted deployment into the public
// demonstration. The default is deliberately off.
const DemoModeEnv = "OMCPA_DEMO_MODE"

// DefaultLanguageEnv pins the console's reading language. A deployment that names none,
// or names "auto", follows each visitor's browser.
const DefaultLanguageEnv = "OMCPA_DEFAULT_LANGUAGE"

// ConsoleLanguages are the reading languages the console registers, in the order its
// language menu lists them. The console's registry (apps/web/src/shared/i18n/language.ts) is the
// source of truth; a test reads it so this list cannot drift out of it and reject a
// language the console already reads.
var ConsoleLanguages = []string{"zh", "zh-Hant", "en", "ms", "vi", "ru", "fa"}

// loadDefaultLanguage returns the language the operator pinned, or "" when the console
// follows each visitor's browser.
func loadDefaultLanguage() (string, error) {
	raw := strings.TrimSpace(os.Getenv(DefaultLanguageEnv))
	if raw == "" || raw == "auto" {
		return "", nil
	}
	for _, id := range ConsoleLanguages {
		if raw == id {
			return id, nil
		}
	}
	return "", fmt.Errorf("%s must be auto or one of %s: %q", DefaultLanguageEnv, strings.Join(ConsoleLanguages, ", "), raw)
}

// SQLiteConfig controls optional SQLite connection memory settings.
//
// CacheSizeMB sets SQLite's per-connection page cache limit (negative KiB
// PRAGMA cache_size), which is allocated lazily up to the active working set.
// MmapSizeMB defaults to 0 (disabled) so container deployments never risk
// SIGBUS crashes on storage errors unless an operator explicitly opts in.
type SQLiteConfig struct {
	CacheSizeMB int
	MmapSizeMB  int
}

const (
	DefaultSQLiteCacheSizeMB = 32
	MinSQLiteCacheSizeMB     = 2
	MaxSQLiteCacheSizeMB     = 1024
	DefaultSQLiteMmapSizeMB  = 0
	MaxSQLiteMmapSizeMB      = 2047
)

func loadSQLiteConfig() (SQLiteConfig, error) {
	cacheSizeMB := DefaultSQLiteCacheSizeMB
	if raw := strings.TrimSpace(os.Getenv("OMCPA_SQLITE_CACHE_SIZE_MB")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			return SQLiteConfig{}, fmt.Errorf("parse OMCPA_SQLITE_CACHE_SIZE_MB %q: %w", raw, err)
		}
		if parsed < MinSQLiteCacheSizeMB || parsed > MaxSQLiteCacheSizeMB {
			return SQLiteConfig{}, fmt.Errorf("OMCPA_SQLITE_CACHE_SIZE_MB must be between %d and %d: %q", MinSQLiteCacheSizeMB, MaxSQLiteCacheSizeMB, raw)
		}
		cacheSizeMB = parsed
	}
	mmapSizeMB := DefaultSQLiteMmapSizeMB
	if raw := strings.TrimSpace(os.Getenv("OMCPA_SQLITE_MMAP_SIZE_MB")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			return SQLiteConfig{}, fmt.Errorf("parse OMCPA_SQLITE_MMAP_SIZE_MB %q: %w", raw, err)
		}
		if parsed < 0 || parsed > MaxSQLiteMmapSizeMB {
			return SQLiteConfig{}, fmt.Errorf("OMCPA_SQLITE_MMAP_SIZE_MB must be between 0 and %d: %q", MaxSQLiteMmapSizeMB, raw)
		}
		mmapSizeMB = parsed
	}
	return SQLiteConfig{
		CacheSizeMB: cacheSizeMB,
		MmapSizeMB:  mmapSizeMB,
	}, nil
}

// CatalogRefreshConfig governs background CPA model-catalog and provenance
// discovery sweeps. Defaults keep idle fleets quiet while coalescing bursts
// of credential/configuration mutations.
type CatalogRefreshConfig struct {
	// ModelProvenanceInterval is the periodic fallback interval for Model Square
	// provenance sweeps (OMCPA_MODEL_PROVENANCE_INTERVAL). 0 disables periodic
	// sweeps while keeping startup and change-triggered refreshes active.
	ModelProvenanceInterval time.Duration
	// PricingCatalogInterval is the periodic fallback interval for pricing model
	// catalog reconciliation (OMCPA_PRICING_CATALOG_INTERVAL). 0 disables the
	// periodic fallback while keeping startup, change triggers, and daily sync.
	PricingCatalogInterval time.Duration
	// RefreshCooldown is the minimum interval between consecutive change-triggered
	// catalog/provenance sweeps (OMCPA_CATALOG_REFRESH_COOLDOWN).
	RefreshCooldown time.Duration
	// IsConfigured distinguishes an explicit Load() result (where zero values mean
	// disabled) from a zero-valued Config literal in tests.
	IsConfigured bool
}

const (
	DefaultModelProvenanceInterval = 15 * time.Minute
	DefaultPricingCatalogInterval  = 30 * time.Minute
	DefaultCatalogRefreshCooldown  = 30 * time.Second
	DefaultCatalogRefreshDebounce  = 2 * time.Second
)

func loadCatalogRefreshConfig() (CatalogRefreshConfig, error) {
	provenanceInterval, err := parseOptionalDurationEnv("OMCPA_MODEL_PROVENANCE_INTERVAL", DefaultModelProvenanceInterval)
	if err != nil {
		return CatalogRefreshConfig{}, err
	}
	pricingCatalogInterval, err := parseOptionalDurationEnv("OMCPA_PRICING_CATALOG_INTERVAL", DefaultPricingCatalogInterval)
	if err != nil {
		return CatalogRefreshConfig{}, err
	}
	refreshCooldown, err := parseOptionalDurationEnv("OMCPA_CATALOG_REFRESH_COOLDOWN", DefaultCatalogRefreshCooldown)
	if err != nil {
		return CatalogRefreshConfig{}, err
	}
	return CatalogRefreshConfig{
		ModelProvenanceInterval: provenanceInterval,
		PricingCatalogInterval:  pricingCatalogInterval,
		RefreshCooldown:         refreshCooldown,
		IsConfigured:            true,
	}, nil
}

func parseOptionalDurationEnv(name string, fallback time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback, nil
	}
	if raw == "0" {
		return 0, nil
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil || parsed < 0 {
		return 0, fmt.Errorf("%s must be a non-negative duration: %q", name, raw)
	}
	return parsed, nil
}

// UsageConfig controls the request-record pipeline that backs the dashboard and
// every later analytics feature.
type UsageConfig struct {
	// Enabled gates background capture. When false the dashboard still serves
	// whatever was stored before, but nothing new is collected.
	Enabled bool
	// Mode selects the collection path: auto, subscribe, resp_pull, http_pull or off.
	Mode string
	// IdleInterval is the active polling delay; empty queues back off to MaxIdleInterval.
	IdleInterval    time.Duration
	MaxIdleInterval time.Duration
	// BatchSize caps one pop.
	BatchSize int
	// AggregateInterval bounds how stale rollup-assisted queries can get.
	AggregateInterval time.Duration
	// RetentionDays rolls request records; zero keeps everything. The usage
	// facts the dashboard reads are permanent and do not follow it.
	RetentionDays int
	// InboxRetentionDays rolls captured payloads once they are decoded; zero
	// keeps them as long as request records.
	InboxRetentionDays int
	// CollectErrors also subscribes to CPA's push-only errors channel.
	CollectErrors bool
}

type CPAConfig struct {
	BaseURL       string
	UsageAddr     string
	ManagementKey string
}

// NormalizeBasePath returns a clean URL path without a trailing slash. Both an
// empty environment value and "/" mean the site root, which is the default for
// a new installation.
func NormalizeBasePath(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if raw == "/" {
		return "", nil
	}
	if !strings.HasPrefix(raw, "/") {
		raw = "/" + raw
	}
	if strings.ContainsAny(raw, "?#\\") {
		return "", fmt.Errorf("base path must not contain query, fragment, or backslash")
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("base path must not contain control characters")
		}
	}
	for _, segment := range strings.Split(raw, "/") {
		if segment == ".." {
			return "", fmt.Errorf("base path must not contain parent traversal")
		}
	}
	clean := path.Clean(raw)
	if clean == "." || clean == "/" {
		return "", nil
	}
	return clean, nil
}

func Load() (Config, error) {
	demoMode, err := parseBoolEnv(DemoModeEnv, false)
	if err != nil {
		return Config{}, err
	}

	basePath, err := NormalizeBasePath(os.Getenv("OMCPA_BASE_PATH"))
	if err != nil {
		return Config{}, fmt.Errorf("OMCPA_BASE_PATH: %w", err)
	}

	dataDir := strings.TrimSpace(os.Getenv("OMCPA_DATA_DIR"))
	if dataDir == "" {
		dataDir = "./data"
		if demoMode {
			// Demo data is disposable by definition, and the platform that runs the
			// public demo mounts no writable volume: /tmp is the only directory a
			// container image may write to there.
			dataDir = filepath.Join(os.TempDir(), "oh-my-cpa-demo")
		}
	}
	dataDir = filepath.Clean(dataDir)

	listenAddr := strings.TrimSpace(os.Getenv("OMCPA_LISTEN_ADDR"))
	if listenAddr == "" {
		listenAddr = ":8080"
		if demoMode {
			listenAddr = demoListenAddr()
		}
	}

	baseURL := strings.TrimSpace(os.Getenv("OMCPA_CPA_BASE_URL"))
	usageAddr := strings.TrimSpace(os.Getenv("OMCPA_CPA_USAGE_ADDR"))
	if usageAddr == "" && baseURL != "" {
		usageAddr = deriveUsageAddr(baseURL)
	}

	timeout := 15 * time.Second
	if raw := strings.TrimSpace(os.Getenv("OMCPA_REQUEST_TIMEOUT")); raw != "" {
		parsed, parseErr := time.ParseDuration(raw)
		if parseErr != nil || parsed <= 0 {
			return Config{}, fmt.Errorf("OMCPA_REQUEST_TIMEOUT must be a positive duration: %q", raw)
		}
		timeout = parsed
	}

	tlsSkipVerify, err := parseBoolEnv("OMCPA_CPA_TLS_SKIP_VERIFY", false)
	if err != nil {
		return Config{}, err
	}
	trustedProxyCIDRs, err := parseTrustedProxyCIDRs()
	if err != nil {
		return Config{}, err
	}

	masterKey := strings.TrimSpace(os.Getenv("OMCPA_MASTER_KEY"))
	publicURL := strings.TrimSpace(os.Getenv("OMCPA_PUBLIC_URL"))
	if demoMode {
		if masterKey == "" {
			// A demo holds no operator secret to protect, and demanding one would make
			// the deployment refuse to boot over a value nobody needs. Rotating it per
			// process is what makes a restarted demo start from a clean fixture again.
			masterKey, err = randomDemoMasterKey()
			if err != nil {
				return Config{}, err
			}
		}
		// The origin is stated by OMCPA_PUBLIC_URL rather than discovered, because the
		// demonstration no longer runs on a platform that announces one. A demo without
		// it keeps a session cookie usable over plain HTTP, which is what a local run
		// wants; a deployment sets it.
	}

	sqliteConfig, err := loadSQLiteConfig()
	if err != nil {
		return Config{}, err
	}
	usage, err := loadUsageConfig()
	if err != nil {
		return Config{}, err
	}
	catalogRefresh, err := loadCatalogRefreshConfig()
	if err != nil {
		return Config{}, err
	}
	releaseConfig, err := loadReleaseConfig()
	if err != nil {
		return Config{}, err
	}
	updaterConfig, err := loadUpdaterConfig()
	if err != nil {
		return Config{}, err
	}
	defaultLanguage, err := loadDefaultLanguage()
	if err != nil {
		return Config{}, err
	}
	if demoMode {
		// The fixture database is the whole history, and there is no CPA queue to
		// drain: leaving capture on would only poll an upstream that does not
		// exist and overwrite the fixture with nothing.
		usage.Enabled = false
		usage.Mode = "off"
	}

	cpa := CPAConfig{
		BaseURL:       baseURL,
		UsageAddr:     usageAddr,
		ManagementKey: strings.TrimSpace(os.Getenv("OMCPA_CPA_MANAGEMENT_KEY")),
	}
	if demoMode {
		// The real endpoint is replaced by the in-process fixture once it is
		// listening; see internal/demo. Clearing it here keeps the fixture the only
		// credential a demo can carry, even if the deployment inherits a stale one.
		cpa = CPAConfig{}
	}

	databasePath := filepath.Join(dataDir, "oh-my-cpa.db")
	if demoMode {
		// A demo database is per-boot: it is deleted and rebuilt so the history always
		// ends at the moment the visitor arrives. The file has its own name so that a
		// deployment which pointed the demo at a directory holding real data cannot
		// have that data deleted with it.
		databasePath = filepath.Join(dataDir, "oh-my-cpa-demo.db")
	}

	return Config{
		ListenAddr:        listenAddr,
		SQLite:            sqliteConfig,
		Usage:             usage,
		Catalog:           catalogRefresh,
		BasePath:          basePath,
		DataDir:           dataDir,
		DatabasePath:      databasePath,
		MasterKey:         masterKey,
		PublicURL:         publicURL,
		Version:           envOr("OMCPA_VERSION", BuildVersion),
		RequestTimeout:    timeout,
		TLSSkipVerify:     tlsSkipVerify,
		TrustedProxyCIDRs: trustedProxyCIDRs,
		Release:           releaseConfig,
		Updater:           updaterConfig,
		GoogleFontsURL:    strings.TrimSpace(os.Getenv("OMCPA_GOOGLE_FONTS_URL")),
		RankingServiceURL: strings.TrimSpace(os.Getenv("OMCPA_RANKING_SERVICE_URL")),
		DefaultLanguage:   defaultLanguage,
		CPA:               cpa,
		IsDemoMode:        demoMode,
	}, nil
}

// loadReleaseConfig reads the release-observation settings.
//
// A malformed boolean is reported rather than ignored, matching every other switch in this
// file. Ignoring it would leave a deployment that asked to stop reaching the internet doing
// exactly that, with nothing to indicate the setting had not been understood.
func loadReleaseConfig() (ReleaseConfig, error) {
	enabled, err := parseBoolEnv("OMCPA_UPDATE_CHECK_ENABLED", true)
	if err != nil {
		return ReleaseConfig{}, err
	}
	autoCheck, err := parseBoolEnv("OMCPA_UPDATE_CHECK_ON_PAGE_LOAD", true)
	if err != nil {
		return ReleaseConfig{}, err
	}
	return ReleaseConfig{
		Enabled:       enabled,
		AutoCheck:     autoCheck,
		OMCRepository: envOr("OMCPA_OMC_REPO", DefaultOMCRepository),
		CPARepository: envOr("OMCPA_CPA_REPO", DefaultCPARepository),
	}, nil
}

func parseTrustedProxyCIDRs() ([]string, error) {
	raw := strings.TrimSpace(os.Getenv("OMCPA_TRUSTED_PROXY_CIDRS"))
	if raw == "" {
		return nil, nil
	}
	networks := make([]string, 0)
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		_, network, err := net.ParseCIDR(entry)
		if err != nil {
			return nil, fmt.Errorf("OMCPA_TRUSTED_PROXY_CIDRS contains %q: %w", entry, err)
		}
		networks = append(networks, network.String())
	}
	return networks, nil
}

// demoListenAddr resolves the port the public demo serves on. A container
// platform routes to a port it chooses and announces it through PORT, while a
// local run keeps the documented default.
func demoListenAddr() string {
	if port := strings.TrimSpace(os.Getenv("PORT")); port != "" {
		return ":" + port
	}
	return ":8080"
}

// randomDemoMasterKey mints the per-process key that encrypts the demo's
// disposable local state. It is never displayed, exported or persisted.
func randomDemoMasterKey() (string, error) {
	material := make([]byte, 32)
	if _, err := rand.Read(material); err != nil {
		return "", fmt.Errorf("generate demo master key: %w", err)
	}
	return hex.EncodeToString(material), nil
}

func deriveUsageAddr(rawBaseURL string) string {
	parsed, err := url.Parse(rawBaseURL)
	if err != nil || parsed.Hostname() == "" {
		return ""
	}
	port := parsed.Port()
	if port == "" {
		port = "8317"
	}
	return parsed.Hostname() + ":" + port
}

func parseBoolEnv(name string, fallback bool) (bool, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s must be boolean: %q", name, raw)
	}
	return value, nil
}

func envOr(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

// loadUsageConfig reads the request-record pipeline settings.
func loadUsageConfig() (UsageConfig, error) {
	enabled, err := parseBoolEnv("OMCPA_USAGE_INGEST_ENABLED", true)
	if err != nil {
		return UsageConfig{}, err
	}
	collectErrors, err := parseBoolEnv("OMCPA_USAGE_COLLECT_ERRORS", true)
	if err != nil {
		return UsageConfig{}, err
	}
	idleInterval := time.Second
	if raw := strings.TrimSpace(os.Getenv("OMCPA_USAGE_IDLE_INTERVAL")); raw != "" {
		parsed, parseErr := time.ParseDuration(raw)
		if parseErr != nil || parsed <= 0 {
			return UsageConfig{}, fmt.Errorf("OMCPA_USAGE_IDLE_INTERVAL must be a positive duration: %q", raw)
		}
		idleInterval = parsed
	}
	maxIdleInterval := max(idleInterval, 10*time.Second)
	if raw := strings.TrimSpace(os.Getenv("OMCPA_USAGE_MAX_IDLE_INTERVAL")); raw != "" {
		parsed, parseErr := time.ParseDuration(raw)
		if parseErr != nil || parsed < idleInterval {
			return UsageConfig{}, fmt.Errorf("OMCPA_USAGE_MAX_IDLE_INTERVAL must be at least OMCPA_USAGE_IDLE_INTERVAL: %q", raw)
		}
		maxIdleInterval = parsed
	}
	aggregateInterval := 15 * time.Second
	if raw := strings.TrimSpace(os.Getenv("OMCPA_USAGE_AGGREGATE_INTERVAL")); raw != "" {
		parsed, parseErr := time.ParseDuration(raw)
		if parseErr != nil || parsed <= 0 {
			return UsageConfig{}, fmt.Errorf("OMCPA_USAGE_AGGREGATE_INTERVAL must be a positive duration: %q", raw)
		}
		aggregateInterval = parsed
	}
	batchSize := 1000
	if raw := strings.TrimSpace(os.Getenv("OMCPA_USAGE_BATCH_SIZE")); raw != "" {
		parsed, parseErr := strconv.Atoi(raw)
		if parseErr != nil || parsed <= 0 || parsed > 10000 {
			return UsageConfig{}, fmt.Errorf("OMCPA_USAGE_BATCH_SIZE must be between 1 and 10000: %q", raw)
		}
		batchSize = parsed
	}
	// Request records are what the request list, the quota estimates and the price
	// previews read. The dashboard does not depend on them: its history lives in
	// the permanent usage facts. Ninety days matches the longest window the request
	// list offers, so every preset it shows is fully backed by stored records.
	retentionDays := 90
	if raw := strings.TrimSpace(os.Getenv("OMCPA_USAGE_RETENTION_DAYS")); raw != "" {
		parsed, parseErr := strconv.Atoi(raw)
		if parseErr != nil || parsed < 0 {
			return UsageConfig{}, fmt.Errorf("OMCPA_USAGE_RETENTION_DAYS must be zero or positive: %q", raw)
		}
		retentionDays = parsed
	}
	// A decoded payload is only read again to replay a record after a decoder fix,
	// so a week is a replay window, not an archive. Payloads are several times the
	// size of the records they produce, which is why they do not share the long
	// horizon.
	inboxRetentionDays := 7
	if raw := strings.TrimSpace(os.Getenv("OMCPA_USAGE_INBOX_RETENTION_DAYS")); raw != "" {
		parsed, parseErr := strconv.Atoi(raw)
		if parseErr != nil || parsed < 0 {
			return UsageConfig{}, fmt.Errorf("OMCPA_USAGE_INBOX_RETENTION_DAYS must be zero or positive: %q", raw)
		}
		inboxRetentionDays = parsed
	}
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("OMCPA_USAGE_INGEST_MODE")))
	if mode == "" {
		mode = "auto"
	}
	switch mode {
	case "auto", "subscribe", "resp_pull", "http_pull", "off":
	default:
		return UsageConfig{}, fmt.Errorf("OMCPA_USAGE_INGEST_MODE must be auto, subscribe, resp_pull, http_pull or off")
	}
	return UsageConfig{
		Enabled:            enabled,
		Mode:               mode,
		IdleInterval:       idleInterval,
		MaxIdleInterval:    maxIdleInterval,
		BatchSize:          batchSize,
		AggregateInterval:  aggregateInterval,
		RetentionDays:      retentionDays,
		InboxRetentionDays: inboxRetentionDays,
		CollectErrors:      collectErrors,
	}, nil
}
