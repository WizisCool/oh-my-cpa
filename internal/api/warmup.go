package api

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/pricing"
	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
	"github.com/oh-my-cpa/oh-my-cpa/internal/statecoord"
	"github.com/oh-my-cpa/oh-my-cpa/internal/warmup"
)

const (
	warmupBodyLimit      = 16 << 10
	warmupInstanceID     = "default"
	warmupLoopInterval   = time.Minute
	warmupModelCacheTTL  = 5 * time.Minute
	warmupRequestTimeout = 30 * time.Second
	// A failed quota read waits this long instead of repeating on the next minute tick, so a
	// provider that stays unreachable does not cost one request per credential per minute.
	warmupRefreshBackoff = 5 * time.Minute
)

var (
	errWarmupTaskNotFound       = errors.New("warmup task not found")
	errWarmupTaskBusy           = errors.New("warmup task already running")
	errWarmupTaskConflict       = errors.New("warmup task changed concurrently")
	errWarmupSlotConsumed       = errors.New("warmup slot already consumed")
	errWarmupPreDispatchRefused = errors.New("warmup pre-dispatch refused")
)

type warmupRuntime struct {
	mu          sync.Mutex
	recovered   bool
	runningTask map[string]bool
	models      map[string]warmupModelCacheEntry
	// fileModels caches one credential's model list by file name, because a catalog build
	// asks for the same credential twice: once for the account and again for the provider scan.
	fileModels map[string]warmupModelCacheEntry
	// refreshBackoff holds failed credential identities (auth_index + owner fingerprint)
	// until their next warmup quota read attempt.
	refreshBackoff map[string]time.Time
	// aliasRules caches the OAuth model aliases CPA applies: one entry per credential file, read
	// by downloading it, and the provider-wide map under globalAliasCacheKey. Both the warmup
	// catalog and every quota read ask for the provider-wide map.
	aliasRules map[string]aliasCacheEntry
	// prices is the price book as warmup reads it, so a model choice costs no query per build.
	prices *warmupPriceIndex
}

// warmupPriceIndex answers "what does one request cost" per model, which is what makes the
// cheapest warmup model a price-book fact rather than a guess about its name.
type warmupPriceIndex struct {
	// shared and per-channel rates by normalized model identity, in USD per million tokens for
	// one request's input and output together.
	shared    map[string]float64
	byChannel map[string]map[string]float64
	expiresAt time.Time
}

// globalAliasCacheKey holds the provider-wide alias map; a credential file name is never empty.
const globalAliasCacheKey = ""

type aliasCacheEntry struct {
	credential []management.OAuthModelAlias
	global     map[string][]management.OAuthModelAlias
	expiresAt  time.Time
}

type warmupModelCacheEntry struct {
	models    []string
	expiresAt time.Time
}

// warmupStateScope is the state_sync scope an open console refetches warmup state on.
const warmupStateScope = "management-warmup"

// @Summary Get quota warmup settings and tasks
// @Description Return scheduled warmup tasks, selectable accounts/models, and recent run history. With include_catalog=false the catalog holds only the task credentials' stored quota windows and the time zone, read from SQLite without asking CPA.
// @Tags Quota
// @Produce json
// @Security CookieAuth
// @Param include_catalog query bool false "Resolve every credential's models from CPA for the task editor (default true)"
// @Success 200 {object} warmup.StateView
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/quota/warmup/settings [get]
func (h *Handler) getWarmupSettings(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	includeCatalog := true
	if raw := strings.TrimSpace(request.URL.Query().Get("include_catalog")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			writeWarmupJSONError(writer, http.StatusBadRequest, "invalid_parameters")
			return
		}
		includeCatalog = parsed
	}
	var (
		state warmup.StateView
		err   error
	)
	if includeCatalog {
		state, err = h.warmupState(request.Context())
	} else {
		state, err = h.warmupSummaryState(request.Context())
	}
	if err != nil {
		h.writeWarmupError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, state)
}

// @Summary Create a quota warmup task
// @Description Persist a new scheduled warmup task and return the updated warmup state.
// @Tags Quota
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param body body warmup.TaskInput true "Warmup task configuration"
// @Success 201 {object} warmup.StateView
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/quota/warmup/tasks [post]
func (h *Handler) createWarmupTask(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	var input warmup.TaskInput
	if err := decodeManagementJSON(writer, request, warmupBodyLimit, &input); err != nil {
		return
	}
	state, err := h.saveWarmupTask(request.Context(), "", input)
	if err != nil {
		h.writeWarmupError(writer, err)
		return
	}
	writeJSON(writer, http.StatusCreated, state)
}

// @Summary Update a quota warmup task
// @Description Modify an existing scheduled warmup task by ID.
// @Tags Quota
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param id path string true "Warmup task ID"
// @Param body body warmup.TaskInput true "Warmup task configuration"
// @Success 200 {object} warmup.StateView
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/quota/warmup/tasks/{id} [put]
func (h *Handler) updateWarmupTask(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	id := strings.TrimSpace(chi.URLParam(request, "id"))
	if id == "" {
		writeWarmupJSONError(writer, http.StatusBadRequest, "invalid_parameters")
		return
	}
	var input warmup.TaskInput
	if err := decodeManagementJSON(writer, request, warmupBodyLimit, &input); err != nil {
		return
	}
	state, err := h.saveWarmupTask(request.Context(), id, input)
	if err != nil {
		h.writeWarmupError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, state)
}

// @Summary Delete a quota warmup task
// @Description Remove a scheduled warmup task by ID.
// @Tags Quota
// @Produce json
// @Security CookieAuth
// @Param id path string true "Warmup task ID"
// @Success 200 {object} warmup.StateView
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/quota/warmup/tasks/{id} [delete]
func (h *Handler) deleteWarmupTask(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	id := strings.TrimSpace(chi.URLParam(request, "id"))
	if id == "" {
		writeWarmupJSONError(writer, http.StatusBadRequest, "invalid_parameters")
		return
	}
	state, err := h.removeWarmupTask(request.Context(), id)
	if err != nil {
		h.writeWarmupError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, state)
}

// @Summary Run a quota warmup task immediately
// @Description Execute a warmup task on demand against its selected credentials and return the run summary.
// @Tags Quota
// @Produce json
// @Security CookieAuth
// @Param id path string true "Warmup task ID"
// @Success 200 {object} warmup.RunResponse
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/quota/warmup/tasks/{id}/run [post]
func (h *Handler) runWarmupTask(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	id := strings.TrimSpace(chi.URLParam(request, "id"))
	if id == "" {
		writeWarmupJSONError(writer, http.StatusBadRequest, "invalid_parameters")
		return
	}
	result, err := h.triggerWarmupTask(request.Context(), id)
	if err != nil {
		h.writeWarmupError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, result)
}

// clearWarmupRuns empties the run history; repeated task_id parameters narrow it to those tasks.
//
// @Summary Clear quota warmup run history
// @Description Delete stored warmup run records, optionally scoped to specific task_id values.
// @Tags Quota
// @Produce json
// @Security CookieAuth
// @Param task_id query []string false "Optional task IDs whose history should be cleared" collectionFormat(multi)
// @Success 200 {object} warmup.StateView
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/quota/warmup/runs [delete]
func (h *Handler) clearWarmupRuns(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	requested, namesTasks := request.URL.Query()["task_id"]
	taskIDs := make([]string, 0, len(requested))
	for _, raw := range requested {
		if id := strings.TrimSpace(raw); id != "" {
			taskIDs = append(taskIDs, id)
		}
	}
	// A request that names tasks has to name one: an empty selection would otherwise read as
	// "every task" and delete the whole history.
	if namesTasks && len(taskIDs) == 0 {
		writeWarmupJSONError(writer, http.StatusBadRequest, "invalid_parameters")
		return
	}
	state, err := h.removeWarmupRuns(request.Context(), taskIDs)
	if err != nil {
		h.writeWarmupError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, state)
}

func writeWarmupJSONError(writer http.ResponseWriter, status int, code string) {
	writeJSON(writer, status, map[string]string{
		"code":  code,
		"error": code,
	})
}

func (h *Handler) writeWarmupError(writer http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errWarmupTaskNotFound):
		writeWarmupJSONError(writer, http.StatusNotFound, "resource_not_found")
	case errors.Is(err, errWarmupTaskBusy), errors.Is(err, errWarmupTaskConflict):
		writeWarmupJSONError(writer, http.StatusConflict, "resource_conflict")
	case err != nil && (strings.HasPrefix(err.Error(), "invalid_") || strings.HasPrefix(err.Error(), "missing_")):
		writeWarmupJSONError(writer, http.StatusBadRequest, "invalid_parameters")
	default:
		writeWarmupJSONError(writer, http.StatusServiceUnavailable, "warmup_unavailable")
	}
}

func (h *Handler) warmupState(ctx context.Context) (warmup.StateView, error) {
	if h.repo == nil {
		return warmup.StateView{}, errors.New("repository unavailable")
	}
	h.recoverWarmupRunsOnce(ctx)
	var client *management.Client
	if c, err := h.capabilityClient(ctx); err == nil {
		client = c
	}
	catalog, _ := h.warmupCatalogWithFiles(ctx, client)
	return h.buildWarmupStateView(ctx, &catalog)
}

// warmupSummaryState is the state a page polls to show each credential's warmup status. It reads
// SQLite alone: a window trigger's next run needs the credential's stored quota windows, not its
// models, so the CPA credential and model sweep the task editor needs is skipped.
func (h *Handler) warmupSummaryState(ctx context.Context) (warmup.StateView, error) {
	if h.repo == nil {
		return warmup.StateView{}, errors.New("repository unavailable")
	}
	h.recoverWarmupRunsOnce(ctx)
	tasks, err := h.repo.ListWarmupTasks(ctx, warmupInstanceID)
	if err != nil {
		return warmup.StateView{}, err
	}
	catalog := h.warmupStoredCatalog(ctx, tasks)
	return h.warmupStateViewForTasks(ctx, tasks, &catalog)
}

