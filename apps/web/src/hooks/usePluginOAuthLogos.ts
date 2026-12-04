import { type PluginOAuthLogos } from '../types/pluginOAuthProviders';
import {
  getIdentityDirectoryProjection,
  isPluginOwnedInDirectory,
  useIdentityDirectoryQuery,
} from './useIdentityDirectory';

/**
 * The logos the installed (and archived) plugins publish for their OAuth providers,
 * read from the shared `management-identity-directory` query.
 */
export function usePluginOAuthLogos(): PluginOAuthLogos {
  const { data } = useIdentityDirectoryQuery();
  return getIdentityDirectoryProjection(data).pluginLogos;
}

/** The titles the installed (and archived) plugins' login cards give their OAuth providers. */
export function usePluginOAuthTitles(): ReadonlyMap<string, string> {
  const { data } = useIdentityDirectoryQuery();
  return getIdentityDirectoryProjection(data).pluginTitles;
}

export function usePluginMultiPortalKeys(): ReadonlySet<string> {
  const { data } = useIdentityDirectoryQuery();
  return getIdentityDirectoryProjection(data).multiPortalKeys;
}

export function usePluginOAuthIds(): Set<string> {
  const { data } = useIdentityDirectoryQuery();
  return getIdentityDirectoryProjection(data).pluginOAuthIds;
}

export function usePluginProviderOwnership(providerKeys: readonly (string | undefined)[], isEnabled: boolean) {
  const query = useIdentityDirectoryQuery(isEnabled);
  return {
    isOwned: isPluginOwnedInDirectory(query.data, providerKeys),
    isUnknown: isEnabled && (!query.data || !query.data.catalog_status.plugins_known),
  };
}
