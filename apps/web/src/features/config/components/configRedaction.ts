/**
 * The placeholder the redacted safe YAML carries for a stored secret, mirrored from
 * UnchangedSentinel in internal/cpa/configyaml/configyaml.go. Leaving it untouched tells the server
 * to restore the stored secret on save.
 */
export const CONFIG_UNCHANGED_SENTINEL = '__OMCPA_UNCHANGED__';

export const REDACTED_MASK = '••••••••';

/**
 * Mirrors `isSensitivePath` in `internal/cpa/configyaml/configyaml.go`, plus
 * preview-only masking for caller API keys (`access.api-keys`, legacy `api-keys`)
 * so unchanged credentials in diff context lines are never shown in plaintext.
 */
export function isSensitivePath(path: readonly string[]): boolean {
  const joined = path.join('.').toLowerCase().replace(/_/g, '-');
  if (
    joined === 'remote-management.secret-key'
    || joined === 'server.github-token'
    || joined === 'github-token'
    || joined === 'tls.key'
    || joined === 'access.api-keys'
  ) {
    return true;
  }
  return (
    joined.endsWith('.secret-key')
    || joined.endsWith('.github-token')
    || joined.endsWith('.key')
    || joined.endsWith('.api-key')
    || joined.endsWith('.client-secret')
    || joined.endsWith('.ice-servers.username')
    || joined.endsWith('.ice-servers.credential')
  );
}

export function isProxyUrlPath(path: readonly string[]): boolean {
  const joined = path.join('.').toLowerCase().replace(/_/g, '-');
  return joined === 'proxy-url' || joined.endsWith('.proxy-url');
}

/** A proxy's address without the account, password or query it may carry. */
export function redactProxyUrl(raw: string, mask: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return raw;
  try {
    const parsed = new URL(trimmed);
    if (parsed.host) {
      const hasUserInfo = parsed.username !== '' || parsed.password !== '';
      const hasExtra = parsed.search !== '' || parsed.hash !== '';
      if (!hasUserInfo && !hasExtra) return raw;
      const auth = hasUserInfo ? `${mask}@` : '';
      const pathname = parsed.pathname === '/' && !trimmed.includes(`${parsed.host}/`) ? '' : parsed.pathname;
      const suffix = parsed.search ? `?${mask}` : parsed.hash ? `#${mask}` : '';
      return `${parsed.protocol}//${auth}${parsed.host}${pathname}${suffix}`;
    }
  } catch {
    // Fall through to manual authority/query masking for schemeless or malformed URLs.
  }
  const separator = trimmed.search(/[?#]/);
  const beforeSuffix = separator >= 0 ? trimmed.slice(0, separator) : trimmed;
  const suffixDelim = separator >= 0 ? trimmed[separator] : '';
  const schemeMatch = /^((?:[a-zA-Z][a-zA-Z\d+.-]*:)?\/\/)/.exec(beforeSuffix);
  const schemePrefix = schemeMatch ? schemeMatch[1] : '';
  const withoutScheme = schemePrefix ? beforeSuffix.slice(schemePrefix.length) : beforeSuffix;
  const pathStart = withoutScheme.indexOf('/');
  const authority = pathStart >= 0 ? withoutScheme.slice(0, pathStart) : withoutScheme;
  const pathPart = pathStart >= 0 ? withoutScheme.slice(pathStart) : '';
  const at = authority.lastIndexOf('@');
  if (at < 0 && separator < 0) return raw;
  const host = at >= 0 ? authority.slice(at + 1) : authority;
  const auth = at >= 0 ? `${mask}@` : '';
  const suffix = suffixDelim ? `${suffixDelim}${mask}` : '';
  return `${schemePrefix}${auth}${host}${pathPart}${suffix}`;
}
