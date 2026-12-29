package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/outbound"
	"github.com/oh-my-cpa/oh-my-cpa/internal/release"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
	"github.com/oh-my-cpa/oh-my-cpa/internal/updater"
)

// UpdateManager is the updater sidecar as the console uses it. The console never
// reaches the Docker daemon: it can ask this narrow interface to replace a product,
// and the sidecar decides which container and which image that means.
type UpdateManager interface {
	Status(ctx context.Context) (updater.StatusResponse, error)
	Update(ctx context.Context, request updater.UpdateRequest) (updater.Job, error)
}

// ManifestSource downloads a release's signed manifest. The bytes are forwarded to the
// sidecar unread; verifying them is the sidecar's job, because it is the party the
// signature protects.
type ManifestSource interface {
	FetchManifest(ctx context.Context, repository, tag string) ([]byte, string, error)
}

// Updater states the page distinguishes.
const (
	updaterReady = "ready"
	// updaterNotInstalled is a containerised console with no sidecar answering: the
	// state the install command fixes.
	updaterNotInstalled = "not_installed"
	// updaterNotContainerised is a native install, which has no containers to replace.
	updaterNotContainerised = "not_containerised"
	updaterDisabled         = "disabled"
	// updaterRejected is a sidecar that answered but did not accept this console's
	// token: it is watching a different console container.
	updaterRejected = "rejected"
)

const (
	updateJobPollInterval = 2 * time.Second
	// The image-download deadline allows thirty minutes; leave time for container
	// health checks and handover before ending outcome observation.
	updateJobWatchLimit = 45 * time.Minute
)

// SystemUpdaterDTO is what the System Information page needs to offer an update.
type SystemUpdaterDTO struct {
	State    string                    `json:"state"`
	Products []SystemUpdaterProductDTO `json:"products"`
	Job      *SystemUpdaterJobDTO      `json:"job"`
}

// SystemUpdaterProductDTO says whether one product can be updated here, and why not.
type SystemUpdaterProductDTO struct {
	Product string `json:"product"`
	// Mode distinguishes container updates from native binary updates per product.
	Mode   string `json:"mode,omitempty"`
	Action string `json:"action"`
	Reason string `json:"reason"`
	// Image is the configured image reference (container) or executable filename (native).
	Image string `json:"image"`
}

// SystemUpdaterJobDTO is the running or most recent update.
type SystemUpdaterJobDTO struct {
	ID           string `json:"id"`
	Product      string `json:"product"`
	Stage        string `json:"stage"`
	Finished     bool   `json:"finished"`
	Error        string `json:"error"`
	FromVersion  string `json:"from_version"`
	ToVersion    string `json:"to_version"`
	StartedAtMS  int64  `json:"started_at_ms"`
	FinishedAtMS int64  `json:"finished_at_ms"`
}

// SetUpdater attaches the updater sidecar client and the manifest source.
// isContainerised tells a missing sidecar that can be installed apart from a native
// install that has no use for one.
func (h *Handler) SetUpdater(manager UpdateManager, manifests ManifestSource, isContainerised bool) {
	h.updater = manager
	h.manifests = manifests
	h.isContainerised = isContainerised
	h.updateWatchContext, h.stopUpdateWatchers = context.WithCancel(context.Background())
}

// WatchInterruptedUpdate starts RecordInterruptedUpdate as a watcher CloseUpdateWatchers
// waits for.
func (h *Handler) WatchInterruptedUpdate() {
	if h.updater == nil {
		return
	}
	h.updateWatchers.Add(1)
	go func() {
		defer h.updateWatchers.Done()
		h.RecordInterruptedUpdate(h.updateWatchContext)
	}()
}

// CloseUpdateWatchers stops waiting for update outcomes and returns once no watcher can
// still write. An outcome left unrecorded is picked up by the next process.
func (h *Handler) CloseUpdateWatchers() {
	if h == nil || h.stopUpdateWatchers == nil {
		return
	}
	h.stopUpdateWatchers()
	h.updateWatchers.Wait()
}

func updaterJobDTO(job *updater.Job) *SystemUpdaterJobDTO {
	if job == nil {
		return nil
	}
	return &SystemUpdaterJobDTO{
		ID:      job.ID,
		Product: job.Product,
		Stage:   job.Stage,
		// The text comes from the Docker daemon and a registry, neither of which this
		// process controls.
		Error:        security.RedactText(job.Error),
		Finished:     job.IsFinished(),
		FromVersion:  job.FromVersion,
		ToVersion:    job.ToVersion,
		StartedAtMS:  job.StartedAtMS,
		FinishedAtMS: job.FinishedAtMS,
	}
}