// warmupStoredCatalog names each task's credential with its stored quota windows. Tasks with a
// stale or blank auth index are resolved against locally cached auth files or stored SQLite
// credential identities (name + provider fallback) without issuing CPA requests.
func (h *Handler) warmupStoredCatalog(ctx context.Context, tasks []warmup.Task) warmup.Catalog {
	catalog := warmup.Catalog{Providers: []warmup.CatalogProvider{}, TimeZone: h.warmupTimezoneName()}
	if len(tasks) == 0 {
		return catalog
	}
	resolver := h.newStoredWarmupTargetResolver(ctx)
	type target struct {
		provider, authIndex, name string
		file                      *management.AuthFile
	}
	targets := make([]target, 0, len(tasks))
	targetPos := make(map[string]int, len(tasks))
	indices := make([]string, 0, len(tasks))
	for _, task := range tasks {
		provider, idx, name, file := resolver.resolve(task)
		if idx == "" {
			continue
		}
		key := provider + "\x00" + idx
		if pos, exists := targetPos[key]; exists {
			if taskAccount := strings.TrimSpace(task.Account); taskAccount != "" && targets[pos].name == targets[pos].authIndex {
				targets[pos].name = taskAccount
			}
			if targets[pos].file == nil && file != nil {
				targets[pos].file = file
			}
			continue
		}
		targetPos[key] = len(targets)
		targets = append(targets, target{provider: provider, authIndex: idx, name: firstNonEmpty(name, idx), file: file})
		indices = append(indices, idx)
	}
	if len(targets) == 0 {
		return catalog
	}
	snapshots, _ := h.repo.GetLatestQuotaSnapshots(ctx, indices)
	byProvider := make(map[string][]warmup.CatalogAccount)
	providers := make([]string, 0)
	for _, entry := range targets {
		windows, snapshotAt := warmupAccountWindows(entry.provider, entry.authIndex, entry.file, snapshots)
		if _, ok := byProvider[entry.provider]; !ok {
			providers = append(providers, entry.provider)
		}
		byProvider[entry.provider] = append(byProvider[entry.provider], warmup.CatalogAccount{
			AuthIndex:  entry.authIndex,
			Name:       entry.name,
			Provider:   entry.provider,
			Models:     []string{},
			Windows:    windows,
			SnapshotAt: snapshotAt,
		})
	}
	sort.Strings(providers)
	for _, provider := range providers {
		catalog.Providers = append(catalog.Providers, warmup.CatalogProvider{Provider: provider, Accounts: byProvider[provider]})
	}
	return catalog
}

type storedWarmupTargetResolver struct {
	hasLiveFiles bool
	liveByIndex  map[string][]storedLiveAuthFile
	liveByName   map[string][]storedLiveAuthFile
	storedLoaded bool
	stored       []repository.StoredOAuthIdentity
	loadStored   func() []repository.StoredOAuthIdentity
}

type storedLiveAuthFile struct {
	authIndex string
	name      string
	provider  string
	file      management.AuthFile
}

func (h *Handler) newStoredWarmupTargetResolver(ctx context.Context) *storedWarmupTargetResolver {
	r := &storedWarmupTargetResolver{
		loadStored: func() []repository.StoredOAuthIdentity {
			if h == nil || h.repo == nil {
				return nil
			}
			items, err := h.repo.ListStoredOAuthIdentities(ctx, warmupInstanceID)
			if err != nil {
				return nil
			}
			return items
		},
	}
	if env, ok, err := statecoord.PeekTyped(h.stateCoord, func(state projectedConfigState, _ uint64) ([]management.AuthFile, error) {
		if state.AuthFilesUnavailable {
			return nil, errStateSliceUnavailable
		}
		return management.CloneAuthFiles(state.AuthFiles), nil
	}); ok && err == nil {
		r.hasLiveFiles = true
		r.liveByIndex = make(map[string][]storedLiveAuthFile, len(env.Data))
		r.liveByName = make(map[string][]storedLiveAuthFile, len(env.Data))
		for _, file := range env.Data {
			idx := strings.TrimSpace(file.AuthIndex)
			if idx == "" || file.RuntimeOnly {
				continue
			}
			provider := warmupProvider(file)
			if provider == "" {
				continue
			}
			entry := storedLiveAuthFile{
				authIndex: idx,
				name:      firstNonEmpty(strings.TrimSpace(file.Name), idx),
				provider:  provider,
				file:      file,
			}
			r.liveByIndex[idx] = append(r.liveByIndex[idx], entry)
			r.liveByName[entry.name] = append(r.liveByName[entry.name], entry)
		}
	}
	return r
}

func (r *storedWarmupTargetResolver) ensureStored() []repository.StoredOAuthIdentity {
	if !r.storedLoaded {
		r.storedLoaded = true
		if r.loadStored != nil {
			r.stored = r.loadStored()
		}
	}
	return r.stored
}

func (r *storedWarmupTargetResolver) resolve(task warmup.Task) (provider, authIndex, name string, file *management.AuthFile) {
	taskProvider := strings.ToLower(strings.TrimSpace(task.Provider))
	taskIdx := strings.TrimSpace(task.AuthIndex)
	taskAccount := strings.TrimSpace(task.Account)

	// 1. Prefer the in-memory projected CPA auth-file list when already loaded (zero CPA calls).
	if r.hasLiveFiles {
		if taskIdx != "" {
			if matches := filterLiveAuthFilesByProvider(r.liveByIndex[taskIdx], taskProvider); len(matches) == 1 {
				live := matches[0].file
				return firstNonEmpty(taskProvider, matches[0].provider), matches[0].authIndex, matches[0].name, &live
			}
		}
		if taskAccount != "" {
			if matches := filterLiveAuthFilesByProvider(r.liveByName[taskAccount], taskProvider); len(matches) == 1 {
				live := matches[0].file
				return firstNonEmpty(taskProvider, matches[0].provider), matches[0].authIndex, matches[0].name, &live
			}
		}
		// When live files are loaded and neither index nor account matches any live credential,
		// avoid attaching a deleted or ambiguous credential's snapshot.
		return taskProvider, "", taskAccount, nil
	}

	// 2. Otherwise fall back to locally persisted SQLite identities (discovered_resources, then archived_credentials).
	stored := r.ensureStored()
	if len(stored) > 0 && taskAccount != "" {
		if resolved, ok := resolveStoredOAuthIdentity(stored, taskProvider, taskIdx, taskAccount); ok {
			return firstNonEmpty(taskProvider, warmupStoredProvider(resolved)), resolved.AuthIndex, taskAccount, nil
		}
	}

	return taskProvider, taskIdx, firstNonEmpty(taskAccount, taskIdx), nil
}

func filterLiveAuthFilesByProvider(files []storedLiveAuthFile, provider string) []storedLiveAuthFile {
	if provider == "" || len(files) == 0 {
		return files
	}
	out := make([]storedLiveAuthFile, 0, len(files))
	for _, file := range files {
		if file.provider == provider {
			out = append(out, file)
		}
	}
	return out
}

func warmupStoredProvider(identity repository.StoredOAuthIdentity) string {
	for _, raw := range []string{identity.ProviderKey, identity.ProviderFamily, identity.OAuthProvider} {
		detected := quota.DetectProvider("", raw)
		if detected != "" && detected != "unknown" {
			return detected
		}
	}
	return ""
}

func storedIdentityMatchesProvider(identity repository.StoredOAuthIdentity, taskProvider string) bool {
	if taskProvider == "" {
		return true
	}
	if warmupStoredProvider(identity) == taskProvider {
		return true
	}
	return identity.ProviderKey == taskProvider || identity.ProviderFamily == taskProvider || identity.OAuthProvider == taskProvider
}

func resolveStoredOAuthIdentity(stored []repository.StoredOAuthIdentity, taskProvider, taskIdx, taskAccount string) (repository.StoredOAuthIdentity, bool) {
	// Active discovered auth-file rows store exact unmasked names.
	var discExact *repository.StoredOAuthIdentity
	var discNameMatches []repository.StoredOAuthIdentity
	for i := range stored {
		item := stored[i]
		if !item.IsDiscovered || !storedIdentityMatchesProvider(item, taskProvider) {
			continue
		}
		if taskIdx != "" && item.AuthIndex == taskIdx {
			copyItem := item
			discExact = &copyItem
		}
		if item.FileName == taskAccount {
			discNameMatches = append(discNameMatches, item)
		}
	}
	if discExact != nil {
		return *discExact, true
	}
	if len(discNameMatches) == 1 {
		return discNameMatches[0], true
	}

	// Archived OAuth identities mask email-bearing file names with AccountMaskRun. Never use a
	// lossy mask as a join key: only exact unmasked filenames can unambiguously identify a credential.
	var archMatches []repository.StoredOAuthIdentity
	var archExact *repository.StoredOAuthIdentity
	for i := range stored {
		item := stored[i]
		if item.IsDiscovered || !storedIdentityMatchesProvider(item, taskProvider) {
			continue
		}
		if taskIdx != "" && item.AuthIndex == taskIdx {
			copyItem := item
			archExact = &copyItem
		}
		if item.FileName != "" && !strings.Contains(item.FileName, security.AccountMaskRun) && item.FileName == taskAccount {
			archMatches = append(archMatches, item)
		}
	}
	if len(archMatches) > 0 {
		// ListStoredOAuthIdentities orders archived rows newest live generation first.
		candidate := archMatches[0]
		if taskIdx == "" || archExact == nil || candidate.AuthIndex == taskIdx || candidate.UpdatedAtMS > archExact.UpdatedAtMS || candidate.LiveGenerationSeq > archExact.LiveGenerationSeq {
			return candidate, true
		}
	}
	if archExact != nil {
		return *archExact, true
	}
	return repository.StoredOAuthIdentity{}, false
}

func (h *Handler) buildWarmupStateView(ctx context.Context, catalog *warmup.Catalog) (warmup.StateView, error) {
	tasks, err := h.repo.ListWarmupTasks(ctx, warmupInstanceID)
	if err != nil {
		return warmup.StateView{}, err
	}
	return h.warmupStateViewForTasks(ctx, tasks, catalog)
}

func (h *Handler) warmupStateViewForTasks(ctx context.Context, tasks []warmup.Task, catalog *warmup.Catalog) (warmup.StateView, error) {
	marksMap, err := h.repo.ListWarmupMarks(ctx, warmupInstanceID)
	if err != nil {
		return warmup.StateView{}, err
	}
	runs, err := h.repo.ListWarmupRuns(ctx, warmupInstanceID)
	if err != nil {
		return warmup.StateView{}, err
	}
	latestRuns, err := h.repo.ListLatestWarmupRuns(ctx, warmupInstanceID)
	if err != nil {
		return warmup.StateView{}, err
	}
	now := h.now().UTC()
	next := make(map[string]*string, len(tasks))
	timeline := make([]warmup.TimelineEntry, 0)

	for _, task := range tasks {
		if !task.Enabled {
			next[task.ID] = nil
			continue
		}
		account := findCatalogAccount(catalog, task)
		resolvedModel := warmup.ResolveModel(task, account)
		if resolvedModel == "" {
			resolvedModel = "Auto"
		}
		accountLabel := task.Account
		if accountLabel == "" && account != nil {
			accountLabel = account.Name
		}
		if task.Trigger.Kind == "window" {
			marks := marksMap[task.ID]
			due := warmup.CurrentWindowDue(task, account, marks, now)
			if due != nil && !slices.Contains(marks.ResetKeys, due.ResetKey) {
				at := due.At
				next[task.ID] = &at
				timeline = append(timeline, warmup.TimelineEntry{
					TaskID:   task.ID,
					TaskName: task.Name,
					At:       at,
					Account:  accountLabel,
					Model:    resolvedModel,
				})
			} else {
				next[task.ID] = nil
			}
			continue
		}
		slots := warmup.Upcoming(task.Trigger, nil, now, 3)
		if len(slots) > 0 {
			first := slots[0]
			next[task.ID] = &first
		} else {
			next[task.ID] = nil
		}
		for _, at := range slots {
			timeline = append(timeline, warmup.TimelineEntry{
				TaskID:   task.ID,
				TaskName: task.Name,
				At:       at,
				Account:  accountLabel,
				Model:    resolvedModel,
			})
		}
	}
	slices.SortFunc(timeline, func(a, b warmup.TimelineEntry) int {
		return strings.Compare(a.At, b.At)
	})
	if len(timeline) > warmup.MAX_TIMELINE {
		timeline = timeline[:warmup.MAX_TIMELINE]
	}
	return warmup.StateView{
		Tasks:      tasks,
		Runs:       runs,
		LatestRuns: latestRuns,
		Next:       next,
		Timeline:   timeline,
		Catalog:    catalog,
	}, nil
}

