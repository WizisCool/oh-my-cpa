import React from 'react';
import type { Catalog, TFunc } from './catalog';
import { formatMessage } from './format';
import { DEFAULT_LANG, languageDirection, languageLocale, resolveInitialLang, type Lang } from './language';
import { CATALOGS } from './resources';
import { getAppConfig } from '../types/config';
import { readDirectionPreferences, storeDirectionPreferences, type InterfaceDirection } from './directionPreference';
import { registerTestResetter } from '../utils/testReset';

export {
  LANGUAGES,
  languageLocale,
  languageDirection,
  languageExonym,
  matchesLanguageQuery,
  isChineseLanguage,
} from './language';
export type { Lang, LanguageOption } from './language';
export type { MessageKey, MessageVars, TFunc } from './catalog';
export { hasMessage, messageKey, translateOr, prefixedKey } from './catalog';

const loadedCatalogs = new Map<Lang, Catalog>();
const catalogPromises = new Map<Lang, Promise<Catalog>>();

registerTestResetter(() => {
  loadedCatalogs.clear();
  catalogPromises.clear();
});

function bundledCatalog(lang: Lang): Catalog | undefined {
  const entry = CATALOGS[lang];
  return typeof entry === 'function' ? loadedCatalogs.get(lang) : entry;
}

function loadCatalog(lang: Lang): Promise<Catalog> {
  const ready = bundledCatalog(lang);
  if (ready) return Promise.resolve(ready);
  const existing = catalogPromises.get(lang);
  if (existing) return existing;
  const loader = CATALOGS[lang] as () => Promise<Catalog>;
  const pending = loader().then(
    (catalog) => {
      loadedCatalogs.set(lang, catalog);
      catalogPromises.delete(lang);
      return catalog;
    },
    (error: unknown) => {
      // A failed load is not cached, so the failure a later attempt meets is the fetch's rather than
      // this map's: the browser refuses to re-fetch a module whose import already failed in a
      // document, which is why the recovery below is a reload and not a second click. Holding the
      // rejection here anyway would leave the loader permanently disagreeing with itself.
      catalogPromises.delete(lang);
      throw error;
    },
  );
  catalogPromises.set(lang, pending);
  return pending;
}

/**
 * The translator for a language whose catalog is available. Every catalog is complete by type,
 * so there is no per-key fallback to another language: a reader never meets a sentence in a
 * language they did not choose.
 */
export function makeT(lang: Lang): TFunc {
  const catalog = bundledCatalog(lang) ?? (CATALOGS[DEFAULT_LANG] as Catalog);
  const lookup = catalog as Readonly<Record<string, string | undefined>>;
  const locale = languageLocale(lang);
  // An id the catalog does not define renders as itself: a miss stays visible in the console rather
  // than printing an empty gap, which is how every catalogue miss has read so far. The own-property
  // test is what makes that true of every string a caller can pass: a plain property read would
  // answer `toString` with a function, and filling placeholders into a function throws.
  return (key, vars) => formatMessage(
    Object.prototype.hasOwnProperty.call(lookup, key) ? lookup[key] ?? key : key,
    vars,
    locale,
  );
}

/** The translator of a language other than the one being read, once its catalog has arrived. */
export async function loadTranslator(lang: Lang): Promise<TFunc> {
  await loadCatalog(lang);
  return makeT(lang);
}

function isDeferredLanguage(lang: Lang): boolean {
  return typeof CATALOGS[lang] === 'function';
}

const LANG_KEY = 'omc-lang';

/**
 * The reading language the console falls back to when the preferred one cannot be fetched.
 *
 * It is the language bundled with the entry, so a console whose preferred catalog never
 * arrives still lands somewhere deliberate instead of nowhere.
 */
const FALLBACK_LANG: Lang = DEFAULT_LANG;

function readStoredLang(): unknown {
  try {
    return window.localStorage.getItem(LANG_KEY);
  } catch {
    // Storage can be blocked by the browser or a sandboxed frame. The console
    // still has to render a language it has.
    return undefined;
  }
}

function readBrowserLanguages(): readonly string[] {
  if (typeof navigator === 'undefined') return [];
  // `languages` is the reader's own order of preference. A browser that reports neither list is
  // rare, and a console that throws while resolving its language paints nothing at all, so both
  // reads are guarded.
  const preferred = navigator.languages;
  if (preferred && preferred.length > 0) return preferred;
  return navigator.language ? [navigator.language] : [];
}

function readInitialLang(): Lang {
  if (typeof window === 'undefined') return DEFAULT_LANG;
  // The deployment's pin is read from the page the server rendered, so it applies to the sign-in
  // page too - a visitor who cannot sign in yet has made no request of their own.
  return resolveInitialLang(readStoredLang(), getAppConfig().defaultLanguage, readBrowserLanguages());
}

interface I18nContextValue {
  lang: Lang;
  setLang: (lang: Lang) => void;
  direction: InterfaceDirection;
  /** An explicit choice for the rendered language; undefined restores its registered default. */
  setDirection: (direction: InterfaceDirection | undefined) => void;
  t: TFunc;
}

