// @vitest-environment node
import { describe, expect, it } from 'vitest';
import { parseDocument } from 'yaml';
import { maskAccount, maskEmailAddresses } from '../../src/shared/utils/maskAccount';
import { validateGoRe2Pattern } from '../../src/features/config/components/goRegex';
import { parseGoDurationNs } from '../../src/features/config/components/goDuration';
import { wallClockIn } from '../../src/shared/types/pricingDisplay';
import dayjs from '../../src/shared/utils/time';
import { contrastRatio, derivePalette, getBuiltInPalette, type ThemeCore } from '../../src/shared/theme/palette';
import { rebaseDraft } from '../../src/features/config/components/configPatch';
import { updateFieldWithBaseline } from '../../src/features/config/components/configDirty';
import { ALL_CONFIG_FIELDS } from '../../src/shared/types/configSchema';
import { spreadColumn } from '../../src/features/dashboard/components/routing/routingLayout';
import { createOptionalChunkLoader } from '../../src/shared/utils/chunkRecovery';
import { OVERLAY_Z } from '../../src/shared/components/ui/overlay-z';

function mulberry32(seed: number) {
  let a = seed >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = Math.imul(a ^ (a >>> 15), 1 | a);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

describe('frontend safety and boundary regressions', () => {
  it('masks emails prefixed by a bullet while remaining idempotent', () => {
    const cases = [
      '•alice@example.com',
      'user•admin@corp.com',
      '•••alice@example.com',
      'prefix • bob.smith@company.io suffix',
    ];
    for (const raw of cases) {
      const masked = maskEmailAddresses(raw);
      expect(masked, `raw email leaked in ${raw}`).not.toContain('alice@example.com');
      expect(masked, `raw email leaked in ${raw}`).not.toContain('admin@corp.com');
      expect(masked, `raw email leaked in ${raw}`).not.toContain('bob.smith@company.io');
      // Idempotence: masking twice produces the exact same string.
      expect(maskEmailAddresses(masked)).toBe(masked);
    }
    // Already-masked emails from maskAccount stay unchanged.
    for (const email of ['alice@example.com', 'ab@example.com', 'long.user.name@org.dev']) {
      const once = maskAccount(email);
      expect(maskEmailAddresses(once)).toBe(once);
      expect(maskEmailAddresses(`acct=${once}`)).toBe(`acct=${once}`);
    }
  });

  it('rejects impossible calendar dates and clock times instead of rolling over', () => {
    for (const invalid of ['2026-02-31 12:00', '2026-02-29', '2026-13-01', '2026-00-10', '2026-01-01 24:00', '2026-01-01 12:60', '25:30', '12:99']) {
      expect(dayjs(invalid).isValid(), `expected invalid date for ${invalid}`).toBe(false);
    }
    expect(dayjs('2024-02-29 12:00').isValid()).toBe(true);
    expect(dayjs('2026-02-28 23:59:59').isValid()).toBe(true);
  });

  it('validateGoRe2Pattern matches Go regexp.Compile across flag, octal, repeat, and Unicode boundaries', () => {
    // Go regexp/syntax accepts empty flag group `(?)` as `(?:)` and 3-digit octals up to `\777` (U+01FF).
    for (const valid of ['(?)', 'a(?)b', '\\777', '\\400', '[\\777]', '(?:foo)', '(?i)foo', '(?i:foo)', '\\377', '\\077', 'a{1000}', '😀+']) {
      expect(validateGoRe2Pattern(valid), valid).toBeNull();
    }
    for (const invalid of ['(?-)', '(?i-)', '(?-:)', '(?P<>x)', '(?<>x)', '\\x{}', '\\x{110000}', 'a{1001}', 'a{0,1001}', '[🙏-😀]']) {
      expect(validateGoRe2Pattern(invalid), invalid).toBe('invalid_syntax');
    }
  });

  it('wallClockIn returns null instead of throwing RangeError on non-finite or out-of-range timestamps', () => {
    for (const ts of [Number.NaN, Number.POSITIVE_INFINITY, Number.NEGATIVE_INFINITY, 1e20, -1e20, 8.65e15]) {
      expect(() => wallClockIn(ts, 'UTC')).not.toThrow();
      expect(wallClockIn(ts, 'UTC')).toBeNull();
      expect(wallClockIn(ts, 'Asia/Shanghai')).toBeNull();
    }
  });

  it('derivePalette guarantees WCAG AA >= 4.5:1 on light-mode selected and thumbBg even for custom mid-tone cores', () => {
    const baseLight = getBuiltInPalette('omc-light').core;
    const customLightCore: ThemeCore = {
      ...baseLight,
      bg: '#9fa4ac',
      surface: '#969ba3',
      elevated: '#828790',
      fg: '#111317',
    };
    const derived = derivePalette('light', customLightCore);
    expect(contrastRatio(derived.fg, derived.selected)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(derived.fg, derived.thumbBg)).toBeGreaterThanOrEqual(4.5);
  });

  it('rebaseDraft returns conflict (null) when local deletes a string_map key whose remote value changed', () => {
    const mapField = ALL_CONFIG_FIELDS.find((f) => f.id === 'antigravitySensitiveWordsReplace')!;
    const baseYaml = `server:\n  port: 8317\noauth:\n  providers:\n    antigravity:\n      sensitive-words-replace:\n        secret: old\n        keep: same\n`;
    const remoteEditedYaml = `server:\n  port: 8317\noauth:\n  providers:\n    antigravity:\n      sensitive-words-replace:\n        secret: updated-remotely\n        keep: same\n`;
    const baseDoc = parseDocument(baseYaml);
    const draftDoc = baseDoc.clone();
    // Local operator deletes `secret` while remote operator updated `secret` -> must report conflict (null).
    updateFieldWithBaseline(draftDoc, baseDoc, mapField, { keep: 'same' });
    expect(rebaseDraft(baseDoc, draftDoc, remoteEditedYaml)).toBeNull();
  });
});

describe('frontend property-based invariants', () => {
  it('spreadColumn preserves order, bounds, and minimum spacing across randomized layouts', () => {
    const rand = mulberry32(0xA901);
    for (let trial = 0; trial < 200; trial += 1) {
      const count = 1 + Math.floor(rand() * 6);
      const low = 20;
      const gap = 24;
      const high = low + (count - 1) * gap + 40 + Math.floor(rand() * 200);
      const desired = Array.from({ length: count }, () => low + rand() * (high - low)).sort((a, b) => a - b);
      const placed = spreadColumn(desired, gap, low, high);
      expect(placed).toHaveLength(count);
      for (let i = 0; i < placed.length; i += 1) {
        expect(placed[i]).toBeGreaterThanOrEqual(low - 1e-6);
        expect(placed[i]).toBeLessThanOrEqual(high + 1e-6);
        if (i > 0) {
          expect(placed[i]! - placed[i - 1]!).toBeGreaterThanOrEqual(gap - 1e-6);
        }
      }
    }
  });

  it('OVERLAY_Z maintains a strict total stacking order from sheet to tooltip with backdrop headroom >= 2', () => {
    const ordered = [
      OVERLAY_Z.sheet,
      OVERLAY_Z.modal,
      OVERLAY_Z.popover,
      OVERLAY_Z.dropdownMenu,
      OVERLAY_Z.confirm,
      OVERLAY_Z.lightbox,
      OVERLAY_Z.toast,
      OVERLAY_Z.select,
      OVERLAY_Z.tooltip,
    ];
    for (let i = 1; i < ordered.length; i += 1) {
      expect(ordered[i]! - ordered[i - 1]!).toBeGreaterThanOrEqual(2);
    }
  });

  it('parseGoDurationNs honors int64 nanosecond bounds symmetrically (-2^63 valid, +2^63 rejected)', () => {
    const minInt64 = -(1n << 63n);
    const maxInt64 = (1n << 63n) - 1n;
    expect(parseGoDurationNs(`${minInt64}ns`)).toBe(minInt64);
    expect(parseGoDurationNs(`${maxInt64}ns`)).toBe(maxInt64);
    expect(parseGoDurationNs(`${maxInt64 + 1n}ns`)).toBeNull();
    expect(parseGoDurationNs(`${minInt64 - 1n}ns`)).toBeNull();

    const rand = mulberry32(0xA902);
    for (let trial = 0; trial < 150; trial += 1) {
      const sec = Math.floor(rand() * 3600);
      const ms = Math.floor(rand() * 1000);
      const parsed = parseGoDurationNs(`${sec}s${ms}ms`);
      expect(parsed).toBe(BigInt(sec) * 1_000_000_000n + BigInt(ms) * 1_000_000n);
    }
  });

  it('createOptionalChunkLoader isolates chunk fetch failure and retries via cache-busted URL once reachable', async () => {
    let attempts = 0;
    let reachable = false;
    const retriedUrls: string[] = [];
    const loadChunk = createOptionalChunkLoader<{ ok: boolean }>(
      async () => {
        attempts += 1;
        throw new TypeError('Failed to fetch dynamically imported module: /assets/Optional-abc.js');
      },
      /\/assets\/Optional-[^/?#]+\.js/,
      {
        findChunkUrl: () => '/assets/Optional-abc.js',
        probeChunk: async () => reachable,
        importByUrl: async (url) => {
          retriedUrls.push(url);
          return { ok: true };
        },
      },
    );
    await expect(loadChunk()).rejects.toThrow(/Failed to fetch/);
    // While still unreachable, retry refuses cleanly without poisoning importByUrl.
    await expect(loadChunk()).rejects.toThrow(/Failed to fetch/);
    expect(retriedUrls).toHaveLength(0);
    // Once reachable, retry loads via ?retry=1 in the same document.
    reachable = true;
    await expect(loadChunk()).resolves.toEqual({ ok: true });
    expect(attempts).toBe(1);
    expect(retriedUrls).toEqual(['/assets/Optional-abc.js?retry=1']);
  });

  it('all built-in light and dark palettes satisfy WCAG AA >= 4.5:1 on fg over bg, surface, elevated, selected, and thumbBg', () => {
    for (const id of ['omc-dark', 'omc-light', 'pewter', 'fog', 'forest', 'sandstone'] as const) {
      const builtIn = getBuiltInPalette(id);
      const p = derivePalette(builtIn.mode, builtIn.core, builtIn.overrides);
      for (const ground of [p.bg, p.surface, p.elevated, p.selected, p.thumbBg]) {
        expect(contrastRatio(p.fg, ground), `${id} fg on ${ground}`).toBeGreaterThanOrEqual(4.5);
      }
    }
  });
});
