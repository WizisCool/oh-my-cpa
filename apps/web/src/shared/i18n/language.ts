/**
 * The console's reading-language registry.
 *
 * Kept in its own module because language identity is read by non-React code too:
 * the token display layer, the heatmap's date formatter, the HTML `lang`
 * attribute, and the catalogs. A registry buried in the React provider would force
 * those modules to import a component file just to answer "is this language
 * Chinese?".
 *
 * `name` is the language's **endonym** - its own name in its own script - and is
 * deliberately not translated. A switcher that renamed 简体中文 to "Simplified
 * Chinese" would be unusable by exactly the reader who needs it: someone who
 * cannot read the console's current language cannot recognize their own behind a
 * translation of it, and would have no way back out. `id` and `code` are likewise
 * stable in every reading, which is what lets the header's trigger - a globe and a
 * short code - keep the same width in every language.
 *
 * `locale` is the BCP 47 tag used for `Intl` and `document.documentElement.lang`.
 * It is separate from `id` because a stored id is a stable internal key, not a
 * locale tag: `zh` means Simplified Chinese in every existing browser profile, so
 * an id never changes once shipped even when its locale tag is refined.
 *
 * Adding a row here is the first step of adding a language; the compiler then
 * names every other place that must learn about it (`resources.ts`).
 */
export interface LanguageOption {
  readonly id: string;
  readonly name: string;
  readonly code: string;
  readonly locale: string;
  /** Reading-order layout, independent of Intl number formatting and physical chart coordinates. */
  readonly dir: 'ltr' | 'rtl';
}

export const LANGUAGES = [
  { id: 'zh', name: '简体中文', code: '中', locale: 'zh-CN', dir: 'ltr' },
  // Hong Kong usage (軟件, 網絡, 密鑰, 帳戶). The id stays `zh-Hant` because stored preferences
  // already name it; the locale says which Traditional Chinese the catalog is written in.
  { id: 'zh-Hant', name: '繁體中文', code: '繁', locale: 'zh-HK', dir: 'ltr' },
  { id: 'en', name: 'English', code: 'EN', locale: 'en', dir: 'ltr' },
  { id: 'ms', name: 'Bahasa Melayu', code: 'MS', locale: 'ms-MY', dir: 'ltr' },
  { id: 'vi', name: 'Tiếng Việt', code: 'VI', locale: 'vi-VN', dir: 'ltr' },
  { id: 'ru', name: 'Русский', code: 'RU', locale: 'ru', dir: 'ltr' },
  { id: 'fa', name: 'فارسی', code: 'FA', locale: 'fa-IR', dir: 'rtl' },
] as const satisfies readonly LanguageOption[];

export type Lang = (typeof LANGUAGES)[number]['id'];

/**
 * The language a visit reads when nothing else names one: no choice saved in this browser, no
 * language pinned by the deployment, and a browser asking for a language the console does not
 * read. It is shipped with the entry, which is what makes it a fallback at all: a deferred
 * catalog that failed is exactly the one that could not be fetched.
 */
export const DEFAULT_LANG: Lang = 'zh';

export function isLang(value: unknown): value is Lang {
  return LANGUAGES.some((language) => language.id === value);
}

/**
 * The registered language a browser's preferred tags ask for, or `undefined` when they name none.
 *
 * Tags are matched by primary subtag, because a region is not a reading language: `en-GB` and
 * `en-US` both read `en`, and `ms-SG` reads `ms`. Chinese is the one language whose two catalogs
 * are two scripts rather than two regions, so the tags that ask for the Traditional script -
 * `zh-Hant*`, and the regions that write it, Taiwan, Hong Kong and Macao - read `zh-Hant`, and
 * every other Chinese tag reads `zh`.
 */
export function matchBrowserLanguage(tags: readonly string[]): Lang | undefined {
  for (const tag of tags) {
    const normalized = tag.trim().toLowerCase();
    if (!normalized) continue;
    const primary = normalized.split('-')[0];
    if (primary === 'zh') {
      return /(^|-)hant(-|$)/.test(normalized) || /^zh-(tw|hk|mo)(-|$)/.test(normalized) ? 'zh-Hant' : 'zh';
    }
    const match = LANGUAGES.find((language) => language.locale.toLowerCase().split('-')[0] === primary);
    if (match) return match.id;
  }
  return undefined;
}

/**
 * The reading language a visit starts in: the choice this browser saved, else the language the
 * deployment pinned (`OMCPA_DEFAULT_LANGUAGE`), else the first language the browser asks for that
 * the console reads, else the built-in one.
 *
 * An unrecognized value falls through to the next source, so a stale stored id, or a document
 * served without runtime configuration, still renders a language the console has rather than
 * nothing.
 */
