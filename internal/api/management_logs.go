package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/statecoord"
)

// management_logs.go is the session-protected facade over CPA's log endpoints.
//
// These routes are the whole surface: there is no general "call any management
// URL" proxy behind them. Every response is no-store — a cached log tail is a
// lie about what just happened.

// logsFacadeResponse is the browser shape of one incremental log read.
type logsFacadeResponse struct {
	Lines       []string `json:"lines"`
	LatestAfter int64    `json:"latest_after"`
	NextCursor  string   `json:"next_cursor"`
	CursorReset bool     `json:"cursor_reset"`
	Limit       int      `json:"limit"`
}

// ClearLogsResponseDTO reports whether CPA log truncation succeeded.
type ClearLogsResponseDTO struct {
	Cleared bool `json:"cleared"`
}

// ManagementLogsStatusDTO reports CPA's file-logging and request-logging switches.
type ManagementLogsStatusDTO struct {
	LoggingToFile bool `json:"logging_to_file"`
	RequestLog    bool `json:"request_log"`
}

// RequestErrorLogsResponseDTO lists downloadable request-error log filenames.
type RequestErrorLogsResponseDTO struct {
	Files []management.ErrorLogFile `json:"files"`
}

// managementLogs tails CPA's log file.
//
// `cursor` is preferred and `after` is the fallback for builds that predate it;
// the client shifts the `after` boundary back one second so lines sharing a
// timestamp with the last one read are not silently lost.
//
// @Summary Tail CPA gateway logs
// @Description Read incremental lines from CPA's log file using cursor or unix timestamp fallback.
// @Tags Logs
// @Produce json
// @Security CookieAuth
// @Param cursor query string false "Opaque pagination cursor returned by previous read"
// @Param after query integer false "Fallback unix timestamp in seconds"
// @Param limit query integer false "Maximum lines to return"
// @Success 200 {object} logsFacadeResponse
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/logs [get]
func (h *Handler) managementLogs(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	query := request.URL.Query()
	after := int64(0)
	if raw := strings.TrimSpace(query.Get("after")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed < 0 {
			writeError(writer, http.StatusBadRequest, "after must be a unix timestamp in seconds")
			return
		}
		after = parsed
	}
	page, _, err := client.Logs(request.Context(), management.LogsQuery{
		Cursor: strings.TrimSpace(query.Get("cursor")),
		After:  after,
		Limit:  parseLogsLimit(query.Get("limit")),
	})
	if err != nil {
		if fileLoggingDisabled(err) {
			writeJSON(writer, http.StatusConflict, map[string]string{
				"error": "CPA is not writing a log file",
				"code":  "file_logging_disabled",
			})
			return
		}
		writeCPAFacadeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, logsFacadeResponse{
		Lines:       page.Lines,
		LatestAfter: page.LatestAfter,
		NextCursor:  page.NextCursor,
		CursorReset: page.CursorReset,
		Limit:       len(page.Lines),
	})
}

// clearManagementLogs truncates CPA's log file. Destructive, so it is a POST-ish
// DELETE the operator triggers deliberately; nothing here runs on a timer.
//
// @Summary Clear CPA gateway logs
// @Description Truncate CPA's log file and record an audit event.
// @Tags Logs
// @Produce json
// @Security CookieAuth
// @Success 200 {object} ClearLogsResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/logs [delete]
func (h *Handler) clearManagementLogs(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	if auditErr := h.recordAudit(request, "logs.clear", "logs", "management_logs", "attempt", nil); auditErr != nil {
		writeError(writer, http.StatusInternalServerError, "audit log failure; clear aborted")
		return
	}
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	if _, err := client.ClearLogs(request.Context()); err != nil {
		_ = h.recordAudit(request, "logs.clear", "logs", "management_logs", "failure", map[string]any{"error": err.Error()})
		writeCPAFacadeError(writer, err)
		return
	}
	if auditErr := h.recordAudit(request, "logs.clear", "logs", "management_logs", "success", nil); auditErr != nil {
		writeError(writer, http.StatusInternalServerError, "audit log failure; operation aborted")
		return
	}
	writeJSON(writer, http.StatusOK, ClearLogsResponseDTO{Cleared: true})
}

// managementLogsStatus reports the two CPA switches the log page depends on.
//
// CPAMC hides its log navigation entry when file logging is off, which reads to
// an operator as "the feature is broken" rather than "the switch is off". Oh My
// CPA keeps the entry and answers the question directly instead.
//
// @Summary Get CPA logging switches
// @Description Report whether CPA has file logging and per-request logging enabled.
// @Tags Logs
// @Produce json
// @Security CookieAuth
// @Success 200 {object} ManagementLogsStatusDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/logs/status [get]
func (h *Handler) managementLogsStatus(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	if h.stateCoord != nil {
		if env, coordErr := statecoord.ProjectTyped(request.Context(), h.stateCoord, func(state projectedConfigState, _ uint64) (ManagementLogsStatusDTO, error) {
			if state.IsBaselineUnknown {
				return ManagementLogsStatusDTO{}, errStateSliceUnavailable
			}
			return ManagementLogsStatusDTO{
				LoggingToFile: state.Scalars.LoggingToFile,
				RequestLog:    state.Scalars.RequestLog,
			}, nil
		}); coordErr == nil {
			setStateVersionHeader(writer, env.Version)
			writeJSON(writer, http.StatusOK, env.Data)
			return
		}
	}
	scalars, err := client.ConfigScalars(request.Context())
	if err != nil {
		writeCPAFacadeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, ManagementLogsStatusDTO{
		LoggingToFile: scalars.LoggingToFile,
		RequestLog:    scalars.RequestLog,
	})
}

