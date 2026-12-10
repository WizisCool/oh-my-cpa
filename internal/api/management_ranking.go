package api

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/oh-my-cpa/oh-my-cpa/internal/demo"
	"github.com/oh-my-cpa/oh-my-cpa/internal/ranking"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

const managementRankingBodyLimit = 16 * 1024

// SetRanking wires the background CPA Usage Ranking service into the HTTP handler.
func (h *Handler) SetRanking(service *ranking.Service) {
	h.ranking = service
}

// RankingStatusDTO is the safe status projection for CPA Usage Ranking.
type RankingStatusDTO = ranking.Status

// RankingLeaderboardResponseDTO projects a public leaderboard together with the
// current deployment's bound seat rank when present.
type RankingLeaderboardResponseDTO struct {
	Board           string                       `json:"board"`
	Period          string                       `json:"period"`
	Start           string                       `json:"start"`
	End             *string                      `json:"end"`
	GeneratedAt     string                       `json:"generated_at"`
	SnapshotVersion string                       `json:"snapshot_version,omitempty"`
	MyClientID      string                       `json:"my_client_id,omitempty"`
	MyEntry         *RankingLeaderboardEntryDTO  `json:"my_entry,omitempty"`
	MyNeighbor      *RankingLeaderboardEntryDTO  `json:"my_neighbor,omitempty"`
	Entries         []RankingLeaderboardEntryDTO `json:"entries"`
	TotalEntries    int                          `json:"total_entries"`
}

// RankingLeaderboardEntryDTO is one public leaderboard seat as the console shows it.
type RankingLeaderboardEntryDTO struct {
	Rank        int     `json:"rank"`
	ClientID    string  `json:"client_id"`
	DisplayName string  `json:"display_name"`
	AvatarID    string  `json:"avatar_id"`
	AvatarURL   *string `json:"avatar_url"`
	// ReportingClients are the public slugs of the management panels reporting for the seat.
	ReportingClients []string `json:"reporting_clients"`
	// Metric is the board's reading as a decimal string: USD on cost, tokens on usage, a percent
	// on cache, points on success and milliseconds on ttft.
	Metric string `json:"metric"`
}

func projectRankingLeaderboardEntry(entry ranking.LeaderboardEntry) RankingLeaderboardEntryDTO {
	clients := entry.ReportingClients
	if clients == nil {
		// A board cached before the service listed panels has none rather than null.
		clients = []string{}
	}
	return RankingLeaderboardEntryDTO{
		Rank:             entry.Rank,
		ClientID:         entry.ClientID,
		DisplayName:      entry.DisplayName,
		AvatarID:         entry.AvatarID,
		AvatarURL:        entry.AvatarURL,
		ReportingClients: clients,
		Metric:           entry.Metric,
	}
}

func encodeRankingLeaderboardPayload(dto RankingLeaderboardResponseDTO) (ranking.EncodedPayload, error) {
	raw, err := json.Marshal(dto)
	if err != nil {
		return ranking.EncodedPayload{}, err
	}
	var compressed []byte
	if len(raw) >= 1024 {
		var buf bytes.Buffer
		gz := jsonGzipWriters.Get().(*gzip.Writer)
		gz.Reset(&buf)
		_, wErr := gz.Write(raw)
		cErr := gz.Close()
		gz.Reset(io.Discard)
		jsonGzipWriters.Put(gz)
		if wErr == nil && cErr == nil && buf.Len() < len(raw) {
			compressed = buf.Bytes()
		}
	}
	return ranking.EncodedPayload{Raw: raw, Gzip: compressed}, nil
}

func writePreEncodedJSON(writer http.ResponseWriter, request *http.Request, payload ranking.EncodedPayload) {
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	varyAcceptEncoding(writer.Header())
	if len(payload.Gzip) > 0 && acceptsGzip(request.Header) && allowsTransformation(writer.Header()) {
		writer.Header().Set("Content-Encoding", "gzip")
		writer.Header().Set("Content-Length", strconv.Itoa(len(payload.Gzip)))
		writer.WriteHeader(http.StatusOK)
		if request.Method != http.MethodHead {
			_, _ = writer.Write(payload.Gzip)
		}
		return
	}
	writer.Header().Set("Content-Length", strconv.Itoa(len(payload.Raw)))
	writer.WriteHeader(http.StatusOK)
	if request.Method != http.MethodHead {
		_, _ = writer.Write(payload.Raw)
	}
}

// RankingPreviewResponseDTO exposes the exact anonymized UTC daily snapshot OMC reports.
type RankingPreviewResponseDTO = ranking.PreviewSnapshot

