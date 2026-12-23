package operations

import (
	"context"
	"errors"
	"strings"

	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

type Key struct {
	Index       int    `json:"index"`
	Fingerprint string `json:"fingerprint"`
	Mask        string `json:"mask"`
	Alias       string `json:"alias"`
	Version     int64  `json:"version"`
}
type Keys struct {
	Items    []Key  `json:"items"`
	Revision string `json:"revision"`
}

func (s *Service) ListKeys(ctx context.Context, _ Empty) (Keys, error) {
	client, err := s.Client(ctx)
	if err != nil {
		return Keys{}, err
	}
	keys, err := client.ClientAPIKeys(ctx)
	if err != nil {
		return Keys{}, err
	}
	aliases, err := s.Repo.ListClientKeyAliases(ctx, "default")
	if err != nil {
		return Keys{}, err
	}
	result := Keys{Items: []Key{}, Revision: s.revision(keys)}
	if len(keys) > 100 {
		return Keys{}, errors.New("tool_result_too_large")
	}
	for index, key := range keys {
		fingerprint, err := s.Repo.UsageClientKeyFingerprint(strings.TrimSpace(key))
		if err != nil {
			return Keys{}, err
		}
		alias := aliases[fingerprint]
		result.Items = append(result.Items, Key{index, fingerprint, security.MaskSecret(key), safeLabel(alias.Alias), alias.Version})
	}
	return result, nil
}
func (s *Service) CreateKey(ctx context.Context, secret, revision string) (int, error) {
	secret = strings.TrimSpace(secret)
	if len(secret) == 0 || len(secret) > 8192 {
		return 0, errors.New("secret_required")
	}
	release, err := s.lock(ctx)
	if err != nil {
		return 0, err
	}
	defer release()
	client, err := s.Client(ctx)
	if err != nil {
		return 0, err
	}
	keys, err := client.ClientAPIKeys(ctx)
	if err != nil {
		return 0, err
	}
	if err = s.checkRevision(keys, revision); err != nil {
		return 0, err
	}
	for _, key := range keys {
		if key == secret {
			return 0, errors.New("resource_conflict")
		}
	}
	if err = client.UpdateClientAPIKeys(ctx, append(keys, secret)); err != nil {
		return 0, configWriteOutcome(err)
	}
	return len(keys), nil
}
func (s *Service) DeleteKey(ctx context.Context, index int, fingerprint, revision string) error {
	release, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer release()
	client, err := s.Client(ctx)
	if err != nil {
		return err
	}
	keys, err := client.ClientAPIKeys(ctx)
	if err != nil {
		return err
	}
	if index < 0 || index >= len(keys) {
		return errors.New("resource_missing")
	}
	if err = s.checkRevision(keys, revision); err != nil {
		return err
	}
	if fingerprint != "" {
		actual, err := s.Repo.UsageClientKeyFingerprint(strings.TrimSpace(keys[index]))
		if err != nil {
			return err
		}
		if actual != fingerprint {
			return errors.New("resource_conflict")
		}
	}
	if err = client.UpdateClientAPIKeys(ctx, append(keys[:index:index], keys[index+1:]...)); err != nil {
		return configWriteOutcome(err)
	}
	return nil
}

type KeyTarget struct {
	Index       int    `json:"index"`
	Fingerprint string `json:"fingerprint"`
}
