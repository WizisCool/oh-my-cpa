import type { MessageKey } from '../../../shared/i18n/catalog';
import {
  DISABLE_IMAGE_GENERATION_MODES,
  type DisableImageGenerationMode,
  type DisableImageGenerationOverride,
  type ProviderBehavior,
  type ProviderBehaviorSwitch,
  type ProviderItem,
  type ProviderOverride,
  type ProviderRuntimePolicy,
} from '../../../shared/types/providers';
import {
  buildErrorRules,
  firstErrorRuleProblem,
  readErrorRuleDrafts,
  type ErrorRuleDraft,
  type ErrorRuleProblem,
} from '../../../shared/components/policy/errorRules';

/**
 * The connection editor's runtime policy and request-behaviour form.
 *
 * Cooling and the retry count are settings the gateway also has globally, so each has an
 * explicit "inherit" state: a switch or a zero could not tell "off" from "use the global
 * value". Error rules have no global counterpart for an API-key provider, so an empty list
 * simply means the connection has none.
 */
export interface RuntimePolicyDraft {
  cooling: ProviderOverride;
  /** Null inherits the global retry count. */
  requestRetry: number | null;
  errorRules: ErrorRuleDraft[];
}

export type BehaviorDraft = Required<ProviderBehavior>;

export const EMPTY_RUNTIME_POLICY_DRAFT: RuntimePolicyDraft = {
  cooling: 'inherit',
  requestRetry: null,
  errorRules: [],
};

export const EMPTY_BEHAVIOR_DRAFT: BehaviorDraft = {
  alpha_search: false,
  websockets: false,
  http_to_websockets: false,
  codex_cloaking: 'inherit',
  disable_image_generation: 'inherit',
  rebuild_mid_system_message: false,
  native_tool_search: false,
  support_prompt_cache_key: false,
  allow_vertex_signatures: false,
  interactions: false,
  stream_function_call_arguments: false,
 openapi: 'inherit',
 openapi_location: '',
};

const DISABLE_IMAGE_GENERATION_OVERRIDE_LABELS: Record<DisableImageGenerationMode, MessageKey> = {
  false: 'policy.image_gen_enabled',
  true: 'cfg.image_gen_disabled',
  chat: 'cfg.image_gen_chat',
  passthrough: 'cfg.image_gen_passthrough',
};

export function readDisableImageGenerationOverride(value?: string | null): DisableImageGenerationOverride {
  if (
    value === 'inherit'
    || (typeof value === 'string' && (DISABLE_IMAGE_GENERATION_MODES as readonly string[]).includes(value))
  ) {
    return value as DisableImageGenerationOverride;
  }
  return 'inherit';
}

export function keyDisableImageGenerationEdit(
  draft: DisableImageGenerationOverride | undefined,
  stored: DisableImageGenerationOverride | undefined,
  isSupported: boolean,
): DisableImageGenerationOverride | undefined {
  if (!isSupported) return undefined;
  const next = draft ?? 'inherit';
  const original = stored ?? 'inherit';
  return next === original ? undefined : next;
}

export function imageGenerationOverrideOptions(
  t: (key: MessageKey) => string,
  scope: 'group' | 'key',
): { value: DisableImageGenerationOverride; label: string }[] {
  return [
    { value: 'inherit', label: t(scope === 'group' ? 'policy.override_inherit' : 'pool.inherit_fields') },
    ...DISABLE_IMAGE_GENERATION_MODES.map((value) => ({
      value,
      label: t(DISABLE_IMAGE_GENERATION_OVERRIDE_LABELS[value]),
    })),
  ];
}

export function readRuntimePolicyDraft(apiConnection: ProviderItem): RuntimePolicyDraft {
  const policy = apiConnection.runtime_policy;
  if (!policy) {
    // A server that predates the policy reports only the cooling switch.
    return { ...EMPTY_RUNTIME_POLICY_DRAFT, cooling: apiConnection.disable_cooling ? 'disabled' : 'inherit' };
  }
  return {
    cooling: policy.cooling,
    requestRetry: policy.request_retry ?? null,
    errorRules: readErrorRuleDrafts(policy.error_rules),
  };
}

export function readBehaviorDraft(apiConnection: ProviderItem): BehaviorDraft {
  return {
    ...EMPTY_BEHAVIOR_DRAFT,
    ...apiConnection.behavior,
    disable_image_generation: readDisableImageGenerationOverride(apiConnection.behavior?.disable_image_generation),
  };
}

export type RuntimePolicyProblem =
  | { kind: 'retry' }
  | { kind: 'rule'; position: number; problem: ErrorRuleProblem };

export function runtimePolicyProblem(draft: RuntimePolicyDraft, supportsErrorRules: boolean): RuntimePolicyProblem | null {
  const retry = draft.requestRetry;
  if (retry !== null && (!Number.isSafeInteger(retry) || retry < 0)) return { kind: 'retry' };
  if (!supportsErrorRules) return null;
  const ruleProblem = firstErrorRuleProblem(draft.errorRules);
  return ruleProblem ? { kind: 'rule', ...ruleProblem } : null;
}

/** Builds the payload. Call `runtimePolicyProblem` first: an invalid draft throws. */
export function buildRuntimePolicy(draft: RuntimePolicyDraft, supportsErrorRules: boolean): ProviderRuntimePolicy {
  const errorRules = supportsErrorRules ? buildErrorRules(draft.errorRules) : [];
  return {
    cooling: draft.cooling,
    ...(draft.requestRetry !== null ? { request_retry: draft.requestRetry } : {}),
    ...(errorRules.length > 0 ? { error_rules: errorRules } : {}),
  };
}

/**
 * Only the switches the family has: CPA refuses a configuration naming any other.
 * When `previous` is provided (same-family edit), only switches that changed from
 * the opened record are emitted so untouched per-key switches on sibling keys stay
 * intact.
 */
export function buildBehavior(
  draft: BehaviorDraft,
  switches: ProviderBehaviorSwitch[] | undefined,
  previous?: BehaviorDraft,
): ProviderBehavior | undefined {
  if (!switches || switches.length === 0) return undefined;
  const behavior: ProviderBehavior = {};
  let hasAny = false;
  for (const name of switches) {
    if (previous && Object.is(draft[name], previous[name])) continue;
    Object.assign(behavior, { [name]: draft[name] });
    hasAny = true;
  }
  return hasAny ? behavior : undefined;
}

/** How many settings depart from the gateway's defaults, for the section's count. */
export function countPolicyOverrides(
  policy: RuntimePolicyDraft,
  behavior: BehaviorDraft,
  switches: ProviderBehaviorSwitch[] | undefined,
): number {
  let count = policy.errorRules.length;
  if (policy.cooling !== 'inherit') count++;
  if (policy.requestRetry !== null) count++;
  for (const name of switches ?? []) {
    const value = behavior[name];
    if (name === 'openapi_location') {
      if (typeof value === 'string' && value.trim() !== '') count++;
    } else if (value === true || (typeof value === 'string' && value !== 'inherit')) count++;
  }
  return count;
}