// RankingUpdateSettingsRequestDTO pauses or resumes background reporting.
type RankingUpdateSettingsRequestDTO struct {
	ReportingEnabled *bool  `json:"reporting_enabled,omitempty"`
	ConfigRevision   *int64 `json:"config_revision,omitempty"`
}

// RankingCompleteRegistrationResponseDTO reports the outcome of polling register/complete.
type RankingCompleteRegistrationResponseDTO = ranking.CompleteRegistrationOutcome

// RankingSyncRequestDTO triggers an immediate bounded snapshot sync pass.
type RankingSyncRequestDTO struct {
	ForceConflictOverride bool   `json:"force_conflict_override,omitempty"`
	TargetDay             string `json:"target_day,omitempty"`
}

// RankingSyncResponseDTO summarizes the synced, skipped, and failed UTC days.
type RankingSyncResponseDTO = ranking.SyncResult

func (h *Handler) rankingReady(writer http.ResponseWriter) bool {
	writer.Header().Set("Cache-Control", "no-store")
	if h.ranking == nil {
		writeErrorCode(writer, http.StatusServiceUnavailable, "ranking_unavailable", "ranking service is unavailable")
		return false
	}
	return true
}

func (h *Handler) writeRankingError(writer http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	var upErr *ranking.UpstreamError
	if errors.As(err, &upErr) {
		status := http.StatusBadGateway
		switch {
		case upErr.StatusCode == http.StatusBadRequest || upErr.StatusCode == http.StatusUnprocessableEntity:
			status = upErr.StatusCode
		case upErr.StatusCode == http.StatusUnauthorized:
			// Upstream rejected the Ranking writer credential, not the OMC console session.
			// Never emit HTTP 401 here or the SPA's global unauthorized handler will log the operator out.
			status = http.StatusBadGateway
		case upErr.StatusCode == http.StatusForbidden:
			status = http.StatusForbidden
		case upErr.StatusCode == http.StatusConflict:
			status = http.StatusConflict
		case upErr.StatusCode == http.StatusGone:
			status = http.StatusGone
		case upErr.StatusCode == http.StatusTooManyRequests:
			status = http.StatusTooManyRequests
		case upErr.StatusCode == http.StatusServiceUnavailable:
			status = http.StatusServiceUnavailable
		}
		if upErr.RetryAfterSeconds > 0 {
			writer.Header().Set("Retry-After", strconv.Itoa(upErr.RetryAfterSeconds))
		}
		code := upErr.Code
		if code == "" {
			code = "ranking_upstream_error"
		}
		writeErrorCode(writer, status, code, security.RedactText(upErr.Message))
		return
	}
	switch {
	case errors.Is(err, ranking.ErrInvalidServiceURL):
		writeErrorCode(writer, http.StatusBadRequest, "invalid_service_url", err.Error())
	case errors.Is(err, ranking.ErrInvalidParameter):
		writeErrorCode(writer, http.StatusBadRequest, "invalid_parameter", err.Error())
	case errors.Is(err, ranking.ErrServiceURLMismatch):
		writeErrorCode(writer, http.StatusConflict, "service_url_mismatch", err.Error())
	case errors.Is(err, ranking.ErrCPAServerIDUnavailable):
		writeErrorCode(writer, http.StatusServiceUnavailable, "cpa_server_id_unavailable", err.Error())
	case errors.Is(err, ranking.ErrServerIDMismatch):
		writeErrorCode(writer, http.StatusConflict, "server_id_mismatch", err.Error())
	case errors.Is(err, ranking.ErrNoPendingRegistration):
		writeErrorCode(writer, http.StatusNotFound, "no_pending_registration", err.Error())
	case errors.Is(err, ranking.ErrNotJoined):
		writeErrorCode(writer, http.StatusConflict, "not_joined", err.Error())
	case errors.Is(err, ranking.ErrUsageIngestDisabled):
		writeErrorCode(writer, http.StatusConflict, "usage_ingest_disabled", err.Error())
	case errors.Is(err, ranking.ErrResetWhileActive):
		writeErrorCode(writer, http.StatusConflict, "ranking_reset_while_active", err.Error())
	case errors.Is(err, repository.ErrRankingConfigConflict):
		writeErrorCode(writer, http.StatusConflict, "ranking_config_conflict", "ranking settings changed; reload and retry")
	case errors.Is(err, ranking.ErrRedirectBlocked):
		if h.logger != nil {
			h.logger.Warn("ranking service redirect blocked", "error", security.RedactText(err.Error()))
		}
		writeErrorCode(writer, http.StatusBadGateway, "ranking_redirect_blocked", "ranking service redirect blocked")
	case errors.Is(err, ranking.ErrUpstreamProtocol):
		if h.logger != nil {
			h.logger.Warn("ranking service returned invalid response", "error", security.RedactText(err.Error()))
		}
		writeErrorCode(writer, http.StatusBadGateway, "ranking_protocol_error", "invalid response from ranking service")
	case errors.Is(err, ranking.ErrUpstreamRequestFailed):
		if h.logger != nil {
			h.logger.Warn("ranking service request failed", "error", security.RedactText(err.Error()))
		}
		writeErrorCode(writer, http.StatusBadGateway, "ranking_request_failed", "ranking service request failed")
	default:
		if h.logger != nil {
			h.logger.Error("ranking internal error", "error", security.RedactText(err.Error()))
		}
		writeErrorCode(writer, http.StatusInternalServerError, "ranking_internal_error", "internal ranking error")
	}
}

