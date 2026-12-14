/**
 * The provider families the console manages, and the presentation constants each
 * one carries.
 *
 * The family is the console's own grouping: it decides the row's localized
 * protocol label, its brand colour and mark, and which family the add/edit form
 * writes to. Keeping it as one table means a new family is a row here plus its
 * i18n label, rather than another branch in the provider list, the protocol
 * resolver and the form's options at once.
 *
 * The ids must match the families CPA exposes as credential lists (see
 * `internal/api/management_providers.go`).
 */

import type { MessageKey } from '../i18n/catalog';
import type { ProviderBehaviorSwitch, ProviderModelOptionField } from './providers';

export interface ProviderFamilyMeta {
  /** CPA's family key, as sent to and received from the management API. */
  id: string;
  /** i18n key for the family's full protocol label (editor picker, drawer title, filters). */
  labelKey: MessageKey;
  /**
   * Optional shorter i18n key used in dense list rows where the brand mark
   * already identifies the vendor beside the protocol name.
   */
  shortLabelKey?: MessageKey;
  /** i18n key for the Display Name field placeholder tailored to this protocol. */
  namePlaceholderKey: MessageKey;
  /**
   * Brand colour for the family tag, as a 6-digit hex value.
   *
   * The renderer hands it to the stylesheet as `--family-color`, which mixes the
   * tag's border and fill from it over the page (`color-mix`), so the tint follows
   * the active palette's surface. These are
   * provider brand identities, not theme palette entries - like the brand colours
   * in `apps/web/src/shared/types/resource.ts`, they do not move with a preset, while the
   * theme's semantic colours (health, accent, surfaces) do.
   */
  color: string;
  /** Brand mark id resolved against the lobe icon catalog. */
  iconId: string;
  /**
   * Secondary families stay tucked behind the protocol selector's "Show more"
   * disclosure by default so the picker stays focused on the five standard
   * protocol dialects.
   */
  isSecondary?: boolean;
  /**
   * Whether CPA appends the endpoint path directly to `base-url` (requiring
   * `/v1` in Base URL) rather than inserting a version segment (`/v1`,
   * `/v1beta`, `/v1beta1`) itself.
   */
  baseURLIncludesV1: boolean;
  /** Example endpoint URL shown as the Base URL field placeholder. */
  baseURLPlaceholder: 'https://example.com/v1' | 'https://example.com';
  /**
   * Substrings that identify the family when only a protocol description or a
   * display name is at hand, e.g. a request record that predates the family tag.
   */
  protocolMatchers: string[];
  /**
   * Whether CPA keeps an entry of this family only when it carries a base URL.
   * CPA drops such an entry without an error, so the form requires the field
   * rather than letting a save report success for a row that never appears.
   */
  requiresBaseURL?: boolean;
  /**
   * Whether CPA's model entry for this family has the `image` flag that opens a
   * model to the image endpoints. Only the OpenAI-compatible model entry declares
   * it; CPA's other families decode their model lists strictly and refuse the
   * whole configuration when the key is present.
   */
  supportsModelImage?: boolean;
  /**
   * Whether CPA's entry for this family has request-scoped error rules, and which
   * request-behaviour switches it has. CPA decodes each family strictly, so the form
   * offers only these; the server holds the same table and refuses anything else
   * (`providerPolicyCapabilitiesFor` in `internal/api/management_provider_policy.go`).
   */
  supportsErrorRules?: boolean;
  behaviorSwitches?: ProviderBehaviorSwitch[];
  /**
   * The model settings this family's entry has beyond the ones every family shares. The server
   * holds the same table (`providerModelOptionFieldsFor` in
   * `internal/api/management_provider_model_options.go`).
   */
  modelOptionFields?: ProviderModelOptionField[];
}

