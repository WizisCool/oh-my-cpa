package management

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrManagementV8Required is returned, before any request is sent, by every
// operation against a gateway whose v8 probe returned an unexpected or non-v8
// response.
var ErrManagementV8Required = errors.New("CPA does not serve the v8 Management API; Oh My CPA requires CPA v8.1.29 or later")

// ErrManagementDisabled is returned, before any request is sent, while the
// gateway does not serve /v8/management (HTTP 404/405/501 on the v8 probe):
// management.secret-key (or MANAGEMENT_PASSWORD) is unset, Home mode disabled
// local management routes, or the gateway predates CPA v8.1.29.
var ErrManagementDisabled = errors.New("CPA v8 Management API is not enabled; set management.secret-key in CPA and verify CPA is v8.1.29 or later")

// ManagementAPIStatus is the gate's answer as the console shows it.
type ManagementAPIStatus string

const (
	ManagementAPIV8          ManagementAPIStatus = "v8"
	ManagementAPIUnsupported ManagementAPIStatus = "unsupported"
	// ManagementAPIDisabled means /v8/management is not enabled or available
	// (404/405/501 on the v8 probe).
	ManagementAPIDisabled ManagementAPIStatus = "disabled"
	// ManagementAPIUnknown means the probe got no answer (unreachable, 401, 5xx).
	ManagementAPIUnknown ManagementAPIStatus = "unknown"
)

// MANAGEMENT_V8_PROBE_ENDPOINT is the read the gate is decided by.
//
// Support is observed directly on /v8/management, never inferred from a version
// string or a retired legacy probe: builds, forks and release tags do
// not map reliably onto routes, while a route either answers or it does not.
// This field is always present in a v8 view of the configuration (GET never
// migrates the file, it renders it), it is a single small integer, and CPA
// answers 404 whenever v8 management routes are disabled or unavailable.
const MANAGEMENT_V8_PROBE_ENDPOINT = "/config/config-version"

// API_SUPPORT_TTL bounds how long a v8 answer is trusted. Gateways are replaced
// in place behind the same base URL, and a v8 route that answers "missing"
// invalidates the answer immediately, so the TTL only has to bound how late a
// rollback is noticed.
const API_SUPPORT_TTL = 5 * time.Minute

// API_UNSUPPORTED_TTL is shorter: a "not v8" answer blocks the whole console, and
// an operator who has just upgraded CPA should not wait minutes to see it lift.
// The console's health poll re-asks on this cadence.
const API_UNSUPPORTED_TTL = 15 * time.Second

// API_UNDECIDED_TTL is how long the gate stops re-probing after a probe got no
// answer. Requests are let through while undecided anyway, so probing each one
// would only double its latency against an unreachable gateway; the health
// poll, which does not consult this window, keeps re-asking on its own cadence.
const API_UNDECIDED_TTL = 15 * time.Second

type apiSupportEntry struct {
	status    ManagementAPIStatus
	expiresAt time.Time
}

// Clients are built per request, so the answer is kept per gateway: without it
// every usage-queue poll would pay a probe round trip. Concurrent cold or
// post-eviction probes for the same gateway and management key coalesce onto
// one in-flight probe so bursts never amplify into N config-version reads.
var apiSupportCache = struct {
	sync.Mutex
	entries        map[string]apiSupportEntry
	undecidedUntil map[string]time.Time
	gen            map[string]uint64
	flights        inflightGroup[ManagementAPIStatus]
}{
	entries:        map[string]apiSupportEntry{},
	undecidedUntil: map[string]time.Time{},
	gen:            map[string]uint64{},
}

// SupportsManagementV8 reports whether the gateway serves /v8/management.
func (c *Client) SupportsManagementV8(ctx context.Context) (bool, error) {
	status, err := c.managementStatus(ctx)
	return status == ManagementAPIV8, err
}