// @Summary Get CPA Usage Ranking status
// @Description Return the current participation state, bound seat metadata, CPA server_id alignment, and UTC today/yesterday sync progress without exposing credentials.
// @Tags Ranking
// @Produce json
// @Security CookieAuth
// @Success 200 {object} RankingStatusDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/ranking/status [get]
func (h *Handler) getRankingStatus(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	if h.cfg.IsDemoMode {
		writeJSON(writer, http.StatusOK, demo.RankingStatus(h.now().UTC()))
		return
	}
	if !h.rankingReady(writer) {
		return
	}
	status, err := h.ranking.GetStatus(request.Context())
	if err != nil {
		h.writeRankingError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, status)
}

// @Summary Get public CPA Usage Ranking leaderboard
// @Description Proxy and cache a public leaderboard for any supported board (cost, usage, cache, success, ttft) and period (today, yesterday, week, month, year, all).
// @Tags Ranking
// @Produce json
// @Security CookieAuth
// @Param board query string false "Leaderboard type (cost|usage|cache|success|ttft)"
// @Param period query string false "UTC period (today|yesterday|week|month|year|all)"
// @Param limit query integer false "Optional maximum number of top entries to return (omit for all)"
// @Param offset query integer false "Optional zero-based entry offset when paginating"
// @Param refresh query boolean false "Bypass local short-TTL cache and revalidate upstream"
// @Success 200 {object} RankingLeaderboardResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/ranking/leaderboard [get]
func (h *Handler) getRankingLeaderboard(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	board := strings.ToLower(strings.TrimSpace(request.URL.Query().Get("board")))
	if board == "" {
		board = ranking.BoardUsage
	}
	period := strings.ToLower(strings.TrimSpace(request.URL.Query().Get("period")))
	if period == "" {
		period = ranking.PeriodToday
	}
	if !ranking.IsValidBoard(board) || !ranking.IsValidPeriod(period) {
		writeErrorCode(writer, http.StatusBadRequest, "invalid_parameter", "invalid leaderboard board or period")
		return
	}
	limit := 0
	if rawLimit := strings.TrimSpace(request.URL.Query().Get("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed <= 0 {
			writeErrorCode(writer, http.StatusBadRequest, "invalid_parameter", "invalid leaderboard limit")
			return
		}
		limit = parsed
	}
	offset := 0
	if rawOffset := strings.TrimSpace(request.URL.Query().Get("offset")); rawOffset != "" {
		parsed, err := strconv.Atoi(rawOffset)
		if err != nil || parsed < 0 {
			writeErrorCode(writer, http.StatusBadRequest, "invalid_parameter", "invalid leaderboard offset")
			return
		}
		offset = parsed
	}

	sliceWindow := func(total int) (start, end int) {
		start = min(offset, total)
		end = total
		if limit > 0 && limit < end-start {
			end = start + limit
		}
		return start, end
	}

	if h.cfg.IsDemoMode {
		lb, myClientID := demo.RankingLeaderboard(board, period, h.now().UTC())
		totalEntries := len(lb.Entries)
		startIdx, endIdx := sliceWindow(totalEntries)
		var myEntry *RankingLeaderboardEntryDTO
		var myNeighbor *RankingLeaderboardEntryDTO
		for i, entry := range lb.Entries {
			if myClientID != "" && entry.ClientID == myClientID {
				mine := projectRankingLeaderboardEntry(entry)
				myEntry = &mine
				if i > 0 {
					nb := projectRankingLeaderboardEntry(lb.Entries[i-1])
					myNeighbor = &nb
				} else if len(lb.Entries) > 1 {
					nb := projectRankingLeaderboardEntry(lb.Entries[1])
					myNeighbor = &nb
				}
				break
			}
		}
		entries := make([]RankingLeaderboardEntryDTO, endIdx-startIdx)
		for i := startIdx; i < endIdx; i++ {
			entries[i-startIdx] = projectRankingLeaderboardEntry(lb.Entries[i])
		}
		writeJSON(writer, http.StatusOK, RankingLeaderboardResponseDTO{
			Board:           lb.Board,
			Period:          lb.Period,
			Start:           lb.Start,
			End:             lb.End,
			GeneratedAt:     lb.GeneratedAt,
			SnapshotVersion: ranking.ComputeSnapshotVersion(lb),
			MyClientID:      myClientID,
			MyEntry:         myEntry,
			MyNeighbor:      myNeighbor,
			Entries:         entries,
			TotalEntries:    totalEntries,
		})
		return
	}

	if !h.rankingReady(writer) {
		return
	}
	forceRefresh := strings.EqualFold(request.URL.Query().Get("refresh"), "true")
	snap, myClientID, err := h.ranking.GetLeaderboardSnapshot(request.Context(), board, period, forceRefresh)
	if err != nil {
		h.writeRankingError(writer, err)
		return
	}
	totalEntries := len(snap.Data.Entries)
	startIdx, endIdx := sliceWindow(totalEntries)
	encodeKey := myClientID
	if startIdx != 0 || endIdx != totalEntries {
		encodeKey = myClientID + "|" + strconv.Itoa(startIdx) + ":" + strconv.Itoa(endIdx)
	}
	payload, err := snap.GetOrBuildEncoded(encodeKey, func(s *ranking.LeaderboardSnapshot) (ranking.EncodedPayload, error) {
		lb := s.Data
		entries := make([]RankingLeaderboardEntryDTO, endIdx-startIdx)
		for i := startIdx; i < endIdx; i++ {
			entries[i-startIdx] = projectRankingLeaderboardEntry(lb.Entries[i])
		}
		var myEntry *RankingLeaderboardEntryDTO
		var myNeighbor *RankingLeaderboardEntryDTO
		if idx, ok := s.ClientIndex[myClientID]; myClientID != "" && ok && idx >= 0 && idx < len(lb.Entries) {
			mine := projectRankingLeaderboardEntry(lb.Entries[idx])
			myEntry = &mine
			if idx > 0 {
				nb := projectRankingLeaderboardEntry(lb.Entries[idx-1])
				myNeighbor = &nb
			} else if len(lb.Entries) > 1 {
				nb := projectRankingLeaderboardEntry(lb.Entries[1])
				myNeighbor = &nb
			}
		}
		return encodeRankingLeaderboardPayload(RankingLeaderboardResponseDTO{
			Board:           lb.Board,
			Period:          lb.Period,
			Start:           lb.Start,
			End:             lb.End,
			GeneratedAt:     lb.GeneratedAt,
			SnapshotVersion: s.SnapshotVersion,
			MyClientID:      myClientID,
			MyEntry:         myEntry,
			MyNeighbor:      myNeighbor,
			Entries:         entries,
			TotalEntries:    len(lb.Entries),
		})
	})
	if err != nil {
		writeInternalError(writer, err)
		return
	}
	writePreEncodedJSON(writer, request, payload)
}

