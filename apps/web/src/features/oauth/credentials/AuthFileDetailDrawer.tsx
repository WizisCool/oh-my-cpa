import { CredentialConditionList } from '../CredentialSignals';
import type { CredentialFacts, CredentialFix, DetailSection } from '../credentialFacts';
import { CredentialRecoveryPanel } from './CredentialRecoveryPanel';
import { MetaLine } from '../../../shared/components/common/MetaLine';
import { BrandTile } from '../../../shared/components/common/BrandTile';
import { AutoPauseRules, EMPTY_AUTO_PAUSE_RULES, type AutoPauseRuleValues } from './AutoPauseRules';
import {
  DEFAULT_QUOTA_AUTO_PAUSE,
  QUOTA_AUTO_PAUSE_PREFERENCE,
  autoPauseOverridesEqual,
  autoPauseRemainingThreshold,
  autoPauseUsedThreshold,
  describeAutoPauseRules,
  getAutoPauseOverride,
  parseQuotaAutoPause,
  withAutoPauseOverride,
  type QuotaAutoPauseOverride,
  type QuotaAutoPauseOverrideMode,
  type QuotaAutoPauseSettings,
} from '../../../shared/types/quotaAutoPause';
import { usePreference } from '../../../shared/hooks/usePreference';
import { SecretInput } from '../../../shared/components/common/SecretInput';
import { StatusLabel } from '../../../shared/components/common/StatusLabel';
import type { MessageKey } from '../../../shared/i18n/catalog';
import React, { useEffect, useState, useCallback, useRef } from 'react';
import { Field } from '@/shared/components/ui/field';
import { DataTable } from '@/shared/components/common/DataTable';
import { DeclarativeTabs } from '@/shared/components/common/DeclarativeTabs';
import { Button } from '@/shared/components/ui/button';
import { Input } from '@/shared/components/ui/input';
import { Textarea } from '@/shared/components/ui/textarea';
import { Segmented } from '@/shared/components/ui/segmented';
import { NumberInput } from '../../../shared/components/common/NumberInput';
import { Switch } from '../../../shared/components/common/Switch';
import {
  SaveOutlined,
  DownloadOutlined,
  ExclamationCircleOutlined,
  CopyOutlined,
  SyncOutlined,
} from '../../../shared/components/icons';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { OAuthExcludedModelsPanel, type OAuthModelCatalogState } from './OAuthExcludedModelsPanel';
import { excludedModelRulesEqual, normalizeExcludedModelRules } from './oauthExcludedModelLogic';
import { normalizeOAuthModelAliasProvider } from './oauthModelAliasLogic';
import { api, ApiError, describeError } from '../../../shared/api/client';
import { QUERY_KEYS } from '../../../shared/api/queryKeys';
import { useT } from '../../../shared/i18n';
import type {
  ManagementAuthFile,
  ManagementAuthFileModel,
  ManagementAuthFileSafeFields,
} from '../../../shared/types/managementAuthFile';
import {
  credentialNameProblem,
  deriveAuthFileIdentity,
  MAX_CREDENTIAL_NAME_LENGTH,
} from './authFileLogic';
import styles from './AuthFileDetailDrawer.module.css';
import { copyText } from '../../../shared/utils/clipboard';
import { useConfirmModal, useToast } from '../../../shared/components/feedback';
import { LoadFailure, Notice } from '../../../shared/components/feedback';
import { CredentialPolicyEditor } from './CredentialPolicyEditor';
import { CredentialHeadersEditor, credentialHeaderPatch, readCredentialHeaders, type CredentialHeader } from './CredentialHeadersEditor';
import type { OAuthModelAliasValidationError } from './oauthModelAliasLogic';
import {
  EMPTY_CREDENTIAL_POLICY_DRAFT,
  MAX_CREDENTIAL_MODEL_ALIASES,
  buildCredentialPolicyPatch,
  credentialPolicyProblem,
  isSameCredentialPolicy,
  readCredentialPolicyDraft,
  type CredentialPolicyDraft,
} from './credentialPolicy';
import {
  buildVertexOpenAPIPatch,
  isVertexServiceAccount,
  MAX_VERTEX_OPENAPI_MODELS,
  readVertexOpenAPIDraft,
  vertexOpenAPIProblem,
  type VertexOpenAPIDraft,
  type VertexOpenAPIMode,
  type VertexOpenAPIProblem,
} from './vertexOpenAPI';
import { SearchInput } from '../../../shared/components/common/SearchInput';
import { FilterItem, FilterTransition } from '../../../shared/motion/filter';
import { SectionHeading } from '../../../shared/components/common/SectionHeading';
import { SettingRow } from '../../../shared/components/common/SettingRow';
import { ToolButton } from '../../../shared/components/common/ToolButton';
import { AppDrawer } from '../../../shared/components/common/AppDrawer';
import type { RecordPager } from '../../../shared/components/common/DrawerPager';
import { Tag } from '../../../shared/components/common/Tag';
import { FactList } from '../../../shared/components/common/FactList';
import { CredentialMark } from '../../../shared/components/LobeIcon';
import type { PluginOAuthLogos } from '../../../shared/types/pluginOAuthProviders';
import { getCredentialProviderMetadata } from '../../../shared/types/providerMetadata';
import { successRateTone } from '../../../shared/types/usageEventMetrics';


/** How long paging has to pause on a credential before its fields are read. */
const PAGING_REST_MS = 300;

interface AuthFileDetailDrawerProps {
  file: ManagementAuthFile | null;
  /** The credentials it can page through; a step asks about an unsaved draft as closing does. */
  pager?: RecordPager;
  /** Its key in the list, which closing returns focus to. */
  record?: React.Key;
  open: boolean;
  /** Hide the sheet without ending this editing session. */
  isSuspended?: boolean;
  afterOpenChange?: (open: boolean) => void;
  onClose: () => void;
  onSaved: (file?: ManagementAuthFile) => void;
  onDownload: (file: ManagementAuthFile) => void;
  onRecover?: () => void;
  quotaContent?: React.ReactNode;
  /** What the list says about this credential: its verdict and notices, in the same words. */
  facts?: CredentialFacts;
  /** Puts a condition right; a fix that leaves the drawer is only called once its draft is let go. */
  onFix?: (fix: CredentialFix) => void;
  /** The provider the list files this credential under, which names and marks it here too. */
  provider?: string;
  pluginLogos?: PluginOAuthLogos;
  /**
   * Whether this credential's windows gate its whole schedule, so a threshold pause
   * can act on it. `undefined` means the reading is not available yet and the rule
   * editor stays visible; `false` hides it, because a rule that cannot pause anything
   * would claim protection the credential does not have.
   */
  autoPauseSupported?: boolean;
  initialSection?: DetailSection;
  /**
   * Whether the safe fields may be written. The write is keyed by file name, so a
   * credential whose name does not identify one entry cannot be edited safely: the
   * request would land on whichever entry CPA resolves the name to.
   */
  canEdit?: boolean;
}

