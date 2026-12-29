package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/release"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

// Products the updater can replace. They are the whole vocabulary of the control
// interface: a caller names a product, never a container or an image.
const (
	ProductOMC = "omc"
	ProductCPA = "cpa"
)

// Update delivery modes reported per product.
const (
	ModeContainer = "container"
	ModeNative    = "native"
)

// Whether a product can be updated from the console.
const (
	ActionAvailable   = "available"
	ActionUnavailable = "unavailable"
)

// Why a product cannot be updated from the console.
const (
	ReasonPinned                      = "pinned"
	ReasonNotLocalContainer           = "not_a_local_container"
	ReasonContainerNotFound           = "container_not_found"
	ReasonAmbiguousContainer          = "ambiguous_container"
	ReasonSignatureUnavailable        = "signature_unavailable"
	ReasonBinaryNotWritable           = "binary_not_writable"
	ReasonServiceRestartNotConfigured = "service_restart_not_configured"
	ReasonCPANotLocal                 = "cpa_not_local"
	ReasonCPAProcessNotFound          = "cpa_process_not_found"
	ReasonCPAPermissionDenied         = "cpa_permission_denied"
	ReasonManifestMissingNative       = "manifest_missing_native"
	ReasonDevBuild                    = "dev_build"
)

// Job stages. The last four are terminal.
const (
	StagePulling        = "pulling"
	StageStopping       = "stopping"
	StageStarting       = "starting"
	StageVerifying      = "verifying"
	StageDone           = "done"
	StageAlreadyCurrent = "already_current"
	StageRolledBack     = "rolled_back"
	StageFailed         = "failed"
)

// DEFAULT_CPA_REPOSITORY is the gateway image a container is recognised by when
// nothing else identifies it.
const DEFAULT_CPA_REPOSITORY = "eceasy/cli-proxy-api"

// ROLE_COMMAND is the first argument every updater container runs with; it is how one
// is told apart from the console, which runs the same image.
const ROLE_COMMAND = "updater"

// ErrBusy is returned when a job is already running.
var ErrBusy = errors.New("an update is already running")

// UnavailableError explains why a product cannot be updated.
type UnavailableError struct{ Reason string }

func (e *UnavailableError) Error() string { return "update unavailable: " + e.Reason }

// Target describes one product as the updater sees it.
type Target struct {
	Product             string `json:"product"`
	Mode                string `json:"mode,omitempty"`
	Container           string `json:"container"`
	Image               string `json:"image"`
	RunningVersion      string `json:"running_version"`
	Action              string `json:"action"`
	Reason              string `json:"reason"`
	ProxyPullSupported  *bool  `json:"proxy_pull_supported,omitempty"`
	DirectPullSupported *bool  `json:"direct_pull_supported,omitempty"`
}

// Job is one replacement, running or finished.
type Job struct {
	ID           string `json:"id"`
	Product      string `json:"product"`
	Stage        string `json:"stage"`
	Error        string `json:"error"`
	FromVersion  string `json:"from_version"`
	ToVersion    string `json:"to_version"`
	StartedAtMS  int64  `json:"started_at_ms"`
	FinishedAtMS int64  `json:"finished_at_ms"`
}

// IsFinished reports whether the job reached a terminal stage.
func (j Job) IsFinished() bool {
	switch j.Stage {
	case StageDone, StageAlreadyCurrent, StageRolledBack, StageFailed:
		return true
	}
	return false
}

// Options configures a Service.
type Options struct {
	Engine *Engine
	Logger *slog.Logger
	Timing Timing
	// PublicKey verifies release manifests; empty disables console updates of OMC.
	PublicKey string
	// SelfID is this updater's own container ID, empty when it is not containerised.
	SelfID string
	// OMCContainer and CPAContainer name the targets explicitly, skipping discovery.
	OMCContainer string
	CPAContainer string
	// LinkNetwork, when set, is a network the console container is kept attached to so
	// that it can reach this updater without sharing a Compose network with it.
	LinkNetwork string
	// ControlToken, when set, authenticates requests directly instead of inspecting a
	// local console container (for remote or CPA-only Docker updater sidecars).
	ControlToken string
	// CPAOnly restricts this Docker updater strictly to CLIProxyAPI, refusing any
	// Oh My CPA discovery or update requests even if an OMC container shares the host.
	CPAOnly bool
}

// Service resolves the deployment's containers and replaces them.
type Service struct {
	options Options
	mu      sync.Mutex
	job     *Job
	// Admission stays closed through the final Docker operation, independently
	// of whether this process or its successor publishes the outcome.
	isUpdating bool
	// A predecessor that handed over must never admit another job: the successor
	// removes it after startup recovery, and a job started in between would die
	// with the predecessor.
	hasHandedOver bool
	now           func() time.Time
	// jobs counts update jobs in flight, the updater's own replacement included, so
	// a caller can wait for one to end instead of polling for it.
	jobs sync.WaitGroup
}

// NewService builds a Service.
func NewService(options Options) *Service {
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	if options.Timing == (Timing{}) {
		options.Timing = DefaultTiming()
	}
	return &Service{options: options, now: time.Now}
}

// RestoreJob installs a finished job inherited from a predecessor. A job that was
// still running there cannot be resumed, so anything unfinished is ignored.
func (s *Service) RestoreJob(encoded string) {
	var job Job
	if json.Unmarshal([]byte(encoded), &job) != nil || !job.IsFinished() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job == nil {
		s.job = &job
	}
}

