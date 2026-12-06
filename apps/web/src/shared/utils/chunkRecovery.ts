import { registerTestResetter } from './testReset';

const CHUNK_RELOAD_STORAGE_KEY = 'omc:chunk-reload:v1';
const CHUNK_RELOAD_COOLDOWN_MS = 30_000;
const RESUME_PRELOAD_GRACE_MS = 5_000;
const SUPPRESSED_PRELOAD_MICROTASK_TICKS = 16;

const MODULE_LOAD_FAILURES = [
  /Failed to fetch dynamically imported module/i,
  /error loading dynamically imported module/i,
  /Importing a module script failed/i,
  /Failed to load module script/i,
  /Unable to preload CSS/i,
];

interface PendingReloadState {
  readonly startedAt: number;
  readonly cooldownMs: number;
  readonly readNow: () => number;
}

interface ResumeGraceState {
  readonly resumedAt: number;
  readonly graceMs: number;
  readonly readNow: () => number;
}

let reloadPending: PendingReloadState | null = null;
let lastResumeGrace: ResumeGraceState | null = null;
const suppressedPreloadErrors = new WeakSet<object>();
const activeOptionalPreloads = new Set<Promise<void>>();

registerTestResetter(() => {
  reloadPending = null;
  lastResumeGrace = null;
  activeOptionalPreloads.clear();
});

function drainMicrotasks(ticks: number): Promise<void> {
  let chain = Promise.resolve();
  for (let i = 0; i < ticks; i += 1) {
    chain = chain.then(() => undefined);
  }
  return chain;
}

export function isSuppressedPreloadError(error: unknown): boolean {
  return typeof error === 'object' && error !== null && suppressedPreloadErrors.has(error);
}

export interface OptionalChunkLoaderOptions<T> {
  readonly findChunkUrl?: (pattern: RegExp) => string | null;
  readonly probeChunk?: (url: string) => Promise<boolean>;
  readonly importByUrl?: (url: string) => Promise<T>;
}

function defaultFindChunkUrl(pattern: RegExp): string | null {
  if (typeof document === 'undefined' || typeof window === 'undefined') return null;
  const links = document.head?.querySelectorAll<HTMLLinkElement>('link[href]');
  if (!links) return null;
  const origin = window.location.origin;
  for (let i = links.length - 1; i >= 0; i -= 1) {
    const rawHref = links[i]?.href;
    if (!rawHref) continue;
    try {
      const parsed = new URL(rawHref, origin);
      if (parsed.origin !== origin) continue;
      if (pattern.test(parsed.pathname)) {
        return `${parsed.origin}${parsed.pathname}`;
      }
    } catch {
      // Ignore malformed link href attributes.
    }
  }
  return null;
}

async function defaultProbeChunk(url: string): Promise<boolean> {
  try {
    const response = await fetch(url, { credentials: 'same-origin', cache: 'no-cache' });
    if (!response.ok) return false;
    const contentType = response.headers.get('content-type') ?? '';
    return !contentType || /javascript|ecmascript/i.test(contentType);
  } catch {
    return false;
  }
}

function defaultImportByUrl<T>(url: string): Promise<T> {
  return import(/* @vite-ignore */ url) as Promise<T>;
}

/**
 * Wraps an optional dynamic import so failed prefetches and explicit loads neither trigger a
 * full-page reload nor remain permanently poisoned in the browser's HTML module map when retried
 * in the same document after the asset recovers.
 */
export function createOptionalChunkLoader<T>(
  importModule: () => Promise<T>,
  chunkPattern: RegExp,
  options: OptionalChunkLoaderOptions<NoInfer<T>> = {},
): () => Promise<T> {
  const findChunkUrl = options.findChunkUrl ?? defaultFindChunkUrl;
  const probeChunk = options.probeChunk ?? defaultProbeChunk;
  const importByUrl = options.importByUrl ?? defaultImportByUrl;
  let hasFailedOnce = false;
  let retrySeq = 0;

  return () => {
    if (!hasFailedOnce) {
      return suppressChunkReload(importModule).catch((error: unknown) => {
        if (isModuleLoadFailure(error)) {
          hasFailedOnce = true;
        }
        throw error;
      });
    }

    const chunkUrl = findChunkUrl(chunkPattern);
    if (!chunkUrl) {
      return suppressChunkReload(importModule);
    }

    return suppressChunkReload(async () => {
      const isReachable = await probeChunk(chunkUrl);
      if (!isReachable) {
        throw new TypeError(`Failed to fetch dynamically imported module: ${chunkUrl}`);
      }
      retrySeq += 1;
      return await importByUrl(`${chunkUrl}?retry=${retrySeq}`);
    });
  };
}