// managementStatus probes the gateway, or returns the cached answer.
//
// Only a definite answer is cached: the value 8 means v8, another 2xx payload
// means an unsupported or non-v8 response, and 404/405/501 means /v8/management
// is not enabled or available. Anything else (unreachable, 401, 5xx) is returned
// as an error and not remembered as an answer, so one bad moment cannot block
// the console.
func (c *Client) managementStatus(ctx context.Context) (ManagementAPIStatus, error) {
	if c == nil {
		return ManagementAPIUnknown, errors.New("CPA client is not initialized")
	}
	if err := ctx.Err(); err != nil {
		return ManagementAPIUnknown, err
	}
	apiSupportCache.Lock()
	if entry, found := apiSupportCache.entries[c.baseURL]; found && time.Now().Before(entry.expiresAt) {
		apiSupportCache.Unlock()
		return entry.status, nil
	}
	gen := apiSupportCache.gen[c.baseURL]
	apiSupportCache.Unlock()

	// Key concurrent probe flights by (gateway URL + management key scope, gen)
	// so callers sharing credentials coalesce onto one probe while distinct keys
	// stay isolated and post-eviction callers never join a stale pre-eviction flight.
	flightKey := c.cacheScope() + "\x00" + strconv.FormatUint(gen, 10)
	return apiSupportCache.flights.Do(ctx, flightKey, func(callCtx context.Context) (ManagementAPIStatus, error) {
		if status, found := c.cachedManagementStatus(); found {
			return status, nil
		}
		status, err := c.probeManagementStatus(callCtx)
		apiSupportCache.Lock()
		defer apiSupportCache.Unlock()
		if apiSupportCache.gen[c.baseURL] != gen {
			// An invalidation landed while this probe was in flight; return the
			// observed answer to existing waiters without committing stale state.
			return status, err
		}
		if err != nil {
			apiSupportCache.undecidedUntil[c.baseURL] = time.Now().Add(API_UNDECIDED_TTL)
			return ManagementAPIUnknown, err
		}
		delete(apiSupportCache.undecidedUntil, c.baseURL)
		ttl := API_SUPPORT_TTL
		if status != ManagementAPIV8 {
			ttl = API_UNSUPPORTED_TTL
		}
		apiSupportCache.entries[c.baseURL] = apiSupportEntry{status: status, expiresAt: time.Now().Add(ttl)}
		return status, nil
	})
}

func (c *Client) cachedManagementStatus() (ManagementAPIStatus, bool) {
	apiSupportCache.Lock()
	defer apiSupportCache.Unlock()
	entry, found := apiSupportCache.entries[c.baseURL]
	if !found || !time.Now().Before(entry.expiresAt) {
		return ManagementAPIUnknown, false
	}
	return entry.status, true
}

type v8ProbeRequestKey struct{}

func withV8ProbeRequest(ctx context.Context) context.Context {
	return context.WithValue(ctx, v8ProbeRequestKey{}, true)
}

func isV8ProbeRequest(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(v8ProbeRequestKey{}).(bool)
	return v
}

// probeManagementStatus sends the /v8/management probe, which is the only
// request that bypasses the gate it decides.
func (c *Client) probeManagementStatus(ctx context.Context) (ManagementAPIStatus, error) {
	readSeq := c.configReadSeq()
	request, err := c.newRequest(withV8ProbeRequest(ctx), http.MethodGet, MANAGEMENT_V8_PROBE_ENDPOINT, nil, "")
	if err != nil {
		return ManagementAPIUnknown, err
	}
	data, meta, err := c.sendBytes(request, 4*1024)
	if err == nil {
		// The value is checked, not just the status: a proxy or catch-all route that
		// answers 2xx to any path must not be mistaken for the v8 tree.
		var version int
		if json.Unmarshal(bytes.TrimSpace(data), &version) == nil && version == 8 {
			c.observeConfigETagIfSeq(meta.Header.Get("ETag"), readSeq)
			c.markStrongConfigViewETag(meta.Header.Get("ETag"))
			return ManagementAPIV8, nil
		}
		return ManagementAPIUnsupported, nil
	}
	if IsMissingCapability(err) {
		return ManagementAPIDisabled, nil
	}
	return ManagementAPIUnknown, err
}

// ManagementAPI folds the gate's answer into the status the console renders.
func (c *Client) ManagementAPI(ctx context.Context) ManagementAPIStatus {
	status, err := c.managementStatus(ctx)
	if err != nil {
		return ManagementAPIUnknown
	}
	return status
}

// requireManagementV8 is the gate every management request passes. An undecided
// probe lets the request through: it will fail on its own with the error that
// actually describes the problem (unreachable, wrong key), which is more useful
// than a guess about the version. Within API_UNDECIDED_TTL of such a probe the
// gate does not probe again.
func (c *Client) requireManagementV8(ctx context.Context) error {
	if c.isManagementUndecided() {
		return nil
	}
	status, err := c.managementStatus(ctx)
	if err != nil {
		return nil
	}
	switch status {
	case ManagementAPIUnsupported:
		return ErrManagementV8Required
	case ManagementAPIDisabled:
		return ErrManagementDisabled
	default:
		return nil
	}
}