// @Summary Fetch one ranking avatar image
// @Description Proxy and cache one validated ranking avatar image by its catalog ID.
// @Tags Ranking
// @Produce image/webp
// @Security CookieAuth
// @Param id path string true "Positive numeric avatar ID"
// @Success 200 {file} binary "Avatar image"
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/ranking/avatars/{id} [get]
func (h *Handler) getRankingAvatarImage(writer http.ResponseWriter, request *http.Request) {
	idRaw := strings.TrimSpace(chi.URLParam(request, "id"))
	avatarID, err := strconv.ParseInt(idRaw, 10, 64)
	if err != nil || avatarID <= 0 {
		writeErrorCode(writer, http.StatusBadRequest, "invalid_parameter", "invalid avatar id")
		return
	}
	if h.cfg.IsDemoMode {
		svg := demo.RankingAvatarSVG(avatarID)
		sum := sha256.Sum256(svg)
		etag := `"` + hex.EncodeToString(sum[:8]) + `"`
		writer.Header().Set("Content-Type", "image/svg+xml")
		writer.Header().Set("Cache-Control", "public, max-age=3600")
		writer.Header().Set("ETag", etag)
		writer.Header().Set("Content-Length", strconv.Itoa(len(svg)))
		if request.Header.Get("If-None-Match") == etag {
			writer.WriteHeader(http.StatusNotModified)
			return
		}
		writer.WriteHeader(http.StatusOK)
		if request.Method != http.MethodHead {
			_, _ = writer.Write(svg)
		}
		return
	}
	if h.ranking == nil {
		writeErrorCode(writer, http.StatusServiceUnavailable, "ranking_unavailable", "ranking service is unavailable")
		return
	}
	img, err := h.ranking.GetAvatarImage(request.Context(), idRaw)
	if err != nil {
		if errors.Is(err, ranking.ErrInvalidAvatar) {
			writeErrorCode(writer, http.StatusNotFound, "not_found", "avatar not found")
			return
		}
		h.writeRankingError(writer, err)
		return
	}
	writeRankingAvatarImage(writer, request, img)
}

