package updater

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const localDockerNegativeCacheTTL = 15 * time.Second

// localDockerCPABackend allows a non-containerised host OMC process (native installs
// and `pnpm dev`) to auto-discover and upgrade a local Docker CLIProxyAPI container
// matching OMCPA_CPA_BASE_URL (or explicit OMCPA_UPDATER_CPA_CONTAINER) when no
// native CLIProxyAPI binary is listening on that address.
//
// Containerised consoles never construct or enable this backend: they stay socket-free
// and delegate all Docker operations to the isolated updater sidecar.
type localDockerCPABackend struct {
	logger             *slog.Logger
	timing             Timing
	explicitEndpoint   string
	explicitContainer  string
	cpaBaseURL         string
	observedCPAVersion func(ctx context.Context) string
	now                func() time.Time

	mu            sync.Mutex
	engine        *Engine
	dialFailedAt  time.Time
	service       *Service
	containerName string
}

func newLocalDockerCPABackend(options NativeOptions, now func() time.Time) *localDockerCPABackend {
	if now == nil {
		now = time.Now
	}
	return &localDockerCPABackend{
		logger:             options.Logger,
		timing:             options.Timing,
		explicitEndpoint:   strings.TrimSpace(options.LocalDockerEndpoint),
		explicitContainer:  strings.TrimSpace(options.CPAContainerName),
		cpaBaseURL:         strings.TrimSpace(options.CPABaseURL),
		observedCPAVersion: options.ObservedCPAVersion,
		now:                now,
	}
}

func (b *localDockerCPABackend) ensureEngine(ctx context.Context, forceRetry bool) (*Engine, error) {
	b.mu.Lock()
	if b.engine != nil {
		engine := b.engine
		b.mu.Unlock()
		return engine, nil
	}
	if !forceRetry && !b.dialFailedAt.IsZero() && b.now().Sub(b.dialFailedAt) < localDockerNegativeCacheTTL {
		b.mu.Unlock()
		return nil, ErrUnreachable
	}
	b.mu.Unlock()

	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	var engine *Engine
	var err error
	if b.explicitEndpoint != "" {
		engine, err = NewEngine(probeCtx, b.explicitEndpoint)
	} else {
		engine, err = ConnectLocalEngine(probeCtx)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err != nil {
		b.dialFailedAt = b.now()
		return nil, err
	}
	b.engine = engine
	b.dialFailedAt = time.Time{}
	return engine, nil
}

func (b *localDockerCPABackend) resetEngine(failed *Engine) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.engine == failed {
		b.engine = nil
		b.dialFailedAt = b.now()
	}
}

func (b *localDockerCPABackend) ResolveTarget(ctx context.Context, isDockerListener bool, containerListenerPID int) (Target, bool) {
	engine, err := b.ensureEngine(ctx, false)
	if err != nil {
		if errors.Is(err, os.ErrPermission) && (isDockerListener || b.explicitContainer != "") {
			return Target{
				Product: ProductCPA,
				Mode:    ModeContainer,
				Action:  ActionUnavailable,
				Reason:  ReasonCPAPermissionDenied,
			}, true
		}
		if b.explicitContainer != "" {
			return Target{
				Product: ProductCPA,
				Mode:    ModeContainer,
				Action:  ActionUnavailable,
				Reason:  ReasonContainerNotFound,
			}, true
		}
		return Target{}, false
	}

	container, resolveErr := b.resolveContainer(ctx, engine, containerListenerPID)
	if resolveErr != nil {
		var unavailable *UnavailableError
		if errors.As(resolveErr, &unavailable) {
			if unavailable.Reason == ReasonNotLocalContainer && b.explicitContainer == "" {
				return Target{}, false
			}
			return Target{
				Product: ProductCPA,
				Mode:    ModeContainer,
				Action:  ActionUnavailable,
				Reason:  unavailable.Reason,
			}, true
		}
		// Transport error against the daemon: reset the cached engine so a restarted daemon recovers.
		b.resetEngine(engine)
		if b.explicitContainer != "" {
			return Target{
				Product: ProductCPA,
				Mode:    ModeContainer,
				Action:  ActionUnavailable,
				Reason:  ReasonContainerNotFound,
			}, true
		}
		return Target{}, false
	}

	target := Target{
		Product:   ProductCPA,
		Mode:      ModeContainer,
		Container: container.ContainerName(),
		Image:     container.ImageReference(),
		Action:    ActionUnavailable,
	}
	if image, imgErr := engine.InspectImage(ctx, container.ImageID); imgErr == nil {
		target.RunningVersion = image.Version()
	}
	if target.RunningVersion == "" && b.observedCPAVersion != nil {
		target.RunningVersion = strings.TrimSpace(b.observedCPAVersion(ctx))
	}
	if ParseReference(target.Image).IsPinned() {
		target.Reason = ReasonPinned
		return target, true
	}
	target.Action = ActionAvailable
	return target, true
}

