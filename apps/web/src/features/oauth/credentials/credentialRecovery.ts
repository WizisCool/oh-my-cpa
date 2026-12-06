import { apiErrorCode } from '../../../shared/api/client';
import type { MessageKey } from '../../../shared/i18n/catalog';
import type { ManagementAuthFile, ManagementRenewalState } from '../../../shared/types/managementAuthFile';
import { isAccountRestricted } from './authFileLogic';

export const VERIFICATION_OUTCOMES = [
  'verified',
  'unconfirmed',
  'verification_not_applied',
  'failed',
] as const;

export type VerificationOutcome = (typeof VERIFICATION_OUTCOMES)[number];

export const VERIFICATION_OUTCOME_MESSAGES = {
  verified: 'recovery.verify_success',
  unconfirmed: 'recovery.verify_unconfirmed',
  verification_not_applied: 'recovery.verify_not_applied',
  failed: 'recovery.verify_failed',
} as const satisfies Record<VerificationOutcome, MessageKey>;

export const VERIFICATION_OUTCOME_TONES = {
  verified: 'success',
  unconfirmed: 'warning',
  verification_not_applied: 'warning',
  failed: 'error',
} as const satisfies Record<VerificationOutcome, 'success' | 'warning' | 'error'>;

const VERIFICATION_NOT_APPLIED_OUTCOME: VerificationOutcome = 'verification_not_applied';

export function verificationOutcomeFromResult(result: { verified: boolean }): VerificationOutcome {
  return result.verified ? 'verified' : 'unconfirmed';
}

export function verificationOutcomeFromError(error: unknown): VerificationOutcome {
  return apiErrorCode(error) === VERIFICATION_NOT_APPLIED_OUTCOME ? VERIFICATION_NOT_APPLIED_OUTCOME : 'failed';
}

export function isVerificationNotApplied(outcome: VerificationOutcome | null): boolean {
  return outcome === VERIFICATION_NOT_APPLIED_OUTCOME;
}

const RENEWAL_LABELS = {
  sign_in_required: 'recovery.sign_in_required',
  expired_sign_in_required: 'recovery.expired_sign_in_required',
  retry_scheduled: 'recovery.retry_scheduled',
  awaiting_first_renewal: 'recovery.awaiting_first_renewal',
  renewal_verified: 'recovery.renewal_verified',
  disabled: 'recovery.disabled',
} as const satisfies Record<ManagementRenewalState, MessageKey>;

const RENEWAL_DETAILS = {
  retry_scheduled: 'recovery.detail_retry',
  awaiting_first_renewal: 'recovery.detail_awaiting',
  renewal_verified: 'recovery.detail_verified',
  disabled: 'recovery.detail_disabled',
} as const satisfies Partial<Record<ManagementRenewalState, MessageKey>>;

export type RenewalKind = 'verified' | 'awaiting' | 'retry' | 'reauth' | 'restricted' | 'disabled' | 'unknown';

export function renewalKind(file: ManagementAuthFile): RenewalKind {
  if (isAccountRestricted(file)) return 'restricted';
  if (file.requires_sign_in || file.renewal_state === 'sign_in_required' || file.renewal_state === 'expired_sign_in_required') {
    return 'reauth';
  }
  if (file.renewal_state === 'renewal_verified') return 'verified';
  if (file.renewal_state === 'retry_scheduled') return 'retry';
  if (file.renewal_state === 'awaiting_first_renewal') return 'awaiting';
  if (file.renewal_state === 'disabled') return 'disabled';
  return 'unknown';
}

export function renewalLabel(file: ManagementAuthFile): MessageKey {
  if (isAccountRestricted(file)) return 'recovery.account_restricted';
  if (file.requires_sign_in) return file.renewal_state === 'expired_sign_in_required'
    ? 'recovery.expired_sign_in_required' : 'recovery.sign_in_required';
  return (file.renewal_state ? RENEWAL_LABELS[file.renewal_state] : undefined) ?? 'recovery.unknown';
}

const REFRESH_ERROR_HINTS: Partial<Record<string, MessageKey>> = {
  refresh_outcome_unknown: 'recovery.refresh_outcome_unknown_hint',
  antigravity_terminal_oauth_grant: 'recovery.antigravity_terminal_oauth_grant_hint',
  account_on_hold: 'recovery.account_on_hold_hint',
  tos_violation: 'recovery.tos_violation_hint',
  validation_required: 'recovery.validation_required_hint',
  terminal_unauthorized: 'recovery.terminal_unauthorized_hint',
  antigravity_tos_pool_paused: 'recovery.antigravity_tos_pool_paused_hint',
};

/** What the renewal evidence means for the operator, as one sentence under its label. */
export function renewalDetail(file: ManagementAuthFile): MessageKey {
  const errorHint = file.refresh_error?.code ? REFRESH_ERROR_HINTS[file.refresh_error.code] : undefined;
  if (errorHint) return errorHint;
  if (file.requires_sign_in || file.renewal_state === 'sign_in_required' || file.renewal_state === 'expired_sign_in_required') return 'recovery.sign_in_hint';
  return (file.renewal_state && file.renewal_state in RENEWAL_DETAILS
    ? RENEWAL_DETAILS[file.renewal_state as keyof typeof RENEWAL_DETAILS]
    : undefined) ?? 'recovery.detail_unknown';
}

export function renewalTone(file: ManagementAuthFile): 'warn' | 'success' | 'neutral' | 'danger' {
  if (isAccountRestricted(file)) return 'danger';
  if (file.requires_sign_in || file.renewal_state === 'sign_in_required' || file.renewal_state === 'expired_sign_in_required') return 'warn';
  return file.renewal_state === 'renewal_verified' ? 'success' : 'neutral';
}