const I18nContext = React.createContext<I18nContextValue>({
  lang: DEFAULT_LANG,
  setLang: () => undefined,
  direction: languageDirection(DEFAULT_LANG),
  setDirection: () => undefined,
  t: makeT(DEFAULT_LANG),
});

export const I18nProvider: React.FC<{ children: React.ReactNode }> = ({ children }) => {
  const [directionPreferences, setDirectionPreferences] = React.useState(readDirectionPreferences);
  const [initialLang] = React.useState<Lang>(readInitialLang);
  // Two languages, because what the console should read and what it can print are not the same
  // thing while a catalog is on its way. `requestedLang` is the language resolved for this visit -
  // the reader's own choice or the deployment's default; `lang` is what is rendered, and it is
  // `null` only until that catalog arrives - so the first paint is never a language no preference
  // named.
  const [requestedLang, setRequestedLang] = React.useState<Lang>(initialLang);
  const [lang, setLangState] = React.useState<Lang | null>(() => (isDeferredLanguage(initialLang) ? null : initialLang));
  // Whether the reader picked a language themselves. Only their own choice is stored: a deployment
  // that later changes its default has to reach everyone who never chose one, and a default stored
  // on a first visit would keep serving that browser the default it had at the time.
  const [isReaderChoice, setIsReaderChoice] = React.useState(false);
  const languageRequest = React.useRef(0);

  React.useEffect(() => {
    if (!isDeferredLanguage(initialLang)) return;
    let cancelled = false;
    loadCatalog(initialLang).then(
      () => {
        if (!cancelled && languageRequest.current === 0) setLangState(initialLang);
      },
      () => {
        // A preferred catalog whose chunk cannot be fetched - a tab older than the deployment serving
        // it is the usual reason - leaves the console in the built-in reading language rather than
        // blank.
        // That is the whole point: a blank page is a console with nothing on it to act from, and the
        // settings page is where a reader picks a language that is still there. Any stored preference
        // is left alone, so the next load returns them to the language they chose.
        if (!cancelled && languageRequest.current === 0) setLangState(FALLBACK_LANG);
      },
    );
    return () => {
      cancelled = true;
    };
  }, [initialLang]);

  const setLang = React.useCallback((next: Lang) => {
    // Asking for a language is what makes a preference worth storing, whether or not its catalog
    // is already here.
    setIsReaderChoice(true);
    // Every switch invalidates an in-flight one, deferred or not, so a catalog that lands late cannot
    // take the console back to a language the reader has already left.
    const request = languageRequest.current + 1;
    languageRequest.current = request;
    setRequestedLang(next);
    if (!isDeferredLanguage(next)) {
      setLangState(next);
      return;
    }
    // A switch to a language whose catalog has not arrived keeps the current reading until it does. A
    // fetch that fails leaves the console where it was and stores nothing: the browser will not
    // re-fetch the module in this document (see `loadCatalog`), so the language arrives on the next
    // load - which is the reload a tab this stale needs anyway - and never as an unhandled rejection.
    loadCatalog(next).then(
      () => {
        if (languageRequest.current === request) setLangState(next);
      },
      () => undefined,
    );
  }, []);

  const activeLang = lang ?? FALLBACK_LANG;
  const direction = directionPreferences[activeLang] ?? languageDirection(activeLang);
  const directionPreferencesRef = React.useRef(directionPreferences);
  directionPreferencesRef.current = directionPreferences;
  const setDirection = React.useCallback((next: InterfaceDirection | undefined) => {
    const preferences = { ...directionPreferencesRef.current };
    if (next === undefined) delete preferences[activeLang];
    else preferences[activeLang] = next;
    directionPreferencesRef.current = preferences;
    setDirectionPreferences(preferences);
    storeDirectionPreferences(preferences);
  }, [activeLang]);

  // A layout effect, not a passive one: the document's own language is what a screen reader picks
  // its voice from, and it has to be right on the first painted frame rather than one frame later.
  React.useLayoutEffect(() => {
    if (lang === null) return;
    // The document's own language is what is *rendered* - a fallback is still what a screen reader
    // has to read - while only the reader's own choice is stored. Writing what the deployment pinned
    // would pin this browser too, on the day of its first visit, and writing a fallback would
    // replace the preference the next successful load is meant to restore.
    document.documentElement.lang = languageLocale(lang);
    document.documentElement.dir = direction;
    if (!isReaderChoice || lang !== requestedLang) return;
    try {
      window.localStorage.setItem(LANG_KEY, lang);
    } catch {
      // A blocked storage backend must not break a language switch.
    }
  }, [isReaderChoice, lang, requestedLang, direction]);

  const value = React.useMemo<I18nContextValue>(
    () => ({
      lang: activeLang,
      setLang,
      direction,
      setDirection,
      t: makeT(activeLang),
    }),
    [activeLang, setLang, direction, setDirection],
  );

  return lang === null ? null : <I18nContext.Provider value={value}>{children}</I18nContext.Provider>;
};

export function useI18n(): I18nContextValue {
  return React.useContext(I18nContext);
}

export function useT(): TFunc {
  return React.useContext(I18nContext).t;
}
