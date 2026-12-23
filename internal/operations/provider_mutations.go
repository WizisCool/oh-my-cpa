package operations

import (
	"errors"
	"net/url"
	"strings"
)

type ProviderModel struct {
	OpenAPI string `json:"openapi,omitempty"`
	Name    string `json:"name"`
	Alias   string `json:"alias,omitempty"`
}
type ProviderMutation struct {
	OpenAPI         string           `json:"openapi,omitempty"`
	OpenAPILocation *string          `json:"openapi_location,omitempty"`
	ID              string           `json:"id,omitempty"`
	Family          string           `json:"family,omitempty"`
	Name            *string          `json:"name,omitempty"`
	BaseURL         *string          `json:"base_url,omitempty"`
	Prefix          *string          `json:"prefix,omitempty"`
	Models          *[]ProviderModel `json:"models,omitempty"`
	Priority        *int             `json:"priority,omitempty"`
}
type ProviderMutationResult struct {
	ID string `json:"id"`
}

func (input ProviderMutation) Validate(isCreate bool) error {
	if !validOpenAPIOverride(input.OpenAPI) {
		return errors.New("invalid_parameters")
	}
	if input.OpenAPILocation != nil {
		if len(*input.OpenAPILocation) > 64 {
			return errors.New("invalid_parameters")
		}
		for _, char := range *input.OpenAPILocation {
			if (char < 'a' || char > 'z') && (char < '0' || char > '9') && char != '-' {
				return errors.New("invalid_parameters")
			}
		}
	}
	if isCreate && (input.ID != "" || input.Name == nil || strings.TrimSpace(*input.Name) == "" || input.BaseURL == nil) {
		return errors.New("invalid_parameters")
	}
	if !isCreate && input.ID == "" {
		return errors.New("invalid_parameters")
	}
	if input.Name != nil && (len(*input.Name) > 256 || strings.TrimSpace(*input.Name) == "") {
		return errors.New("invalid_parameters")
	}
	if input.Prefix != nil && len(*input.Prefix) > 256 {
		return errors.New("invalid_parameters")
	}
	if input.Models != nil {
		if len(*input.Models) > 100 {
			return errors.New("invalid_parameters")
		}
		for _, model := range *input.Models {
			if !validOpenAPIOverride(model.OpenAPI) || model.Name == "" || len(model.Name) > 512 || len(model.Alias) > 512 {
				return errors.New("invalid_parameters")
			}
		}
	}
	if input.BaseURL != nil {
		parsed, err := url.Parse(*input.BaseURL)
		if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Scheme != "https" && parsed.Scheme != "http" {
			return errors.New("invalid_parameters")
		}
	}
	return nil
}

func validOpenAPIOverride(value string) bool {
	return value == "" || value == "inherit" || value == "enabled" || value == "disabled"
}

func (input ProviderMutation) openapiApplicable(family string) bool {
	if family == "vertex" {
		return true
	}
	if input.OpenAPI != "" || input.OpenAPILocation != nil {
		return false
	}
	if input.Models != nil {
		for _, model := range *input.Models {
			if model.OpenAPI != "" {
				return false
			}
		}
	}
	return true
}
