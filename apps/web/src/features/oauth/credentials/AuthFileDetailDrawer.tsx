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
  ExternalLinkOutlined,
  CopyOutlined,
  SyncOutlined,
} from '../../../shared/components/icons';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { OAuthExcludedModelsPanel, type OAuthModelCatalogState } from './OAuthExcludedModelsPanel';
import { normalizeExcludedModelRules } from './oauthExcludedModelLogic';
import { normalizeOAuthModelAliasProvider } from './oauthModelAliasLogic';
import { api, ApiError, describeError } from '../../../shared/api/client';
import { useT } from '../../../shared/i18n';
import type {
  ManagementAuthFile,
  ManagementAuthFileModel,
  ManagementAuthFileSafeFields,
} from '../../../shared/types/managementAuthFile';
import {
  credentialNameProblem,
  deriveAuthFileIdentity,
  deriveAuthFileTOSAppeal,
  hasAuthFileStatusWarning,
  isAccountRestricted,
  isAuthFileDisabled,
  isAuthFileProblem,
  MAX_CREDENTIAL_NAME_LENGTH,
  summarizeAuthFileStatusMessage,
} from './authFileLogic';
import styles from './AuthFileDetailDrawer.module.css';
import { copyText } from '../../../shared/utils/clipboard';
import { useConfirmModal, useToast } from '../../../shared/components/feedback';
import { LoadFailure, Notice } from '../../../shared/components/feedback';
import { ErrorRulesEditor } from '../../../shared/components/policy/ErrorRulesEditor';
import { CredentialModelAliasesEditor } from './CredentialModelAliasesEditor';
import type { OAuthModelAliasValidationError } from './oauthModelAliasLogic';
import {
  EMPTY_CREDENTIAL_POLICY_DRAFT,
  MAX_CREDENTIAL_MODEL_ALIASES,
  MAX_CREDENTIAL_REQUEST_RETRY,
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
import { InfoHint } from '../../../shared/components/common/InfoHint';
import { AppDrawer } from '../../../shared/components/common/AppDrawer';
import { Tag } from '../../../shared/components/common/Tag';
import { FactList } from '../../../shared/components/common/FactList';
import { CredentialMark } from '../../../shared/components/LobeIcon';
import type { PluginOAuthLogos } from '../../../shared/types/pluginOAuthProviders';
import { getCredentialProviderMetadata } from '../../../shared/types/providerMetadata';
import { successRateTone } from '../../../shared/types/usageEventMetrics';


interface AuthFileDetailDrawerProps {
  file: ManagementAuthFile | null;
  open: boolean;
  onClose: () => void;
  onSaved: (file?: ManagementAuthFile) => void;
  onDownload: (file: ManagementAuthFile) => void;
  onRecover?: () => void;
  quotaContent?: React.ReactNode;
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
  initialSection?: 'overview' | 'renewal' | 'configuration' | 'models';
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
  excluded_models?: string;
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

function normalizeExcludedModelsText(value: string | undefined): string[] {
  const seen = new Set<string>();
  const result: string[] = [];
  for (const part of (value ?? '').split(/[\n,]/)) {
    const model = part.trim();
    const key = model.toLowerCase();
    if (!model || seen.has(key)) continue;
    seen.add(key);
    result.push(model);
  }
  return result;
}

function excludedModelsText(value: string[] | undefined): string {
  return (value ?? []).join('\n');
}

function formValues(
  file: ManagementAuthFile,
  safeFields?: ManagementAuthFileSafeFields,
): FormValues {
  return {
    display_name: file.display_name ?? '',
    priority: safeFields && Number.isSafeInteger(safeFields.priority) ? safeFields.priority : file.priority ?? 0,
    weight: safeFields && Number.isSafeInteger(safeFields.weight) ? safeFields.weight : file.weight ?? 1,
    note: safeFields?.note ?? file.note ?? '',
    prefix: safeFields?.prefix ?? '',
    proxy_url: safeFields?.proxy_url ?? '',
    expired: safeFields?.expired ?? '',
    disable_cooling: safeFields?.disable_cooling ?? false,
    websockets: safeFields?.websockets ?? false,
    http_to_websockets: safeFields?.http_to_websockets ?? false,
    using_api: safeFields?.using_api ?? false,
    excluded_models: excludedModelsText(safeFields?.excluded_models),
    ...vertexFormValues(readVertexOpenAPIDraft(safeFields)),
  };
}

function safeFieldsOnlyValues(values: FormValues): Pick<
  FormValues,
  | 'prefix'
  | 'proxy_url'
  | 'expired'
  | 'disable_cooling'
  | 'websockets'
  | 'http_to_websockets'
  | 'using_api'
  | 'excluded_models'
  | 'openapi_mode'
  | 'openapi_location'
  | 'openapi_models'
> {
  return {
    prefix: values.prefix,
    proxy_url: values.proxy_url,
    expired: values.expired,
    disable_cooling: values.disable_cooling,
    websockets: values.websockets,
    http_to_websockets: values.http_to_websockets,
    using_api: values.using_api,
    excluded_models: values.excluded_models,
    openapi_mode: values.openapi_mode,
    openapi_location: values.openapi_location,
    openapi_models: values.openapi_models,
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
    && (left.excluded_models ?? '') === (right.excluded_models ?? '')
    && Object.keys(buildVertexOpenAPIPatch(vertexDraft(left), vertexDraft(right))).length === 0;
}

export const AuthFileDetailDrawer: React.FC<AuthFileDetailDrawerProps> = ({
  file,
  open,
  onClose,
  onSaved,
  onDownload,
  onRecover,
  quotaContent,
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
  const isCodex = file ? (file.provider?.trim() || file.type?.trim() || '').toLowerCase() === 'codex' : false;
  // The policy lives beside the form rather than in it: its rules are a nested, reorderable
  // list, which the flat field comparison the form's dirty check relies on cannot express.
  const [policy, setPolicy] = useState<CredentialPolicyDraft>(EMPTY_CREDENTIAL_POLICY_DRAFT);
  const [policyBaseline, setPolicyBaseline] = useState<CredentialPolicyDraft>(EMPTY_CREDENTIAL_POLICY_DRAFT);
  const [isPolicyChecked, setIsPolicyChecked] = useState(false);
  const autoPausePref = usePreference<QuotaAutoPauseSettings>(
    QUOTA_AUTO_PAUSE_PREFERENCE,
    DEFAULT_QUOTA_AUTO_PAUSE,
    parseQuotaAutoPause,
  );
  const [autoPause, setAutoPause] = useState<QuotaAutoPauseOverride>(() => getAutoPauseOverride(autoPausePref.value, file?.auth_index));
  const [autoPauseBaseline, setAutoPauseBaseline] = useState<QuotaAutoPauseOverride>(() => getAutoPauseOverride(autoPausePref.value, file?.auth_index));
  const [autoPauseRemembered, setAutoPauseRemembered] = useState<AutoPauseRuleValues>(EMPTY_AUTO_PAUSE_RULES);
  const isCredentialDirty = !sameFormValues(draft, baseline) || !isSameCredentialPolicy(policy, policyBaseline);
  // A credential without whole-schedule windows has no rule to edit, and one whose reading
  // has not arrived yet has no confirmed answer. The section stays visible in both cases so
  // the layout does not jump, but its controls stay inert until support is confirmed: a
  // draft made before then could otherwise be saved as a rule the evaluator never applies.
  const isAutoPauseVisible = Boolean(file?.auth_index) && autoPauseSupported !== false;
  const canAutoPause = Boolean(file?.auth_index) && autoPauseSupported === true;
  const isAutoPauseDirty = canAutoPause && !autoPauseOverridesEqual(autoPause, autoPauseBaseline);
  const isDirty = isCredentialDirty || isAutoPauseDirty;
  const [modelFilter, setModelFilter] = useState('');
  const [activeSection, setActiveSection] = useState<'overview' | 'renewal' | 'configuration' | 'models'>(initialSection);

  const resetPolicy = useCallback((next: CredentialPolicyDraft) => {
    setPolicy(next);
    setPolicyBaseline(next);
    setIsPolicyChecked(false);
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

  useEffect(() => {
    if (!open) {
      setModelFilter('');
      return;
    }
    setActiveSection(initialSection);
  }, [file?.name, file?.auth_index, initialSection, open]);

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

  const handlePolicyChange = (next: CredentialPolicyDraft) => {
    setPolicy(next);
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

  const savedNumber = (value: number | undefined) => (Number.isSafeInteger(value) ? value : undefined);
  const safeFieldsQuery = useQuery({
    queryKey: ['auth-file-safe-fields', file?.name, file?.auth_index],
    queryFn: () => api.getManagementAuthFileSafeFields(file!.name, file!.auth_index),
    // Read on open rather than on reaching the configuration tab: the head reads the saved
    // priority and weight from these fields too, and the list's file carries them only sometimes.
    enabled: Boolean(file?.name && open && !file?.runtime_only),
    staleTime: 60_000,
    retry: false,
  });
  const savedPriority = savedNumber(safeFieldsQuery.data?.priority) ?? savedNumber(file?.priority);
  const savedWeight = savedNumber(safeFieldsQuery.data?.weight) ?? savedNumber(file?.weight);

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
      const safeOnly = safeFieldsOnlyValues(next);
      setDraft((prev) => ({
        ...prev,
        ...safeOnly,
        ...(prev.priority === prevBaseline.priority ? { priority: next.priority } : {}),
        ...(prev.weight === prevBaseline.weight ? { weight: next.weight } : {}),
        ...((prev.note ?? '') === (prevBaseline.note ?? '') ? { note: next.note } : {}),
      }));
      const nextBaseline: FormValues = {
        ...prevBaseline,
        ...safeOnly,
        priority: next.priority,
        weight: next.weight,
        note: next.note,
      };
      baselineRef.current = nextBaseline;
      setBaseline(nextBaseline);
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
  } = useQuery({
    queryKey: ['auth-file-models', file?.name, file?.auth_index],
    queryFn: () => api.getManagementAuthFileModels(file!.name),
    enabled: Boolean(file?.name && open && activeSection === 'models' && !file?.runtime_only),
    staleTime: 60000,
  });

  // The provider's catalogue, which the excluded-models picker lists. The credential's own model list
  // cannot serve: it already leaves out the models this credential excludes.
  const excludedCatalogProvider = normalizeOAuthModelAliasProvider(provider || file?.provider || file?.type || '');
  const excludedCatalogQuery = useQuery({
    queryKey: ['management-oauth-provider-models', excludedCatalogProvider],
    queryFn: () => api.getManagementOAuthProviderModels(excludedCatalogProvider),
    enabled: open && activeSection === 'configuration' && Boolean(excludedCatalogProvider),
    staleTime: 5 * 60_000,
    retry: false,
  });
  const excludedCatalogState: OAuthModelCatalogState = excludedCatalogQuery.isLoading
    ? 'loading'
    : excludedCatalogQuery.isError
      ? 'error'
      : excludedCatalogQuery.data?.available === false
        ? 'unavailable'
        : 'ready';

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
    const policyProblem = credentialPolicyProblem(policy);
    if (policyProblem) {
      setIsPolicyChecked(true);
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
    isPendingRef.current = true;

    const patch: Record<string, unknown> = {
      ...buildCredentialPolicyPatch(policy, policyBaseline),
      ...(isVertex ? buildVertexOpenAPIPatch(vertexDraft(values), vertexDraft(baseline)) : {}),
    };
    const nextPriority = values.priority ?? 0;
    const nextWeight = values.weight ?? 1;
    if (nextPriority !== (baseline.priority ?? 0)) {
      patch.priority = nextPriority;
    }
    if (nextWeight !== (baseline.weight ?? 1)) {
      patch.weight = nextWeight;
    }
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
    if (Boolean(values.websockets) !== Boolean(baseline.websockets)) {
      patch.websockets = Boolean(values.websockets);
    }
    if (isCodex && Boolean(values.http_to_websockets) !== Boolean(baseline.http_to_websockets)) {
      patch.http_to_websockets = Boolean(values.http_to_websockets);
    }
    if (Boolean(values.using_api) !== Boolean(baseline.using_api)) {
      patch.using_api = Boolean(values.using_api);
    }
    const excludedModels = normalizeExcludedModelsText(values.excluded_models);
    if (excludedModels.join('\n') !== normalizeExcludedModelsText(baseline.excluded_models).join('\n')) {
      patch.excluded_models = excludedModels;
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
      isPendingRef.current = false;
      setDraft(baseline);
      onClose();
      return;
    }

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

  const models: ManagementAuthFileModel[] = modelsData?.models || file?.models || [];
  const normalizedModelFilter = modelFilter.trim().toLowerCase();
  const filteredModels = normalizedModelFilter
    ? models.filter((model) => model.id.toLowerCase().includes(normalizedModelFilter)
      || (model.display_name ?? '').toLowerCase().includes(normalizedModelFilter))
    : models;
  const safeFieldsReady = safeFieldsQuery.isSuccess;
  const safeFieldsFailed = safeFieldsQuery.isError;
  const quotaSignals = file?.quota?.signals ? Object.entries(file.quota.signals) : [];
  const identity = file ? deriveAuthFileIdentity(file) : null;
  const isProblem = file ? isAuthFileProblem(file) : false;
  const isDisabled = file ? isAuthFileDisabled(file) : false;
  const isRestricted = file ? isAccountRestricted(file) : false;
  const hasWarning = file ? hasAuthFileStatusWarning(file) : false;
  const statusBadge = file?.runtime_only ? (
    <StatusLabel tone="neutral">{t('af.runtime_only_badge')}</StatusLabel>
  ) : isRestricted ? (
    <StatusLabel tone="danger">{t('recovery.account_restricted')}</StatusLabel>
  ) : isDisabled ? (
    <StatusLabel tone="danger">{t('af.disabled')}</StatusLabel>
  ) : isProblem ? (
    <StatusLabel tone="warn">{t('af.status_problem')}</StatusLabel>
  ) : (
    <StatusLabel tone="success">{t('af.enabled')}</StatusLabel>
  );

  const providerKey = provider || file?.provider || file?.type || '';
  const totalRequests = file ? file.success + file.failed : 0;
  const successRate = file && totalRequests > 0 ? (file.success / totalRequests) * 100 : null;
  const heroTitle = file?.display_name || identity?.primary || file?.name;
  // The account under a renamed credential, else the file it lives in: the line that says which
  // credential this is when the title is the operator's own name for it.
  const heroSubtitle = file?.display_name ? identity?.primary : identity?.primary ? file?.name : undefined;
  const appeal = deriveAuthFileTOSAppeal(file, t('af.tos_appeal_action'));
  const appealAction = appeal ? (
    <Button
      size="sm"
      icon={<ExternalLinkOutlined />}
      href={appeal.url}
      target="_blank"
      rel="noreferrer noopener"
      className={styles['appeal-link']}
      data-testid="auth-file-tos-appeal"
    >
      <span className={`${styles['appeal-link-label']} glyph-label is-clipped`} data-tip={appeal.label} data-tip-overflow="">
        {appeal.label}
      </span>
    </Button>
  ) : undefined;
  const warningMessage = file && hasWarning && file.status_message ? file.status_message : undefined;
  const statusWarning = file && (warningMessage || appeal) ? (
    <Notice
      tone="warning"
      title={t('af.warning_status')}
      action={appealAction}
      description={
        warningMessage ? (
          <>
            <div>{summarizeAuthFileStatusMessage(warningMessage)}</div>
            {/* The upstream body backs the summary; it stays folded so the warning reads as one line. */}
            {summarizeAuthFileStatusMessage(warningMessage) !== warningMessage.trim() && (
              <details className={styles['identity-alert-details']}>
                <summary>{t('af.warning_raw')}</summary>
                <pre className={styles['identity-alert-raw']}>{warningMessage}</pre>
              </details>
            )}
          </>
        ) : undefined
      }
      className={styles['identity-alert']}
    />
  ) : null;

  const renderModelsContent = () => {
    if (file?.runtime_only) {
      return <span className="text-muted-foreground">{t('af.runtime_only_badge')}</span>;
    }
    if (modelsLoading) {
      return <span className="text-muted-foreground">{t('common.loading')}</span>;
    }
    if (modelsIsError) {
      const is501 = modelsError instanceof ApiError && modelsError.status === 501;
      return (
        <span className="text-muted-foreground">
          {is501
            ? t('af.unsupported')
            : modelsError instanceof Error
              ? modelsError.message
              : t('af.request_failed')}
        </span>
      );
    }
    if (models.length === 0) {
      return <span className="text-muted-foreground">{t('af.models_empty')}</span>;
    }
    return (
      <div className={styles['models-scroll']}>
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
                  <Button
                    variant="ghost"
                    size="sm"
                    icon={<CopyOutlined />}
                    aria-label={`${t('common.copy')}: ${model.id}`}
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
      title={t('af.drawer_title')}
      width="wide"
      open={open}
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
          <header className={styles.hero}>
            <div className={styles['hero-heading']}>
              <BrandTile size={40} aria-hidden>
                <CredentialMark credential={{ provider: providerKey, hint: file.name }} pluginLogos={pluginLogos} size={22} />
              </BrandTile>
              <div className={styles['hero-names']}>
                <h2 className={styles['hero-title']}>{heroTitle}</h2>
                <MetaLine className={styles['hero-subtitle']}>
                  {getCredentialProviderMetadata(providerKey).label}
                  {heroSubtitle && <span className="terminal-mono">{heroSubtitle}</span>}
                </MetaLine>
              </div>
              <span className={styles['hero-status']}>{statusBadge}</span>
            </div>
            <dl className={styles['hero-metrics']}>
              <div>
                <dt>{t('af.detail_total_requests')}</dt>
                <dd>{totalRequests.toLocaleString()}</dd>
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
          </header>
          <DeclarativeTabs
            activeKey={activeSection}
            onChange={(key) => setActiveSection(key as typeof activeSection)}
            items={[
              {
                key: 'overview',
                label: t('af.tab_overview'),
                disabled: saveMutation.isPending,
                children: (
                  <div className={styles['overview']}>
                    {statusWarning}
                    {quotaContent && (
                      <section className={styles['drawer-section']}>
                        <SectionHeading level="label" className={styles['section-header']} title={t('omc.tab_quota')} />
                        {quotaContent}
                      </section>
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
                              { key: 'status', label: t('af.detail_status'), value: statusBadge },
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
                  <div className={styles['drawer-section']}>
                    <SectionHeading
                      className={styles['section-header']}
                      title={t('af.fields_title')}
                      hint={isVertex ? t('af.vertex_stream_fc_hint') : undefined}
                    />
                    <div className={styles['section-body']}>
                      {safeFieldsFailed && (
                        <LoadFailure
                          tone="warning"
                          className={styles['safe-fields-failure']}
                          title={t('af.safe_fields_error')}
                          onRetry={() => void safeFieldsQuery.refetch()}
                        />
                      )}
                      <form
                        onSubmit={(e) => {
                          e.preventDefault();
                          handleFinish(draft);
                        }}
                      >
                        <Field label={t('af.field_display_name')} htmlFor="af-field-display-name">
                          <Input
                            id="af-field-display-name"
                            value={draft.display_name ?? ''}
                            disabled={saveMutation.isPending || file.runtime_only || !canEdit}
                            placeholder={t('af.display_name_placeholder')}
                            onChange={(e) => updateDraft({ display_name: e.target.value })}
                          />
                        </Field>
                        <div className={styles['field-grid']}>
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
                              disabled={saveMutation.isPending || file.runtime_only || !canEdit}
                              value={draft.priority ?? 0}
                              onChange={(val) => updateDraft({ priority: val ?? 0 })}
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
                              disabled={saveMutation.isPending || file.runtime_only || !canEdit}
                              value={draft.weight ?? 1}
                              onChange={(val) => updateDraft({ weight: val ?? 1 })}
                            />
                          </Field>

                          <Field label={t('af.field_prefix')} htmlFor="af-field-prefix">
                            <Input
                              id="af-field-prefix"
                              allowClear
                              maxLength={4096}
                              disabled={!safeFieldsReady || saveMutation.isPending || file.runtime_only || !canEdit}
                              value={draft.prefix ?? ''}
                              onChange={(e) => updateDraft({ prefix: e.target.value })}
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
                              disabled={!safeFieldsReady || saveMutation.isPending || file.runtime_only || !canEdit}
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
                              disabled={!safeFieldsReady || saveMutation.isPending || file.runtime_only || !canEdit}
                              placeholder="2027-01-02T03:04:05Z"
                              value={draft.expired ?? ''}
                              onChange={(e) => updateDraft({ expired: e.target.value })}
                            />
                          </Field>
                        </div>

                        <div className={styles['switch-grid']}>
                          <div className={styles['switch-item']}>
                            <div className={styles['switch-info']}>
                              <span className={styles['switch-title']}>{t('af.field_disable_cooling')}</span>
                            </div>
                            <Switch
                              checked={Boolean(draft.disable_cooling)}
                              disabled={!safeFieldsReady || saveMutation.isPending || file.runtime_only || !canEdit}
                              aria-label={t('af.field_disable_cooling')}
                              onChange={(checked) => updateDraft({ disable_cooling: checked })}
                            />
                          </div>
                          <div className={styles['switch-item']}>
                            <div className={styles['switch-info']}>
                              <span className={styles['switch-title']}>{t('af.field_websockets')}</span>
                              <InfoHint content={t('policy.websockets_desc')} target={t('af.field_websockets')} />
                            </div>
                            <Switch
                              checked={Boolean(draft.websockets)}
                              disabled={!safeFieldsReady || saveMutation.isPending || file.runtime_only || !canEdit}
                              aria-label={t('af.field_websockets')}
                              onChange={(checked) => updateDraft({ websockets: checked })}
                            />
                          </div>
                          {isCodex && (
                            <div className={styles['switch-item']}>
                              <div className={styles['switch-info']}>
                                <span className={styles['switch-title']}>{t('af.field_http_to_websockets')}</span>
                                <InfoHint content={t('policy.http_to_websockets_desc')} target={t('af.field_http_to_websockets')} />
                              </div>
                              <Switch
                                checked={Boolean(draft.http_to_websockets)}
                                disabled={!safeFieldsReady || saveMutation.isPending || file.runtime_only || !canEdit}
                                aria-label={t('af.field_http_to_websockets')}
                                onChange={(checked) => updateDraft({ http_to_websockets: checked })}
                              />
                            </div>
                          )}
                          <div className={styles['switch-item']}>
                            <div className={styles['switch-info']}>
                              <span className={styles['switch-title']}>{t('af.field_using_api')}</span>
                            </div>
                            <Switch
                              checked={Boolean(draft.using_api)}
                              disabled={!safeFieldsReady || saveMutation.isPending || file.runtime_only || !canEdit}
                              aria-label={t('af.field_using_api')}
                              onChange={(checked) => updateDraft({ using_api: checked })}
                            />
                          </div>
                        </div>

                        <div className={styles['policy']}>
                          <h4 className={styles['policy-title']}>{t('af.policy_section')}</h4>
                          <div>
                            <div className={styles['policy-label-row']}>
                              <label className={`${styles['policy-label']} glyph-label`} htmlFor="credential-policy-retry">
                                {t('policy.retry')}
                              </label>
                              <InfoHint content={t('policy.retry_desc')} target={t('policy.retry')} />
                            </div>
                            <NumberInput
                              id="credential-policy-retry"
                              className={styles['policy-number']}
                              value={policy.requestRetry}
                              min={0}
                              max={MAX_CREDENTIAL_REQUEST_RETRY}
                              precision={0}
                              disabled={!safeFieldsReady || saveMutation.isPending || file.runtime_only || !canEdit}
                              placeholder={t('policy.retry_placeholder')}
                              onChange={(requestRetry) => handlePolicyChange({ ...policy, requestRetry })}
                            />
                          </div>
                          <div>
                            <div className={styles['policy-label-row']}>
                              <span className={`${styles['policy-label']} glyph-label`}>{t('policy.rules')}</span>
                              <InfoHint content={t('af.policy_rules_desc')} target={t('policy.rules')} />
                            </div>
                            {safeFieldsReady && (
                              <ErrorRulesEditor
                                rules={policy.errorRules}
                                showProblems={isPolicyChecked}
                                onChange={(errorRules) => handlePolicyChange({ ...policy, errorRules })}
                              />
                            )}
                          </div>
                          <div>
                            <div className={styles['policy-label-row']}>
                              <span className={`${styles['policy-label']} glyph-label`}>{t('af.policy_aliases')}</span>
                              <InfoHint content={t('af.policy_aliases_desc')} target={t('af.policy_aliases')} />
                            </div>
                            {safeFieldsReady && (
                              <CredentialModelAliasesEditor
                                isVertex={isVertex}
                                aliases={policy.modelAliases}
                                isDisabled={!safeFieldsReady || saveMutation.isPending || file.runtime_only || !canEdit}
                                onChange={(modelAliases) => handlePolicyChange({ ...policy, modelAliases })}
                              />
                            )}
                          </div>
                        </div>

                        {isAutoPauseVisible && (
                          <div className={styles['policy']} data-testid="credential-auto-pause-section">
                            <h4 className={styles['policy-title']}>{t('auto_pause.credential_section')}</h4>
                            <Segmented
                              value={autoPause.mode}
                              disabled={!canAutoPause || !autoPausePref.loaded || saveMutation.isPending || file.runtime_only || !canEdit}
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
                                disabled={!canAutoPause || !autoPausePref.loaded || saveMutation.isPending || file.runtime_only || !canEdit}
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
                          <div className={styles['policy']} data-testid="vertex-openapi-section">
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
                                value={draft.openapi_mode ?? 'inherit'}
                                disabled={!safeFieldsReady || saveMutation.isPending || file.runtime_only || !canEdit}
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
                                disabled={!safeFieldsReady || saveMutation.isPending || file.runtime_only || !canEdit}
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
                                disabled={!safeFieldsReady || saveMutation.isPending || file.runtime_only || !canEdit}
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

                        {/* Models are chosen from the provider's catalogue rather than typed: an ID typed
                            wrong excludes nothing and says nothing. A pattern can still be added. */}
                        <Field
                          className={styles['field-grid-wide']}
                          label={t('af.field_excluded_models')}
                          hint={t('af.field_excluded_models_hint')}
                        >
                          <OAuthExcludedModelsPanel
                            rules={normalizeExcludedModelRules(normalizeExcludedModelsText(draft.excluded_models))}
                            scope="credential"
                            onChange={(rules) => updateDraft({ excluded_models: rules.join('\n') })}
                            catalog={excludedCatalogQuery.data?.models ?? []}
                            catalogState={excludedCatalogState}
                            catalogError={excludedCatalogQuery.error}
                            onRetryCatalog={() => void excludedCatalogQuery.refetch()}
                            isDisabled={!safeFieldsReady || saveMutation.isPending || file.runtime_only || !canEdit}
                          />
                        </Field>

                        <Field label={t('af.field_note')} htmlFor="af-field-note">
                          <Textarea
                            id="af-field-note"
                            rows={3}
                            maxLength={500}
                            showCount
                            disabled={saveMutation.isPending || file.runtime_only || !canEdit}
                            value={draft.note ?? ''}
                            onChange={(e) => updateDraft({ note: e.target.value })}
                          />
                        </Field>

                      </form>
                    </div>
                  </div>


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
                    <div className={styles['section-body']}>
                      {renderModelsContent()}
                    </div>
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
