import { parseDocument } from 'yaml';
import { getFieldSemanticValue } from '../config/components/configDirty';
import { collectPluginPages } from '../plugins/components/pluginPages';
import { installedPluginOrigin } from '../plugins/components/pluginStoreLogic';
import { resolveCredentialMark, type BrandMark } from '../../shared/types/brandMark';
import { ALL_CONFIG_FIELDS, type ConfigFieldDefinition } from '../../shared/types/configSchema';
import type { MessageKey, TFunc } from '../../shared/i18n';
import type { OAuthStatusOutcome } from '../../shared/types/oauth';
import type { PluginItem, StorePluginItem } from '../../shared/types/plugin';
import { BUILTIN_OAUTH_IDS, isBuiltinOAuthId, pluginOAuthProviderIds, pluginOAuthProviderLogos, pluginPortalTitles } from '../../shared/types/pluginOAuthProviders';

/**
 * The OAuth provider contract for the console: which authorizations exist, how
 * each one has to be rendered, and how a pasted redirect is judged.
 *
 * It is one table rather than per-provider branches in the page because the
 * differences between providers are few and data-shaped: an icon, an i18n key
 * base, a flow shape, and - for the redirect flows that a remote browser cannot
 * complete - the rules for reading the code out of the browser's address bar.
 * Adding a provider is a row here plus its i18n copy.
 *
 * The ids must stay in step with the CPA contract registry
 * (`internal/cpa/management/oauth_providers.go`), which is what decides the
 * management path and whether CPA opens its loopback callback listener.
 */

export type OAuthFlowKind = 'manual-callback' | 'device' | 'plugin';

/** Why a pasted redirect was refused. */
export type OAuthCallbackError = 'invalid' | 'state_mismatch';

export interface OAuthCallbackErrorKeys {
  /** The paste is not a usable redirect at all. */
  invalid: MessageKey;
  /** The paste belongs to a different attempt. Only providers that bind state raise this. */
  stateMismatch?: MessageKey;
  /** There is no session state to bind the paste to. */
  missingState: MessageKey;
  /** Overrides the generic "paste the URL here" hint when the provider needs its own wording. */
  hintKey?: MessageKey;
  placeholderKey?: MessageKey;
}

export interface OAuthCallbackRules {
  /** Refuses a paste that cannot belong to this attempt. */
  validate?: (input: string, expectedState?: string) => OAuthCallbackError | undefined;
  /** Rewrites the paste into the exact URL CPA must receive. */
  resolve?: (input: string, expectedState?: string) => string | null;
  errorKeys: OAuthCallbackErrorKeys;
}

/**
 * A built-in provider's three sentences, one line per provider.
 *
 * They are written out rather than composed from `keyBase` so that renaming a provider's copy is a
 * compile error in this table instead of a card that renders an id.
 */
export type BuiltinOAuthKeyBase = 'kimi' | 'kimi_ai' | 'codex' | 'anthropic' | 'antigravity' | 'xai' | 'devin' | 'meta' | 'copilot' | 'google_ultra';

const OAUTH_COPY: Record<BuiltinOAuthKeyBase, { title: MessageKey; hint: MessageKey; login: MessageKey }> = {
  kimi: { title: 'oauth.kimi_title', hint: 'oauth.kimi_hint', login: 'oauth.kimi_login' },
  kimi_ai: { title: 'oauth.kimi_ai_title', hint: 'oauth.kimi_ai_hint', login: 'oauth.kimi_ai_login' },
  codex: { title: 'oauth.codex_title', hint: 'oauth.codex_hint', login: 'oauth.codex_login' },
  anthropic: { title: 'oauth.anthropic_title', hint: 'oauth.anthropic_hint', login: 'oauth.anthropic_login' },
  antigravity: { title: 'oauth.antigravity_title', hint: 'oauth.antigravity_hint', login: 'oauth.antigravity_login' },
  xai: { title: 'oauth.xai_title', hint: 'oauth.xai_hint', login: 'oauth.xai_login' },
  devin: { title: 'oauth.devin_title', hint: 'oauth.devin_hint', login: 'oauth.devin_login' },
  meta: { title: 'oauth.meta_title', hint: 'oauth.meta_hint', login: 'oauth.meta_login' },
  copilot: { title: 'oauth.copilot_title', hint: 'oauth.copilot_hint', login: 'oauth.copilot_login' },
  google_ultra: { title: 'oauth.google_ultra_title', hint: 'oauth.google_ultra_hint', login: 'oauth.google_ultra_login' },
};

