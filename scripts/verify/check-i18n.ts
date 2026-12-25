/**
 * The translation gate: structural and formatting checks for the i18n catalogs.
 *
 * The compiler already proves the per-file key sets (`satisfies Translation<typeof source>`). What
 * this automated gate verifies:
 *
 * - The registry and locale directories strictly agree;
 * - No id is defined in multiple domain files (preventing silent overwrite during catalog assembly);
 * - Balanced braces, valid ICU plural structures (mandatory `other` branch, valid category names);
 * - Each translation reads the exact same placeholders as its source sentence;
 * - Empty, whitespace-padded, or structurally malformed translation values are rejected;
 * - Every key in the source catalog is referenced somewhere in codebase or through a computed prefix;
 * - Every registered Agent capability has localized copy;
 * - Enforced GLOSSARY.md terms, CJK quote/parenthesis/punctuation conventions, cross-locale
 *   sentence-period parity, and nav/page-title casing contracts from STYLE.md hold across every locale.
 *
 * Whether a sentence reads naturally is a linguistic question requiring native review: `--report`
 * lists entries that share verbatim strings with their source language for targeted human audit.
 */
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { messagePlaceholders, pluralBranches } from '../../apps/web/src/shared/i18n/format.ts';
import { LANGUAGES } from '../../apps/web/src/shared/i18n/language.ts';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');
const I18N = path.join(ROOT, 'apps', 'web', 'src', 'shared', 'i18n');
const LOCALES = path.join(I18N, 'locales');
const SOURCE_LANG = 'zh';

type Messages = Record<string, string>;

export interface Problem {
  kind: string;
  message: string;
}

async function loadModule(file: string): Promise<Messages> {
  return (await import(pathToFileURL(file).href)).default as Messages;
}

function domainFiles(lang: string): string[] {
  return fs.readdirSync(path.join(LOCALES, lang)).filter((name) => name.endsWith('.ts') && name !== 'index.ts').sort();
}

function sourceFiles(directory: string): string[] {
  const files: string[] = [];
  for (const entry of fs.readdirSync(directory, { withFileTypes: true })) {
    const fullPath = path.join(directory, entry.name);
    if (entry.isDirectory()) {
      if (fullPath !== LOCALES) files.push(...sourceFiles(fullPath));
    } else if (/\.(?:ts|tsx)$/.test(entry.name) && !entry.name.includes('.test.')) {
      files.push(fullPath);
    }
  }
  return files;
}

