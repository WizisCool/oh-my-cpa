package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/configyaml"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/statecoord"
)

func (h *Handler) managementClientOrError(writer http.ResponseWriter, request *http.Request) (*management.Client, bool) {
	instance, err := h.repo.GetInstance(request.Context(), defaultInstanceID())
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || strings.Contains(err.Error(), sql.ErrNoRows.Error()) {
			writeError(writer, http.StatusServiceUnavailable, "default CPA instance is not configured")
			return nil, false
		}
		writeInternalError(writer, err)
		return nil, false
	}
	client, err := h.clientForInstance(request.Context(), instance)
	if err != nil {
		writeInternalError(writer, err)
		return nil, false
	}
	return client, true
}

func classifyCPAFacadeError(err error) (status int, code string, message string, reason string) {
	status = http.StatusBadGateway
	code = "cpa_unavailable"
	message = "CPA management request failed"
	var httpErr *management.HTTPError
	if errors.Is(err, statecoord.ErrCoordinatorUnready) || errors.Is(err, statecoord.ErrCoordinatorClosed) {
		status = http.StatusServiceUnavailable
		code = "write_busy"
		message = "configuration state is refreshing; retry shortly"
	} else if errors.Is(err, management.ErrInvalidOAuthProxy) {
		status = http.StatusBadRequest
		code = "invalid_oauth_proxy"
		message = "invalid OAuth proxy URL"
	} else if errors.Is(err, management.ErrInvalidOAuthTarget) {
		status, code, message = http.StatusBadRequest, "invalid_oauth_target", "OAuth recovery target or provider is invalid"
	} else if errors.Is(err, management.ErrOAuthRecoveryUpgradeRequired) {
		status, code, message = http.StatusNotImplemented, "oauth_recovery_upgrade_required", "targeted credential recovery requires a CPA upgrade"
	} else if errors.Is(err, management.ErrOAuthProxyUpgradeRequired) {
		status = http.StatusNotImplemented
		code = "oauth_proxy_upgrade_required"
		message = "session proxy selection requires a CPA upgrade"
	} else if errors.Is(err, management.ErrManagementV8Required) {
		status = http.StatusBadGateway
		code = "cpa_v8_required"
		message = "CPA does not serve the v8 Management API; upgrade CPA to v8.1.29 or later"
	} else if errors.Is(err, management.ErrManagementDisabled) {
		status = http.StatusBadGateway
		code = "cpa_management_disabled"
		message = "CPA v8 Management API is not enabled; set management.secret-key in CPA and verify CPA is v8.1.29 or later"
	} else if errors.Is(err, management.ErrConfigBackupUnavailable) {
		// Nothing was sent to CPA: the file is unchanged.
		status = http.StatusServiceUnavailable
		code = "config_backup_failed"
		message = "the CPA configuration file could not be backed up before writing it; nothing was changed"
	} else if errors.Is(err, management.ErrConfigPartiallyApplied) {
		status = http.StatusBadGateway
		code = "config_partially_applied"
		message = "CPA applied only part of the configuration change before a request failed; reload the configuration to see what was saved"
	} else if errors.Is(err, management.ErrVerificationNotApplied) {
		status = http.StatusConflict
		code = "verification_not_applied"
		message = "verification inference completed, but CPA did not apply it because the credential is still cooling down or disabled"
	} else if errors.Is(err, management.ErrManagementSecretKeyChange) {
		status = http.StatusConflict
		code = "management_key_environment_owned"
		message = "the CPA management key is deployment-owned; rotate it through the deployment environment and restart CPA and Oh My CPA together"
	} else if errors.Is(err, management.ErrConfigRevisionProofMissing) {
		status = http.StatusBadGateway
		code = providerRevisionProofMissingCode
		message = "the gateway response lacked a strong ETag revision proof; ensure proxies preserve strong ETag headers on /v8/management/config/* and retry"
	} else if errors.Is(err, management.ErrConfigChanged) {
		// CPA refused the first request because another writer saved after the
		// file was read and backed up, so nothing was written. The editors
		// already answer this code by reloading the configuration.
		status = http.StatusConflict
		code = "config_conflict"
		message = "the CPA configuration was changed by another writer while saving; nothing was changed, reload and try again"
	} else if errors.Is(err, management.ErrConfigYAMLTooLarge) {
		status = http.StatusRequestEntityTooLarge
		code = requestTooLargeCode
		message = fmt.Sprintf("configuration YAML exceeds maximum size of %d bytes", management.CONFIG_YAML_LIMIT)
	} else if cpaReason, rejected := management.IsConfigRejected(err); rejected {
		status = http.StatusUnprocessableEntity
		code = "config_rejected"
		message = "CPA rejected the configuration: " + cpaReason
		reason = cpaReason
	} else if errors.As(err, &httpErr) {
		switch httpErr.StatusCode {
		case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
			status = http.StatusNotImplemented
			code = "capability_missing"
			message = "CPA does not support this management operation"
		case http.StatusRequestEntityTooLarge:
			// CPA v8.0.31+ caps every request body at server.max-request-body-bytes,
			// management routes included.
			status = http.StatusRequestEntityTooLarge
			code = "cpa_request_too_large"
			message = "CPA refused the request body as too large; raise server.max-request-body-bytes in the CPA configuration"
		case http.StatusUnauthorized, http.StatusForbidden:
			status = http.StatusBadGateway
			code = "cpa_authentication_failed"
			message = "CPA management authentication failed"
		case http.StatusBadRequest, http.StatusUnprocessableEntity:
			status = http.StatusBadGateway
			code = "cpa_rejected_request"
			message = "CPA rejected the management request"
			if httpErr.Body != "" {
				var cpaErr struct {
					Error string `json:"error"`
				}
				if errJson := json.Unmarshal([]byte(httpErr.Body), &cpaErr); errJson == nil && cpaErr.Error != "" {
					message = fmt.Sprintf("CPA rejected the management request: %s", cpaErr.Error)
				}
			}
		}
	}
	return status, code, message, reason
}