export interface OAuthProviderDefinition {
  /** Provider id, as the console's OAuth facade and the backend provider registry name it. */
  id: string;
  /** Brand mark id resolved against the lobe icon catalog. */
  iconId: string;
  /** The provider's three sentences, from `OAUTH_COPY` below. */
  keyBase: BuiltinOAuthKeyBase;
  flow: OAuthFlowKind;
  /**
   * A login already in flight must be cancelled before another is started.
   *
   * This is for providers whose authorization URL is one-shot: the operator may
   * still be holding the previous attempt's redirect, and a second session would
   * leave two of them open with no way to tell which paste belongs where.
   */
  requiresExplicitCancel?: boolean;
  callback?: OAuthCallbackRules;
}

/**
 * xAI's redirect target. Grok shows a bare code rather than redirecting, so the
 * callback URL is rebuilt from the fixed local address plus the live state.
 */
export const XAI_CALLBACK_URL = 'http://127.0.0.1:56121/callback';

// normalizeOAuthStatus maps CPA get-auth-status variants to one UI contract:
// "ok" completed, "error" failed, "wait" still in flight. "success"/"pending"
// are legacy aliases that must not flip the card into a terminal state.
export function normalizeOAuthStatus(status: unknown): 'ok' | 'error' | 'wait' {
  const normalized = String(status ?? '').trim().toLowerCase();
  if (normalized === 'ok' || normalized === 'success') return 'ok';
  if (normalized === 'error' || normalized === 'failed' || normalized === 'failure') return 'error';
  return 'wait';
}

/**
 * normalizeOAuthFlow narrows CPA's own flow label onto the two shapes the card
 * can render. An unknown or absent label keeps the provider's declared flow,
 * because a provider never silently loses its callback box to a CPA that has not
 * started reporting the field yet.
 */
export function normalizeOAuthFlow(flow: unknown): OAuthFlowKind | undefined {
  const normalized = String(flow ?? '').trim().toLowerCase();
  if (normalized === 'device') return 'device';
  if (normalized === 'redirect' || normalized === 'callback') return 'manual-callback';
  return undefined;
}

/** Successful response fields keep plugins usable when their flow label is absent or unfamiliar. */
export function resolveStartedOAuthFlow(
  declaredFlow: OAuthFlowKind,
  response: { flow?: string; url?: string; state?: string; session_id?: string; user_code?: string },
): OAuthFlowKind {
  const reportedFlow = normalizeOAuthFlow(response.flow);
  if (reportedFlow) return reportedFlow;
  if (declaredFlow !== 'plugin') return declaredFlow;
  if (response.user_code?.trim()) return 'device';
  if (response.url?.trim() && (response.state?.trim() || response.session_id?.trim())) return 'manual-callback';
  return 'plugin';
}

