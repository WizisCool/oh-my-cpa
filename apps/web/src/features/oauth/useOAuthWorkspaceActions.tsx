import { translateOr } from '../../shared/i18n/catalog';
import React from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { api, ApiError } from '../../shared/api/client';
import { useToast, type ToastItem } from '../../shared/components/feedback';
import { useT, type TFunc } from '../../shared/i18n';
import {
  chunkItems,
  executeBatchStatus,
  isAuthFileDisabled,
} from './credentials/authFileLogic';
import {
  buildQuotaRefreshTargets,
  executeBatchReleaseSessionAffinity,
  maskedCredentialLabel,
  sessionAffinityReservationKeyOf,
  sessionAffinitySelectorOf,
  type OAuthWorkspaceRecord,
} from './oauthWorkspaceLogic';
import {
  quotaRefreshFailureReason,
  refreshCredentialQuotas,
} from '../../shared/utils/quotaRefresh';
import {
  QUOTA_REFRESH_TOAST_KEY,
  quotaRefreshOutcomeKind,
} from '../../shared/utils/quotaRefreshOutcome';
import { useOptimisticAuthFileStatusMutation } from '../../shared/hooks/useConfigMutations';
import { MUTATION_KEYS, QUERY_KEYS } from '../../shared/api/queryKeys';
import { invalidateQueriesSilently } from '../../shared/utils/progressSources';
import type { ManagementAuthFilesResponse } from '../../shared/types/managementAuthFile';

export interface OAuthWorkspaceActions {
  busyFileKeys: Set<string>;
  busyQuotaIndexes: Set<string>;
  isOperating: boolean;
  /** Re-reads the credential list after a change made outside these actions. */
  reloadWorkspace: () => Promise<void>;
  upload: (files: File[]) => void;
  download: (record: OAuthWorkspaceRecord) => void;
  deleteOne: (record: OAuthWorkspaceRecord) => Promise<void>;
  toggleOne: (record: OAuthWorkspaceRecord) => Promise<void>;
  resumeOne: (record: OAuthWorkspaceRecord) => Promise<boolean>;
  isTogglingStatus: (record: OAuthWorkspaceRecord) => boolean;
  batchStatus: (disabled: boolean, records: OAuthWorkspaceRecord[]) => Promise<void>;
  batchRefresh: (records: OAuthWorkspaceRecord[]) => Promise<void>;
  batchReleaseSessionAffinity: (records: OAuthWorkspaceRecord[]) => Promise<void>;
  batchDelete: (records: OAuthWorkspaceRecord[]) => Promise<void>;
  refreshQuotaForRecord: (record: OAuthWorkspaceRecord) => Promise<void>;
  refreshQuota: (
    scope: 'page' | 'filtered' | 'all',
    filteredRecords: OAuthWorkspaceRecord[],
    pageRecords: OAuthWorkspaceRecord[],
    allRecords: OAuthWorkspaceRecord[],
  ) => Promise<void>;
  clearCooldown: (record: OAuthWorkspaceRecord) => Promise<void>;
  releaseSessionAffinity: (record: OAuthWorkspaceRecord) => Promise<void>;
  redeemCredit: (record: OAuthWorkspaceRecord, creditId?: string) => Promise<void>;
  isRecordBusy: (record: OAuthWorkspaceRecord) => boolean;
  /** Whether a write to the credential's file holds it; a quota read does not. */
  isFileBusy: (record: OAuthWorkspaceRecord) => boolean;
}

const BATCH_REFRESH_CONCURRENCY = 3;

function apiErrorCode(error: unknown): string | undefined {
  if (!(error instanceof ApiError) || !error.data || typeof error.data !== 'object') return undefined;
  const code = (error.data as { code?: unknown }).code;
  return typeof code === 'string' && code.trim() !== '' ? code.trim() : undefined;
}

function isAffinityUnsupportedError(error: unknown): boolean {
  return apiErrorCode(error) === 'session_affinity_release_unsupported' || (error instanceof ApiError && error.status === 501);
}

function errorMessage(error: unknown, t: TFunc): string {
  if (error instanceof ApiError && error.status === 501) return t('af.unsupported');
  switch (apiErrorCode(error)) {
    case 'reset_credit_bank_unreadable':
      return t('quota.redeem_error_bank_unreadable');
    case 'reset_credit_unavailable':
      return t('quota.redeem_error_unavailable');
    case 'reset_credit_not_available':
      return t('quota.redeem_error_selected_unavailable');
    default:
      break;
  }
  return error instanceof Error ? error.message : t('af.request_failed');
}

function downloadBlob(blob: Blob, name: string): void {
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement('a');
  anchor.href = url;
  anchor.download = name;
  anchor.click();
  URL.revokeObjectURL(url);
}

/**
 * Owns mutations for the unified workspace. The feature layer, not a global
 * transaction system, is responsible for blocking conflicting writes to one
 * credential while leaving unrelated records readable.
 */