// LastJob returns the running or most recent job.
func (s *Service) LastJob() *Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job == nil {
		return nil
	}
	snapshot := *s.job
	return &snapshot
}

func (s *Service) setStage(stage string, mutate func(job *Job)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.job.Stage = stage
	if mutate != nil {
		mutate(s.job)
	}
	if s.job.IsFinished() {
		s.job.FinishedAtMS = s.now().UnixMilli()
	}
}

// Targets reports both products. A product that cannot be resolved is still listed,
// with the reason, so the console can say why it offers no update.
func (s *Service) Targets(ctx context.Context) []Target {
	products := []string{ProductOMC, ProductCPA}
	if s.options.CPAOnly {
		products = []string{ProductCPA}
	}
	targets := make([]Target, 0, len(products))
	for _, product := range products {
		target := Target{Product: product, Mode: ModeContainer, Action: ActionUnavailable}
		container, err := s.resolve(ctx, product)
		if err != nil {
			var unavailable *UnavailableError
			if errors.As(err, &unavailable) {
				target.Reason = unavailable.Reason
			} else {
				target.Reason = ReasonContainerNotFound
				s.options.Logger.Warn("could not resolve an update target", "product", product, "error", err)
			}
			targets = append(targets, target)
			continue
		}
		target.Container = container.ContainerName()
		target.Image = container.ImageReference()
		if image, err := s.options.Engine.InspectImage(ctx, container.ImageID); err == nil {
			target.RunningVersion = image.Version()
		}
		switch {
		case ParseReference(target.Image).IsPinned():
			target.Reason = ReasonPinned
		case product == ProductOMC && strings.TrimSpace(s.options.PublicKey) == "":
			target.Reason = ReasonSignatureUnavailable
		default:
			target.Action = ActionAvailable
		}
		targets = append(targets, target)
	}
	return targets
}

// MasterKey reads the console's master key from its container, to derive the control
// token from.
func (s *Service) MasterKey(ctx context.Context) (string, error) {
	container, err := s.resolve(ctx, ProductOMC)
	if err != nil {
		return "", err
	}
	return container.Env("OMCPA_MASTER_KEY"), nil
}

func (s *Service) resolve(ctx context.Context, product string) (Container, error) {
	if product == ProductCPA {
		return s.resolveCPA(ctx)
	}
	if s.options.CPAOnly {
		return Container{}, &UnavailableError{Reason: ReasonNotLocalContainer}
	}
	return s.resolveOMC(ctx)
}

func (s *Service) inspectNamed(ctx context.Context, name string) (Container, error) {
	container, err := s.options.Engine.InspectContainer(ctx, name)
	if errors.Is(err, ErrNotFound) {
		return Container{}, &UnavailableError{Reason: ReasonContainerNotFound}
	}
	return container, err
}

// running lists every running container except this updater.
func (s *Service) running(ctx context.Context) ([]Container, error) {
	summaries, err := s.options.Engine.ListContainers(ctx)
	if err != nil {
		return nil, err
	}
	containers := make([]Container, 0, len(summaries))
	for _, summary := range summaries {
		if summary.State != "running" || (s.options.SelfID != "" && strings.HasPrefix(summary.ID, s.options.SelfID)) {
			continue
		}
		container, err := s.options.Engine.InspectContainer(ctx, summary.ID)
		if err != nil {
			// A container can disappear between the list and the inspect.
			continue
		}
		containers = append(containers, container)
	}
	return containers, nil
}

func isUpdaterContainer(container Container) bool {
	command := container.Command()
	return len(command) > 0 && command[0] == ROLE_COMMAND
}

const COMPOSE_PROJECT_LABEL = "com.docker.compose.project"

// preferProject narrows candidates to one Compose project when any of them belong to
// it, so two deployments on one host do not make each other ambiguous.
func preferProject(candidates []Container, project string) []Container {
	if project == "" {
		return candidates
	}
	sameProject := make([]Container, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.Label(COMPOSE_PROJECT_LABEL) == project {
			sameProject = append(sameProject, candidate)
		}
	}
	if len(sameProject) > 0 {
		return sameProject
	}
	return candidates
}

func exactlyOne(candidates []Container) (Container, error) {
	switch len(candidates) {
	case 0:
		return Container{}, &UnavailableError{Reason: ReasonContainerNotFound}
	case 1:
		return candidates[0], nil
	default:
		return Container{}, &UnavailableError{Reason: ReasonAmbiguousContainer}
	}
}

// resolveOMC finds the console: the container running this updater's own image
// repository that is not itself an updater.
func (s *Service) resolveOMC(ctx context.Context) (Container, error) {
	if s.options.CPAOnly {
		return Container{}, &UnavailableError{Reason: ReasonNotLocalContainer}
	}
	if s.options.OMCContainer != "" {
		return s.inspectNamed(ctx, s.options.OMCContainer)
	}
	if s.options.SelfID == "" {
		return Container{}, &UnavailableError{Reason: ReasonContainerNotFound}
	}
	self, err := s.options.Engine.InspectContainer(ctx, s.options.SelfID)
	if err != nil {
		return Container{}, err
	}
	repository := CanonicalRepository(ParseReference(self.ImageReference()).Repository)
	containers, err := s.running(ctx)
	if err != nil {
		return Container{}, err
	}
	candidates := make([]Container, 0, 1)
	for _, container := range containers {
		if isUpdaterContainer(container) {
			continue
		}
		if CanonicalRepository(ParseReference(container.ImageReference()).Repository) == repository {
			candidates = append(candidates, container)
		}
	}
	return exactlyOne(preferProject(candidates, self.Label(COMPOSE_PROJECT_LABEL)))
}

