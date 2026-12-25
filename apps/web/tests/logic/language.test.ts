/**
 * The reading language a visit starts in.
 *
 * A deployment pins one with `OMCPA_DEFAULT_LANGUAGE`; a deployment that pins nothing leaves it to
 * the visitor's browser, which is what an upgraded install gets without touching a file. A saved
 * choice still outranks both, and a browser asking for a language the console does not read falls
 * back to the built-in Simplified Chinese.
 */
import assert from 'node:assert/strict';
import { test } from 'vitest';
import {
  DEFAULT_LANG,
  LANGUAGES,
  languageExonym,
  languageDirection,
  type Lang,
  matchBrowserLanguage,
  matchesLanguageQuery,
  resolveInitialLang,
} from '../../src/shared/i18n/language.ts';
import { formatMessage } from '../../src/shared/i18n/format';
import { formatTokens } from '../../src/shared/types/tokenDisplay';
import { parseDirectionPreferences } from '../../src/shared/i18n/directionPreference';

test('Persian prose counts localize while supplied technical values retain their formatting', () => {
  assert.equal(formatMessage('{n, plural, other {# مورد}}', { n: 12 }, 'fa-IR'), '۱۲ مورد');
  assert.equal(formatMessage('{n} ms', { n: 1234 }, 'fa-IR'), '1234 ms');
  assert.doesNotMatch(formatTokens(1234567, 'full'), /[۰-۹]/);
});

test('direction preferences accept only registered languages with explicit LTR or RTL values', () => {
  assert.deepEqual(
    parseDirectionPreferences({ en: 'rtl', zh: 'ltr', fa: 'ltr', ru: 'auto', fr: 'rtl', ms: null }),
    { en: 'rtl', zh: 'ltr', fa: 'ltr' },
  );
  for (const raw of [null, undefined, 'rtl', [], 42]) assert.deepEqual(parseDirectionPreferences(raw), {});
});

test('registered languages declare explicit default directions, with Persian RTL and the fallback LTR', () => {
  for (const language of LANGUAGES) {
    assert.equal(language.dir, language.id === 'fa' ? 'rtl' : 'ltr');
    assert.equal(languageDirection(language.id), language.dir);
  }
  assert.equal(languageDirection(resolveInitialLang(null, undefined, ['und'])), 'ltr');
  assert.equal(languageDirection('unknown' as Lang), 'ltr');
});

test('a saved choice outranks the deployment pin and the browser', () => {
  assert.equal(resolveInitialLang('ms', 'en', ['zh-CN']), 'ms');
});

test('the deployment pin applies when the browser asks for something else', () => {
  assert.equal(resolveInitialLang(null, 'zh-Hant', ['en-US']), 'zh-Hant');
  assert.equal(resolveInitialLang('', 'en', []), 'en');
  assert.equal(resolveInitialLang(null, 'fa', ['en-US']), 'fa');
  assert.equal(resolveInitialLang('fa', 'en', []), 'fa');
});

test('a deployment that pins nothing follows the browser', () => {
  assert.equal(resolveInitialLang(null, undefined, ['en-GB']), 'en');
  assert.equal(resolveInitialLang(null, '', ['ms-MY']), 'ms');
});

test('a browser asking for a language the console does not read reads Simplified Chinese', () => {
  assert.equal(DEFAULT_LANG, 'zh');
  assert.equal(resolveInitialLang(null, undefined, ['ja-JP', 'ko-KR']), 'zh');
  assert.equal(resolveInitialLang(null, undefined, []), 'zh');
});

test('a browser tag is matched by its primary subtag', () => {
  assert.equal(matchBrowserLanguage(['en-GB']), 'en');
  assert.equal(matchBrowserLanguage(['ms-SG']), 'ms');
  assert.equal(matchBrowserLanguage(['vi']), 'vi');
  assert.equal(matchBrowserLanguage(['ru']), 'ru');
  assert.equal(matchBrowserLanguage(['ru-RU']), 'ru');
  assert.equal(matchBrowserLanguage(['fa']), 'fa');
  assert.equal(matchBrowserLanguage(['fa-IR']), 'fa');
  assert.equal(matchBrowserLanguage(['ZH-cn']), 'zh');
  assert.equal(matchBrowserLanguage(['ja-JP', 'en-US']), 'en', 'the order of preference decides');
  assert.equal(matchBrowserLanguage(['ja-JP']), undefined);
});

test('Traditional Chinese is the script and its regions, not the whole zh primary subtag', () => {
  for (const tag of ['zh-Hant', 'zh-Hant-TW', 'zh-TW', 'zh-HK', 'zh-MO']) {
    assert.equal(matchBrowserLanguage([tag]), 'zh-Hant', tag);
  }
  for (const tag of ['zh', 'zh-CN', 'zh-Hans', 'zh-SG']) {
    assert.equal(matchBrowserLanguage([tag]), 'zh', tag);
  }
});

test('languageExonym omits the active language and strips country names from other languages', () => {
  const byId = Object.fromEntries(LANGUAGES.map((entry) => [entry.id, entry]));

  // Active language never prints a redundant subtitle beside its own endonym.
  for (const language of LANGUAGES) {
    assert.equal(languageExonym(language, language.id), undefined);
  }

  // Other languages use region-free names (no country parentheticals).
  assert.equal(languageExonym(byId.zh, 'en'), 'Simplified Chinese');
  assert.equal(languageExonym(byId['zh-Hant'], 'en'), 'Traditional Chinese');
  assert.equal(languageExonym(byId.ms, 'en'), 'Malay');
  assert.equal(languageExonym(byId.vi, 'en'), 'Vietnamese');
  assert.equal(languageExonym(byId.ru, 'en'), 'Russian');
  assert.equal(languageExonym(byId.fa, 'en'), 'Persian');
  assert.equal(languageExonym(byId.en, 'zh'), '英语');
  assert.equal(languageExonym(byId.vi, 'zh'), '越南语');
  assert.equal(languageExonym(byId.ru, 'zh'), '俄语');
  assert.equal(languageExonym(byId.fa, 'zh'), '波斯语');
});

test('matchesLanguageQuery searches endonyms, exonyms, diacritic-free text, ids and codes', () => {
  const byId = Object.fromEntries(LANGUAGES.map((entry) => [entry.id, entry]));

  assert.equal(matchesLanguageQuery(byId.vi, 'tieng viet', 'zh'), true);
  assert.equal(matchesLanguageQuery(byId.vi, '越南', 'zh'), true);
  assert.equal(matchesLanguageQuery(byId.vi, 'vietnamese', 'zh'), true);
  assert.equal(matchesLanguageQuery(byId['zh-Hant'], 'zh-hant', 'en'), true);
  assert.equal(matchesLanguageQuery(byId['zh-Hant'], 'traditional', 'en'), true);
  assert.equal(matchesLanguageQuery(byId.ms, 'malay', 'zh'), true);
  assert.equal(matchesLanguageQuery(byId.ru, 'русский', 'en'), true);
  assert.equal(matchesLanguageQuery(byId.ru, 'russian', 'zh'), true);
  assert.equal(matchesLanguageQuery(byId.fa, 'فارسی', 'en'), true);
  assert.equal(matchesLanguageQuery(byId.fa, 'persian', 'en'), true);
  assert.equal(matchesLanguageQuery(byId.en, 'vi', 'zh'), false);
});