func writeRankingAvatarImage(writer http.ResponseWriter, request *http.Request, img ranking.AvatarImage) {
	etag := img.ETag
	if etag == "" {
		sum := sha256.Sum256(img.Data)
		etag = `"` + hex.EncodeToString(sum[:8]) + `"`
	}
	writer.Header().Set("Content-Type", img.ContentType)
	writer.Header().Set("Cache-Control", "public, max-age=3600, must-revalidate")
	writer.Header().Set("ETag", etag)
	writer.Header().Set("Content-Length", strconv.Itoa(len(img.Data)))
	if request.Header.Get("If-None-Match") == etag {
		writer.WriteHeader(http.StatusNotModified)
		return
	}
	writer.WriteHeader(http.StatusOK)
	if request.Method != http.MethodHead {
		_, _ = writer.Write(img.Data)
	}
}

// @Summary Check ranking avatar image headers
// @Description Return headers and cache validator for one validated ranking avatar image.
// @Tags Ranking
// @Produce image/webp
// @Security CookieAuth
// @Param id path string true "Positive numeric avatar ID"
// @Success 200 {string} string "OK"
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/ranking/avatars/{id} [head]
func (h *Handler) headRankingAvatarImage(writer http.ResponseWriter, request *http.Request) {
	h.getRankingAvatarImage(writer, request)
}

// @Summary Fetch a seat's GitHub avatar
// @Description Proxy and cache the GitHub avatar the ranking service names for a seat, validated as a PNG, JPEG or GIF image.
// @Tags Ranking
// @Produce image/png,image/jpeg,image/gif
// @Security CookieAuth
// @Param user_id path string true "Positive numeric GitHub user ID"
// @Param v query string false "GitHub avatar version"
// @Success 200 {file} binary "Avatar image"
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/ranking/avatars/github/{user_id} [get]
func (h *Handler) getRankingGitHubAvatar(writer http.ResponseWriter, request *http.Request) {
	ref := ranking.GitHubAvatarRef{
		UserID:  strings.TrimSpace(chi.URLParam(request, "user_id")),
		Version: strings.TrimSpace(request.URL.Query().Get("v")),
	}
	if !ref.IsValid() {
		writeErrorCode(writer, http.StatusBadRequest, "invalid_parameter", "invalid GitHub avatar reference")
		return
	}
	if h.ranking == nil {
		writeErrorCode(writer, http.StatusServiceUnavailable, "ranking_unavailable", "ranking service is unavailable")
		return
	}
	img, err := h.ranking.GetGitHubAvatar(request.Context(), ref)
	if err != nil {
		var upErr *ranking.UpstreamError
		if errors.As(err, &upErr) && upErr.StatusCode == http.StatusNotFound {
			writeErrorCode(writer, http.StatusNotFound, "not_found", "avatar not found")
			return
		}
		h.writeRankingError(writer, err)
		return
	}
	writeRankingAvatarImage(writer, request, img)
}

// @Summary Check a seat's GitHub avatar headers
// @Description Return headers and cache validator for the GitHub avatar the ranking service names for a seat.
// @Tags Ranking
// @Produce image/png,image/jpeg,image/gif
// @Security CookieAuth
// @Param user_id path string true "Positive numeric GitHub user ID"
// @Param v query string false "GitHub avatar version"
// @Success 200 {string} string "OK"
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/ranking/avatars/github/{user_id} [head]
func (h *Handler) headRankingGitHubAvatar(writer http.ResponseWriter, request *http.Request) {
	h.getRankingGitHubAvatar(writer, request)
}