// resolveCPA finds the gateway container. The console's own CPA address is the
// strongest evidence, because it names the gateway this deployment actually manages;
// the image repository is the fallback for an address that is not a container name.
func (s *Service) resolveCPA(ctx context.Context) (Container, error) {
	if s.options.CPAContainer != "" {
		return s.inspectNamed(ctx, s.options.CPAContainer)
	}
	containers, err := s.running(ctx)
	if err != nil {
		return Container{}, err
	}
	console, consoleErr := s.resolveOMC(ctx)
	if consoleErr == nil {
		host := ""
		if parsed, err := url.Parse(console.Env("OMCPA_CPA_BASE_URL")); err == nil {
			host = parsed.Hostname()
		}
		if host != "" && net.ParseIP(host) == nil {
			for _, container := range containers {
				if container.ID != console.ID && answersTo(container, host) {
					return container, nil
				}
			}
		}
	}
	candidates := make([]Container, 0, 1)
	for _, container := range containers {
		if CanonicalRepository(ParseReference(container.ImageReference()).Repository) == DEFAULT_CPA_REPOSITORY {
			candidates = append(candidates, container)
		}
	}
	project := ""
	if consoleErr == nil {
		project = console.Label(COMPOSE_PROJECT_LABEL)
	}
	container, err := exactlyOne(preferProject(candidates, project))
	var unavailable *UnavailableError
	if errors.As(err, &unavailable) && unavailable.Reason == ReasonContainerNotFound {
		// No gateway container on this daemon: CPA runs natively or on another host.
		return Container{}, &UnavailableError{Reason: ReasonNotLocalContainer}
	}
	return container, err
}

// answersTo reports whether a container is reachable under a DNS name on one of its
// networks: its own name or a network alias.
func answersTo(container Container, host string) bool {
	if container.ContainerName() == host {
		return true
	}
	for _, settings := range container.NetworkSettings.Networks {
		for _, alias := range stringList(settings["Aliases"]) {
			if alias == host {
				return true
			}
		}
	}
	return false
}

// Start admits an update and runs it in the background. Everything that can be
// refused is checked before the job exists, so an admitted job is one that will
// actually touch the daemon.
func (s *Service) Start(
	ctx context.Context,
	product string,
	manifest []byte,
	signature string,
	proxyURL string,
) (Job, error) {
	// The console sends its selected route unchanged: a proxy URL, DirectImageRoute,
	// or nothing when the daemon keeps its own configuration.
	isDirect := strings.EqualFold(strings.TrimSpace(proxyURL), DirectImageRoute)
	if isDirect {
		proxyURL = ""
	}
	// Refuse an unusable proxy before admitting a job; an opted-in route never falls back.
	if proxyURL != "" {
		if _, err := ParseImagePullProxy(proxyURL); err != nil {
			return Job{}, err
		}
	}

	if product != ProductOMC && product != ProductCPA {
		return Job{}, fmt.Errorf("unknown product %q", product)
	}
	if s.options.CPAOnly && product != ProductCPA {
		return Job{}, &UnavailableError{Reason: ReasonNotLocalContainer}
	}
	container, err := s.resolve(ctx, product)
	if err != nil {
		return Job{}, err
	}
	reference := ParseReference(container.ImageReference())
	if reference.IsPinned() {
		return Job{}, &UnavailableError{Reason: ReasonPinned}
	}
	runningVersion := ""
	if image, err := s.options.Engine.InspectImage(ctx, container.ImageID); err == nil {
		runningVersion = image.Version()
	}
	pullReference := reference.Repository + ":" + reference.EffectiveTag()
	targetVersion := ""
	if product == ProductOMC {
		verified, err := VerifyManifest(s.options.PublicKey, manifest, signature)
		if err != nil {
			return Job{}, err
		}
		if CanonicalRepository(verified.Image.Repository) != CanonicalRepository(reference.Repository) {
			return Job{}, fmt.Errorf("the release manifest is for %s, not %s", verified.Image.Repository, reference.Repository)
		}
		if release.CompareVersions(runningVersion, verified.Version).State == release.UpdateAhead {
			return Job{}, fmt.Errorf("the release manifest is for %s, older than the running %s", verified.Version, runningVersion)
		}
		// Pulling by digest is what makes the signature mean something: a tag can be
		// moved after the manifest was signed, a digest cannot.
		pullReference = reference.Repository + "@" + verified.Image.Digest
		targetVersion = verified.Version
	}

	s.mu.Lock()
	if s.isUpdating || s.hasHandedOver {
		s.mu.Unlock()
		return Job{}, ErrBusy
	}
	startedAt := s.now()
	s.job = &Job{
		ID:          fmt.Sprintf("%s-%d", product, startedAt.UnixMilli()),
		Product:     product,
		Stage:       StagePulling,
		FromVersion: runningVersion,
		ToVersion:   targetVersion,
		StartedAtMS: startedAt.UnixMilli(),
	}
	admitted := *s.job
	s.isUpdating = true
	s.mu.Unlock()

	// The request that admitted the job ends long before the job does.
	s.jobs.Add(1)
	go func() {
		defer s.jobs.Done()
		defer func() {
			s.mu.Lock()
			if !s.hasHandedOver {
				s.isUpdating = false
			}
			s.mu.Unlock()
		}()
		s.run(context.WithoutCancel(ctx), container, reference, pullReference, product, proxyURL, isDirect)
	}()
	return admitted, nil
}