func (b *localDockerCPABackend) Start(ctx context.Context, proxyURL string, containerListenerPID int) (Job, error) {
	engine, err := b.ensureEngine(ctx, true)
	if err != nil {
		return Job{}, &UnavailableError{Reason: ReasonContainerNotFound}
	}
	container, err := b.resolveContainer(ctx, engine, containerListenerPID)
	if err != nil {
		var unavailable *UnavailableError
		if !errors.As(err, &unavailable) {
			b.resetEngine(engine)
		}
		return Job{}, err
	}
	name := container.ContainerName()

	b.mu.Lock()
	if b.service != nil {
		if job := b.service.LastJob(); job != nil && !job.IsFinished() {
			b.mu.Unlock()
			return Job{}, ErrBusy
		}
	}
	if b.service == nil || b.containerName != name || b.service.options.Engine != engine {
		b.service = NewService(Options{
			Engine:       engine,
			Logger:       b.logger,
			Timing:       b.timing,
			CPAContainer: name,
		})
		b.containerName = name
	}
	svc := b.service
	b.mu.Unlock()

	return svc.Start(ctx, ProductCPA, nil, "", proxyURL)
}

func (b *localDockerCPABackend) LastJob() *Job {
	b.mu.Lock()
	svc := b.service
	b.mu.Unlock()
	if svc == nil {
		return nil
	}
	return svc.LastJob()
}

func (b *localDockerCPABackend) IsBusy() bool {
	job := b.LastJob()
	return job != nil && !job.IsFinished()
}

func (b *localDockerCPABackend) Wait() {
	b.mu.Lock()
	svc := b.service
	b.mu.Unlock()
	if svc != nil {
		svc.jobs.Wait()
	}
}

