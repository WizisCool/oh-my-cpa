/**
 * How a channel or an OpenRouter model is named and drawn. A channel is the provider label CPA
 * recorded on the request, which for an OpenAI-compatible upstream carries a technical prefix the
 * operator never typed; the label drops it so the row reads as the name they configured.
 */
import { PROVIDER_KEY_PREFIX } from '../../../shared/types/usageEventIdentity';
import { resolveProviderMark, resolveRecordedProviderMark, type BrandMark, type ProviderBrandSources } from '../../../shared/types/brandMark';
import { knownProviderDisplayName, providerDisplayName } from '../../../shared/types/providerMetadata';
import type { PricingProvider } from '../../../shared/types/pricing';
export interface ChannelIdentity extends BrandMark {
  label: string;
  iconId?: string;
}

export function channelIdentity(channel: string, providers: readonly PricingProvider[] = [], sources: ProviderBrandSources = {}): ChannelIdentity {
  const matching = providers.filter((provider) => provider.channel === channel);
  if (matching.length > 0) {
    const identities = matching.map((provider) => pricingProviderIdentity(provider, sources));
    return { ...(identities.length === 1 ? identities[0] : resolveProviderMark({ family: channel, name: channel }, sources)), label: [...new Set(identities.map((identity) => identity.label))].join(' / ') };
  }
  if (channel.startsWith(PROVIDER_KEY_PREFIX)) {
    const name = channel.slice(PROVIDER_KEY_PREFIX.length);
    if (sources.archivedProviderIcons?.has(channel.trim().toLowerCase())) {
      return { label: name, ...resolveRecordedProviderMark(channel, name, sources) };
    }
    return { label: name, ...resolveProviderMark({ family: 'openai-compatibility', name, aliases: [channel] }, sources) };
  }
  const knownTitle = knownProviderDisplayName(channel, sources.pluginTitles);
  const label = knownTitle || channel;
  if (sources.archivedProviderIcons?.has(channel.trim().toLowerCase()) || sources.pluginLogos?.[channel.trim().toLowerCase()]) {
    return { label, ...resolveRecordedProviderMark(channel, label, sources) };
  }
  return { label, ...resolveProviderMark({ family: channel, name: label }, sources) };
}

/** Model identity metadata can supply an icon when the model directory owns it. */
export interface PricingModelIdentity {
  label: string;
  iconId?: string;
}

export function pricingModelIdentity(model: string): PricingModelIdentity {
  return { label: model };
}

export function pricingProviderIdentity(provider: PricingProvider, sources: ProviderBrandSources = {}): ChannelIdentity {
  return {
    label: provider.is_oauth && provider.name === provider.family ? providerDisplayName(provider.family, sources.pluginTitles) : provider.name,
    ...resolveProviderMark({ ...provider, base_url: provider.endpoint_host }, sources),
  };
}