// run finishes downloading and verifying an image before replacing the running container.
func (s *Service) run(
	ctx context.Context,
	container Container,
	reference Reference,
	pullReference, product, proxyURL string,
	isDirect bool,
) {
	logger := s.options.Logger.With("product", product, "container", container.ContainerName())
	fail := func(err error) {
		// Transport failures can contain proxy authentication details; redact before storing or logging.
		secrets := []string{proxyURL}
		if proxy, err := url.Parse(proxyURL); err == nil && proxy.User != nil {
			password, _ := proxy.User.Password()
			secrets = append(secrets, proxy.User.Username(), password)
		}

		message := security.RedactText(err.Error(), secrets...)
		logger.Error("update failed", "stage", StageFailed, "error", message)
		s.setStage(StageFailed, func(job *Job) { job.Error = message })
	}
	engine := s.options.Engine
	if previous, err := engine.InspectContainer(ctx, container.ContainerName()+PREVIOUS_SUFFIX); err == nil {
		canCleanPrevious := !previous.State.Running && !s.isSelf(previous.ID) && container.State.Health != nil && container.State.Health.Status == "healthy"
		if canCleanPrevious {
			_, prevSelfJoined, joinErr := s.joinedContainers(ctx, previous.ID)
			if joinErr != nil {
				fail(fmt.Errorf("discover network namespace dependents: %w", joinErr))
				return
			}
			if prevSelfJoined {
				canCleanPrevious = false
			}
		}
		if canCleanPrevious {
			if reconcileErr := s.reconcilePrevious(ctx, previous.ID, container.ContainerName()); reconcileErr != nil {
				fail(fmt.Errorf("clean up the previous replacement: %w", reconcileErr))
				return
			}
			current, inspectErr := engine.InspectContainer(ctx, container.ContainerName())
			if inspectErr != nil {
				fail(fmt.Errorf("inspect the reconciled target: %w", inspectErr))
				return
			}
			if current.ID != container.ID || !current.State.Running {
				fail(errors.New("the interrupted replacement was restored during recovery; retry the update against the restored container"))
				return
			}
		} else {
			fail(errors.New("an interrupted replacement still needs recovery; restart the updater before updating this product"))
			return
		}
	} else if !errors.Is(err, ErrNotFound) {
		fail(fmt.Errorf("inspect the previous replacement: %w", err))
		return
	}
	// Discover before stopping the owner: an incomplete discovery must leave the
	// deployment untouched, and rollback starts a new sandbox that also needs rebinding.
	joined, selfJoined, err := s.joinedContainers(ctx, container.ID)
	if err != nil {
		fail(fmt.Errorf("discover network namespace dependents: %w", err))
		return
	}

	// A proxy download returns a local image ID: importing a tar does not create RepoDigests.
	imageSource := pullReference
	if proxyURL != "" {
		// Standalone updaters have a private link network; borrow the console's proxy network for the download.
		var network string
		network, err = s.connectProxyNetwork(ctx, proxyURL)
		if err == nil {
			imageSource, err = engine.PullImageThroughProxy(ctx, pullReference, proxyURL)
		}

		if network != "" {
			cleanupContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			cleanupErr := engine.DisconnectNetwork(cleanupContext, network, s.options.SelfID)
			cancel()
			if cleanupErr != nil {
				err = errors.Join(err, fmt.Errorf("detach the temporary proxy network: %w", cleanupErr))
			}
		}
	} else if isDirect {
		imageSource, err = engine.PullImageDirect(ctx, pullReference)
	} else {
		err = engine.PullImage(ctx, pullReference)
	}

	if err != nil {
		fail(err)
		return
	}

	if reference.Digest == "" && (proxyURL != "" || isDirect || strings.Contains(pullReference, "@")) {
		// Point the container's own tag at the verified image, so a later
		// `docker compose up` sees the image it expects and leaves the container alone.
		if err := engine.TagImage(ctx, imageSource, reference.Repository, reference.EffectiveTag()); err != nil {
			fail(err)
			return
		}
	}
	pulled, err := engine.InspectImage(ctx, imageSource)
	if err != nil {
		fail(err)
		return
	}
	if pulled.ID == container.ImageID {
		logger.Info("the container already runs the newest image")
		s.setStage(StageAlreadyCurrent, func(job *Job) { job.ToVersion = pulled.Version() })
		return
	}
	hasJoined := len(joined) > 0 || selfJoined
	updateErr := replaceContainerPlanned(ctx, engine, s.options.Timing, container.ID, pulled.ID, replacementOptions{shouldKeepPrevious: hasJoined}, func(stage string) { s.setStage(stage, nil) })
	owner, err := engine.InspectContainer(ctx, container.ContainerName())
	if err != nil {
		fail(errors.Join(updateErr, fmt.Errorf("inspect the namespace owner: %w", err)))
		return
	}
	if !owner.State.Running {
		fail(errors.Join(updateErr, errors.New("the namespace owner is not running")))
		return
	}
	var recoveryErr error
	if updateErr != nil && owner.ImageID == container.ImageID {
		// Even a failed rename restarts the owner and replaces its sandbox. The
		// actual running owner, not the error category, decides what can recover.
		if tagErr := engine.TagImage(ctx, container.ImageID, reference.Repository, reference.EffectiveTag()); tagErr != nil {
			recoveryErr = fmt.Errorf("restore the previous image tag: %w", tagErr)
		}
	}
	for _, dependent := range orderJoined(joined) {
		if err := rejoinContainer(ctx, engine, s.options.Timing, dependent.ID, owner.ID); err != nil {
			recoveryErr = errors.Join(recoveryErr, fmt.Errorf("rejoin %s to %s: %w", dependent.ContainerName(), owner.ContainerName(), err))
		}
	}
	if hasJoined && !selfJoined && recoveryErr == nil && owner.ID != container.ID {
		recoveryErr = engine.RemoveContainer(ctx, container.ID)
	}
	stage := StageDone
	if recoveryErr != nil || (updateErr != nil && !errors.Is(updateErr, errRolledBack)) {
		stage = StageFailed
	} else if updateErr != nil {
		stage = StageRolledBack
	}
	jobErr := errors.Join(updateErr, recoveryErr)
	finished := s.LastJob()
	finished.Stage = stage
	finished.FinishedAtMS = s.now().UnixMilli()
	if owner.ImageID == container.ImageID {
		finished.ToVersion = finished.FromVersion
	} else {
		finished.ToVersion = pulled.Version()
	}
	if jobErr != nil {
		finished.Error = jobErr.Error()
	}
	switch {
	case selfJoined:
		imageID := ""
		if product == ProductOMC && owner.ImageID == pulled.ID {
			imageID = pulled.ID
		}
		if err := s.rejoinSelf(ctx, owner.ID, imageID, finished); err != nil {
			jobErr = errors.Join(jobErr, fmt.Errorf("the updater could not rejoin the replacement's network namespace: %w", err))
			finished.Stage = StageFailed
			finished.Error = jobErr.Error()
			if owner.ID != container.ID {
				// A successor that cannot start in the replacement sandbox must not
				// leave the running updater attached to a stopped owner. Put the
				// previous container back first; the running updater can then be
				// restarted (or replaced again) from a live namespace.
				if restoreErr := s.restoreNamespaceOwner(ctx, container, owner); restoreErr != nil {
					jobErr = errors.Join(jobErr, fmt.Errorf("restore the previous namespace owner: %w", restoreErr))
				} else {
					finished.ToVersion = finished.FromVersion
					reference := ParseReference(container.ImageReference())
					if !reference.IsPinned() {
						if tagErr := engine.TagImage(ctx, container.ImageID, reference.Repository, reference.EffectiveTag()); tagErr != nil {
							jobErr = errors.Join(jobErr, fmt.Errorf("restore the previous image tag: %w", tagErr))
						}
					}
					finished.Error = jobErr.Error()
					// The first attempt may have used the verified console image. The
					// predecessor's image is the one known to work in this namespace.
					if retryErr := s.rejoinSelf(ctx, container.ID, "", finished); retryErr != nil {
						jobErr = errors.Join(jobErr, fmt.Errorf("the updater could not hand over after restoring the previous namespace: %w", retryErr))
					}
				}
				finished.Stage = StageFailed
				finished.Error = jobErr.Error()
			}
		}
	case product == ProductOMC && jobErr == nil:
		if err := s.replaceSelf(ctx, pulled.ID, finished); err != nil {
			logger.Warn("the updater could not replace itself with the new image", "error", err)
		}
	}
	// Preparing the successor's inherited outcome must not publish a terminal
	// result while handover can still fail or touch Docker state.
	s.mu.Lock()
	s.job = finished
	s.mu.Unlock()
	if jobErr != nil {
		logger.Error("update failed", "stage", finished.Stage, "error", jobErr)
	} else {
		logger.Info("update finished", "version", finished.ToVersion)
	}
}