func (b *localDockerCPABackend) resolveContainer(ctx context.Context, engine *Engine, containerListenerPID int) (Container, error) {
	if b.explicitContainer != "" {
		container, err := engine.InspectContainer(ctx, b.explicitContainer)
		if errors.Is(err, ErrNotFound) || (err == nil && !container.State.Running) {
			return Container{}, &UnavailableError{Reason: ReasonContainerNotFound}
		}
		return container, err
	}

	parsed, err := url.Parse(b.cpaBaseURL)
	if err != nil || strings.TrimSpace(parsed.Hostname()) == "" {
		return Container{}, &UnavailableError{Reason: ReasonNotLocalContainer}
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	port, isLocal := isLoopbackOrLocalCPAURL(b.cpaBaseURL)

	summaries, err := engine.ListContainers(ctx)
	if err != nil {
		return Container{}, err
	}
	running := make([]Container, 0, len(summaries))
	for _, summary := range summaries {
		if summary.State != "running" {
			continue
		}
		container, inspectErr := engine.InspectContainer(ctx, summary.ID)
		if inspectErr != nil || !container.State.Running || isUpdaterContainer(container) {
			continue
		}
		running = append(running, container)
	}

	// Pass 1: Match by exact published host port when OMCPA_CPA_BASE_URL points at this host.
	// Automatic discovery requires positive CPA container identity so a reverse proxy or
	// unrelated service sharing the port is never replaced as CPA.
	if isLocal && port > 0 {
		portStr := strconv.Itoa(port)
		portMatches := make([]Container, 0, 1)
		hostNetPIDMatches := make([]Container, 0, 1)
		for _, container := range running {
			if !isCPAContainerIdentity(container) {
				continue
			}
			if containerPublishesPort(container, host, portStr) {
				portMatches = append(portMatches, container)
			} else if containerListenerPID > 0 && stringField(container.HostConfig, "NetworkMode") == "host" && container.State.Pid == containerListenerPID {
				hostNetPIDMatches = append(hostNetPIDMatches, container)
			}
		}
		if len(portMatches) == 1 {
			return portMatches[0], nil
		}
		if len(portMatches) > 1 {
			return Container{}, &UnavailableError{Reason: ReasonAmbiguousContainer}
		}
		if len(hostNetPIDMatches) == 1 {
			return hostNetPIDMatches[0], nil
		}
		if len(hostNetPIDMatches) > 1 {
			return Container{}, &UnavailableError{Reason: ReasonAmbiguousContainer}
		}
		return Container{}, &UnavailableError{Reason: ReasonNotLocalContainer}
	}

	// Pass 2: Match by container bridge IP when OMCPA_CPA_BASE_URL addresses a local container IP directly.
	if ip := net.ParseIP(host); ip != nil && !ip.IsLoopback() {
		ipMatches := make([]Container, 0, 1)
		for _, container := range running {
			if isCPAContainerIdentity(container) && containerHasIP(container, ip) {
				ipMatches = append(ipMatches, container)
			}
		}
		if len(ipMatches) == 1 {
			return ipMatches[0], nil
		}
		if len(ipMatches) > 1 {
			return Container{}, &UnavailableError{Reason: ReasonAmbiguousContainer}
		}
	}

	return Container{}, &UnavailableError{Reason: ReasonNotLocalContainer}
}

// isCPAContainerIdentity confirms a candidate container actually runs CLIProxyAPI
// before automatic port/IP discovery accepts it as ProductCPA.
func isCPAContainerIdentity(container Container) bool {
	ref := ParseReference(container.ImageReference())
	repo := CanonicalRepository(ref.Repository)
	if repo == DEFAULT_CPA_REPOSITORY || strings.Contains(repo, "cli-proxy-api") || strings.Contains(repo, "cliproxyapi") {
		return true
	}
	for _, entry := range stringList(container.Config["Entrypoint"]) {
		if looksLikeCPABinary(entry) {
			return true
		}
	}
	for _, entry := range container.Command() {
		if looksLikeCPABinary(entry) {
			return true
		}
	}
	return false
}

func containerPublishesPort(container Container, targetHost, targetPort string) bool {
	for containerPort, bindings := range container.NetworkSettings.Ports {
		if !strings.HasSuffix(strings.ToLower(containerPort), "/tcp") {
			continue
		}
		for _, binding := range bindings {
			if strings.TrimSpace(binding.HostPort) == targetPort && hostBindingMatches(targetHost, binding.HostIP) {
				return true
			}
		}
	}
	// Fallback to HostConfig.PortBindings when NetworkSettings.Ports is omitted.
	if rawBindings, ok := container.HostConfig["PortBindings"].(map[string]any); ok {
		for containerPort, entries := range rawBindings {
			if !strings.HasSuffix(strings.ToLower(containerPort), "/tcp") {
				continue
			}
			list, _ := entries.([]any)
			for _, item := range list {
				binding, _ := item.(map[string]any)
				hostPort := strings.TrimSpace(stringField(binding, "HostPort"))
				hostIP := strings.TrimSpace(stringField(binding, "HostIp"))
				if hostPort == targetPort && hostBindingMatches(targetHost, hostIP) {
					return true
				}
			}
		}
	}
	return false
}

func hostBindingMatches(targetHost, bindingHostIP string) bool {
	bound := strings.TrimSpace(bindingHostIP)
	if bound == "" || bound == "0.0.0.0" || bound == "::" {
		return true
	}
	target := strings.ToLower(strings.TrimSpace(targetHost))
	if target == "localhost" {
		return bound == "127.0.0.1" || bound == "::1"
	}
	targetIP := net.ParseIP(target)
	boundIP := net.ParseIP(bound)
	if targetIP != nil && boundIP != nil {
		return targetIP.Equal(boundIP)
	}
	return strings.EqualFold(target, bound)
}

func containerHasIP(container Container, target net.IP) bool {
	for _, endpoint := range container.NetworkSettings.Networks {
		for _, field := range []string{"IPAddress", "GlobalIPv6Address"} {
			if ip := net.ParseIP(strings.TrimSpace(stringField(endpoint, field))); ip != nil && ip.Equal(target) {
				return true
			}
		}
	}
	return false
}