// updaterStatus reads the configured updater backend (Docker sidecar, in-process
// native updater, or composite router) and reduces failures to states the UI explains.
func (h *Handler) updaterStatus(ctx context.Context) (SystemUpdaterDTO, *updater.StatusResponse) {
	dto := SystemUpdaterDTO{Products: []SystemUpdaterProductDTO{}}
	if h.updater == nil || !h.cfg.Updater.Enabled {
		dto.State = updaterDisabled
		return dto, nil
	}
	status, err := h.updater.Status(ctx)
	var refused *updater.RefusedError
	switch {
	case err == nil:
	case errors.As(err, &refused):
		dto.State = updaterRejected
		return dto, nil
	default:
		if !h.isContainerised {
			dto.State = updaterNotContainerised
			return dto, nil
		}
		dto.State = updaterNotInstalled
		return dto, nil
	}
	dto.State = updaterReady
	for _, target := range status.Products {
		dto.Products = append(dto.Products, SystemUpdaterProductDTO{
			Product: target.Product,
			Mode:    target.Mode,
			Action:  target.Action,
			Reason:  target.Reason,
			Image:   target.Image,
		})
	}
	dto.Job = updaterJobDTO(status.Job)
	return dto, &status
}

// SystemUpdaterApplyRequestDTO specifies the product to upgrade via the updater sidecar.
type SystemUpdaterApplyRequestDTO struct {
	Product string `json:"product"`
}

// getSystemUpdater reports whether updates can be applied from the console and how
// the running or last one is going. It always answers 200: an absent sidecar is a
// state of the deployment, not a failure of this request.
//
// @Summary Get system updater status
// @Description Return updater availability across container, native, hybrid, and remote deployments, per-product eligibility, and active or recent update job progress.
// @Tags System
// @Produce json
// @Security CookieAuth
// @Success 200 {object} SystemUpdaterDTO
// @Failure 401 {object} ErrorResponseDTO
// @Router /v1/management/system/updater [get]
func (h *Handler) getSystemUpdater(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	dto, _ := h.updaterStatus(request.Context())
	writeJSON(writer, http.StatusOK, dto)
}