/**
 * Runs an optional, locally-recoverable dynamic import without triggering the global
 * `vite:preloadError` full-page reload while preserving Vite's original rejection for the caller.
 */
export function suppressChunkReload<T>(load: () => Promise<T>): Promise<T> {
  let settleBarrier!: () => void;
  const barrier = new Promise<void>((resolve) => {
    settleBarrier = resolve;
  });
  activeOptionalPreloads.add(barrier);

  let settled = false;
  const finish = () => {
    if (settled) return;
    settled = true;
    activeOptionalPreloads.delete(barrier);
    settleBarrier();
  };

  let pending: Promise<T>;
  try {
    pending = load();
  } catch (error: unknown) {
    if (typeof error === 'object' && error !== null) {
      suppressedPreloadErrors.add(error);
    }
    finish();
    throw error;
  }

  return Promise.resolve(pending).then(
    (value) => {
      finish();
      return value;
    },
    (error: unknown) => {
      if (typeof error === 'object' && error !== null) {
        suppressedPreloadErrors.add(error);
      }
      finish();
      throw error;
    },
  );
}

export function isModuleLoadFailure(error: unknown): boolean {
  return error instanceof Error && MODULE_LOAD_FAILURES.some((pattern) => pattern.test(error.message));
}

export function isChunkReloadPending(): boolean {
  if (!reloadPending) return false;
  const elapsed = reloadPending.readNow() - reloadPending.startedAt;
  if (elapsed < 0 || elapsed >= reloadPending.cooldownMs) {
    reloadPending = null;
    return false;
  }
  return true;
}

export function clearChunkReloadPending(): void {
  reloadPending = null;
}

export function getChunkReloadGraceRemainingMs(now?: () => number): number {
  if (lastResumeGrace === null) return 0;
  const currentTime = (now ?? lastResumeGrace.readNow)();
  const elapsed = currentTime - lastResumeGrace.resumedAt;
  if (elapsed < 0 || elapsed >= lastResumeGrace.graceMs) {
    lastResumeGrace = null;
    return 0;
  }
  return lastResumeGrace.graceMs - elapsed;
}

export interface AttemptChunkReloadOptions {
  readonly now?: () => number;
  readonly storage?: Pick<Storage, 'getItem' | 'setItem'> | null;
  readonly reload?: () => void;
  readonly isOnline?: () => boolean;
  readonly isVisible?: () => boolean;
  readonly cooldownMs?: number;
}

export interface InstallChunkLoadRecoveryOptions extends AttemptChunkReloadOptions {
  readonly documentTarget?: Pick<Document, 'visibilityState' | 'addEventListener' | 'removeEventListener'> | null;
  readonly resumeGraceMs?: number;
}

/**
 * Reloads the document once within `cooldownMs` when a stale HTML shell requests a retired chunk.
 * Returns `true` only when a reload is initiated so offline, hidden, or persistently missing chunks
 * fall back to the error screen rather than looping or disrupting a backgrounded tab.
 */
export function attemptChunkReload(options: AttemptChunkReloadOptions = {}): boolean {
  const now = options.now ?? (() => Date.now());
  const cooldownMs = options.cooldownMs ?? CHUNK_RELOAD_COOLDOWN_MS;
  const currentTime = now();

  const isVisible = options.isVisible ?? (() => typeof document === 'undefined' || document.visibilityState === 'visible');
  if (!isVisible()) return false;

  if (getChunkReloadGraceRemainingMs(options.now) > 0) {
    return false;
  }

  if (reloadPending) {
    const elapsed = currentTime - reloadPending.startedAt;
    if (elapsed >= 0 && elapsed < cooldownMs) {
      return true;
    }
    reloadPending = null;
  }

  const isOnline = options.isOnline ?? (() => typeof navigator === 'undefined' || navigator.onLine !== false);
  if (!isOnline()) return false;

  try {
    const storage = options.storage !== undefined
      ? options.storage
      : (typeof window !== 'undefined' ? window.sessionStorage : null);
    if (!storage) return false;

    const raw = storage.getItem(CHUNK_RELOAD_STORAGE_KEY);
    if (raw) {
      const previousTime = Number(raw);
      if (Number.isFinite(previousTime) && currentTime >= previousTime && currentTime - previousTime < cooldownMs) {
        return false;
      }
    }
    storage.setItem(CHUNK_RELOAD_STORAGE_KEY, String(currentTime));
  } catch {
    return false;
  }

  const reload = options.reload ?? (typeof window !== 'undefined' ? () => window.location.reload() : undefined);
  if (!reload) return false;

  reloadPending = { startedAt: currentTime, cooldownMs, readNow: now };
  try {
    reload();
    return true;
  } catch {
    reloadPending = null;
    return false;
  }
}

