package operations

import (
	"context"
	"errors"
)

type Provider struct {
	OpenAPI         string          `json:"openapi,omitempty"`
	OpenAPILocation *string         `json:"openapi_location,omitempty"`
	ModelEntries    []ProviderModel `json:"model_entries,omitempty"`
	ID              string          `json:"id"`
	Family          string          `json:"family"`
	Index           int             `json:"index"`
	Name            string          `json:"name"`
	UpstreamName    string          `json:"upstream_name"`
	AuthIndex       string          `json:"auth_index"`
	IsDisabled      bool            `json:"is_disabled"`
	Models          []string        `json:"models"`
	Revision        string          `json:"revision"`
}
type ProviderStatus struct {
	ID         string `json:"id"`
	IsDisabled bool   `json:"is_disabled"`
}

func (s *Service) FindProvider(ctx context.Context, id string) (Provider, error) {
	items, err := s.ListProviders(ctx)
	if err != nil {
		return Provider{}, err
	}
	for _, item := range items {
		if item.ID == id {
			return item, nil
		}
	}
	return Provider{}, errors.New("resource_missing")
}