// joinedContainers reports the running containers that share the replaced
// container's network namespace directly, refusing unsafe chained namespaces.
// The updater is listed apart because it cannot stop itself the way a dependent
// is recreated.
func (s *Service) joinedContainers(ctx context.Context, ownerID string) (joined []Container, selfJoined bool, err error) {
	summaries, err := s.options.Engine.ListContainers(ctx)
	if err != nil {
		return nil, false, err
	}
	containers := make(map[string]Container, len(summaries))
	for _, summary := range summaries {
		container, err := s.options.Engine.InspectContainer(ctx, summary.ID)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, false, err
		}
		containers[container.ID] = container
	}
	// A running container may join through a stopped intermediate. Inspect the
	// complete graph before mutation, but only recreate running direct dependents.
	for _, container := range containers {
		if !container.State.Running {
			continue
		}
		namespaceOwner := container.ID
		for depth := 0; depth <= len(containers); depth++ {
			if namespaceOwner == ownerID {
				if container.ID != ownerID && depth > 1 {
					return nil, false, fmt.Errorf("%s shares the network namespace indirectly; configure it to join the namespace owner directly before updating", container.ContainerName())
				}
				ownerMode := stringField(containers[ownerID].HostConfig, "NetworkMode")
				if container.ID != ownerID && (ownerMode == "host" || strings.HasPrefix(ownerMode, "container:")) {
					return nil, false, errors.New("the update target does not own an independent network namespace; targets with dependents must be recreated on the Docker host")
				}
				break
			}
			parent, isJoined := strings.CutPrefix(stringField(containers[namespaceOwner].HostConfig, "NetworkMode"), "container:")
			if !isJoined {
				break
			}
			namespaceOwner = parent
		}
	}
	for _, summary := range summaries {
		container, exists := containers[summary.ID]
		if !exists || !container.State.Running || stringField(container.HostConfig, "NetworkMode") != "container:"+ownerID {
			continue
		}
		if isUpdaterContainer(container) && strings.HasSuffix(container.ContainerName(), PREVIOUS_SUFFIX) {
			name := strings.TrimSuffix(container.ContainerName(), PREVIOUS_SUFFIX)
			if successor, err := s.options.Engine.InspectContainer(ctx, name); err == nil && s.isSelf(successor.ID) {
				continue
			}
		}
		if s.isSelf(container.ID) {
			selfJoined = true
		} else {
			if s.options.SelfID == "" && isUpdaterContainer(container) {
				return nil, false, errors.New("the updater cannot identify its own container")
			}
			joined = append(joined, container)
		}
	}
	return joined, selfJoined, nil
}