export function installChunkLoadRecovery(
  target: Pick<Window, 'addEventListener' | 'removeEventListener'> = window,
  options: InstallChunkLoadRecoveryOptions = {},
): () => void {
  const now = options.now ?? (() => Date.now());
  const resumeGraceMs = options.resumeGraceMs ?? RESUME_PRELOAD_GRACE_MS;
  const doc = options.documentTarget !== undefined
    ? options.documentTarget
    : (typeof document !== 'undefined' ? document : null);
  const isVisible = options.isVisible ?? (() => !doc || doc.visibilityState === 'visible');

  let wasHidden = !isVisible();
  let ownedGrace: ResumeGraceState | null = null;

  const setGrace = () => {
    ownedGrace = { resumedAt: now(), graceMs: resumeGraceMs, readNow: now };
    lastResumeGrace = ownedGrace;
  };

  const clearOwnedGrace = () => {
    if (ownedGrace !== null && lastResumeGrace === ownedGrace) {
      lastResumeGrace = null;
    }
    ownedGrace = null;
  };

  const markHidden = () => {
    wasHidden = true;
    clearOwnedGrace();
  };

  const markVisible = () => {
    if (wasHidden) {
      wasHidden = false;
      setGrace();
    }
  };

  const onVisibilityChange = () => {
    if (isVisible()) markVisible();
    else markHidden();
  };

  const onPageHide = () => {
    markHidden();
  };

  const onPageShow = (event: Event) => {
    clearChunkReloadPending();
    if (!isVisible()) {
      markHidden();
      return;
    }
    if ((event as PageTransitionEvent).persisted || wasHidden) {
      wasHidden = false;
      setGrace();
    }
  };

  let disposed = false;

  const onPreloadError = (event: Event) => {
    const payload = (event as Event & { payload?: unknown }).payload;
    if (!isModuleLoadFailure(payload) || isSuppressedPreloadError(payload)) return;
    // Keep the original rejection rather than calling event.preventDefault(), which causes Vite's
    // preload helper to resolve to undefined and mask chunk failures as property-read TypeErrors.
    // Mobile OSes frequently abort in-flight background/resume module fetches as sockets wake up;
    // `attemptChunkReload` enforces both visibility and the post-resume grace window across both
    // `vite:preloadError` and `RouteErrorPage` automatic recovery paths.
    if (activeOptionalPreloads.size === 0) {
      attemptChunkReload({ ...options, isVisible });
      return;
    }
    // An optional locally-recovered import is in flight. Vite dispatches `vite:preloadError`
    // synchronously before rethrowing the exact `payload` Error instance to the caller's import
    // promise. Race settlement of the snapshotted optional loads against a bounded microtask drain
    // so optional failures are attributed by object identity while concurrent required-route
    // failures still recover without waiting on slow optional downloads.
    const snapshot = [...activeOptionalPreloads];
    void Promise.race([
      Promise.all(snapshot),
      drainMicrotasks(SUPPRESSED_PRELOAD_MICROTASK_TICKS),
    ]).then(() => {
      if (disposed || isSuppressedPreloadError(payload)) return;
      attemptChunkReload({ ...options, isVisible });
    });
  };

  target.addEventListener('vite:preloadError', onPreloadError);
  target.addEventListener('pagehide', onPageHide);
  target.addEventListener('pageshow', onPageShow);
  doc?.addEventListener('visibilitychange', onVisibilityChange);

  return () => {
    disposed = true;
    clearOwnedGrace();
    target.removeEventListener('vite:preloadError', onPreloadError);
    target.removeEventListener('pagehide', onPageHide);
    target.removeEventListener('pageshow', onPageShow);
    doc?.removeEventListener('visibilitychange', onVisibilityChange);
  };
}