// normalizeWarmupTask is the task every save path validates and stores, the Agent's preview
// included: names trimmed, and a daily trigger that names no zone placed in the deployment's.
func (h *Handler) normalizeWarmupTask(input warmup.TaskInput) warmup.TaskInput {
	input.Provider = strings.ToLower(strings.TrimSpace(input.Provider))
	input.AuthIndex = strings.TrimSpace(input.AuthIndex)
	input.Account = strings.TrimSpace(input.Account)
	input.Model = strings.TrimSpace(input.Model)
	if input.Trigger.Kind == "daily" && strings.TrimSpace(input.Trigger.TimeZone) == "" {
		input.Trigger.TimeZone = h.warmupTimezoneName()
	}
	return input
}

func (h *Handler) saveWarmupTask(ctx context.Context, id string, input warmup.TaskInput) (warmup.StateView, error) {
	if h.cfg.IsDemoMode {
		return warmup.StateView{}, errors.New("demo_operation_refused")
	}
	if h.repo == nil {
		return warmup.StateView{}, errors.New("repository unavailable")
	}
	input = h.normalizeWarmupTask(input)
	if err := warmup.ValidateTaskStructure(input); err != nil {
		return warmup.StateView{}, err
	}

	var existing *warmup.Task
	isPureDisable := false
	if trimmedID := strings.TrimSpace(id); trimmedID != "" {
		var err error
		existing, err = h.repo.ReadWarmupTask(ctx, warmupInstanceID, trimmedID)
		if err != nil {
			return warmup.StateView{}, err
		}
		if existing == nil {
			return warmup.StateView{}, errWarmupTaskNotFound
		}
		// Recognize pure-disable updates before the live catalog populates
		// AuthIndex or Account, so legacy tasks stored with only Account (or a
		// display Account differing from CPA's filename) can still be disabled.
		if !input.Enabled {
			candidate := input
			if strings.TrimSpace(candidate.Account) == "" && existing.AuthIndex != "" && existing.AuthIndex == candidate.AuthIndex {
				candidate.Account = existing.Account
			}
			if warmup.IsPureTaskDisable(existing, candidate) {
				input = candidate
				isPureDisable = true
			}
		}
	}

	var client *management.Client
	if c, err := h.capabilityClient(ctx); err == nil {
		client = c
	}
	catalog, filesByIndex := h.warmupCatalogWithFiles(ctx, client)
	if !isPureDisable {
		if account := findCatalogAccount(&catalog, warmup.Task{Provider: input.Provider, AuthIndex: input.AuthIndex, Account: input.Account}); account != nil {
			if input.AuthIndex == "" {
				input.AuthIndex = account.AuthIndex
			}
			if input.Account == "" {
				input.Account = account.Name
			}
		}
		if input.Account == "" {
			input.Account = input.AuthIndex
		}
	}
	var targetFile *management.AuthFile
	if input.AuthIndex != "" {
		if f, ok := filesByIndex[input.AuthIndex]; ok {
			targetFile = &f
		}
	}
	if targetFile == nil && input.Account != "" {
		for _, candidate := range filesByIndex {
			if firstNonEmpty(strings.TrimSpace(candidate.Name), strings.TrimSpace(candidate.AuthIndex)) == input.Account &&
				(input.Provider == "" || warmupProvider(candidate) == input.Provider) {
				f := candidate
				targetFile = &f
				break
			}
		}
	}

	now := h.now().UTC()
	nowISO := warmup.FormatISO(now)
	var task warmup.Task
	action := "warmup.task.create"
	usedPureDisableExemption := false
	if existing != nil {
		if isPureDisable || warmup.IsPureTaskDisable(existing, input) {
			usedPureDisableExemption = true
		} else {
			if err := warmup.ValidateTask(input); err != nil {
				return warmup.StateView{}, err
			}
			if err := h.validateWarmupWindowTarget(ctx, client, input, targetFile); err != nil {
				return warmup.StateView{}, err
			}
		}
		task = warmup.Task{
			ID:        existing.ID,
			Name:      warmup.DefaultTaskName(input),
			Enabled:   input.Enabled,
			Provider:  input.Provider,
			AuthIndex: input.AuthIndex,
			Account:   input.Account,
			Model:     input.Model,
			Trigger:   input.Trigger,
			CreatedAt: existing.CreatedAt,
			UpdatedAt: nowISO,
		}
		action = "warmup.task.update"
	} else {
		if err := warmup.ValidateTask(input); err != nil {
			return warmup.StateView{}, err
		}
		if err := h.validateWarmupWindowTarget(ctx, client, input, targetFile); err != nil {
			return warmup.StateView{}, err
		}
		task = warmup.Task{
			ID:        newWarmupID("t", now),
			Name:      warmup.DefaultTaskName(input),
			Enabled:   input.Enabled,
			Provider:  input.Provider,
			AuthIndex: input.AuthIndex,
			Account:   input.Account,
			Model:     input.Model,
			Trigger:   input.Trigger,
			CreatedAt: nowISO,
			UpdatedAt: nowISO,
		}
	}
	auditDetail := map[string]any{
		"enabled":    task.Enabled,
		"provider":   task.Provider,
		"auth_index": task.AuthIndex,
		"model":      task.Model,
		"trigger":    task.Trigger,
	}
	if err := h.writeWarmupAuditResult(ctx, action, task.ID, "attempt", auditDetail); err != nil {
		return warmup.StateView{}, err
	}
	var beforeWrite func(persisted *warmup.Task) error
	if usedPureDisableExemption {
		beforeWrite = func(persisted *warmup.Task) error {
			if persisted == nil {
				return sql.ErrNoRows
			}
			if !warmup.IsPureTaskDisable(persisted, input) {
				return errWarmupTaskConflict
			}
			return nil
		}
	}
	reconcileMarks := h.warmupTaskMarksReconciler(&catalog, task, now)
	if err := h.repo.WriteWarmupTaskWithMarks(ctx, warmupInstanceID, task, existing != nil, now.UnixMilli(), beforeWrite, reconcileMarks); err != nil {
		_ = h.writeWarmupAuditResult(context.WithoutCancel(ctx), action, task.ID, "failure", auditDetail)
		if errors.Is(err, sql.ErrNoRows) {
			return warmup.StateView{}, errWarmupTaskNotFound
		}
		return warmup.StateView{}, err
	}
	_ = h.writeWarmupAuditResult(context.WithoutCancel(ctx), action, task.ID, "success", auditDetail)
	h.publishStateSync(warmupStateScope)
	return h.buildWarmupStateView(ctx, &catalog)
}

func sameWarmupTaskScheduleTarget(expected, actual warmup.Task) bool {
	if expected.Provider != actual.Provider || expected.AuthIndex != actual.AuthIndex || expected.Trigger != actual.Trigger {
		return false
	}
	if expected.Version != actual.Version {
		return false
	}
	// Account is only a fallback target identifier when AuthIndex is empty;
	// renaming a credential's display label must not look like a retarget.
	return expected.AuthIndex != "" || expected.Account == actual.Account
}

func (h *Handler) validateWarmupWindowTarget(ctx context.Context, client *management.Client, input warmup.TaskInput, targetFile *management.AuthFile) error {
	if input.Trigger.Kind != "window" {
		return nil
	}
	windowID := strings.TrimSpace(input.Trigger.Window)
	if strings.EqualFold(windowID, "copilot_premium") {
		return errors.New("invalid_window")
	}
	// Copilot credentials (both built-in and plugin-hosted) do not support
	// quota-window warmup tasks.
	if !isWindowWarmupEligibleFile(input.Provider, targetFile) {
		return errors.New("invalid_window_target")
	}
	authIndex := strings.TrimSpace(input.AuthIndex)
	if authIndex == "" && targetFile != nil {
		authIndex = strings.TrimSpace(targetFile.AuthIndex)
	}
	if h.repo != nil && authIndex != "" {
		if snapshots, err := h.repo.GetLatestQuotaSnapshots(ctx, []string{authIndex}); err == nil {
			if snapshot, ok := snapshots[authIndex]; ok {
				matches := false
				if targetFile != nil {
					matches = snapshotMatchesFile(*targetFile, snapshot)
				} else {
					matches = snapshot.Provider == "" || snapshot.Provider == quota.DetectProvider("", input.Provider)
				}
				if matches && snapshot.WindowsJSON != "" && snapshot.WindowsJSON != "[]" {
					var windows []quota.QuotaWindow
					if json.Unmarshal([]byte(snapshot.WindowsJSON), &windows) == nil {
						if targetFile != nil && client != nil {
							quota.RestorePluginQuotaAvailability(*targetFile, windows, quotaSnapshotPlugins(ctx, client))
						}
						for _, w := range windows {
							if strings.EqualFold(strings.TrimSpace(w.ID), windowID) && w.IsDisplayOnly {
								return errors.New("invalid_window")
							}
						}
					}
				}
			}
		}
	}
	return nil
}

func isWarmupTaskTargetChanged(existing, saved warmup.Task) bool {
	if existing.Provider != saved.Provider || existing.Trigger.Kind != saved.Trigger.Kind || existing.Trigger.Window != saved.Trigger.Window {
		return true
	}
	if existing.AuthIndex != saved.AuthIndex {
		return true
	}
	// Account is only a fallback lookup key when no stable AuthIndex identifies the credential.
	return existing.AuthIndex == "" && existing.Account != saved.Account
}

func (h *Handler) warmupTaskMarksReconciler(
	catalog *warmup.Catalog,
	saved warmup.Task,
	now time.Time,
) func(persisted *warmup.Task, current warmup.TaskMarks) (*warmup.TaskMarks, error) {
	account := findCatalogAccount(catalog, saved)
	return func(persisted *warmup.Task, current warmup.TaskMarks) (*warmup.TaskMarks, error) {
		if persisted == nil {
			if !saved.Enabled || saved.Trigger.Kind != "window" {
				return nil, nil
			}
			if marks, isChanged := warmup.ReconcileWindowMarks(saved, account, current, now); isChanged {
				return &marks, nil
			}
			return nil, nil
		}
		if isWarmupTaskTargetChanged(*persisted, saved) {
			marks := warmup.TaskMarks{}
			if saved.Enabled && saved.Trigger.Kind == "window" {
				marks, _ = warmup.ReconcileWindowMarks(saved, account, marks, now)
			}
			return &marks, nil
		}
		if !persisted.Enabled && saved.Enabled && saved.Trigger.Kind == "window" {
			current.LastReset = ""
			current.ObservedAt = ""
			current.ObservedResetsAt = ""
			current.ConfirmedReset = ""
			current.IsSlidingIdle = false
			current, _ = warmup.ReconcileWindowMarks(saved, account, current, now)
			return &current, nil
		}
		return nil, nil
	}
}

