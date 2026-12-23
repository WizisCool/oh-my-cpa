/**
 * A string argument of a tool call, read from its JSON text in single-pass O(n) time.
 *
 * While the model is still streaming `present_openui` or `present_html`, the text is an
 * incomplete JSON prefix. Scanning directly for `"<key>"` and decoding escape sequences without
 * regex backtracking or repeated full-document `JSON.parse` keeps per-frame decoding fast even on
 * 40 KiB programs.
 */
export function stringArgument(argumentsText: string | undefined, key: string): string {
  const text = argumentsText ?? '';
  if (!text) return '';

  // Fast path for complete JSON objects: only pay JSON.parse when the closing brace is present.
  const trimmedEnd = text.trimEnd();
  if (trimmedEnd.endsWith('}')) {
    try {
      const value = JSON.parse(trimmedEnd) as Record<string, unknown> | null;
      if (typeof value?.[key] === 'string') return value[key] as string;
    } catch {
      // Fall through to streaming prefix scan.
    }
  }

  return scanJSONStringField(text, key);
}

function scanJSONStringField(text: string, key: string): string {
  const needle = `"${key}"`;
  let pos = 0;
  while (pos < text.length) {
    const found = text.indexOf(needle, pos);
    if (found < 0) return '';
    // Ensure needle is not escaped inside another string value.
    if (found > 0 && countLeadingBackslashes(text, found - 1) % 2 === 1) {
      pos = found + needle.length;
      continue;
    }
    let i = found + needle.length;
    while (i < text.length && isWhitespace(text.charCodeAt(i))) i++;
    if (text.charCodeAt(i) !== 58 /* : */) {
      pos = i;
      continue;
    }
    i++;
    while (i < text.length && isWhitespace(text.charCodeAt(i))) i++;
    if (text.charCodeAt(i) !== 34 /* " */) {
      pos = i;
      continue;
    }
    return decodeJSONStringPrefix(text, i + 1);
  }
  return '';
}

function countLeadingBackslashes(text: string, index: number): number {
  let count = 0;
  for (let i = index; i >= 0 && text.charCodeAt(i) === 92; i--) count++;
  return count;
}

function isWhitespace(code: number): boolean {
  return code === 32 || code === 9 || code === 10 || code === 13;
}

function decodeJSONStringPrefix(text: string, start: number): string {
  let out = '';
  let segStart = start;
  const len = text.length;

  for (let i = start; i < len; i++) {
    const ch = text.charCodeAt(i);
    if (ch === 34 /* " */) {
      if (i > segStart) out += text.slice(segStart, i);
      return out;
    }
    if (ch !== 92 /* \ */) continue;

    if (i > segStart) out += text.slice(segStart, i);
    if (i + 1 >= len) return out; // Trailing incomplete escape at stream edge.

    const esc = text.charCodeAt(i + 1);
    switch (esc) {
      case 34: out += '"'; i += 1; break;
      case 92: out += '\\'; i += 1; break;
      case 47: out += '/'; i += 1; break;
      case 98: out += '\b'; i += 1; break;
      case 102: out += '\f'; i += 1; break;
      case 110: out += '\n'; i += 1; break;
      case 114: out += '\r'; i += 1; break;
      case 116: out += '\t'; i += 1; break;
      case 117: { // \uXXXX
        if (i + 5 >= len) return out; // Incomplete unicode escape at stream edge.
        const hex = text.slice(i + 2, i + 6);
        const code = Number.parseInt(hex, 16);
        if (!Number.isNaN(code) && /^[0-9a-fA-F]{4}$/.test(hex)) {
          out += String.fromCharCode(code);
          i += 5;
        } else {
          return out;
        }
        break;
      }
      default:
        out += text[i + 1];
        i += 1;
        break;
    }
    segStart = i + 1;
  }

  if (len > segStart) out += text.slice(segStart);
  return out;
}