/** In the order the provider list and the family picker present them. */
export const PROVIDER_FAMILIES: ProviderFamilyMeta[] = [
  {
    id: 'openai-compatibility',
    modelOptionFields: ['max_context_length', 'is_compat', 'modalities', 'use_max_completion_tokens'],
    labelKey: 'pro.family_openai_compat',
    shortLabelKey: 'pro.family_short_openai_compat',
    namePlaceholderKey: 'pro.field_name_ph_openai_compat',
    color: '#10A37F',
    iconId: 'OpenAI',
    baseURLIncludesV1: true,
    baseURLPlaceholder: 'https://example.com/v1',
    protocolMatchers: ['chat completion', 'openai'],
    supportsModelImage: true,
    supportsErrorRules: true,
    behaviorSwitches: ['support_prompt_cache_key'],
  },
  {
    id: 'codex',
    modelOptionFields: ['max_context_length', 'is_compat', 'support_configuration_update'],
    labelKey: 'pro.family_codex',
    shortLabelKey: 'pro.family_short_codex',
    namePlaceholderKey: 'pro.field_name_ph_codex',
    color: '#60A5FA',
    iconId: 'Codex',
    baseURLIncludesV1: true,
    baseURLPlaceholder: 'https://example.com/v1',
    protocolMatchers: ['openai responses', 'response'],
    requiresBaseURL: true,
    supportsErrorRules: true,
    behaviorSwitches: ['websockets', 'http_to_websockets', 'alpha_search', 'codex_cloaking', 'disable_image_generation'],
  },
  {
    id: 'claude',
    modelOptionFields: ['max_context_length', 'is_compat'],
    labelKey: 'pro.family_claude',
    shortLabelKey: 'pro.family_short_claude',
    namePlaceholderKey: 'pro.field_name_ph_claude',
    color: '#D97757',
    iconId: 'Anthropic',
    baseURLIncludesV1: false,
    baseURLPlaceholder: 'https://example.com',
    protocolMatchers: ['anthropic', 'claude', 'messages'],
    supportsErrorRules: true,
    behaviorSwitches: ['rebuild_mid_system_message', 'native_tool_search'],
  },
  {
    id: 'gemini',
    modelOptionFields: ['max_context_length', 'is_compat'],
    labelKey: 'pro.family_gemini',
    shortLabelKey: 'pro.family_short_gemini',
    namePlaceholderKey: 'pro.field_name_ph_gemini',
    color: '#A78BFA',
    iconId: 'Gemini',
    baseURLIncludesV1: false,
    baseURLPlaceholder: 'https://example.com',
    protocolMatchers: ['gemini generatecontent', 'gemini generate content', 'generatecontent', 'gemini', 'google'],
    supportsErrorRules: true,
    behaviorSwitches: ['allow_vertex_signatures'],
  },
  {
    id: 'interactions',
    modelOptionFields: ['max_context_length', 'is_compat'],
    labelKey: 'pro.family_interactions',
    shortLabelKey: 'pro.family_short_interactions',
    namePlaceholderKey: 'pro.field_name_ph_interactions',
    color: '#34A853',
    iconId: 'Gemini',
    baseURLIncludesV1: false,
    baseURLPlaceholder: 'https://example.com',
    protocolMatchers: ['gemini interactions', 'interactions'],
    supportsErrorRules: true,
    behaviorSwitches: ['allow_vertex_signatures'],
  },
  {
    id: 'xai',
    isSecondary: true,
    modelOptionFields: ['max_context_length', 'is_compat', 'support_configuration_update'],
    labelKey: 'pro.family_xai',
    shortLabelKey: 'pro.family_short_xai',
    namePlaceholderKey: 'pro.field_name_ph_xai',
    color: '#A1A1AA',
    iconId: 'XAI',
    baseURLIncludesV1: true,
    baseURLPlaceholder: 'https://example.com/v1',
    protocolMatchers: ['xai', 'grok'],
    requiresBaseURL: true,
    supportsErrorRules: true,
    behaviorSwitches: ['websockets'],
  },
  {
    id: 'meta',
    isSecondary: true,
    modelOptionFields: ['max_context_length', 'is_compat', 'support_configuration_update'],
    labelKey: 'pro.family_meta',
    shortLabelKey: 'pro.family_short_meta',
    namePlaceholderKey: 'pro.field_name_ph_meta',
    color: '#0866FF',
    iconId: 'Meta',
    baseURLIncludesV1: true,
    baseURLPlaceholder: 'https://example.com/v1',
    protocolMatchers: ['meta muse', 'meta', 'muse'],
    supportsErrorRules: true,
  },
  {
    id: 'vertex',
    isSecondary: true,
    labelKey: 'pro.family_vertex',
    namePlaceholderKey: 'pro.field_name_ph_vertex',
    color: '#4285F4',
    iconId: 'VertexAI',
    baseURLIncludesV1: false,
    baseURLPlaceholder: 'https://example.com',
    protocolMatchers: ['vertex'],
    supportsErrorRules: true,
    behaviorSwitches: ['interactions', 'stream_function_call_arguments', 'openapi', 'openapi_location'],
    modelOptionFields: ['openapi', 'max_context_length'],
  },
];

const FAMILIES_BY_ID = new Map(PROVIDER_FAMILIES.map((family) => [family.id, family]));

/** lookupProviderFamily resolves an exact family id. */
export function lookupProviderFamily(family: string | undefined): ProviderFamilyMeta | undefined {
  return FAMILIES_BY_ID.get((family ?? '').toLowerCase().trim());
}

/**
 * matchProviderFamily resolves a family from a family id, a protocol
 * description or a display name, in that order of confidence.
 *
 * The exact id wins outright, because a family tag CPA sent is authoritative
 * while a matcher is a guess. Matchers exist for the rows that carry no family
 * tag at all - a usage record names the protocol it was served over, not the
 * credential family behind it.
 */
export function matchProviderFamily(family?: string, protocol?: string): ProviderFamilyMeta | undefined {
  const exact = lookupProviderFamily(family);
  if (exact) return exact;

  const familyText = (family ?? '').toLowerCase().trim();
  const protocolText = (protocol ?? '').toLowerCase().trim();
  if (!familyText && !protocolText) return undefined;

  let best: ProviderFamilyMeta | undefined;
  let bestLength = 0;
  for (const candidate of PROVIDER_FAMILIES) {
    for (const matcher of candidate.protocolMatchers) {
      if (matcher.length > bestLength && (familyText.includes(matcher) || protocolText.includes(matcher))) {
        best = candidate;
        bestLength = matcher.length;
      }
    }
  }
  return best;
}