const (
	// COMPOSE_DEPENDS_LABEL carries a service's dependencies as
	// "service:condition:required" entries; COMPOSE_SERVICE_LABEL names the service
	// a container belongs to. Containers not built by Compose carry neither.
	COMPOSE_DEPENDS_LABEL = "com.docker.compose.depends_on"
	COMPOSE_SERVICE_LABEL = "com.docker.compose.service"
)

// orderJoined sorts namespace dependents so a container whose Compose service
// depends on another dependent's service rejoins after it: its health check may
// wait on a sibling that is itself still missing a namespace. A cycle or an
// undeclared order falls back to the listed order.
func orderJoined(dependents []Container) []Container {
	// Service names are local to a Compose project, even when multiple projects
	// share a namespace owner and use the same service names.
	type serviceKey struct{ project, name string }
	inSet := make(map[serviceKey]bool, len(dependents))
	for _, dependent := range dependents {
		if service := dependent.Label(COMPOSE_SERVICE_LABEL); service != "" {
			inSet[serviceKey{dependent.Label(COMPOSE_PROJECT_LABEL), service}] = true
		}
	}
	ordered := make([]Container, 0, len(dependents))
	done := make(map[serviceKey]bool, len(dependents))
	for pending := dependents; len(pending) > 0; {
		next := make([]Container, 0, len(pending))
		for _, dependent := range pending {
			blocked := false
			for _, edge := range strings.Split(dependent.Label(COMPOSE_DEPENDS_LABEL), ",") {
				service, _, _ := strings.Cut(edge, ":")
				key := serviceKey{dependent.Label(COMPOSE_PROJECT_LABEL), service}
				if inSet[key] && !done[key] {
					blocked = true
					break
				}
			}
			if blocked {
				next = append(next, dependent)
				continue
			}
			ordered = append(ordered, dependent)
			done[serviceKey{dependent.Label(COMPOSE_PROJECT_LABEL), dependent.Label(COMPOSE_SERVICE_LABEL)}] = true
		}
		if len(next) == len(pending) {
			return append(ordered, next...)
		}
		pending = next
	}
	return ordered
}

// replaceSelf starts a successor from the image the console was just updated to, so
// the updater never falls behind the console that calls it.
//
// A container cannot recreate itself, so it hands over instead: it gives up its name,
// starts the successor under it, and the successor removes it during Reconcile.
func (s *Service) replaceSelf(ctx context.Context, imageID string, finishedJob *Job) error {
	if s.options.SelfID == "" {
		return nil
	}
	engine := s.options.Engine
	self, err := engine.InspectContainer(ctx, s.options.SelfID)
	if err != nil {
		return err
	}
	if ParseReference(self.ImageReference()).IsPinned() {
		return nil
	}
	if imageID == self.ImageID {
		return nil
	}
	selfImage, err := engine.InspectImage(ctx, self.ImageID)
	if err != nil {
		return err
	}
	plan, err := planReplacement(self, selfImage, imageID)
	if err != nil {
		return err
	}
	return s.handoverToSuccessor(ctx, self, plan, finishedJob)
}

// rejoinSelf hands this updater's name to a successor inside the replacement's
// network namespace. Unlike replaceSelf the recreate itself is the point, not a
// newer image: it keeps the running image unless a signed console update supplies
// the verified replacement. Pinned updaters always keep their running image.
func (s *Service) rejoinSelf(ctx context.Context, ownerID, imageID string, finishedJob *Job) error {
	engine := s.options.Engine
	self, err := engine.InspectContainer(ctx, s.options.SelfID)
	if err != nil {
		return err
	}
	selfImage, err := engine.InspectImage(ctx, self.ImageID)
	if err != nil {
		return err
	}
	if imageID == "" || ParseReference(self.ImageReference()).IsPinned() {
		imageID = self.ImageID
	}
	plan, err := planReplacement(self, selfImage, imageID)
	if err != nil {
		return err
	}
	plan.payload["HostConfig"].(map[string]any)["NetworkMode"] = "container:" + ownerID
	return s.handoverToSuccessor(ctx, self, plan, finishedJob)
}

