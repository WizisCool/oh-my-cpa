import { EMPTY_CONNECTION_POOL_DRAFT, readConnectionPoolDraft, connectionPoolEdit, isConnectionPoolValid, type ConnectionPoolDraft } from './connectionPool';
import React, { useState, useRef } from 'react';

import { useMutation, useQueryClient } from '@tanstack/react-query';

import { api, apiErrorCode, describeError } from '../../../shared/api/client';
import { QUERY_KEYS } from '../../../shared/api/queryKeys';
import { useT } from '../../../shared/i18n';
import type { Toast } from '../../../shared/components/feedback';
import { useOptimisticProviderStatusMutation } from '../../../shared/hooks/useConfigMutations';
import { reconcilePreferenceKeys } from '../../../shared/hooks/usePreference';
import { PROVIDER_BALANCE_PINS_PREFERENCE, PROVIDER_ICONS_PREFERENCE } from '../../../shared/types/providerIcons';
import { resolveProviderPickerIcon } from '../../../shared/types/brandMark';
import { isSafeExternalURL } from '../../../shared/utils/externalUrl';
import { lookupProviderFamily } from '../../../shared/types/providerFamilies';
import { recognizeOfficialProvider } from '../../../shared/types/knownProviders';
import { balanceKeyEdit } from './apiConnectionBalances';
import { resolveKeyAccountIdEdit, resolveProviderAccountIdEdit } from './apiConnectionOverview';
import { modelsToAdd } from '../../../shared/utils/modelOptions';
import { isMotionReduced } from '../../../shared/utils/motionPreference';
import { credentialNameProblem, MAX_CREDENTIAL_NAME_LENGTH } from '../../oauth/credentials/authFileLogic';
import type {
  ProviderItem,
  SaveProviderPayload,
  SaveProviderKeyItem,
  SaveProviderModelItem,
} from '../../../shared/types/providers';
import {
  EMPTY_BEHAVIOR_DRAFT,
  EMPTY_RUNTIME_POLICY_DRAFT,
  buildBehavior,
  buildRuntimePolicy,
  keyDisableImageGenerationEdit,
  readBehaviorDraft,
  readDisableImageGenerationOverride,
  readRuntimePolicyDraft,
  runtimePolicyProblem,
  type BehaviorDraft,
  type RuntimePolicyDraft,
} from './runtimePolicy';
import {
  EMPTY_MODEL_OPTIONS_DRAFT,
  buildModelOptions,
  modelOptionsProblem,
  readModelOptionsDraft,
} from './modelOptions';
import type {
  FormKeyItem,
  FormHeaderItem,
  FormModelItem,
  KeyProbeResult,
  ApiConnectionListData,
} from './apiConnectionModels';

/**
 * The API connection editor: the form the drawer edits, the drawer's actions, and the
 * three writes that form produces.
 *
 * They are one hook because they are one mechanism. A save has to close the
 * drawer it was issued from, a create has to name the row it added before its
 * icon override can be keyed to it, and an edit has to repopulate every section
 * from the record it was opened on - so splitting them by "state" and "mutation"
 * would only move the same couplings across two files.
 */
function connectionExpectedAuthIndexes(apiConnection: ProviderItem | null | undefined): string[] | undefined {
  if (!apiConnection) return undefined;
  if (apiConnection.membership_tokens && apiConnection.membership_tokens.length > 0) {
    return apiConnection.membership_tokens;
  }
  if (apiConnection.auth_indexes && apiConnection.auth_indexes.length > 0) {
    return apiConnection.auth_indexes;
  }
  return apiConnection.auth_index ? [apiConnection.auth_index] : undefined;
}