func writeCPAFacadeError(writer http.ResponseWriter, err error) {
	status, code, message, reason := classifyCPAFacadeError(err)
	body := map[string]string{"error": message, "code": code}
	if reason != "" {
		body["reason"] = reason
	}
	writeJSON(writer, status, body)
}

// scrubConfigRejection removes the stored document's hidden values from CPA's
// reason for refusing a save. The save restored those values into what it sent,
// and CPA's reason can quote the value it refused.
func scrubConfigRejection(err error, storedYAML string) error {
	reason, rejected := management.IsConfigRejected(err)
	var httpErr *management.HTTPError
	if !rejected || !errors.As(err, &httpErr) {
		return err
	}
	body, marshalErr := json.Marshal(map[string]string{"error": "invalid_config", "message": configyaml.ScrubStoredSecrets(reason, storedYAML)})
	if marshalErr != nil {
		return err
	}
	return &management.HTTPError{StatusCode: httpErr.StatusCode, Body: string(body)}
}

// configWriteFailureDetail is the audit detail of a failed configuration write.
// A change set CPA stopped partway through did change the file, so the failure
// says so and the caller drops what the write made stale.
func configWriteFailureDetail(err error, detail map[string]any) map[string]any {
	detail["error"] = publicCPAErrorMessage(err)
	if errors.Is(err, management.ErrConfigPartiallyApplied) {
		detail["partially_applied"] = true
	}
	return detail
}

func publicCPAErrorMessage(err error) string {
	if errors.Is(err, management.ErrManagementV8Required) {
		return "CPA does not serve the v8 Management API"
	}
	if errors.Is(err, management.ErrManagementDisabled) {
		return "CPA does not serve its Management API"
	}
	if errors.Is(err, management.ErrVerificationNotApplied) {
		return "CPA completed verification inference without applying it"
	}
	if errors.Is(err, management.ErrConfigBackupUnavailable) {
		return "the CPA configuration file could not be backed up before writing it"
	}
	if errors.Is(err, management.ErrConfigPartiallyApplied) {
		return "CPA applied only part of the configuration change"
	}
	if errors.Is(err, management.ErrConfigYAMLTooLarge) {
		return "configuration YAML exceeds maximum size"
	}
	if _, rejected := management.IsConfigRejected(err); rejected {
		return "CPA rejected the configuration"
	}
	var httpErr *management.HTTPError
	if errors.As(err, &httpErr) {
		if httpErr.StatusCode == http.StatusNotFound || httpErr.StatusCode == http.StatusMethodNotAllowed || httpErr.StatusCode == http.StatusNotImplemented {
			return "CPA does not support this operation"
		}
		return fmt.Sprintf("CPA returned HTTP %d", httpErr.StatusCode)
	}
	return "CPA management request failed"
}

const requestTooLargeCode = "request_too_large"

// isRequestBodyTooLarge extracts the active byte cap when http.MaxBytesReader
// refused the body, so callers distinguish an oversized payload from malformed input.
func isRequestBodyTooLarge(err error) (int64, bool) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return tooLarge.Limit, true
	}
	return 0, false
}

func writeRequestBodyTooLarge(writer http.ResponseWriter, limit int64) {
	writeErrorCode(
		writer,
		http.StatusRequestEntityTooLarge,
		requestTooLargeCode,
		fmt.Sprintf("request body exceeds maximum size of %d bytes", limit),
	)
}

func decodeManagementJSON(writer http.ResponseWriter, request *http.Request, limit int64, output any) error {
	request.Body = http.MaxBytesReader(writer, request.Body, limit)
	decoder := json.NewDecoder(request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(output); err != nil {
		if maxBytes, tooLarge := isRequestBodyTooLarge(err); tooLarge {
			writeRequestBodyTooLarge(writer, maxBytes)
			return err
		}
		writeError(writer, http.StatusBadRequest, "invalid request body")
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if maxBytes, tooLarge := isRequestBodyTooLarge(err); tooLarge {
			writeRequestBodyTooLarge(writer, maxBytes)
			return err
		}
		writeError(writer, http.StatusBadRequest, "invalid request body")
		return errors.New("multiple JSON values")
	}
	return nil
}
