import React from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { api, ApiError, describeError } from '../../../shared/api/client';
import { useToast } from '../../../shared/components/feedback/useToast';
import { useT } from '../../../shared/i18n';
import type { ManagementAuthFile } from '../../../shared/types/managementAuthFile';
import { credentialNameProblem, MAX_CREDENTIAL_NAME_LENGTH } from './authFileLogic';

/**
 * Names or clears a credential, from its row or from its drawer.
 *
 * The name is Oh My CPA's own metadata and never rewrites the auth file. Every surface that prints a
 * credential reads it from the auth-file list, so a saved name refreshes that list everywhere. The
 * outcome is a toast; the promise answers whether the name was saved, so an editor stays open over
 * a name that was not.
 */
export function useCredentialRename(): (file: ManagementAuthFile, displayName: string) => Promise<boolean> {
  const t = useT();
  const toast = useToast();
  const queryClient = useQueryClient();
  return React.useCallback(async (file, displayName) => {
    const next = displayName.trim();
    if (next === (file.display_name ?? '')) return true;
    // The server counts code points and refuses control characters; checking here turns a
    // rejected request into the same localized message the row and the drawer both show.
    const problem = credentialNameProblem(next);
    if (problem) {
      toast.warning(problem === 'too_long'
        ? t('af.rename_too_long', { n: MAX_CREDENTIAL_NAME_LENGTH })
        : t('af.rename_control'));
      return false;
    }
    try {
      await api.setManagementAuthFileDisplayName(file.name, next, file.display_name_version ?? 0);
      toast.success(t(next ? 'af.renamed' : 'af.rename_cleared'));
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ['management-auth-files'] }),
        queryClient.invalidateQueries({ queryKey: ['management-identity-directory'] }),
      ]);
      return true;
    } catch (error) {
      if (error instanceof ApiError && error.status === 409) {
        toast.warning(t('af.rename_conflict'));
        await queryClient.invalidateQueries({ queryKey: ['management-auth-files'] });
        return false;
      }
      toast.error(describeError(error) || t('af.rename_failed'));
      return false;
    }
  }, [queryClient, t, toast]);
}
