import { ApiError, apiErrorCode } from '../../../shared/api/client';
import type { TFunc } from '../../../shared/i18n/catalog';

const UNKNOWN_FIELD_PATTERNS = [
  /\bfield\s+\S+\s+not found in type\b/i,
  /\b(?:unknown|unrecognized|unsupported)\s+(?:config(?:uration)?\s+)?(?:field|key|path|section|setting|option|property|api-key provider)\b/i,
  /\b(?:unknown_field|unsupported_field|unknown_path)\b/i,
  /\b(?:field|key|path|section|setting|option|property)\s+\S+\s+is\s+(?:not\s+supported|not\s+recognized|unknown)\b/i,
];

const LEGACY_MIGRATION_DIAGNOSTIC =
  /\blegacy\s+(?:field|key|path|section|setting|option|property)\b|\bnot accepted by v8\b/i;

function isUnknownConfigFieldReason(reason: string): boolean {
  const trimmed = reason.trim();
  if (!trimmed || LEGACY_MIGRATION_DIAGNOSTIC.test(trimmed)) return false;
  return UNKNOWN_FIELD_PATTERNS.some((pattern) => pattern.test(trimmed));
}

/**
 * The sentence a refused configuration save shows, from the dictionary where the
 * server's refusal has a code. A revision conflict is not described here: each
 * editor answers it with its own dialog.
 */
export function describeConfigSaveError(
  err: unknown,
  t: TFunc,
): string {
  const code = apiErrorCode(err);
  switch (code) {
    case 'write_busy':
      // A configuration save shares the provider write gate, so it can be refused
      // while a provider change is being written.
      return t('cfg.save_busy');
    case 'config_rejected': {
      // CPA's own reason names the offending path; it is quoted, not translated.
      const rawReason = err instanceof ApiError ? (err.data as { reason?: unknown } | null)?.reason : undefined;
      const reason = typeof rawReason === 'string' ? rawReason.trim() : '';
      if (isUnknownConfigFieldReason(reason)) {
        return t('cfg.save_rejected_unsupported_field', { reason });
      }
      return t('cfg.save_rejected', { reason });
    }
    case 'capability_missing':
      return t('cfg.save_capability_missing');
    case 'cpa_rejected_request': {
      const msg = err instanceof ApiError ? err.message.trim() : '';
      const prefix = 'CPA rejected the management request:';
      const detail = msg.startsWith(prefix) ? msg.slice(prefix.length).trim() : msg;
      if (detail && isUnknownConfigFieldReason(detail)) {
        return t('cfg.save_rejected_unsupported_field', { reason: detail });
      }
      return err instanceof ApiError ? err.message : String(err);
    }
    case 'config_backup_failed':
      return t('cfg.save_backup_failed');
    case 'management_key_environment_owned':
      return t('cfg.save_management_key_environment_owned');
    case 'cpa_request_too_large':
      return t('cfg.save_too_large');
    case 'request_too_large':
      return t('common.request_too_large');
    case 'config_partially_applied':
      // Part of the change set landed, so the editor's baseline is stale and its
      // next save meets the revision conflict dialog, which reloads onto it.
      return t('cfg.save_partially_applied');
    case 'config_sentinel_unrestorable':
      return t('cfg.save_sentinel_unrestorable');
    default:
      return err instanceof ApiError ? err.message : String(err);
  }
}
