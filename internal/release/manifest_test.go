package release

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFetchManifestReturnsThePublishedBytes(t *testing.T) {
	requested := make([]string, 0, 2)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requested = append(requested, request.URL.Path)
		switch {
		case strings.HasSuffix(request.URL.Path, "/v1.2.3/"+ManifestAssetName):
			_, _ = writer.Write([]byte("{\n  \"schema\": 1\n}\n"))
		case strings.HasSuffix(request.URL.Path, "/v1.2.3/"+SignatureAssetName):
			_, _ = writer.Write([]byte("c2lnbmF0dXJl\n"))
		default:
			http.NotFound(writer, request)
		}
	}))
	t.Cleanup(server.Close)
	client := NewManifestClientWithTransport(http.DefaultTransport, server.URL)

	manifest, signature, err := client.FetchManifest(context.Background(), "WizisCool/oh-my-cpa", "v1.2.3")
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	// The signature covers the bytes as published, so not even whitespace may change.
	if string(manifest) != "{\n  \"schema\": 1\n}\n" || signature != "c2lnbmF0dXJl" {
		t.Errorf("manifest = %q signature = %q", manifest, signature)
	}
	if requested[0] != "/WizisCool/oh-my-cpa/releases/download/v1.2.3/"+ManifestAssetName {
		t.Errorf("path = %q", requested[0])
	}

	if _, _, err := client.FetchManifest(context.Background(), "WizisCool/oh-my-cpa", "v1.2.4"); !errors.Is(err, ErrManifestMissing) {
		t.Errorf("a release without a manifest is reported as such: %v", err)
	}
	before := len(requested)
	for _, tag := range []string{"../../../other/repo", "latest", "v1.2.3-rc1"} {
		if _, _, err := client.FetchManifest(context.Background(), "WizisCool/oh-my-cpa", tag); err == nil {
			t.Errorf("tag %q must be refused", tag)
		}
	}
	if _, _, err := client.FetchManifest(context.Background(), "not a repository", "v1.2.3"); err == nil {
		t.Errorf("an invalid repository must be refused")
	}
	if len(requested) != before {
		t.Errorf("a refused tag or repository must not reach the network")
	}
}

func TestAssetRedirectsStayOnReleaseAssetHosts(t *testing.T) {
	redirect := func(target string) error {
		parsed, err := url.Parse(target)
		if err != nil {
			t.Fatal(err)
		}
		return restrictAssetRedirects(&http.Request{URL: parsed}, []*http.Request{{}})
	}
	if err := redirect("https://release-assets.githubusercontent.com/asset?token=x"); err != nil {
		t.Errorf("GitHub's asset store must be followed: %v", err)
	}
	for _, target := range []string{
		"http://release-assets.githubusercontent.com/asset",
		"https://example.com/asset",
		"https://release-assets.githubusercontent.com.example.com/asset",
		"https://169.254.169.254/latest/meta-data",
	} {
		if err := redirect(target); err == nil {
			t.Errorf("redirect to %s must be refused", target)
		}
	}
}

func TestFetchChecksumsAndDownloadAsset(t *testing.T) {
	t.Parallel()
	payload := []byte("synthetic release archive bytes")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case strings.HasSuffix(request.URL.Path, "/v8.1.40/checksums.txt"):
			_, _ = writer.Write([]byte(hexSum + "  CLIProxyAPI_8.1.40_windows_amd64.zip\n"))
		case strings.HasSuffix(request.URL.Path, "/v8.1.40/CLIProxyAPI_8.1.40_windows_amd64.zip"):
			_, _ = writer.Write(payload)
		default:
			http.NotFound(writer, request)
		}
	}))
	t.Cleanup(server.Close)

	client := NewManifestClientWithTransport(http.DefaultTransport, server.URL)
	checksums, err := client.FetchChecksums(context.Background(), "router-for-me/CLIProxyAPI", "v8.1.40")
	if err != nil {
		t.Fatalf("FetchChecksums: %v", err)
	}
	if got := checksums["CLIProxyAPI_8.1.40_windows_amd64.zip"]; got != "sha256:"+hexSum {
		t.Fatalf("checksum = %q, want sha256:%s", got, hexSum)
	}

	dest := filepath.Join(t.TempDir(), "archive.zip")
	gotDigest, gotSize, err := client.DownloadAsset(context.Background(), "router-for-me/CLIProxyAPI", "v8.1.40", "CLIProxyAPI_8.1.40_windows_amd64.zip", dest, 1024)
	if err != nil {
		t.Fatalf("DownloadAsset: %v", err)
	}
	if gotDigest != "sha256:"+hexSum || gotSize != int64(len(payload)) {
		t.Fatalf("downloaded digest=%q size=%d", gotDigest, gotSize)
	}
	disk, err := os.ReadFile(dest)
	if err != nil || string(disk) != string(payload) {
		t.Fatalf("disk content mismatch: %q %v", disk, err)
	}

	// Oversized download must fail and remove the partial file.
	tooSmall := filepath.Join(t.TempDir(), "too-small.zip")
	if _, _, err := client.DownloadAsset(context.Background(), "router-for-me/CLIProxyAPI", "v8.1.40", "CLIProxyAPI_8.1.40_windows_amd64.zip", tooSmall, 4); err == nil {
		t.Fatal("oversized download must fail")
	}
	if _, err := os.Stat(tooSmall); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("oversized partial file must be removed: %v", err)
	}

	// Path traversal in asset name or checksums.txt must be refused.
	if _, _, err := client.DownloadAsset(context.Background(), "router-for-me/CLIProxyAPI", "v8.1.40", "../evil.zip", dest, 1024); err == nil {
		t.Fatal("traversal asset name must be refused")
	}
	if _, err := ParseChecksums([]byte(hexSum + "  ../evil.zip\n")); err == nil {
		t.Fatal("traversal checksum entry must be refused")
	}
}