func (h *Handler) removeWarmupTask(ctx context.Context, id string) (warmup.StateView, error) {
	if h.cfg.IsDemoMode {
		return warmup.StateView{}, errors.New("demo_operation_refused")
	}
	if h.repo == nil {
		return warmup.StateView{}, errors.New("repository unavailable")
	}
	existing, err := h.repo.ReadWarmupTask(ctx, warmupInstanceID, id)
	if err != nil {
		return warmup.StateView{}, err
	}
	if existing == nil {
		return warmup.StateView{}, errWarmupTaskNotFound
	}
	// A run in flight writes its record when it ends, so its task cannot be deleted under it; the
	// claim also keeps a run from starting while the task's rows go.
	if !h.claimWarmupTask(existing.ID) {
		return warmup.StateView{}, errWarmupTaskBusy
	}
	defer h.releaseWarmupTask(existing.ID)
	if err := h.writeWarmupAudit(ctx, "warmup.task.delete", existing.ID, map[string]any{
		"provider":   existing.Provider,
		"auth_index": existing.AuthIndex,
	}); err != nil {
		return warmup.StateView{}, err
	}
	if err := h.repo.DeleteWarmupTask(ctx, warmupInstanceID, existing.ID); err != nil {
		return warmup.StateView{}, err
	}
	h.publishStateSync(warmupStateScope)
	return h.warmupState(ctx)
}

func (h *Handler) removeWarmupRuns(ctx context.Context, taskIDs []string) (warmup.StateView, error) {
	if h.cfg.IsDemoMode {
		return warmup.StateView{}, errors.New("demo_operation_refused")
	}
	if h.repo == nil {
		return warmup.StateView{}, errors.New("repository unavailable")
	}
	if err := h.writeWarmupAudit(ctx, "warmup.runs.clear", strings.Join(taskIDs, ","), map[string]any{
		"task_ids": taskIDs,
	}); err != nil {
		return warmup.StateView{}, err
	}
	if err := h.repo.ClearWarmupRuns(ctx, warmupInstanceID, taskIDs); err != nil {
		return warmup.StateView{}, err
	}
	h.publishStateSync(warmupStateScope)
	return h.warmupState(ctx)
}

func (h *Handler) triggerWarmupTask(ctx context.Context, id string) (warmup.RunResponse, error) {
	if h.cfg.IsDemoMode {
		return warmup.RunResponse{}, errors.New("demo_operation_refused")
	}
	if h.repo == nil {
		return warmup.RunResponse{}, errors.New("repository unavailable")
	}
	task, err := h.repo.ReadWarmupTask(ctx, warmupInstanceID, id)
	if err != nil {
		return warmup.RunResponse{}, err
	}
	if task == nil {
		return warmup.RunResponse{}, errWarmupTaskNotFound
	}
	if h.isWarmupTaskRunning(task.ID) {
		return warmup.RunResponse{}, errWarmupTaskBusy
	}
	if err := h.writeWarmupAudit(ctx, "warmup.task.run", task.ID, map[string]any{
		"provider":   task.Provider,
		"auth_index": task.AuthIndex,
		"model":      task.Model,
		"source":     "manual",
	}); err != nil {
		return warmup.RunResponse{}, err
	}
	var client *management.Client
	if c, err := h.capabilityClient(ctx); err == nil {
		client = c
	}
	catalog, filesByIndex := h.warmupCatalogWithFiles(ctx, client)
	run, err := h.executeTaskRun(ctx, client, &catalog, filesByIndex, *task, "manual", "", "")
	if err != nil {
		return warmup.RunResponse{}, err
	}
	state, err := h.buildWarmupStateView(ctx, &catalog)
	if err != nil {
		return warmup.RunResponse{}, err
	}
	return warmup.RunResponse{Run: run, State: state}, nil
}

func (h *Handler) executeTaskRun(
	ctx context.Context,
	client *management.Client,
	catalog *warmup.Catalog,
	filesByIndex map[string]management.AuthFile,
	task warmup.Task,
	source, due, resetKey string,
) (warmup.Run, error) {
	if !h.claimWarmupTask(task.ID) {
		return warmup.Run{}, errWarmupTaskBusy
	}
	defer h.releaseWarmupTask(task.ID)
	// The round and the console hand over a task read moments earlier. One deleted since must not
	// send, nor one switched off since on schedule, and a run that does send uses what the task
	// names now.
	current, err := h.repo.ReadWarmupTask(ctx, warmupInstanceID, task.ID)
	if err != nil {
		return warmup.Run{}, fmt.Errorf("%w: %w", errWarmupPreDispatchRefused, err)
	}
	if current == nil || (source != "manual" && !current.Enabled) {
		return warmup.Run{}, errWarmupTaskNotFound
	}
	// A scheduled run's due decision belongs to the target and trigger evaluated
	// by the round; if the task was retargeted concurrently before dispatch,
	// refuse rather than firing a stale slot against the new target.
	if source != "manual" && !sameWarmupTaskScheduleTarget(task, *current) {
		return warmup.Run{}, errWarmupPreDispatchRefused
	}
	task = *current

	// Catalog display and idle scheduler rounds share the short-TTL read cache,
	// but actual manual or scheduled dispatch verifies live CPA credential state
	// so a credential enabled directly on CPA never consumes its slot as disabled.
	if client != nil && h.readCacheTTL(1500*time.Millisecond) > 0 {
		liveResp, liveErr := client.AuthFiles(management.WithFreshAuthFiles(ctx))
		if liveErr != nil {
			if source != "manual" {
				return warmup.Run{}, fmt.Errorf("%w: %w", errWarmupPreDispatchRefused, liveErr)
			}
		} else {
			liveByIndex := make(map[string]management.AuthFile, len(liveResp.Files))
			for _, f := range liveResp.Files {
				idx := strings.TrimSpace(f.AuthIndex)
				if idx == "" || f.RuntimeOnly {
					continue
				}
				liveByIndex[idx] = f
			}
			filesByIndex = liveByIndex
		}
	}

	started := h.now().UTC()
	account := findCatalogAccount(catalog, task)
	file := warmupTaskFile(task, account, filesByIndex)
	if account != nil && file != nil && (account.Disabled != (file.Disabled || file.Unavailable) || account.Name != firstNonEmpty(strings.TrimSpace(file.Name), strings.TrimSpace(file.AuthIndex))) {
		account = nil
	}
	if source != "manual" && !isWindowWarmupEligibleTask(task, account, filesByIndex) {
		return warmup.Run{}, errWarmupPreDispatchRefused
	}
	// If a task's target credential changed after warmupCatalogForTasks filtered
	// the catalog for the round, resolve that credential on demand so Auto model
	// selection still succeeds instead of falsely recording model_unavailable.
	if account == nil && file != nil && client != nil {
		if provider := warmupProvider(*file); provider != "" {
			allFiles := make([]management.AuthFile, 0, len(filesByIndex))
			for _, f := range filesByIndex {
				allFiles = append(allFiles, f)
			}
			var snapshots map[string]repository.QuotaSnapshotRecord
			if h.repo != nil {
				snapshots, _ = h.repo.GetLatestQuotaSnapshots(ctx, []string{strings.TrimSpace(file.AuthIndex)})
			}
			resolved := h.buildWarmupCatalogAccount(ctx, client, provider, *file, allFiles, snapshots)
			account = &resolved
		}
	}
	model := warmup.ResolveModel(task, account)
	accountName := task.Account
	if accountName == "" && account != nil {
		accountName = account.Name
	}
	authIndex := task.AuthIndex
	if authIndex == "" && account != nil {
		authIndex = account.AuthIndex
	}

	run := warmup.Run{
		ID:        newWarmupID("r", started),
		TaskID:    task.ID,
		TaskName:  task.Name,
		At:        warmup.FormatISO(started),
		Outcome:   "running",
		Source:    source,
		Provider:  task.Provider,
		AuthIndex: authIndex,
		Account:   accountName,
		Model:     model,
		Due:       due,
		ResetKey:  resetKey,
	}
	if run.Model == "" {
		run.Model = "Auto"
	}
	// The recorded intent is what proves this credential was about to be consumed, so a run
	// that cannot write it must not reach CPA.
	if err := h.repo.WriteWarmupRun(ctx, warmupInstanceID, run); err != nil {
		return warmup.Run{}, fmt.Errorf("%w: %w", errWarmupPreDispatchRefused, err)
	}
	// A scheduled run starts and ends with no console request behind it, so open pages hear of
	// both; the end is told once the run's record and marks are written.
	h.publishStateSync(warmupStateScope)
	defer h.publishStateSync(warmupStateScope)

	finish := func(outcome, message string) warmup.Run {
		elapsed := h.now().UTC().Sub(started).Milliseconds()
		if elapsed < 0 {
			elapsed = 0
		}
		run.Outcome = outcome
		run.Message = message
		run.MS = &elapsed
		_ = h.repo.WriteWarmupRun(context.WithoutCancel(ctx), warmupInstanceID, run)
		return run
	}

	if client == nil {
		return finish("failed", "gateway_unavailable"), nil
	}
	if file == nil {
		return finish("failed", "credential_not_found"), nil
	}
	if file.Disabled {
		return finish("failed", "credential_disabled"), nil
	}
	if file.Unavailable {
		return finish("failed", "credential_unavailable"), nil
	}
	if model == "" {
		return finish("failed", "model_unavailable"), nil
	}

	sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), warmupRequestTimeout)
	outcome := warmup.Send(sendCtx, client.VerifyAuthFile, *file, model)
	cancel()

	completed := finish(outcome.Status, outcome.Reason)
	if task.Trigger.Kind == "window" && outcome.Status == "ok" {
		sentISO := warmup.FormatISO(h.now().UTC())
		_, _ = h.repo.UpdateWarmupMarksIfTask(context.WithoutCancel(ctx), warmupInstanceID, task.ID, h.now().UnixMilli(), func(persisted *warmup.Task, marks warmup.TaskMarks) (warmup.TaskMarks, bool, error) {
			if persisted == nil || !sameWarmupTaskScheduleTarget(task, *persisted) {
				return marks, false, nil
			}
			marks.LastSent = sentISO
			marks.IsSlidingIdle = false
			marks.ObservedAt = ""
			marks.ObservedResetsAt = ""
			marks.ConfirmedReset = ""
			return marks, true, nil
		})
	}
	return completed, nil
}