// restoreNamespaceOwner puts the previous namespace owner back after a successor
// could not start in the replacement's sandbox. The old updater may still be
// running, but a stopped owner makes that updater impossible to restart; restoring
// the owner first keeps the deployment recoverable even when the retry cannot start
// another successor. Dependents move before the old name is reused, and the
// replacement is stopped before the old owner starts so published ports do not
// collide.
func (s *Service) restoreNamespaceOwner(ctx context.Context, original, replacement Container) error {
	engine := s.options.Engine
	previousName := original.ContainerName() + PREVIOUS_SUFFIX
	previous, err := engine.InspectContainer(ctx, previousName)
	if err != nil {
		return fmt.Errorf("inspect the previous namespace owner: %w", err)
	}
	if previous.ID != original.ID {
		return fmt.Errorf("the previous namespace owner is %s, not %s", previous.ID, original.ID)
	}
	dependents, selfJoined, err := s.joinedContainers(ctx, replacement.ID)
	if err != nil {
		return fmt.Errorf("discover the replacement's namespace dependents: %w", err)
	}
	if selfJoined {
		return errors.New("the updater is still attached to the replacement namespace")
	}
	if replacement.State.Running {
		if err := engine.StopContainer(ctx, replacement.ID, s.options.Timing.StopGrace); err != nil {
			return fmt.Errorf("stop the replacement namespace owner: %w", err)
		}
	}
	if !previous.State.Running {
		if err := engine.StartContainer(ctx, previous.ID); err != nil {
			return fmt.Errorf("start the previous namespace owner: %w", err)
		}
	}
	var failures []error
	for _, dependent := range orderJoined(dependents) {
		if err := rejoinContainer(ctx, engine, s.options.Timing, dependent.ID, previous.ID); err != nil {
			failures = append(failures, fmt.Errorf("rejoin %s to %s: %w", dependent.ContainerName(), previous.ContainerName(), err))
		}
	}
	if len(failures) > 0 {
		return errors.Join(failures...)
	}
	if err := engine.RemoveContainer(ctx, replacement.ID); err != nil {
		return fmt.Errorf("remove the replacement namespace owner: %w", err)
	}
	if err := engine.RenameContainer(ctx, previous.ID, original.ContainerName()); err != nil {
		return fmt.Errorf("restore the previous namespace owner's name: %w", err)
	}
	running, err := engine.InspectContainer(ctx, original.ContainerName())
	if err != nil {
		return fmt.Errorf("inspect the restored namespace owner: %w", err)
	}
	if !running.State.Running {
		return errors.New("the restored namespace owner is not running")
	}
	return nil
}

// handoverToSuccessor gives this updater's name to the container described by the
// plan while the process that cannot replace itself is still running. The
// successor removes the predecessor during Reconcile.
func (s *Service) handoverToSuccessor(ctx context.Context, self Container, plan creationPlan, finishedJob *Job) error {
	engine := s.options.Engine
	name := self.ContainerName()
	environment := make([]string, 0)
	for _, entry := range envEntries(plan.payload["Env"]) {
		if !strings.HasPrefix(entry, ENV_LAST_JOB+"=") && !strings.HasPrefix(entry, ENV_SELF_CONTAINER+"=") {
			environment = append(environment, entry)
		}
	}
	// Both updaters run during handover. A shared hostname cannot distinguish them,
	// so the successor resolves the stable name it owns instead of scanning peers.
	environment = append(environment, ENV_SELF_CONTAINER+"="+name)
	if finishedJob != nil {
		encoded, err := json.Marshal(finishedJob)
		if err != nil {
			return err
		}
		environment = append(environment, ENV_LAST_JOB+"="+string(encoded))
	}
	plan.payload["Env"] = environment
	if err := engine.RenameContainer(ctx, self.ID, name+PREVIOUS_SUFFIX); err != nil {
		return err
	}
	abandon := func(cause error) error {
		_ = engine.RemoveContainer(ctx, name)
		return errors.Join(cause, engine.RenameContainer(ctx, self.ID, name))
	}
	successorID, err := engine.CreateContainer(ctx, name, plan.payload)
	if err != nil {
		return abandon(err)
	}
	for network, endpoint := range plan.extraNetworks {
		if err := engine.ConnectNetwork(ctx, network, successorID, endpoint); err != nil {
			return abandon(err)
		}
	}
	if err := engine.StartContainer(ctx, successorID); err != nil {
		return abandon(err)
	}
	successor, err := engine.InspectContainer(ctx, successorID)
	if err != nil {
		return abandon(err)
	}
	if !successor.State.Running || successor.RestartCount > 0 {
		return abandon(errors.New("the updater successor exited after starting"))
	}
	s.mu.Lock()
	s.hasHandedOver = true
	s.mu.Unlock()
	return nil
}

// sharesPredecessorNetwork distinguishes independent sandboxes from the two modes
// where a successor must release its predecessor's listener before binding its own.
func (s *Service) sharesPredecessorNetwork(ctx context.Context) (bool, error) {
	if s.options.SelfID == "" {
		return false, nil
	}
	self, err := s.options.Engine.InspectContainer(ctx, s.options.SelfID)
	if err != nil {
		return false, err
	}
	mode := stringField(self.HostConfig, "NetworkMode")
	if mode != "host" && !strings.HasPrefix(mode, "container:") {
		return false, nil
	}
	previous, err := s.options.Engine.InspectContainer(ctx, self.ContainerName()+PREVIOUS_SUFFIX)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return mode == stringField(previous.HostConfig, "NetworkMode"), nil
}

