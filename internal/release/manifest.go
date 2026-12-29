package release

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// Names of the signed release manifest's two attachments and checksum manifest.
const (
	ManifestAssetName  = "release-manifest.json"
	SignatureAssetName = "release-manifest.json.sig"
	ChecksumsAssetName = "checksums.txt"
)

// GitHubDownloadHost serves release attachments, and answers with a redirect to one of
// assetRedirectHosts.
const GitHubDownloadHost = "github.com"

// maxManifestBytes bounds small metadata reads (manifest, signature, checksums.txt).
const maxManifestBytes = 64 << 10

// DefaultMaxArchiveBytes caps downloaded native release archives (128 MiB).
const DefaultMaxArchiveBytes int64 = 128 << 20

// assetDownloadTimeout bounds downloading a full native release archive.
const assetDownloadTimeout = 15 * time.Minute

var hexSHA256Pattern = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

// assetRedirectHosts are where GitHub stores release attachments. The list is closed
// for the reason restrictRedirects exists: a redirect must not be able to send this
// process to a host nobody named. It is not what makes a manifest trustworthy - the
// signature the updater verifies is - so a host missing here costs availability, never
// integrity.
var assetRedirectHosts = map[string]bool{
	"objects.githubusercontent.com":        true,
	"release-assets.githubusercontent.com": true,
}

// ErrManifestMissing means a release carries no signed manifest: it predates console
// updates, or its publication did not finish.
var ErrManifestMissing = errors.New("the release has no signed manifest")

// ErrAssetMissing means a release does not publish the requested attachment.
var ErrAssetMissing = errors.New("the release asset does not exist")

// ManifestClient downloads a release's signed manifest, checksums, and native archives.
type ManifestClient struct {
	httpClient     *http.Client
	downloadClient *http.Client
	baseURL        string
}

// NewManifestClient returns a client for GitHub's release downloads.
func NewManifestClient() *ManifestClient {
	return NewManifestClientWithTransport(nil, "")
}

// NewManifestClientWithTransport returns a client using the supplied transport and optional
// base URL. An empty base URL retains the fixed production host.
func NewManifestClientWithTransport(transport http.RoundTripper, baseURL string) *ManifestClient {
	return &ManifestClient{
		httpClient: &http.Client{
			Timeout:       requestTimeout,
			Transport:     transport,
			CheckRedirect: restrictAssetRedirects,
		},
		downloadClient: &http.Client{
			Timeout:       assetDownloadTimeout,
			Transport:     transport,
			CheckRedirect: restrictAssetRedirects,
		},
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
	}
}

func restrictAssetRedirects(request *http.Request, via []*http.Request) error {
	if len(via) >= 3 {
		return errors.New("release download redirected too many times")
	}
	if request.URL.Scheme != "https" || !assetRedirectHosts[request.URL.Hostname()] {
		return fmt.Errorf("release download redirected to %s, which is not a release asset host", request.URL.Host)
	}
	return nil
}