func (h *Handler) RunCredentialWarmup(ctx context.Context) error {
	h.recoverWarmupRunsOnce(ctx)
	ticker := time.NewTicker(warmupLoopInterval)
	defer ticker.Stop()
	for {
		if err := h.runCredentialWarmupRound(ctx); err != nil && h.logger != nil && !errors.Is(err, context.Canceled) {
			h.logger.Warn("credential warmup round failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (h *Handler) runCredentialWarmupRound(ctx context.Context) error {
	if h.repo == nil {
		return nil
	}
	h.recoverWarmupRunsOnce(ctx)
	tasks, err := h.repo.ListWarmupTasks(ctx, warmupInstanceID)
	if err != nil {
		return err
	}
	enabled := make([]warmup.Task, 0, len(tasks))
	for _, task := range tasks {
		if task.Enabled {
			enabled = append(enabled, task)
		}
	}
	if len(enabled) == 0 {
		return nil
	}

	client, err := h.capabilityClient(ctx)
	if err != nil {
		return err
	}
	catalog, filesByIndex := h.warmupCatalogForTasks(ctx, client, enabled)
	marksMap, err := h.repo.ListWarmupMarks(ctx, warmupInstanceID)
	if err != nil {
		return err
	}
	now := h.now().UTC()
	for _, task := range enabled {
		if task.Trigger.Kind != "window" {
			continue
		}
		account := findCatalogAccount(&catalog, task)
		if !isWindowWarmupEligibleTask(task, account, filesByIndex) {
			continue
		}
		if updated, err := h.repo.UpdateWarmupMarksIfTask(ctx, warmupInstanceID, task.ID, now.UnixMilli(), func(persisted *warmup.Task, current warmup.TaskMarks) (warmup.TaskMarks, bool, error) {
			if persisted == nil || !persisted.Enabled || !sameWarmupTaskScheduleTarget(task, *persisted) {
				return current, false, nil
			}
			reconciled, isChanged := warmup.ReconcileWindowMarks(task, account, current, now)
			return reconciled, isChanged, nil
		}); err == nil {
			marksMap[task.ID] = updated
		}
	}

	refreshedAny := false
	refreshedIndices := make(map[string]struct{})
	for _, task := range enabled {
		if task.Trigger.Kind != "window" {
			continue
		}
		account := findCatalogAccount(&catalog, task)
		if !isWindowWarmupEligibleTask(task, account, filesByIndex) {
			continue
		}
		authIndex := task.AuthIndex
		if authIndex == "" && account != nil {
			authIndex = account.AuthIndex
		}
		if authIndex == "" {
			continue
		}
		if _, already := refreshedIndices[authIndex]; already {
			continue
		}
		file, ok := filesByIndex[authIndex]
		if !ok || file.Disabled || file.Unavailable || !isWindowWarmupEligibleFile(task.Provider, &file) {
			continue
		}
		if h.warmupRefreshBackoffActive(file, now) {
			continue
		}
		if warmup.NeedsWindowQuotaRefresh(task, account, marksMap[task.ID], now) {
			refreshedIndices[authIndex] = struct{}{}
			switch h.refreshWarmupQuota(ctx, client, file) {
			case warmupQuotaRefreshed:
				h.clearWarmupRefreshBackoff(file)
				refreshedAny = true
			case warmupQuotaDeferred:
				// Provider Retry-After or per-credential read gate deferred the request without an
				// upstream failure; let the gate's own deadline govern when reading resumes.
			case warmupQuotaFailed:
				h.deferWarmupRefresh(file, now)
			}
		}
	}
	if refreshedAny {
		h.refreshWarmupCatalogSnapshots(ctx, &catalog, filesByIndex)
	}

	now = h.now().UTC()
	for _, task := range enabled {
		if h.isWarmupTaskRunning(task.ID) {
			continue
		}
		if task.Trigger.Kind == "window" {
			account := findCatalogAccount(&catalog, task)
			if !isWindowWarmupEligibleTask(task, account, filesByIndex) {
				continue
			}
			var due *warmup.WindowDueResult
			var reservedKeys []string
			var prevLastReset string
			var writtenLastReset string
			var didUpdateLastReset bool
			updatedMarks, err := h.repo.UpdateWarmupMarksIfTask(ctx, warmupInstanceID, task.ID, now.UnixMilli(), func(persisted *warmup.Task, current warmup.TaskMarks) (warmup.TaskMarks, bool, error) {
				if persisted == nil || !persisted.Enabled || !sameWarmupTaskScheduleTarget(task, *persisted) {
					return current, false, errWarmupSlotConsumed
				}
				reconciled, isChanged := warmup.ReconcileWindowMarks(task, account, current, now)
				candidate := warmup.CurrentWindowDue(task, account, reconciled, now)
				if candidate == nil || slices.Contains(reconciled.ResetKeys, candidate.ResetKey) {
					return reconciled, isChanged, errWarmupSlotConsumed
				}
				dueTime, ok := warmup.ParseISO(candidate.At)
				if !ok || dueTime.After(now) {
					return reconciled, isChanged, errWarmupSlotConsumed
				}
				due = candidate
				reservedKeys = append(reservedKeys[:0], candidate.ResetKey)
				reconciled.ResetKeys = append(reconciled.ResetKeys, candidate.ResetKey)
				if !candidate.Idle {
					if window := warmup.FindAccountWindow(account, task.Trigger.Window); window != nil && (window.UsedPercent == nil || *window.UsedPercent == 0) {
						idleKey := warmup.IdleResetKey(now)
						if !slices.Contains(reconciled.ResetKeys, idleKey) {
							reservedKeys = append(reservedKeys, idleKey)
							reconciled.ResetKeys = append(reconciled.ResetKeys, idleKey)
						}
					}
				}
				if len(reconciled.ResetKeys) > warmup.MAX_RESET_KEYS {
					reconciled.ResetKeys = reconciled.ResetKeys[len(reconciled.ResetKeys)-warmup.MAX_RESET_KEYS:]
				}
				prevLastReset = reconciled.LastReset
				didUpdateLastReset = false
				if window := warmup.FindAccountWindow(account, task.Trigger.Window); window != nil && !candidate.Idle && !reconciled.IsSlidingIdle {
					didUpdateLastReset = true
					if windowReset, ok := warmup.ParseISO(window.ResetsAt); ok && windowReset.After(now) {
						reconciled.LastReset = window.ResetsAt
					} else {
						reconciled.LastReset = ""
					}
					writtenLastReset = reconciled.LastReset
				}
				return reconciled, true, nil
			})
			if errors.Is(err, errWarmupSlotConsumed) {
				marksMap[task.ID] = updatedMarks
				continue
			}
			if err != nil || due == nil {
				continue
			}
			marksMap[task.ID] = updatedMarks
			if _, err := h.executeTaskRun(ctx, client, &catalog, filesByIndex, task, "schedule", due.At, due.ResetKey); err != nil {
				if isWarmupPreDispatchRefusal(err) {
					if rolledBack, rbErr := h.releaseReservedWarmupSlot(ctx, task, reservedKeys, prevLastReset, writtenLastReset, didUpdateLastReset, h.now().UTC().UnixMilli()); rbErr == nil {
						marksMap[task.ID] = rolledBack
					}
				}
				if err != errWarmupPreDispatchRefused && !errors.Is(err, context.Canceled) {
					h.reportSkippedWarmup(task, err)
				}
			} else if refreshedMarks, readErr := h.repo.ReadWarmupMarks(ctx, warmupInstanceID, task.ID); readErr == nil {
				marksMap[task.ID] = refreshedMarks
			}
			continue
		}

		var dueISO, source, prevLastDue string
		updatedMarks, err := h.repo.UpdateWarmupMarksIfTask(ctx, warmupInstanceID, task.ID, now.UnixMilli(), func(persisted *warmup.Task, current warmup.TaskMarks) (warmup.TaskMarks, bool, error) {
			if persisted == nil || !persisted.Enabled || !sameWarmupTaskScheduleTarget(task, *persisted) {
				return current, false, errWarmupSlotConsumed
			}
			dueTime, ok := warmup.LastDue(now, task.Trigger)
			if !ok {
				return current, false, errWarmupSlotConsumed
			}
			floorISO := maxISOString(current.LastDue, task.UpdatedAt)
			if floorTime, ok := warmup.ParseISO(floorISO); ok && !dueTime.After(floorTime) {
				return current, false, errWarmupSlotConsumed
			}
			source = "schedule"
			if now.Sub(dueTime) > warmup.CATCHUP_LAG {
				source = "catchup"
			}
			prevLastDue = current.LastDue
			dueISO = warmup.FormatISO(dueTime)
			current.LastDue = dueISO
			return current, true, nil
		})
		if err != nil {
			continue
		}
		marksMap[task.ID] = updatedMarks
		if _, err := h.executeTaskRun(ctx, client, &catalog, filesByIndex, task, source, dueISO, ""); err != nil {
			if isWarmupPreDispatchRefusal(err) {
				if rolledBack, rbErr := h.releaseReservedWarmupDueSlot(ctx, task, prevLastDue, dueISO, h.now().UTC().UnixMilli()); rbErr == nil {
					marksMap[task.ID] = rolledBack
				}
			}
			if err != errWarmupPreDispatchRefused && !errors.Is(err, context.Canceled) {
				h.reportSkippedWarmup(task, err)
			}
		}
	}
	return nil
}

// reportSkippedWarmup names a scheduled run that never left. The round has already advanced the
// task's marks by the time the run is attempted, so a discarded error would hide both the cause
// and the fact that this window or due slot was passed over.
func (h *Handler) reportSkippedWarmup(task warmup.Task, err error) {
	// A run already in flight, or a task withdrawn since the round read it, is the round's own
	// guard working, not a skipped slot.
	if errors.Is(err, errWarmupTaskBusy) || errors.Is(err, errWarmupTaskNotFound) || h.logger == nil {
		return
	}
	h.logger.Warn("warmup run was not sent", "task", task.ID, "error", err)
}

type warmupQuotaRefreshOutcome int

const (
	warmupQuotaRefreshed warmupQuotaRefreshOutcome = iota
	warmupQuotaDeferred
	warmupQuotaFailed
)

func (h *Handler) refreshWarmupQuota(ctx context.Context, client *management.Client, file management.AuthFile) warmupQuotaRefreshOutcome {
	if quota.DetectProvider(file.Type, file.Provider) == "copilot" {
		return warmupQuotaFailed
	}
	service := h.newQuotaService(client)
	prior := h.loadPriorNormalizedQuota(ctx, file)
	isMeta := quota.DetectProvider(file.Type, file.Provider) == "meta"
	// An operator-configured Meta window task needs a fresh reading after
	// reset. Its key exchange requires admission on every read, and post-read
	// side effects wait until the fail-closed outcome audit lands.
	var (
		reading       *quota.NormalizedQuota
		attemptedAtMS int64
		err           error
	)
	if isMeta {
		if err := h.auditQuotaReadWithoutRequest(ctx, file, "warmup"); err != nil {
			return warmupQuotaFailed
		}
		reading, attemptedAtMS, err = h.refreshQuotaReadingWithAttempt(ctx, service, file, prior)
		if auditErr := h.recordQuotaReadOutcomeWithoutRequest(ctx, file, "warmup", reading, err); auditErr != nil {
			return warmupQuotaFailed
		}
	} else {
		reading, err = h.refreshAutomaticQuotaReading(ctx, service, file, prior)
	}
	if err != nil || reading == nil {
		return warmupQuotaFailed
	}
	if reading.IsDeferred {
		return warmupQuotaDeferred
	}
	if isUsable, _ := quota.ReadOutcome(reading, nil); !isUsable {
		return warmupQuotaFailed
	}
	if h.commitQuotaReadAfterAudit(ctx, service, file, reading, attemptedAtMS) != nil {
		return warmupQuotaFailed
	}
	return warmupQuotaRefreshed
}

func warmupRefreshBackoffKey(file management.AuthFile) string {
	return strings.TrimSpace(file.AuthIndex) + "\x00" + headerCredentialIdentity(file)
}

func (h *Handler) warmupRefreshBackoffActive(file management.AuthFile, now time.Time) bool {
	key := warmupRefreshBackoffKey(file)
	h.warmupRuntime.mu.Lock()
	defer h.warmupRuntime.mu.Unlock()
	until, ok := h.warmupRuntime.refreshBackoff[key]
	return ok && now.Before(until)
}

// deferWarmupRefresh records a failed read; the expired entries it drops on the way keep the
// map as small as the credentials that currently fail.
func (h *Handler) deferWarmupRefresh(file management.AuthFile, now time.Time) {
	backoffKey := warmupRefreshBackoffKey(file)
	h.warmupRuntime.mu.Lock()
	defer h.warmupRuntime.mu.Unlock()
	if h.warmupRuntime.refreshBackoff == nil {
		h.warmupRuntime.refreshBackoff = make(map[string]time.Time)
	}
	for key, until := range h.warmupRuntime.refreshBackoff {
		if !now.Before(until) {
			delete(h.warmupRuntime.refreshBackoff, key)
		}
	}
	h.warmupRuntime.refreshBackoff[backoffKey] = now.Add(warmupRefreshBackoff)
}

func (h *Handler) clearWarmupRefreshBackoff(file management.AuthFile) {
	key := warmupRefreshBackoffKey(file)
	h.warmupRuntime.mu.Lock()
	defer h.warmupRuntime.mu.Unlock()
	delete(h.warmupRuntime.refreshBackoff, key)
}

func (h *Handler) warmupCatalogWithFiles(ctx context.Context, client *management.Client) (warmup.Catalog, map[string]management.AuthFile) {
	return h.warmupCatalogForTasks(ctx, client, nil)
}

// warmupCatalogForTasks builds the warmup catalog for all accounts when tasks is
// nil, or only the accounts referenced by tasks during scheduled background rounds.
func (h *Handler) warmupCatalogForTasks(ctx context.Context, client *management.Client, tasks []warmup.Task) (warmup.Catalog, map[string]management.AuthFile) {
	catalog := warmup.Catalog{
		Providers: []warmup.CatalogProvider{},
		TimeZone:  h.warmupTimezoneName(),
	}
	filesByIndex := make(map[string]management.AuthFile)
	if client == nil {
		return catalog, filesByIndex
	}
	rawFiles, err := h.readCachedAuthFiles(ctx, client)
	if err != nil {
		return catalog, filesByIndex
	}

	var (
		filterActive   = tasks != nil
		wantedIndex    map[string]struct{}
		wantedAccount  map[string]struct{}
		wantedProvider map[string]struct{}
	)
	if filterActive {
		wantedIndex = make(map[string]struct{}, len(tasks))
		wantedAccount = make(map[string]struct{}, len(tasks))
		wantedProvider = make(map[string]struct{})
		for _, task := range tasks {
			if idx := strings.TrimSpace(task.AuthIndex); idx != "" {
				wantedIndex[idx] = struct{}{}
			}
			if acc := strings.TrimSpace(task.Account); acc != "" {
				wantedAccount[acc] = struct{}{}
			}
			if strings.TrimSpace(task.AuthIndex) == "" && strings.TrimSpace(task.Account) == "" {
				if p := strings.TrimSpace(task.Provider); p != "" {
					wantedProvider[p] = struct{}{}
				}
			}
		}
	}

	type catalogTarget struct {
		file     management.AuthFile
		idx      string
		provider string
	}
	targets := make([]catalogTarget, 0, len(rawFiles))
	authIndices := make([]string, 0, len(rawFiles))
	for _, file := range rawFiles {
		idx := strings.TrimSpace(file.AuthIndex)
		if idx == "" || file.RuntimeOnly {
			continue
		}
		filesByIndex[idx] = file
		provider := warmupProvider(file)
		if provider == "" {
			continue
		}
		if filterActive {
			name := firstNonEmpty(strings.TrimSpace(file.Name), idx)
			_, byIdx := wantedIndex[idx]
			_, byAcc := wantedAccount[name]
			_, byProv := wantedProvider[provider]
			if !byIdx && !byAcc && !byProv {
				continue
			}
		}
		targets = append(targets, catalogTarget{file: file, idx: idx, provider: provider})
		authIndices = append(authIndices, idx)
	}
	snapshots, _ := h.repo.GetLatestQuotaSnapshots(ctx, authIndices)

	byProvider := map[string][]warmup.CatalogAccount{
		"codex":  {},
		"claude": {},
	}
	if len(targets) > 0 {
		// Prime shared caches once before concurrent per-account resolution so
		// cold builds do not duplicate global alias or price-book reads.
		_ = h.oauthGlobalAliasRules(ctx, client)
		_ = h.warmupPrices(ctx)

		accounts := make([]warmup.CatalogAccount, len(targets))
		workerCount := min(4, len(targets))
		if workerCount <= 1 {
			for i, target := range targets {
				accounts[i] = h.buildWarmupCatalogAccount(ctx, client, target.provider, target.file, rawFiles, snapshots)
			}
		} else {
			jobs := make(chan int, len(targets))
			for i := range targets {
				jobs <- i
			}
			close(jobs)
			var wg sync.WaitGroup
			wg.Add(workerCount)
			for range workerCount {
				go func() {
					defer wg.Done()
					for i := range jobs {
						target := targets[i]
						accounts[i] = h.buildWarmupCatalogAccount(ctx, client, target.provider, target.file, rawFiles, snapshots)
					}
				}()
			}
			wg.Wait()
		}
		for _, account := range accounts {
			byProvider[account.Provider] = append(byProvider[account.Provider], account)
		}
	}

	providerOrder := []string{"codex", "claude"}
	for p := range byProvider {
		if p != "codex" && p != "claude" {
			providerOrder = append(providerOrder, p)
		}
	}
	if len(providerOrder) > 2 {
		sort.Strings(providerOrder[2:])
	}
	for _, p := range providerOrder {
		accounts := byProvider[p]
		slices.SortFunc(accounts, func(a, b warmup.CatalogAccount) int {
			if a.Name != b.Name {
				return strings.Compare(a.Name, b.Name)
			}
			return strings.Compare(a.AuthIndex, b.AuthIndex)
		})
		catalog.Providers = append(catalog.Providers, warmup.CatalogProvider{
			Provider: p,
			Accounts: accounts,
		})
	}
	return catalog, filesByIndex
}

func (h *Handler) buildWarmupCatalogAccount(
	ctx context.Context,
	client *management.Client,
	provider string,
	file management.AuthFile,
	allFiles []management.AuthFile,
	snapshots map[string]repository.QuotaSnapshotRecord,
) warmup.CatalogAccount {
	idx := strings.TrimSpace(file.AuthIndex)
	models := h.warmupModelsForFile(ctx, client, provider, file, allFiles)
	upstream := h.warmupModelUpstreams(ctx, client, file, models)
	models = warmup.FilterWarmupModels(models, upstream)
	autoModel := h.pickWarmupAutoModel(ctx, provider, models, upstream)
	windows, snapshotAt := warmupAccountWindows(provider, idx, &file, snapshots)
	return warmup.CatalogAccount{
		AuthIndex:     idx,
		Name:          firstNonEmpty(strings.TrimSpace(file.Name), idx),
		Provider:      provider,
		OAuthProvider: strings.TrimSpace(file.OAuthProvider),
		Email:         strings.TrimSpace(file.Email),
		Status:        strings.TrimSpace(file.Status),
		Disabled:      file.Disabled || file.Unavailable,
		Models:        models,
		AutoModel:     autoModel,
		Windows:       windows,
		SnapshotAt:    snapshotAt,
	}
}

// refreshWarmupCatalogSnapshots reloads only the local SQLite quota windows for
// accounts already in catalog after a background quota refresh, avoiding a
// redundant CPA credential sweep in the same round.
func (h *Handler) refreshWarmupCatalogSnapshots(ctx context.Context, catalog *warmup.Catalog, filesByIndex map[string]management.AuthFile) {
	if catalog == nil || h.repo == nil {
		return
	}
	indices := make([]string, 0)
	for pIdx := range catalog.Providers {
		for aIdx := range catalog.Providers[pIdx].Accounts {
			if idx := catalog.Providers[pIdx].Accounts[aIdx].AuthIndex; idx != "" {
				indices = append(indices, idx)
			}
		}
	}
	if len(indices) == 0 {
		return
	}
	snapshots, err := h.repo.GetLatestQuotaSnapshots(ctx, indices)
	if err != nil {
		return
	}
	for pIdx := range catalog.Providers {
		provider := catalog.Providers[pIdx].Provider
		for aIdx := range catalog.Providers[pIdx].Accounts {
			acc := &catalog.Providers[pIdx].Accounts[aIdx]
			var filePtr *management.AuthFile
			if f, ok := filesByIndex[acc.AuthIndex]; ok {
				fileCopy := f
				filePtr = &fileCopy
			}
			acc.Windows, acc.SnapshotAt = warmupAccountWindows(provider, acc.AuthIndex, filePtr, snapshots)
		}
	}
}

// warmupTaskFile resolves the live CPA credential targeted by task, if present.
func warmupTaskFile(task warmup.Task, account *warmup.CatalogAccount, filesByIndex map[string]management.AuthFile) *management.AuthFile {
	if task.AuthIndex != "" {
		if f, ok := filesByIndex[task.AuthIndex]; ok {
			return &f
		}
	}
	if account != nil && account.AuthIndex != "" {
		if f, ok := filesByIndex[account.AuthIndex]; ok {
			return &f
		}
	}
	if task.Account != "" {
		for _, candidate := range filesByIndex {
			if firstNonEmpty(strings.TrimSpace(candidate.Name), strings.TrimSpace(candidate.AuthIndex)) == task.Account &&
				(task.Provider == "" || warmupProvider(candidate) == task.Provider) {
				f := candidate
				return &f
			}
		}
	}
	return nil
}

// isWindowWarmupEligibleFile reports whether a credential may expose or consume
// quota-window warmup schedules. Copilot credentials (both built-in and
// plugin-hosted) do not support window-triggered warmup.
func isWindowWarmupEligibleFile(provider string, file *management.AuthFile) bool {
	if quota.DetectProvider("", provider) == "copilot" {
		return false
	}
	if file != nil && quota.DetectProvider(file.Type, file.Provider) == "copilot" {
		return false
	}
	return true
}

func isWindowWarmupEligibleTask(task warmup.Task, account *warmup.CatalogAccount, filesByIndex map[string]management.AuthFile) bool {
	if task.Trigger.Kind != "window" {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(task.Trigger.Window), "copilot_premium") {
		return false
	}
	return isWindowWarmupEligibleFile(task.Provider, warmupTaskFile(task, account, filesByIndex))
}

const warmupSlotRollbackTimeout = 3 * time.Second

func isWarmupPreDispatchRefusal(err error) bool {
	return errors.Is(err, errWarmupPreDispatchRefused) ||
		errors.Is(err, errWarmupTaskNotFound) ||
		errors.Is(err, errWarmupTaskBusy)
}

// releaseReservedWarmupSlot rolls back ResetKeys reserved in the current round
// when executeTaskRun deterministically refused before writing a run or
// dispatching any request to CPA. It runs under a detached bounded context and
// checks task target ownership inside the same transaction so concurrent
// retargets or round cancellation never corrupt marks. Never called after send.
func (h *Handler) releaseReservedWarmupSlot(
	ctx context.Context,
	expectedTask warmup.Task,
	reservedKeys []string,
	prevLastReset string,
	writtenLastReset string,
	restoreLastReset bool,
	nowMS int64,
) (warmup.TaskMarks, error) {
	rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), warmupSlotRollbackTimeout)
	defer cancel()
	updated, err := h.repo.UpdateWarmupMarksIfTask(rollbackCtx, warmupInstanceID, expectedTask.ID, nowMS, func(persisted *warmup.Task, current warmup.TaskMarks) (warmup.TaskMarks, bool, error) {
		if persisted == nil || !sameWarmupTaskScheduleTarget(expectedTask, *persisted) {
			return current, false, nil
		}
		changed := false
		if len(reservedKeys) > 0 && len(current.ResetKeys) > 0 {
			filtered := make([]string, 0, len(current.ResetKeys))
			for _, key := range current.ResetKeys {
				if slices.Contains(reservedKeys, key) {
					changed = true
					continue
				}
				filtered = append(filtered, key)
			}
			current.ResetKeys = filtered
		}
		if restoreLastReset && current.LastReset == writtenLastReset && current.LastReset != prevLastReset {
			current.LastReset = prevLastReset
			changed = true
		}
		return current, changed, nil
	})
	if err != nil && h.logger != nil {
		h.logger.Warn("failed to release reserved warmup slot", "task", expectedTask.ID, "error", err.Error())
	}
	return updated, err
}

// releaseReservedWarmupDueSlot rolls back LastDue reserved for a daily/every
// schedule tick when executeTaskRun deterministically refused before writing a
// run or dispatching any request to CPA. It runs under a detached bounded
// context and verifies both target and LastDue ownership inside one transaction.
func (h *Handler) releaseReservedWarmupDueSlot(
	ctx context.Context,
	expectedTask warmup.Task,
	prevLastDue string,
	writtenLastDue string,
	nowMS int64,
) (warmup.TaskMarks, error) {
	rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), warmupSlotRollbackTimeout)
	defer cancel()
	updated, err := h.repo.UpdateWarmupMarksIfTask(rollbackCtx, warmupInstanceID, expectedTask.ID, nowMS, func(persisted *warmup.Task, current warmup.TaskMarks) (warmup.TaskMarks, bool, error) {
		if persisted == nil || !sameWarmupTaskScheduleTarget(expectedTask, *persisted) {
			return current, false, nil
		}
		if current.LastDue != writtenLastDue || current.LastDue == prevLastDue {
			return current, false, nil
		}
		current.LastDue = prevLastDue
		return current, true, nil
	})
	if err != nil && h.logger != nil {
		h.logger.Warn("failed to release reserved warmup due slot", "task", expectedTask.ID, "error", err.Error())
	}
	return updated, err
}

