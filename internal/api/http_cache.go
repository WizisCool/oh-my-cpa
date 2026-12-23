package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
)

// writePrivateCachedJSON writes a strictly secret-free, allowlisted JSON response
// with principal-bound strong ETag revalidation (`Cache-Control: private, no-cache`,
// `Vary: Cookie`, and HTTP 304 Not Modified on matching If-None-Match).
//
// Security guards (fail closed to Cache-Control: no-store):
//   - Any response emitting Set-Cookie (such as demo auto-login) stays no-store.
//   - Unauthenticated requests (empty principal scope) stay no-store.
//   - Callers with degraded/partial error payloads or secret-bearing projections
//     (such as include_keys=true, config source, credential downloads, auth routes,
//     or plugin-host proxies) must never use this helper and remain no-store.
func (h *Handler) writePrivateCachedJSON(
	writer http.ResponseWriter,
	request *http.Request,
	endpoint string,
	value any,
) bool {
	if h == nil || h.analyticsCache == nil || request == nil || len(writer.Header().Values("Set-Cookie")) > 0 {
		writer.Header().Set("Cache-Control", "no-store")
		writeJSON(writer, http.StatusOK, value)
		return false
	}
	scope := h.analyticsPrincipalScope(request)
	if scope == "" {
		writer.Header().Set("Cache-Control", "no-store")
		writeJSON(writer, http.StatusOK, value)
		return false
	}
	payload, err := json.Marshal(value)
	if err != nil {
		writeInternalError(writer, fmt.Errorf("encode %s response: %w", endpoint, err))
		return false
	}
	// Match writeJSON (json.Encoder.Encode) byte-for-byte with a trailing newline.
	payload = append(payload, '\n')
	etag := h.computePrivateJSONETag(scope, endpoint, request, writer.Header(), payload)
	writer.Header().Set("Cache-Control", "private, no-cache")
	ensureVaryCookie(writer.Header())
	// Preserve the corresponding 200 JSON response's Accept-Encoding variation on
	// 304 Not Modified responses (RFC 9110 §15.4.5), because compressAPIResponses
	// skips 304 status codes.
	if allowsTransformation(writer.Header()) {
		varyAcceptEncoding(writer.Header())
	}
	writer.Header().Set("ETag", etag)
	if ifNoneMatchMatches(request.Header, etag) {
		writer.WriteHeader(http.StatusNotModified)
		return true
	}
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.WriteHeader(http.StatusOK)
	if request.Method != http.MethodHead {
		_, _ = writer.Write(payload)
	}
	return false
}

func (h *Handler) computePrivateJSONETag(
	scope, endpoint string,
	request *http.Request,
	responseHeader http.Header,
	payload []byte,
) string {
	mac := hmac.New(sha256.New, h.analyticsCache.secret[:])
	_, _ = mac.Write([]byte("private-http-etag-v1"))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(scope))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(endpoint))
	_, _ = mac.Write([]byte{0})
	if request != nil && request.URL != nil {
		_, _ = mac.Write([]byte(request.URL.RawQuery))
	}
	_, _ = mac.Write([]byte{0})
	// Bind version/revision metadata headers into the ETag so a 304 response never
	// pairs an unchanged JSON body with stale revision headers.
	_, _ = mac.Write([]byte(responseHeader.Get(providerLayoutRevisionHeader)))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(responseHeader.Get("X-OMC-State-Version")))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write(payload)
	return `"` + hex.EncodeToString(mac.Sum(nil))[:32] + `"`
}