// Reconcile finishes what an interrupted run left behind: a predecessor updater is
// removed, and a target that was mid-replacement is either cleaned up or restored.
func (s *Service) Reconcile(ctx context.Context) error {
	summaries, err := s.options.Engine.ListContainers(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, summary := range summaries {
		for _, listed := range summary.Names {
			previousName := strings.TrimPrefix(listed, "/")
			if !strings.HasSuffix(previousName, PREVIOUS_SUFFIX) {
				continue
			}
			name := strings.TrimSuffix(previousName, PREVIOUS_SUFFIX)
			if err := s.reconcilePrevious(ctx, summary.ID, name); err != nil {
				failures = append(failures, fmt.Errorf("recover %s: %w", name, err))
			}
		}
	}
	return errors.Join(failures...)
}

func (s *Service) reconcilePrevious(ctx context.Context, previousID, name string) error {
	engine := s.options.Engine
	previous, err := engine.InspectContainer(ctx, previousID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	replacement, err := engine.InspectContainer(ctx, name)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	hasReplacement := err == nil && replacement.State.Running
	if s.isSelf(previousID) && hasReplacement {
		return nil
	}
	if hasReplacement && !s.isSelf(replacement.ID) {
		// A successor executing recovery is up; every other replacement must have
		// completed its health check before its rollback container can be removed.
		hasReplacement = replacement.State.Health == nil || replacement.State.Health.Status == "healthy"
	}
	joined, selfJoined, err := s.joinedContainers(ctx, previousID)
	if err != nil {
		return err
	}
	owner := replacement
	var failures []error
	if !hasReplacement {
		if replacement.ID != "" {
			more, moreSelf, err := s.joinedContainers(ctx, replacement.ID)
			if err != nil {
				return err
			}
			joined = append(joined, more...)
			selfJoined = selfJoined || moreSelf
			if err := stopAndRemoveContainer(ctx, engine, s.options.Timing, replacement.ID); err != nil {
				return err
			}
		}
		if err := engine.RenameContainer(ctx, previousID, name); err != nil {
			return err
		}
		if !s.isSelf(previousID) {
			if err := startRestoredContainer(ctx, engine, s.options.Timing, previousID); err != nil {
				return err
			}
		}
		owner = previous
		// Updater handover never moves a tag. Its reference may be shared with a
		// console that has already upgraded, so only product rollback restores it.
		if replacement.ID != "" && replacement.ImageID != previous.ImageID && !isUpdaterContainer(previous) {
			reference := ParseReference(previous.ImageReference())
			if !reference.IsPinned() {
				failures = append(failures, engine.TagImage(ctx, previous.ImageID, reference.Repository, reference.EffectiveTag()))
			}
		}
	}
	for _, dependent := range orderJoined(joined) {
		if err := rejoinContainer(ctx, engine, s.options.Timing, dependent.ID, owner.ID); err != nil {
			failures = append(failures, fmt.Errorf("rejoin %s: %w", dependent.ContainerName(), err))
		}
	}
	if selfJoined {
		// Retain the owner record until the successor can finish recovery from a
		// namespace that is still reachable. Failed siblings must not strand it.
		failures = append(failures, s.rejoinSelf(ctx, owner.ID, "", s.LastJob()))
	} else if hasReplacement && len(failures) == 0 {
		failures = append(failures, engine.RemoveContainer(ctx, previousID))
	}
	return errors.Join(failures...)
}

func (s *Service) isSelf(containerID string) bool {
	return s.options.SelfID != "" && strings.HasPrefix(containerID, s.options.SelfID)
}

// EnsureLinked attaches the console container to the link network when it is not on
// it, which happens whenever Compose recreates the console.
func (s *Service) EnsureLinked(ctx context.Context) error {
	if s.options.LinkNetwork == "" {
		return nil
	}
	console, err := s.resolveOMC(ctx)
	if err != nil {
		return err
	}
	if _, isAttached := console.NetworkSettings.Networks[s.options.LinkNetwork]; isAttached {
		return nil
	}
	return s.options.Engine.ConnectNetwork(ctx, s.options.LinkNetwork, console.ID, nil)
}

// KeepLinked re-attaches the console after every container start until the context
// ends. The event stream is re-opened after a break, with a pause so a daemon that is
// restarting is not hammered.
func (s *Service) KeepLinked(ctx context.Context, retryDelay time.Duration) {
	if s.options.LinkNetwork == "" {
		return
	}
	link := func() {
		if err := s.EnsureLinked(ctx); err != nil && ctx.Err() == nil {
			s.options.Logger.Warn("could not attach the console to the updater network", "error", err)
		}
	}
	for ctx.Err() == nil {
		link()
		err := s.options.Engine.WatchContainerStarts(ctx, func(string) { link() })
		if ctx.Err() != nil {
			return
		}
		s.options.Logger.Warn("the Docker event stream ended", "error", err)
		select {
		case <-ctx.Done():
		case <-time.After(retryDelay):
		}
	}
}
