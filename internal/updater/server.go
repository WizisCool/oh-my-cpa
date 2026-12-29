package updater

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// DEFAULT_LISTEN_ADDR is where the control interface listens inside the sidecar.
const DEFAULT_LISTEN_ADDR = ":8090"

// MAX_REQUEST_BYTES bounds an update request; a manifest and its signature are a few
// hundred bytes.
const MAX_REQUEST_BYTES = 64 << 10

// StatusResponse is the control interface's view of the deployment.
type StatusResponse struct {
	UpdaterVersion string `json:"updater_version"`

	// ProxyPullSupported lets the console refuse proxy downloads on older sidecars.
	ProxyPullSupported bool `json:"proxy_pull_supported,omitempty"`
	// DirectPullSupported lets the console avoid a daemon-configured proxy.
	DirectPullSupported bool `json:"direct_pull_supported,omitempty"`

	Products []Target `json:"products"`
	Job      *Job     `json:"job"`
}

// UpdateRequest asks for one product to be replaced. It deliberately has no field for
// a container or an image: the updater decides both, so a caller holding the token can
// only ever move this deployment's own containers to images their publisher released.
type UpdateRequest struct {
	Product   string `json:"product"`
	Manifest  string `json:"manifest"`
	Signature string `json:"signature"`

	// TargetVersion names the validated semver release tag (e.g. "v8.1.40") when
	// applying a native CPA update. Native updaters never accept arbitrary URLs or repos.
	TargetVersion string `json:"target_version,omitempty"`

	// ProxyURL carries the selected route only within the authenticated control request:
	// a proxy URL, DirectImageRoute, or empty for the daemon's own configuration.
	ProxyURL string `json:"proxy_url,omitempty"`
}

// Handler serves the control interface.
func (s *Service) Handler(version string) http.Handler {
	mux := http.NewServeMux()
	// Unauthenticated on purpose: the container health check has no token, and the
	// answer says nothing about the deployment.
	mux.HandleFunc("GET /v1/healthz", func(writer http.ResponseWriter, _ *http.Request) {
		writeJSON(writer, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.Handle("GET /v1/status", s.authenticated(func(writer http.ResponseWriter, request *http.Request) {
		writeJSON(writer, http.StatusOK, StatusResponse{
			UpdaterVersion:      version,
			ProxyPullSupported:  true,
			DirectPullSupported: true,
			Products:            s.Targets(request.Context()),
			Job:                 s.LastJob(),
		})
	}))
	mux.Handle("POST /v1/update", s.authenticated(func(writer http.ResponseWriter, request *http.Request) {
		var body UpdateRequest
		decoder := json.NewDecoder(http.MaxBytesReader(writer, request.Body, MAX_REQUEST_BYTES))
		if err := decoder.Decode(&body); err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeError(writer, http.StatusRequestEntityTooLarge, "request_too_large", "the request body exceeds the maximum allowed size")
				return
			}
			writeError(writer, http.StatusBadRequest, "invalid_request", "the request body is not valid JSON")
			return
		}
		if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeError(writer, http.StatusRequestEntityTooLarge, "request_too_large", "the request body exceeds the maximum allowed size")
				return
			}
			writeError(writer, http.StatusBadRequest, "invalid_request", "the request body is not valid JSON")
			return
		}
		job, err := s.Start(
			request.Context(), body.Product, []byte(body.Manifest), body.Signature, body.ProxyURL,
		)
		var unavailable *UnavailableError
		switch {
		case err == nil:
			writeJSON(writer, http.StatusAccepted, job)
		case errors.Is(err, ErrBusy):
			writeError(writer, http.StatusConflict, "busy", err.Error())
		case errors.As(err, &unavailable):
			writeError(writer, http.StatusConflict, unavailable.Reason, err.Error())
		case errors.Is(err, ErrSignature):
			writeError(writer, http.StatusForbidden, "invalid_signature", err.Error())
		default:
			writeError(writer, http.StatusUnprocessableEntity, "refused", err.Error())
		}
	}))
	return mux
}