// requestErrorLogs lists the downloadable request-error log files.
//
// @Summary List request-error log files
// @Description Return the filenames of CPA request-error logs available for download.
// @Tags Logs
// @Produce json
// @Security CookieAuth
// @Success 200 {object} RequestErrorLogsResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/request-error-logs [get]
func (h *Handler) requestErrorLogs(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	files, err := client.RequestErrorLogs(request.Context())
	if err != nil {
		writeCPAFacadeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, RequestErrorLogsResponseDTO{Files: files})
}

// downloadRequestErrorLog streams one error log file back to the browser.
//
// @Summary Download a request-error log file
// @Description Download one CPA request-error log file as plain text and record an audit entry.
// @Tags Logs
// @Produce text/plain
// @Security CookieAuth
// @Param name path string true "Error log filename"
// @Success 200 {string} string "Plain-text error log"
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/request-error-logs/{name} [get]
func (h *Handler) downloadRequestErrorLog(writer http.ResponseWriter, request *http.Request) {
	name := chi.URLParam(request, "name")
	if !management.ValidLogFileName(name) {
		writeError(writer, http.StatusBadRequest, "invalid log file name")
		return
	}
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	data, _, err := client.DownloadRequestErrorLog(request.Context(), name)
	if err != nil {
		_ = h.recordAudit(request, "request_log.download", "request_error_log", name, "failure", map[string]any{"error": err.Error()})
		writeCPAFacadeError(writer, err)
		return
	}
	if auditErr := h.recordAudit(request, "request_log.download", "request_error_log", name, "success", map[string]any{"size_bytes": len(data)}); auditErr != nil {
		writeError(writer, http.StatusInternalServerError, "audit log failure; log download aborted")
		return
	}
	writer.Header().Set("Cache-Control", "no-store")
	writer.Header().Set("X-Content-Type-Options", "nosniff")
	writer.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	writer.Header().Set("Content-Type", "text/plain; charset=utf-8")
	writer.WriteHeader(http.StatusOK)
	_, _ = writer.Write(data)
}

// requestLogIDPattern is the shape of a request id as CPA prints it: the short
// id on a gateway log line or the full id on a usage record.
//
// CPA resolves the id as a filename suffix inside its log directory, so anything
// that is not a plain token is refused here rather than escaped and forwarded.
var requestLogIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// downloadRequestLogByID returns CPA's log file for one request id.
//
// The gateway log names requests the request list never holds: one refused
// before a credential was chosen publishes no usage record, so its log cannot be
// reached through a record and is asked for by the id on its log line instead.
//
// @Summary Download request log by request ID
// @Description Download CPA's per-request log file for a gateway request ID.
// @Tags Logs
// @Produce text/plain
// @Security CookieAuth
// @Param id path string true "CPA request ID"
// @Success 200 {string} string "Plain-text request log"
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/request-logs/{id} [get]
func (h *Handler) downloadRequestLogByID(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	requestID := chi.URLParam(request, "id")
	if !requestLogIDPattern.MatchString(requestID) {
		writeError(writer, http.StatusBadRequest, "invalid request id")
		return
	}
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), h.queryTimeout())
	defer cancel()
	data, _, err := client.DownloadRequestLog(ctx, requestID)
	if err != nil {
		_ = h.recordAudit(request, "request_log.download", "request_log", requestID, "failure", map[string]any{"error": err.Error()})
		// CPA keeps a per-request file only while request logging is on, and
		// otherwise just its newest few error logs: a 404 is an answer about
		// retention, which the console words differently from an outage.
		var httpErr *management.HTTPError
		if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusNotFound {
			writeJSON(writer, http.StatusNotFound, map[string]string{
				"error": "CPA holds no log file for this request",
				"code":  requestLogNotFoundCode,
			})
			return
		}
		writeCPAFacadeError(writer, err)
		return
	}
	if auditErr := h.recordAudit(request, "request_log.download", "request_log", requestID, "success", map[string]any{"size_bytes": len(data)}); auditErr != nil {
		writeError(writer, http.StatusInternalServerError, "audit log failure; request log download aborted")
		return
	}
	writer.Header().Set("X-Content-Type-Options", "nosniff")
	writer.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", "request-"+requestID+".log"))
	writer.Header().Set("Content-Type", "text/plain; charset=utf-8")
	writer.WriteHeader(http.StatusOK)
	_, _ = writer.Write(data)
}

// fileLoggingDisabled recognises CPA's "logging to file disabled" answer.
//
// CPA replies 400, which is technically true and operationally useless: nobody
// sent a malformed request, the proxy is simply not writing a log file. That is
// a state the page can explain and offer a fix for, so it leaves here under its
// own code instead of as a generic upstream rejection.
func fileLoggingDisabled(err error) bool {
	var httpErr *management.HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusBadRequest {
		return false
	}
	return strings.Contains(strings.ToLower(httpErr.Body), "logging to file")
}

// parseLogsLimit clamps a caller-supplied page size into the range CPA is
// asked to serve. Zero and garbage fall back to the default, not to "all".
func parseLogsLimit(raw string) int {
	parsed, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || parsed <= 0 {
		return management.DefaultLogsLimit
	}
	if parsed > management.MaxLogsLimit {
		return management.MaxLogsLimit
	}
	return parsed
}