// postSystemUpdaterApply asks the updater to replace one product with its newest
// release.
//
// @Summary Apply an OMC or CPA update
// @Description Request the configured container or native updater to download, verify, and replace Oh My CPA or CLIProxyAPI with automatic rollback on startup failure.
// @Tags System
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param body body SystemUpdaterApplyRequestDTO true "Product to update"
// @Success 202 {object} SystemUpdaterDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 403 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/system/updater/apply [post]
func (h *Handler) postSystemUpdaterApply(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	ctx := request.Context()
	var body SystemUpdaterApplyRequestDTO
	if err := decodeManagementJSON(writer, request, 4*1024, &body); err != nil {
		return
	}
	if body.Product != release.ProductOMC && body.Product != release.ProductCPA {
		writeError(writer, http.StatusBadRequest, "unknown release product")
		return
	}
	refuse := func(status int, result, code, message string) {
		_ = h.recordAudit(request, "system.update.apply", "deployment", body.Product, result, map[string]any{"reason": code})
		writeJSON(writer, status, map[string]string{"error": message, "code": code})
	}

	dto, sidecar := h.updaterStatus(ctx)
	if dto.State != updaterReady {
		refuse(http.StatusConflict, "rejected", "updater_"+dto.State, "updates cannot be applied from the console in this deployment")
		return
	}
	var productMode string
	var matchedTarget *updater.Target
	for _, product := range dto.Products {
		if product.Product == body.Product {
			productMode = product.Mode
			if product.Action != updater.ActionAvailable {
				refuse(http.StatusConflict, "rejected", product.Reason, "this product cannot be updated from the console")
				return
			}
		}
	}
	if sidecar != nil {
		for i := range sidecar.Products {
			if sidecar.Products[i].Product == body.Product {
				matchedTarget = &sidecar.Products[i]
				break
			}
		}
	}

	update := updater.UpdateRequest{Product: body.Product}

	settings, _, err := (repository.OutboundProxyStore{Repo: h.repo, Cipher: h.cipher}).Load(ctx)
	if err != nil || outbound.Validate(settings) != nil {
		refuse(http.StatusServiceUnavailable, "failure", "outbound_proxy_unavailable", "outbound network settings could not be read")
		return
	}
	proxySupported, directSupported := updaterDownloadCapabilities(sidecar, matchedTarget)
	switch settings.Mode {
	case outbound.ModeProxy:
		if !proxySupported {
			refuse(http.StatusConflict, "rejected", "image_pull_proxy_unsupported", "the updater must be upgraded to support proxy image downloads")
			return
		}
		update.ProxyURL = settings.URL
	case outbound.ModeDirect:
		if !directSupported {
			refuse(http.StatusConflict, "rejected", "image_pull_proxy_unsupported", "the updater must be upgraded to support direct image downloads")
			return
		}
		update.ProxyURL = updater.DirectImageRoute
	}

	details := map[string]any{}
	if productMode != "" {
		details["mode"] = productMode
	}
	if body.Product == release.ProductOMC {
		// The console is only ever moved to the release the page is offering, and only
		// when that release is newer: the manifest of any other tag is never fetched.
		status, err := h.releaseStatus(ctx, release.ProductOMC, h.omcVersion())
		if err != nil || status.Comparison.State != release.UpdateAvailable {
			refuse(http.StatusConflict, "rejected", "no_update_available", "no newer release is available")
			return
		}
		manifest, signature, err := h.manifests.FetchManifest(ctx, status.Repository, status.LatestVersion)
		if err != nil {
			code := "manifest_unavailable"
			if errors.Is(err, release.ErrManifestMissing) {
				code = "manifest_missing"
			}
			h.logger.Warn("could not download the release manifest", "version", status.LatestVersion, "error", security.RedactText(err.Error()))
			refuse(http.StatusBadGateway, "failure", code, "the release's signed manifest could not be downloaded")
			return
		}
		update.Manifest, update.Signature = string(manifest), signature
		update.TargetVersion = status.LatestVersion
		details["target_version"] = status.LatestVersion
	} else if body.Product == release.ProductCPA && productMode == updater.ModeNative {
		status, err := h.releaseStatus(ctx, release.ProductCPA, h.observedCPAVersion(ctx))
		if err != nil || status.Comparison.State != release.UpdateAvailable || status.LatestVersion == "" {
			refuse(http.StatusConflict, "rejected", "no_update_available", "no newer release is available")
			return
		}
		update.TargetVersion = status.LatestVersion
		details["target_version"] = status.LatestVersion
	}

	if err := h.recordAudit(request, "system.update.apply", "deployment", body.Product, "admitted", details); err != nil {
		writeAuditFailure(writer, "could not record the update admission")
		return
	}
	job, err := h.updater.Update(ctx, update)
	if err != nil {
		// The admission is already on record, so what the updater did with it is that
		// admission's outcome rather than a second apply: one attempt stays one row under
		// system.update.apply, as it does when the job runs.
		end := func(status int, result, code, message string) {
			_ = h.recordAudit(request, "system.update.completed", "deployment", body.Product, result, map[string]any{"reason": code})
			writeJSON(writer, status, map[string]string{"error": message, "code": code})
		}
		var refused *updater.RefusedError
		var unavailable *updater.UnavailableError
		switch {
		case errors.As(err, &refused):
			status := http.StatusConflict
			if refused.Status == http.StatusForbidden {
				status = http.StatusForbidden
			}
			end(status, "rejected", refused.Code, security.RedactText(refused.Message))
		case errors.Is(err, updater.ErrBusy):
			end(http.StatusConflict, "rejected", "busy", security.RedactText(err.Error()))
		case errors.As(err, &unavailable):
			end(http.StatusConflict, "rejected", unavailable.Reason, security.RedactText(err.Error()))
		case errors.Is(err, updater.ErrSignature):
			end(http.StatusForbidden, "rejected", "invalid_signature", security.RedactText(err.Error()))
		default:
			end(http.StatusBadGateway, "failure", "updater_unreachable", "the updater did not answer")
		}
		return
	}
	h.updateWatchers.Add(1)
	go func() {
		defer h.updateWatchers.Done()
		h.recordUpdateOutcome(job.ID)
	}()
	writeJSON(writer, http.StatusAccepted, SystemUpdaterDTO{State: updaterReady, Products: dto.Products, Job: updaterJobDTO(&job)})
}