interface FormValues {
  display_name?: string;
  priority?: number;
  weight?: number;
  note?: string;
  prefix?: string;
  proxy_url?: string;
  expired?: string;
  disable_cooling?: boolean;
  websockets?: boolean;
  http_to_websockets?: boolean;
  using_api?: boolean;
  headers?: CredentialHeader[];
  excluded_models?: string[];
  openapi_mode?: VertexOpenAPIMode;
  openapi_location?: string;
  openapi_models?: string;
}

// Listed out so the translation check can see every key the alias rules can report.
const ALIAS_PROBLEM_KEYS: Record<OAuthModelAliasValidationError, MessageKey> = {
  provider: 'af.alias_error_provider',
  too_many: 'af.alias_error_too_many',
  name_alias_required: 'af.alias_error_name_alias_required',
  field_too_long: 'af.alias_error_field_too_long',
  alias_same: 'af.alias_error_alias_same',
  alias_duplicate: 'af.alias_error_alias_duplicate',
};
const VERTEX_PROBLEM_KEYS: Record<VertexOpenAPIProblem, MessageKey> = {
  location: 'af.vertex_openapi_location_invalid',
  models_too_many: 'af.vertex_openapi_models_too_many',
  model_too_long: 'af.vertex_openapi_model_too_long',
};
const MAX_CREDENTIAL_WEIGHT = 1_000_000;
const MAX_SAFE_INTEGER = Number.MAX_SAFE_INTEGER;

function formValues(
  file: ManagementAuthFile,
  safeFields?: ManagementAuthFileSafeFields,
): FormValues {
  return {
    display_name: file.display_name ?? '',
    priority: (safeFields ? safeFields.priority : file.priority) ?? undefined,
    weight: (safeFields ? safeFields.weight : file.weight) ?? undefined,
    note: safeFields?.note ?? file.note ?? '',
    prefix: safeFields?.prefix ?? '',
    proxy_url: safeFields?.proxy_url ?? '',
    expired: safeFields?.expired ?? '',
    disable_cooling: safeFields?.disable_cooling ?? false,
    websockets: safeFields?.websockets ?? false,
    http_to_websockets: safeFields?.http_to_websockets ?? false,
    using_api: safeFields?.using_api ?? false,
    headers: readCredentialHeaders(safeFields?.header_names),
    excluded_models: normalizeExcludedModelRules(safeFields?.excluded_models ?? []),
    ...vertexFormValues(readVertexOpenAPIDraft(safeFields)),
  };
}

function vertexFormValues(draft: VertexOpenAPIDraft): Pick<FormValues, 'openapi_mode' | 'openapi_location' | 'openapi_models'> {
  return { openapi_mode: draft.mode, openapi_location: draft.location, openapi_models: draft.models };
}

function vertexDraft(values: FormValues): VertexOpenAPIDraft {
  return { mode: values.openapi_mode ?? 'inherit', location: values.openapi_location ?? '', models: values.openapi_models ?? '' };
}

function sameFormValues(left: FormValues, right: FormValues): boolean {
  return (left.display_name ?? '') === (right.display_name ?? '')
    && left.priority === right.priority
    && left.weight === right.weight
    && (left.note ?? '') === (right.note ?? '')
    && (left.prefix ?? '') === (right.prefix ?? '')
    && (left.proxy_url ?? '') === (right.proxy_url ?? '')
    && (left.expired ?? '') === (right.expired ?? '')
    && Boolean(left.disable_cooling) === Boolean(right.disable_cooling)
    && Boolean(left.websockets) === Boolean(right.websockets)
    && Boolean(left.http_to_websockets) === Boolean(right.http_to_websockets)
    && Boolean(left.using_api) === Boolean(right.using_api)
    && excludedModelRulesEqual(left.excluded_models ?? [], right.excluded_models ?? [])
    && Object.keys(buildVertexOpenAPIPatch(vertexDraft(left), vertexDraft(right))).length === 0;
}