export function useOAuthWorkspaceActions(
  records: OAuthWorkspaceRecord[],
  selectedKeys: string[],
  setSelectedKeys: React.Dispatch<React.SetStateAction<string[]>>,
  onTargetGone: (recordKey: string) => void,
): OAuthWorkspaceActions {
  const t = useT();
  const toast = useToast();
  const queryClient = useQueryClient();
  const recordsRef = React.useRef(records);
  const selectedRef = React.useRef(selectedKeys);
  const operationLockRef = React.useRef(false);
  const reservedTargetsRef = React.useRef(new Set<string>());
  const [isOperating, setIsOperating] = React.useState(false);
  const [busyFileKeys, setBusyFileKeys] = React.useState<Set<string>>(new Set());
  const [busyQuotaIndexes, setBusyQuotaIndexes] = React.useState<Set<string>>(new Set());
  const [busyAffinityKeys, setBusyAffinityKeys] = React.useState<Set<string>>(new Set());
  const [togglingStatusKeys, setTogglingStatusKeys] = React.useState<Set<string>>(new Set());
  const toggleCountsRef = React.useRef<Map<string, number>>(new Map());
  const credentialToggleChainRef = React.useRef<Map<string, Promise<void>>>(new Map());

  const statusToggleMutation = useOptimisticAuthFileStatusMutation({
    formatError: (error) => errorMessage(error, t),
  });

  const enqueueCredentialStatusWrite = React.useCallback(
    <T,>(fileName: string, authIndex: string | undefined, fn: () => Promise<T>): Promise<T> => {
      const selector = `${fileName.length}:${fileName}|${authIndex ?? ''}`;
      const previous = credentialToggleChainRef.current.get(selector) ?? Promise.resolve();
      const next = previous.catch(() => undefined).then(fn);
      const tracked = next.then(
        () => undefined,
        () => undefined,
      ).finally(() => {
        if (credentialToggleChainRef.current.get(selector) === tracked) {
          credentialToggleChainRef.current.delete(selector);
        }
      });
      credentialToggleChainRef.current.set(selector, tracked);
      return next;
    },
    [],
  );

  const batchStatusMutation = useMutation({
    mutationKey: MUTATION_KEYS.authFileStatus,
    mutationFn: async ({
      disabled,
      eligible,
    }: {
      disabled: boolean;
      eligible: OAuthWorkspaceRecord[];
    }) =>
      executeBatchStatus(
        eligible.map((record) => record.file),
        disabled,
        (name, nextDisabled, authIndex) =>
          enqueueCredentialStatusWrite(name, authIndex, () =>
            api.setManagementAuthFileStatus(name, nextDisabled, authIndex),
          ),
        10,
      ),
  });

  React.useEffect(() => {
    recordsRef.current = records;
  }, [records]);
  React.useEffect(() => {
    selectedRef.current = selectedKeys;
  }, [selectedKeys]);

  const invalidateWorkspace = React.useCallback(async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: ['management-auth-files'] }),
      queryClient.invalidateQueries({ queryKey: ['management-identity-directory'] }),
      queryClient.invalidateQueries({ queryKey: QUERY_KEYS.quota }),
      queryClient.invalidateQueries({ queryKey: QUERY_KEYS.trendsQuota }),
      queryClient.invalidateQueries({ queryKey: ['management-overview'] }),
    ]);
  }, [queryClient]);

  const acquireFileLock = React.useCallback(() => {
    if (operationLockRef.current) return false;
    operationLockRef.current = true;
    setIsOperating(true);
    return true;
  }, []);

  const releaseFileLock = React.useCallback(() => {
    operationLockRef.current = false;
    setIsOperating(false);
  }, []);

  const reserveTargets = React.useCallback((keys: string[]): string[] => {
    const reserved: string[] = [];
    for (const key of keys) {
      if (!key || reservedTargetsRef.current.has(key)) continue;
      reservedTargetsRef.current.add(key);
      reserved.push(key);
    }
    return reserved;
  }, []);

  const releaseTargets = React.useCallback((keys: string[]) => {
    for (const key of keys) reservedTargetsRef.current.delete(key);
  }, []);

  const recordTargetKeys = React.useCallback((record: OAuthWorkspaceRecord): string[] => {
    const keys = [`file:${record.fileName}`];
    if (record.authIndex) keys.push(`quota:${record.authIndex}`);
    return keys;
  }, []);
  const reserveRecordSet = React.useCallback((candidates: OAuthWorkspaceRecord[]) => {
    const reservedRecords: OAuthWorkspaceRecord[] = [];
    const reservedKeys: string[] = [];
    const conflicts: OAuthWorkspaceRecord[] = [];
    for (const record of candidates) {
      const keys = recordTargetKeys(record);
      if (keys.some((key) => reservedTargetsRef.current.has(key))) {
        conflicts.push(record);
        continue;
      }
      keys.forEach((key) => reservedTargetsRef.current.add(key));
      reservedKeys.push(...keys);
      reservedRecords.push(record);
    }
    return { reservedRecords, reservedKeys, conflicts };
  }, [recordTargetKeys]);

  const markFileBusy = React.useCallback((keys: string[], isBusy: boolean) => {
    setBusyFileKeys((previous) => {
      const next = new Set(previous);
      keys.forEach((key) => {
        if (isBusy) next.add(key);
        else next.delete(key);
      });
      return next;
    });
  }, []);

  const markQuotaBusy = React.useCallback((indexes: string[], isBusy: boolean) => {
    setBusyQuotaIndexes((previous) => {
      const next = new Set(previous);
      indexes.forEach((index) => {
        if (isBusy) next.add(index);
        else next.delete(index);
      });
      return next;
    });
  }, []);

  const markAffinityBusy = React.useCallback((keys: string[], isBusy: boolean) => {
    setBusyAffinityKeys((previous) => {
      const next = new Set(previous);
      keys.forEach((key) => {
        if (isBusy) next.add(key);
        else next.delete(key);
      });
      return next;
    });
  }, []);

  const uploadMutation = useMutation({
    mutationFn: (files: File[]) => api.uploadManagementAuthFiles(files),
    onSuccess: async (result) => {
      if (result.failed && result.failed.length > 0) {
        toast.warning(t('af.failure_details_title'), {
          items: result.failed.map((item) => ({ name: item.name, reason: item.error })),
        });
      } else {
        toast.success(t('af.uploaded', { n: result.uploaded ?? 0 }));
      }
      await invalidateWorkspace();
    },
    onError: (error) => toast.error(errorMessage(error, t)),
    onSettled: () => releaseFileLock(),
  });

  const downloadMutation = useMutation({
    mutationFn: async (record: OAuthWorkspaceRecord) => {
      const latest = recordsRef.current.find((candidate) => candidate.key === record.key);
      if (!latest || !latest.canDownloadFile || latest.file.runtime_only) {
        throw new Error(t('af.runtime_only_badge'));
      }
      return { record: latest, blob: await api.downloadManagementAuthFile(latest.fileName) };
    },
    onSuccess: ({ record, blob }) => downloadBlob(blob, record.fileName),
    onError: (error) => toast.error(errorMessage(error, t)),
  });

  const upload = React.useCallback((files: File[]) => {
    if (files.length === 0 || !acquireFileLock()) return;
    uploadMutation.mutate(files);
  }, [acquireFileLock, uploadMutation]);

  const download = React.useCallback((record: OAuthWorkspaceRecord) => {
    downloadMutation.mutate(record);
  }, [downloadMutation]);

  const confirmSingleDeletion = React.useCallback(async (name: string): Promise<boolean> => {
    const refreshed = await api.getManagementAuthFiles();
    return !refreshed.files.some((file) => file.name === name);
  }, []);

  const deleteOne = React.useCallback(async (record: OAuthWorkspaceRecord) => {
    if (!record.canDeleteFile || !acquireFileLock()) return;
    const reservation = reserveRecordSet([record]);
    if (reservation.reservedRecords.length === 0) {
      toast.warning(t('omc.operation_conflict'));
      releaseFileLock();
      return;
    }
    const targets = reservation.reservedKeys;
    markFileBusy([record.key], true);
    try {
      const result = await api.deleteManagementAuthFiles([record.fileName]);
      const confirmedByResponse = Boolean(result.files?.includes(record.fileName));
      const confirmed = confirmedByResponse || await confirmSingleDeletion(record.fileName);
      if (!confirmed) {
        toast.error(result.failed?.[0]?.error || t('af.request_failed'));
        return;
      }
      setSelectedKeys((previous) => previous.filter((key) => key !== record.key));
      onTargetGone(record.key);
      toast.success(t('af.deleted', { n: 1 }));
      await invalidateWorkspace();
    } catch (error) {
      toast.error(errorMessage(error, t));
    } finally {
      markFileBusy([record.key], false);
      releaseTargets(targets);
      releaseFileLock();
    }
  }, [
    acquireFileLock,
    confirmSingleDeletion,
    invalidateWorkspace,
    markFileBusy,
    toast,
    onTargetGone,
    releaseFileLock,
    releaseTargets,
    reserveRecordSet,
    setSelectedKeys,
    t,
  ]);

  const setStatusOne = React.useCallback(async (record: OAuthWorkspaceRecord, nextDisabled: boolean, waitForFlush = false): Promise<boolean> => {
    const latest = recordsRef.current.find((candidate) => candidate.key === record.key) ?? record;
    if (!latest.canToggleFile) return false;

    // Apply synchronous click-frame cache update immediately before awaiting per-credential wire queue.
    queryClient.setQueryData<ManagementAuthFilesResponse>(['management-auth-files'], (current) => {
      if (!current) return current;
      return {
        ...current,
        files: current.files.map((file) => {
          if (file.name !== latest.fileName) return file;
          if (latest.authIndex && file.auth_index && file.auth_index !== latest.authIndex) return file;
          return {
            ...file,
            disabled: nextDisabled,
            status: nextDisabled ? 'disabled' : file.status === 'disabled' ? 'ready' : file.status,
          };
        }),
      };
    });

    toggleCountsRef.current.set(latest.key, (toggleCountsRef.current.get(latest.key) ?? 0) + 1);
    setTogglingStatusKeys((previous) => new Set(previous).add(latest.key));
    try {
      await enqueueCredentialStatusWrite(latest.fileName, latest.authIndex, () =>
        statusToggleMutation.mutateAsync({
          fileName: latest.fileName,
          disabled: nextDisabled,
          authIndex: latest.authIndex,
          waitForFlush,
        }),
      );
      return true;
    } catch {
      // Snapshot rollback and error toast are handled uniformly by useOptimisticAuthFileStatusMutation.
      return false;
    } finally {
      const rem = (toggleCountsRef.current.get(latest.key) ?? 1) - 1;
      if (rem <= 0) {
        toggleCountsRef.current.delete(latest.key);
        setTogglingStatusKeys((previous) => {
          const next = new Set(previous);
          next.delete(latest.key);
          return next;
        });
      } else {
        toggleCountsRef.current.set(latest.key, rem);
      }
    }
  }, [enqueueCredentialStatusWrite, queryClient, statusToggleMutation]);

  const toggleOne = React.useCallback(async (record: OAuthWorkspaceRecord) => {
    const latest = recordsRef.current.find((candidate) => candidate.key === record.key) ?? record;
    if (!latest.canToggleFile) return;
    // Read newest optimistic state directly from the Query cache so rapid reversals
    // (on -> off -> on) always invert the latest displayed state on the exact click frame
    // without acquiring workspace-wide operationLockRef or disabling the switch.
    const cachedFiles = queryClient.getQueryData<ManagementAuthFilesResponse>(['management-auth-files'])?.files;
    const cachedFile = cachedFiles?.find(
      (candidate) =>
        candidate.name === latest.fileName &&
        (!latest.authIndex || !candidate.auth_index || candidate.auth_index === latest.authIndex),
    ) ?? latest.file;
    const nextDisabled = !isAuthFileDisabled(cachedFile);
    await setStatusOne(latest, nextDisabled);
  }, [queryClient, setStatusOne]);

  const batchStatus = React.useCallback(async (disabled: boolean, selectedRecords: OAuthWorkspaceRecord[]) => {
    const eligible = selectedRecords.filter((record) => record.canToggleFile);
    if (eligible.length === 0) return;
    const previousCache = queryClient.getQueryData<ManagementAuthFilesResponse>(['management-auth-files']);
    const eligibleNames = new Set(eligible.map((record) => record.fileName));
    // Optimistically flip all selected rows immediately without locking the workspace.
    queryClient.setQueryData<ManagementAuthFilesResponse>(['management-auth-files'], (current) => {
      if (!current) return current;
      return {
        ...current,
        files: current.files.map((file) =>
          eligibleNames.has(file.name)
            ? {
                ...file,
                disabled,
                status: disabled ? 'disabled' : file.status === 'disabled' ? 'ready' : file.status,
              }
            : file,
        ),
      };
    });
    for (const record of eligible) {
      toggleCountsRef.current.set(record.key, (toggleCountsRef.current.get(record.key) ?? 0) + 1);
    }
    setTogglingStatusKeys((previous) => {
      const next = new Set(previous);
      eligible.forEach((record) => next.add(record.key));
      return next;
    });
    try {
      const outcome = await batchStatusMutation.mutateAsync({ disabled, eligible });
      const succeededNames = new Set(outcome.succeeded);
      const succeededKeys = new Set(
        eligible.filter((record) => succeededNames.has(record.fileName)).map((record) => record.key),
      );
      setSelectedKeys((previous) => previous.filter((key) => !succeededKeys.has(key)));
      if (outcome.failed.length > 0) {
        if (previousCache) {
          const failedNames = new Set(outcome.failed.map((item) => item.name));
          const prevByName = new Map(
            previousCache.files.map((file) => [
              file.name,
              { disabled: file.disabled, status: file.status },
            ]),
          );
          queryClient.setQueryData<ManagementAuthFilesResponse>(['management-auth-files'], (current) => {
            if (!current) return current;
            return {
              ...current,
              files: current.files.map((file) => {
                if (!failedNames.has(file.name)) return file;
                const prior = prevByName.get(file.name);
                return prior
                  ? { ...file, disabled: prior.disabled, status: prior.status }
                  : file;
              }),
            };
          });
        }
        toast.warning(t('af.failure_details_title'), {
          items: outcome.failed.map((item) => ({ name: item.name, reason: item.error })),
        });
      } else {
        toast.success(
          disabled
            ? t('af.batch_disable_success', { n: outcome.succeeded.length })
            : t('af.batch_enable_success', { n: outcome.succeeded.length }),
        );
      }
      await Promise.all([
        invalidateQueriesSilently(queryClient, { queryKey: ['management-auth-files'] }),
        invalidateQueriesSilently(queryClient, { queryKey: QUERY_KEYS.quota }),
        invalidateQueriesSilently(queryClient, { queryKey: QUERY_KEYS.trendsQuota }),
        invalidateQueriesSilently(queryClient, { queryKey: ['management-overview'] }),
      ]);
    } catch (error) {
      if (previousCache) {
        queryClient.setQueryData(['management-auth-files'], previousCache);
      }
      toast.error(errorMessage(error, t));
    } finally {
      const released: string[] = [];
      for (const record of eligible) {
        const rem = (toggleCountsRef.current.get(record.key) ?? 1) - 1;
        if (rem <= 0) {
          toggleCountsRef.current.delete(record.key);
          released.push(record.key);
        } else {
          toggleCountsRef.current.set(record.key, rem);
        }
      }
      if (released.length > 0) {
        setTogglingStatusKeys((previous) => {
          const next = new Set(previous);
          released.forEach((key) => next.delete(key));
          return next;
        });
      }
    }
  }, [batchStatusMutation, queryClient, setSelectedKeys, t, toast]);

  const batchRefresh = React.useCallback(async (selectedRecords: OAuthWorkspaceRecord[]) => {
    const eligible = selectedRecords.filter((record) => record.canToggleFile);
    if (eligible.length === 0 || !acquireFileLock()) return;
    const reservation = reserveRecordSet(eligible);
    const targetRecords = reservation.reservedRecords;
    if (targetRecords.length === 0) {
      toast.warning(t('omc.operation_conflict'));
      releaseFileLock();
      return;
    }
    const targets = reservation.reservedKeys;
    markFileBusy(targetRecords.map((record) => record.key), true);
    const failures = reservation.conflicts.map((record) => ({ name: record.fileName, error: t('omc.operation_conflict') }));
    let succeededCount = 0;
    try {
      // Each refresh is a round trip to the credential's provider, so they run a few at a
      // time: one after another would hold the page for a long selection, and all at once
      // would have the gateway open a connection per credential.
      const pending = [...targetRecords];
      const refreshNext = async (): Promise<void> => {
        for (let record = pending.shift(); record; record = pending.shift()) {
          try {
            await api.refreshManagementAuthFile(record.fileName, record.file.auth_index);
            succeededCount += 1;
          } catch (error) {
            failures.push({ name: record.fileName, error: errorMessage(error, t) });
          }
        }
      };
      await Promise.all(Array.from({ length: Math.min(BATCH_REFRESH_CONCURRENCY, targetRecords.length) }, refreshNext));
      if (failures.length > 0) {
        toast.warning(t('af.batch_refresh_partial', { ok: succeededCount, failed: failures.length }), {
          items: failures.map((item) => ({ name: item.name, reason: item.error })),
        });
      } else {
        toast.success(t('af.batch_refresh_success', { n: succeededCount }));
      }
      await invalidateWorkspace();
    } finally {
      markFileBusy(targetRecords.map((record) => record.key), false);
      releaseTargets(targets);
      releaseFileLock();
    }
  }, [acquireFileLock, invalidateWorkspace, markFileBusy, toast, releaseFileLock, releaseTargets, reserveRecordSet, t]);

  const batchDelete = React.useCallback(async (selectedRecords: OAuthWorkspaceRecord[]) => {
    const eligible = selectedRecords.filter((record) => record.canDeleteFile);
    if (eligible.length === 0 || !acquireFileLock()) return;
    const reservation = reserveRecordSet(eligible);
    const targetRecords = reservation.reservedRecords;
    if (targetRecords.length === 0) {
      toast.warning(t('omc.operation_conflict'));
      releaseFileLock();
      return;
    }
    const targets = reservation.reservedKeys;
    markFileBusy(targetRecords.map((record) => record.key), true);
    const confirmedNames: string[] = [];
    const failures: Array<{ name: string; error: string }> = reservation.conflicts.map((record) => ({
      name: record.fileName,
      error: t('omc.operation_conflict'),
    }));
    try {
      for (const chunk of chunkItems(targetRecords, 100)) {
        try {
          const response = await api.deleteManagementAuthFiles(chunk.map((record) => record.fileName));
          confirmedNames.push(...(response.files ?? []));
          failures.push(...(response.failed ?? []).map((item) => ({
            name: item.name,
            error: item.error || t('af.request_failed'),
          })));
          const reported = new Set([...(response.files ?? []), ...(response.failed ?? []).map((item) => item.name)]);
          for (const record of chunk) {
            if (!reported.has(record.fileName)) {
              failures.push({ name: record.fileName, error: t('omc.deletion_unconfirmed') });
            }
          }
        } catch (error) {
          const reason = errorMessage(error, t);
          chunk.forEach((record) => failures.push({ name: record.fileName, error: reason }));
        }
      }
      const confirmedSet = new Set(confirmedNames);
      const confirmedKeys = targetRecords.filter((record) => confirmedSet.has(record.fileName));
      setSelectedKeys((previous) => previous.filter((key) => !confirmedKeys.some((record) => record.key === key)));
      confirmedKeys.forEach((record) => onTargetGone(record.key));
      if (failures.length > 0) {
        toast.warning(t('af.failure_details_title'), {
          items: failures.map((item) => ({ name: item.name, reason: item.error })),
        });
      } else if (confirmedNames.length > 0) {
        toast.success(t('af.deleted', { n: confirmedNames.length }));
      }
      await invalidateWorkspace();
    } finally {
      markFileBusy(targetRecords.map((record) => record.key), false);
      releaseTargets(targets);
      releaseFileLock();
    }
  }, [acquireFileLock, invalidateWorkspace, markFileBusy, toast, onTargetGone, releaseFileLock, releaseTargets, reserveRecordSet, setSelectedKeys, t]);

  const mergeReturnedQuota = React.useCallback((returned: Array<{ auth_index: string }>) => {
    queryClient.setQueryData(['management-quota'], (previous: unknown) => {
      if (!previous || typeof previous !== 'object' || !('quotas' in previous)) return previous;
      const current = previous as { quotas: Array<{ auth_index: string }>; [key: string]: unknown };
      // Rewrite in place and append what the cache did not have. Rebuilding from a
      // Map keyed by auth_index would delete the duplicate and empty observations an
      // operator is reading: those are exactly the rows whose ambiguity diagnostics
      // (`ambiguous-quota-index`, quota-only) must survive the refresh.
      const returnedByIndex = new Map(
        returned.filter((item) => item.auth_index).map((item) => [item.auth_index, item]),
      );
      const cachedIndexes = new Set(current.quotas.map((item) => item.auth_index));
      const quotas = current.quotas.map(
        (item) => (item.auth_index && returnedByIndex.get(item.auth_index)) || item,
      );
      returnedByIndex.forEach((item, index) => {
        if (!cachedIndexes.has(index)) quotas.push(item);
      });
      return { ...current, quotas };
    });
  }, [queryClient]);

  const refreshQuotaIndexes = React.useCallback(async (
    planIndexes: string[],
    skipped: Array<{ name: string; reason: string }>,
  ) => {
    if (planIndexes.length === 0) {
      // Every run reports under one key, so the previous run's report is replaced rather than
      // left open beside an answer about a different click.
      toast.info(t('omc.quota_refresh_none'), { key: QUOTA_REFRESH_TOAST_KEY });
      return;
    }
    const reserved = reserveTargets(planIndexes.map((index) => `quota:${index}`));
    const targetIndexes = planIndexes.filter((index) => reserved.includes(`quota:${index}`));
    const conflicting = planIndexes.filter((index) => !reserved.includes(`quota:${index}`));
    // Kept apart so the report lists what needs attention first: a failure, then a target with no
    // outcome, then what was never eligible.
    const unknowns: ToastItem[] = conflicting.map((index) => ({ name: index, reason: t('omc.operation_conflict') }));
    markQuotaBusy(targetIndexes, true);
    // A credential is settled as soon as its own reading lands: it stops reading as refreshing and
    // is free for another action while the rest of the run is still out. Only what is still
    // pending is released at the end, so a later action on a settled credential keeps its claim.
    const pendingIndexes = new Set(targetIndexes);
    const settle = (indexes: string[]) => {
      markQuotaBusy(indexes, false);
      releaseTargets(indexes.map((index) => `quota:${index}`));
    };
    try {
      const outcome = await refreshCredentialQuotas(targetIndexes, (item) => {
        mergeReturnedQuota([item]);
        if (!pendingIndexes.delete(item.auth_index)) return;
        settle([item.auth_index]);
      });
      const failures: ToastItem[] = outcome.failures.map((failure) => ({
        name: failure.name,
        reason: quotaRefreshFailureReason(failure, t),
      }));
      outcome.unknownIndexes.forEach((index) => unknowns.push({ name: index, reason: t('omc.quota_refresh_unknown') }));
      const succeeded = outcome.succeeded;
      const failed = failures.length;
      // A target held by another operation was not refreshed either. Counting it as skipped
      // would let a run that refreshed nothing report a clean acknowledgement, so it is
      // unrefreshed: the run is reported, with the conflict named per target.
      const unknown = unknowns.length;
      // A clean run - including one that skipped targets which were never eligible - is an
      // acknowledgement that leaves on its own. A run with a failed or unknown target is a report:
      // it lists each target's reason and stays until it is closed, because the reasons are what
      // the operator has to read.
      const skippedCount = skipped.length;
      if (quotaRefreshOutcomeKind({ failed, unknown }) === 'report') {
        toast.warning(
          t('omc.quota_refresh_report', { succeeded, failed: failed + unknown, skipped: skippedCount }),
          {
            key: QUOTA_REFRESH_TOAST_KEY,
            testId: 'quota-operation-report',
            items: [
              ...failures.map((item) => ({ ...item, group: t('toast.group_failed') })),
              ...unknowns.map((item) => ({ ...item, group: t('toast.group_unknown') })),
              ...skipped.map((item) => ({ ...item, group: t('toast.group_skipped'), isGroupSummarised: true })),
            ],
          },
        );
      } else {
        toast.success(
          t('omc.quota_refresh_report_clean', { succeeded, skipped: skippedCount }),
          { key: QUOTA_REFRESH_TOAST_KEY },
        );
      }
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: QUERY_KEYS.quota }),
        queryClient.invalidateQueries({ queryKey: QUERY_KEYS.trendsQuota }),
      ]);
    } finally {
      settle([...pendingIndexes]);
    }
  }, [markQuotaBusy, mergeReturnedQuota, toast, queryClient, releaseTargets, reserveTargets, t]);

  const refreshQuotaForRecord = React.useCallback(async (record: OAuthWorkspaceRecord) => {
    if (!record.canRefreshQuota || !record.authIndex) return;
    await refreshQuotaIndexes([record.authIndex], []);
  }, [refreshQuotaIndexes]);

  const refreshQuota = React.useCallback(async (
    scope: 'page' | 'filtered' | 'all',
    filteredRecords: OAuthWorkspaceRecord[],
    pageRecords: OAuthWorkspaceRecord[],
    allRecords: OAuthWorkspaceRecord[],
  ) => {
    const source = scope === 'page' ? pageRecords : scope === 'all' ? allRecords : filteredRecords;
    const plan = buildQuotaRefreshTargets(source);
    await refreshQuotaIndexes(plan.eligibleIndexes, plan.skipped.map((item) => ({
      name: item.name,
      // A reason the console has no sentence for reads as the reason itself, not as an id.
      reason: translateOr(t, `omc.quota_skip_${item.reason}`, item.reason),
    })));
  }, [refreshQuotaIndexes, t]);

  const clearCooldown = React.useCallback(async (record: OAuthWorkspaceRecord) => {
    if (!record.canClearCooldown || !record.authIndex) return;
    const reserved = reserveTargets([`quota:${record.authIndex}`]);
    if (reserved.length === 0) {
      // A batch refresh or another quota action can hold this target. Returning silently
      // would leave a confirmed menu action looking like it did nothing.
      toast.warning(t('omc.operation_conflict'));
      return;
    }
    markQuotaBusy([record.authIndex], true);
    try {
      await api.clearCredentialCooldown(record.authIndex);
      toast.success(t('quota.clear_cooldown_success'));
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: QUERY_KEYS.quota }),
        queryClient.invalidateQueries({ queryKey: QUERY_KEYS.trendsQuota }),
        queryClient.invalidateQueries({ queryKey: ['management-auth-files'] }),
      ]);
    } catch (error) {
      toast.error(t('quota.clear_cooldown_failed', { msg: errorMessage(error, t) }));
    } finally {
      markQuotaBusy([record.authIndex], false);
      releaseTargets(reserved);
    }
  }, [markQuotaBusy, toast, queryClient, releaseTargets, reserveTargets, t]);

  const releaseSessionAffinity = React.useCallback(async (record: OAuthWorkspaceRecord) => {
    const selector = sessionAffinitySelectorOf(record);
    if (!selector) return;
    const reservationKey = sessionAffinityReservationKeyOf(record);
    const reserved = reserveTargets([reservationKey]);
    if (reserved.length === 0) {
      toast.warning(t('omc.operation_conflict'));
      return;
    }
    markAffinityBusy([record.key], true);
    try {
      const outcome = await api.releaseSessionAffinity(selector);
      if (!outcome.active) {
        toast.info(t('orch.affinity_release_inactive'));
      } else if (outcome.removed > 0) {
        toast.success(t('orch.affinity_release_success', { n: outcome.removed }));
      } else {
        toast.info(t('orch.affinity_release_none'));
      }
    } catch (error) {
      if (isAffinityUnsupportedError(error)) {
        toast.error(t('orch.affinity_release_unsupported'));
      } else {
        toast.error(t('orch.affinity_release_failed', { msg: errorMessage(error, t) }));
      }
    } finally {
      markAffinityBusy([record.key], false);
      releaseTargets(reserved);
    }
  }, [markAffinityBusy, releaseTargets, reserveTargets, t, toast]);

  const batchReleaseSessionAffinity = React.useCallback(async (selectedRecords: OAuthWorkspaceRecord[]) => {
    const eligible = selectedRecords.filter((record) => record.canReleaseSessionAffinity);
    if (eligible.length === 0 || !acquireFileLock()) return;
    const targetRecords: OAuthWorkspaceRecord[] = [];
    const reservedKeys: string[] = [];
    const conflictFailures: ToastItem[] = [];
    for (const record of eligible) {
      const reserved = reserveTargets([sessionAffinityReservationKeyOf(record)]);
      if (reserved.length === 0) {
        conflictFailures.push({
          name: maskedCredentialLabel(record),
          reason: t('omc.operation_conflict'),
        });
        continue;
      }
      reservedKeys.push(...reserved);
      targetRecords.push(record);
    }
    if (targetRecords.length === 0) {
      toast.warning(t('omc.operation_conflict'));
      releaseFileLock();
      return;
    }
    markAffinityBusy(targetRecords.map((record) => record.key), true);
    try {
      const outcome = await executeBatchReleaseSessionAffinity(
        targetRecords,
        (selector) => api.releaseSessionAffinity(selector),
        isAffinityUnsupportedError,
      );
      if (outcome.succeededKeys.length > 0) {
        const succeededSet = new Set(outcome.succeededKeys);
        setSelectedKeys((previous) => previous.filter((key) => !succeededSet.has(key)));
      }
      if (outcome.unsupported && conflictFailures.length === 0) {
        toast.error(t('orch.affinity_release_unsupported'));
        return;
      }
      const failures: ToastItem[] = [
        ...conflictFailures,
        ...(outcome.unsupported
          ? targetRecords.map((record) => ({
            name: maskedCredentialLabel(record),
            reason: t('orch.affinity_release_unsupported'),
          }))
          : outcome.failures.map((item) => ({
            name: item.name,
            reason: isAffinityUnsupportedError(item.error)
              ? t('orch.affinity_release_unsupported')
              : errorMessage(item.error, t),
          }))),
      ];
      if (failures.length > 0) {
        if (outcome.succeededKeys.length > 0) {
          toast.warning(
            t('af.batch_release_affinity_partial', { n: outcome.removed, failed: failures.length }),
            { items: failures },
          );
        } else {
          toast.error(
            t('af.batch_release_affinity_failed', { failed: failures.length }),
            { items: failures },
          );
        }
        return;
      }
      if (!outcome.active) {
        toast.info(t('orch.affinity_release_inactive'));
      } else if (outcome.removed > 0) {
        toast.success(t('orch.affinity_release_success', { n: outcome.removed }));
      } else {
        toast.info(t('orch.affinity_release_none'));
      }
    } finally {
      markAffinityBusy(targetRecords.map((record) => record.key), false);
      releaseTargets(reservedKeys);
      releaseFileLock();
    }
  }, [acquireFileLock, markAffinityBusy, releaseFileLock, releaseTargets, reserveTargets, setSelectedKeys, t, toast]);

  const redeemCredit = React.useCallback(async (record: OAuthWorkspaceRecord, creditId?: string) => {
    // Redemption spends an entitlement, so the target is re-resolved from the latest
    // records: the row's own projection may predate a refresh that took the credit away
    // or left it ambiguous.
    const latest = recordsRef.current.find((candidate) => candidate.key === record.key);
    if (!latest || !latest.canRedeemCredit || !latest.authIndex) return;
    const reserved = reserveTargets([`quota:${latest.authIndex}`]);
    if (reserved.length === 0) {
      toast.warning(t('omc.operation_conflict'));
      return;
    }
    markQuotaBusy([latest.authIndex], true);
    try {
      const outcome = await api.redeemCodexResetCredit(latest.authIndex, creditId);
      // The credit is already spent when the gateway cooldown cannot be
      // cleared: warn and point at Clear cooldown instead of reporting success,
      // so the operator does not spend a second credit on retry.
      if (outcome && outcome.cooldown_cleared === false) {
        toast.warning(t('quota.redeem_cooldown_warning'));
      } else {
        toast.success(t('quota.redeem_credit_success'));
      }
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: QUERY_KEYS.quota }),
        queryClient.invalidateQueries({ queryKey: QUERY_KEYS.trendsQuota }),
      ]);
    } catch (error) {
      const code = apiErrorCode(error);
      toast.error(t('quota.redeem_credit_failed', { msg: errorMessage(error, t) }));
      if (code === 'reset_credit_not_available' || code === 'reset_credit_unavailable') {
        void queryClient.invalidateQueries({ queryKey: QUERY_KEYS.quota });
      }
    } finally {
      markQuotaBusy([latest.authIndex], false);
      releaseTargets(reserved);
    }
  }, [markQuotaBusy, toast, queryClient, releaseTargets, reserveTargets, t]);

  const isRecordBusy = React.useCallback((record: OAuthWorkspaceRecord) => {
    if (busyFileKeys.has(record.key) || busyAffinityKeys.has(record.key)) return true;
    if (record.authIndex && busyQuotaIndexes.has(record.authIndex)) return true;
    return recordTargetKeys(record).some((key) => reservedTargetsRef.current.has(key));
  }, [busyAffinityKeys, busyFileKeys, busyQuotaIndexes, recordTargetKeys]);

  const isFileBusy = React.useCallback((record: OAuthWorkspaceRecord) => (
    busyFileKeys.has(record.key) || reservedTargetsRef.current.has(`file:${record.fileName}`)
  ), [busyFileKeys]);

  return {
    busyFileKeys,
    busyQuotaIndexes,
    isOperating,
    reloadWorkspace: invalidateWorkspace,
    upload,
    download,
    deleteOne,
    toggleOne,
    resumeOne: (record) => setStatusOne(record, false, true),
    batchStatus,
    batchRefresh,
    batchReleaseSessionAffinity,
    batchDelete,
    refreshQuotaForRecord,
    refreshQuota,
    clearCooldown,
    releaseSessionAffinity,
    redeemCredit,
    isRecordBusy,
    isFileBusy,
    isTogglingStatus: (record: OAuthWorkspaceRecord) => togglingStatusKeys.has(record.key),
  };
}