// ObservedCPAVersion returns the currently observed CPA gateway version for the
// in-process native updater without exposing gateway internals.
func (h *Handler) ObservedCPAVersion(ctx context.Context) string {
	if h == nil {
		return ""
	}
	return h.observedCPAVersion(ctx)
}

// releaseStatus reads one product's stored version answer.
func (h *Handler) releaseStatus(ctx context.Context, product, runningVersion string) (release.ProductStatus, error) {
	if h.release == nil || h.manifests == nil {
		return release.ProductStatus{}, errors.New("release checking is not configured")
	}
	return h.release.Status(ctx, product, runningVersion)
}

// recordUpdateOutcome waits for a job to finish and writes its outcome to the audit
// trail. If replacing the console or its namespace owner restarts this process,
// RecordInterruptedUpdate picks the outcome up in the process that replaces it.
func (h *Handler) recordUpdateOutcome(jobID string) {
	ctx, cancel := context.WithTimeout(h.updateWatchContext, updateJobWatchLimit)
	defer cancel()
	ticker := time.NewTicker(h.updateJobPollInterval())
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		status, err := h.updater.Status(ctx)
		if err != nil || status.Job == nil || status.Job.ID != jobID || !status.Job.IsFinished() {
			continue
		}
		h.auditUpdateOutcome(*status.Job)
		return
	}
}

func (h *Handler) updateJobPollInterval() time.Duration {
	if h.updatePollInterval > 0 {
		return h.updatePollInterval
	}
	return updateJobPollInterval
}