func warmupAccountWindows(provider, authIndex string, file *management.AuthFile, snapshots map[string]repository.QuotaSnapshotRecord) ([]warmup.QuotaWindow, string) {
	if !isWindowWarmupEligibleFile(provider, file) {
		return []warmup.QuotaWindow{}, ""
	}
	snapshot, hasSnapshot := snapshots[authIndex]
	if hasSnapshot {
		if file != nil {
			if !snapshotMatchesFile(*file, snapshot) {
				hasSnapshot = false
			}
		} else if snapProvider := strings.TrimSpace(snapshot.Provider); snapProvider != "" && provider != "" && snapProvider != provider {
			hasSnapshot = false
		}
	}
	windows := make([]warmup.QuotaWindow, 0)
	snapshotAt := ""
	if hasSnapshot {
		q := normalizedQuotaFromSnapshot(authIndex, snapshot)
		if q.ObservedAtMS > 0 {
			snapshotAt = warmup.FormatISO(time.UnixMilli(q.ObservedAtMS).UTC())
		}
		seenIDs := make(map[string]bool, len(q.Windows))
		for _, w := range q.Windows {
			if w.IsDisplayOnly {
				continue
			}
			resetsAt := formatOptionalEpochISO(w.ResetAtMS)
			periodHours := 0.0
			if w.PeriodHours != nil && *w.PeriodHours > 0 {
				periodHours = *w.PeriodHours
			}
			windows = append(windows, warmup.QuotaWindow{
				ID:          w.ID,
				Label:       firstNonEmpty(w.Label, w.ID),
				UsedPercent: w.UsedPercent,
				ResetsAt:    resetsAt,
				PeriodHours: periodHours,
			})
			seenIDs[w.ID] = true
		}
		if q.WarmupEvidence != nil {
			if !seenIDs["five_hour"] && (q.WarmupEvidence.FiveHour.State == "idle" || q.WarmupEvidence.FiveHour.ResetAtMS != nil) {
				windows = append([]warmup.QuotaWindow{{
					ID:          "five_hour",
					Label:       "5h",
					UsedPercent: q.WarmupEvidence.FiveHour.UsedPercent,
					ResetsAt:    formatOptionalEpochISO(q.WarmupEvidence.FiveHour.ResetAtMS),
					PeriodHours: 5,
				}}, windows...)
			}
			if !seenIDs["seven_day"] && !seenIDs["weekly"] && (q.WarmupEvidence.Weekly.State == "idle" || q.WarmupEvidence.Weekly.ResetAtMS != nil) {
				wid := "seven_day"
				if provider == "codex" {
					wid = "weekly"
				}
				windows = append(windows, warmup.QuotaWindow{
					ID:          wid,
					Label:       "7d",
					UsedPercent: q.WarmupEvidence.Weekly.UsedPercent,
					ResetsAt:    formatOptionalEpochISO(q.WarmupEvidence.Weekly.ResetAtMS),
					PeriodHours: 168,
				})
			}
		}
	}
	if len(windows) == 0 && (provider == "claude" || provider == "codex") {
		wid := "seven_day"
		if provider == "codex" {
			wid = "weekly"
		}
		windows = []warmup.QuotaWindow{
			{ID: "five_hour", Label: "5h", PeriodHours: 5},
			{ID: wid, Label: "7d", PeriodHours: 168},
		}
	}
	return windows, snapshotAt
}

