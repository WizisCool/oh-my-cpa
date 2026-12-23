package management

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/configyaml"
)

// CONFIG_YAML_LIMIT bounds a whole configuration document in either direction.
const CONFIG_YAML_LIMIT = 2 * 1024 * 1024

// ErrConfigYAMLTooLarge reports a YAML document that exceeds CONFIG_YAML_LIMIT.
var ErrConfigYAMLTooLarge = errors.New("configuration YAML exceeds 2MB limit")

// ConfigScalarsDTO contains safe, non-sensitive projected scalar configuration.
type ConfigScalarsDTO struct {
	ProxyURL               string `json:"proxy_url"`
	WSAuth                 bool   `json:"ws_auth"`
	ForceModelPrefix       bool   `json:"force_model_prefix"`
	Debug                  bool   `json:"debug"`
	RequestLog             bool   `json:"request_log"`
	LoggingToFile          bool   `json:"logging_to_file"`
	LogsMaxTotalSizeMB     int64  `json:"logs_max_total_size_mb"`
	ErrorLogsMaxFiles      int64  `json:"error_logs_max_files"`
	RoutingStrategy        string `json:"routing_strategy"`
	RequestRetry           int64  `json:"request_retry"`
	MaxRetryInterval       int64  `json:"max_retry_interval"`
	MaxRetryCredentials    int64  `json:"max_retry_credentials"`
	UsageStatisticsEnabled bool   `json:"usage_statistics_enabled"`
}

type scalarDef struct {
	Path []string
	Kind string // "bool", "string", "int", "strategy"
	// Default is what CPA runs with when the stored file omits the setting. The
	// v8 view is the stored document without runtime defaults, so the two that
	// are not a zero value are applied here (measured on CPA v8.0.2).
	Default any
}

var knownScalars = map[string]scalarDef{
	"debug":                    {Path: []string{"observability", "logs", "debug"}, Kind: "bool"},
	"proxy_url":                {Path: []string{"requests", "proxy-url"}, Kind: "string"},
	"request_log":              {Path: []string{"observability", "logs", "request-log"}, Kind: "bool"},
	"logging_to_file":          {Path: []string{"observability", "logs", "logging-to-file"}, Kind: "bool"},
	"usage_statistics_enabled": {Path: []string{"observability", "usage", "usage-statistics-enabled"}, Kind: "bool"},
	"request_retry":            {Path: []string{"routing", "retry", "request-retry"}, Kind: "int"},
	"max_retry_interval":       {Path: []string{"routing", "retry", "max-retry-interval"}, Kind: "int"},
	"max_retry_credentials":    {Path: []string{"routing", "retry", "max-retry-credentials"}, Kind: "int"},
	"ws_auth":                  {Path: []string{"oauth", "providers", "aistudio", "ws-auth"}, Kind: "bool", Default: true},
	"force_model_prefix":       {Path: []string{"routing", "force-model-prefix"}, Kind: "bool"},
	"routing_strategy":         {Path: []string{"routing", "strategy"}, Kind: "strategy", Default: "round-robin"},
	"logs_max_total_size_mb":   {Path: []string{"observability", "logs", "logs-max-total-size-mb"}, Kind: "int"},
	"error_logs_max_files":     {Path: []string{"observability", "logs", "error-logs-max-files"}, Kind: "int", Default: int64(10)},
}

// ConfigScalars reads the scalar settings from the v8 configuration view.
func (c *Client) ConfigScalars(ctx context.Context) (ConfigScalarsDTO, error) {
	view, _, err := c.ConfigView(ctx)
	if err != nil {
		return ConfigScalarsDTO{}, err
	}
	return ConfigScalarsFromView(view), nil
}

// ConfigScalarsFromView projects scalar settings from an already-fetched v8
// configuration view so callers reading multiple slices avoid a second GET /config.
func ConfigScalarsFromView(view map[string]any) ConfigScalarsDTO {
	read := func(key string) any {
		def := knownScalars[key]
		if value, ok := ValueAt(view, def.Path); ok && value != nil {
			return value
		}
		return def.Default
	}
	return ConfigScalarsDTO{
		// The proxy URL can carry credentials; a scalar projection never does.
		ProxyURL:               configyaml.SanitizeProxyURL(stringValue(read("proxy_url"))),
		WSAuth:                 boolValue(read("ws_auth")),
		ForceModelPrefix:       boolValue(read("force_model_prefix")),
		Debug:                  boolValue(read("debug")),
		RequestLog:             boolValue(read("request_log")),
		LoggingToFile:          boolValue(read("logging_to_file")),
		LogsMaxTotalSizeMB:     int64Value(read("logs_max_total_size_mb")),
		ErrorLogsMaxFiles:      int64Value(read("error_logs_max_files")),
		RoutingStrategy:        stringValue(read("routing_strategy")),
		RequestRetry:           int64Value(read("request_retry")),
		MaxRetryInterval:       int64Value(read("max_retry_interval")),
		MaxRetryCredentials:    int64Value(read("max_retry_credentials")),
		UsageStatisticsEnabled: boolValue(read("usage_statistics_enabled")),
	}
}