// RecordInterruptedUpdate records the outcome of an update whose admitting process did
// not live to see because the console or its namespace owner was replaced. Startup
// may precede verification and updater handover, so unfinished stages and failed
// reads must not end the wait. Only the job first seen is followed, because a later
// one has a watcher of its own, and an outcome already on record is not written again.
func (h *Handler) RecordInterruptedUpdate(ctx context.Context) {
	if h.updater == nil || h.repo == nil || !h.cfg.Updater.Enabled {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, updateJobWatchLimit)
	defer cancel()
	ticker := time.NewTicker(h.updateJobPollInterval())
	defer ticker.Stop()
	followedID := ""
	for {
		status, err := h.updater.Status(ctx)
		var refused *updater.RefusedError
		switch {
		case errors.As(err, &refused):
			return
		case err != nil:
		case status.Job == nil:
			return
		case followedID != "" && status.Job.ID != followedID:
			return
		case status.Job.IsFinished():
			if !h.isUpdateOutcomeRecorded(ctx, status.Job.ID) {
				h.auditUpdateOutcome(*status.Job)
			}
			return
		default:
			followedID = status.Job.ID
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// isUpdateOutcomeRecorded reports whether a job's outcome is on record. An unreadable
// trail counts as recorded: a missing outcome row is better than a doubled one.
func (h *Handler) isUpdateOutcomeRecorded(ctx context.Context, jobID string) bool {
	query := repository.AuditQuery{Search: "system.update.completed", Limit: repository.AuditPageMax}
	for {
		page, err := h.repo.QueryAuditEvents(ctx, query)
		if err != nil {
			return true
		}
		for _, event := range page.Events {
			if event.Action == "system.update.completed" && event.Details["job_id"] == jobID {
				return true
			}
		}
		if page.Next == nil {
			return false
		}
		query.Before = *page.Next
	}
}

func (h *Handler) auditUpdateOutcome(job updater.Job) {
	result := "success"
	if job.Stage == updater.StageRolledBack || job.Stage == updater.StageFailed {
		result = "failure"
	}
	details := map[string]any{
		"job_id":       job.ID,
		"stage":        job.Stage,
		"from_version": job.FromVersion,
		"to_version":   job.ToVersion,
	}
	if job.Error != "" {
		details["error"] = security.RedactText(job.Error)
	}
	h.recordAuditWithoutRequest("system.update.completed", "deployment", job.Product, result, details)
	if job.Stage == updater.StageDone {
		if h.readCaches != nil {
			h.readCaches.systemInfo.Invalidate()
		}
		h.NotifyUpdateObservations()
	}
}

// TryAutoUpdate evaluates the operator's opt-in automatic update toggles
// (`omc_update_check.auto_update_omc` and `auto_update_cpa`) after a scheduled release
// sweep. It applies at most one product per sweep (CPA before OMC), honors version
// dismissals, enforces fail-closed auditing and Ed25519 signature verification, and
// refuses to retry a target version that already failed or rolled back.
func (h *Handler) TryAutoUpdate(ctx context.Context) {
	if h == nil || h.updater == nil || h.release == nil || h.repo == nil || !h.cfg.Updater.Enabled || h.cfg.IsDemoMode {
		return
	}
	raw, isStored, err := h.repo.GetPreference(ctx, repository.PreferenceUpdateCheck)
	if err != nil {
		return
	}
	policy := release.ResolveUpdateCheckSettings(raw, isStored)
	if policy.ReleaseInterval() <= 0 || (!policy.AutoUpdateOMC && !policy.AutoUpdateCPA) {
		return
	}

	dto, sidecar := h.updaterStatus(ctx)
	if dto.State != updaterReady {
		return
	}
	if dto.Job != nil && !dto.Job.Finished {
		return
	}

	dismissals := h.loadUpdateDismissals(ctx)
	targetsByProduct := make(map[string]SystemUpdaterProductDTO, len(dto.Products))
	for _, product := range dto.Products {
		targetsByProduct[product.Product] = product
	}

	// Update CPA before OMC so a CPA upgrade finishes cleanly without racing a console restart.
	candidates := []struct {
		product string
		enabled bool
	}{
		{product: release.ProductCPA, enabled: policy.AutoUpdateCPA},
		{product: release.ProductOMC, enabled: policy.AutoUpdateOMC},
	}

	for _, candidate := range candidates {
		if !candidate.enabled || ctx.Err() != nil {
			continue
		}
		target, ok := targetsByProduct[candidate.product]
		if !ok || target.Action != updater.ActionAvailable {
			continue
		}
		runningVersion := h.omcVersion()
		if candidate.product == release.ProductCPA {
			runningVersion = h.observedCPAVersion(ctx)
		}
		status, err := h.releaseStatus(ctx, candidate.product, runningVersion)
		if err != nil || status.Comparison.State != release.UpdateAvailable || strings.TrimSpace(status.LatestVersion) == "" {
			continue
		}
		targetVersion := strings.TrimSpace(status.LatestVersion)
		if dismissals[candidate.product] == targetVersion {
			continue
		}
		if h.hasAutoUpdateAttemptedOrFailed(ctx, candidate.product, targetVersion, dto.Job) {
			continue
		}

		update := updater.UpdateRequest{Product: candidate.product}
		settings, _, proxyErr := (repository.OutboundProxyStore{Repo: h.repo, Cipher: h.cipher}).Load(ctx)
		if proxyErr != nil || outbound.Validate(settings) != nil {
			h.logger.Warn("automatic update skipped: outbound proxy settings unavailable", "product", candidate.product)
			continue
		}
		var matchedTarget *updater.Target
		if sidecar != nil {
			for i := range sidecar.Products {
				if sidecar.Products[i].Product == candidate.product {
					matchedTarget = &sidecar.Products[i]
					break
				}
			}
		}
		proxySupported, directSupported := updaterDownloadCapabilities(sidecar, matchedTarget)
		switch settings.Mode {
		case outbound.ModeProxy:
			if !proxySupported {
				h.logger.Warn("automatic update skipped: updater does not support proxy downloads", "product", candidate.product)
				continue
			}
			update.ProxyURL = settings.URL
		case outbound.ModeDirect:
			if !directSupported {
				h.logger.Warn("automatic update skipped: updater does not support direct downloads", "product", candidate.product)
				continue
			}
			update.ProxyURL = updater.DirectImageRoute
		}

		details := map[string]any{
			"trigger":        "auto",
			"target_version": targetVersion,
		}
		if target.Mode != "" {
			details["mode"] = target.Mode
		}
		if candidate.product == release.ProductOMC {
			if h.manifests == nil {
				continue
			}
			manifest, signature, fetchErr := h.manifests.FetchManifest(ctx, status.Repository, targetVersion)
			if fetchErr != nil {
				h.logger.Warn("automatic OMC update skipped: could not download signed manifest", "version", targetVersion, "error", security.RedactText(fetchErr.Error()))
				continue
			}
			update.Manifest, update.Signature = string(manifest), signature
			update.TargetVersion = targetVersion
		} else if target.Mode == updater.ModeNative {
			update.TargetVersion = targetVersion
		}

		if err := h.recordAuditStrictWithoutRequest(ctx, "system.update.apply", "deployment", candidate.product, "admitted", details); err != nil {
			h.logger.Warn("automatic update aborted: fail-closed audit admission failed", "product", candidate.product, "error", err)
			return
		}
		h.markAutoUpdateTried(candidate.product, targetVersion)

		job, err := h.updater.Update(ctx, update)
		if err != nil {
			code := "updater_unreachable"
			result := "failure"
			var refused *updater.RefusedError
			var unavailable *updater.UnavailableError
			switch {
			case errors.As(err, &refused):
				code, result = refused.Code, "rejected"
			case errors.Is(err, updater.ErrBusy):
				code, result = "busy", "rejected"
			case errors.As(err, &unavailable):
				code, result = unavailable.Reason, "rejected"
			case errors.Is(err, updater.ErrSignature):
				code, result = "invalid_signature", "rejected"
			}
			h.recordAuditWithoutRequest("system.update.completed", "deployment", candidate.product, result, map[string]any{
				"trigger":        "auto",
				"target_version": targetVersion,
				"reason":         code,
			})
			h.logger.Warn("automatic update rejected by updater", "product", candidate.product, "version", targetVersion, "reason", code)
			return
		}
		h.logger.Info("automatic update admitted", "product", candidate.product, "target_version", targetVersion, "job_id", job.ID)
		h.updateWatchers.Add(1)
		go func() {
			defer h.updateWatchers.Done()
			h.recordUpdateOutcome(job.ID)
		}()
		// Apply at most one product per sweep.
		return
	}
}

func (h *Handler) loadUpdateDismissals(ctx context.Context) map[string]string {
	raw, isStored, err := h.repo.GetPreference(ctx, repository.PreferenceUpdateDismissals)
	if err != nil || !isStored || strings.TrimSpace(raw) == "" {
		return nil
	}
	var dismissals map[string]string
	if json.Unmarshal([]byte(raw), &dismissals) != nil {
		return nil
	}
	return dismissals
}

func (h *Handler) markAutoUpdateTried(product, version string) {
	h.autoUpdateMu.Lock()
	defer h.autoUpdateMu.Unlock()
	if h.autoUpdateTried == nil {
		h.autoUpdateTried = make(map[string]string)
	}
	h.autoUpdateTried[product] = version
}

func (h *Handler) hasAutoUpdateAttemptedOrFailed(ctx context.Context, product, targetVersion string, latestJob *SystemUpdaterJobDTO) bool {
	h.autoUpdateMu.Lock()
	tried := h.autoUpdateTried[product]
	h.autoUpdateMu.Unlock()
	if tried == targetVersion {
		return true
	}
	if latestJob != nil && latestJob.Product == product &&
		(latestJob.Stage == updater.StageFailed || latestJob.Stage == updater.StageRolledBack) &&
		(latestJob.ToVersion == targetVersion || latestJob.FromVersion == targetVersion) {
		return true
	}
	// Paginate audit history so retry protection still holds even after many newer
	// apply events have been recorded across process restarts.
	query := repository.AuditQuery{Search: "system.update.apply", Limit: repository.AuditPageMax}
	for {
		page, err := h.repo.QueryAuditEvents(ctx, query)
		if err != nil {
			return false
		}
		for _, event := range page.Events {
			if event.Action != "system.update.apply" || event.TargetID != product || event.Result != "admitted" {
				continue
			}
			if event.Details["trigger"] == "auto" && event.Details["target_version"] == targetVersion {
				return true
			}
		}
		if page.Next == nil {
			return false
		}
		query.Before = *page.Next
	}
}

func updaterDownloadCapabilities(sidecar *updater.StatusResponse, target *updater.Target) (proxySupported, directSupported bool) {
	if sidecar != nil {
		proxySupported = sidecar.ProxyPullSupported
		directSupported = sidecar.DirectPullSupported
	}
	if target != nil {
		if target.ProxyPullSupported != nil {
			proxySupported = *target.ProxyPullSupported
		}
		if target.DirectPullSupported != nil {
			directSupported = *target.DirectPullSupported
		}
	}
	return proxySupported, directSupported
}