/** Strips comments so a key or a Chinese word mentioned in prose does not count as code. */
function withoutComments(text: string): string {
  // Newlines inside a block comment are kept, so a reported line number is still the file's.
  return text
    .replace(/\/\*[\s\S]*?\*\//g, (comment) => comment.replace(/[^\n]/g, ''))
    .replace(/(^|[^:'"`\\])\/\/.*$/gm, '$1');
}

function validateTemplateFormat(template: string): string | undefined {
  let depth = 0;
  for (let i = 0; i < template.length; i++) {
    if (template[i] === '{') depth++;
    else if (template[i] === '}') {
      depth--;
      if (depth < 0) return 'unmatched closing brace `}`';
    }
  }
  if (depth !== 0) return 'unclosed opening brace `{`';

  let index = 0;
  while (index < template.length) {
    const open = template.indexOf('{', index);
    if (open < 0) break;
    let d = 0;
    let close = -1;
    for (let j = open; j < template.length; j++) {
      if (template[j] === '{') d++;
      else if (template[j] === '}') {
        d--;
        if (d === 0) {
          close = j;
          break;
        }
      }
    }
    if (close < 0) break;
    const body = template.slice(open + 1, close);
    const pluralHead = /^\s*([A-Za-z0-9_]+)\s*,\s*plural\s*,/.exec(body);
    if (pluralHead) {
      const remainder = body.slice(pluralHead[0].length);
      const branches = pluralBranches(remainder);
      if (!branches.has('other')) return 'a plural form needs an `other` branch';
      for (const [category, text] of branches.entries()) {
        if (!/^(=[0-9]+|zero|one|two|few|many|other)$/.test(category)) {
          return `invalid plural category: "${category}"`;
        }
        const inner = validateTemplateFormat(text);
        if (inner) return `inside plural branch "${category}": ${inner}`;
      }
    }
    index = close + 1;
  }
  return undefined;
}

export async function checkCatalogs(): Promise<{ problems: Problem[]; report: string[] }> {
  const problems: Problem[] = [];
  const report: string[] = [];
  const fail = (kind: string, message: string) => problems.push({ kind, message });

  // Registry and locale directories.
  const registered = LANGUAGES.map((language) => language.id as string);
  const directories = fs.readdirSync(LOCALES, { withFileTypes: true })
    .filter((entry) => entry.isDirectory())
    .map((entry) => entry.name);
  for (const id of registered) {
    if (!directories.includes(id)) fail('registry', `language "${id}" is registered but apps/web/src/shared/i18n/locales/${id} is not a directory`);
  }
  for (const id of directories) {
    if (!registered.includes(id)) fail('registry', `apps/web/src/shared/i18n/locales/${id} is not registered in apps/web/src/shared/i18n/language.ts`);
  }

  // The source catalog: ids are unique across its files.
  const sourceDomains = domainFiles(SOURCE_LANG);
  const sourceDomainSet = new Set(sourceDomains);
  const owners = new Map<string, string>();
  const source: Messages = {};
  const sourceOrderByFile = new Map<string, string[]>();
  const sourceModules = await Promise.all(
    sourceDomains.map(async (file) => [file, await loadModule(path.join(LOCALES, SOURCE_LANG, file))] as const),
  );
  for (const [file, messages] of sourceModules) {
    sourceOrderByFile.set(file, Object.keys(messages));
    for (const [key, value] of Object.entries(messages)) {
      const owner = owners.get(key);
      if (owner) fail('duplicate', `"${key}" is defined in both ${owner} and ${file}`);
      owners.set(key, file);
      source[key] = value;
    }
  }

  // Every language, against the source.
  const catalogs = new Map<string, Messages>();
  catalogs.set(SOURCE_LANG, source);
  await Promise.all(
    registered.map(async (lang) => {
      // A registered language with no directory is already a registry problem; reading the missing
      // directory would throw instead of reporting it.
      if (!directories.includes(lang)) return;
      const files = domainFiles(lang);
      for (const file of sourceDomains) if (!files.includes(file)) fail('structure', `locales/${lang}/ has no ${file}`);
      for (const file of files) if (!sourceDomainSet.has(file)) fail('structure', `locales/${lang}/${file} has no source file in locales/${SOURCE_LANG}/`);
      const index = fs.readFileSync(path.join(LOCALES, lang, 'index.ts'), 'utf8');
      for (const file of files) {
        if (!index.includes(`from './${file.replace(/\.ts$/, '')}'`)) fail('structure', `locales/${lang}/index.ts does not import ${file}`);
      }
      if (lang === SOURCE_LANG) return;
      // Files are kept in the source's order, so a reviewer can read two languages side by side.
      const commonFiles = files.filter((name) => sourceDomainSet.has(name));
      const loaded = await Promise.all(
        commonFiles.map(async (file) => [file, await loadModule(path.join(LOCALES, lang, file))] as const),
      );
      const assembled: Messages = {};
      for (const [file, messages] of loaded) {
        const sourceOrder = sourceOrderByFile.get(file) ?? [];
        const order = Object.keys(messages);
        const misplaced = order.findIndex((key, idx) => key !== sourceOrder[idx]);
        if (misplaced >= 0 && order.length === sourceOrder.length) {
          fail('order', `locales/${lang}/${file}: "${order[misplaced]}" is out of order; the source has "${sourceOrder[misplaced]}" there`);
        }
        Object.assign(assembled, messages);
      }
      catalogs.set(lang, assembled);
    }),
  );

  for (const lang of registered) {
    const catalog = catalogs.get(lang);
    if (!catalog) continue;
    for (const [key, sourceValue] of Object.entries(source)) {
      const value = catalog[key];
      if (typeof value !== 'string') {
        fail('missing', `${lang}: "${key}" has no translation`);
        continue;
      }
      if (value.trim() === '' && sourceValue.trim() !== '') fail('empty', `${lang}: "${key}" is empty`);
      if (value !== value.trim() && sourceValue === sourceValue.trim()) fail('whitespace', `${lang}: "${key}" has leading or trailing whitespace`);
      const expected = messagePlaceholders(sourceValue).join(', ');
      const actual = messagePlaceholders(value).join(', ');
      if (expected !== actual) fail('placeholder', `${lang}: "${key}" reads {${actual}} but the source reads {${expected}}`);
      const formatProblem = validateTemplateFormat(value);
      if (formatProblem) fail('format', `${lang}: "${key}": ${formatProblem}`);
    }
  }

  // A Chinese catalog written in the other script. Copying a sentence from `zh` into `zh-Hant`
  // leaves a Simplified character in Hong Kong copy - the failure this catalog is most exposed to,
  // and the one a reader notices first. Only characters whose two forms are never interchangeable
  // are listed: the shared glyphs (端, 印) and the context-dependent ones (後/后, 裡/里) would
  // produce false positives, and a gate that cries wolf is a gate people turn off.
  for (const [lang, wrongScript, name] of [
    ['zh-Hant', SIMPLIFIED_ONLY, 'Simplified'],
    ['zh', TRADITIONAL_ONLY, 'Traditional'],
  ] as const) {
    const catalog = catalogs.get(lang);
    if (!catalog) continue;
    for (const character of wrongScript) {
      const key = Object.keys(catalog).find((id) => catalog[id].includes(character));
      if (key) fail('script', `${lang}: "${key}" uses ${character}, ${name} script, in a catalog written the other way`);
    }
  }

  // Persian orthography (STYLE.md): use Persian `ی`/`ک` and Persian/Latin digits rather than
  // Arabic-only `ي`/`ى`/`ك`/`ة` or Arabic-Indic digits `٠-٩`.
  const faCatalog = catalogs.get('fa');
  if (faCatalog) {
    const ARABIC_ONLY = /[\u064a\u0649\u0643\u0629\u0660-\u0669]/;
    for (const [key, value] of Object.entries(faCatalog)) {
      const match = ARABIC_ONLY.exec(value);
      if (match) {
        fail('script', `fa: "${key}" uses Arabic character "${match[0]}" (U+${match[0].codePointAt(0)!.toString(16).toUpperCase().padStart(4, '0')}); use Persian ی/ک and standard digits (see STYLE.md)`);
      }
    }
  }

  // Every id is referenced, by its literal or by a computed prefix such as `insights.metric.${...}`.
  const webRoot = path.join(ROOT, 'apps', 'web');
  const strippedSources = sourceFiles(path.join(webRoot, 'src')).map((file) => ({
    relative: path.relative(webRoot, file).split(path.sep).join('/'),
    stripped: withoutComments(fs.readFileSync(file, 'utf8')),
  }));
  const code = strippedSources.map((entry) => entry.stripped).join('\n');
  const literals = new Set(code.match(/['"`][A-Za-z0-9_.-]+['"`]/g)?.map((literal) => literal.slice(1, -1)) ?? []);
  const prefixes = [
    ...[...code.matchAll(/`([a-z_]+\.[A-Za-z0-9_.-]*)\$\{/g)].map((match) => match[1]),
    // `prefixedKey('audit.cat.', value)`: the prefix is spelled out on its own, and the runtime
    // suffix is what `hasMessage` answers for.
    ...[...code.matchAll(/prefixedKey\('([A-Za-z0-9_.-]+)'/g)].map((match) => match[1]),
  ];
  for (const key of Object.keys(source)) {
    if (literals.has(key)) continue;
    if (prefixes.some((prefix) => key.startsWith(prefix))) continue;
    if (key.startsWith(CAPABILITY_PREFIX)) continue;
    fail('unused', `"${key}" (${owners.get(key)}) is not referenced by any source file`);
  }

  // Capability copy is looked up by computed id, so the reference scan cannot see a missing one.
  // Kept synchronized with Registry.List(agent.PRINCIPAL) by TestOpenUICapabilityCatalogue.
  const capabilityNamesPath = path.join(ROOT, 'internal', 'agent', 'openui', 'registered_capabilities.json');
  const names = new Set<string>(JSON.parse(fs.readFileSync(capabilityNamesPath, 'utf8')) as string[]);
  for (const name of names) {
    for (const key of [`${CAPABILITY_PREFIX}${name}`, `${CAPABILITY_PREFIX}${name}.description`]) {
      if (!(key in source)) fail('capability', `capability "${name}" has no copy "${key}"`);
    }
  }
  for (const key of Object.keys(source)) {
    if (key.startsWith(CAPABILITY_PREFIX) && !names.has(key.slice(CAPABILITY_PREFIX.length).replace(/\.description$/, ''))) {
      fail('capability', `"${key}" names no registered capability`);
    }
  }

  // Spellings GLOSSARY.md has settled. The table is prose for a reader and a block at the end of the
  // same file for this check, so the two cannot drift into disagreeing about what is enforced.
  const glossaryPath = path.join(I18N, 'GLOSSARY.md');
  const glossary = fs.existsSync(glossaryPath) ? fs.readFileSync(glossaryPath, 'utf8') : '';
  const enforcedBlock = /```glossary-enforced\n([\s\S]*?)```/.exec(glossary)?.[1];
  // An absent block is a glossary problem, not a pass: removing the fence would otherwise switch
  // every spelling check off while `GLOSSARY.md` still reads as though it enforced them.
  if (!enforcedBlock?.trim()) fail('glossary', 'GLOSSARY.md has no glossary-enforced block');
  for (const line of (enforcedBlock ?? '').split('\n')) {
    if (!line.trim()) continue;
    const [lang, rejected, preferred] = line.split('\t');
    if (!lang || !rejected || !preferred) {
      fail('glossary', `GLOSSARY.md line "${line}" is not "language<TAB>rejected<TAB>preferred"`);
      continue;
    }
    const catalog = catalogs.get(lang);
    if (!catalog) {
      fail('glossary', `GLOSSARY.md enforces a spelling for "${lang}", which is not a registered language`);
      continue;
    }
    for (const [key, value] of Object.entries(catalog)) {
      if (value.includes(rejected)) fail('glossary', `${lang}: "${key}" writes ${rejected}; GLOSSARY.md says ${preferred}`);
    }
  }

  // Chinese typography (STYLE.md): `zh` uses curly double quotes (“...”), `zh-Hant` uses corner
  // brackets (「...」), and both use full-width parentheses around Chinese prose or beside CJK text.
  const zhCatalog = catalogs.get('zh');
  if (zhCatalog) {
    for (const [key, value] of Object.entries(zhCatalog)) {
      if (/[「」]/.test(value)) {
        fail('punctuation', `zh: "${key}" uses corner brackets 「…」; STYLE.md uses curly quotes “…” in Simplified Chinese`);
      }
      if (hasCjkHalfWidthParens(value)) {
        fail('punctuation', `zh: "${key}" uses half-width parentheses with CJK text; use full-width （…） (see STYLE.md)`);
      }
      if (hasCjkHalfWidthPunctuation(value)) {
        fail('punctuation', `zh: "${key}" uses half-width punctuation in Chinese prose; use full-width ，；：？！ (see STYLE.md)`);
      }
    }
  }
  const zhHantCatalog = catalogs.get('zh-Hant');
  if (zhHantCatalog) {
    for (const [key, value] of Object.entries(zhHantCatalog)) {
      if (/[“”]/.test(value)) {
        fail('punctuation', `zh-Hant: "${key}" uses curly quotes “…”; STYLE.md uses corner brackets 「…」 in Traditional Chinese`);
      }
      if (hasCjkHalfWidthParens(value)) {
        fail('punctuation', `zh-Hant: "${key}" uses half-width parentheses with CJK text; use full-width （…） (see STYLE.md)`);
      }
      if (hasCjkHalfWidthPunctuation(value)) {
        fail('punctuation', `zh-Hant: "${key}" uses half-width punctuation in Chinese prose; use full-width ，；：？！ (see STYLE.md)`);
      }
    }
  }

  // Sentence-ending full-stop parity (STYLE.md): full sentences end with `。` in Chinese and `.`
  // in Latin scripts consistently across locales for the same key; labels and single-clause hints
  // omit trailing periods in every locale.
  for (const key of Object.keys(source)) {
    const statuses: Array<[string, boolean]> = [];
    for (const lang of registered) {
      const value = catalogs.get(lang)?.[key];
      if (typeof value !== 'string') continue;
      statuses.push([lang, endsWithSentencePeriod(lang, value)]);
    }
    if (statuses.length > 1 && statuses.some(([, end]) => end) && !statuses.every(([, end]) => end)) {
      const summary = statuses.map(([lang, end]) => `${lang}:${end ? 'period' : 'none'}`).join(', ');
      fail('punctuation', `"${key}" mixes trailing sentence periods across locales (${summary})`);
    }
  }

  // Capitalization contract (STYLE.md): navigation entries and page titles use Title Case in `en`
  // and `ms`, and dedicated page-title keys must agree with their sidebar `nav.*` entry across
  // every locale so the sidebar, top bar, and page heading never drift apart.
  for (const lang of TITLE_CASE_LOCALES) {
    const catalog = catalogs.get(lang);
    if (!catalog) continue;
    for (const [key, value] of Object.entries(catalog)) {
      const isNavEntry = key.startsWith('nav.') && !TITLE_CASE_EXCLUDED_NAV.has(key);
      if (!isNavEntry && !PAGE_TITLE_KEYS.has(key)) continue;
      if (!isTitleCase(value)) {
        fail('casing', `${lang}: "${key}" = "${value}" must use Title Case (see apps/web/src/shared/i18n/STYLE.md)`);
      }
    }
  }
  for (const [lang, catalog] of catalogs.entries()) {
    for (const [navKey, pageTitleKey] of NAV_PAGE_TITLE_PARITY) {
      const navValue = catalog[navKey];
      const pageValue = catalog[pageTitleKey];
      if (navValue && pageValue && navValue !== pageValue) {
        fail('casing', `${lang}: "${pageTitleKey}" ("${pageValue}") must match "${navKey}" ("${navValue}")`);
      }
    }
  }

  // Copy that never reached the catalogs. A Chinese caption in a component reads as Chinese to
  // every reader, whatever language they chose, which is the one failure the catalog checks cannot
  // see. Files that name their language or a font in Chinese are listed here rather than exempted
  // wholesale.
  const CJK = /[\u3400-\u4dbf\u4e00-\u9fff\uf900-\ufaff]/;
  // Words that are data rather than copy: the language registry's endonyms, font family names, the
  // 亿/万 a compact Chinese number ends in, the Chinese provider names CPA reports (matched, never
  // shown), the period words a quota label is parsed for, and the date strings the demo recorder
  // writes into its own fixture.
  const ALLOWED_COPY = new Set([
    'src/shared/i18n/language.ts',
    'src/shared/types/fonts.ts',
    'src/shared/types/tokenDisplay.ts',
    'src/shared/types/providerIconIds.ts',
    'src/features/quota/quotaWindowNaming.ts',
    'src/features/demo/recordingTemplate.ts',
  ]);
  for (const { relative, stripped } of strippedSources) {
    if (ALLOWED_COPY.has(relative)) continue;
    if (!CJK.test(stripped)) continue;
    const lines = stripped.split('\n');
    for (const [index, line] of lines.entries()) {
      if (CJK.test(line)) fail('hardcoded', `${relative}:${index + 1} holds Chinese text outside the catalogs`);
    }
  }

  // Review hints: a translation identical to its most likely origin may simply not be translated yet.
  const origins: Record<string, string> = { 'zh-Hant': 'zh', ms: 'en', vi: 'en', ru: 'en', fa: 'en' };
  for (const [lang, origin] of Object.entries(origins)) {
    const catalog = catalogs.get(lang);
    const base = catalogs.get(origin);
    if (!catalog || !base) continue;
    for (const [key, value] of Object.entries(catalog)) {
      if (value === base[key] && /[A-Za-z\u4e00-\u9fff]{4,}/.test(value.replace(/\{[^}]*\}/g, ''))) report.push(`${lang} = ${origin}\t${key}\t${value}`);
    }
  }
  return { problems, report };
}

const CAPABILITY_PREFIX = 'agent.capability.';

const TITLE_CASE_LOCALES = ['en', 'ms'] as const;
const TITLE_CASE_EXCLUDED_NAV = new Set(['nav.update_available']);
const PAGE_TITLE_KEYS = new Set([
  'pro.connections_title',
  'keys.title',
  'orch.title',
  'ranking.title',
  'pricing.title',
  'omc.title',
  'sys.title',
  'events.title',
]);
// Dedicated page-title keys that must match their sidebar `nav.*` entry in every locale.
// (`nav.ranking` vs `ranking.title` is intentionally excluded: the sidebar uses the short label
// "Ranking" / "排行" while the page heading uses "Community Ranking" / "社区排行".)
const NAV_PAGE_TITLE_PARITY: ReadonlyArray<readonly [string, string]> = [
  ['nav.api_connections', 'pro.connections_title'],
  ['nav.api_keys', 'keys.title'],
  ['nav.routing', 'orch.title'],
  ['nav.pricing', 'pricing.title'],
  ['nav.omc_settings', 'omc.title'],
  ['nav.system', 'sys.title'],
  ['nav.usage_events', 'events.title'],
];
const TITLE_CASE_MINOR_WORDS = new Set([
  'a', 'an', 'and', 'as', 'at', 'by', 'for', 'from', 'in', 'of', 'on', 'or', 'the', 'to', 'via', 'with',
  'atau', 'dan', 'dari', 'dengan', 'di', 'ke', 'pada', 'untuk', 'yang',
]);
const CANONICAL_TITLE_TOKENS: Readonly<Record<string, string>> = {
  api: 'API',
  cpa: 'CPA',
  github: 'GitHub',
  oauth: 'OAuth',
  omc: 'OMC',
};

const CJK_HALF_WIDTH_PAREN = /[\u3400-\u4dbf\u4e00-\u9fff]\s*\(|\)\s*[\u3400-\u4dbf\u4e00-\u9fff]|\([^)]*[\u3400-\u4dbf\u4e00-\u9fff][^)]*\)/;
// Half-width punctuation in Chinese prose: directly after a CJK character or Chinese closing
// quote/bracket, after a placeholder (preserving contrast ratios like `{floor}:1`), after inline
// Latin/digits immediately before CJK prose or a trailing `?`/`!`, or a key-value colon before a
// placeholder (`UA: {val}`). Literal URLs, JSON/YAML snippets, regexes, numeric lists, and
// space-separated symbol lists (`/ \ : 或`) are unaffected.
const CJK_CHAR = /[\u3400-\u4dbf\u4e00-\u9fff]/;
const CJK_HALF_WIDTH_PUNCTUATION_DIRECT = new RegExp([
  '[\\u3400-\\u4dbf\\u4e00-\\u9fff”」》）][,;:?!]',
  '\\{[A-Za-z0-9_]+\\}(?:[,;?!]|:(?!\\d))',
].join('|'));
const CJK_HALF_WIDTH_PUNCTUATION_IN_PROSE = new RegExp([
  '[A-Za-z0-9][,;?!]\\s*[\\u3400-\\u4dbf\\u4e00-\\u9fff]',
  '[A-Za-z0-9]:\\s*\\{[A-Za-z0-9_]+\\}',
  '[A-Za-z0-9][?!]\\s*$',
].join('|'));
const LITERAL_URL_SPAN = /\b[A-Za-z][A-Za-z0-9+.-]*:\/\/[^\s\u3400-\u4dbf\u4e00-\u9fff，。、；：！？（）“”「」《》"'<>`]+/g;
const LATIN_ABBREV_END = /\b(?:prev|etc|e\.g|i\.e|vs)\.$/i;

export function hasCjkHalfWidthPunctuation(value: string): boolean {
  // Strip literal URL spans (preserving any trailing sentence punctuation) and ICU plural headers
  // (`{n, plural,`) so URL and ICU syntax separators are not mistaken for Chinese prose punctuation.
  const cleaned = value
    .replace(LITERAL_URL_SPAN, (match) => `x${match.match(/[,;?!:]+$/)?.[0] ?? ''}`)
    .replace(/\{[A-Za-z0-9_]+\s*,\s*plural\s*,/g, '{');
  if (CJK_HALF_WIDTH_PUNCTUATION_DIRECT.test(cleaned)) return true;
  return CJK_CHAR.test(cleaned) && CJK_HALF_WIDTH_PUNCTUATION_IN_PROSE.test(cleaned);
}

export function hasCjkHalfWidthParens(value: string): boolean {
  // Ignore mathematical half-open intervals (`[0, 1)`), protocol suffix shorthands (`HTTP(S)`,
  // `SOCKS5(H)`), and inline regex flags (`(?i)`).
  const cleaned = value
    .replace(/\[[^\]]+\)/g, '')
    .replace(/\b[A-Za-z0-9]+\([A-Za-z]\)/g, '')
    .replace(/\(\?[a-zA-Z-]+\)/g, '');
  return CJK_HALF_WIDTH_PAREN.test(cleaned);
}

/** Extracts the plural branches when `trimmed` ends with a balanced `{var, plural, ...}` block. */
function terminalPluralBranches(trimmed: string): Map<string, string> | undefined {
  if (!trimmed.endsWith('}')) return undefined;
  let depth = 0;
  let open = -1;
  for (let i = trimmed.length - 1; i >= 0; i--) {
    if (trimmed[i] === '}') depth++;
    else if (trimmed[i] === '{') {
      depth--;
      if (depth === 0) {
        open = i;
        break;
      }
    }
  }
  if (open < 0) return undefined;
  const body = trimmed.slice(open + 1, trimmed.length - 1);
  const pluralHead = /^\s*([A-Za-z0-9_]+)\s*,\s*plural\s*,/.exec(body);
  if (!pluralHead) return undefined;
  return pluralBranches(body.slice(pluralHead[0].length));
}

export function endsWithSentencePeriod(lang: string, value: string): boolean {
  const trimmed = value.trim();
  const branches = terminalPluralBranches(trimmed);
  if (branches) {
    const nonEmpty = [...branches.values()].filter((branch) => branch.trim().length > 0);
    return nonEmpty.length > 0 && nonEmpty.every((branch) => endsWithSentencePeriod(lang, branch));
  }
  if (lang === 'zh' || lang === 'zh-Hant') return trimmed.endsWith('。');
  if (!trimmed.endsWith('.') || trimmed.endsWith('...')) return false;
  // Treat a bare "No." label as an abbreviation, while allowing sentences ending in the word "No.".
  if (/^no\.$/i.test(trimmed)) return false;
  return !LATIN_ABBREV_END.test(trimmed);
}

function isTitleCase(value: string): boolean {
  const tokens = value
    .replace(/\{[^}]*\}/g, '')
    .split(/[\s/]+/)
    .map((token) => token.replace(/^[^A-Za-z0-9]+|[^A-Za-z0-9]+$/g, ''))
    .filter(Boolean);
  return tokens.every((token, index) => {
    if (!/^[A-Za-z]/.test(token)) return true;
    const lower = token.toLowerCase();
    const canonical = CANONICAL_TITLE_TOKENS[lower];
    if (canonical) return token === canonical;
    if (index > 0 && TITLE_CASE_MINOR_WORDS.has(lower)) return token === lower;
    return /^[A-Z]/.test(token);
  });
}

/**
 * Characters whose Simplified and Traditional forms are never interchangeable, paired in both
 * directions. Kept to the words this console actually uses, so the list stays a list of real
 * mistakes rather than a character-set guess.
 */
const SCRIPT_PAIRS = [
  ['设', '設'], ['凭', '憑'], ['额', '額'], ['网', '網'], ['钥', '鑰'], ['帐', '帳'], ['载', '載'],
  ['数', '數'], ['时', '時'], ['击', '擊'], ['试', '試'], ['访', '訪'], ['认', '認'], ['证', '證'],
  ['输', '輸'], ['缓', '緩'], ['务', '務'], ['员', '員'], ['询', '詢'], ['择', '擇'], ['删', '刪'],
  ['该', '該'], ['处', '處'], ['关', '關'], ['闭', '閉'], ['审', '審'], ['记', '記'], ['层', '層'],
  ['导', '導'], ['与', '與'], ['个', '個'], ['为', '為'], ['从', '從'], ['变', '變'], ['发', '發'],
  ['后', '後'], ['们', '們'], ['这', '這'], ['来', '來'], ['对', '對'], ['开', '開'], ['进', '進'],
  ['条', '條'], ['请', '請'], ['页', '頁'], ['项', '項'], ['备', '備'], ['总', '總'], ['统', '統'],
  ['计', '計'], ['费', '費'], ['价', '價'], ['权', '權'], ['户', '戶'], ['应', '應'], ['态', '態'],
  ['选', '選'], ['类', '類'], ['单', '單'], ['带', '帶'], ['库', '庫'], ['环', '環'], ['转', '轉'],
  ['无', '無'], ['确', '確'], ['仅', '僅'], ['让', '讓'], ['够', '夠'], ['体', '體'], ['现', '現'],
  ['间', '間'], ['问', '問'], ['题', '題'], ['点', '點'], ['线', '線'], ['组', '組'], ['织', '織'],
  ['节', '節'], ['检', '檢'], ['测', '測'], ['验', '驗'], ['据', '據'], ['录', '錄'], ['标', '標'],
  ['识', '識'], ['别', '別'],
] as const;
const SIMPLIFIED_ONLY = SCRIPT_PAIRS.map(([simplified]) => simplified).join('');
const TRADITIONAL_ONLY = SCRIPT_PAIRS.map(([, traditional]) => traditional).join('');


if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const { problems, report } = await checkCatalogs();
  for (const problem of problems) console.error(`${problem.kind.toUpperCase()}: ${problem.message}`);
  if (process.argv.includes('--report')) for (const line of report) console.log(line);
  console.log(problems.length === 0 ? `i18n: ${LANGUAGES.length} languages consistent` : `i18n: ${problems.length} problems`);
  if (problems.length > 0) process.exitCode = 1;
}