func (c *Client) isManagementUndecided() bool {
	apiSupportCache.Lock()
	defer apiSupportCache.Unlock()
	if entry, found := apiSupportCache.entries[c.baseURL]; found && time.Now().Before(entry.expiresAt) {
		return false
	}
	until, found := apiSupportCache.undecidedUntil[c.baseURL]
	return found && time.Now().Before(until)
}

func (c *Client) managementV8Gen() uint64 {
	apiSupportCache.Lock()
	defer apiSupportCache.Unlock()
	return apiSupportCache.gen[c.baseURL]
}

// recordManagementV8IfGen records (or extends) ManagementAPIV8 support after a
// verified HTTP 200 body `8` response from /v8/management/config/config-version,
// provided no invalidation occurred in between.
func (c *Client) recordManagementV8IfGen(expectedGen uint64) {
	c.updateManagementV8IfGen(expectedGen, false)
}

// extendManagementV8TTLIfGen extends an already-verified ManagementAPIV8 cache
// entry after a reliable bodyless HTTP 304 Not Modified response from
// /v8/management/config/config-version, provided no invalidation occurred.
func (c *Client) extendManagementV8TTLIfGen(expectedGen uint64) {
	c.updateManagementV8IfGen(expectedGen, true)
}

func (c *Client) updateManagementV8IfGen(expectedGen uint64, requireExistingV8 bool) {
	apiSupportCache.Lock()
	defer apiSupportCache.Unlock()
	if apiSupportCache.gen[c.baseURL] != expectedGen {
		return
	}
	if requireExistingV8 {
		entry, found := apiSupportCache.entries[c.baseURL]
		if !found || entry.status != ManagementAPIV8 {
			return
		}
	}
	delete(apiSupportCache.undecidedUntil, c.baseURL)
	apiSupportCache.entries[c.baseURL] = apiSupportEntry{
		status:    ManagementAPIV8,
		expiresAt: time.Now().Add(API_SUPPORT_TTL),
	}
}

// forgetManagementV8 drops the cached answer after a v8 route answered
// "missing", so a gateway rolled back behind the same URL is re-probed on the
// next call instead of producing unsupported-operation errors until the TTL.
func (c *Client) forgetManagementV8() {
	apiSupportCache.Lock()
	defer apiSupportCache.Unlock()
	apiSupportCache.gen[c.baseURL]++
	delete(apiSupportCache.entries, c.baseURL)
	delete(apiSupportCache.undecidedUntil, c.baseURL)
}

// shouldForgetManagementV8 reports whether a missing-capability response on a
// /v8/management route indicates the gateway may have lost the v8 management
// tree rather than a normal v8 handler reply for an unset optional config path
// or absent resource.
func shouldForgetManagementV8(request *http.Request, httpErr *HTTPError) bool {
	if request == nil || request.URL == nil || isV8ProbeRequest(request.Context()) || !IsMissingCapability(httpErr) {
		return false
	}
	_, subpath, hasV8Prefix := strings.Cut(request.URL.Path, managementV8Prefix)
	if !hasV8Prefix || !strings.HasPrefix(subpath, "/") {
		return false
	}
	// Refusal of a conditional If-None-Match probe (405/501) does not indicate
	// that the v8 management tree disappeared; keep 404 eviction intact for rollback detection.
	if request.Header.Get("If-None-Match") != "" && httpErr.StatusCode != http.StatusNotFound {
		return false
	}
	// CPA v8's ConfigV8 handler answers 404 {"error":"not_found"} whenever an
	// optional configuration path (such as an unconfigured provider family or
	// OAuth alias map) is unset. That structured reply proves the v8 tree is
	// active; only the required probe endpoint or an unstructured/route-missing
	// 404 should drop the cached v8 answer.
	if strings.HasPrefix(subpath, "/config/") && subpath != MANAGEMENT_V8_PROBE_ENDPOINT && isStructuredV8NotFound(httpErr, "not_found") {
		return false
	}
	if subpath == "/routing/session-affinity" && isSessionAffinityCredentialNotFoundError(httpErr) {
		return false
	}
	if (strings.HasPrefix(subpath, "/plugins/") || subpath == "/routing/model-definitions/refresh") && isStructuredV8NotFound(httpErr, "plugin_not_found") {
		return false
	}
	return true
}

func isStructuredV8NotFound(httpErr *HTTPError, code string) bool {
	if httpErr == nil || httpErr.StatusCode != http.StatusNotFound {
		return false
	}
	var payload struct {
		Error string `json:"error"`
	}
	if json.Unmarshal([]byte(httpErr.Body), &payload) != nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(payload.Error), code)
}
