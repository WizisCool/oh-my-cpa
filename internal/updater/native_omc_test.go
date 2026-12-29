package updater

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func packageSingleBinaryArchive(t *testing.T, archivePath, binaryName string, binaryBytes []byte) (string, int64) {
	t.Helper()
	if strings.HasSuffix(archivePath, ".zip") {
		f, err := os.Create(archivePath)
		if err != nil {
			t.Fatal(err)
		}
		zw := zip.NewWriter(f)
		w, err := zw.Create(binaryName)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(binaryBytes); err != nil {
			t.Fatal(err)
		}
		// Include a decoy .env.example to prove extraction never overwrites config files.
		envEntry, err := zw.Create(".env.example")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = envEntry.Write([]byte("SHOULD_NOT_BE_EXTRACTED=1\n"))
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	} else {
		f, err := os.Create(archivePath)
		if err != nil {
			t.Fatal(err)
		}
		gw := gzip.NewWriter(f)
		tw := tar.NewWriter(gw)
		if err := tw.WriteHeader(&tar.Header{
			Name:     binaryName,
			Mode:     0o755,
			Size:     int64(len(binaryBytes)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(binaryBytes); err != nil {
			t.Fatal(err)
		}
		decoy := []byte("SHOULD_NOT_BE_EXTRACTED=1\n")
		if err := tw.WriteHeader(&tar.Header{
			Name:     ".env.example",
			Mode:     0o644,
			Size:     int64(len(decoy)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write(decoy)
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:]), int64(len(raw))
}

// buildFakeOMCExecutable compiles a real Go binary that implements `updater probe`
// and serves `/api/healthz` reporting its embedded version, or exits non-zero when
// failOnStart is true (to exercise automatic rollback).
func buildFakeOMCExecutable(t *testing.T, outPath, version string, failOnStart bool) {
	t.Helper()
	srcDir := t.TempDir()
	src := fmt.Sprintf(`package main
import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"runtime"
)
func main() {
	if len(os.Args) >= 3 && os.Args[1] == "updater" && os.Args[2] == "probe" {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]string{
			"version": %q,
			"goos":    runtime.GOOS,
			"goarch":  runtime.GOARCH,
		})
		return
	}
	if %v {
		fmt.Fprintln(os.Stderr, "simulated startup crash")
		os.Exit(1)
	}
	addr := os.Getenv("FAKE_OMC_LISTEN")
	mux := http.NewServeMux()
	mux.HandleFunc("/api/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok", "version": %q})
	})
	mux.HandleFunc("/_test_exit", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		go os.Exit(0)
	})
	if err := http.ListenAndServe(addr, mux); err != nil {
		os.Exit(1)
	}
}
`, version, failOnStart, version)
	if err := os.WriteFile(filepath.Join(srcDir, "main.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-o", outPath, filepath.Join(srcDir, "main.go"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile fake OMC binary: %v\n%s", err, string(out))
	}
}

func freeLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func TestNativeOMCApplyPlanReplacesRestartsAndRollsBack(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles real helper binaries; skipped in -short mode")
	}

	binName := "oh-my-cpa"
	if runtime.GOOS == "windows" {
		binName = "oh-my-cpa.exe"
	}

	t.Run("successful swap and health verification preserves .env and data", func(t *testing.T) {
		installDir := t.TempDir()
		stateDir := filepath.Join(installDir, "data", "updater")
		if err := os.MkdirAll(stateDir, 0o700); err != nil {
			t.Fatal(err)
		}
		// Sentinel files that must remain untouched.
		dotEnvPath := filepath.Join(installDir, ".env")
		dataSentinel := filepath.Join(installDir, "data", "sentinel.txt")
		_ = os.WriteFile(dotEnvPath, []byte("OMCPA_MASTER_KEY=keep-me\n"), 0o600)
		_ = os.WriteFile(dataSentinel, []byte("db-intact"), 0o600)

		exePath := filepath.Join(installDir, binName)
		stagedPath := filepath.Join(installDir, ".omc-staged-1")
		backupPath := exePath + nativeBackupSuffix
		buildFakeOMCExecutable(t, exePath, "v1.0.0", false)
		buildFakeOMCExecutable(t, stagedPath, "v1.1.0", false)

		addr := freeLoopbackAddr(t)
		t.Setenv("FAKE_OMC_LISTEN", addr)

		planPath := filepath.Join(stateDir, "plan.json")
		ackPath := filepath.Join(stateDir, "ack")
		plan := NativeApplyPlan{
			JobID:           "omc-success-1",
			Product:         ProductOMC,
			StateDir:        stateDir,
			AckPath:         ackPath,
			TargetPID:       0, // already exited
			ExePath:         exePath,
			StagedPath:      stagedPath,
			BackupPath:      backupPath,
			WorkDir:         installDir,
			Args:            []string{exePath},
			DotEnvPath:      ".env",
			HealthURL:       "http://" + addr + "/api/healthz",
			HealthTimeoutMS: 10_000,
			Supervision:     SupervisionInfo{Mode: SupervisionDirect},
			FromVersion:     "v1.0.0",
			ToVersion:       "v1.1.0",
			StartedAtMS:     time.Now().UnixMilli(),
		}
		if err := writeJSONAtomic(planPath, plan); err != nil {
			t.Fatal(err)
		}

		if err := executeNativeApplyPlan(context.Background(), planPath); err != nil {
			t.Fatalf("executeNativeApplyPlan: %v", err)
		}
		// Clean up spawned replacement server after inspecting it.
		t.Cleanup(func() {
			if resp, err := http.Get("http://" + addr + "/_test_exit"); err == nil {
				_ = resp.Body.Close()
			}
		})

		job := ReadNativeJob(stateDir)
		if job == nil || job.Stage != StageDone || job.ToVersion != "v1.1.0" {
			t.Fatalf("job = %+v, want StageDone v1.1.0", job)
		}

		resp, err := http.Get("http://" + addr + "/api/healthz")
		if err != nil {
			t.Fatalf("replacement healthz: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if !strings.Contains(string(body), `"v1.1.0"`) {
			t.Fatalf("healthz body = %s, want v1.1.0", body)
		}

		// Verify .env and data/ remain intact.
		if got, err := os.ReadFile(dotEnvPath); err != nil || string(got) != "OMCPA_MASTER_KEY=keep-me\n" {
			t.Fatalf(".env modified: %q %v", got, err)
		}
		if got, err := os.ReadFile(dataSentinel); err != nil || string(got) != "db-intact" {
			t.Fatalf("data sentinel modified: %q %v", got, err)
		}
		if _, err := os.Stat(backupPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("backup should be cleaned up on success, stat err = %v", err)
		}
	})

	t.Run("automatic rollback when replacement crashes on startup", func(t *testing.T) {
		installDir := t.TempDir()
		stateDir := filepath.Join(installDir, "data", "updater")
		if err := os.MkdirAll(stateDir, 0o700); err != nil {
			t.Fatal(err)
		}

		exePath := filepath.Join(installDir, binName)
		stagedPath := filepath.Join(installDir, ".omc-staged-bad")
		backupPath := exePath + nativeBackupSuffix
		buildFakeOMCExecutable(t, exePath, "v1.0.0", false)
		buildFakeOMCExecutable(t, stagedPath, "v1.2.0", true) // crashes immediately on start

		addr := freeLoopbackAddr(t)
		t.Setenv("FAKE_OMC_LISTEN", addr)

		planPath := filepath.Join(stateDir, "plan.json")
		plan := NativeApplyPlan{
			JobID:           "omc-rollback-1",
			Product:         ProductOMC,
			StateDir:        stateDir,
			TargetPID:       0,
			ExePath:         exePath,
			StagedPath:      stagedPath,
			BackupPath:      backupPath,
			WorkDir:         installDir,
			Args:            []string{exePath},
			HealthURL:       "http://" + addr + "/api/healthz",
			HealthTimeoutMS: 5_000,
			Supervision:     SupervisionInfo{Mode: SupervisionDirect},
			FromVersion:     "v1.0.0",
			ToVersion:       "v1.2.0",
			StartedAtMS:     time.Now().UnixMilli(),
		}
		if err := writeJSONAtomic(planPath, plan); err != nil {
			t.Fatal(err)
		}

		if err := executeNativeApplyPlan(context.Background(), planPath); err != nil {
			t.Fatalf("executeNativeApplyPlan rollback returned error: %v", err)
		}
		t.Cleanup(func() {
			if resp, err := http.Get("http://" + addr + "/_test_exit"); err == nil {
				_ = resp.Body.Close()
			}
		})

		job := ReadNativeJob(stateDir)
		if job == nil || job.Stage != StageRolledBack || job.ToVersion != "v1.0.0" || job.Error == "" {
			t.Fatalf("job = %+v, want StageRolledBack to v1.0.0", job)
		}

		resp, err := http.Get("http://" + addr + "/api/healthz")
		if err != nil {
			t.Fatalf("restored healthz: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if !strings.Contains(string(body), `"v1.0.0"`) {
			t.Fatalf("restored healthz body = %s, want v1.0.0", body)
		}
	})
}

func TestNativeOMCSupervisorModeDownloadVerifySwapAndLayer1Rollback(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles a fake probe binary; skipped in -short mode")
	}

	keys := newSigner(t)
	installDir := t.TempDir()
	stateDir := filepath.Join(installDir, "data", "updater")
	binName := "oh-my-cpa"
	ext := ".tar.gz"
	if runtime.GOOS == "windows" {
		binName = "oh-my-cpa.exe"
		ext = ".zip"
	}

	exePath := filepath.Join(installDir, binName)
	buildFakeOMCExecutable(t, exePath, "v1.0.0", false)
	newBinPath := filepath.Join(t.TempDir(), binName)
	buildFakeOMCExecutable(t, newBinPath, "v1.1.0", false)
	newBytes, err := os.ReadFile(newBinPath)
	if err != nil {
		t.Fatal(err)
	}

	assetName := fmt.Sprintf("oh-my-cpa_1.1.0_%s_%s%s", runtime.GOOS, runtime.GOARCH, ext)
	archivePath := filepath.Join(t.TempDir(), assetName)
	digest, size := packageSingleBinaryArchive(t, archivePath, binName, newBytes)
	archiveBytes, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}

	targetKey := runtime.GOOS + "/" + runtime.GOARCH
	manifestPayload := map[string]any{
		"schema":  1,
		"version": "v1.1.0",
		"image": map[string]string{
			"repository": OMC_REPOSITORY,
			"digest":     TEST_DIGEST,
		},
		"native": map[string]NativeAsset{
			targetKey: {
				Asset:  assetName,
				SHA256: digest,
				Size:   size,
				Binary: binName,
			},
		},
	}
	manifestBytes, err := json.Marshal(manifestPayload)
	if err != nil {
		t.Fatal(err)
	}
	signature := base64.StdEncoding.EncodeToString(ed25519.Sign(keys.privateKey, manifestBytes))

	dlServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/v1.1.0/"+assetName) {
			_, _ = w.Write(archiveBytes)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(dlServer.Close)

	shutdownCh := make(chan int, 1)
	svc := NewNativeService(NativeOptions{
		PublicKey:         keys.publicKey,
		StateDir:          stateDir,
		OMCRepository:     "WizisCool/oh-my-cpa",
		ManageOMC:         true,
		InProcessOMC:      true,
		OMCBinaryPath:     exePath,
		OMCRunningVersion: "v1.0.0",
		OMCWorkDir:        installDir,
		OMCRestartMode:    SupervisionSupervisor,
		OMCShutdown:       func(code int) { shutdownCh <- code },
		ManifestBaseURL:   dlServer.URL,
	})

	status, err := svc.Status(context.Background())
	if err != nil || len(status.Products) != 1 || status.Products[0].Action != ActionAvailable || status.Products[0].Mode != ModeNative {
		t.Fatalf("status = %+v err=%v", status, err)
	}

	admitted, err := svc.Update(context.Background(), UpdateRequest{
		Product:   ProductOMC,
		Manifest:  string(manifestBytes),
		Signature: signature,
	})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if admitted.Stage != StagePulling {
		t.Fatalf("admitted stage = %q", admitted.Stage)
	}

	select {
	case <-shutdownCh:
	case <-time.After(15 * time.Second):
		t.Fatalf("timed out waiting for supervisor shutdown; job = %+v", svc.LastJob())
	}
	svc.Wait()

	// Verify the on-disk executable is now v1.1.0 and pending-verify.json exists.
	if err := probeStagedOMCBinary(context.Background(), exePath, "v1.1.0"); err != nil {
		t.Fatalf("swapped exe should be v1.1.0: %v", err)
	}
	pending, err := ReadPendingNativeVerify(stateDir)
	if err != nil || pending == nil || pending.ToVersion != "v1.1.0" {
		t.Fatalf("pending verify = %+v err=%v", pending, err)
	}

	// Simulate Layer 1 rollback when the new binary fails startup initialization.
	if !RollbackPendingNativeVerify(stateDir, errors.New("simulated migration boot failure")) {
		t.Fatal("expected Layer 1 rollback to trigger")
	}
	if err := probeStagedOMCBinary(context.Background(), exePath, "v1.0.0"); err != nil {
		t.Fatalf("rolled-back exe should be v1.0.0: %v", err)
	}
	rolledBack := ReadNativeJob(stateDir)
	if rolledBack == nil || rolledBack.Stage != StageRolledBack || rolledBack.ToVersion != "v1.0.0" {
		t.Fatalf("rolledBack job = %+v", rolledBack)
	}

	// Now test CompletePendingNativeVerify path.
	if err := WritePendingNativeVerify(stateDir, *pending); err != nil {
		t.Fatal(err)
	}
	CompletePendingNativeVerify(stateDir, "v1.1.0")
	completed := ReadNativeJob(stateDir)
	if completed == nil || completed.Stage != StageDone || completed.ToVersion != "v1.1.0" {
		t.Fatalf("completed job = %+v", completed)
	}
}

func TestNativeOMCRejectsUnsignedOrMissingNativeManifest(t *testing.T) {
	t.Parallel()
	keys := newSigner(t)
	dir := t.TempDir()
	exePath := filepath.Join(dir, "oh-my-cpa")
	_ = os.WriteFile(exePath, []byte("old"), 0o755)

	svc := NewNativeService(NativeOptions{
		PublicKey:         keys.publicKey,
		StateDir:          filepath.Join(dir, "state"),
		ManageOMC:         true,
		InProcessOMC:      true,
		OMCBinaryPath:     exePath,
		OMCRunningVersion: "v1.0.0",
		OMCRestartMode:    SupervisionDirect,
	})

	// Docker-only manifest (missing `native` section) must fail closed.
	manifest, sig := keys.manifest("v1.1.0", OMC_REPOSITORY, TEST_DIGEST)
	_, err := svc.Update(context.Background(), UpdateRequest{
		Product:   ProductOMC,
		Manifest:  string(manifest),
		Signature: sig,
	})
	var unavailable *UnavailableError
	if !errors.As(err, &unavailable) || unavailable.Reason != ReasonManifestMissingNative {
		t.Fatalf("expected ReasonManifestMissingNative, got %v", err)
	}

	// Bad signature must fail closed with ErrSignature.
	_, err = svc.Update(context.Background(), UpdateRequest{
		Product:   ProductOMC,
		Manifest:  string(manifest),
		Signature: "bad-sig",
	})
	if !errors.Is(err, ErrSignature) {
		t.Fatalf("expected ErrSignature, got %v", err)
	}
}

func TestLoopbackHealthURL(t *testing.T) {
	t.Parallel()
	cases := []struct {
		listen, base, want string
	}{
		{":8080", "/", "http://127.0.0.1:8080/api/healthz"},
		{"0.0.0.0:9090", "/omc", "http://127.0.0.1:9090/omc/api/healthz"},
		{"[::]:8080", "/tools/omc/", "http://[::1]:8080/tools/omc/api/healthz"},
		{"127.0.0.1:8080", "/", "http://127.0.0.1:8080/api/healthz"},
	}
	for _, tc := range cases {
		if got := LoopbackHealthURL(tc.listen, tc.base); got != tc.want {
			t.Errorf("LoopbackHealthURL(%q, %q) = %q, want %q", tc.listen, tc.base, got, tc.want)
		}
	}
}

func TestCPAReleaseAssetNamingAndBinaryFilter(t *testing.T) {
	t.Parallel()
	cases := []struct {
		ver, goos, goarch, variant string
		wantAsset, wantBin         string
	}{
		{"v8.1.40", "windows", "amd64", "default", "CLIProxyAPI_8.1.40_windows_amd64.zip", "cli-proxy-api.exe"},
		{"v8.1.40", "windows", "arm64", "default", "CLIProxyAPI_8.1.40_windows_aarch64.zip", "cli-proxy-api.exe"},
		{"v8.1.40", "darwin", "arm64", "default", "CLIProxyAPI_8.1.40_darwin_aarch64.tar.gz", "cli-proxy-api"},
		{"v8.1.40", "linux", "amd64", "default", "CLIProxyAPI_8.1.40_linux_amd64.tar.gz", "cli-proxy-api"},
		{"v8.1.40", "linux", "amd64", "no-plugin", "CLIProxyAPI_8.1.40_linux_amd64_no-plugin.tar.gz", "cli-proxy-api"},
		{"v8.1.40", "linux", "arm64", "no-plugin", "CLIProxyAPI_8.1.40_linux_aarch64_no-plugin.tar.gz", "cli-proxy-api"},
		{"v8.1.40", "freebsd", "arm64", "default", "CLIProxyAPI_8.1.40_freebsd_aarch64_no-plugin.tar.gz", "cli-proxy-api"},
		{"v8.1.40", "freebsd", "amd64", "default", "CLIProxyAPI_8.1.40_freebsd_amd64.tar.gz", "cli-proxy-api"},
	}
	for _, tc := range cases {
		asset, bin, err := cpaReleaseAssetName(tc.ver, tc.goos, tc.goarch, tc.variant)
		if err != nil || asset != tc.wantAsset || bin != tc.wantBin {
			t.Errorf("cpaReleaseAssetName(%q,%q,%q,%q) = (%q,%q,%v), want (%q,%q)", tc.ver, tc.goos, tc.goarch, tc.variant, asset, bin, err, tc.wantAsset, tc.wantBin)
		}
	}

	for _, good := range []string{"/usr/local/bin/cli-proxy-api", `C:\cpa\cli-proxy-api.exe`, "/opt/CLIProxyAPI"} {
		if !looksLikeCPABinary(good) {
			t.Errorf("expected %q to match CPA binary", good)
		}
	}
	for _, bad := range []string{"/usr/bin/docker-proxy", "/usr/sbin/nginx", "/usr/local/bin/caddy"} {
		if looksLikeCPABinary(bad) {
			t.Errorf("expected %q to be rejected as non-CPA binary", bad)
		}
	}
}

func buildFakeCPAExecutable(t *testing.T, outPath, version string, failCheckConfig, failOnStart bool) {
	t.Helper()
	srcDir := t.TempDir()
	src := fmt.Sprintf(`package main
import (
	"flag"
	"fmt"
	"net/http"
	"os"
)
func main() {
	checkCfg := flag.Bool("check-config", false, "check config")
	cfgPath := flag.String("config", "", "config path")
	flag.Parse()
	if *checkCfg {
		if %v {
			fmt.Fprintln(os.Stderr, "invalid config schema")
			os.Exit(1)
		}
		if *cfgPath != "" {
			if _, err := os.Stat(*cfgPath); err != nil {
				os.Exit(1)
			}
		}
		return
	}
	if %v {
		fmt.Fprintln(os.Stderr, "simulated CPA boot crash")
		os.Exit(1)
	}
	addr := os.Getenv("FAKE_CPA_LISTEN")
	childSecret := os.Getenv("CPA_CHILD_ONLY_MGMT_SECRET")
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-CPA-VERSION", %q)
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/v8/management/credentials", func(w http.ResponseWriter, r *http.Request) {
		if childSecret != "child-only-secret" || r.Header.Get("Authorization") != "Bearer test-mgmt-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("X-CPA-VERSION", %q)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("[]"))
	})
	mux.HandleFunc("/_test_exit", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		go os.Exit(0)
	})
	if err := http.ListenAndServe(addr, mux); err != nil {
		os.Exit(1)
	}
}
`, failCheckConfig, failOnStart, version, version)
	if err := os.WriteFile(filepath.Join(srcDir, "main.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-o", outPath, filepath.Join(srcDir, "main.go"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile fake CPA binary: %v\n%s", err, string(out))
	}
}

func TestNativeCPAAutoDiscoveryUpgradeAndRollback(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles real fake CPA binaries; skipped in -short mode")
	}

	cpaDir := t.TempDir()
	stateDir := filepath.Join(t.TempDir(), "updater-state")
	configPath := filepath.Join(cpaDir, "config.yaml")
	if err := os.WriteFile(configPath, []byte("port: 8317\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	binName := "cli-proxy-api"
	if runtime.GOOS == "windows" {
		binName = "cli-proxy-api.exe"
	}
	cpaExe := filepath.Join(cpaDir, binName)
	buildFakeCPAExecutable(t, cpaExe, "v8.1.30", false, false)

	// Start fake CPA v8.1.30 on a free loopback port with a child-only management secret
	// that is NOT in the updater process's environment, verifying env capture & preservation
	// across both replacement and rollback.
	addr := freeLoopbackAddr(t)
	t.Setenv("FAKE_CPA_LISTEN", addr)
	cpaCmd := exec.Command(cpaExe, "-config", configPath)
	cpaCmd.Dir = cpaDir
	cpaCmd.Env = append(os.Environ(), "CPA_CHILD_ONLY_MGMT_SECRET=child-only-secret")
	if err := cpaCmd.Start(); err != nil {
		t.Fatalf("start fake CPA: %v", err)
	}
	cpaDone := make(chan error, 1)
	go func() { cpaDone <- cpaCmd.Wait() }()
	t.Cleanup(func() {
		if resp, err := http.Get("http://" + addr + "/_test_exit"); err == nil {
			_ = resp.Body.Close()
		}
		select {
		case <-cpaDone:
		case <-time.After(time.Second):
			if cpaCmd.Process != nil {
				_ = cpaCmd.Process.Kill()
			}
		}
	})

	// Wait until fake CPA is listening.
	baseURL := "http://" + addr
	ready := false
	for i := 0; i < 50; i++ {
		if resp, err := http.Get(baseURL + "/healthz"); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !ready {
		t.Fatal("fake CPA did not start listening")
	}

	// Build two candidate upgrades: v8.1.40 (good) and v8.1.41 (crashes on startup -> rollback).
	goodBin := filepath.Join(t.TempDir(), binName)
	badBin := filepath.Join(t.TempDir(), binName)
	buildFakeCPAExecutable(t, goodBin, "v8.1.40", false, false)
	buildFakeCPAExecutable(t, badBin, "v8.1.41", false, true)
	goodBytes, _ := os.ReadFile(goodBin)
	badBytes, _ := os.ReadFile(badBin)

	variant := detectCPAReleaseVariant(cpaExe, "")
	goodAsset, _, err := cpaReleaseAssetName("v8.1.40", runtime.GOOS, runtime.GOARCH, variant)
	if err != nil {
		t.Fatal(err)
	}
	badAsset, _, err := cpaReleaseAssetName("v8.1.41", runtime.GOOS, runtime.GOARCH, variant)
	if err != nil {
		t.Fatal(err)
	}

	goodArchivePath := filepath.Join(t.TempDir(), goodAsset)
	badArchivePath := filepath.Join(t.TempDir(), badAsset)
	goodDigest, _ := packageSingleBinaryArchive(t, goodArchivePath, binName, goodBytes)
	badDigest, _ := packageSingleBinaryArchive(t, badArchivePath, binName, badBytes)
	goodArchiveBytes, _ := os.ReadFile(goodArchivePath)
	badArchiveBytes, _ := os.ReadFile(badArchivePath)

	dlServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/v8.1.40/checksums.txt"):
			_, _ = fmt.Fprintf(w, "%s  %s\n", strings.TrimPrefix(goodDigest, "sha256:"), goodAsset)
		case strings.HasSuffix(r.URL.Path, "/v8.1.40/"+goodAsset):
			_, _ = w.Write(goodArchiveBytes)
		case strings.HasSuffix(r.URL.Path, "/v8.1.41/checksums.txt"):
			_, _ = fmt.Fprintf(w, "%s  %s\n", strings.TrimPrefix(badDigest, "sha256:"), badAsset)
		case strings.HasSuffix(r.URL.Path, "/v8.1.41/"+badAsset):
			_, _ = w.Write(badArchiveBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(dlServer.Close)

	svc := NewNativeService(NativeOptions{
		StateDir:         stateDir,
		ManageCPA:        true,
		CPABaseURL:       baseURL,
		CPAManagementKey: "test-mgmt-key",
		CPARepository:    "router-for-me/CLIProxyAPI",
		ManifestBaseURL:  dlServer.URL,
		ObservedCPAVersion: func(context.Context) string {
			resp, err := http.Get(baseURL + "/healthz")
			if err != nil {
				return ""
			}
			defer resp.Body.Close()
			return resp.Header.Get("X-CPA-VERSION")
		},
	})

	// 1. Auto-discovery should locate our running CPA binary without CPABinaryPath set!
	status, err := svc.Status(context.Background())
	if err != nil || len(status.Products) != 1 || status.Products[0].Action != ActionAvailable || status.Products[0].Mode != ModeNative {
		t.Fatalf("auto-discovered CPA status = %+v err=%v", status, err)
	}

	// 2. Upgrade to v8.1.40.
	if _, err := svc.Update(context.Background(), UpdateRequest{Product: ProductCPA, TargetVersion: "v8.1.40"}); err != nil {
		t.Fatalf("Update CPA v8.1.40: %v", err)
	}
	svc.Wait()
	job := svc.LastJob()
	if job == nil || job.Stage != StageDone || job.ToVersion != "v8.1.40" {
		t.Fatalf("CPA upgrade job = %+v, want StageDone v8.1.40", job)
	}
	if got, _ := os.ReadFile(configPath); string(got) != "port: 8317\n" {
		t.Fatalf("CPA config.yaml was modified: %q", got)
	}

	// 3. Attempt upgrade to broken v8.1.41 -> must roll back automatically to v8.1.40.
	if _, err := svc.Update(context.Background(), UpdateRequest{Product: ProductCPA, TargetVersion: "v8.1.41"}); err != nil {
		t.Fatalf("Update CPA v8.1.41: %v", err)
	}
	svc.Wait()
	rbJob := svc.LastJob()
	if rbJob == nil || rbJob.Stage != StageRolledBack || rbJob.ToVersion != "v8.1.40" {
		t.Fatalf("CPA rollback job = %+v, want StageRolledBack to v8.1.40", rbJob)
	}
	resp, err := http.Get(baseURL + "/healthz")
	if err != nil {
		t.Fatalf("CPA healthz after rollback: %v", err)
	}
	_ = resp.Body.Close()
	if got := resp.Header.Get("X-CPA-VERSION"); got != "v8.1.40" {
		t.Fatalf("CPA version after rollback = %q, want v8.1.40", got)
	}
}

type stubManager struct {
	status    StatusResponse
	statusErr error
	lastReq   *UpdateRequest
	updateJob Job
	updateErr error
}

func (m *stubManager) Status(context.Context) (StatusResponse, error) {
	return m.status, m.statusErr
}

func (m *stubManager) Update(_ context.Context, req UpdateRequest) (Job, error) {
	cp := req
	m.lastReq = &cp
	if m.updateErr != nil {
		return Job{}, m.updateErr
	}
	return m.updateJob, nil
}

func TestCompositeManagerRoutesHybridProductsAndIsolatesCPAFailures(t *testing.T) {
	t.Parallel()
	primary := &stubManager{
		status: StatusResponse{
			ProxyPullSupported:  true,
			DirectPullSupported: true,
			Products: []Target{
				{Product: ProductOMC, Mode: ModeContainer, Action: ActionAvailable, Image: "wiziscool/oh-my-cpa:latest"},
				{Product: ProductCPA, Mode: ModeContainer, Action: ActionUnavailable, Reason: ReasonNotLocalContainer},
			},
		},
		updateJob: Job{ID: "omc-1", Product: ProductOMC, Stage: StagePulling},
	}
	cpaSide := &stubManager{
		status: StatusResponse{
			ProxyPullSupported:  true,
			DirectPullSupported: true,
			Products: []Target{
				{Product: ProductCPA, Mode: ModeNative, Action: ActionAvailable, Image: "cli-proxy-api.exe"},
			},
		},
		updateJob: Job{ID: "cpa-1", Product: ProductCPA, Stage: StagePulling},
	}
	composite := &CompositeManager{Primary: primary, CPA: cpaSide}

	status, err := composite.Status(context.Background())
	if err != nil {
		t.Fatalf("composite Status: %v", err)
	}
	if len(status.Products) != 2 || status.Products[0].Mode != ModeContainer || status.Products[1].Mode != ModeNative || status.Products[1].Action != ActionAvailable {
		t.Fatalf("merged products = %+v", status.Products)
	}

	if _, err := composite.Update(context.Background(), UpdateRequest{Product: ProductCPA, TargetVersion: "v8.1.40"}); err != nil {
		t.Fatalf("route CPA update: %v", err)
	}
	if cpaSide.lastReq == nil || cpaSide.lastReq.TargetVersion != "v8.1.40" || primary.lastReq != nil {
		t.Fatalf("CPA update did not route exclusively to secondary: primary=%+v cpa=%+v", primary.lastReq, cpaSide.lastReq)
	}

	// Unreachable secondary CPA updater must degrade only CPA, keeping OMC ready.
	cpaSide.statusErr = ErrUnreachable
	degraded, err := composite.Status(context.Background())
	if err != nil {
		t.Fatalf("primary must stay ready when CPA updater is unreachable: %v", err)
	}
	if degraded.Products[0].Action != ActionAvailable || degraded.Products[1].Reason != ReasonCPAUpdaterUnreachable {
		t.Fatalf("degraded products = %+v", degraded.Products)
	}
}

func TestNativeServiceHTTPHandlerAuthAndStatus(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	svc := NewNativeService(NativeOptions{
		StateDir:       filepath.Join(dir, "state"),
		ManageCPA:      true,
		CPABaseURL:     "http://198.51.100.10:8317",
		ControlToken:   "secret-control-token",
		UpdaterVersion: "v0.5.7",
	})
	srv := httptest.NewServer(svc.Handler("v0.5.7"))
	t.Cleanup(srv.Close)

	// Wrong token is rejected with RefusedError (401).
	badClient := NewClientWithToken(srv.URL, "wrong-token")
	if _, err := badClient.Status(context.Background()); err == nil {
		t.Fatal("wrong token must be rejected")
	}

	// Valid token returns remote CPA status with ModeNative.
	goodClient := NewClientWithToken(srv.URL, "secret-control-token")
	st, err := goodClient.Status(context.Background())
	if err != nil {
		t.Fatalf("valid token status: %v", err)
	}
	if st.UpdaterVersion != "v0.5.7" || !st.ProxyPullSupported || !st.DirectPullSupported || len(st.Products) != 1 || st.Products[0].Reason != ReasonCPANotLocal {
		t.Fatalf("unexpected native HTTP status: %+v", st)
	}
}

func TestIsDevExecutablePath(t *testing.T) {
	t.Parallel()
	cases := []struct {
		path string
		want bool
	}{
		{"/repo/tmp/air/main.exe", true},
		{`C:\repo\tmp\air\main.exe`, true},
		{"/tmp/go-build123456/b001/exe/oh-my-cpa", true},
		{"/usr/local/bin/oh-my-cpa", false},
		{`C:\Program Files\oh-my-cpa\oh-my-cpa.exe`, false},
		{"/opt/oh-my-cpa/oh-my-cpa", false},
	}
	for _, tc := range cases {
		if got := IsDevExecutablePath(tc.path); got != tc.want {
			t.Errorf("IsDevExecutablePath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestDevBuildBlocksOMCAndUpgradesLocalDockerCPA(t *testing.T) {
	t.Parallel()
	daemon, _ := newFakeDaemon(t)
	daemon.addImage("eceasy/cli-proxy-api:latest", "sha256:cpa-old", "v8.1.30")
	daemon.addImage("eceasy/cli-proxy-api:v8.1.30", "sha256:cpa-pinned", "v8.1.30")
	daemon.publish("eceasy/cli-proxy-api:latest", "sha256:cpa-new", "v8.1.40")

	primaryCPA := daemon.addContainer(containerSpec{
		name:  "cli-proxy-api",
		image: "eceasy/cli-proxy-api:latest",
		ports: map[string][]PortBinding{"8317/tcp": {{HostIP: "127.0.0.1", HostPort: "8317"}}},
	})
	primaryCPA.Health = "healthy"
	pinnedCPA := daemon.addContainer(containerSpec{
		name:  "ctl-cpa",
		image: "eceasy/cli-proxy-api:v8.1.30",
		ports: map[string][]PortBinding{"8317/tcp": {{HostIP: "127.0.0.1", HostPort: "28318"}}},
	})
	pinnedCPA.Health = "healthy"

	timing := Timing{PollInterval: 5 * time.Millisecond, HealthTimeout: 2 * time.Second, StableWindow: 10 * time.Millisecond, StopGrace: time.Second}
	stateDir := filepath.Join(t.TempDir(), "state")

	svc := NewNativeService(NativeOptions{
		Timing:              timing,
		StateDir:            stateDir,
		ManageOMC:           true,
		InProcessOMC:        true,
		OMCDevBuild:         true,
		OMCRunningVersion:   "v0.1.0-dev",
		ManageCPA:           true,
		AllowLocalDockerCPA: true,
		LocalDockerEndpoint: daemon.socketPath,
		CPABaseURL:          "http://127.0.0.1:8317",
		UpdaterVersion:      "v0.1.0-dev",
	})

	status, err := svc.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if len(status.Products) != 2 {
		t.Fatalf("products = %+v, want 2", status.Products)
	}
	if status.Products[0].Product != ProductOMC || status.Products[0].Action != ActionUnavailable || status.Products[0].Reason != ReasonDevBuild {
		t.Fatalf("dev OMC target = %+v, want unavailable (%s)", status.Products[0], ReasonDevBuild)
	}
	if status.Products[1].Product != ProductCPA || status.Products[1].Mode != ModeContainer || status.Products[1].Container != "cli-proxy-api" || status.Products[1].Action != ActionAvailable {
		t.Fatalf("local Docker CPA target = %+v, want container cli-proxy-api available", status.Products[1])
	}

	// OMC updates must be refused on dev builds.
	if _, err := svc.Update(context.Background(), UpdateRequest{Product: ProductOMC}); err == nil {
		t.Fatal("expected dev OMC update to be refused")
	} else {
		var unavailable *UnavailableError
		if !errors.As(err, &unavailable) || unavailable.Reason != ReasonDevBuild {
			t.Fatalf("dev OMC error = %v, want UnavailableError(%s)", err, ReasonDevBuild)
		}
	}

	// CPA update replaces only the matching port-published container (cli-proxy-api), leaving ctl-cpa untouched.
	job, err := svc.Update(context.Background(), UpdateRequest{Product: ProductCPA})
	if err != nil {
		t.Fatalf("Update CPA: %v", err)
	}
	if job.Product != ProductCPA {
		t.Fatalf("admitted job = %+v", job)
	}
	svc.Wait()

	final := svc.LastJob()
	if final == nil || final.Stage != StageDone || final.ToVersion != "v8.1.40" {
		t.Fatalf("final CPA job = %+v, want StageDone v8.1.40", final)
	}
	if got := daemon.named("cli-proxy-api"); got == nil || got.ImageID != "sha256:cpa-new" {
		t.Fatalf("cli-proxy-api after upgrade = %+v, want sha256:cpa-new", got)
	}
	if got := daemon.named("ctl-cpa"); got == nil || got.ImageID != "sha256:cpa-pinned" {
		t.Fatalf("unrelated ctl-cpa must stay untouched, got %+v", got)
	}

	// Pointing at the pinned container's port reports ReasonPinned.
	pinnedSvc := NewNativeService(NativeOptions{
		Timing:              timing,
		StateDir:            filepath.Join(t.TempDir(), "state-pinned"),
		ManageCPA:           true,
		AllowLocalDockerCPA: true,
		LocalDockerEndpoint: daemon.socketPath,
		CPABaseURL:          "http://127.0.0.1:28318",
	})
	pinnedStatus, err := pinnedSvc.Status(context.Background())
	if err != nil {
		t.Fatalf("pinned Status: %v", err)
	}
	if len(pinnedStatus.Products) != 1 || pinnedStatus.Products[0].Mode != ModeContainer || pinnedStatus.Products[0].Container != "ctl-cpa" || pinnedStatus.Products[0].Reason != ReasonPinned {
		t.Fatalf("pinned target = %+v, want ctl-cpa pinned", pinnedStatus.Products)
	}

	// Pointing at an unrelated local port must not match another CPA container on the same host.
	unmatchedSvc := NewNativeService(NativeOptions{
		Timing:              timing,
		StateDir:            filepath.Join(t.TempDir(), "state-unmatched"),
		ManageCPA:           true,
		AllowLocalDockerCPA: true,
		LocalDockerEndpoint: daemon.socketPath,
		CPABaseURL:          "http://127.0.0.1:49999",
	})
	unmatchedStatus, err := unmatchedSvc.Status(context.Background())
	if err != nil {
		t.Fatalf("unmatched Status: %v", err)
	}
	if len(unmatchedStatus.Products) != 1 || unmatchedStatus.Products[0].Action != ActionUnavailable || unmatchedStatus.Products[0].Reason != ReasonCPAProcessNotFound {
		t.Fatalf("unmatched target = %+v, want cpa_process_not_found", unmatchedStatus.Products)
	}
}

func TestHardenedSecurityAndCorrectnessInvariants(t *testing.T) {
	t.Parallel()

	t.Run("CPAOnly Docker service refuses OMC even beside a running OMC container", func(t *testing.T) {
		daemon, engine := newFakeDaemon(t)
		keys := newSigner(t)
		daemon.addImage(OMC_REPOSITORY+":latest", "sha256:omc-old", "v1.0.0")
		daemon.addImage("eceasy/cli-proxy-api:latest", "sha256:cpa-old", "v8.1.30")
		omc := daemon.addContainer(containerSpec{name: "oh-my-cpa", image: OMC_REPOSITORY + ":latest"})
		daemon.addContainer(containerSpec{name: "cli-proxy-api", image: "eceasy/cli-proxy-api:latest"})

		svc := NewService(Options{
			Engine:       engine,
			Timing:       testTiming(),
			PublicKey:    keys.publicKey,
			CPAContainer: "cli-proxy-api",
			CPAOnly:      true,
			ControlToken: "cpa-only-token",
		})
		targets := svc.Targets(context.Background())
		if len(targets) != 1 || targets[0].Product != ProductCPA {
			t.Fatalf("CPAOnly targets = %+v, want only CPA", targets)
		}
		manifest, sig := keys.manifest("v1.1.0", OMC_REPOSITORY, TEST_DIGEST)
		_, err := svc.Start(context.Background(), ProductOMC, manifest, sig, "")
		var unavailable *UnavailableError
		if !errors.As(err, &unavailable) {
			t.Fatalf("expected UnavailableError for OMC on CPAOnly service, got %v", err)
		}
		if got := daemon.named("oh-my-cpa"); got == nil || got.ID != omc.ID {
			t.Fatalf("OMC container must remain untouched, got %+v", got)
		}

		// Without an explicit CPAContainer, CPAOnly must NOT discover an unrelated OMC
		// container or follow its OMCPA_CPA_BASE_URL hint; it must fall back directly to CPA image discovery.
		omc.Config["Env"] = []any{"OMCPA_CPA_BASE_URL=http://decoy-nginx:8317"}
		daemon.addImage("nginx:latest", "sha256:decoy", "1.27")
		daemon.addContainer(containerSpec{name: "decoy-nginx", image: "nginx:latest"})
		svcNoExplicit := NewService(Options{
			Engine:       engine,
			Timing:       testTiming(),
			SelfID:       omc.ID,
			CPAOnly:      true,
			ControlToken: "cpa-only-token",
		})
		noExplicitTargets := svcNoExplicit.Targets(context.Background())
		if len(noExplicitTargets) != 1 || noExplicitTargets[0].Product != ProductCPA || noExplicitTargets[0].Container != "cli-proxy-api" {
			t.Fatalf("CPAOnly without explicit container must ignore OMC env hint and resolve cli-proxy-api, got %+v", noExplicitTargets)
		}
	})

	t.Run("local Docker CPA rejects non-CPA container on configured port and unverified host-network CPA", func(t *testing.T) {
		daemon, _ := newFakeDaemon(t)
		daemon.addImage("nginx:latest", "sha256:nginx", "1.27")
		daemon.addImage("eceasy/cli-proxy-api:latest", "sha256:cpa-host", "v8.1.30")
		daemon.addContainer(containerSpec{
			name:  "reverse-proxy",
			image: "nginx:latest",
			ports: map[string][]PortBinding{"80/tcp": {{HostIP: "127.0.0.1", HostPort: "18317"}}},
		})
		hostCPA := daemon.addContainer(containerSpec{
			name:  "host-cpa",
			image: "eceasy/cli-proxy-api:latest",
		})
		hostCPA.HostConfig["NetworkMode"] = "host"
		hostCPA.Health = "healthy"

		nginxSvc := NewNativeService(NativeOptions{
			StateDir:            filepath.Join(t.TempDir(), "nginx"),
			ManageCPA:           true,
			AllowLocalDockerCPA: true,
			LocalDockerEndpoint: daemon.socketPath,
			CPABaseURL:          "http://127.0.0.1:18317",
		})
		st, err := nginxSvc.Status(context.Background())
		if err != nil || len(st.Products) != 1 || st.Products[0].Action != ActionUnavailable || st.Products[0].Container != "" {
			t.Fatalf("nginx on CPA port must not match as CPA: %+v err=%v", st, err)
		}

		hostSvc := NewNativeService(NativeOptions{
			StateDir:            filepath.Join(t.TempDir(), "host"),
			ManageCPA:           true,
			AllowLocalDockerCPA: true,
			LocalDockerEndpoint: daemon.socketPath,
			CPABaseURL:          "http://127.0.0.1:19999",
		})
		hostSt, err := hostSvc.Status(context.Background())
		if err != nil || len(hostSt.Products) != 1 || hostSt.Products[0].Action != ActionUnavailable {
			t.Fatalf("unverified host-network CPA on unrelated port must not auto-match: %+v err=%v", hostSt, err)
		}
	})

	t.Run("waitForNativeHealth rejects empty JSON, HTML, and mismatched version", func(t *testing.T) {
		var body string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)

		for _, bad := range []string{`{}`, `<html>ok</html>`, `{"status":"failed","version":"v1.1.0"}`, `{"status":"ok","version":"v1.0.0"}`} {
			body = bad
			if err := waitForNativeHealth(context.Background(), srv.URL, 150*time.Millisecond, nil, "v1.1.0"); err == nil {
				t.Fatalf("expected waitForNativeHealth to reject %q for expected v1.1.0", bad)
			}
		}
		body = `{"status":"ok","version":"v1.1.0"}`
		if err := waitForNativeHealth(context.Background(), srv.URL, time.Second, nil, "v1.1.0"); err != nil {
			t.Fatalf("expected valid healthz matching version to pass, got %v", err)
		}
	})

	t.Run("pending verify requires matching version on completion and retains retry record on restore failure", func(t *testing.T) {
		stateDir := filepath.Join(t.TempDir(), "state")
		exeDir := filepath.Join(t.TempDir(), "bin")
		if err := os.MkdirAll(exeDir, 0o755); err != nil {
			t.Fatal(err)
		}
		exePath := filepath.Join(exeDir, "oh-my-cpa")
		backupPath := exePath + nativeBackupSuffix
		if err := os.WriteFile(exePath, []byte("new"), 0o755); err != nil {
			t.Fatal(err)
		}
		pending := PendingNativeVerify{
			JobID:       "omc-pending-1",
			Product:     ProductOMC,
			ExePath:     exePath,
			BackupPath:  backupPath,
			FromVersion: "v1.0.0",
			ToVersion:   "v1.1.0",
			StartedAtMS: time.Now().UnixMilli(),
		}
		if err := WritePendingNativeVerify(stateDir, pending); err != nil {
			t.Fatal(err)
		}
		// Mismatched running version must NOT mark StageDone.
		CompletePendingNativeVerify(stateDir, "v1.0.0")
		job := ReadNativeJob(stateDir)
		if job == nil || job.Stage != StageFailed {
			t.Fatalf("version mismatch must record StageFailed, got %+v", job)
		}

		// Missing backup causes restore failure: must return false and retain pending-verify.json for retry.
		if err := WritePendingNativeVerify(stateDir, pending); err != nil {
			t.Fatal(err)
		}
		if RollbackPendingNativeVerify(stateDir, errors.New("boot error")) {
			t.Fatal("rollback must return false when restoreExecutable fails")
		}
		if stillPending, err := ReadPendingNativeVerify(stateDir); err != nil || stillPending == nil {
			t.Fatalf("pending-verify.json must be preserved on restore failure: %+v err=%v", stillPending, err)
		}
	})

	t.Run("TAR extraction cleans up destination file if a later entry fails", func(t *testing.T) {
		dir := t.TempDir()
		archivePath := filepath.Join(dir, "bad.tar.gz")
		f, err := os.Create(archivePath)
		if err != nil {
			t.Fatal(err)
		}
		gw := gzip.NewWriter(f)
		tw := tar.NewWriter(gw)
		payload := []byte("fake-bin")
		_ = tw.WriteHeader(&tar.Header{Name: "oh-my-cpa", Mode: 0o755, Size: int64(len(payload)), Typeflag: tar.TypeReg})
		_, _ = tw.Write(payload)
		_ = tw.WriteHeader(&tar.Header{Name: "../escape", Mode: 0o644, Size: 3, Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte("bad"))
		_ = tw.Close()
		_ = gw.Close()
		_ = f.Close()

		dst := filepath.Join(dir, "extracted")
		if err := ExtractBinaryFromArchive(archivePath, "oh-my-cpa", dst); err == nil {
			t.Fatal("expected traversal error")
		}
		if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("extracted binary must be cleaned up on later TAR entry error, stat err=%v", err)
		}
	})

	t.Run("CompositeManager exposes locally admitted job regardless of remote clock skew", func(t *testing.T) {
		primary := &stubManager{
			status: StatusResponse{
				ProxyPullSupported:  false,
				DirectPullSupported: false,
				Products:            []Target{{Product: ProductOMC, Action: ActionAvailable}},
				Job:                 &Job{ID: "omc-new", Product: ProductOMC, Stage: StageDone, StartedAtMS: 1000},
			},
			updateJob: Job{ID: "omc-new", Product: ProductOMC, Stage: StagePulling, StartedAtMS: 1000},
		}
		secondary := &stubManager{
			status: StatusResponse{
				ProxyPullSupported:  true,
				DirectPullSupported: true,
				Products:            []Target{{Product: ProductCPA, Action: ActionAvailable}},
				// Skewed future wall clock on remote CPA updater.
				Job: &Job{ID: "cpa-old-future-clock", Product: ProductCPA, Stage: StageDone, StartedAtMS: 999999999},
			},
		}
		comp := &CompositeManager{Primary: primary, CPA: secondary}
		if _, err := comp.Update(context.Background(), UpdateRequest{Product: ProductOMC}); err != nil {
			t.Fatalf("Update OMC: %v", err)
		}
		st, err := comp.Status(context.Background())
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		if st.Job == nil || st.Job.ID != "omc-new" {
			t.Fatalf("expected locally admitted OMC job despite skewed remote timestamp, got %+v", st.Job)
		}
		if len(st.Products) != 2 || st.Products[1].ProxyPullSupported == nil || !*st.Products[1].ProxyPullSupported {
			t.Fatalf("expected per-target proxy capability on CPA target, got %+v", st.Products)
		}
	})

	t.Run("explicit CPABinaryPath ignores unrelated listener PID", func(t *testing.T) {
		// Start an HTTP listener owned by this test binary (not named cli-proxy-api).
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })

		fakeBin := filepath.Join(t.TempDir(), "cli-proxy-api")
		if err := os.WriteFile(fakeBin, []byte("bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		svc := NewNativeService(NativeOptions{
			StateDir:      filepath.Join(t.TempDir(), "state"),
			ManageCPA:     true,
			CPABaseURL:    "http://" + ln.Addr().String(),
			CPABinaryPath: fakeBin,
		})
		disc := svc.discoverCPA(context.Background())
		if !disc.Found || disc.PID != 0 || disc.ExePath != fakeBin {
			t.Fatalf("explicit CPABinaryPath must not inherit unrelated listener PID: %+v", disc)
		}
	})
}