export function resolveInitialLang(
  stored: unknown,
  configuredDefault: unknown,
  browserLanguages: readonly string[],
): Lang {
  if (isLang(stored)) return stored;
  if (isLang(configuredDefault)) return configuredDefault;
  return matchBrowserLanguage(browserLanguages) ?? DEFAULT_LANG;
}

/**
 * Whether a reading language uses Chinese numeric scales.
 *
 * Both Chinese scripts share 万/亿 as words, so the answer follows the locale's
 * language subtag rather than a list of ids: a later Chinese variant reads its own
 * unit style without being added here.
 */
export function isChineseLanguage(lang: Lang): boolean {
  return languageLocale(lang).startsWith('zh');
}

/** The BCP 47 tag for a reading language, for Intl and the document element. */
export function languageLocale(lang: Lang): string {
  return LANGUAGES.find((language) => language.id === lang)?.locale ?? 'en';
}

/** Layout direction belongs to the rendered language, not the requested catalog or browser. */
export function languageDirection(lang: Lang): LanguageOption['dir'] {
  return LANGUAGES.find((language) => language.id === lang)?.dir ?? 'ltr';
}

const displayNameCache = new Map<string, Intl.DisplayNames | null>();

function getLanguageDisplayNames(locale: string): Intl.DisplayNames | null {
  if (displayNameCache.has(locale)) return displayNameCache.get(locale) ?? null;
  if (typeof Intl === 'undefined' || typeof Intl.DisplayNames !== 'function') {
    displayNameCache.set(locale, null);
    return null;
  }
  try {
    const names = new Intl.DisplayNames([locale], { type: 'language' });
    displayNameCache.set(locale, names);
    return names;
  } catch {
    displayNameCache.set(locale, null);
    return null;
  }
}

/**
 * Region-free BCP 47 tag for `Intl.DisplayNames` so language labels never carry country names.
 * Simplified Chinese uses `zh-Hans` explicitly so it is distinguished from Traditional Chinese
 * (`zh-Hant`) rather than collapsing to generic "Chinese".
 */
function displayLanguageTag(language: LanguageOption): string {
  if (language.id === 'zh') return 'zh-Hans';
  const idParts = language.id.split('-');
  if (idParts.length >= 2 && /^[a-zA-Z]{4}$/.test(idParts[1])) {
    return `${idParts[0]}-${idParts[1]}`;
  }
  const localeParts = language.locale.split('-');
  if (localeParts.length >= 2 && /^[a-zA-Z]{4}$/.test(localeParts[1])) {
    return `${localeParts[0]}-${localeParts[1]}`;
  }
  return localeParts[0] || language.id;
}

function normalizeLanguageSearch(text: string): string {
  return text
    .trim()
    .normalize('NFD')
    .replace(/[\u0300-\u036f]/g, '')
    .toLowerCase()
    .replace(/đ/g, 'd');
}

/**
 * The target language's name written in `displayLang` (its exonym), without country suffixes.
 * Returns `undefined` when `target` is already the active reading language, when the exonym
 * matches the endonym, or when `Intl.DisplayNames` cannot resolve it.
 */
export function languageExonym(target: LanguageOption, displayLang: Lang): string | undefined {
  if (target.id === displayLang) return undefined;
  const names = getLanguageDisplayNames(languageLocale(displayLang));
  if (!names) return undefined;
  let resolved: string | undefined;
  try {
    resolved = names.of(displayLanguageTag(target));
  } catch {
    return undefined;
  }
  if (!resolved) return undefined;
  const trimmed = resolved.trim();
  if (!trimmed || normalizeLanguageSearch(trimmed) === normalizeLanguageSearch(target.name)) {
    return undefined;
  }
  return trimmed;
}

/**
 * Diacritic-insensitive match against a language's endonym, localized exonym, English exonym,
 * registry id, trigger code, and BCP 47 locale tag.
 */
export function matchesLanguageQuery(
  language: LanguageOption,
  query: string,
  displayLang: Lang,
): boolean {
  const needle = normalizeLanguageSearch(query);
  if (!needle) return true;
  const candidates = [
    language.name,
    language.id,
    language.code,
    language.locale,
    languageExonym(language, displayLang),
    displayLang === 'en' ? undefined : languageExonym(language, 'en'),
  ];
  return candidates.some((candidate) => candidate !== undefined && normalizeLanguageSearch(candidate).includes(needle));
}
