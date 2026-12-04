import React from 'react';

import { ModelMark } from '../../../shared/components/ModelMark';
import type { PluginOAuthLogos } from '../../../shared/types/pluginOAuthProviders';
import {
  resolveProviderInfo,
  type CredentialIndex,
  type ProviderLookupEntry,
  type ProviderResolutionArchive,
} from '../../../shared/types/usageEventIdentity';
import type { EventFilterKey } from '../../../shared/types/usageEventQuery';
import type { UsageEvent } from '../../../shared/types/usageEvents';
import { ProviderBrandIcon } from '../../../shared/components/LobeIcon';
import './requestMarks.css';

const MARK_SIZE = 16;

export interface FacetMarkSources {
  credentials: CredentialIndex;
  providerIcons: Record<string, string>;
  configuredProviders?: ProviderLookupEntry[];
  pluginLogos: PluginOAuthLogos;
  multiPortalKeys?: ReadonlySet<string>;
  /** An option's mark is only a placeholder until the provider catalog read settles. */
  isProviderCatalogUnknown?: boolean;
  archive?: ProviderResolutionArchive;
}

export type FacetMarkRenderer = (key: EventFilterKey, value: string, size?: number) => React.ReactNode;

/**
 * The mark beside a filter option, for the three dimensions that have one.
 *
 * A model takes its maker's mark by the rule Model Square uses. A provider and a
 * credential are resolved as the record that carried them would be, through the
 * request row's own resolver, so the option a reader picks and the rows it
 * leaves on screen show the same picture - including a custom icon set on the
 * providers page and a plugin's logo. Every other dimension is a closed
 * vocabulary of words and gets no mark.
 */
export function createFacetMarkRenderer(sources: FacetMarkSources): FacetMarkRenderer {
  const providerMark = (record: Partial<UsageEvent>, size: number) => {
    const provider = resolveProviderInfo(
      record as UsageEvent,
      sources.credentials,
      sources.providerIcons,
      sources.configuredProviders,
      sources.pluginLogos,
      sources.isProviderCatalogUnknown,
      undefined,
      sources.multiPortalKeys,
      sources.archive,
    );
    return <ProviderBrandIcon mark={provider} size={size} />;
  };

  return (key, value, size = MARK_SIZE) => {
    if (key === 'model') {
      return <ModelMark model={value} size={size} className="req-facet-model-mark" />;
    }
    if (key === 'provider') return providerMark({ provider: value }, size);
    if (key === 'auth_index') {
      const file = sources.credentials.get(value);
      return providerMark({ auth_index: value, provider: file?.provider || file?.type || '' }, size);
    }
    return null;
  };
}

/** One option row: the mark, then the label the control already searches by. */
export function renderFacetOption(
  renderMark: FacetMarkRenderer,
  key: EventFilterKey,
  option: { value?: string | number | null; label?: React.ReactNode },
): React.ReactNode {
  const mark = renderMark(key, String(option.value ?? ''));
  if (!mark) return option.label;
  return (
    <span className="req-facet-option">
      <span className="req-facet-option-mark">{mark}</span>
      <span className="req-facet-option-label">{option.label}</span>
    </span>
  );
}