// @Summary Preview anonymized UTC daily ranking snapshot
// @Description Return the exact anonymized per-model daily aggregate payload OMC prepares for the specified UTC day (today or yesterday) without uploading anything.
// @Tags Ranking
// @Produce json
// @Security CookieAuth
// @Param day query string false "UTC day selector (today|yesterday|YYYY-MM-DD)"
// @Success 200 {object} RankingPreviewResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/ranking/preview [get]
func (h *Handler) previewRankingDay(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	daySelector := strings.TrimSpace(request.URL.Query().Get("day"))
	if h.cfg.IsDemoMode {
		now := h.now().UTC()
		target := now.Format("2006-01-02")
		if strings.EqualFold(daySelector, "yesterday") {
			target = now.AddDate(0, 0, -1).Format("2006-01-02")
		}
		snap, err := h.repo.ReadRankingDailySnapshot(request.Context(), defaultInstanceID(), target)
		if err != nil {
			writeInternalError(writer, err)
			return
		}
		built, err := ranking.BuildDailyReport(snap.Models, 1)
		if err != nil {
			writeInternalError(writer, err)
			return
		}
		items := built.Payload.Items
		if items == nil {
			items = []ranking.ReportItem{}
		}
		writeJSON(writer, http.StatusOK, RankingPreviewResponseDTO{
			UTCDay:            target,
			SchemaVersion:     ranking.SchemaVersion,
			ReportingClient:   built.Payload.ReportingClient,
			Source:            snap.Source,
			IsDetailRetained:  snap.IsDetailRetained,
			PendingInboxCount: snap.PendingInboxCount,
			HasIngestGap:      snap.HasIngestGap,
			TotalRequests:     built.TotalRequests,
			TotalTokens:       built.TotalTokens,
			ModelCount:        built.ModelCount,
			DroppedModels:     built.DroppedModels,
			Items:             items,
		})
		return
	}
	if !h.rankingReady(writer) {
		return
	}
	preview, err := h.ranking.PreviewDay(request.Context(), daySelector)
	if err != nil {
		h.writeRankingError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, preview)
}

// @Summary Update CPA Usage Ranking settings
// @Description Pause or resume background daily snapshot reporting.
// @Tags Ranking
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param body body RankingUpdateSettingsRequestDTO true "Ranking settings update"
// @Success 200 {object} RankingStatusDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/ranking/settings [put]
func (h *Handler) putRankingSettings(writer http.ResponseWriter, request *http.Request) {
	if !h.rankingReady(writer) {
		return
	}
	var input RankingUpdateSettingsRequestDTO
	if err := decodeManagementJSON(writer, request, managementRankingBodyLimit, &input); err != nil {
		return
	}
	details := map[string]any{}
	if input.ReportingEnabled != nil {
		details["reporting_enabled"] = *input.ReportingEnabled
	}
	if err := h.recordAudit(request, "ranking.settings.update", "ranking", "default", "attempt", details); err != nil {
		writeAuditFailure(writer, "audit log failure; ranking settings update aborted")
		return
	}
	status, err := h.ranking.UpdateSettings(request.Context(), ranking.UpdateSettingsInput{
		ReportingEnabled: input.ReportingEnabled,
		ConfigRevision:   input.ConfigRevision,
	})
	if err != nil {
		_ = h.recordAudit(request, "ranking.settings.update", "ranking", "default", "failure", details)
		h.writeRankingError(writer, err)
		return
	}
	_ = h.recordAudit(request, "ranking.settings.update", "ranking", "default", "success", map[string]any{
		"service_url":       status.ServiceURL,
		"reporting_enabled": status.ReportingEnabled,
		"state":             status.ParticipationState,
	})
	writeJSON(writer, http.StatusOK, status)
}

// @Summary Start GitHub OAuth ranking registration
// @Description Generate or reuse the encrypted writer credential, verify live CPA server_id, and start GitHub OAuth registration with the configured Ranking service.
// @Tags Ranking
// @Produce json
// @Security CookieAuth
// @Success 200 {object} RankingStatusDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 422 {object} ErrorResponseDTO
// @Failure 429 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/ranking/register/start [post]
func (h *Handler) postRankingRegisterStart(writer http.ResponseWriter, request *http.Request) {
	if !h.rankingReady(writer) {
		return
	}
	if err := h.recordAudit(request, "ranking.register.start", "ranking", "default", "attempt", nil); err != nil {
		writeAuditFailure(writer, "audit log failure; ranking registration aborted")
		return
	}
	status, err := h.ranking.StartRegistration(request.Context())
	if err != nil {
		_ = h.recordAudit(request, "ranking.register.start", "ranking", "default", "failure", nil)
		h.writeRankingError(writer, err)
		return
	}
	_ = h.recordAudit(request, "ranking.register.start", "ranking", "default", "success", map[string]any{
		"service_url":     status.ServiceURL,
		"bound_server_id": status.BoundServerID,
	})
	writeJSON(writer, http.StatusOK, status)
}