// KnownScalarKeys returns a copy of all supported scalar configuration keys.
func KnownScalarKeys() []string {
	keys := make([]string, 0, len(knownScalars))
	for key := range knownScalars {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// ScalarConfigChange maps one allowlisted scalar key and validated value onto its
// canonical v8 configuration path so multiple scalar writes can merge into one request.
func ScalarConfigChange(key string, value any) (ConfigChange, error) {
	def, ok := knownScalars[key]
	if !ok {
		return ConfigChange{}, fmt.Errorf("unknown scalar key: %s", key)
	}
	return ConfigChange{Path: slices.Clone(def.Path), Value: value}, nil
}

// ApplyScalarToDTO updates one projected scalar field in-memory using the same
// sanitization rules as ConfigScalars.
func ApplyScalarToDTO(dto *ConfigScalarsDTO, key string, value any) {
	if dto == nil {
		return
	}
	switch key {
	case "proxy_url":
		dto.ProxyURL = configyaml.SanitizeProxyURL(stringValue(value))
	case "ws_auth":
		dto.WSAuth = boolValue(value)
	case "force_model_prefix":
		dto.ForceModelPrefix = boolValue(value)
	case "debug":
		dto.Debug = boolValue(value)
	case "request_log":
		dto.RequestLog = boolValue(value)
	case "logging_to_file":
		dto.LoggingToFile = boolValue(value)
	case "logs_max_total_size_mb":
		dto.LogsMaxTotalSizeMB = int64Value(value)
	case "error_logs_max_files":
		dto.ErrorLogsMaxFiles = int64Value(value)
	case "routing_strategy":
		dto.RoutingStrategy = stringValue(value)
	case "request_retry":
		dto.RequestRetry = int64Value(value)
	case "max_retry_interval":
		dto.MaxRetryInterval = int64Value(value)
	case "max_retry_credentials":
		dto.MaxRetryCredentials = int64Value(value)
	case "usage_statistics_enabled":
		dto.UsageStatisticsEnabled = boolValue(value)
	}
}

// UpdateConfigScalar writes one scalar setting at its v8 path.
func (c *Client) UpdateConfigScalar(ctx context.Context, key string, value any) error {
	change, err := ScalarConfigChange(key, value)
	if err != nil {
		return err
	}
	return c.ApplyConfigChanges(ctx, []ConfigChange{change})
}

// ValueAt walks a decoded JSON object along a v8 path.
func ValueAt(view map[string]any, path []string) (any, bool) {
	var current any = view
	for _, key := range path {
		object, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		current, ok = object[key]
		if !ok {
			return nil, false
		}
	}
	return current, true
}

// ConfigView returns CPA's v8 view of the stored configuration as JSON. It is
// the stored document, not the runtime configuration: omitted settings stay
// omitted. The overview layer must project it into a non-sensitive DTO before
// sending anything to a browser. Concurrent callers at the same config write
// sequence coalesce onto a single in-flight request (returning deep clones)
// unless ctx carries WithFreshConfig.
func (c *Client) ConfigView(ctx context.Context) (map[string]any, ResponseMeta, error) {
	if c == nil {
		return nil, ResponseMeta{}, errors.New("CPA client is not initialized")
	}
	fetch := func(callCtx context.Context) (configViewFetchResult, error) {
		readSeq := c.configReadSeq()
		v8Gen := c.managementV8Gen()
		var response map[string]any
		meta, err := c.DoJSONWithMeta(callCtx, http.MethodGet, "/config", &response)
		if err != nil {
			return configViewFetchResult{meta: meta}, err
		}
		if response == nil {
			response = map[string]any{}
		}
		if IsCompleteV8ConfigView(response) {
			c.recordManagementV8IfGen(v8Gen)
		}
		c.observeConfigETagIfSeq(meta.Header.Get("ETag"), readSeq)
		c.markStrongConfigViewETag(meta.Header.Get("ETag"))
		return configViewFetchResult{view: response, meta: meta}, nil
	}
	if isFreshConfigRequested(ctx) {
		res, err := fetch(ctx)
		if err != nil {
			return nil, res.meta, err
		}
		return res.view, res.meta, nil
	}
	gw := c.credentialCache().gateway(c.cacheScope(), true)
	if gw == nil {
		res, err := fetch(ctx)
		if err != nil {
			return nil, res.meta, err
		}
		return res.view, res.meta, nil
	}
	flightKey := fmt.Sprintf("cfg:%d", c.configReadSeq())
	res, err := gw.configViewFlight.Do(ctx, flightKey, fetch)
	if err != nil {
		return nil, cloneResponseMeta(res.meta), err
	}
	return DeepCloneJSONMap(res.view), cloneResponseMeta(res.meta), nil
}

// ConfigYAML returns CPA's v8 view of the stored configuration as YAML: the
// document every v8 write is based on, with secrets included. Reading it never
// migrates the stored file.
func (c *Client) ConfigYAML(ctx context.Context) (string, error) {
	yaml, _, err := c.ConfigYAMLWithMeta(ctx)
	return yaml, err
}

// ConfigYAMLWithMeta includes CPA's stored-file ETag, which is distinct from
// the revision of the normalized YAML view. Concurrent callers at the same
// config write sequence coalesce onto one in-flight request unless ctx carries
// WithFreshConfig.
func (c *Client) ConfigYAMLWithMeta(ctx context.Context) (string, ResponseMeta, error) {
	if c == nil {
		return "", ResponseMeta{}, errors.New("CPA client is not initialized")
	}
	fetch := func(callCtx context.Context) (configYAMLFetchResult, error) {
		readSeq := c.configReadSeq()
		request, err := c.newRequest(callCtx, http.MethodGet, "/config.yaml", nil, "")
		if err != nil {
			return configYAMLFetchResult{}, err
		}
		data, meta, err := c.doBytes(request, CONFIG_YAML_LIMIT)
		if err != nil {
			return configYAMLFetchResult{meta: meta}, err
		}
		c.observeConfigETagIfSeq(meta.Header.Get("ETag"), readSeq)
		return configYAMLFetchResult{yaml: string(data), meta: meta}, nil
	}
	if isFreshConfigRequested(ctx) {
		res, err := fetch(ctx)
		return res.yaml, res.meta, err
	}
	gw := c.credentialCache().gateway(c.cacheScope(), true)
	if gw == nil {
		res, err := fetch(ctx)
		return res.yaml, res.meta, err
	}
	flightKey := fmt.Sprintf("yaml:%d", c.configReadSeq())
	res, err := gw.configYAMLFlight.Do(ctx, flightKey, fetch)
	return res.yaml, cloneResponseMeta(res.meta), err
}

// StoredConfigYAML returns the configuration file exactly as CPA stores it on
// disk without v8 layout projection, migration, comment rewriting, or YAML
// re-encoding (CPA v8.1.29+: GET /v8/management/config.yaml?raw=true).
func (c *Client) StoredConfigYAML(ctx context.Context) (string, error) {
	if c == nil {
		return "", errors.New("CPA client is not initialized")
	}
	request, err := c.newRequest(ctx, http.MethodGet, "/config.yaml?raw=true", nil, "")
	if err != nil {
		return "", err
	}
	data, meta, err := c.doBytes(request, CONFIG_YAML_LIMIT)
	if err != nil {
		return "", err
	}
	etag := strings.TrimSpace(meta.Header.Get("ETag"))
	// CPA v8.1.29+ tags GET /v8/management/config.yaml?raw=true with the strong
	// 64-hex SHA-256 ETag of the untouched on-disk bytes. Require that exact
	// strong tag to match the returned bytes so neither an older v8 gateway
	// ignoring ?raw=true nor an intermediary omitting/weakening ETag can pass
	// projected YAML off as an exact stored-file backup.
	if !isSHA256StrongETag(etag) || !strings.EqualFold(etag, storedConfigVersion(string(data))) {
		return "", fmt.Errorf("%w: /v8/management/config.yaml?raw=true lacks a matching SHA-256 ETag, so the bytes cannot be verified as stored", ErrManagementV8Required)
	}
	return string(data), nil
}

// isSHA256StrongETag reports whether tag is a quoted 64-character hex SHA-256
// strong entity tag matching CPA's stored-file ETag format (`"<sha256-hex>"`).
func isSHA256StrongETag(tag string) bool {
	tag = strings.TrimSpace(tag)
	if len(tag) != 66 || tag[0] != '"' || tag[len(tag)-1] != '"' {
		return false
	}
	for i := 1; i < len(tag)-1; i++ {
		b := tag[i]
		isHex := (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

// ConfigETagCheckResult summarizes a lightweight conditional probe against CPA's
// stored-config entity tag. Reliable is false when the gateway or an intermediary
// does not return a usable strong ETag (or 304 Not Modified), signalling callers
// to fall back to a full configuration comparison.
type ConfigETagCheckResult struct {
	Changed  bool
	Reliable bool
	ETag     string
}

// IsStrongETag reports whether tag is a non-empty RFC 9110 strong entity tag
// (quoted opaque-tag of valid etagc bytes without the weak W/ prefix).
func IsStrongETag(tag string) bool {
	tag = strings.TrimSpace(tag)
	if len(tag) <= 2 || tag[0] != '"' || tag[len(tag)-1] != '"' {
		return false
	}
	inner := tag[1 : len(tag)-1]
	for i := range len(inner) {
		b := inner[i]
		// RFC 9110 section 8.8.3: etagc = %x21 / %x23-7E / obs-text (%x80-FF).
		if b != 0x21 && (b < 0x23 || b > 0x7E) && b < 0x80 {
			return false
		}
	}
	return true
}

// ConfigETagCheck issues a lightweight GET to /v8/management/config/config-version
// (1-byte response body on CPA v8, zero YAML or secrets) to check whether the
// stored configuration's strong ETag still matches expectedETag.
//
// CPA v8.0.31+ serves both /v8/management/config.yaml and /v8/management/config/config-version
// through the same ConfigV8 handler, tagging both responses with the SHA-256 of the
// on-disk configuration bytes. When expectedETag is a strong ETag, If-None-Match is
// also sent so gateways or intermediaries that support conditional 304 responses can
// answer with no body.
func (c *Client) ConfigETagCheck(ctx context.Context, expectedETag string) (ConfigETagCheckResult, error) {
	if c == nil {
		return ConfigETagCheckResult{}, errors.New("CPA client is not initialized")
	}
	if err := c.requireManagementV8(ctx); err != nil {
		return ConfigETagCheckResult{}, err
	}
	v8Gen := c.managementV8Gen()
	request, err := c.newRequest(ctx, http.MethodGet, MANAGEMENT_V8_PROBE_ENDPOINT, nil, "")
	if err != nil {
		return ConfigETagCheckResult{}, err
	}
	readSeq := c.configReadSeq()
	expectedETag = strings.TrimSpace(expectedETag)
	hasStrongExpected := IsStrongETag(expectedETag)
	if hasStrongExpected {
		request.Header.Set("If-None-Match", expectedETag)
	}
	request.Header.Set("Accept", "application/json")
	response, meta, err := c.sendAccepting(request, http.StatusNotModified)
	if err != nil {
		// An intermediary that rejects conditional probes with 404/405/501 still
		// allows full YAML/runtime reads; degrade to unreliable rather than failing
		// every periodic refresh tick, while keeping transient errors (e.g. 503) intact.
		if IsMissingCapability(err) {
			return ConfigETagCheckResult{Reliable: false}, nil
		}
		return ConfigETagCheckResult{}, err
	}
	defer response.Body.Close()

	respETag := strings.TrimSpace(meta.Header.Get("ETag"))
	if response.StatusCode == http.StatusNotModified {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4*1024))
		if !hasStrongExpected {
			return ConfigETagCheckResult{Reliable: false, ETag: respETag}, nil
		}
		if respETag != "" && (!IsStrongETag(respETag) || respETag != expectedETag) {
			return ConfigETagCheckResult{Reliable: false, ETag: respETag}, nil
		}
		c.extendManagementV8TTLIfGen(v8Gen)
		return ConfigETagCheckResult{Changed: false, Reliable: true, ETag: expectedETag}, nil
	}

	if response.StatusCode != http.StatusOK {
		return ConfigETagCheckResult{Reliable: false, ETag: respETag}, nil
	}

	data, readErr := io.ReadAll(io.LimitReader(response.Body, 4*1024+1))
	if readErr != nil {
		return ConfigETagCheckResult{}, fmt.Errorf("read CPA config-version response: %w", readErr)
	}
	if len(data) > 4*1024 {
		return ConfigETagCheckResult{Reliable: false, ETag: respETag}, nil
	}
	var version int
	if json.Unmarshal(bytes.TrimSpace(data), &version) != nil || version != 8 {
		return ConfigETagCheckResult{Reliable: false, ETag: respETag}, nil
	}
	c.recordManagementV8IfGen(v8Gen)
	if !IsStrongETag(respETag) || !hasStrongExpected {
		return ConfigETagCheckResult{Reliable: false, ETag: respETag}, nil
	}
	c.observeConfigETagIfSeq(respETag, readSeq)
	c.markStrongConfigViewETag(respETag)
	return ConfigETagCheckResult{
		Changed:  respETag != expectedETag,
		Reliable: true,
		ETag:     respETag,
	}, nil
}

type configWriteObserverKey struct{}

// WithConfigWriteObserver reports each accepted configuration write's stored-file
// ETag. An empty tag means the gateway could not certify its saved version.
func WithConfigWriteObserver(ctx context.Context, observe func(string)) context.Context {
	return context.WithValue(ctx, configWriteObserverKey{}, observe)
}

// UpdateConfigYAML replaces the whole configuration with a v8 document. CPA
// rejects legacy field names, so a document it accepts is fully effective.
func (c *Client) UpdateConfigYAML(ctx context.Context, rawYAML string) error {
	if c == nil {
		return errors.New("CPA client is not initialized")
	}
	if len(rawYAML) > CONFIG_YAML_LIMIT {
		return ErrConfigYAMLTooLarge
	}
	stored, err := c.keepStoredConfigChecked(
		WithBackupReason(ctx, BackupReasonConfigSource),
		func(stored string) error { return ensureDocumentManagementSecretKeyUnchanged(stored, rawYAML) },
	)
	if err != nil {
		return err
	}
	version := storedConfigVersion(stored)
	_, err = c.writeConfigAt(ctx, http.MethodPut, "/config.yaml", []byte(rawYAML), "application/yaml", &version)
	return err
}

// ErrManagementSecretKeyChange reports a configuration write that would rotate
// the CPA management key. That key is also OMC's deployment credential, login
// password and usage-collector credential; changing only CPA's copy leaves
// every running OMC client on the old value and cannot survive a restart from
// the unchanged environment.
var ErrManagementSecretKeyChange = errors.New("the CPA management key is deployment-owned; rotate it through the deployment environment and restart CPA and Oh My CPA together")

// ErrConfigChanged reports a write CPA refused because the stored file is no
// longer the version OMC read (and backed up) before writing: another writer
// saved in between. Nothing of that request was written.
var ErrConfigChanged = errors.New("the CPA configuration changed after it was read")

// ErrConfigRevisionProofMissing reports that a CPA v8 configuration read
// omitted or weakened its strong ETag, so OMC cannot bind the read to
// If-Match before writing. This typically points to an intermediary or reverse
// proxy stripping or weakening ETag headers on /v8/management/config/*.
var ErrConfigRevisionProofMissing = errors.New("CPA configuration read lacks a strong ETag revision proof; check that any proxy preserves strong ETag headers on /v8/management/config/*")

// storedConfigVersion is CPA's entity tag for a stored file: the SHA-256 of its
// exact bytes, which is what CPA v8.0.31+ compares If-Match against. The
// stored file is read before every write for its backup, so sending its tag
// makes CPA replace exactly the version that was backed up, or refuse.
// StoredConfigETag computes CPA's strong SHA-256 ETag for raw on-disk config bytes.
func StoredConfigETag(stored string) string {
	return storedConfigVersion(stored)
}

func storedConfigVersion(stored string) string {
	sum := sha256.Sum256([]byte(stored))
	return `"` + hex.EncodeToString(sum[:]) + `"`
}

// writeConfigAt sends one configuration write guarded by version, then
// advances version to the tag CPA reports for the file it saved, so the next
// request of a change set is guarded against writers in between too. An empty
// version sends the write unconditionally: a gateway older than v8.0.31
// reports no tag, and CPA omits it when it cannot read its save back. Older
// gateways ignore If-Match, so the guard costs them nothing.
func (c *Client) writeConfigAt(ctx context.Context, method, endpoint string, data []byte, contentType string, version *string) (ResponseMeta, error) {
	var body io.Reader
	if data != nil {
		body = bytes.NewReader(data)
	}
	request, err := c.newRequest(ctx, method, endpoint, body, contentType)
	if err != nil {
		return ResponseMeta{}, err
	}
	if *version != "" {
		request.Header.Set("If-Match", *version)
	}
	meta, err := c.do(request, nil)
	if err != nil {
		var httpErr *HTTPError
		if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusPreconditionFailed {
			return meta, fmt.Errorf("%w: %w", ErrConfigChanged, err)
		}
		if writeMayHaveMutatedCPA(err) {
			c.invalidateCredentialModelsAfterConfigWrite("")
		}
		return meta, err
	}
	*version = meta.Header.Get("ETag")
	c.invalidateCredentialModelsAfterConfigWrite(*version)
	if observe, ok := ctx.Value(configWriteObserverKey{}).(func(string)); ok {
		observe(*version)
	}
	return meta, nil
}

// ConfigChange is one entry of a sparse configuration write: a value for a v8
// path, or the removal of that path.
type ConfigChange struct {
	Path   []string `json:"path"`
	Value  any      `json:"value,omitempty"`
	Remove bool     `json:"remove,omitempty"`

	// preservedGuard optionally binds a whole-family provider write to the
	// stored-file strong ETag captured when the family was read.
	preservedGuard *preservedWriteGuard
}

// ErrInvalidConfigChange reports a change set that cannot be sent as written.
var ErrInvalidConfigChange = errors.New("invalid configuration change")

// ErrConfigPartiallyApplied reports a change set that CPA stopped partway
// through: at least one request landed before one failed, so the stored file is
// neither the old document nor the requested one. It wraps the failure.
var ErrConfigPartiallyApplied = errors.New("configuration change set partially applied")

// ApplyConfigChanges writes only the settings that changed.
//
// Values are merged in one PATCH, so CPA validates them together and applies
// all or none. PATCH merges objects, so a mapping value would keep keys the
// operator removed; each one is replaced with PUT on its own path instead.
// Removals are DELETEs, because a PATCH with null writes the zero value rather
// than dropping the key (measured on CPA v8.0.2); a path that is already absent
// is not an error. CPA has no transaction across these requests, so a failure
// after the first one landed is returned wrapped in ErrConfigPartiallyApplied.
func (c *Client) ApplyConfigChanges(ctx context.Context, changes []ConfigChange) error {
	if c == nil {
		return errors.New("CPA client is not initialized")
	}
	if err := validateConfigChanges(changes); err != nil {
		return err
	}
	if len(changes) == 0 {
		return nil
	}
	var guards []*preservedWriteGuard
	for _, change := range changes {
		if change.preservedGuard != nil {
			guards = append(guards, change.preservedGuard)
		}
	}
	stored, err := c.keepStoredConfigChecked(
		ctx,
		func(stored string) error {
			if err := ensureChangesManagementSecretKeyUnchanged(stored, changes); err != nil {
				return err
			}
			if err := ensureChangesServerIDProtected(stored, changes); err != nil {
				return err
			}
			return verifyPreservedWriteGuards(storedConfigVersion(stored), guards)
		},
	)
	if err != nil {
		return err
	}
	version := storedConfigVersion(stored)

	merge := map[string]any{}
	var replacements, removals []ConfigChange
	for _, change := range changes {
		switch {
		case change.Remove:
			removals = append(removals, change)
		case isObject(change.Value):
			replacements = append(replacements, change)
		default:
			setAt(merge, change.Path, change.Value)
		}
	}
	hasLanded := false
	activeServerID := ""
	failed := func(err error) error {
		scrubWriteRejection(err, stored, changes)
		if hasLanded {
			return fmt.Errorf("%w: %w", ErrConfigPartiallyApplied, err)
		}
		return err
	}
	writeJSON := func(method, endpoint string, value any) error {
		data, err := json.Marshal(value)
		if err != nil {
			return fmt.Errorf("encode CPA request: %w", err)
		}
		meta, err := c.writeConfigAt(ctx, method, endpoint, data, "application/json", &version)
		if err != nil {
			return err
		}
		if id := SafeServerIDHeader(meta.Header); id != "" {
			activeServerID = id
		}
		return nil
	}
	if len(merge) > 0 {
		if err := writeJSON(http.MethodPatch, "/config", merge); err != nil {
			return failed(err)
		}
		hasLanded = true
	}
	for _, change := range replacements {
		value := change.Value
		// If an earlier write in this non-atomic batch caused CPA to allocate and
		// persist a server-id, carry it forward on a subsequent `server` replacement
		// that omitted it so CPA does not drop and re-allocate a second UUID.
		if activeServerID != "" && len(change.Path) == 1 && change.Path[0] == "server" {
			if serverMap, ok := value.(map[string]any); ok {
				if _, hasID := serverMap["server-id"]; !hasID {
					cloned := make(map[string]any, len(serverMap)+1)
					for k, v := range serverMap {
						cloned[k] = v
					}
					cloned["server-id"] = activeServerID
					value = cloned
				}
			}
		}
		if err := writeJSON(http.MethodPut, configPathEndpoint(change.Path), value); err != nil {
			return failed(err)
		}
		hasLanded = true
	}
	for _, change := range removals {
		if activeServerID != "" && len(change.Path) == 1 && change.Path[0] == "server" {
			return failed(fmt.Errorf("%w: server cannot be removed after server.server-id was allocated", ErrInvalidConfigChange))
		}
		meta, err := c.writeConfigAt(ctx, http.MethodDelete, configPathEndpoint(change.Path), nil, "", &version)
		if err != nil {
			if isConfigPathMissing(err) {
				continue
			}
			return failed(err)
		}
		if id := SafeServerIDHeader(meta.Header); id != "" {
			activeServerID = id
		}
		hasLanded = true
	}
	return nil
}

// scrubWriteRejection removes secrets from CPA's answer to a refused write,
// in place. CPA's reason can quote a value, and a write carries secrets the
// operator was never shown: a family's provider write sends every key of the
// family, including one only this request adds, and CPA validates the whole
// stored document it merges into. The body reaches both the response and the
// audit log, so it is scrubbed once here, before either sees it.
func scrubWriteRejection(err error, storedYAML string, changes []ConfigChange) {
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.Body == "" {
		return
	}
	sent := map[string]any{}
	for _, change := range changes {
		if !change.Remove {
			setAt(sent, change.Path, change.Value)
		}
	}
	body := configyaml.ScrubStoredSecrets(httpErr.Body, storedYAML)
	// JSON is YAML, so the sent values are scrubbed by the same rules.
	if encoded, marshalErr := json.Marshal(sent); marshalErr == nil {
		body = configyaml.ScrubStoredSecrets(body, string(encoded))
	}
	httpErr.Body = body
}

var managementSecretKeyPaths = [][]string{
	{"management", "secret-key"},
	{"remote-management", "secret-key"},
}

func ensureChangesManagementSecretKeyUnchanged(stored string, changes []ConfigChange) error {
	current, currentPresent, err := configyaml.ManagementSecretKey(stored)
	if err != nil {
		return fmt.Errorf("read the stored management key: %w", err)
	}
	for _, change := range changes {
		for _, secretPath := range managementSecretKeyPaths {
			if !isPathPrefix(change.Path, secretPath) && !isPathPrefix(secretPath, change.Path) {
				continue
			}
			if isPathPrefix(secretPath, change.Path) && !isPathPrefix(change.Path, secretPath) {
				// A nested edit below the key is not a valid scalar change, and
				// accepting it could leave CPA and OMC with different values.
				return ErrManagementSecretKeyChange
			}
			desired, desiredPresent, valid := managementSecretValueAfterChange(change, secretPath)
			if !valid || currentPresent != desiredPresent || (currentPresent && current != desired) {
				return ErrManagementSecretKeyChange
			}
		}
	}
	return nil
}

func ensureDocumentManagementSecretKeyUnchanged(stored, candidate string) error {
	current, currentPresent, err := configyaml.ManagementSecretKey(stored)
	if err != nil {
		return fmt.Errorf("read the stored management key: %w", err)
	}
	desired, desiredPresent, err := configyaml.ManagementSecretKey(candidate)
	if err != nil {
		// The submitted document cannot hold a valid management key. It is still a
		// key-rotation refusal rather than a CPA outage, so the console can say why
		// nothing was sent while retaining the parse detail for diagnostics.
		return fmt.Errorf("%w: read the submitted management key: %v", ErrManagementSecretKeyChange, err)
	}
	if currentPresent != desiredPresent || (currentPresent && current != desired) {
		return ErrManagementSecretKeyChange
	}
	return nil
}

// managementSecretValueAfterChange applies one sparse change to the secret
// path. Replacing an ancestor mapping with an object keeps only the keys that
// object names; replacing it with a scalar removes the key. The third result
// reports whether the submitted value could represent a management key at all.
func managementSecretValueAfterChange(change ConfigChange, secretPath []string) (string, bool, bool) {
	if change.Remove {
		return "", false, true
	}
	value := change.Value
	for _, key := range secretPath[len(change.Path):] {
		mapping, ok := value.(map[string]any)
		if !ok {
			return "", false, true
		}
		next, found := mapping[key]
		if !found {
			return "", false, true
		}
		value = next
	}
	if value == nil {
		return "", false, true
	}
	key, ok := value.(string)
	return key, true, ok
}

func validateConfigChanges(changes []ConfigChange) error {
	seen := make([][]string, 0, len(changes))
	for _, change := range changes {
		if len(change.Path) == 0 {
			return fmt.Errorf("%w: empty path", ErrInvalidConfigChange)
		}
		for _, key := range change.Path {
			if strings.TrimSpace(key) == "" || strings.ContainsAny(key, "/\\") {
				return fmt.Errorf("%w: %q is not a configuration key", ErrInvalidConfigChange, key)
			}
		}
		label := strings.Join(change.Path, ".")
		// A change with neither a value nor a removal would be sent as null,
		// which CPA stores as the zero value instead of leaving the key alone.
		if !change.Remove && change.Value == nil {
			return fmt.Errorf("%w: %s has no value", ErrInvalidConfigChange, label)
		}
		if err := validateServerIDChange(change); err != nil {
			return err
		}
		// Two changes on one path, or on a path and a key below it, would depend
		// on the order CPA applies them in. Keys are compared one by one because
		// a mapping key may itself contain a dot.
		for _, other := range seen {
			if isPathPrefix(other, change.Path) || isPathPrefix(change.Path, other) {
				return fmt.Errorf("%w: %s overlaps %s", ErrInvalidConfigChange, label, strings.Join(other, "."))
			}
		}
		seen = append(seen, change.Path)
	}
	return nil
}

var serverIDConfigPath = []string{"server", "server-id"}

// validateServerIDChange enforces CPA's nonzero hyphenated UUID rule before a
// change set is sent. CPA's management write handler silently allocates a new
// UUIDv4 whenever server.server-id is missing, empty, or invalid, so rejecting
// invalid values and removals here prevents accidental identity rotation.
func validateServerIDChange(change ConfigChange) error {
	if isPathPrefix(serverIDConfigPath, change.Path) {
		if len(change.Path) > len(serverIDConfigPath) {
			return fmt.Errorf("%w: server.server-id must be a nonzero hyphenated UUID string", ErrInvalidConfigChange)
		}
		if change.Remove {
			return fmt.Errorf("%w: server.server-id cannot be removed; set a nonzero hyphenated UUID instead", ErrInvalidConfigChange)
		}
		return validateServerIDValue(change.Value)
	}
	if len(change.Path) == 1 && change.Path[0] == "server" && !change.Remove {
		if serverMap, ok := change.Value.(map[string]any); ok {
			if rawID, present := serverMap["server-id"]; present {
				return validateServerIDValue(rawID)
			}
		}
	}
	return nil
}

// ensureChangesServerIDProtected prevents an ancestor write on `server` (which
// replaces or deletes the whole mapping) from dropping a stored server.server-id
// and triggering silent UUID rotation on CPA.
func ensureChangesServerIDProtected(stored string, changes []ConfigChange) error {
	touchesServerAncestor := false
	for _, change := range changes {
		if len(change.Path) == 1 && change.Path[0] == "server" {
			touchesServerAncestor = true
			break
		}
	}
	if !touchesServerAncestor {
		return nil
	}
	_, present, err := configyaml.ServerID(stored)
	if err != nil {
		return fmt.Errorf("%w: read the stored server.server-id: %v", ErrInvalidConfigChange, err)
	}
	if !present {
		return nil
	}
	for _, change := range changes {
		if len(change.Path) != 1 || change.Path[0] != "server" {
			continue
		}
		if change.Remove {
			return fmt.Errorf("%w: server cannot be removed while server.server-id is set", ErrInvalidConfigChange)
		}
		serverMap, ok := change.Value.(map[string]any)
		if !ok {
			return fmt.Errorf("%w: server replacement must preserve server.server-id", ErrInvalidConfigChange)
		}
		rawID, hasID := serverMap["server-id"]
		if !hasID {
			return fmt.Errorf("%w: server replacement must include a nonzero hyphenated server-id", ErrInvalidConfigChange)
		}
		if err := validateServerIDValue(rawID); err != nil {
			return err
		}
	}
	return nil
}

func validateServerIDValue(value any) error {
	raw, ok := value.(string)
	if !ok {
		return fmt.Errorf("%w: server.server-id must be a nonzero hyphenated UUID string", ErrInvalidConfigChange)
	}
	if _, valid := NormalizeServerID(raw); !valid {
		return fmt.Errorf("%w: server.server-id must be a nonzero hyphenated UUID", ErrInvalidConfigChange)
	}
	return nil
}

func isPathPrefix(prefix, path []string) bool {
	if len(prefix) > len(path) {
		return false
	}
	for i, key := range prefix {
		if path[i] != key {
			return false
		}
	}
	return true
}

func configPathEndpoint(path []string) string {
	escaped := make([]string, len(path))
	for i, key := range path {
		escaped[i] = url.PathEscape(key)
	}
	return "/config/" + strings.Join(escaped, "/")
}

func isObject(value any) bool {
	_, ok := value.(map[string]any)
	return ok
}

func setAt(target map[string]any, path []string, value any) {
	for _, key := range path[:len(path)-1] {
		next, ok := target[key].(map[string]any)
		if !ok {
			next = map[string]any{}
			target[key] = next
		}
		target = next
	}
	target[path[len(path)-1]] = value
}

// IsConfigRejected reports CPA refusing a configuration write as invalid, and
// returns CPA's own explanation (a legacy field name, a wrong type, an unknown
// section). It can quote the offending value, which is the value the operator
// just submitted.
func IsConfigRejected(err error) (string, bool) {
	// Part of a partially applied change set landed, so it is not the refusal
	// that leaves the file unchanged, whatever CPA said about the failing part.
	if errors.Is(err, ErrConfigPartiallyApplied) {
		return "", false
	}
	var httpErr *HTTPError
	// CPA answers 400 for a name it does not accept and 422 for a value of the
	// wrong type; both carry the same body.
	if !errors.As(err, &httpErr) || (httpErr.StatusCode != http.StatusBadRequest && httpErr.StatusCode != http.StatusUnprocessableEntity) {
		return "", false
	}
	var body struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if json.NewDecoder(bytes.NewReader([]byte(httpErr.Body))).Decode(&body) != nil || body.Error != "invalid_config" {
		return "", false
	}
	return body.Message, true
}
