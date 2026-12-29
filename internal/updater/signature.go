package updater

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// releasePublicKey is the base64 ed25519 public key release manifests are signed
// for. Its private half exists only as the release workflow's signing secret
// (docs/dev/releasing.md). While the file is empty no manifest verifies, so no console
// update of OMC can be applied: an unsigned image is refused rather than installed on
// trust.
//
//go:embed release_public_key.txt
var releasePublicKey string

// ReleasePublicKey returns the compiled-in base64 Ed25519 release public key.
func ReleasePublicKey() string {
	return strings.TrimSpace(releasePublicKey)
}

// MANIFEST_SCHEMA is the manifest layout this build reads.
const MANIFEST_SCHEMA = 1

// TOKEN_LABEL domain-separates the control token from every other value derived from
// the master key.
const TOKEN_LABEL = "oh-my-cpa updater control v1"

// ErrSignature is returned for a manifest that is unsigned, altered, or signed by
// another key.
var ErrSignature = errors.New("the release manifest signature is not valid")

// ErrManifestMissingNative is returned when a signed release manifest does not cover
// the host platform's native archive (for example, a release published before native
// manifest signing).
var ErrManifestMissingNative = errors.New("the release manifest does not include a signed native package for this platform")

var digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// NativeAsset names one signed platform archive inside a release manifest.
type NativeAsset struct {
	Asset  string `json:"asset"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Binary string `json:"binary"`
}

// Manifest names the image and optional native archives a release was published as.
// It is what the signature covers: a release whose tag or assets were replaced still
// cannot point an install at artifacts the maintainers did not build.
type Manifest struct {
	Schema  int    `json:"schema"`
	Version string `json:"version"`
	Image   struct {
		Repository string `json:"repository"`
		Digest     string `json:"digest"`
	} `json:"image"`
	Native map[string]NativeAsset `json:"native,omitempty"`
}

// NativeTarget returns the signed native archive metadata for goos/goarch.
func (m Manifest) NativeTarget(goos, goarch string) (NativeAsset, bool) {
	if len(m.Native) == 0 {
		return NativeAsset{}, false
	}
	asset, ok := m.Native[strings.TrimSpace(goos)+"/"+strings.TrimSpace(goarch)]
	return asset, ok
}

func isSafeManifestFilename(name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return false
	}
	return !strings.ContainsAny(trimmed, `/\`)
}

// VerifyManifest checks the signature over the exact manifest bytes and then decodes
// them. Decoding first would mean parsing input nobody has vouched for.
func VerifyManifest(publicKey string, manifest []byte, signature string) (Manifest, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(publicKey))
	if err != nil || len(key) != ed25519.PublicKeySize {
		return Manifest{}, fmt.Errorf("%w: this build carries no release key", ErrSignature)
	}
	decodedSignature, err := base64.StdEncoding.DecodeString(strings.TrimSpace(signature))
	if err != nil || !ed25519.Verify(ed25519.PublicKey(key), manifest, decodedSignature) {
		return Manifest{}, ErrSignature
	}
	var parsed Manifest
	if err := json.Unmarshal(manifest, &parsed); err != nil {
		return Manifest{}, fmt.Errorf("read the release manifest: %w", err)
	}
	if parsed.Schema != MANIFEST_SCHEMA {
		return Manifest{}, fmt.Errorf("release manifest schema %d is not supported", parsed.Schema)
	}
	if !digestPattern.MatchString(parsed.Image.Digest) || strings.TrimSpace(parsed.Image.Repository) == "" {
		return Manifest{}, errors.New("the release manifest does not name an image digest")
	}
	for target, asset := range parsed.Native {
		if !isSafeManifestFilename(asset.Asset) || !isSafeManifestFilename(asset.Binary) {
			return Manifest{}, fmt.Errorf("release manifest native target %q has an invalid filename", target)
		}
		if !digestPattern.MatchString(asset.SHA256) || asset.Size <= 0 {
			return Manifest{}, fmt.Errorf("release manifest native target %q has an invalid digest or size", target)
		}
	}
	return parsed, nil
}

// ControlToken derives the bearer token of the control interface from the console's
// master key.
//
// The console computes it from its own configuration and the updater from the console
// container's environment, which it can read through the daemon. Neither side needs a
// new setting, which is what lets an existing deployment gain updates without an edit
// to its Compose file.
func ControlToken(masterKey string) string {
	trimmed := strings.TrimSpace(masterKey)
	if trimmed == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(trimmed))
	mac.Write([]byte(TOKEN_LABEL))
	return hex.EncodeToString(mac.Sum(nil))
}
