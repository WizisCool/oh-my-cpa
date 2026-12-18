function isKnownQuotaCooldownReason(reason: string | undefined): boolean {
  if (!reason?.trim()) return false;
  if (reason.trim() === 'credential_quota') return true;
  try {
    const diagnostic: unknown = JSON.parse(reason);
    if (!diagnostic || typeof diagnostic !== 'object') return false;
    const error = 'error' in diagnostic ? diagnostic.error : diagnostic;
    return Boolean(error && typeof error === 'object' && 'code' in error && error.code === 'credential_quota');
  } catch {
    return false;
  }
}

export function describeQuotaCooldown(reason: string | undefined, fallback: string): string {
  return !reason?.trim() || isKnownQuotaCooldownReason(reason) ? fallback : reason;
}