function readQueryLikeCallbackParams(value: string): URLSearchParams | null {
  const trimmed = value.trim();
  if (!trimmed) return null;
  const queryStart = trimmed.indexOf('?');
  const hashStart = trimmed.indexOf('#');
  const rawParams = queryStart >= 0 ? trimmed.slice(queryStart + 1) : hashStart >= 0 ? trimmed.slice(hashStart + 1) : trimmed;
  if (!/(^|[&#?])(code|state|error)=/i.test(rawParams)) return null;
  try {
    return new URLSearchParams(rawParams.replace(/^[?#]/, ''));
  } catch {
    return null;
  }
}

function extractDisplayedXaiCode(value: string): string {
  const trimmed = value.trim();
  const codeMatch = trimmed.match(/\bcode\s*[:=]\s*([^\s&]+)/i);
  return (codeMatch?.[1] ?? trimmed).trim();
}

/**
 * resolveXaiCallback rebuilds the callback CPA must receive. A real callback URL
 * is submitted verbatim; a bare code or Grok's printed "Code: XXXX" line is only
 * usable together with the live state, because the state is what binds the code
 * to this session.
 */
export function resolveXaiCallback(input: string, expectedState?: string): string | null {
  const trimmed = input.trim();
  if (!trimmed) return null;
  // The scheme decides whether this is a redirect at all. `new URL` happily
  // parses "Code: XXXX" as a `code:` URL, so an unguarded probe would submit the
  // printed code line verbatim and lose the code it contains.
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol === 'http:' || parsed.protocol === 'https:') {
      return trimmed;
    }
  } catch {
    // Relative input falls through to code/state reconstruction below.
  }
  const params = readQueryLikeCallbackParams(trimmed);
  if (params) {
    const code = params.get('code')?.trim();
    const error = params.get('error')?.trim();
    const errorDescription = params.get('error_description')?.trim();
    const callbackState = params.get('state')?.trim() || expectedState?.trim();
    if (!callbackState) return null;
    const callbackUrl = new URL(XAI_CALLBACK_URL);
    callbackUrl.searchParams.set('state', callbackState);
    if (code) callbackUrl.searchParams.set('code', code);
    if (error) callbackUrl.searchParams.set('error', error);
    if (errorDescription) callbackUrl.searchParams.set('error_description', errorDescription);
    return callbackUrl.toString();
  }
  const code = extractDisplayedXaiCode(trimmed);
  const callbackState = expectedState?.trim();
  if (!code || !callbackState) return null;
  const callbackUrl = new URL(XAI_CALLBACK_URL);
  callbackUrl.searchParams.set('code', code);
  callbackUrl.searchParams.set('state', callbackState);
  return callbackUrl.toString();
}

function validateLoopbackOAuthCallback(input: string, expectedState?: string): OAuthCallbackError | undefined {
  let url: URL;
  try {
    url = new URL(input.trim());
  } catch {
    return 'invalid';
  }
  const params = url.searchParams;
  if (
    !['http:', 'https:'].includes(url.protocol) ||
    params.getAll('state').length !== 1 ||
    !params.get('state')?.trim() ||
    !['code', 'error', 'error_description'].some((key) => params.get(key)?.trim())
  ) {
    return 'invalid';
  }
  if (!expectedState || params.get('state') !== expectedState) {
    return 'state_mismatch';
  }
  return undefined;
}

/**
 * validateDevinCallback judges a pasted Devin redirect.
 *
 * Devin's redirect target is a loopback address on the CPA host, so a remote
 * browser shows a page it cannot load and the operator has to copy the URL out
 * of the address bar. That paste is the only thing carrying the code, and it is
 * also the only place the attempt's state can be checked: nothing is inferred
 * and no URL is manufactured, so a URL from an earlier attempt is refused
 * instead of being submitted against the live session.
 */
export function validateDevinCallback(input: string, expectedState?: string): OAuthCallbackError | undefined {
  return validateLoopbackOAuthCallback(input, expectedState);
}

/**
 * validateGoogleUltraCallback judges a pasted Google AI Ultra loopback redirect
 * (`http://127.0.0.1:8787/oauth2callback`), requiring an http(s) URL carrying
 * the live session's exact `state` and a `code`, `error`, or `error_description`.
 */
export function validateGoogleUltraCallback(input: string, expectedState?: string): OAuthCallbackError | undefined {
  return validateLoopbackOAuthCallback(input, expectedState);
}

/**
 * The built-in authorizations, in the order the cards are rendered.
 *
 * The device flows (Kimi, Kimi International, Meta Muse, GitHub Copilot) confirm a short code on
 * the vendor's own page and are polled; the redirect flows land on a callback the operator may
 * have to submit by hand.
 */
export const BUILTIN_OAUTH_PROVIDERS: OAuthProviderDefinition[] = [
  {
    id: 'kimi',
    iconId: 'Kimi',
    keyBase: 'kimi',
    flow: 'device',
  },
  {
    id: 'kimi-ai',
    iconId: 'Kimi',
    keyBase: 'kimi_ai',
    flow: 'device',
  },
  {
    id: 'codex',
    iconId: 'Codex',
    keyBase: 'codex',
    flow: 'manual-callback',
    callback: {
      errorKeys: {
        invalid: 'oauth.callback_invalid_url',
        missingState: 'oauth.missing_state',
      },
    },
  },
  {
    id: 'anthropic',
    iconId: 'Claude',
    keyBase: 'anthropic',
    flow: 'manual-callback',
    callback: {
      errorKeys: {
        invalid: 'oauth.callback_invalid_url',
        missingState: 'oauth.missing_state',
      },
    },
  },
  {
    id: 'antigravity',
    iconId: 'Antigravity',
    keyBase: 'antigravity',
    flow: 'manual-callback',
    callback: {
      errorKeys: {
        invalid: 'oauth.callback_invalid_url',
        missingState: 'oauth.missing_state',
      },
    },
  },
  {
    id: 'xai',
    iconId: 'Grok',
    keyBase: 'xai',
    flow: 'manual-callback',
    callback: {
      resolve: resolveXaiCallback,
      errorKeys: {
        invalid: 'oauth.callback_invalid_url',
        missingState: 'oauth.xai_callback_state_missing',
        hintKey: 'oauth.xai_callback_hint',
        placeholderKey: 'oauth.xai_callback_placeholder',
      },
    },
  },
  {
    id: 'devin',
    iconId: 'Devin',
    keyBase: 'devin',
    flow: 'manual-callback',
    // Devin's callback page is served by CPA on a loopback address, so the
    // operator has to paste the URL back. Holding one attempt at a time keeps a
    // stale paste from being read as the live session.
    requiresExplicitCancel: true,
    callback: {
      validate: validateDevinCallback,
      errorKeys: {
        invalid: 'oauth.devin_callback_invalid',
        stateMismatch: 'oauth.devin_callback_state_mismatch',
        missingState: 'oauth.missing_state',
        hintKey: 'oauth.devin_callback_hint',
        placeholderKey: 'oauth.devin_callback_placeholder',
      },
    },
  },
  {
    id: 'meta',
    iconId: 'Meta',
    keyBase: 'meta',
    flow: 'device',
  },
  {
    id: 'copilot',
    iconId: 'GithubCopilot',
    keyBase: 'copilot',
    flow: 'device',
  },
  {
    id: 'google-ultra',
    iconId: 'Google',
    keyBase: 'google_ultra',
    flow: 'manual-callback',
    requiresExplicitCancel: true,
    callback: {
      validate: validateGoogleUltraCallback,
      errorKeys: {
        invalid: 'oauth.google_ultra_callback_invalid',
        stateMismatch: 'oauth.google_ultra_callback_state_mismatch',
        missingState: 'oauth.missing_state',
        hintKey: 'oauth.google_ultra_callback_hint',
        placeholderKey: 'oauth.google_ultra_callback_placeholder',
      },
    },
  },
];

/** The plugin-supplied providers the card builder skips, because a built-in already owns the id. */

export function lookupOAuthProvider(id: string): OAuthProviderDefinition | undefined {
  const normalized = (id || '').trim().toLowerCase();
  return BUILTIN_OAUTH_PROVIDERS.find((provider) => provider.id === normalized);
}


export interface OAuthProviderChoice extends BrandMark {
  id: string;
  flow: OAuthFlowKind;
  /** The picker's section: a sign-in this console ships, or one a plugin declares. */
  group: OAuthProviderGroup;
  /** A plugin-declared portal this project maintains; its card carries OMC's own mark. */
  isOmcPlugin?: boolean;
  iconId: string;
  title: string;
  description: string;
  loginLabel: string;
  /** Set only for CPA plugin providers. */
  pluginId?: string;
  /** Optional management destination, independent of an explicit login request. */
  pluginPageRoute?: string;
  requiresExplicitCancel?: boolean;
  callback?: OAuthCallbackRules;
}

/**
 * The picker's two sections: the sign-ins this console ships itself, and the ones a plugin
 * declares. Ownership is not a section - an OMC plugin's portal sits beside every other
 * plugin's and carries OMC's own mark instead - because who maintains a plugin does not
 * change what the operator is choosing between.
 */
export type OAuthProviderGroup = 'builtin' | 'plugin';

export const OAUTH_PROVIDER_GROUPS: readonly OAuthProviderGroup[] = ['builtin', 'plugin'];

export interface OAuthProviderGroupSection {
  group: OAuthProviderGroup;
  choices: OAuthProviderChoice[];
}

/** The picker's sections in publication order; a group with nothing to offer is not drawn. */
export function oauthProviderGroups(choices: readonly OAuthProviderChoice[]): OAuthProviderGroupSection[] {
  return OAUTH_PROVIDER_GROUPS
    .map((group) => ({ group, choices: choices.filter((choice) => choice.group === group) }))
    .filter((section) => section.choices.length > 0);
}

export function builtinOAuthProviderChoices(t: TFunc): OAuthProviderChoice[] {
  return BUILTIN_OAUTH_PROVIDERS.map((provider) => ({
    id: provider.id,
    group: 'builtin',
    flow: provider.flow,
    iconId: provider.iconId,
    fallbackIconId: provider.iconId,
    providerKeys: [provider.id],
    title: t(OAUTH_COPY[provider.keyBase].title),
    description: t(OAUTH_COPY[provider.keyBase].hint),
    loginLabel: t(OAUTH_COPY[provider.keyBase].login),
    requiresExplicitCancel: provider.requiresExplicitCancel,
    callback: provider.callback,
  }));
}

/**
 * Auth-provider capability does not declare a login method. Request a flow only
 * after an explicit action, independently of the plugin's management page.
 * A disabled plugin keeps owning any credentials it previously created, but it cannot start a new
 * authorization until its effective-enabled state says it may.
 *
 * A plugin may front several brands through one credential shape, so the portal - not
 * the plugin - is what a card names and draws. Each card prefers the name and logo that
 * portal published for itself, which is why two portals of one plugin read as `Z.ai` and
 * `BigModel` instead of two identical cards. A portal that publishes neither keeps the
 * `${name} (${id})` label and the plugin's mark, which is what makes the extra identifier
 * in the title necessary at all.
 *
 * `catalog` is the store's listing by plugin id. It is what tells an operator's own plugin
 * apart from one OMC maintains, so a card is badged as the plugin management page badges
 * it. Without it - the store has not been read, or could not be - every plugin portal is
 * simply a plugin portal: a missing read is not evidence that a plugin is somebody else's.
 *
 * CPA fills an empty entry name from the plugin's own metadata, so a portal that
 * published no name of its own arrives carrying the plugin's. A name that only repeats
 * the plugin is that fallback arriving as text, and the card keeps the identifier suffix
 * exactly as it did before entries existed; a name the plugin wrote for the portal is
 * what the card shows instead of the machine key.
 */
export function pluginOAuthProviderChoices(
  plugins: PluginItem[] | undefined,
  t: TFunc,
  catalog?: ReadonlyMap<string, StorePluginItem>,
): OAuthProviderChoice[] {
  const seen = new Set<string>(BUILTIN_OAUTH_IDS);
  const pages = collectPluginPages(plugins);
  const choices: OAuthProviderChoice[] = [];
  for (const plugin of plugins ?? []) {
    const isEnabled = plugin.effective_enabled ?? plugin.enabled;
    if (!plugin.supports_oauth || !isEnabled) continue;
    const providerIds = pluginOAuthProviderIds(plugin);
    const logos = pluginOAuthProviderLogos([plugin]);
    const portalTitle = pluginPortalTitles(plugin, providerIds);
    const pluginPageRoute = pages.find((page) => page.pluginId === plugin.id)?.route;
    const isOmcPlugin = installedPluginOrigin(catalog?.get(plugin.id)) === 'omc';
    for (const providerId of providerIds) {
      if (isBuiltinOAuthId(providerId) || seen.has(providerId)) continue;
      seen.add(providerId);
      const title = portalTitle(providerId);
      choices.push({
        id: providerId,
        flow: 'plugin',
        group: 'plugin',
        isOmcPlugin,
        pluginPageRoute,
        ...resolveCredentialMark({ provider: providerId, hint: title }, logos),
        title: t('oauth.plugin_title', { name: title }),
        description: t('oauth.plugin_hint', { name: title }),
        loginLabel: t('oauth.plugin_login', { name: title }),
        pluginId: plugin.id,
        callback: {
          // These rules become usable only after CPA actually starts a redirect session.
          errorKeys: {
            invalid: 'oauth.callback_invalid_url',
            missingState: 'oauth.missing_state',
          },
        },
      });
    }
  }
  return choices;
}

export function oauthProviderChoices(
  plugins: PluginItem[] | undefined,
  t: TFunc,
  catalog?: ReadonlyMap<string, StorePluginItem>,
): OAuthProviderChoice[] {
  return [...builtinOAuthProviderChoices(t), ...pluginOAuthProviderChoices(plugins, t, catalog)];
}

export const CLAUDE_OAUTH_USER_SCOPES =
  'user:profile user:inference user:sessions:claude_code user:mcp_servers user:file_upload';
export const CLAUDE_OAUTH_DEFAULT_SCOPES = `org:create_api_key ${CLAUDE_OAUTH_USER_SCOPES}`;

export interface ClaudeOAuthScopeSummary {
  includesCreateApiKey: boolean;
  scopeText: string;
}

const CLAUDE_OAUTH_CREATE_API_KEY_FIELD = ALL_CONFIG_FIELDS.find(
  (field) => field.id === 'claudeOAuthIncludeCreateAPIKey',
);

/**
 * Resolves the authorization scope CPA requests for a Claude OAuth login.
 * When CPA has already generated an authorization URL with a `scope` parameter,
 * that live parameter is authoritative; otherwise the current configuration YAML
 * determines whether `org:create_api_key` is included alongside the five `user:*` scopes.
 */
export function resolveClaudeOAuthScope(
  safeYaml: string | undefined,
  authorizationUrl?: string,
): ClaudeOAuthScopeSummary | undefined {
  if (authorizationUrl) {
    try {
      const rawScope = new URL(authorizationUrl).searchParams.get('scope')?.trim();
      if (rawScope) {
        const scopes = rawScope.split(/\s+/).filter(Boolean);
        return {
          includesCreateApiKey: scopes.includes('org:create_api_key'),
          scopeText: scopes.join(' '),
        };
      }
    } catch {
      // Fall back to configured scope when the URL cannot be parsed.
    }
  }
  if (safeYaml === undefined || !CLAUDE_OAUTH_CREATE_API_KEY_FIELD) return undefined;
  try {
    const doc = parseDocument(safeYaml);
    if (doc.errors.length > 0) return undefined;
    const includesCreateApiKey = Boolean(getFieldSemanticValue(doc, CLAUDE_OAUTH_CREATE_API_KEY_FIELD));
    return {
      includesCreateApiKey,
      scopeText: includesCreateApiKey ? CLAUDE_OAUTH_DEFAULT_SCOPES : CLAUDE_OAUTH_USER_SCOPES,
    };
  } catch {
    return undefined;
  }
}

export type GoogleUltraConfigKey = 'client-id' | 'client-secret' | 'client-version';

export interface GoogleUltraOAuthConfigStatus {
  isConfigured: boolean;
  missingFields: GoogleUltraConfigKey[];
}

const GOOGLE_ULTRA_CONFIG_FIELDS: readonly { key: GoogleUltraConfigKey; field: ConfigFieldDefinition | undefined }[] = [
  { key: 'client-id', field: ALL_CONFIG_FIELDS.find((field) => field.id === 'googleUltraClientId') },
  { key: 'client-secret', field: ALL_CONFIG_FIELDS.find((field) => field.id === 'googleUltraClientSecret') },
  { key: 'client-version', field: ALL_CONFIG_FIELDS.find((field) => field.id === 'googleUltraClientVersion') },
];

/**
 * Checks whether all three required `oauth.providers.google-ultra` fields are populated
 * in the redacted configuration YAML (a stored `client-secret` reads as `__OMCPA_UNCHANGED__`).
 * Returns `undefined` when the configuration is unavailable or malformed.
 */
export function resolveGoogleUltraOAuthConfig(
  safeYaml: string | undefined,
): GoogleUltraOAuthConfigStatus | undefined {
  if (safeYaml === undefined) return undefined;
  try {
    const doc = parseDocument(safeYaml);
    if (doc.errors.length > 0) return undefined;
    const missingFields: GoogleUltraConfigKey[] = [];
    for (const { key, field } of GOOGLE_ULTRA_CONFIG_FIELDS) {
      if (!field) continue;
      const value = getFieldSemanticValue(doc, field);
      const isPopulated = value !== null && value !== undefined && typeof value !== 'object'
        && String(value).trim().length > 0;
      if (!isPopulated) {
        missingFields.push(key);
      }
    }
    return {
      isConfigured: missingFields.length === 0,
      missingFields,
    };
  } catch {
    return undefined;
  }
}

export type OAuthOutcomeClassification =
  | 'adopted'
  | 'saved-not-adopted'
  | 'adoption-failed'
  | 'verification-failed';

export interface OAuthCompletionFeedback {
  tone: 'success' | 'warning' | 'error';
  title: string;
  detail?: string;
}

/**
 * Classifies CPA v8's structured OAuth completion outcome into the distinct
 * operator-facing states without collapsing missing evidence into success.
 */
export function classifyOAuthStatusOutcome(
  outcome: OAuthStatusOutcome | undefined,
): OAuthOutcomeClassification | undefined {
  if (!outcome) return undefined;
  const adoptionError = outcome.adoption_error?.trim() || undefined;
  const verificationError = outcome.verification_error?.trim() || undefined;
  if (outcome.adopted === true) {
    return verificationError ? 'verification-failed' : 'adopted';
  }
  if (outcome.adopted === false) {
    return outcome.saved === true ? 'saved-not-adopted' : 'adoption-failed';
  }
  if (outcome.saved === false) return 'adoption-failed';
  if (outcome.saved === true) {
    if (adoptionError || outcome.recovery_stage === 'credential_saved') return 'saved-not-adopted';
    if (verificationError) return 'verification-failed';
    return undefined;
  }
  if (adoptionError) return 'adoption-failed';
  if (verificationError) return 'verification-failed';
  return undefined;
}

/**
 * Formats CPA v8's structured completion outcome for both the connect drawer
 * and completion toasts, placing any sanitized upstream error as secondary detail.
 */
export function describeOAuthStatusOutcome(
  outcome: OAuthStatusOutcome | undefined,
  t: TFunc,
): OAuthCompletionFeedback | undefined {
  const classification = classifyOAuthStatusOutcome(outcome);
  if (!classification || !outcome) return undefined;
  const adoptionError = outcome.adoption_error?.trim() || undefined;
  const verificationError = outcome.verification_error?.trim() || undefined;
  switch (classification) {
    case 'adopted': {
      const stageNote = outcome.recovery_stage === 'quota_blocked'
        ? t('recovery.quota_blocked')
        : outcome.recovery_stage === 'sign_in_required'
          ? t('recovery.sign_in_required')
          : undefined;
      return {
        tone: 'success',
        title: t('omc.oauth_success_adopted'),
        detail: stageNote,
      };
    }
    case 'saved-not-adopted':
      return {
        tone: 'warning',
        title: t('omc.oauth_success_saved_not_adopted'),
        detail: adoptionError,
      };
    case 'adoption-failed':
      return {
        tone: 'error',
        title: t('omc.oauth_success_adoption_failed'),
        detail: adoptionError,
      };
    case 'verification-failed':
      return {
        tone: 'warning',
        title: t('omc.oauth_success_verification_failed'),
        detail: verificationError,
      };
  }
}