func formatOptionalEpochISO(epochMS *int64) string {
	if epochMS == nil || *epochMS <= 0 {
		return ""
	}
	return warmup.FormatISO(time.UnixMilli(*epochMS).UTC())
}

func findCatalogAccount(catalog *warmup.Catalog, task warmup.Task) *warmup.CatalogAccount {
	if catalog == nil {
		return nil
	}
	for pIdx := range catalog.Providers {
		p := &catalog.Providers[pIdx]
		if task.Provider != "" && p.Provider != task.Provider {
			continue
		}
		for aIdx := range p.Accounts {
			acc := &p.Accounts[aIdx]
			if task.AuthIndex != "" && acc.AuthIndex == task.AuthIndex {
				return acc
			}
		}
		for aIdx := range p.Accounts {
			acc := &p.Accounts[aIdx]
			if task.Account != "" && acc.Name == task.Account {
				return acc
			}
		}
	}
	return nil
}

func warmupProvider(file management.AuthFile) string {
	provider := quota.DetectProvider(file.Type, file.Provider)
	if provider == "unknown" {
		return ""
	}
	return provider
}

func (h *Handler) warmupModelsForFile(ctx context.Context, client *management.Client, provider string, file management.AuthFile, allFiles []management.AuthFile) []string {
	candidates := modelIDs(file.Models)
	if len(candidates) == 0 {
		candidates = h.warmupAuthFileModels(ctx, client, file)
	}
	if len(candidates) == 0 {
		candidates = h.warmupModelsForProvider(ctx, client, provider, allFiles)
	}
	filtered := make([]string, 0, len(candidates))
	seen := make(map[string]bool, len(candidates))
	for _, m := range candidates {
		m = strings.TrimSpace(m)
		if m == "" || seen[m] {
			continue
		}
		seen[m] = true
		filtered = append(filtered, m)
	}
	sort.Strings(filtered)
	return filtered
}

// warmupModelUpstreams maps each call point the credential lists to the upstream model CPA
// resolves it to, applying the credential's own aliases before its provider's as CPA does. A
// rule source that cannot be read leaves its call points mapped to themselves.
func (h *Handler) warmupModelUpstreams(ctx context.Context, client *management.Client, file management.AuthFile, models []string) map[string]string {
	if client == nil || len(models) == 0 {
		return nil
	}
	global := h.cachedAliasRules(globalAliasCacheKey, func() (aliasCacheEntry, error) {
		aliases, err := client.OAuthModelAliases(ctx)
		return aliasCacheEntry{global: aliases}, err
	})
	var credential aliasCacheEntry
	if name := strings.TrimSpace(file.Name); name != "" && !file.RuntimeOnly {
		if file.HasVersionWatermark() {
			if rules, err := client.CredentialModelAliasesForFile(ctx, file); err == nil {
				credential = aliasCacheEntry{credential: rules}
			}
		} else {
			credential = h.cachedAliasRules(name, func() (aliasCacheEntry, error) {
				rules, err := client.CredentialModelAliasesForFile(ctx, file)
				return aliasCacheEntry{credential: rules}, err
			})
		}
	}
	rules := append(slices.Clone(credential.credential), global.global[management.ModelAliasFamily(file)]...)
	if len(rules) == 0 {
		return nil
	}
	upstream := make(map[string]string, len(models))
	for _, callPoint := range models {
		if target := management.ResolveOAuthModelAlias(callPoint, rules); target != callPoint {
			upstream[callPoint] = target
		}
	}
	return upstream
}

