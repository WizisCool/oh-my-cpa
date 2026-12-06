package api

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"unicode"

	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

// maxProviderBalanceKeyLength bounds the account key an operator may store for a balance read.
const maxProviderBalanceKeyLength = 512

var errProviderBalanceKeyInvalid = errors.New("balance key must be a single token without spaces")

// normalizeProviderBalanceKey trims an operator-entered balance key and refuses one that cannot
// be an HTTP bearer token. An empty result is a request to clear the stored key.
func normalizeProviderBalanceKey(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > maxProviderBalanceKeyLength || strings.IndexFunc(trimmed, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) >= 0 {
		return "", errProviderBalanceKeyInvalid
	}
	return trimmed, nil
}

// sealProviderBalanceKey encrypts a balance key for the positional overlay. The overlay is a
// string map that moves with the provider's other metadata, so the sealed value is one string:
// the nonce and the ciphertext, each base64, joined by a dot.
func (h *Handler) sealProviderBalanceKey(key string) (string, error) {
	if h.cipher == nil {
		return "", errors.New("balance key storage is unavailable")
	}
	ciphertext, nonce, err := h.cipher.Encrypt([]byte(key))
	if err != nil {
		return "", errors.New("seal balance key")
	}
	return base64.RawStdEncoding.EncodeToString(nonce) + "." + base64.RawStdEncoding.EncodeToString(ciphertext), nil
}

func (h *Handler) openProviderBalanceKey(sealed string) (string, bool) {
	if h.cipher == nil {
		return "", false
	}
	encodedNonce, encodedCiphertext, ok := strings.Cut(sealed, ".")
	if !ok {
		return "", false
	}
	nonce, err := base64.RawStdEncoding.DecodeString(encodedNonce)
	if err != nil {
		return "", false
	}
	ciphertext, err := base64.RawStdEncoding.DecodeString(encodedCiphertext)
	if err != nil {
		return "", false
	}
	plain, err := h.cipher.Decrypt(ciphertext, nonce)
	if err != nil || len(plain) == 0 {
		return "", false
	}
	return string(plain), true
}

// loadProviderBalanceKeys returns every stored balance key in plaintext, keyed by positional
// provider id. A value that no longer opens (a rotated master key) is left out, which turns the
// provider's balance off until the operator enters the key again. An error means the overlay
// itself could not be read, which says nothing about which keys exist.
func (h *Handler) loadProviderBalanceKeys(ctx context.Context) (map[string]string, error) {
	sealed, err := h.loadStringPreference(ctx, repository.PreferenceProviderBalanceKeys)
	if err != nil {
		return nil, err
	}
	keys := make(map[string]string, len(sealed))
	for id, value := range sealed {
		if key, ok := h.openProviderBalanceKey(value); ok {
			keys[id] = key
		}
	}
	return keys, nil
}

// resolveGroupedBalanceKey resolves the OpenRouter account key for a grouped
// connection. The anchor row's stored key is authoritative; when absent, a
// single unambiguous legacy key stored on continuation member(s) is reused.
// Distinct keys across continuation members report ambiguous == true so callers
// never silently pick one or expose either secret.
func resolveGroupedBalanceKey(memberIDs []string, keys map[string]string) (key string, ambiguous bool) {
	if len(memberIDs) == 0 || len(keys) == 0 {
		return "", false
	}
	if anchorKey := keys[memberIDs[0]]; anchorKey != "" {
		return anchorKey, false
	}
	found := ""
	for _, id := range memberIDs[1:] {
		candidate := keys[id]
		if candidate == "" {
			continue
		}
		if found == "" {
			found = candidate
		} else if found != candidate {
			return "", true
		}
	}
	return found, false
}

// attachProviderBalanceKeyMasks reports, for each provider, whether a balance key is stored and
// its mask. The key itself never leaves the server. For grouped connections, the anchor row's
// stored key is authoritative and a single unambiguous legacy continuation key is preserved.
func attachProviderBalanceKeyMasks(items []ProviderItemDTO, keys map[string]string) {
	for index := range items {
		memberIDs := items[index].ConnectionMemberIDs
		if len(memberIDs) == 0 {
			memberIDs = []string{items[index].ID}
		}
		if key, ambiguous := resolveGroupedBalanceKey(memberIDs, keys); key != "" && !ambiguous {
			items[index].BalanceKeyConfigured = true
			items[index].BalanceKeyMask = security.MaskSecret(key)
		}
	}
}