export function useApiConnectionManagement({
  toast,
  t,
  providerIcons,
  writeApiConnectionIcon,
  shiftCachedApiConnectionIcons,
}: {
  toast: Toast;
  t: ReturnType<typeof useT>;
  providerIcons: Record<string, string>;
  writeApiConnectionIcon: (
    id: string,
    icon: string,
    options?: { refreshBeforeWrite?: boolean },
  ) => Promise<{ ok: boolean; reason?: 'refresh_failed' }>;
  shiftCachedApiConnectionIcons: (id: string, count?: number) => void;
  settleApiConnectionRow?: (id: string, isEnabled: boolean) => void;
}) {
  const queryClient = useQueryClient();

  const invalidateApiConnectionCatalogs = async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: QUERY_KEYS.providersPrefix }),
      queryClient.invalidateQueries({ queryKey: QUERY_KEYS.providersSanitized }),
      queryClient.invalidateQueries({ queryKey: QUERY_KEYS.providerBalances }),
      queryClient.invalidateQueries({ queryKey: QUERY_KEYS.providerBalancePrefix }),
      queryClient.invalidateQueries({ queryKey: QUERY_KEYS.identityDirectory }),
    ]);
  };

  const [isApiConnectionDrawerOpen, setApiConnectionDrawerOpen] = useState(false);
  const [editingApiConnection, setEditingApiConnection] = useState<ProviderItem | null>(null);
  const [formFamily, setFormFamily] = useState<string>('openai-compatibility');
  const [formName, setFormName] = useState<string>('');
  const [formAccountID, setFormAccountID] = useState<string>('');
  const [formBaseURL, setFormBaseURL] = useState<string>('');
  /**
   * The connection homepage, which is console metadata rather than a CPA field.
   * Empty means "no website", which the save path sends as an explicit empty
   * string so clearing one is a real instruction and not an omission.
   */
  const [formWebsite, setFormWebsite] = useState<string>('');
  // A balance key typed in this session, and whether the stored one is marked for removal. The
  // stored key never reaches the browser, so these are the only two edits a save can carry.
  const [formBalanceKey, setFormBalanceKey] = useState<string>('');
  const [isBalanceKeyRemoved, setIsBalanceKeyRemoved] = useState<boolean>(false);
  const [formPrefix, setFormPrefix] = useState<string>('');
  const [formPriority, setFormPriority] = useState<number | null>(null);
  const [formDisabled, setFormDisabled] = useState<boolean>(false);
  const [formConnectionPool, setFormConnectionPool] = useState<ConnectionPoolDraft>(EMPTY_CONNECTION_POOL_DRAFT);
  const [formPolicy, setFormPolicy] = useState<RuntimePolicyDraft>(EMPTY_RUNTIME_POLICY_DRAFT);
  const [formBehavior, setFormBehavior] = useState<BehaviorDraft>(EMPTY_BEHAVIOR_DRAFT);
  const [policySectionOpen, setPolicySectionOpen] = useState<boolean>(false);
  // Set by a refused save, so a rule still being typed is not marked wrong before that.
  const [isPolicyChecked, setIsPolicyChecked] = useState<boolean>(false);
  const [formKeys, setFormKeys] = useState<FormKeyItem[]>([]);
  const [formHeaders, setFormHeaders] = useState<FormHeaderItem[]>([]);
  const [formModels, setFormModels] = useState<FormModelItem[]>([]);
  const [keysSectionOpen, setKeysSectionOpen] = useState<boolean>(true);
  const [expandedKeyIds, setExpandedKeyIds] = useState<Set<string>>(new Set());
  const [headersSectionOpen, setHeadersSectionOpen] = useState<boolean>(false);
  const [modelsSectionOpen, setModelsSectionOpen] = useState<boolean>(false);
  const [balanceSectionOpen, setBalanceSectionOpen] = useState<boolean>(false);
  const [formTestModel, setFormTestModel] = useState<string>('');

  const [iconPickerOpen, setIconPickerOpen] = useState(false);
  const [targetApiConnectionForIcon, setTargetApiConnectionForIcon] = useState<ProviderItem | null>(null);
  const [formIcon, setFormIcon] = useState<string>('OpenAI');
  const [iconManuallySelected, setIconManuallySelected] = useState<boolean>(false);

  // Endpoint models pull state, per-key connectivity probe state, drawer session guard & custom models expand state
  const drawerSessionRef = useRef<number>(0);
  const modelFetchSeqRef = useRef<number>(0);
  const probeSessionRef = useRef<number>(0);
  const probeCountsRef = useRef<Map<string, number>>(new Map());
  const nextKeyProbeGenRef = useRef<number>(0);
  const activeKeyProbeGenRef = useRef<Map<string, number>>(new Map());
  const pendingProbeDismissersRef = useRef<Set<() => void>>(new Set());

  const providerIconsRef = useRef(providerIcons);
  providerIconsRef.current = providerIcons;

  const dismissPendingProbeToasts = React.useCallback(() => {
    for (const hide of [...pendingProbeDismissersRef.current]) {
      pendingProbeDismissersRef.current.delete(hide);
      hide();
    }
  }, []);

  React.useEffect(() => () => {
    probeSessionRef.current += 1;
    dismissPendingProbeToasts();
  }, [dismissPendingProbeToasts]);
  const [isPullingModels, setIsPullingModels] = useState(false);
  const [testingKeyIds, setTestingKeyIds] = useState<Set<string>>(new Set());
  const [keyProbeResults, setKeyProbeResults] = useState<Record<string, KeyProbeResult>>({});
  const [isTestingAllKeys, setIsTestingAllKeys] = useState(false);
  const [endpointModels, setEndpointModels] = useState<string[]>([]);
  const [isModelPickerOpen, setIsModelPickerOpen] = useState(false);
  const [expandedModelIds, setExpandedModelIds] = useState<Set<string>>(new Set());

  const claimKeyProbeGen = React.useCallback((keyId: string) => {
    const next = ++nextKeyProbeGenRef.current;
    activeKeyProbeGenRef.current.set(keyId, next);
    return next;
  }, []);

  const resetProbeState = React.useCallback(() => {
    probeSessionRef.current += 1;
    probeCountsRef.current.clear();
    activeKeyProbeGenRef.current.clear();
    dismissPendingProbeToasts();
    setTestingKeyIds(new Set());
    setKeyProbeResults({});
    setIsTestingAllKeys(false);
  }, [dismissPendingProbeToasts]);

  // Clear settled and in-flight probe state whenever connection-level probe inputs change so
  // stale verdicts or in-flight responses never validate an edited endpoint, protocol, header, or model.
  const connectionProbeSignature = React.useMemo(() => {
    const headersSig = formHeaders.map((h) => `${h.key.trim()}=${h.value.trim()}`).join('\u0000');
    const modelSig = formModels
      .map((m) => `${m.name.trim()}:${m.alias.trim()}:${Boolean(m.options.useMaxCompletionTokens)}`)
      .join('\u0000');
    return [
      formFamily,
      formBaseURL.trim(),
      formTestModel.trim(),
      String(Boolean(formBehavior.interactions)),
      headersSig,
      modelSig,
    ].join('\u0001');
  }, [formBehavior.interactions, formBaseURL, formFamily, formHeaders, formModels, formTestModel]);
  const lastConnectionProbeSignatureRef = useRef(connectionProbeSignature);
  React.useEffect(() => {
    if (lastConnectionProbeSignatureRef.current === connectionProbeSignature) return;
    lastConnectionProbeSignatureRef.current = connectionProbeSignature;
    resetProbeState();
  }, [connectionProbeSignature, resetProbeState]);

  // Clear an individual key's settled probe result when its credential or proxy changes, or when removed.
  const keyProbeSignatures = React.useMemo(() => {
    const next = new Map<string, string>();
    for (const key of formKeys) {
      next.set(key.id, `${(key.apiKey ?? '').trim()}\u0000${(key.proxyUrl ?? '').trim()}`);
    }
    return next;
  }, [formKeys]);
  const keyProbeSignaturesRef = useRef<Map<string, string>>(keyProbeSignatures);
  React.useLayoutEffect(() => {
    keyProbeSignaturesRef.current = keyProbeSignatures;
  }, [keyProbeSignatures]);
  const lastKeyProbeSignaturesRef = useRef<Map<string, string>>(keyProbeSignatures);
  React.useEffect(() => {
    const prevMap = lastKeyProbeSignaturesRef.current;
    lastKeyProbeSignaturesRef.current = keyProbeSignatures;
    setKeyProbeResults((prev) => {
      let mutated = false;
      const next: Record<string, KeyProbeResult> = {};
      for (const [id, result] of Object.entries(prev)) {
        const currentSig = keyProbeSignatures.get(id);
        if (currentSig === undefined || (prevMap.has(id) && prevMap.get(id) !== currentSig)) {
          mutated = true;
          continue;
        }
        next[id] = result;
      }
      return mutated ? next : prev;
    });
  }, [keyProbeSignatures]);

  const clearProbeResultsForKeys = (ids: readonly string[]) => {
    if (ids.length === 0) return;
    const drop = new Set(ids);
    setKeyProbeResults((prev) => {
      let mutated = false;
      const next: Record<string, KeyProbeResult> = {};
      for (const [id, result] of Object.entries(prev)) {
        if (drop.has(id)) {
          mutated = true;
          continue;
        }
        next[id] = result;
      }
      return mutated ? next : prev;
    });
  };

  const incrementProbeKeys = (ids: readonly string[]) => {
    for (const id of ids) {
      probeCountsRef.current.set(id, (probeCountsRef.current.get(id) ?? 0) + 1);
    }
    setTestingKeyIds((prev) => {
      const next = new Set(prev);
      for (const id of ids) next.add(id);
      return next;
    });
  };

  const decrementProbeKeys = (ids: readonly string[]) => {
    const released: string[] = [];
    for (const id of ids) {
      const rem = (probeCountsRef.current.get(id) ?? 1) - 1;
      if (rem <= 0) {
        probeCountsRef.current.delete(id);
        released.push(id);
      } else {
        probeCountsRef.current.set(id, rem);
      }
    }
    if (released.length > 0) {
      setTestingKeyIds((prev) => {
        const next = new Set(prev);
        for (const id of released) next.delete(id);
        return next;
      });
    }
  };

  const handlePullModels = async () => {
    const rawUrl = formBaseURL.trim();
    if (!rawUrl) {
      toast.warning(t('pro.pull_requires_base_url'));
      return;
    }

    const firstKey = formKeys.find((k) => k.apiKey && k.apiKey.trim() !== '')?.apiKey || '';
    const firstProxy = formKeys.find((k) => k.proxyUrl && k.proxyUrl.trim() !== '')?.proxyUrl || '';

    const headersPayload: Record<string, string> = {};
    for (const h of formHeaders) {
      if (h.key.trim() !== '') {
        headersPayload[h.key.trim()] = h.value.trim();
      }
    }

    const seq = ++modelFetchSeqRef.current;
    setIsPullingModels(true);
    setEndpointModels([]);
    setIsModelPickerOpen(false);
    try {
      const res = await api.pullProviderModels({
        provider_id: editingApiConnection?.family === formFamily ? editingApiConnection.id : undefined,
        family: formFamily,
        base_url: rawUrl,
        api_key: firstKey,
        proxy_url: firstProxy,
        headers: headersPayload,
      });

      if (seq !== modelFetchSeqRef.current) return;

      const rawModels = res.models || [];
      const models = Array.from(
        new Set(
          rawModels
            .filter((name): name is string => typeof name === 'string')
            .map((name) => name.trim())
            .filter(Boolean)
        )
      ).sort((a, b) => a.localeCompare(b));
      setEndpointModels(models);
      if (models.length > 0) {
        // A fetch is almost always followed by choosing from it, so the list opens
        // as a picker rather than leaving the operator to add rows one by one.
        setIsModelPickerOpen(true);
      } else {
        toast.info(t('pro.model_list_empty'));
      }
    } catch (err) {
      if (seq !== modelFetchSeqRef.current) return;
      const msg = describeError(err);
      toast.error(msg);
    } finally {
      if (seq === modelFetchSeqRef.current) {
        setIsPullingModels(false);
      }
    }
  };

  const toggleModelExpanded = (id: string) => {
    setExpandedModelIds((prev) => {
      const next = new Set(prev);
      const willExpand = !next.has(id);
      if (willExpand) {
        next.add(id);
        setTimeout(() => {
          const el = document.getElementById(`model-card-${id}`);
          if (el) {
            el.scrollIntoView({ behavior: isMotionReduced() ? 'instant' : 'smooth', block: 'nearest' });
          }
        }, 80);
      } else {
        next.delete(id);
      }
      return next;
    });
  };

  const handleAddModel = () => {
    const newId = `mdl-${Date.now()}-${formModels.length}`;
    setFormModels((prev) => [
      ...prev,
      {
        id: newId,
        name: '',
        alias: '',
        image: false,
        thinking: { levels: [] },
        options: EMPTY_MODEL_OPTIONS_DRAFT,
      },
    ]);
    setTimeout(() => {
      const el = document.getElementById(`model-card-${newId}`);
      if (el) {
        el.scrollIntoView({ behavior: isMotionReduced() ? 'instant' : 'smooth', block: 'end' });
      }
    }, 80);
  };

  const handleAddPickedModels = (picked: string[]) => {
    const added = modelsToAdd(picked, formModels.map((m) => m.name));
    setIsModelPickerOpen(false);
    if (added.length === 0) return;
    const stamp = Date.now();
    setFormModels((prev) => [
      // A blank row the operator added by hand and never filled would otherwise sit
      // above the batch as an entry the save silently drops.
      ...prev.filter((m) => m.name.trim() !== ''),
      ...added.map((name, i) => ({
        id: `mdl-${stamp}-${i}`,
        name,
        alias: '',
        image: false,
        thinking: { levels: [] },
        options: EMPTY_MODEL_OPTIONS_DRAFT,
      })),
    ]);
    toast.success(t('pro.models_applied', { count: added.length }));
  };

  const updateModelImage = (id: string, image: boolean) => {
    setFormModels((prev) =>
      prev.map((item) => (item.id === id ? { ...item, image } : item))
    );
  };

  const toggleThinkingLevel = (modelId: string, level: string) => {
    setFormModels((prev) =>
      prev.map((item) => {
        if (item.id !== modelId) return item;
        const currentLevels = item.thinking?.levels || [];
        const nextLevels = currentLevels.includes(level)
          ? currentLevels.filter((l) => l !== level)
          : [...currentLevels, level];
        return {
          ...item,
          thinking: { levels: nextLevels },
        };
      })
    );
  };

  const setThinkingLevels = (modelId: string, levels: string[]) => {
    setFormModels((prev) =>
      prev.map((item) => (item.id === modelId ? { ...item, thinking: { levels } } : item))
    );
  };

  const handleSelectIcon = async (selectedIconId: string): Promise<boolean> => {
    if (targetApiConnectionForIcon) {
      const result = await writeApiConnectionIcon(targetApiConnectionForIcon.id, selectedIconId);
      if (!result.ok) return false;
      toast.success(t('pro.icon_updated'));
      setTargetApiConnectionForIcon(null);
    } else {
      setFormIcon(selectedIconId);
      setIconManuallySelected(true);
    }
    return true;
  };

  const toggleKeyExpanded = (id: string) => {
    setExpandedKeyIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) {
        next.delete(id);
      } else {
        next.add(id);
      }
      return next;
    });
  };

  const handleKeyAdd = () => {
    const newId = `key-${Date.now()}-${formKeys.length}`;
    setFormKeys((prev) => [
      ...prev,
      {
        id: newId,
        apiKey: '',
        accountId: '',
        accountIdAction: formFamily === 'openai-compatibility' ? 'inherit' : 'unchanged',
        proxyUrl: '',
        weight: 1,
        isChanging: true,
      },
    ]);
    setExpandedKeyIds((prev) => {
      const next = new Set(prev);
      next.add(newId);
      return next;
    });
  };

  const headersPayload = () => {
    const payload: Record<string, string> = {};
    for (const header of formHeaders) {
      if (header.key.trim() !== '') {
        payload[header.key.trim()] = header.value.trim();
      }
    }
    return payload;
  };

  // The probe carries a real minimal inference request, not a model-list
  // fetch: a key that lists models may still fail to serve. The model is
  // the drawer's test choice (which may be a configured model or any typed ID),
  // falling back to its first configured model when left empty.
  const resolveTestModel = (): string => {
    const trimmedTestModel = formTestModel.trim();
    if (trimmedTestModel !== '') return trimmedTestModel;
    return formModels.map((item) => item.name.trim()).find((name) => name !== '') ?? '';
  };

  const resolveUseMaxCompletionTokens = (model: string): boolean | undefined => {
    if (formFamily !== 'openai-compatibility') return undefined;
    const normalize = (value: string) => {
      const trimmed = value.trim();
      const lastOpen = trimmed.lastIndexOf('(');
      return (lastOpen !== -1 && trimmed.endsWith(')') ? trimmed.slice(0, lastOpen) : trimmed)
        .trim()
        .toLowerCase();
    };
    const normalized = normalize(model);
    if (!normalized) return undefined;
    const matched =
      formModels.find((item) => normalize(item.name) === normalized)
      ?? formModels.find((item) => normalize(item.alias) === normalized);
    if (matched?.options.useMaxCompletionTokens) return true;
    // When the saved connection enabled max_completion_tokens for this model
    // and the draft disables or removes it, send explicit false so the server
    // probes the edited draft rather than falling back to the stored setting.
    const storedModels = editingApiConnection?.family === formFamily ? (editingApiConnection.model_entries ?? []) : [];
    const storedMatched =
      storedModels.find((item) => normalize(item.name) === normalized)
      ?? storedModels.find((item) => normalize(item.alias ?? '') === normalized);
    if (storedMatched?.options?.use_max_completion_tokens) return false;
    return undefined;
  };

  const testApiConnectionKey = async (k: FormKeyItem): Promise<{
    ok: boolean;
    attempted?: boolean;
    model?: string;
    statusCode?: number;
    latencyMs?: number;
    error?: unknown;
  }> => {
    const apiKey = k.apiKey?.trim() || '';
    if (!apiKey) {
      toast.warning(t('pro.test_key_empty'));
      return { ok: false };
    }
    const model = resolveTestModel();
    if (!model) {
      toast.warning(t('pro.test_model_required'));
      return { ok: false };
    }
    try {
      const probed = await api.probeProvider({
        provider_id: editingApiConnection?.family === formFamily ? editingApiConnection.id : undefined,
        family: formFamily,
        base_url: formBaseURL.trim(),
        api_key: apiKey,
        proxy_url: k.proxyUrl?.trim() || '',
        model,
        headers: headersPayload(),
        // A vertex draft with Interactions enabled is served through that
        // dialect; the server falls back to the stored entry for saved ones.
        interactions: formFamily === 'vertex' ? formBehavior.interactions : undefined,
        use_max_completion_tokens: resolveUseMaxCompletionTokens(model),
      });
      const testedModel = probed.model || model;
      return probed.ok
        ? { ok: true, attempted: true, model: testedModel, statusCode: probed.status_code, latencyMs: probed.latency_ms }
        : {
            ok: false,
            attempted: true,
            model: testedModel,
            statusCode: probed.status_code,
            latencyMs: probed.latency_ms,
            error: probed.error || t('pro.test_key_failed'),
          };
    } catch (error) {
      return { ok: false, attempted: true, model, error };
    }
  };

  const recordKeyProbeResult = (
    keyId: string,
    result: Awaited<ReturnType<typeof testApiConnectionKey>>,
  ) => {
    if (!result.attempted) return;
    setKeyProbeResults((prev) => ({
      ...prev,
      [keyId]: result.ok
        ? {
            status: 'ok',
            model: result.model,
            statusCode: result.statusCode,
            latencyMs: result.latencyMs,
          }
        : {
            status: 'error',
            model: result.model,
            statusCode: result.statusCode,
            latencyMs: result.latencyMs,
            error: describeError(result.error) || t('pro.test_key_failed'),
          },
    }));
  };

  const handleTestKey = async (k: FormKeyItem, idx: number) => {
    const session = probeSessionRef.current;
    const keySigAtStart = `${(k.apiKey ?? '').trim()}\u0000${(k.proxyUrl ?? '').trim()}`;
    const gen = claimKeyProbeGen(k.id);
    clearProbeResultsForKeys([k.id]);
    incrementProbeKeys([k.id]);
    const hide = toast.pending(t('pro.testing_key', { n: idx + 1 }));
    pendingProbeDismissersRef.current.add(hide);
    try {
      const result = await testApiConnectionKey(k);
      if (
        probeSessionRef.current !== session
        || keyProbeSignaturesRef.current.get(k.id) !== keySigAtStart
        || activeKeyProbeGenRef.current.get(k.id) !== gen
      ) return;
      recordKeyProbeResult(k.id, result);
      if (result.ok) {
        toast.success(t('pro.test_key_ok', { n: idx + 1 }));
        return;
      }
      if (result.error) {
        toast.error(t('pro.test_key_failed'), { detail: describeError(result.error), isPersistent: true });
      }
    } finally {
      pendingProbeDismissersRef.current.delete(hide);
      hide();
      if (probeSessionRef.current === session) {
        decrementProbeKeys([k.id]);
      }
    }
  };

  const handleTestAllKeys = async () => {
    const keys = formKeys.filter((k) => k.apiKey && k.apiKey.trim() !== '');
    const hasAny = keys.length > 0;
    if (!hasAny) {
      toast.warning(t('pro.test_key_empty'));
      return;
    }
    // Families without a base URL fall back to their official endpoint on the
    // server; only ones CPA would silently drop without it are gated here.
    if (lookupProviderFamily(formFamily)?.requiresBaseURL && !formBaseURL.trim()) {
      toast.warning(t('pro.pull_requires_base_url'));
      return;
    }
    // Resolve the model once up front: without one no probe can run, and
    // per-key warnings followed by a success toast would claim tests ran.
    if (!resolveTestModel()) {
      toast.warning(t('pro.test_model_required'));
      return;
    }
    const session = probeSessionRef.current;
    const queuedKeys = keys.map((key) => ({
      key,
      sig: `${(key.apiKey ?? '').trim()}\u0000${(key.proxyUrl ?? '').trim()}`,
      gen: claimKeyProbeGen(key.id),
    }));
    const keyIds = queuedKeys.map((entry) => entry.key.id);
    clearProbeResultsForKeys(keyIds);
    setIsTestingAllKeys(true);
    incrementProbeKeys(keyIds);
    const hide = toast.pending(t('pro.testing_all'));
    pendingProbeDismissersRef.current.add(hide);
    try {
      // Bound concurrent upstream probe requests so multi-key providers do not burst CPA.
      const results: Array<Awaited<ReturnType<typeof testApiConnectionKey>> | undefined> = new Array(queuedKeys.length);
      let cursor = 0;
      const concurrency = Math.min(4, queuedKeys.length);
      await Promise.all(Array.from({ length: concurrency }, async () => {
        while (cursor < queuedKeys.length) {
          const idx = cursor++;
          if (probeSessionRef.current !== session) return;
          const entry = queuedKeys[idx]!;
          // Skip queued keys whose credential, proxy, or probe generation changed
          // before dispatch so stale snapshots never overwrite newer attempts.
          if (
            keyProbeSignaturesRef.current.get(entry.key.id) !== entry.sig
            || activeKeyProbeGenRef.current.get(entry.key.id) !== entry.gen
          ) continue;
          const result = await testApiConnectionKey(entry.key);
          if (probeSessionRef.current !== session) return;
          if (
            keyProbeSignaturesRef.current.get(entry.key.id) !== entry.sig
            || activeKeyProbeGenRef.current.get(entry.key.id) !== entry.gen
          ) continue;
          results[idx] = result;
          recordKeyProbeResult(entry.key.id, result);
        }
      }));
      if (probeSessionRef.current !== session) return;
      // Only keys still matching their snapshot contribute to the batch verdict; skipped
      // edited keys keep no verdict until re-tested.
      const settled = results.filter((result): result is NonNullable<typeof result> => result !== undefined);
      if (settled.length === 0) return;
      const failed = settled.filter((result) => !result.ok);
      const passed = settled.length - failed.length;
      if (failed.length === 0) {
        const messageKey = settled.length === queuedKeys.length ? 'pro.test_all_ok' : 'pro.test_all_subset_ok';
        toast.success(t(messageKey, { count: settled.length }));
        return;
      }
      const firstError = failed[0]?.error;
      if (passed > 0) {
        toast.error(t('pro.test_all_partial', { passed, failed: failed.length }), {
          detail: describeError(firstError),
          isPersistent: true,
        });
        return;
      }
      toast.error(t('pro.test_key_failed'), { detail: describeError(firstError), isPersistent: true });
    } finally {
      pendingProbeDismissersRef.current.delete(hide);
      hide();
      if (probeSessionRef.current === session) {
        setIsTestingAllKeys(false);
        decrementProbeKeys(keyIds);
      }
    }
  };

  const handleCloseApiConnectionDrawer = React.useCallback(() => {
    drawerSessionRef.current += 1;
    modelFetchSeqRef.current += 1;
    resetProbeState();
    setEndpointModels([]);
    setIsPullingModels(false);
    setApiConnectionDrawerOpen(false);
  }, [resetProbeState]);

  const closeDrawerForSession = (session: number) => {
    if (drawerSessionRef.current === session) {
      handleCloseApiConnectionDrawer();
    }
  };

  /**
   * Inline feedback for the website field.
   *
   * The server refuses any scheme it cannot render as a link, so the field says
   * so before the save rather than turning the refusal into a failed request. An
   * empty field is valid: it means the connection has no website.
   */
  const websiteInputState = React.useMemo(() => {
    const trimmed = formWebsite.trim();
    if (!trimmed || isSafeExternalURL(trimmed)) return { status: undefined, help: undefined };
    return {
      status: 'error' as const,
      help: t('pro.field_website_invalid'),
    };
  }, [formWebsite, t]);

  /**
   * Connection enable/disable toggles mutate the shared TanStack Query caches on the
   * exact click frame via useOptimisticProviderStatusMutation and coalesce inside
   * the Go StateCoordinator's 250ms write-behind window. Per-connection sequence and
   * in-flight counters ensure overlapping multi-row or rapid single-row clicks
   * always clear busy indicators and never overwrite a newer click's state.
   */

  // Connection write refusals carry stable codes, so the toast names the problem
  // in the console's language instead of showing the facade's English prose.
  // Every code names one thing the operator has to change.
  const apiConnectionWriteMessage = (err: unknown): string => {
    switch (apiErrorCode(err)) {
      case 'provider_key_required': return t('pro.error_key_required');
      case 'provider_connection_pool_invalid': return t('pool.invalid');
      case 'provider_duplicate_key': return t('pro.error_duplicate_key');
      case 'provider_credential_exists': return t('pro.error_credential_exists');
      case 'provider_hidden_duplicate_conflict': return t('pro.error_hidden_duplicate_conflict');
      case 'provider_revision_proof_missing': return t('pro.error_revision_proof_missing');
      case 'provider_stale_identity': return t('pro.error_stale_identity');
      case 'write_busy': return t('pro.status_update_busy');
      case 'provider_commit_partial': return t('pro.error_partial_commit');
      case 'provider_metadata_unverified': return t('pro.error_metadata_unverified');
      case 'provider_archive_failed': return t('pro.error_archive_failed');
      case 'provider_mixed_key_status_unsupported': return t('pro.error_mixed_key_status');
      case 'provider_model_exclusions_unsupported': return t('pro.error_model_exclusions_unsupported');
      case 'provider_distinct_policy_unsupported': return t('pro.error_distinct_policy_unsupported');
      case 'provider_key_overrides_unsupported': return t('pro.error_key_overrides_unsupported');
      case 'request_too_large': return t('common.request_too_large');
      case 'cpa_request_too_large': return t('cfg.save_too_large');
      default: return describeError(err);
    }
  };

  const [busyApiConnectionIds, setBusyApiConnectionIds] = useState<Set<string>>(new Set());
  const inFlightCountRef = useRef<Map<string, number>>(new Map());
  const apiConnectionToggleChainRef = useRef<Map<string, Promise<boolean>>>(new Map());

  const statusMutation = useOptimisticProviderStatusMutation({
    formatError: (err) => t('pro.status_update_failed', { msg: apiConnectionWriteMessage(err) }),
  });

  const toggleApiConnectionStatus = (id: string, isEnabled: boolean) => {
    const row =
      queryClient
        .getQueryData<ApiConnectionListData>(['management-providers', true])
        ?.providers.find((apiConnection) => apiConnection.id === id)
      ?? queryClient
        .getQueryData<ApiConnectionListData>(['management-providers', false])
        ?.providers.find((apiConnection) => apiConnection.id === id);
    const expectedAuthIndex = row?.auth_index;
    const expectedAuthIndexes = connectionExpectedAuthIndexes(row);
    const expectedName = row?.upstream_name || row?.name;

    // Paint the optimistic switch flip synchronously on the click frame even when an
    // earlier request for the same connection is still in flight on the wire.
    for (const includeKeys of [true, false] as const) {
      queryClient.setQueryData<ApiConnectionListData>(
        ['management-providers', includeKeys],
        (current) =>
          current
            ? {
                ...current,
                providers: current.providers.map((p) =>
                  p.id === id ? { ...p, disabled: !isEnabled } : p,
                ),
              }
            : current,
      );
    }

    const nextInFlight = (inFlightCountRef.current.get(id) ?? 0) + 1;
    inFlightCountRef.current.set(id, nextInFlight);
    setBusyApiConnectionIds((prev) => (prev.has(id) ? prev : new Set(prev).add(id)));

    const previous = apiConnectionToggleChainRef.current.get(id) ?? Promise.resolve(false);
    const run = previous
      .catch(() => undefined)
      .then(async () => {
        try {
          await statusMutation.mutateAsync({
            id,
            isEnabled,
            expectedAuthIndex,
            expectedAuthIndexes,
            expectedName,
            connection: true,
          });
          return true;
        } catch {
          // Snapshot rollback and localized toast are handled by useOptimisticProviderStatusMutation.
          return false;
        }
      })
      .finally(() => {
        if (apiConnectionToggleChainRef.current.get(id) === run) {
          apiConnectionToggleChainRef.current.delete(id);
        }
        const remaining = (inFlightCountRef.current.get(id) ?? 1) - 1;
        if (remaining <= 0) {
          inFlightCountRef.current.delete(id);
          setBusyApiConnectionIds((prev) => {
            if (!prev.has(id)) return prev;
            const next = new Set(prev);
            next.delete(id);
            return next;
          });
        } else {
          inFlightCountRef.current.set(id, remaining);
        }
      });
    apiConnectionToggleChainRef.current.set(id, run);
    return run;
  };


  const createApiConnectionMutation = useMutation({
    mutationFn: ({ payload }: { payload: SaveProviderPayload; icon: string; drawerSession: number }) =>
      api.createManagementProvider(payload),
    // The icon is written only once on the created connection's anchor id.
    onSuccess: async (data, variables) => {
      const result = await writeApiConnectionIcon(data.id, variables.icon);
      if (!result.ok) {
        if (result.reason === 'refresh_failed') {
          toast.warning(t('pro.connection_saved_icon_failed'));
        }
        closeDrawerForSession(variables.drawerSession);
        void invalidateApiConnectionCatalogs();
        return;
      }
      toast.success(t('pro.connection_created'));
      closeDrawerForSession(variables.drawerSession);
      void invalidateApiConnectionCatalogs();
    },
    onError: (err: unknown) => {
      toast.error(apiConnectionWriteMessage(err));
    },
  });

  const updateApiConnectionMutation = useMutation({
    mutationFn: ({
      id,
      payload,
    }: {
      id: string;
      payload: SaveProviderPayload;
      icon: string;
      drawerSession: number;
    }) => api.updateManagementProvider(id, payload, { connection: true }),
    onSuccess: async (data, variables) => {
      // Reconcile every cached positional provider overlay in one fetch so
      // resizes, family moves, and in-place key reorders refresh their values
      // and per-key layout revisions without letting a pending balance-pin or
      // order write abort the icon update.
      const refreshed = await reconcilePreferenceKeys(
        queryClient,
        [
          PROVIDER_ICONS_PREFERENCE,
          PROVIDER_BALANCE_PINS_PREFERENCE,
          'provider_order',
          'routing_card_order',
          'dashboard_provider_order',
        ],
        { loadIfMissing: true, requiredKeys: [PROVIDER_ICONS_PREFERENCE] },
      );
      if (!refreshed) {
        toast.warning(t('pro.connection_saved_icon_failed'));
        closeDrawerForSession(variables.drawerSession);
        void invalidateApiConnectionCatalogs();
        return;
      }
      const result = await writeApiConnectionIcon(data.id, variables.icon);
      if (!result.ok) {
        if (result.reason === 'refresh_failed') {
          toast.warning(t('pro.connection_saved_icon_failed'));
        }
        closeDrawerForSession(variables.drawerSession);
        void invalidateApiConnectionCatalogs();
        return;
      }
      toast.success(t('pro.connection_updated'));
      closeDrawerForSession(variables.drawerSession);
      void invalidateApiConnectionCatalogs();
    },
    onError: (err: unknown, variables) => {
      const code = apiErrorCode(err);
      if (code === 'provider_commit_partial' || code === 'provider_metadata_unverified') {
        closeDrawerForSession(variables.drawerSession);
        void invalidateApiConnectionCatalogs();
        void queryClient.invalidateQueries({ queryKey: ['preferences'] });
      }
      toast.error(apiConnectionWriteMessage(err));
    },
  });

  const deleteApiConnectionMutation = useMutation({
    mutationFn: (apiConnection: ProviderItem) =>
      api.deleteManagementProvider(apiConnection.id, {
        connection: true,
        expectedAuthIndex: apiConnection.auth_index,
        expectedAuthIndexes: connectionExpectedAuthIndexes(apiConnection),
        expectedName: apiConnection.upstream_name,
      }),
    onSuccess: (data, apiConnection) => {
      toast.success(t('pro.connection_deleted'));
      const removedCount = data.ids?.length ?? apiConnection.connection_member_ids?.length ?? 1;
      shiftCachedApiConnectionIcons(apiConnection.id, removedCount);
      void queryClient.invalidateQueries({ queryKey: ['custom-icons'] });
      // The server re-keyed the positional overlays, among them the provider and routing-card
      // orders, which the preference cache would otherwise keep under the pre-delete ids.
      void queryClient.invalidateQueries({ queryKey: ['preferences'] });
      void invalidateApiConnectionCatalogs();
    },
    onError: (err: unknown) => {
      toast.error(apiConnectionWriteMessage(err));
    },
  });

  /**
   * Names a row from the list, or clears its name, without opening the editor. The outcome is a
   * toast; the promise answers whether the name was saved, so the field stays open over one that
   * was not. A row another session shifted is refused and the list re-read.
   */
  const renameApiConnection = async (apiConnection: ProviderItem, name: string): Promise<boolean> => {
    const next = name.trim();
    // The server counts code points and refuses control characters under the credential-name
    // rules; checking here gives the refusal the same localized message.
    const problem = credentialNameProblem(next);
    if (problem) {
      toast.warning(problem === 'too_long'
        ? t('af.rename_too_long', { n: MAX_CREDENTIAL_NAME_LENGTH })
        : t('af.rename_control'));
      return false;
    }
    try {
      await api.setManagementProviderName(apiConnection.id, next, {
        expectedAuthIndex: apiConnection.auth_index,
        expectedAuthIndexes: connectionExpectedAuthIndexes(apiConnection),
        expectedName: apiConnection.upstream_name,
        connection: true,
      });
      toast.success(t(next ? 'af.renamed' : 'af.rename_cleared'));
      await invalidateApiConnectionCatalogs();
      return true;
    } catch (err) {
      toast.error(apiConnectionWriteMessage(err));
      if (apiErrorCode(err) === 'provider_stale_identity') {
        await invalidateApiConnectionCatalogs();
      }
      return false;
    }
  };

  const handleOpenCreate = React.useCallback(() => {
    drawerSessionRef.current += 1;
    resetProbeState();
    setEditingApiConnection(null);
    setFormFamily('openai-compatibility');
    setFormName('');
    setFormAccountID('');
    setFormBaseURL('');
    setFormWebsite('');
    setFormBalanceKey('');
    setIsBalanceKeyRemoved(false);
    setFormPrefix('');
    setFormPriority(null);
    setFormDisabled(false);
    setFormConnectionPool(EMPTY_CONNECTION_POOL_DRAFT);
    setFormPolicy(EMPTY_RUNTIME_POLICY_DRAFT);
    setFormBehavior(EMPTY_BEHAVIOR_DRAFT);
    setPolicySectionOpen(false);
    setIsPolicyChecked(false);
    setFormTestModel('');
    setFormIcon('OpenAI');
    setIconManuallySelected(false);
    const initKeyId = 'key-init-1';
    setFormKeys([{ id: initKeyId, apiKey: '', accountId: '', proxyUrl: '', weight: 1, isChanging: true }]);
    setExpandedKeyIds(new Set([initKeyId]));
    setFormHeaders([]);
    modelFetchSeqRef.current++;
    setFormModels([]);
    setEndpointModels([]);
    setIsPullingModels(false);
    setExpandedModelIds(new Set());
    setKeysSectionOpen(true);
    setHeadersSectionOpen(false);
    setModelsSectionOpen(false);
    setBalanceSectionOpen(false);
    setApiConnectionDrawerOpen(true);
  }, [resetProbeState]);

  const handleOpenEdit = React.useCallback((apiConnection: ProviderItem) => {
    const currentProviderIcons = providerIconsRef.current;
    drawerSessionRef.current += 1;
    resetProbeState();
    setEditingApiConnection(apiConnection);
    setFormFamily(apiConnection.family);
    setFormName(apiConnection.name);
    setFormAccountID(apiConnection.family === 'openai-compatibility' ? (apiConnection.account_id || '') : '');
    setFormBaseURL(apiConnection.base_url || '');
    setFormWebsite(apiConnection.website || '');
    setFormBalanceKey('');
    setIsBalanceKeyRemoved(false);
    setFormPrefix(apiConnection.prefix || '');
    setFormPriority(apiConnection.priority != null ? apiConnection.priority : null);
    setFormDisabled(apiConnection.disabled);
    setFormConnectionPool(readConnectionPoolDraft(apiConnection.connection_pool?.defaults));
    setFormPolicy(readRuntimePolicyDraft(apiConnection));
    setFormBehavior(readBehaviorDraft(apiConnection));
    setPolicySectionOpen(false);
    setIsPolicyChecked(false);

    setFormTestModel(apiConnection.test_model || '');
    const existingIcon = resolveProviderPickerIcon(apiConnection, { providerIcons: currentProviderIcons });
    setFormIcon(existingIcon);
    setIconManuallySelected(Boolean(currentProviderIcons[apiConnection.id] || currentProviderIcons[apiConnection.name]));
    // Populate keys (plaintext — the tool mirrors the CPA config file as-is)
    if (apiConnection.key_entries && apiConnection.key_entries.length > 0) {
      setFormKeys(
        apiConnection.key_entries.map((k, i) => ({
          id: `key-edit-${i}`,
          connectionPool: readConnectionPoolDraft(k.connection_pool),
          storedConnectionPool: k.connection_pool,
          disableImageGeneration: readDisableImageGenerationOverride(k.disable_image_generation),
          storedDisableImageGeneration: k.disable_image_generation
            ? readDisableImageGenerationOverride(k.disable_image_generation)
            : undefined,
          storedIndex: k.index,
          apiKey: k.api_key || '',
          accountId: k.account_id || '',
          storedAccountId: (k.account_id || '').trim(),
          accountIdAction: apiConnection.family === 'openai-compatibility' && !(k.account_id || '').trim()
            ? 'inherit'
            : 'unchanged',
          proxyUrl: k.proxy_url,
          weight: k.weight ?? 1,
          isChanging: false,
        }))
      );
      setExpandedKeyIds(new Set());
    } else if (apiConnection.api_key) {
      const initialKeyAccountId = apiConnection.family === 'openai-compatibility'
        ? ''
        : (apiConnection.key_account_ids?.[0] || '');
      setFormKeys([
        {
          id: 'key-edit-0',
          apiKey: apiConnection.api_key,
          accountId: initialKeyAccountId,
          storedAccountId: initialKeyAccountId.trim(),
          accountIdAction: apiConnection.family === 'openai-compatibility' && !initialKeyAccountId.trim()
            ? 'inherit'
            : 'unchanged',
          weight: 1,
          isChanging: false,
        },
      ]);
      setExpandedKeyIds(new Set());
    } else {
      const initKeyId = 'key-new-0';
      setFormKeys([{
        id: initKeyId,
        apiKey: '',
        accountId: '',
        accountIdAction: apiConnection.family === 'openai-compatibility' ? 'inherit' : 'unchanged',
        proxyUrl: '',
        weight: 1,
        isChanging: true,
      }]);
      setExpandedKeyIds(new Set([initKeyId]));
    }

    setKeysSectionOpen(true);
    setHeadersSectionOpen(false);
    setModelsSectionOpen(false);
    setBalanceSectionOpen(false);

    // Populate headers
    if (apiConnection.headers && Object.keys(apiConnection.headers).length > 0) {
      setFormHeaders(
        Object.entries(apiConnection.headers).map(([k, v], i) => ({
          id: `hdr-edit-${i}`,
          key: k,
          value: v,
        }))
      );
    } else {
      setFormHeaders([]);
    }

    // Populate models
    if (apiConnection.model_entries && apiConnection.model_entries.length > 0) {
      setFormModels(
        apiConnection.model_entries.map((m, i) => ({
          id: `model-edit-${i}`,
          name: m.name,
          alias: m.alias || '',
          image: m.image || false,
          thinking: m.thinking ? { levels: m.thinking.levels || [] } : { levels: [] },
          options: readModelOptionsDraft(m.options),
        }))
      );
    } else if (apiConnection.models && apiConnection.models.length > 0) {
      setFormModels(
        apiConnection.models.map((m, i) => ({
          id: `model-edit-${i}`,
          name: m,
          alias: '',
          image: false,
          thinking: { levels: [] },
          options: EMPTY_MODEL_OPTIONS_DRAFT,
        }))
      );
    } else {
      setFormModels([]);
    }
    modelFetchSeqRef.current++;
    setEndpointModels([]);
    setIsPullingModels(false);
    setExpandedModelIds(new Set());

    setApiConnectionDrawerOpen(true);
  }, [resetProbeState]);

  const handleSaveApiConnection = () => {
    if (lookupProviderFamily(formFamily)?.requiresBaseURL && !formBaseURL.trim()) {
      toast.warning(t('pro.base_url_required'));
      return;
    }

    const hasGroupPoolEdit = connectionPoolEdit(formConnectionPool, editingApiConnection?.connection_pool?.defaults) !== undefined;
    const isGroupPoolInvalid = hasGroupPoolEdit && !isConnectionPoolValid(formConnectionPool);
    const invalidPoolKey = formKeys.find(key =>
      key.connectionPool && connectionPoolEdit(key.connectionPool, key.storedConnectionPool) !== undefined && !isConnectionPoolValid(key.connectionPool));
    if (isGroupPoolInvalid || invalidPoolKey) {
      if (isGroupPoolInvalid) setPolicySectionOpen(true);
      if (invalidPoolKey) {
        setKeysSectionOpen(true);
        setExpandedKeyIds(previous => new Set([...previous, invalidPoolKey.id]));
      }
      toast.warning(t('pool.invalid'));
      return;
    }
    const family = lookupProviderFamily(formFamily);
    const supportsErrorRules = family?.supportsErrorRules ?? false;
    const policyProblem = runtimePolicyProblem(formPolicy, supportsErrorRules);
    if (policyProblem) {
      // The section opens on the problem: a refusal pointing into a collapsed group cannot be acted on.
      setIsPolicyChecked(true);
      setPolicySectionOpen(true);
      toast.warning(
        policyProblem.kind === 'retry'
          ? t('policy.retry_invalid')
          : t('policy.rule_invalid', { n: policyProblem.position + 1 }),
      );
      return;
    }

    const modelOptionFields = family?.modelOptionFields ?? [];
    const invalidModel = formModels.find(
      (model) => model.name.trim() !== '' && modelOptionsProblem(model.options, modelOptionFields) !== null,
    );
    if (invalidModel) {
      // The row opens on the problem, which it states beside the field at fault.
      setExpandedModelIds((prev) => new Set([...prev, invalidModel.id]));
      toast.warning(t('pro.model_options_invalid', { model: invalidModel.name.trim() }));
      return;
    }

    const supportsDisableImageGeneration = family?.behaviorSwitches?.includes('disable_image_generation') ?? false;
    const isMovingFromCompatToNative = Boolean(
      editingApiConnection?.family === 'openai-compatibility' && formFamily !== 'openai-compatibility',
    );
    const keysPayload: SaveProviderKeyItem[] = formKeys.map((k) => {
      const accountIdEdit = resolveKeyAccountIdEdit(k, {
        isEditing: Boolean(editingApiConnection),
        targetFamily: formFamily,
        isMovingFromCompatToNative,
      });
      return {
        api_key: k.apiKey || '',
        ...(accountIdEdit !== undefined ? { account_id: accountIdEdit } : {}),
        connection_pool: k.connectionPool ? connectionPoolEdit(k.connectionPool, k.storedConnectionPool) : undefined,
        disable_image_generation: keyDisableImageGenerationEdit(
          k.disableImageGeneration,
          k.storedDisableImageGeneration,
          supportsDisableImageGeneration,
        ),
        proxy_url: k.proxyUrl || '',
        source_index: k.storedIndex,
        weight: k.weight,
      };
    });

    const supportsModelImage = lookupProviderFamily(formFamily)?.supportsModelImage ?? false;
    const modelsPayload: SaveProviderModelItem[] = formModels
      .filter((m) => m.name.trim() !== '')
      .map((m) => ({
        name: m.name.trim(),
        alias: m.alias.trim() || undefined,
        image: supportsModelImage && (m.image || false),
        thinking:
          m.thinking && m.thinking.levels && m.thinking.levels.length > 0
            ? { levels: m.thinking.levels }
            : undefined,
        options: buildModelOptions(m.options, modelOptionFields),
      }));

    const headersPayload: Record<string, string> = {};
    for (const h of formHeaders) {
      if (h.key.trim() !== '') {
        headersPayload[h.key.trim()] = h.value.trim();
      }
    }

    const isSameFamilyEdit = Boolean(editingApiConnection && formFamily === editingApiConnection.family);
    const previousBehavior = isSameFamilyEdit && editingApiConnection
      ? readBehaviorDraft(editingApiConnection)
      : undefined;
    const providerAccountIdEdit = resolveProviderAccountIdEdit({
      draftAccountId: formAccountID,
      targetFamily: formFamily,
      editingConnection: editingApiConnection,
    });
    const payload: SaveProviderPayload = {
      family: formFamily,
      connection_pool: connectionPoolEdit(formConnectionPool, editingApiConnection?.connection_pool?.defaults),
      expected_auth_index: editingApiConnection?.auth_index,
      expected_auth_indexes: connectionExpectedAuthIndexes(editingApiConnection),
      expected_name: editingApiConnection?.upstream_name || editingApiConnection?.name,
      name: formName.trim() || 'Custom Provider',
      ...(providerAccountIdEdit !== undefined ? { account_id: providerAccountIdEdit } : {}),
      base_url: formBaseURL.trim(),
      website: formWebsite.trim(),
      balance_key: balanceKeyEdit({
        isRequired: Boolean(recognizeOfficialProvider(formBaseURL)?.balanceKey),
        draft: formBalanceKey,
        isRemoved: isBalanceKeyRemoved,
        isStored: Boolean(editingApiConnection?.balance_key_configured),
      }),
      test_model: formTestModel.trim(),
      prefix: formPrefix.trim(),
      priority: formPriority != null ? formPriority : undefined,
      runtime_policy: buildRuntimePolicy(formPolicy, supportsErrorRules),
      behavior: buildBehavior(formBehavior, family?.behaviorSwitches, previousBehavior),
      disabled: formDisabled,
      keys: keysPayload,
      model_entries: modelsPayload,
      headers: headersPayload,
    };

    const drawerSession = drawerSessionRef.current;
    // The icon travels with the write rather than being stored here: it is keyed
    // by the id the server answers with, and for a create that id does not exist
    // until the row does.
    if (editingApiConnection) {
      updateApiConnectionMutation.mutate({
        id: editingApiConnection.id,
        payload,
        icon: formIcon,
        drawerSession,
      });
    } else {
      createApiConnectionMutation.mutate({ payload, icon: formIcon, drawerSession });
    }
  };

  return {
    createApiConnectionMutation,
    deleteApiConnectionMutation,
    updateApiConnectionMutation,
    renameApiConnection,
    toggleApiConnectionStatus,
    busyApiConnectionIds,
    testingKeyIds,
    keyProbeResults,
    isTestingAllKeys,
    isApiConnectionDrawerOpen,
    editingApiConnection,
    formFamily,
    setFormFamily,
    formName,
    setFormName,
    formAccountID,
    setFormAccountID,
    formBaseURL,
    setFormBaseURL,
    formWebsite,
    setFormWebsite,
    formBalanceKey,
    setFormBalanceKey,
    isBalanceKeyRemoved,
    setIsBalanceKeyRemoved,
    formPrefix,
    setFormPrefix,
    formPriority,
    setFormPriority,
    formDisabled,
    setFormDisabled,
    formConnectionPool,
    setFormConnectionPool,
    formPolicy,
    setFormPolicy,
    formBehavior,
    setFormBehavior,
    policySectionOpen,
    setPolicySectionOpen,
    isPolicyChecked,
    formKeys,
    setFormKeys,
    formHeaders,
    setFormHeaders,
    formModels,
    setFormModels,
    formTestModel,
    setFormTestModel,
    formIcon,
    setFormIcon,
    iconManuallySelected,
    setIconManuallySelected,
    iconPickerOpen,
    setIconPickerOpen,
    targetApiConnectionForIcon,
    setTargetApiConnectionForIcon,
    keysSectionOpen,
    setKeysSectionOpen,
    headersSectionOpen,
    setHeadersSectionOpen,
    modelsSectionOpen,
    setModelsSectionOpen,
    balanceSectionOpen,
    setBalanceSectionOpen,
    expandedKeyIds,
    setExpandedKeyIds,
    expandedModelIds,
    setExpandedModelIds,
    endpointModels,
    isModelPickerOpen,
    setIsModelPickerOpen,
    handleAddPickedModels,
    setEndpointModels,
    isPullingModels,
    setIsPullingModels,
    modelFetchSeqRef,
    websiteInputState,
    handlePullModels,
    toggleModelExpanded,
    handleAddModel,
    updateModelImage,
    toggleThinkingLevel,
    setThinkingLevels,
    handleSelectIcon,
    toggleKeyExpanded,
    handleKeyAdd,
    handleTestKey,
    handleTestAllKeys,
    handleCloseApiConnectionDrawer,
    handleOpenCreate,
    handleOpenEdit,
    handleSaveApiConnection,
  };
}
