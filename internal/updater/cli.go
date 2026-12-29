package updater

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const USAGE = `Usage: oh-my-cpa updater <command>

Applies updates the console asks for across Docker and native deployments.

Commands:
  serve        run the updater service
               --mode auto|docker|native   updater backend (default: auto)
  install      add the Docker updater sidecar to a running deployment:
                 docker run --rm --pull always -u 0 \
                   -v /var/run/docker.sock:/var/run/docker.sock \
                   wiziscool/oh-my-cpa:latest updater install
               --container <name>          the console container, when it cannot be told apart
               --cpa-container <name>      the CLIProxyAPI container, when it is not found
               --cpa-only                  deploy a standalone CPA-only updater for native/remote OMC
               --publish <host:port>       listen address for --cpa-only (default: 127.0.0.1:8090)
               --token <secret>            bearer token for --cpa-only (random if omitted)
  probe        print compiled binary version and platform as JSON
  healthcheck  exit 0 when a running updater answers
`

func envOr(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

// selfContainerID is this process's container, when it runs in one.
//
// The operator may name it outright. Otherwise the hostname is tried: Docker sets it
// to the container's short ID — unless the container shares another's network
// namespace, in which case it inherits the namespace owner's hostname and the lookup
// lands on the wrong container. The fallback is the one running updater container.
func selfContainerID(ctx context.Context, engine *Engine) string {
	if named := os.Getenv(ENV_SELF_CONTAINER); named != "" {
		if container, err := engine.InspectContainer(ctx, named); err == nil {
			return container.ID
		}
	}
	hostname, err := os.Hostname()
	if err == nil && hostname != "" {
		if container, err := engine.InspectContainer(ctx, hostname); err == nil && isUpdaterContainer(container) {
			return container.ID
		}
	}
	summaries, err := engine.ListContainers(ctx)
	if err != nil {
		return ""
	}
	found := ""
	for _, summary := range summaries {
		// Docker can start the process before its list snapshot says running.
		// Inspect waits for the authoritative state and excludes stopped peers.
		container, err := engine.InspectContainer(ctx, summary.ID)
		if err != nil || !container.State.Running || !isUpdaterContainer(container) {
			continue
		}
		if found != "" {
			return ""
		}
		found = container.ID
	}
	return found
}

func connect(ctx context.Context, stderr io.Writer) (*Engine, bool) {
	engine, err := NewEngine(ctx, envOr(ENV_SOCKET, DEFAULT_SOCKET_PATH))
	if err == nil {
		return engine, true
	}
	fmt.Fprintf(stderr, "Cannot use the Docker socket: %v\n", err)
	if errors.Is(err, syscall.EACCES) {
		fmt.Fprintln(stderr, "The socket belongs to root: add `-u 0` to the docker run command.")
	} else if errors.Is(err, syscall.ENOENT) {
		fmt.Fprintln(stderr, "Mount it with `-v /var/run/docker.sock:/var/run/docker.sock`.")
	}
	return nil, false
}

// Run executes an `oh-my-cpa updater` command and returns the process exit code.
func Run(ctx context.Context, arguments []string, version string, stdout, stderr io.Writer) int {
	if len(arguments) == 0 {
		fmt.Fprint(stderr, USAGE)
		return 2
	}
	switch arguments[0] {
	case "serve":
		flags := flag.NewFlagSet("updater serve", flag.ContinueOnError)
		flags.SetOutput(stderr)
		mode := flags.String("mode", envOr(ENV_UPDATER_MODE, "auto"), "updater mode: auto, docker, or native")
		if err := flags.Parse(arguments[1:]); err != nil {
			return 2
		}
		return serveWithMode(ctx, strings.ToLower(strings.TrimSpace(*mode)), version, stderr)
	case "install":
		flags := flag.NewFlagSet("updater install", flag.ContinueOnError)
		flags.SetOutput(stderr)
		consoleName := flags.String("container", "", "the console container")
		gatewayName := flags.String("cpa-container", "", "the CLIProxyAPI container")
		cpaOnly := flags.Bool("cpa-only", false, "deploy a standalone CPA-only updater")
		publishAddr := flags.String("publish", "127.0.0.1:8090", "host bind address for --cpa-only")
		controlToken := flags.String("token", "", "bearer control token for --cpa-only")
		if err := flags.Parse(arguments[1:]); err != nil {
			return 2
		}
		timing, err := loadTimingFromEnv()
		if err != nil {
			fmt.Fprintf(stderr, "Install failed: %v\n", err)
			return 1
		}
		engine, ok := connect(ctx, stderr)
		if !ok {
			return 1
		}
		err = Install(ctx, InstallOptions{
			Engine:       engine,
			Timing:       timing,
			SelfID:       selfContainerID(ctx, engine),
			OMCContainer: *consoleName,
			CPAContainer: *gatewayName,
			CPAOnly:      *cpaOnly,
			PublishAddr:  *publishAddr,
			ControlToken: *controlToken,
			Out:          stdout,
		})
		if err != nil {
			fmt.Fprintf(stderr, "Install failed: %v\n", err)
			return 1
		}
		return 0
	case "healthcheck":
		return healthcheck(ctx)
	case "probe":
		return probe(version, stdout, stderr)
	case "apply-native":
		return runNativeApplyCommand(ctx, arguments[1:], stderr)
	case "-h", "--help", "help":
		fmt.Fprint(stdout, USAGE)
		return 0
	default:
		fmt.Fprint(stderr, USAGE)
		return 2
	}
}

func listenAddr() string { return envOr(ENV_LISTEN_ADDR, DEFAULT_LISTEN_ADDR) }

func loadTimingFromEnv() (Timing, error) {
	timing := DefaultTiming()
	raw := strings.TrimSpace(os.Getenv(ENV_HEALTH_TIMEOUT))
	if raw == "" {
		return timing, nil
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil || parsed <= 0 {
		return Timing{}, fmt.Errorf("%s must be a positive duration: %q", ENV_HEALTH_TIMEOUT, raw)
	}
	timing.HealthTimeout = parsed
	timing.WaitThroughUnhealthy = true
	return timing, nil
}

func serveWithMode(ctx context.Context, mode, version string, stderr io.Writer) int {
	switch mode {
	case "", "auto":
		// Use Docker mode when running inside a container or when the Docker socket is available.
		if IsContainerised() || os.Getenv(ENV_SOCKET) != "" {
			return serve(ctx, version, stderr)
		}
		if _, err := os.Stat(DEFAULT_SOCKET_PATH); err == nil {
			return serve(ctx, version, stderr)
		}
		return serveNative(ctx, version, stderr)
	case "docker", "container":
		return serve(ctx, version, stderr)
	case "native":
		return serveNative(ctx, version, stderr)
	default:
		fmt.Fprintf(stderr, "unsupported updater mode %q (expected auto, docker, or native)\n", mode)
		return 2
	}
}

func serveNative(ctx context.Context, version string, stderr io.Writer) int {
	logger := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	timing, err := loadTimingFromEnv()
	if err != nil {
		logger.Error("invalid updater configuration", "error", err)
		return 1
	}
	token := strings.TrimSpace(os.Getenv(ENV_CONTROL_TOKEN))
	if token == "" {
		token = ControlToken(os.Getenv("OMCPA_MASTER_KEY"))
	}
	if token == "" {
		logger.Error("native updater requires OMCPA_UPDATER_TOKEN or OMCPA_MASTER_KEY")
		return 1
	}
	addr := envOr(ENV_LISTEN_ADDR, "127.0.0.1:8090")
	stateDir := envOr("OMCPA_UPDATER_STATE_DIR", "")
	if stateDir == "" {
		dataDir := envOr("OMCPA_DATA_DIR", "./data")
		stateDir = dataDir + string(os.PathSeparator) + "updater"
	}
	omcBinary := strings.TrimSpace(os.Getenv("OMCPA_UPDATER_OMC_BINARY"))
	cpaBaseURL := envOr("OMCPA_CPA_BASE_URL", "http://127.0.0.1:8317")
	cpaOnly := strings.EqualFold(strings.TrimSpace(os.Getenv(ENV_CPA_ONLY)), "true")
	manageOMC := !cpaOnly && omcBinary != ""
	omcHealthURL := strings.TrimSpace(os.Getenv("OMCPA_UPDATER_OMC_HEALTH_URL"))
	if manageOMC && omcHealthURL == "" {
		omcHealthURL = LoopbackHealthURL(envOr("OMCPA_LISTEN_ADDR", "127.0.0.1:8080"), envOr("OMCPA_BASE_PATH", ""))
	}
	var cpaArgs []string
	if rawArgs := strings.TrimSpace(os.Getenv("OMCPA_CPA_ARGS")); rawArgs != "" {
		cpaArgs = SplitArgString(rawArgs)
	}
	cpaTLSSkipVerify := strings.EqualFold(strings.TrimSpace(os.Getenv("OMCPA_CPA_TLS_SKIP_VERIFY")), "true")
	var service *NativeService
	service = NewNativeService(NativeOptions{
		Logger:                    logger,
		Timing:                    timing,
		PublicKey:                 envOr(ENV_PUBLIC_KEY, releasePublicKey),
		StateDir:                  stateDir,
		OMCRepository:             envOr("OMCPA_OMC_REPO", "WizisCool/oh-my-cpa"),
		CPARepository:             envOr("OMCPA_CPA_REPO", "router-for-me/CLIProxyAPI"),
		ManageOMC:                 manageOMC,
		InProcessOMC:              false,
		OMCBinaryPath:             omcBinary,
		OMCHealthURL:              omcHealthURL,
		OMCRestartMode:            os.Getenv("OMCPA_UPDATER_RESTART_MODE"),
		OMCServiceName:            os.Getenv("OMCPA_UPDATER_SERVICE_NAME"),
		OMCRestartCommand:         os.Getenv("OMCPA_UPDATER_RESTART_COMMAND"),
		ManageCPA:                 true,
		CPABaseURL:                cpaBaseURL,
		CPAManagementKey:          strings.TrimSpace(os.Getenv("OMCPA_CPA_MANAGEMENT_KEY")),
		CPATLSSkipVerify:          cpaTLSSkipVerify,
		CPABinaryPath:             os.Getenv("OMCPA_CPA_BINARY_PATH"),
		CPAWorkDir:                os.Getenv("OMCPA_CPA_WORK_DIR"),
		CPAArgs:                   cpaArgs,
		CPAReleaseVariant:         os.Getenv("OMCPA_CPA_RELEASE_VARIANT"),
		CPARestartMode:            os.Getenv("OMCPA_CPA_RESTART_MODE"),
		CPAServiceName:            os.Getenv("OMCPA_CPA_SERVICE_NAME"),
		CPARestartCommand:         os.Getenv("OMCPA_CPA_RESTART_COMMAND"),
		RequireObservedCPAVersion: true,
		ObservedCPAVersion: func(probeCtx context.Context) string {
			return service.probeLocalCPAVersion(probeCtx)
		},
		ControlToken:   token,
		UpdaterVersion: version,
	})
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		logger.Error("native updater could not listen", "addr", addr, "error", err)
		return 1
	}
	defer func() { _ = listener.Close() }()

	server := &http.Server{Addr: addr, Handler: service.Handler(version), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	logger.Info("native updater started", "addr", listener.Addr().String(), "version", version, "manage_omc", manageOMC, "manage_cpa", true)
	if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("native updater stopped", "error", err)
		return 1
	}
	return 0
}

func serve(ctx context.Context, version string, stderr io.Writer) int {
	logger := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	timing, err := loadTimingFromEnv()
	if err != nil {
		logger.Error("invalid updater configuration", "error", err)
		return 1
	}
	engine, ok := connect(ctx, stderr)
	if !ok {
		return 1
	}
	service := NewService(Options{
		Engine:       engine,
		Logger:       logger,
		Timing:       timing,
		PublicKey:    envOr(ENV_PUBLIC_KEY, releasePublicKey),
		SelfID:       selfContainerID(ctx, engine),
		OMCContainer: os.Getenv(ENV_OMC_CONTAINER),
		CPAContainer: os.Getenv(ENV_CPA_CONTAINER),
		CPAOnly:      strings.EqualFold(strings.TrimSpace(os.Getenv(ENV_CPA_ONLY)), "true"),
		LinkNetwork:  os.Getenv(ENV_LINK_NETWORK),
		ControlToken: os.Getenv(ENV_CONTROL_TOKEN),
	})
	service.RestoreJob(os.Getenv(ENV_LAST_JOB))
	sharesListener, err := service.sharesPredecessorNetwork(ctx)
	if err != nil {
		logger.Error("could not identify the updater's network namespace", "error", err)
		return 1
	}
	reconcile := func() {
		if err := service.Reconcile(ctx); err != nil {
			logger.Warn("could not finish an interrupted update", "error", err)
		}
	}
	// A successor in another namespace can bind before removing its predecessor.
	// When both share one namespace, recovery must first release the old listener.
	if sharesListener {
		reconcile()
	}
	listener, err := net.Listen("tcp", listenAddr())
	if err != nil {
		logger.Error("updater could not listen", "error", err)
		return 1
	}
	defer func() { _ = listener.Close() }()
	if !sharesListener {
		reconcile()
	}
	go service.KeepLinked(ctx, 5*time.Second)

	server := &http.Server{Addr: listenAddr(), Handler: service.Handler(version), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	logger.Info("updater started", "addr", server.Addr, "version", version)
	if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("updater stopped", "error", err)
		return 1
	}
	return 0
}

// ProbeInfo is the compiled-in identity printed by `oh-my-cpa updater probe`
// during pre-flight verification of a staged native binary before replacing the
// running executable.
type ProbeInfo struct {
	Version string `json:"version"`
	GOOS    string `json:"goos"`
	GOARCH  string `json:"goarch"`
}

func probe(version string, stdout, stderr io.Writer) int {
	info := ProbeInfo{
		Version: strings.TrimSpace(version),
		GOOS:    runtime.GOOS,
		GOARCH:  runtime.GOARCH,
	}
	if err := json.NewEncoder(stdout).Encode(info); err != nil {
		fmt.Fprintf(stderr, "probe failed: %v\n", err)
		return 1
	}
	return 0
}

func healthcheck(ctx context.Context) int {
	_, port, err := net.SplitHostPort(listenAddr())
	if err != nil {
		return 1
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+port+"/v1/healthz", nil)
	if err != nil {
		return 1
	}
	response, err := (&http.Client{Timeout: 3 * time.Second}).Do(request)
	if err != nil {
		return 1
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}
