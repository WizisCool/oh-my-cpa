import { readLocalPreferenceValue } from '../hooks/useLocalPreference';
import type { ManagementRecoveryStage, ManagementRenewalState } from './managementAuthFile';

export interface OAuthRecoveryTarget {
  name: string;
  auth_index?: string;
  verify?: boolean;
}

export interface OAuthProviderItem {
  id: string;
  name: string;
  description: string;
  /** "redirect" or "device": the shape of the authorization CPA will start. */
  flow: string;
}

export interface StartOAuthResponse {
  url: string;
  state?: string;
  session_id: string;
  provider: string;
  /** CPA's own flow label, present for device grants. */
  flow?: string;
  /** The short code a device grant asks the operator to confirm. */
  user_code?: string;
  /** Device grant lifetime in seconds. */
  expires_in?: number;
}

export interface OAuthStatusCredentialRef {
  name?: string;
  auth_index?: string;
}

export interface OAuthStatusOutcome {
  credential?: OAuthStatusCredentialRef;
  saved?: boolean;
  adopted?: boolean;
  recovery_stage?: ManagementRecoveryStage;
  renewal_state?: ManagementRenewalState;
  requires_sign_in?: boolean;
  inference_verified?: boolean;
  renewal_verified?: boolean;
  quota_blocked?: boolean;
  adoption_error?: string;
  verification_error?: string;
}

export interface OAuthStatusResponse {
  status: string;
  message?: string;
  error?: string;
  outcome?: OAuthStatusOutcome;
}

export interface OAuthCallbackResponse {
  status: string;
  completed?: boolean;
  outcome?: OAuthStatusOutcome;
}

export interface OAuthCancelResponse {
  status: string;
  /**
   * False when CPA could not cancel because the session already completed or
   * expired. The card must not claim a cancellation it did not get.
   */
  cancelled?: boolean;
}

export interface SIWCBindingStart {
  url: string;
  state: string;
  flow: 'siwc_bind';
  expires_in: number;
}

export interface SIWCBindingStatus {
  status: 'wait' | 'ok' | 'error';
  completed?: boolean;
  file?: import('./managementAuthFile').ManagementAuthFile;
}

/** The two ways the OAuth workspace draws credentials: rows to manage, cards to read. */
export type OAuthWorkspaceLayout = 'list' | 'cards';

export const OAUTH_MANAGEMENT_VIEW_PREFERENCE = 'oauth_management_view_v1';
export const DEFAULT_OAUTH_WORKSPACE_LAYOUT: OAuthWorkspaceLayout = 'list';

const OAUTH_LAYOUT_STORAGE_KEY = 'omc-oauth-layout';

export function parseOAuthWorkspaceLayout(raw: unknown): OAuthWorkspaceLayout | undefined {
  return raw === 'cards' || raw === 'list' ? raw : undefined;
}

function parseOAuthViewLayout(raw: unknown): OAuthWorkspaceLayout | undefined {
  if (!raw || typeof raw !== 'object') return undefined;
  return parseOAuthWorkspaceLayout((raw as Record<string, unknown>).layout);
}

export function readStoredOAuthLayout(): OAuthWorkspaceLayout | undefined {
  const fromLocalPref = readLocalPreferenceValue(OAUTH_MANAGEMENT_VIEW_PREFERENCE, parseOAuthViewLayout);
  if (fromLocalPref) return fromLocalPref;
  try {
    if (typeof window === 'undefined') return undefined;
    return parseOAuthWorkspaceLayout(window.localStorage.getItem(OAUTH_LAYOUT_STORAGE_KEY));
  } catch {
    return undefined;
  }
}

export function writeStoredOAuthLayout(layout: OAuthWorkspaceLayout): void {
  try {
    if (typeof window === 'undefined') return;
    window.localStorage.setItem(OAUTH_LAYOUT_STORAGE_KEY, layout);
  } catch {
    // Storage may be unavailable in restricted contexts; the server preference still persists.
  }
}

/**
 * Resolves the OAuth workspace layout for skeletons before the page mounts:
 * explicit URL `?layout=` wins, then the browser-local layout preference, then any
 * legacy cached server preference before migration, falling back to `'list'`.
 */
export function resolveOAuthSkeletonLayout(
  preferences?: Record<string, unknown>,
  search?: string,
): OAuthWorkspaceLayout {
  const querySearch = search ?? (typeof window !== 'undefined' ? window.location.search : '');
  if (querySearch) {
    const fromUrl = parseOAuthWorkspaceLayout(new URLSearchParams(querySearch).get('layout'));
    if (fromUrl) return fromUrl;
  }
  const fromLocal = readStoredOAuthLayout();
  if (fromLocal) return fromLocal;
  if (preferences !== undefined) {
    const rawPref = preferences[OAUTH_MANAGEMENT_VIEW_PREFERENCE];
    if (rawPref && typeof rawPref === 'object') {
      const fromPref = parseOAuthWorkspaceLayout((rawPref as Record<string, unknown>).layout);
      if (fromPref) return fromPref;
    }
  }
  return DEFAULT_OAUTH_WORKSPACE_LAYOUT;
}