// @Summary Complete GitHub OAuth ranking registration
// @Description Poll POST /v1/clients/register/complete for the pending registration request and activate participation once approved.
// @Tags Ranking
// @Produce json
// @Security CookieAuth
// @Success 200 {object} RankingCompleteRegistrationResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/ranking/register/complete [post]
func (h *Handler) postRankingRegisterComplete(writer http.ResponseWriter, request *http.Request) {
	if !h.rankingReady(writer) {
		return
	}
	var auditFailed bool
	var polledReqID string
	var activatedClientID string
	outcome, err := h.ranking.CompleteRegistrationWithGates(
		request.Context(),
		func(requestID string) error {
			polledReqID = requestID
			h.rankingAuditMu.Lock()
			alreadyAdmitted := requestID != "" && h.rankingAdmittedReqID == requestID
			h.rankingAuditMu.Unlock()
			if alreadyAdmitted {
				return nil
			}
			if auditErr := h.recordAudit(request, "ranking.register.complete", "ranking", "default", "attempt", nil); auditErr != nil {
				auditFailed = true
				return auditErr
			}
			h.rankingAuditMu.Lock()
			h.rankingAdmittedReqID = requestID
			h.rankingAuditMu.Unlock()
			return nil
		},
		func(res ranking.RegisterCompleteResult) error {
			activatedClientID = res.ClientID
			if auditErr := h.recordAudit(request, "ranking.register.complete", "ranking", res.ClientID, "attempt", map[string]any{
				"created":   res.Created,
				"avatar_id": res.AvatarID,
			}); auditErr != nil {
				auditFailed = true
				return auditErr
			}
			return nil
		},
	)
	if auditFailed {
		writeAuditFailure(writer, "audit log failure; ranking registration completion aborted")
		return
	}
	if err != nil {
		if activatedClientID != "" {
			_ = h.recordAudit(request, "ranking.register.complete", "ranking", activatedClientID, "failure", nil)
		}
		h.writeRankingError(writer, err)
		return
	}
	if outcome.Outcome != "pending" && polledReqID != "" {
		h.rankingAuditMu.Lock()
		if h.rankingAdmittedReqID == polledReqID {
			h.rankingAdmittedReqID = ""
		}
		h.rankingAuditMu.Unlock()
	}
	if outcome.Outcome == "completed" {
		_ = h.recordAudit(request, "ranking.register.complete", "ranking", outcome.Status.ClientID, "success", map[string]any{
			"created":   outcome.Created,
			"avatar_id": outcome.Status.AvatarID,
		})
	} else if outcome.Outcome != "pending" {
		_ = h.recordAudit(request, "ranking.register.complete", "ranking", "default", "failure", map[string]any{
			"outcome":    outcome.Outcome,
			"error_code": outcome.ErrorCode,
		})
	}
	writeJSON(writer, http.StatusOK, outcome)
}

// @Summary Cancel pending ranking registration
// @Description Clear an in-progress GitHub OAuth registration attempt locally without discarding an existing seat or preserved credential.
// @Tags Ranking
// @Produce json
// @Security CookieAuth
// @Success 200 {object} RankingStatusDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/ranking/register/pending [delete]
func (h *Handler) deleteRankingRegisterPending(writer http.ResponseWriter, request *http.Request) {
	if !h.rankingReady(writer) {
		return
	}
	if err := h.recordAudit(request, "ranking.register.cancel", "ranking", "default", "attempt", nil); err != nil {
		writeAuditFailure(writer, "audit log failure; ranking registration cancellation aborted")
		return
	}
	status, err := h.ranking.CancelPendingRegistration(request.Context())
	if err != nil {
		_ = h.recordAudit(request, "ranking.register.cancel", "ranking", "default", "failure", nil)
		h.writeRankingError(writer, err)
		return
	}
	h.rankingAuditMu.Lock()
	h.rankingAdmittedReqID = ""
	h.rankingAuditMu.Unlock()
	_ = h.recordAudit(request, "ranking.register.cancel", "ranking", "default", "success", nil)
	writeJSON(writer, http.StatusOK, status)
}