func validateAssetFilename(name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed == "." || trimmed == ".." || strings.ContainsAny(trimmed, `/\`) {
		return fmt.Errorf("invalid release asset name %q", name)
	}
	return nil
}

// FetchManifest returns the exact bytes of a release's manifest and its signature. The
// bytes are passed on untouched: the signature covers them as published, and this
// process is not the one that decides whether to trust them.
func (c *ManifestClient) FetchManifest(ctx context.Context, repository, tag string) ([]byte, string, error) {
	if err := ValidateRepository(repository); err != nil {
		return nil, "", err
	}
	if _, err := ParseVersion(tag); err != nil {
		return nil, "", fmt.Errorf("release tag is not a release version: %w", err)
	}
	manifest, err := c.fetchAsset(ctx, repository, tag, ManifestAssetName)
	if err != nil {
		return nil, "", err
	}
	signature, err := c.fetchAsset(ctx, repository, tag, SignatureAssetName)
	if err != nil {
		return nil, "", err
	}
	return manifest, strings.TrimSpace(string(signature)), nil
}

// FetchChecksums downloads and parses a release's checksums.txt into a map of
// asset filename -> "sha256:<lowercase-hex>".
func (c *ManifestClient) FetchChecksums(ctx context.Context, repository, tag string) (map[string]string, error) {
	if err := ValidateRepository(repository); err != nil {
		return nil, err
	}
	if _, err := ParseVersion(tag); err != nil {
		return nil, fmt.Errorf("release tag is not a release version: %w", err)
	}
	raw, err := c.fetchAsset(ctx, repository, tag, ChecksumsAssetName)
	if err != nil {
		if errors.Is(err, ErrManifestMissing) {
			return nil, ErrAssetMissing
		}
		return nil, err
	}
	return ParseChecksums(raw)
}

// ParseChecksums parses standard sha256sum / shasum output lines ("<hex>  <filename>").
func ParseChecksums(raw []byte) (map[string]string, error) {
	checksums := make(map[string]string)
	scanner := bufio.NewScanner(strings.NewReader(string(raw)))
	scanner.Buffer(make([]byte, 0, 4096), maxManifestBytes)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 || !hexSHA256Pattern.MatchString(fields[0]) {
			return nil, fmt.Errorf("invalid checksums.txt line")
		}
		name := strings.TrimPrefix(fields[1], "*")
		if err := validateAssetFilename(name); err != nil {
			return nil, err
		}
		if _, exists := checksums[name]; exists {
			return nil, fmt.Errorf("duplicate checksum entry for %s", name)
		}
		checksums[name] = "sha256:" + strings.ToLower(fields[0])
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read checksums.txt: %w", err)
	}
	if len(checksums) == 0 {
		return nil, errors.New("checksums.txt contains no entries")
	}
	return checksums, nil
}

// DownloadAsset streams a release attachment to destinationPath while computing its
// SHA-256 digest and enforcing maxBytes. On any error, the partial file is removed.
func (c *ManifestClient) DownloadAsset(ctx context.Context, repository, tag, assetName, destinationPath string, maxBytes int64) (string, int64, error) {
	if err := ValidateRepository(repository); err != nil {
		return "", 0, err
	}
	if _, err := ParseVersion(tag); err != nil {
		return "", 0, fmt.Errorf("release tag is not a release version: %w", err)
	}
	if err := validateAssetFilename(assetName); err != nil {
		return "", 0, err
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxArchiveBytes
	}
	base := c.baseURL
	if base == "" {
		base = "https://" + GitHubDownloadHost
	}
	target := base + "/" + repository + "/releases/download/" + url.PathEscape(strings.TrimSpace(tag)) + "/" + url.PathEscape(strings.TrimSpace(assetName))
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", 0, fmt.Errorf("build release download: %w", err)
	}
	request.Header.Set("User-Agent", userAgent)
	client := c.downloadClient
	if client == nil {
		client = c.httpClient
	}
	response, err := client.Do(request)
	if err != nil {
		return "", 0, fmt.Errorf("download %s: %w", assetName, err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return "", 0, ErrAssetMissing
	}
	if response.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("download %s: status %d", assetName, response.StatusCode)
	}
	if response.ContentLength > maxBytes {
		return "", 0, fmt.Errorf("%s exceeds the size limit", assetName)
	}

	file, err := os.OpenFile(destinationPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", 0, fmt.Errorf("create download file: %w", err)
	}
	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(file, hasher), io.LimitReader(response.Body, maxBytes+1))
	closeErr := file.Close()
	if copyErr != nil {
		_ = os.Remove(destinationPath)
		return "", 0, fmt.Errorf("download %s: %w", assetName, copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(destinationPath)
		return "", 0, fmt.Errorf("write %s: %w", assetName, closeErr)
	}
	if written == 0 {
		_ = os.Remove(destinationPath)
		return "", 0, fmt.Errorf("%s is empty", assetName)
	}
	if written > maxBytes {
		_ = os.Remove(destinationPath)
		return "", 0, fmt.Errorf("%s exceeds the size limit", assetName)
	}
	return "sha256:" + hex.EncodeToString(hasher.Sum(nil)), written, nil
}

func (c *ManifestClient) fetchAsset(ctx context.Context, repository, tag, name string) ([]byte, error) {
	base := c.baseURL
	if base == "" {
		base = "https://" + GitHubDownloadHost
	}
	target := base + "/" + repository + "/releases/download/" + url.PathEscape(strings.TrimSpace(tag)) + "/" + url.PathEscape(strings.TrimSpace(name))
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("build release download: %w", err)
	}
	request.Header.Set("User-Agent", userAgent)
	response, err := c.httpClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", name, err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return nil, ErrManifestMissing
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: status %d", name, response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxManifestBytes+1))
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", name, err)
	}
	if len(body) > maxManifestBytes {
		return nil, fmt.Errorf("%s exceeds the size limit", name)
	}
	return body, nil
}