// authenticated admits a request carrying the token derived from the console's master
// key (or an explicit OMCPA_UPDATER_TOKEN when running as a CPA-only remote Docker updater).
// The key is read from the console container on each request when present, so recreating
// the console with a new key takes effect without restarting the updater.
func (s *Service) authenticated(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		expected := strings.TrimSpace(s.options.ControlToken)
		if expected == "" {
			masterKey, err := s.MasterKey(request.Context())
			expected = ControlToken(masterKey)
			if err != nil || expected == "" {
				writeError(writer, http.StatusServiceUnavailable, "console_not_found", "the console container could not be identified")
				return
			}
		}
		provided := strings.TrimPrefix(request.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) != 1 {
			writeError(writer, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
			return
		}
		next(writer, request)
	})
}

// Handler serves the authenticated HTTP control interface for standalone
// `oh-my-cpa updater serve --mode native`.
func (s *NativeService) Handler(version string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/healthz", func(writer http.ResponseWriter, _ *http.Request) {
		writeJSON(writer, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.Handle("GET /v1/status", s.authenticated(func(writer http.ResponseWriter, request *http.Request) {
		status, err := s.Status(request.Context())
		if err != nil {
			writeError(writer, http.StatusInternalServerError, "status_failed", err.Error())
			return
		}
		if status.UpdaterVersion == "" {
			status.UpdaterVersion = version
		}
		writeJSON(writer, http.StatusOK, status)
	}))
	mux.Handle("POST /v1/update", s.authenticated(func(writer http.ResponseWriter, request *http.Request) {
		var body UpdateRequest
		decoder := json.NewDecoder(http.MaxBytesReader(writer, request.Body, MAX_REQUEST_BYTES))
		if err := decoder.Decode(&body); err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeError(writer, http.StatusRequestEntityTooLarge, "request_too_large", "the request body exceeds the maximum allowed size")
				return
			}
			writeError(writer, http.StatusBadRequest, "invalid_request", "the request body is not valid JSON")
			return
		}
		if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeError(writer, http.StatusRequestEntityTooLarge, "request_too_large", "the request body exceeds the maximum allowed size")
				return
			}
			writeError(writer, http.StatusBadRequest, "invalid_request", "the request body is not valid JSON")
			return
		}
		job, err := s.Update(request.Context(), body)
		var unavailable *UnavailableError
		var refused *RefusedError
		switch {
		case err == nil:
			writeJSON(writer, http.StatusAccepted, job)
		case errors.Is(err, ErrBusy):
			writeError(writer, http.StatusConflict, "busy", err.Error())
		case errors.As(err, &unavailable):
			writeError(writer, http.StatusConflict, unavailable.Reason, err.Error())
		case errors.As(err, &refused):
			writeError(writer, refused.Status, refused.Code, refused.Message)
		case errors.Is(err, ErrSignature):
			writeError(writer, http.StatusForbidden, "invalid_signature", err.Error())
		default:
			writeError(writer, http.StatusUnprocessableEntity, "refused", err.Error())
		}
	}))
	return mux
}

func (s *NativeService) authenticated(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		expected := strings.TrimSpace(s.options.ControlToken)
		if expected == "" {
			writeError(writer, http.StatusServiceUnavailable, "token_unconfigured", "native updater control token is not configured")
			return
		}
		provided := strings.TrimPrefix(request.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) != 1 {
			writeError(writer, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
			return
		}
		next(writer, request)
	})
}

func writeJSON(writer http.ResponseWriter, status int, payload any) {
	writer.Header().Set("Content-Type", "application/json")
	writer.Header().Set("Cache-Control", "no-store")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(payload)
}

func writeError(writer http.ResponseWriter, status int, code, message string) {
	writeJSON(writer, status, map[string]string{"code": code, "message": message})
}