// @Summary Synchronize ranking snapshots now
// @Description Trigger an immediate serialized UTC daily snapshot upload for yesterday and today (or a targeted UTC day), optionally resolving an explicit revision conflict or regression hold.
// @Tags Ranking
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param body body RankingSyncRequestDTO false "Optional sync options"
// @Success 200 {object} RankingSyncResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 429 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/ranking/sync [post]
func (h *Handler) postRankingSync(writer http.ResponseWriter, request *http.Request) {
	if !h.rankingReady(writer) {
		return
	}
	var input RankingSyncRequestDTO
	if request.ContentLength != 0 {
		if err := decodeManagementJSON(writer, request, managementRankingBodyLimit, &input); err != nil {
			return
		}
	}
	if err := h.recordAudit(request, "ranking.sync", "ranking", "default", "attempt", map[string]any{
		"force_conflict_override": input.ForceConflictOverride,
		"target_day":              input.TargetDay,
	}); err != nil {
		writeAuditFailure(writer, "audit log failure; ranking sync aborted")
		return
	}
	result, err := h.ranking.SyncNow(request.Context(), ranking.SyncOptions{
		Manual:                true,
		ForceConflictOverride: input.ForceConflictOverride,
		TargetDay:             input.TargetDay,
	})
	if err != nil {
		_ = h.recordAudit(request, "ranking.sync", "ranking", "default", "failure", map[string]any{
			"force_conflict_override": input.ForceConflictOverride,
			"target_day":              input.TargetDay,
		})
		h.writeRankingError(writer, err)
		return
	}
	// A pass that left a day unsent did not succeed, though the request itself completed.
	outcome := "success"
	if len(result.FailedDays) > 0 {
		outcome = "failure"
	}
	_ = h.recordAudit(request, "ranking.sync", "ranking", result.Status.ClientID, outcome, map[string]any{
		"synced_days":             result.SyncedDays,
		"skipped_days":            result.SkippedDays,
		"failed_days":             result.FailedDays,
		"force_conflict_override": input.ForceConflictOverride,
	})
	writeJSON(writer, http.StatusOK, result)
}

// @Summary Withdraw from CPA Usage Ranking
// @Description Call POST /v1/clients/withdraw to remove the entire seat from all public leaderboards while preserving the local credential for optional future rejoin.
// @Tags Ranking
// @Produce json
// @Security CookieAuth
// @Success 200 {object} RankingStatusDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/ranking/withdraw [post]
func (h *Handler) postRankingWithdraw(writer http.ResponseWriter, request *http.Request) {
	if !h.rankingReady(writer) {
		return
	}
	if err := h.recordAudit(request, "ranking.withdraw", "ranking", "default", "attempt", nil); err != nil {
		writeAuditFailure(writer, "audit log failure; ranking withdrawal aborted")
		return
	}
	status, err := h.ranking.Withdraw(request.Context())
	if err != nil {
		_ = h.recordAudit(request, "ranking.withdraw", "ranking", "default", "failure", nil)
		h.writeRankingError(writer, err)
		return
	}
	_ = h.recordAudit(request, "ranking.withdraw", "ranking", status.ClientID, "success", nil)
	writeJSON(writer, http.StatusOK, status)
}

// @Summary Reset local ranking binding and credentials
// @Description Clear the locally stored encrypted writer credential, seat binding, and per-day sync cursors when paused, withdrawn, or mismatched. The deployment still determines the service URL.
// @Tags Ranking
// @Produce json
// @Security CookieAuth
// @Success 200 {object} RankingStatusDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/ranking/reset [post]
func (h *Handler) postRankingReset(writer http.ResponseWriter, request *http.Request) {
	if !h.rankingReady(writer) {
		return
	}
	if request.ContentLength != 0 {
		if err := decodeManagementJSON(writer, request, managementRankingBodyLimit, &struct{}{}); err != nil {
			return
		}
	}
	if err := h.recordAudit(request, "ranking.reset", "ranking", "default", "attempt", nil); err != nil {
		writeAuditFailure(writer, "audit log failure; ranking reset aborted")
		return
	}
	status, err := h.ranking.ResetLocal(request.Context())
	if err != nil {
		_ = h.recordAudit(request, "ranking.reset", "ranking", "default", "failure", nil)
		h.writeRankingError(writer, err)
		return
	}
	_ = h.recordAudit(request, "ranking.reset", "ranking", "default", "success", map[string]any{
		"service_url": status.ServiceURL,
	})
	writeJSON(writer, http.StatusOK, status)
}