// cachedAliasRules serves one alias source from the cache, reading it when stale. A failed read
// is not cached, so the next catalog build retries it.
func (h *Handler) cachedAliasRules(key string, read func() (aliasCacheEntry, error)) aliasCacheEntry {
	now := h.now()
	h.warmupRuntime.mu.Lock()
	if cached, ok := h.warmupRuntime.aliasRules[key]; ok && now.Before(cached.expiresAt) {
		h.warmupRuntime.mu.Unlock()
		return cached
	}
	h.warmupRuntime.mu.Unlock()

	entry, err := read()
	if err != nil {
		return aliasCacheEntry{}
	}
	entry.expiresAt = now.Add(warmupModelCacheTTL)
	h.warmupRuntime.mu.Lock()
	if h.warmupRuntime.aliasRules == nil {
		h.warmupRuntime.aliasRules = make(map[string]aliasCacheEntry)
	}
	h.warmupRuntime.aliasRules[key] = entry
	h.warmupRuntime.mu.Unlock()
	return entry
}

// warmupPrices reads the price book for a warmup model choice. A rate is the two ends of one
// request per million tokens: the warmup prompt is tiny and the answer shorter, so their sum
// orders models the way the bill does. A channel's own row wins over the shared book, as it does
// on the price page. An unreadable book prices nothing, which is never zero.
func (h *Handler) warmupPrices(ctx context.Context) *warmupPriceIndex {
	if h.pricing == nil {
		return nil
	}
	now := h.now()
	h.warmupRuntime.mu.Lock()
	cached := h.warmupRuntime.prices
	h.warmupRuntime.mu.Unlock()
	if cached != nil && now.Before(cached.expiresAt) {
		return cached
	}
	rows, err := h.pricing.ListPrices(ctx)
	if err != nil {
		return nil
	}
	index := &warmupPriceIndex{
		shared:    make(map[string]float64, len(rows)),
		byChannel: make(map[string]map[string]float64),
		expiresAt: now.Add(warmupModelCacheTTL),
	}
	for _, row := range rows {
		recordWarmupRate(index.shared, row)
	}
	// Channel overrides refine the book rather than replace it, so a failed read leaves the
	// shared rates in place.
	if h.repo != nil {
		if overrides, err := h.repo.ListChannelModelPrices(ctx); err == nil {
			for _, row := range overrides {
				channel := strings.ToLower(strings.TrimSpace(row.Channel))
				if channel == "" {
					continue
				}
				if index.byChannel[channel] == nil {
					index.byChannel[channel] = make(map[string]float64)
				}
				recordWarmupRate(index.byChannel[channel], row)
			}
		}
	}
	h.warmupRuntime.mu.Lock()
	h.warmupRuntime.prices = index
	h.warmupRuntime.mu.Unlock()
	return index
}

func recordWarmupRate(book map[string]float64, row pricing.ModelPrice) {
	key := pricing.NormalizeModelKey(pricing.StripProviderPrefix(row.Model))
	if key == "" {
		return
	}
	// One model can be priced twice; the cheaper statement is the one to compare against.
	rate := row.PromptPricePer1M + row.CompletionPer1M
	if existing, ok := book[key]; ok && existing <= rate {
		return
	}
	book[key] = rate
}

// rate is the price of calling a model on a provider's channel, preferring that channel's own row.
func (index *warmupPriceIndex) rate(provider, reached string) (float64, bool) {
	if index == nil {
		return 0, false
	}
	key := pricing.NormalizeModelKey(pricing.StripProviderPrefix(reached))
	if key == "" {
		return 0, false
	}
	if book := index.byChannel[strings.ToLower(strings.TrimSpace(provider))]; book != nil {
		if rate, ok := book[key]; ok {
			return rate, true
		}
	}
	rate, ok := index.shared[key]
	return rate, ok
}

// pickWarmupAutoModel answers Auto with the cheapest model the price book prices. A zero rate is
// skipped rather than preferred: a free model is one that never runs the metered request which
// starts a window, so warming up on it would not open the window at all. The light name ranking
// answers when the book prices none of the call points, and still orders models priced the same,
// so the answer stays deterministic.
func (h *Handler) pickWarmupAutoModel(ctx context.Context, provider string, models []string, upstream map[string]string) string {
	index := h.warmupPrices(ctx)
	cheapest, cheapestRate := "", 0.0
	for _, model := range warmup.SortModelsForAuto(models, upstream) {
		rate, ok := index.rate(provider, warmup.Reached(model, upstream))
		if !ok || rate <= 0 {
			continue
		}
		if cheapest == "" || rate < cheapestRate {
			cheapest, cheapestRate = model, rate
		}
	}
	if cheapest != "" {
		return cheapest
	}
	return warmup.PickAutoModel(models, upstream)
}

// warmupAuthFileModels returns the models CPA reports for one credential.
// Watermarked credentials reuse management's shared per-gateway cache directly;
// unwatermarked entries fall back to warmup's local 5-minute TTL cache.
// A failed read is not cached, so the next tick retries it.
func (h *Handler) warmupAuthFileModels(ctx context.Context, client *management.Client, file management.AuthFile) []string {
	name := strings.TrimSpace(file.Name)
	if client == nil || name == "" {
		return nil
	}
	if file.HasVersionWatermark() {
		listed, err := client.AuthFileModelsForFile(ctx, file)
		if err != nil {
			return nil
		}
		return modelIDs(listed)
	}
	now := h.now()
	h.warmupRuntime.mu.Lock()
	if cached, ok := h.warmupRuntime.fileModels[name]; ok && now.Before(cached.expiresAt) {
		models := slices.Clone(cached.models)
		h.warmupRuntime.mu.Unlock()
		return models
	}
	h.warmupRuntime.mu.Unlock()

	listed, err := client.AuthFileModelsForFile(ctx, file)
	if err != nil {
		return nil
	}
	models := modelIDs(listed)
	h.warmupRuntime.mu.Lock()
	if h.warmupRuntime.fileModels == nil {
		h.warmupRuntime.fileModels = make(map[string]warmupModelCacheEntry)
	}
	h.warmupRuntime.fileModels[name] = warmupModelCacheEntry{models: slices.Clone(models), expiresAt: now.Add(warmupModelCacheTTL)}
	h.warmupRuntime.mu.Unlock()
	return models
}

func (h *Handler) warmupModelsForProvider(ctx context.Context, client *management.Client, provider string, files []management.AuthFile) []string {
	now := h.now()
	h.warmupRuntime.mu.Lock()
	if h.warmupRuntime.models == nil {
		h.warmupRuntime.models = make(map[string]warmupModelCacheEntry)
	}
	if cached, ok := h.warmupRuntime.models[provider]; ok && now.Before(cached.expiresAt) {
		out := slices.Clone(cached.models)
		h.warmupRuntime.mu.Unlock()
		return out
	}
	h.warmupRuntime.mu.Unlock()

	seen := make(map[string]bool)
	models := make([]string, 0)
	add := func(ids []string) {
		for _, id := range ids {
			id = strings.TrimSpace(id)
			if id != "" && !seen[id] {
				seen[id] = true
				models = append(models, id)
			}
		}
	}
	for _, f := range files {
		if warmupProvider(f) == provider {
			add(modelIDs(f.Models))
			if len(f.Models) == 0 {
				add(h.warmupAuthFileModels(ctx, client, f))
			}
		}
	}
	if len(models) == 0 && client != nil {
		if defs, _, err := client.OAuthChannelModelDefinitions(ctx, provider); err == nil {
			add(modelIDs(defs))
		}
	}
	sort.Strings(models)
	if len(models) > 0 {
		h.warmupRuntime.mu.Lock()
		h.warmupRuntime.models[provider] = warmupModelCacheEntry{models: slices.Clone(models), expiresAt: now.Add(warmupModelCacheTTL)}
		h.warmupRuntime.mu.Unlock()
	}
	return models
}

func modelIDs(models []management.AuthModel) []string {
	out := make([]string, 0, len(models))
	for _, m := range models {
		if id := strings.TrimSpace(m.ID); id != "" {
			out = append(out, id)
		}
	}
	return out
}

func (h *Handler) warmupTimezoneName() string {
	if h.repo != nil && h.repo.Timezone() != nil && h.repo.Timezone().Location() != nil {
		if tz := strings.TrimSpace(h.repo.Timezone().Location().String()); tz != "" && warmup.ValidTimeZone(tz) {
			return tz
		}
	}
	return "UTC"
}

func (h *Handler) claimWarmupTask(taskID string) bool {
	h.warmupRuntime.mu.Lock()
	defer h.warmupRuntime.mu.Unlock()
	if h.warmupRuntime.runningTask == nil {
		h.warmupRuntime.runningTask = make(map[string]bool)
	}
	if h.warmupRuntime.runningTask[taskID] {
		return false
	}
	h.warmupRuntime.runningTask[taskID] = true
	return true
}

func (h *Handler) releaseWarmupTask(taskID string) {
	h.warmupRuntime.mu.Lock()
	defer h.warmupRuntime.mu.Unlock()
	delete(h.warmupRuntime.runningTask, taskID)
}

func (h *Handler) isWarmupTaskRunning(taskID string) bool {
	h.warmupRuntime.mu.Lock()
	defer h.warmupRuntime.mu.Unlock()
	return h.warmupRuntime.runningTask[taskID]
}

func (h *Handler) recoverWarmupRunsOnce(ctx context.Context) {
	h.warmupRuntime.mu.Lock()
	if h.warmupRuntime.recovered {
		h.warmupRuntime.mu.Unlock()
		return
	}
	h.warmupRuntime.recovered = true
	h.warmupRuntime.mu.Unlock()
	if h.repo != nil {
		_ = h.repo.RecoverWarmupRuns(ctx, warmupInstanceID)
	}
}

func (h *Handler) writeWarmupAudit(ctx context.Context, action, target string, detail map[string]any) error {
	return h.writeWarmupAuditResult(ctx, action, target, "success", detail)
}

func (h *Handler) writeWarmupAuditResult(ctx context.Context, action, target, result string, detail map[string]any) error {
	if h.repo == nil {
		return nil
	}
	_, err := h.repo.RecordAuditEvent(ctx, repository.AuditEvent{
		OccurredAtMS: h.now().UTC().UnixMilli(),
		Action:       action,
		TargetType:   "warmup",
		TargetID:     target,
		Result:       result,
		Details:      detail,
	})
	return err
}

func newWarmupID(prefix string, now time.Time) string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + strconv.FormatInt(now.UnixMilli(), 36) + "_" + hex.EncodeToString(b[:])
}

func maxISOString(a, b string) string {
	ta, oka := warmup.ParseISO(a)
	tb, okb := warmup.ParseISO(b)
	switch {
	case oka && okb:
		if ta.After(tb) {
			return a
		}
		return b
	case oka:
		return a
	case okb:
		return b
	default:
		return ""
	}
}
