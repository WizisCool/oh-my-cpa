package management

import (
	"maps"
	"slices"
)

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneWireExtras(src wireExtras) wireExtras {
	if src == nil {
		return nil
	}
	dst := make(wireExtras, len(src))
	for k, v := range src {
		dst[k] = slices.Clone(v)
	}
	return dst
}

// Clone returns a deep copy of ConnectionPoolConfig preserving wire extras and
// explicit null markers.
func (p *ConnectionPoolConfig) Clone() *ConnectionPoolConfig {
	if p == nil {
		return nil
	}
	return &ConnectionPoolConfig{
		Enabled:             clonePtr(p.Enabled),
		IdleConnTimeout:     clonePtr(p.IdleConnTimeout),
		MaxIdleConnsPerHost: clonePtr(p.MaxIdleConnsPerHost),
		extra:               cloneWireExtras(p.extra),
		nullFields:          cloneWireExtras(p.nullFields),
	}
}

func (r RequestScopedErrorRule) clone() RequestScopedErrorRule {
	out := r
	out.Match = slices.Clone(r.Match)
	out.MatchRegex = slices.Clone(r.MatchRegex)
	out.extra = cloneWireExtras(r.extra)
	return out
}

func cloneRequestScopedErrorRules(src []RequestScopedErrorRule) []RequestScopedErrorRule {
	if src == nil {
		return nil
	}
	out := make([]RequestScopedErrorRule, len(src))
	for i := range src {
		out[i] = src[i].clone()
	}
	return out
}

func (m ModelAlias) clone() ModelAlias {
	out := m
	out.OpenAPI = clonePtr(m.OpenAPI)
	if m.Thinking != nil {
		t := *m.Thinking
		t.Levels = slices.Clone(m.Thinking.Levels)
		out.Thinking = &t
	}
	out.InputModalities = slices.Clone(m.InputModalities)
	out.OutputModalities = slices.Clone(m.OutputModalities)
	out.extra = cloneWireExtras(m.extra)
	return out
}

func cloneModelAliases(src []ModelAlias) []ModelAlias {
	if src == nil {
		return nil
	}
	out := make([]ModelAlias, len(src))
	for i := range src {
		out[i] = src[i].clone()
	}
	return out
}

func (e APIKeyEntry) clone() APIKeyEntry {
	out := e
	out.ConnectionPool = e.ConnectionPool.Clone()
	out.Weight = clonePtr(e.Weight)
	out.extra = cloneWireExtras(e.extra)
	return out
}

func cloneConfigKeyPool(src *configKeyPool) *configKeyPool {
	if src == nil {
		return nil
	}
	return &configKeyPool{
		group:         src.group.Clone(),
		override:      src.override.Clone(),
		rawGroup:      cloneAnyValue(src.rawGroup),
		rawOverride:   cloneAnyValue(src.rawOverride),
		hasGroup:      src.hasGroup,
		hasOverride:   src.hasOverride,
		isGroupEdited: src.isGroupEdited,
		groupName:     src.groupName,
		groupSize:     src.groupSize,
	}
}

func cloneConfigAPIKeyBase(k ConfigAPIKey) ConfigAPIKey {
	out := k
	out.ConnectionPool = k.ConnectionPool.Clone()
	out.OpenAPI = clonePtr(k.OpenAPI)
	out.Headers = maps.Clone(k.Headers)
	out.Models = cloneModelAliases(k.Models)
	out.ExcludedModels = slices.Clone(k.ExcludedModels)
	out.Priority = clonePtr(k.Priority)
	out.Weight = clonePtr(k.Weight)
	out.DisableCooling = clonePtr(k.DisableCooling)
	out.RequestRetry = clonePtr(k.RequestRetry)
	out.RequestScopedErrors = cloneRequestScopedErrorRules(k.RequestScopedErrors)
	out.DisableCodexCloaking = clonePtr(k.DisableCodexCloaking)
	out.DisableImageGeneration = clonePtr(k.DisableImageGeneration)
	out.extra = cloneWireExtras(k.extra)
	out.pool = nil
	out.runtimeView = nil
	return out
}

// Clone returns an isolated deep copy of ConfigAPIKey, including unexported
// wire extras and runtime metadata, without JSON round-tripping.
func (k ConfigAPIKey) Clone() ConfigAPIKey {
	out := cloneConfigAPIKeyBase(k)
	out.CopyRuntimeMetadataFrom(k)
	return out
}

// CloneConfigAPIKeys returns an isolated deep copy of entries.
func CloneConfigAPIKeys(entries []ConfigAPIKey) []ConfigAPIKey {
	if entries == nil {
		return nil
	}
	out := make([]ConfigAPIKey, len(entries))
	for i := range entries {
		out[i] = entries[i].Clone()
	}
	return out
}

func cloneOpenAICompatibilityBase(o OpenAICompatibility) OpenAICompatibility {
	out := o
	out.ConnectionPool = o.ConnectionPool.Clone()
	out.Priority = clonePtr(o.Priority)
	out.DisableCooling = clonePtr(o.DisableCooling)
	if o.APIKeyEntries != nil {
		out.APIKeyEntries = make([]APIKeyEntry, len(o.APIKeyEntries))
		for i := range o.APIKeyEntries {
			out.APIKeyEntries[i] = o.APIKeyEntries[i].clone()
		}
	}
	out.LegacyAPIKeys = slices.Clone(o.LegacyAPIKeys)
	out.Models = cloneModelAliases(o.Models)
	out.Headers = maps.Clone(o.Headers)
	out.RequestRetry = clonePtr(o.RequestRetry)
	out.RequestScopedErrors = cloneRequestScopedErrorRules(o.RequestScopedErrors)
	out.extra = cloneWireExtras(o.extra)
	out.runtimeView = nil
	return out
}

// Clone returns an isolated deep copy of OpenAICompatibility, including
// unexported wire extras and runtime metadata, without JSON round-tripping.
func (o OpenAICompatibility) Clone() OpenAICompatibility {
	out := cloneOpenAICompatibilityBase(o)
	out.CopyRuntimeMetadataFrom(o)
	return out
}

// CloneOpenAICompatibility returns an isolated deep copy of entries.
func CloneOpenAICompatibility(entries []OpenAICompatibility) []OpenAICompatibility {
	if entries == nil {
		return nil
	}
	out := make([]OpenAICompatibility, len(entries))
	for i := range entries {
		out[i] = entries[i].Clone()
	}
	return out
}