export const AuthFileDetailDrawer: React.FC<AuthFileDetailDrawerProps> = ({
  file,
  pager,
  record,
  open,
  isSuspended,
  afterOpenChange,
  onClose,
  onSaved,
  onDownload,
  onRecover,
  quotaContent,
  facts,
  onFix,
  initialSection = 'overview',
  canEdit = false,
  provider,
  pluginLogos,
  autoPauseSupported,
}) => {
  const t = useT();
  const modal = useConfirmModal();
  const toast = useToast();
  const queryClient = useQueryClient();
  const [draft, setDraft] = useState<FormValues>({});
  const [baseline, setBaseline] = useState<FormValues>({});
  const isVertex = file ? isVertexServiceAccount(file) : false;
  const family = normalizeOAuthModelAliasProvider(file?.provider?.trim() || file?.type || '');
  const isCodex = family === 'codex';
  const isXai = family === 'xai';
  const supportsWebsockets = isCodex || isXai;
  // The policy lives beside the form rather than in it: its rules are a nested, reorderable
  // list, which the flat field comparison the form's dirty check relies on cannot express.
  const [policy, setPolicy] = useState<CredentialPolicyDraft>(EMPTY_CREDENTIAL_POLICY_DRAFT);
  const [policyBaseline, setPolicyBaseline] = useState<CredentialPolicyDraft>(EMPTY_CREDENTIAL_POLICY_DRAFT);
  const [showProblems, setShowProblems] = useState(false);
  const autoPausePref = usePreference<QuotaAutoPauseSettings>(
    QUOTA_AUTO_PAUSE_PREFERENCE,
    DEFAULT_QUOTA_AUTO_PAUSE,
    parseQuotaAutoPause,
  );
  const [autoPause, setAutoPause] = useState<QuotaAutoPauseOverride>(() => getAutoPauseOverride(autoPausePref.value, file?.auth_index));
  const [autoPauseBaseline, setAutoPauseBaseline] = useState<QuotaAutoPauseOverride>(() => getAutoPauseOverride(autoPausePref.value, file?.auth_index));
  const [autoPauseRemembered, setAutoPauseRemembered] = useState<AutoPauseRuleValues>(EMPTY_AUTO_PAUSE_RULES);
  const headerPatch = React.useMemo(
    () => credentialHeaderPatch(draft.headers ?? [], baseline.headers ?? []),
    [draft.headers, baseline.headers],
  );
  const headerError = headerPatch.error ? t(headerPatch.error) : undefined;
  const isCredentialDirty = Boolean(headerPatch.headers || headerPatch.error)
    || !sameFormValues(draft, baseline)
    || !isSameCredentialPolicy(policy, policyBaseline);
  // A credential without whole-schedule windows has no rule to edit, and one whose reading
  // has not arrived yet has no confirmed answer. The section stays visible in both cases so
  // the layout does not jump, but its controls stay inert until support is confirmed: a
  // draft made before then could otherwise be saved as a rule the evaluator never applies.
  const isAutoPauseVisible = Boolean(file?.auth_index) && autoPauseSupported !== false;
  const canAutoPause = Boolean(file?.auth_index) && autoPauseSupported === true;
  const isAutoPauseDirty = canAutoPause && !autoPauseOverridesEqual(autoPause, autoPauseBaseline);
  const isDirty = isCredentialDirty || isAutoPauseDirty;
  const [modelFilter, setModelFilter] = useState('');
  const initialTab = initialSection === 'excluded' ? 'configuration' : initialSection;
  const [activeSection, setActiveSection] = useState(initialTab);
  const excludedSection = useRef<HTMLElement>(null);

  const resetPolicy = useCallback((next: CredentialPolicyDraft) => {
    setPolicy(next);
    setPolicyBaseline(next);
    setShowProblems(false);
  }, []);

  const sessionCounterRef = useRef(0);
  const currentSessionRef = useRef<number>(0);
  const isPendingRef = useRef<boolean>(false);
  const hasHydratedSafeFieldsRef = useRef<boolean>(false);
  const baselineRef = useRef<FormValues>({});

  useEffect(() => {
    return () => {
      currentSessionRef.current = 0;
      isPendingRef.current = false;
    };
  }, []);

  // Paging stays on the tab in hand: the reader is comparing one thing across credentials.
  const isPaging = useRef(false);
  // Reading a credential's fields is an audited act, so a credential only passed on the way to
  // another is not read: paging waits until it has come to rest.
  const [isPassing, setIsPassing] = useState(false);
  useEffect(() => {
    setModelFilter('');
    if (open && !isPaging.current) setActiveSection(initialTab);
    isPaging.current = false;
    const timer = setTimeout(() => setIsPassing(false), PAGING_REST_MS);
    return () => clearTimeout(timer);
  }, [file?.name, file?.auth_index, initialTab, open]);

  useEffect(() => {
    if (file && open) {
      sessionCounterRef.current += 1;
      const sid = sessionCounterRef.current;
      currentSessionRef.current = sid;
      hasHydratedSafeFieldsRef.current = false;

      const initial = formValues(file);
      baselineRef.current = initial;
      setBaseline(initial);
      setDraft(initial);
      resetPolicy(EMPTY_CREDENTIAL_POLICY_DRAFT);
      const initialAutoPause = getAutoPauseOverride(autoPausePref.value, file.auth_index);
      setAutoPauseBaseline(initialAutoPause);
      setAutoPause(initialAutoPause);
      setAutoPauseRemembered(EMPTY_AUTO_PAUSE_RULES);
    } else {
      currentSessionRef.current = 0;
      hasHydratedSafeFieldsRef.current = false;
      baselineRef.current = {};
      setDraft({});
      setBaseline({});
      resetPolicy(EMPTY_CREDENTIAL_POLICY_DRAFT);
      const emptyAutoPause: QuotaAutoPauseOverride = {
        mode: 'inherit',
        five_hour_max_used_percent: null,
        weekly_max_used_percent: null,
        monthly_max_used_percent: null,
      };
      setAutoPauseBaseline(emptyAutoPause);
      setAutoPause(emptyAutoPause);
      setAutoPauseRemembered(EMPTY_AUTO_PAUSE_RULES);
    }
  }, [file?.name, file?.auth_index, open, resetPolicy]);

  useEffect(() => {
    if (!file || !open || isAutoPauseDirty) return;
    const synced = getAutoPauseOverride(autoPausePref.value, file.auth_index);
    if (autoPauseOverridesEqual(synced, autoPauseBaseline)) return;
    setAutoPauseBaseline(synced);
    setAutoPause(synced);
  }, [autoPauseBaseline, autoPausePref.value, file, isAutoPauseDirty, open]);

  const updateDraft = (patch: Partial<FormValues>) => {
    setDraft((prev) => ({ ...prev, ...patch }));
  };

  const handleAutoPauseChange = (next: QuotaAutoPauseOverride) => {
    setAutoPause(next);
  };

  const saveMutation = useMutation({
    mutationFn: async ({
      fileName,
      authIndex,
      patch,
      displayName,
      nameVersion,
      autoPauseOverride,
      sessionId,
    }: {
      fileName: string;
      displayName?: string;
      nameVersion: number;
      authIndex?: string;
      patch: Record<string, unknown>;
      autoPauseOverride?: QuotaAutoPauseOverride;
      sessionId: number;
    }) => {
      if (autoPauseOverride && authIndex) {
        const res = await autoPausePref.set(withAutoPauseOverride(autoPausePref.value, authIndex, autoPauseOverride));
        if (!res.ok) throw new Error('__preference_failed__');
        if (sessionId === currentSessionRef.current) {
          setAutoPauseBaseline(autoPauseOverride);
        }
      }
      let savedName: { display_name?: string; display_name_version?: number } | undefined;
      if (displayName !== undefined) {
        savedName = await api.setManagementAuthFileDisplayName(fileName, displayName, nameVersion);
        // Keep the successful half of a combined save as the next baseline if CPA rejects its half.
        setBaseline((previous) => {
          const updated = { ...previous, display_name: savedName?.display_name ?? '' };
          baselineRef.current = updated;
          return updated;
        });
        await queryClient.invalidateQueries({ queryKey: ['management-auth-files'] });
      }
      if (Object.keys(patch).length === 0) return { file: file ? { ...file, display_name: savedName?.display_name, display_name_version: savedName?.display_name_version } : undefined, fields: undefined };
      const response = await api.patchManagementAuthFileFields(fileName, patch, authIndex);
      if (response.file) response.file = { ...response.file,
        display_name: savedName?.display_name ?? file?.display_name,
        display_name_version: savedName?.display_name_version ?? file?.display_name_version };
      return response;
    },
    onSuccess: (response, variables) => {
      isPendingRef.current = false;
      onSaved(response.file);
      if (Object.keys(variables.patch).length > 0) {
        void queryClient.invalidateQueries({ queryKey: ['auth-file-models', variables.fileName, variables.authIndex], refetchType: 'none' });
        void queryClient.invalidateQueries({ queryKey: QUERY_KEYS.modelSquare, refetchType: 'none' });
        if (!response.fields) {
          void queryClient.invalidateQueries({ queryKey: ['auth-file-safe-fields', variables.fileName, variables.authIndex], refetchType: 'none' });
        }
      }
      if (variables.sessionId === currentSessionRef.current) {
        if (response.file) {
          const next = formValues(response.file, response.fields);
          baselineRef.current = next;
          setBaseline(next);
          setDraft(next);
        }
        if (response.fields) resetPolicy(readCredentialPolicyDraft(response.fields));
        if (variables.autoPauseOverride) {
          setAutoPauseBaseline(variables.autoPauseOverride);
          setAutoPause(variables.autoPauseOverride);
        }
        if (response.fields) {
          queryClient.setQueryData(
            ['auth-file-safe-fields', variables.fileName, variables.authIndex],
            response.fields,
          );
        }
        toast.success(t('af.save_fields_success'));
        onClose();
      }
    },
    onError: (err: unknown) => {
      isPendingRef.current = false;
      if (err instanceof Error && err.message === '__preference_failed__') return;
      const msg = describeError(err);
      toast.error(msg);
    },
  });

  const refreshMutation = useMutation({
    mutationFn: ({ fileName, authIndex }: { fileName: string; authIndex?: string }) =>
      api.refreshManagementAuthFile(fileName, authIndex),
    onSuccess: () => {
      // The renewed credential changes its status and expiry, which the lists behind the drawer show.
      onSaved();
      toast.success(t('af.refresh_success'));
    },
    onError: (err: unknown) => {
      toast.error(t('af.refresh_failed', { msg: describeError(err) }));
    },
  });

  const confirmDiscardFor = useCallback((action: () => void) => {
    if (saveMutation.isPending || isPendingRef.current) return;
    if (isDirty) {
      modal.confirm({
        title: t('af.unsaved_confirm_title'),
        icon: <ExclamationCircleOutlined />,
        content: t('af.unsaved_confirm_desc'),
        okText: t('common.confirm'),
        cancelText: t('common.cancel'),
        okButtonProps: { danger: true },
        onOk: () => {
          // Recovery may be refused; closing or switching the drawer resets the draft.
          action();
        },
      });
    } else {
      action();
    }
  }, [isDirty, modal, saveMutation.isPending, t]);

  const handleAttemptClose = useCallback(() => confirmDiscardFor(onClose), [confirmDiscardFor, onClose]);

  const guardedPager = pager && {
    ...pager,
    onStep: (direction: -1 | 1) => confirmDiscardFor(() => {
      isPaging.current = true;
      setIsPassing(true);
      pager.onStep(direction);
    }),
  };

  const savedNumber = (value: number | undefined) => (Number.isSafeInteger(value) ? value : undefined);
  const safeFieldsQuery = useQuery({
    queryKey: ['auth-file-safe-fields', file?.name, file?.auth_index],
    queryFn: () => api.getManagementAuthFileSafeFields(file!.name, file!.auth_index),
    // Read on open rather than on reaching the configuration tab: the head reads the saved
    // priority and weight from these fields too, and the list's file carries them only sometimes.
    enabled: Boolean(file?.name && open && !file?.runtime_only && !isPassing),
    staleTime: 60_000,
    retry: false,
  });
  const savedFields = safeFieldsQuery.data ?? file;
  const savedPriority = savedNumber(savedFields?.priority);
  const savedWeight = savedNumber(savedFields?.weight);

  useEffect(() => {
    if (!file || !open || !safeFieldsQuery.data || safeFieldsQuery.data.name !== file.name) return;
    const next = formValues(file, safeFieldsQuery.data);
    if (!hasHydratedSafeFieldsRef.current) {
      hasHydratedSafeFieldsRef.current = true;
      const prevBaseline = baselineRef.current;
      if (!isCredentialDirty) {
        baselineRef.current = next;
        setBaseline(next);
        setDraft(next);
        resetPolicy(readCredentialPolicyDraft(safeFieldsQuery.data));
        return;
      }
      // Safe-fields-only controls stay disabled until this response arrives, so
      // initialize them (and untouched eager fields) once without overwriting
      // edits the operator made to Note/Name/Priority/Weight while pending.
      setDraft((prev) => ({
        ...next,
        display_name: prev.display_name === prevBaseline.display_name ? next.display_name : prev.display_name,
        priority: prev.priority === prevBaseline.priority ? next.priority : prev.priority,
        weight: prev.weight === prevBaseline.weight ? next.weight : prev.weight,
        note: prev.note === prevBaseline.note ? next.note : prev.note,
      }));
      baselineRef.current = next;
      setBaseline(next);
      resetPolicy(readCredentialPolicyDraft(safeFieldsQuery.data));
      return;
    }
    if (isCredentialDirty) return;
    baselineRef.current = next;
    setBaseline(next);
    setDraft(next);
    resetPolicy(readCredentialPolicyDraft(safeFieldsQuery.data));
  }, [file, isCredentialDirty, open, resetPolicy, safeFieldsQuery.data]);

  const {
    data: modelsData,
    isLoading: modelsLoading,
    isError: modelsIsError,
    error: modelsError,
    refetch: refetchModels,
  } = useQuery({
    queryKey: ['auth-file-models', file?.name, file?.auth_index],
    queryFn: () => api.getManagementAuthFileModels(file!.name),
    enabled: Boolean(file?.name && open && (activeSection === 'models' || activeSection === 'configuration') && !file?.runtime_only && !isPassing),
    staleTime: 60_000,
    retry: false,
  });

  const modelsWaiting =
    modelsLoading || (Boolean(file?.name && open && !file?.runtime_only) && isPassing && !modelsData && !modelsIsError);

  let catalogState: OAuthModelCatalogState = 'ready';
  if (file?.runtime_only) catalogState = 'unavailable';
  else if (modelsWaiting) catalogState = 'loading';
  else if (modelsIsError) catalogState = 'error';

  const priorityInvalid =
    draft.priority !== undefined &&
    (!Number.isSafeInteger(draft.priority) || draft.priority < -MAX_SAFE_INTEGER || draft.priority > MAX_SAFE_INTEGER);
  const weightInvalid =
    draft.weight !== undefined &&
    (!Number.isSafeInteger(draft.weight) || draft.weight > MAX_CREDENTIAL_WEIGHT);

  const handleFinish = (values: FormValues) => {
    if (!file || file.runtime_only || !canEdit || isPendingRef.current || saveMutation.isPending) return;
    if (priorityInvalid) {
      toast.warning(t('af.val_priority_safe_int'));
      return;
    }
    if (weightInvalid) {
      toast.warning(t('af.val_weight_range'));
      return;
    }
    if (headerError) {
      setShowProblems(true);
      toast.warning(headerError);
      return;
    }
    const policyProblem = credentialPolicyProblem(policy);
    if (policyProblem) {
      setShowProblems(true);
      toast.warning(
        policyProblem.kind === 'retry'
          ? t('policy.retry_invalid')
          : policyProblem.kind === 'rule'
            ? t('policy.rule_invalid', { n: policyProblem.position + 1 })
            : policyProblem.error === 'too_many'
              ? t('af.policy_aliases_too_many', { n: MAX_CREDENTIAL_MODEL_ALIASES })
              : t(ALIAS_PROBLEM_KEYS[policyProblem.error], { alias: policyProblem.alias ?? '' }),
      );
      return;
    }
    const vertexProblem = isVertex ? vertexOpenAPIProblem(vertexDraft(values)) : null;
    if (vertexProblem) {
      toast.warning(t(VERTEX_PROBLEM_KEYS[vertexProblem], { n: MAX_VERTEX_OPENAPI_MODELS }));
      return;
    }
    const patch: Record<string, unknown> = {
      ...buildCredentialPolicyPatch(policy, policyBaseline),
      ...(isVertex ? buildVertexOpenAPIPatch(vertexDraft(values), vertexDraft(baseline)) : {}),
    };
    if (headerPatch.headers) patch.headers = headerPatch.headers;
    if (values.priority !== baseline.priority) patch.priority = values.priority ?? null;
    if (values.weight !== baseline.weight) patch.weight = values.weight ?? null;
    if ((values.note || '') !== (baseline.note || '')) {
      patch.note = values.note || '';
    }
    if ((values.prefix || '') !== (baseline.prefix || '')) {
      patch.prefix = values.prefix || '';
    }
    if ((values.proxy_url || '') !== (baseline.proxy_url || '')) {
      patch.proxy_url = values.proxy_url || '';
    }
    if ((values.expired || '') !== (baseline.expired || '')) {
      patch.expired = values.expired || '';
    }
    if (Boolean(values.disable_cooling) !== Boolean(baseline.disable_cooling)) {
      patch.disable_cooling = Boolean(values.disable_cooling);
    }
    if (supportsWebsockets && Boolean(values.websockets) !== Boolean(baseline.websockets)) {
      patch.websockets = Boolean(values.websockets);
    }
    if (isCodex && Boolean(values.http_to_websockets) !== Boolean(baseline.http_to_websockets)) {
      patch.http_to_websockets = Boolean(values.http_to_websockets);
    }
    if (isXai && Boolean(values.using_api) !== Boolean(baseline.using_api)) {
      patch.using_api = Boolean(values.using_api);
    }
    if (!excludedModelRulesEqual(values.excluded_models ?? [], baseline.excluded_models ?? [])) {
      patch.excluded_models = values.excluded_models ?? [];
    }

    const nextName = (values.display_name ?? '').trim();
    const hasNameChange = nextName !== (baseline.display_name ?? '');
    // The server counts code points and refuses control characters; validating here keeps the
    // fields patch from succeeding while the name half of the same save is rejected.
    const nameProblem = hasNameChange ? credentialNameProblem(nextName) : null;
    if (nameProblem) {
      toast.warning(nameProblem === 'too_long'
        ? t('af.rename_too_long', { n: MAX_CREDENTIAL_NAME_LENGTH })
        : t('af.rename_control'));
      return;
    }
    const hasAutoPauseChange = canAutoPause && !autoPauseOverridesEqual(autoPause, autoPauseBaseline);
    if (Object.keys(patch).length === 0 && !hasNameChange && !hasAutoPauseChange) {
      setDraft(baseline);
      onClose();
      return;
    }

    isPendingRef.current = true;
    saveMutation.mutate({
      fileName: file.name,
      displayName: hasNameChange ? nextName : undefined,
      nameVersion: file.display_name_version ?? 0,
      authIndex: file.auth_index,
      patch,
      autoPauseOverride: hasAutoPauseChange ? autoPause : undefined,
      sessionId: currentSessionRef.current,
    });
  };

  const models = modelsData?.models ?? [];
  const normalizedModelFilter = modelFilter.trim().toLowerCase();
  const filteredModels = normalizedModelFilter
    ? models.filter((model) => model.id.toLowerCase().includes(normalizedModelFilter)
      || (model.display_name ?? '').toLowerCase().includes(normalizedModelFilter))
    : models;
  const safeFieldsReady = safeFieldsQuery.isSuccess;
  const safeFieldsFailed = safeFieldsQuery.isError;
  useEffect(() => {
    if (!open || initialSection !== 'excluded' || !safeFieldsReady) return;
    const frame = requestAnimationFrame(() => excludedSection.current?.scrollIntoView?.({ block: 'start' }));
    return () => cancelAnimationFrame(frame);
  }, [file?.name, initialSection, open, safeFieldsReady]);

  const isReadOnly = saveMutation.isPending || Boolean(file?.runtime_only) || !canEdit;
  const areFieldsDisabled = !safeFieldsReady || isReadOnly;
  const quotaSignals = file?.quota?.signals ? Object.entries(file.quota.signals) : [];
  const identity = file ? deriveAuthFileIdentity(file) : null;
  const verdict = facts?.verdict;
  // The head names the verdict, so the overview opens with the reason behind it, then the notices. A
  // verdict with no reason to give has nothing to add, unless its fix is not in reach below: a
  // refresh is, beside the readings.
  const [reason, ...details] = verdict?.details ?? [];
  const hasReason = Boolean(reason || verdict?.link || (verdict?.fix && verdict.fix !== 'refresh'));
  const conditions = facts ? [
    ...(verdict && hasReason ? [{ ...verdict, title: reason ?? verdict.title, details }] : []),
    ...facts.drawerNotices,
  ] : [];
  const handleFix = (fix: CredentialFix) => {
    if (fix === 'renewal') setActiveSection('renewal');
    else if (fix === 'refresh' || fix === 'clear-cooldown') onFix?.(fix);
    else confirmDiscardFor(() => onFix?.(fix));
  };

  const providerKey = provider || file?.provider || file?.type || '';
  const totalRequests = file ? file.success + file.failed : 0;
  const successRate = file && totalRequests > 0 ? (file.success / totalRequests) * 100 : null;
  const heroTitle = file?.display_name || identity?.primary || file?.name;
  // The account under a renamed credential, else the file it lives in: the line that says which
  // credential this is when the title is the operator's own name for it.
  const heroSubtitle = file?.display_name ? identity?.primary : identity?.primary ? file?.name : undefined;
  const renderSwitch = (
    field: 'disable_cooling' | 'websockets' | 'http_to_websockets' | 'using_api',
    label: string,
    hint: string,
  ) => (
    <SettingRow
      label={label}
      hint={hint}
      control={
        <Switch
          checked={Boolean(draft[field])}
          disabled={areFieldsDisabled}
          aria-label={label}
          onChange={(checked) => updateDraft({ [field]: checked })}
        />
      }
    />
  );

  const renderModelsContent = () => {
    if (file?.runtime_only) {
      return <span className="text-muted-foreground">{t('af.runtime_only_badge')}</span>;
    }
    if (modelsWaiting) {
      return <span className="text-muted-foreground">{t('common.loading')}</span>;
    }
    if (modelsIsError) {
      return modelsError instanceof ApiError && modelsError.status === 501
        ? <Notice tone="info" title={t('af.unsupported')} />
        : <LoadFailure title={t('af.rules_catalog_failed')} error={modelsError} onRetry={() => void refetchModels()} />;
    }
    if (models.length === 0) {
      return <span className="text-muted-foreground">{t('af.models_empty')}</span>;
    }
    return (
      <div className={styles.models}>
        <SearchInput
          value={modelFilter}
          onChange={setModelFilter}
          label={t('omc.models_search_placeholder')}
          style={{ marginBottom: 12 }}
        />
        <FilterTransition itemKeys={filteredModels.map((model) => model.id)}>
          <DataTable<ManagementAuthFileModel>
            size="sm"
            rowKey="id"
            tableLayout="fixed"
            pagination={false}
            components={{ body: { row: ModelTableRow } }}
            dataSource={filteredModels}
            columns={[
              {
                title: t('af.model_id'),
                dataIndex: 'id',
                key: 'id',
                render: (id: string) => <span className="terminal-mono">{id}</span>,
              },
              {
                title: t('af.model_name'),
                dataIndex: 'display_name',
                key: 'display_name',
                render: (name: string) => name || '-',
              },
              {
                title: '',
                key: 'copy',
                width: 52,
                render: (_, model) => (
                  <ToolButton
                    variant="ghost"
                    size="sm"
                    icon={<CopyOutlined />}
                    label={`${t('common.copy')}: ${model.id}`}
                    onClick={() => {
                      void copyText(model.id).then((copied) => {
                        if (copied) toast.success(t('common.copied'));
                        else toast.error(t('common.copy_failed'));
                      });
                    }}
                  />
                ),
              },
            ]}
          />
        </FilterTransition>
      </div>
    );
  };

  return (
    <AppDrawer
      widthKey="auth_file_detail"
      // The head is the credential itself, and stays while the reader pages or scrolls: which one it
      // is, whether it serves, and the account and file behind a name of the operator's own.
      title={file && (
        <span className={styles.head}>
          <BrandTile size={36} aria-hidden>
            <CredentialMark credential={{ provider: providerKey, hint: file.name }} pluginLogos={pluginLogos} size={20} />
          </BrandTile>
          <span className={styles['head-names']}>
            <span className={styles['head-title']} data-tip={heroTitle} data-tip-overflow="">{heroTitle}</span>
            <MetaLine className={styles['head-meta']}>
              {verdict && (
                <span data-testid="auth-file-verdict">
                  <StatusLabel size="small" tone={verdict.status.tone}>{verdict.title}</StatusLabel>
                </span>
              )}
              {verdict?.cause && verdict.cause !== reason && verdict.cause}
              {getCredentialProviderMetadata(providerKey).label}
              {heroSubtitle && <span className="terminal-mono">{heroSubtitle}</span>}
            </MetaLine>
          </span>
        </span>
      )}
      width="wide"
      open={open && !isSuspended}
      afterOpenChange={afterOpenChange}
      pager={guardedPager}
      record={isSuspended ? undefined : record}
      onClose={handleAttemptClose}
      // The configuration tab finishes with a save, so its footer is that save: it stays in reach
      // however far down the form an edit was made. The other tabs keep the credential's actions.
      footer={file && activeSection === 'configuration' ? (
        <Button
          variant="primary"
          icon={<SaveOutlined />}
          loading={saveMutation.isPending}
          disabled={!isDirty || file.runtime_only || !canEdit}
          onClick={() => handleFinish(draft)}
        >
          {t('af.save_fields')}
        </Button>
      ) : file ? (
        <>
          <Button
            icon={<SyncOutlined />}
            loading={refreshMutation.isPending}
            disabled={file.runtime_only || !canEdit}
            data-tip={t('af.refresh_desc')}
            onClick={() => refreshMutation.mutate({ fileName: file.name, authIndex: file.auth_index })}
          >
            {t('af.refresh')}
          </Button>
          <Button
            icon={<DownloadOutlined />}
            disabled={file.runtime_only}
            onClick={() => onDownload(file)}
          >
            {t('af.download_credential')}
          </Button>
        </>
      ) : undefined}
    >
      {file ? (
        <div className={styles['drawer-content']}>
          <dl className={styles['hero-metrics']}>
            <div>
              <dt>{t('af.detail_total_requests')}</dt>
              <dd>{totalRequests.toLocaleString('en')}</dd>
            </div>
            <div>
              <dt>{t('dash.success_rate_short')}</dt>
              {/* The console's one success-rate band (`successRateTone`), so this rate reads the
                  same colour here as on the dashboard and the provider rows. */}
              <dd className={styles[`rate-${successRateTone(successRate)}`]}>
                {successRate === null ? '—' : `${successRate.toFixed(successRate === 100 ? 0 : 1)}%`}
              </dd>
            </div>
            <div>
              <dt>{t('af.metric_priority')}</dt>
              {/* The saved value, never the draft being typed nor the form's default: a value
                  the console has not read is a dash, not a zero. */}
              <dd>{savedPriority ?? '—'}</dd>
            </div>
            <div>
              <dt>{t('af.metric_weight')}</dt>
              <dd>{savedWeight ?? '—'}</dd>
            </div>
          </dl>
          <DeclarativeTabs
            className={styles.tabs}
            activeKey={activeSection}
            onChange={(key) => setActiveSection(key as typeof activeSection)}
            items={[
              {
                key: 'overview',
                label: t('af.tab_overview'),
                disabled: saveMutation.isPending,
                children: (
                  <div className={styles['overview']}>
                    {conditions.length > 0 && facts && (
                      <section className={styles['drawer-section']} aria-label={t('omc.fleet_health_attention')} data-testid="auth-file-conditions">
                        <CredentialConditionList conditions={conditions} isBusy={facts.isBusy} isQuiet={facts.isDisabled} onFix={handleFix} />
                      </section>
                    )}
                    {quotaContent && (
                      <section className={styles['drawer-section']} aria-label={t('omc.tab_quota')}>{quotaContent}</section>
                    )}
                    {/* The record's own facts are for checking against CPA, not for the first read. */}
                    <details className={styles['credential-metadata']}>
                      <summary>{t('af.raw_facts')}</summary>
                      <div className={styles['metadata-body']}>
                        <section className={styles['drawer-section']}>
                          <SectionHeading level="label" className={styles['section-header']} title={t('common.details')} />
                          <FactList
                            emphasis="quiet"
                            facts={[
                              { key: 'name', label: t('af.detail_file_name'), value: <span className="terminal-mono">{file.name}</span> },
                              { key: 'provider', label: t('af.detail_provider'), value: <Tag>{file.type || file.provider || 'unknown'}</Tag> },
                              { key: 'auth-index', label: t('af.detail_auth_index'), value: <span className="terminal-mono">{file.auth_index || '—'}</span> },
                              { key: 'identity', label: t('af.detail_identity'), value: identity?.primary || t('af.identity_missing') },
                              {
                                key: 'requests',
                                label: t('af.detail_total_requests'),
                                value: (
                                  <MetaLine>
                                    {t('dash.success_n', { n: file.success })}
                                    <span className={file.failed > 0 ? 'text-danger' : undefined}>{t('dash.failure_n', { n: file.failed })}</span>
                                  </MetaLine>
                                ),
                              },
                            ]}
                          />
                        </section>
                        <section className={styles['drawer-section']}>
                          <SectionHeading level="label" className={styles['section-header']} title={t('af.quota_title')} />
                          {quotaSignals.length > 0 ? (
                            <FactList
                              emphasis="quiet"
                              facts={quotaSignals.map(([signal, reading]) => ({
                                key: signal,
                                label: signal,
                                value: <span className="terminal-mono">{reading}</span>,
                              }))}
                            />
                          ) : (
                            <span className="text-muted-foreground">{t('af.quota_empty')}</span>
                          )}
                        </section>
                      </div>
                    </details>
                  </div>
                ),
              },
              {
                key: 'renewal',
                label: t('recovery.tab'),
                disabled: saveMutation.isPending,
                children: <CredentialRecoveryPanel file={file} canEdit={canEdit} onRecover={onRecover ? () => confirmDiscardFor(onRecover) : undefined} onChanged={onSaved} />,
              },
              {
                key: 'configuration',
                forceRender: true,
                label: <span className={styles['tab-label']}>{t('omc.tab_configuration')}{isDirty && <span className={styles['tab-dirty']} role="img" aria-label={t('cfg.dirty_bar_unsaved')} />}</span>,
                children: (
                  <form
                    className={styles.configuration}
                    onSubmit={(e) => {
                      e.preventDefault();
                      handleFinish(draft);
                    }}
                  >
                    {safeFieldsFailed && (
                      <LoadFailure
                        tone="warning"
                        title={t('af.safe_fields_error')}
                        error={safeFieldsQuery.error}
                        onRetry={() => void safeFieldsQuery.refetch()}
                      />
                    )}
                    <section className={styles['drawer-section']}>
                      <SectionHeading title={t('af.fields_title')} hint={isVertex ? t('af.vertex_stream_fc_hint') : undefined} />
                      <div className={styles['field-grid']}>
                        <Field label={t('af.field_display_name')} htmlFor="af-field-display-name">
                          <Input
                            id="af-field-display-name"
                            value={draft.display_name ?? ''}
                            disabled={isReadOnly}
                            placeholder={t('af.display_name_placeholder')}
                            onChange={(e) => updateDraft({ display_name: e.target.value })}
                          />
                        </Field>
                        <Field label={t('af.field_prefix')} htmlFor="af-field-prefix">
                          <Input
                            id="af-field-prefix"
                            allowClear
                            maxLength={4096}
                            disabled={areFieldsDisabled}
                            value={draft.prefix ?? ''}
                            onChange={(e) => updateDraft({ prefix: e.target.value })}
                          />
                        </Field>
                        <Field
                          label={t('af.field_priority')}
                          htmlFor="af-field-priority"
                          hint={t('af.field_priority_hint')}
                          error={priorityInvalid ? t('af.val_priority_safe_int') : undefined}
                        >
                          <NumberInput
                            id="af-field-priority"
                            style={{ width: '100%' }}
                            min={-MAX_SAFE_INTEGER}
                            max={MAX_SAFE_INTEGER}
                            precision={0}
                            disabled={isReadOnly}
                            value={draft.priority ?? null}
                            placeholder="0"
                            onChange={(val) => updateDraft({ priority: val ?? undefined })}
                          />
                        </Field>
                        <Field
                          label={t('af.field_weight')}
                          htmlFor="af-field-weight"
                          hint={t('af.field_weight_hint')}
                          error={weightInvalid ? t('af.val_weight_range') : undefined}
                        >
                          <NumberInput
                            id="af-field-weight"
                            style={{ width: '100%' }}
                            max={MAX_CREDENTIAL_WEIGHT}
                            precision={0}
                            disabled={isReadOnly}
                            value={draft.weight ?? null}
                            placeholder="1"
                            onChange={(val) => updateDraft({ weight: val ?? undefined })}
                          />
                        </Field>
                        <Field
                          label={t('af.field_proxy_url')}
                          htmlFor="af-field-proxy-url"
                          hint={t('af.field_proxy_auth_hint')}
                        >
                          <SecretInput
                            id="af-field-proxy-url"
                            allowClear
                            maxLength={4096}
                            disabled={areFieldsDisabled}
                            value={draft.proxy_url ?? ''}
                            onChange={(e) => updateDraft({ proxy_url: e.target.value })}
                          />
                        </Field>
                        <Field
                          label={t('af.field_expired')}
                          htmlFor="af-field-expired"
                          hint={t('af.field_expired_hint')}
                        >
                          <Input
                            id="af-field-expired"
                            allowClear
                            maxLength={4096}
                            disabled={areFieldsDisabled}
                            placeholder="2027-01-02T03:04:05Z"
                            value={draft.expired ?? ''}
                            onChange={(e) => updateDraft({ expired: e.target.value })}
                          />
                        </Field>
                      </div>
                      <Field label={t('af.field_note')} htmlFor="af-field-note">
                        <Textarea
                          id="af-field-note"
                          rows={2}
                          maxLength={500}
                          showCount
                          disabled={isReadOnly}
                          value={draft.note ?? ''}
                          onChange={(e) => updateDraft({ note: e.target.value })}
                        />
                      </Field>
                    </section>

                    <section className={styles['drawer-section']}>
                      <SectionHeading title={t('af.policy_section')} />
                      {renderSwitch('disable_cooling', t('af.field_disable_cooling'), t('af.disable_cooling_hint'))}
                      {supportsWebsockets && renderSwitch('websockets', t('af.field_websockets'), t(isXai ? 'af.xai_websockets_hint' : 'policy.websockets_desc'))}
                      {isCodex && renderSwitch('http_to_websockets', t('af.field_http_to_websockets'), t('policy.http_to_websockets_desc'))}
                      {isXai && renderSwitch('using_api', t('af.field_using_api'), t('af.using_api_hint'))}
                      <CredentialPolicyEditor
                        key={file.auth_index || file.name}
                        draft={policy}
                        catalog={models}
                        isVertex={isVertex}
                        isDisabled={areFieldsDisabled}
                        showProblems={showProblems}
                        onChange={setPolicy}
                      />
                    </section>

                    <section className={styles['drawer-section']}>
                      <CredentialHeadersEditor
                        rows={draft.headers ?? []}
                        isDisabled={areFieldsDisabled}
                        error={showProblems ? headerError : undefined}
                        onChange={(headers) => updateDraft({ headers })}
                      />
                    </section>

                    {isAutoPauseVisible && (
                      <div className={styles['drawer-section']} data-testid="credential-auto-pause-section">
                        <SectionHeading title={t('auto_pause.credential_section')} />
                        <Segmented
                          block
                          aria-label={t('auto_pause.credential_section')}
                          value={autoPause.mode}
                          disabled={!canAutoPause || !autoPausePref.loaded || isReadOnly}
                          onChange={(val) => {
                            const mode = val as QuotaAutoPauseOverrideMode;
                            if (mode === 'custom') {
                              handleAutoPauseChange({
                                mode: 'custom',
                                five_hour_max_used_percent: autoPause.five_hour_max_used_percent ?? autoPausePref.value.five_hour_max_used_percent,
                                weekly_max_used_percent: autoPause.weekly_max_used_percent ?? autoPausePref.value.weekly_max_used_percent,
                                monthly_max_used_percent: autoPause.monthly_max_used_percent ?? autoPausePref.value.monthly_max_used_percent,
                              });
                            } else {
                              handleAutoPauseChange({
                                mode,
                                five_hour_max_used_percent: null,
                                weekly_max_used_percent: null,
                                monthly_max_used_percent: null,
                              });
                            }
                          }}
                          options={[
                            { value: 'inherit', label: t('auto_pause.mode_inherit') },
                            { value: 'custom', label: t('auto_pause.mode_custom') },
                            { value: 'off', label: t('auto_pause.mode_off') },
                          ]}
                        />
                        {autoPause.mode === 'inherit' && autoPausePref.loaded && (
                          <div className={styles['policy-desc']}>
                            {t('auto_pause.inherit_summary', {
                              rules: describeAutoPauseRules(
                                autoPausePref.value.five_hour_max_used_percent,
                                autoPausePref.value.weekly_max_used_percent,
                                autoPausePref.value.monthly_max_used_percent,
                                t,
                              ),
                            })}
                          </div>
                        )}
                        {autoPause.mode === 'custom' && (
                          <AutoPauseRules
                            idPrefix="af-auto-pause"
                            disabled={!canAutoPause || !autoPausePref.loaded || isReadOnly}
                            value={{
                              fiveHour: autoPauseRemainingThreshold(autoPause.five_hour_max_used_percent),
                              weekly: autoPauseRemainingThreshold(autoPause.weekly_max_used_percent),
                              monthly: autoPauseRemainingThreshold(autoPause.monthly_max_used_percent),
                            }}
                            remembered={autoPauseRemembered}
                            onRememberedChange={setAutoPauseRemembered}
                            fallback={{
                              fiveHour: autoPauseRemainingThreshold(autoPausePref.value.five_hour_max_used_percent),
                              weekly: autoPauseRemainingThreshold(autoPausePref.value.weekly_max_used_percent),
                              monthly: autoPauseRemainingThreshold(autoPausePref.value.monthly_max_used_percent),
                            }}
                            onChange={(next) => handleAutoPauseChange({
                              mode: 'custom',
                              five_hour_max_used_percent: autoPauseUsedThreshold(next.fiveHour),
                              weekly_max_used_percent: autoPauseUsedThreshold(next.weekly),
                              monthly_max_used_percent: autoPauseUsedThreshold(next.monthly),
                            })}
                          />
                        )}
                      </div>
                    )}

                    {isVertex && (
                      <div className={styles['drawer-section']} data-testid="vertex-openapi-section">
                        <SectionHeading
                          as="h4"
                          title={t('af.vertex_openapi_section')}
                          hint={t('af.vertex_openapi_section_desc')}
                        />
                        <Field
                          label={t('af.vertex_openapi_mode')}
                          hint={t('af.vertex_openapi_mode_hint')}
                        >
                          <Segmented
                            aria-label={t('af.vertex_openapi_mode')}
                            value={draft.openapi_mode ?? 'inherit'}
                            disabled={areFieldsDisabled}
                            onChange={(val) => updateDraft({ openapi_mode: val as VertexOpenAPIMode })}
                            options={[
                              { value: 'inherit', label: t('af.vertex_openapi_mode_inherit') },
                              { value: 'on', label: t('af.vertex_openapi_mode_on') },
                              { value: 'off', label: t('af.vertex_openapi_mode_off') },
                            ]}
                          />
                        </Field>
                        <Field
                          label={t('af.vertex_openapi_location')}
                          htmlFor="af-vertex-openapi-location"
                          hint={t('af.vertex_openapi_location_hint')}
                        >
                          <Input
                            id="af-vertex-openapi-location"
                            allowClear
                            maxLength={64}
                            disabled={areFieldsDisabled}
                            placeholder="global"
                            value={draft.openapi_location ?? ''}
                            onChange={(e) => updateDraft({ openapi_location: e.target.value })}
                          />
                        </Field>
                        <Field
                          label={t('af.vertex_openapi_models')}
                          htmlFor="af-vertex-openapi-models"
                          hint={t('af.vertex_openapi_models_hint')}
                        >
                          <Textarea
                            id="af-vertex-openapi-models"
                            rows={3}
                            maxLength={65536}
                            disabled={areFieldsDisabled}
                            placeholder="meta/llama-3.3-70b-instruct-maas"
                            value={draft.openapi_models ?? ''}
                            onChange={(e) => updateDraft({ openapi_models: e.target.value })}
                          />
                        </Field>
                        {(safeFieldsQuery.data?.openapi_legacy_models?.length ?? 0) > 0 && (
                          <div className={styles['policy-desc']} data-testid="vertex-openapi-legacy-models">
                            {t('af.vertex_openapi_legacy_models', {
                              models: (safeFieldsQuery.data?.openapi_legacy_models ?? []).join(', '),
                            })}
                          </div>
                        )}
                      </div>
                    )}

                    <section ref={excludedSection} className={styles['drawer-section']}>
                      <SectionHeading title={t('af.field_excluded_models')} hint={t('af.field_excluded_models_hint')} />
                      <OAuthExcludedModelsPanel
                        key={file.auth_index || file.name}
                        scope="credential"
                        rules={draft.excluded_models ?? []}
                        onChange={(excluded_models) => updateDraft({ excluded_models })}
                        catalog={models}
                        catalogState={catalogState}
                        catalogError={modelsError}
                        onRetryCatalog={() => void refetchModels()}
                        isDisabled={areFieldsDisabled}
                      />
                    </section>
                  </form>
                ),
              },
              {
                key: 'models',
                label: t('af.models_btn'),
                disabled: saveMutation.isPending,
                children: (
                  <div className={styles['drawer-section']}>
                    <SectionHeading
                      className={styles['section-header']}
                      title={t('af.models_title')}
                      count={models.length > 0 ? filteredModels.length : undefined}
                    />
                    {renderModelsContent()}
                  </div>
                ),
              },
            ]}
          />
        </div>
      ) : null}
    </AppDrawer>
  );
};


/** The drawer's model rows, which a search narrows around. */
const ModelTableRow: React.FC<React.HTMLAttributes<HTMLTableRowElement>> = (props) => <FilterItem as="tr" {...props} />;
