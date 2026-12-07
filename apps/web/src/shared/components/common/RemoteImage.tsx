import React from 'react';
import { Placeholder } from './Placeholder';
import styles from './RemoteImage.module.css';

export interface RemoteImageProps {
  /** The artwork's source. Inline bytes are already here, so they are not held behind a placeholder. */
  src: string;
  /** The box the mark occupies; the placeholder fills it, so the row does not move when the mark lands. */
  size: number | string;
  /** Draws the source as an isolated mask in the current text colour rather than as its own image. */
  isMasked?: boolean;
  className?: string;
  style?: React.CSSProperties;
  loading?: 'eager' | 'lazy';
  /** The source cannot be drawn, so the caller can offer the next candidate or its fallback. */
  onError?: () => void;
}

/**
 * A mark the browser fetches by URL: a publisher's logo, catalog artwork or an uploaded icon.
 *
 * Its bytes arrive after the row that names it, so the mark's box is held by the console's
 * first-load placeholder rather than standing empty. Artwork already in the browser's cache never
 * shows it, and an inline source has nothing to wait for. The box is the mark's layout slot, which
 * is why the caller's `className` and `style` land on it: a mark is never the thing that shrinks
 * or drifts while the row it belongs to settles around it.
 *
 * Source switches update the frame in place rather than unmounting and remounting so recycled
 * virtual-list rows swap icons without tearing down DOM nodes or re-running layout effects.
 */
export const RemoteImage = React.memo(function RemoteImage({
  src,
  size,
  isMasked = false,
  className,
  style,
  loading = 'eager',
  onError,
}: RemoteImageProps) {
  const isFetched = !isInline(src);
  const [readiness, setReadiness] = React.useState<{
    src: string;
    wasSettled: boolean;
    isReady: boolean;
  }>(() => {
    const initialSettled = !isFetched || settledSources.has(src);
    return { src, wasSettled: initialSettled, isReady: initialSettled };
  });
  if (readiness.src !== src) {
    const nextSettled = !isFetched || settledSources.has(src);
    setReadiness({ src, wasSettled: nextSettled, isReady: nextSettled });
  }
  const wasSettledOnEntry = readiness.src === src
    ? readiness.wasSettled
    : !isFetched || settledSources.has(src);
  const isReady = readiness.src === src ? readiness.isReady : wasSettledOnEntry;
  const markReady = React.useCallback((targetSrc: string) => {
    setReadiness((prev) => (prev.src === targetSrc && !prev.isReady ? { ...prev, isReady: true } : prev));
  }, []);
  const image = React.useRef<HTMLImageElement>(null);
  // Publish the committed `(src, onError)` pair after commit so a discarded render never mutates
  // a ref and an in-flight probe for an older `src` can never invoke a newer source's `onError`,
  // including between layout commit and passive-effect cleanup.
  const committedErrorRef = React.useRef<{ src: string; onError: (() => void) | undefined }>({
    src,
    onError,
  });
  React.useLayoutEffect(() => {
    committedErrorRef.current = { src, onError };
  }, [src, onError]);
  const reportErrorFor = React.useCallback((targetSrc: string) => {
    if (committedErrorRef.current.src !== targetSrc) return;
    committedErrorRef.current.onError?.();
  }, []);

  // A cached source is complete before the first paint, so it is drawn without ever showing the
  // placeholder. Once proven ready in this session, recycled virtual-list rows render it in a
  // single pass without mounting a placeholder or touching DOM image properties in a layout effect.
  React.useLayoutEffect(() => {
    if (isMasked || wasSettledOnEntry) return undefined;
    const mark = image.current;
    if (!mark?.complete) return undefined;
    markReady(src);
    if (mark.naturalWidth > 0) {
      rememberSettledSource(src);
      return undefined;
    }
    let isCurrent = true;
    mark.decode().then(
      () => {
        if (isCurrent) rememberSettledSource(src);
      },
      () => {
        settledSources.delete(src);
        if (isCurrent) reportErrorFor(src);
      },
    );
    return () => {
      isCurrent = false;
    };
  }, [src, isMasked, wasSettledOnEntry, markReady, reportErrorFor]);

  // First-time masked marks probe synchronously before paint so cached images skip the skeleton.
  React.useLayoutEffect(() => {
    if (!isMasked || !isFetched || wasSettledOnEntry) return undefined;
    return subscribeMaskedProbe(
      src,
      () => markReady(src),
      () => {
        markReady(src);
        reportErrorFor(src);
      },
    );
  }, [src, isFetched, isMasked, wasSettledOnEntry, markReady, reportErrorFor]);

  // Previously settled fetched masked marks are already visible; re-verify asynchronously after
  // paint (coalesced per URL via `activeMaskedProbes`) so mid-session cache evictions or failed
  // reloads still reach `onError` and select fallback artwork for both remote and bundled icons.
  const shouldReverifyMasked = isMasked && isFetched && wasSettledOnEntry;
  React.useEffect(() => {
    if (!shouldReverifyMasked) return undefined;
    return subscribeMaskedProbe(
      src,
      () => markReady(src),
      () => {
        markReady(src);
        reportErrorFor(src);
      },
    );
  }, [src, shouldReverifyMasked, markReady, reportErrorFor]);

  const reveal = React.useCallback(() => {
    rememberSettledSource(src);
    markReady(src);
  }, [src, markReady]);

  const handleImgError = React.useCallback(() => {
    settledSources.delete(src);
    markReady(src);
    reportErrorFor(src);
  }, [src, markReady, reportErrorFor]);

  return (
    <span
      className={[styles.frame, className].filter(Boolean).join(' ')}
      style={{ width: size, height: size, ...style }}
      data-remote-image={isReady ? 'loaded' : 'loading'}
    >
      {!isReady && <Placeholder width="100%" height="100%" className={styles.skeleton} />}
      {isMasked ? (
        <span
          aria-hidden="true"
          className={styles.mark}
          style={{
            backgroundColor: style?.color ?? 'var(--fg)',
            mask: `url("${src}") center / contain no-repeat`,
            WebkitMask: `url("${src}") center / contain no-repeat`,
          }}
        />
      ) : (
        <img
          ref={image}
          className={styles.mark}
          src={src}
          alt=""
          width={typeof size === 'number' ? size : undefined}
          height={typeof size === 'number' ? size : undefined}
          loading={loading}
          decoding="async"
          // A publisher learns nothing about the console's address from artwork it was asked to serve.
          referrerPolicy="no-referrer"
          onLoad={reveal}
          onError={handleImgError}
        />
      )}
    </span>
  );
});

const MAX_SETTLED_SOURCES = 512;
const settledSources = new Set<string>();

interface ActiveMaskedProbe {
  probe: HTMLImageElement;
  onSuccess: Set<() => void>;
  onFailure: Set<() => void>;
}

// Coalesce concurrent masked probes for identical URLs so a scrolling list mounting 20 rows
// with the same icon creates one Image probe instead of 20. Once settled, the entry leaves the
// map so a later mount still re-probes and detects mid-session failures.
const activeMaskedProbes = new Map<string, ActiveMaskedProbe>();

function subscribeMaskedProbe(src: string, onSuccess: () => void, onFailure: () => void): () => void {
  let entry = activeMaskedProbes.get(src);
  if (!entry) {
    const probe = new Image();
    // The probe speaks for the same rule as the drawn mark: no console address reaches a source
    // that was merely asked to render.
    probe.referrerPolicy = 'no-referrer';
    const created: ActiveMaskedProbe = {
      probe,
      onSuccess: new Set(),
      onFailure: new Set(),
    };
    const finishSuccess = () => {
      activeMaskedProbes.delete(src);
      rememberSettledSource(src);
      for (const listener of [...created.onSuccess]) listener();
    };
    const finishFailure = () => {
      activeMaskedProbes.delete(src);
      settledSources.delete(src);
      for (const listener of [...created.onFailure]) listener();
    };
    created.onSuccess.add(onSuccess);
    created.onFailure.add(onFailure);
    activeMaskedProbes.set(src, created);
    probe.onload = finishSuccess;
    probe.onerror = finishFailure;
    probe.src = src;
    if (probe.complete && probe.naturalWidth > 0) {
      finishSuccess();
    }
    entry = created;
  } else {
    entry.onSuccess.add(onSuccess);
    entry.onFailure.add(onFailure);
  }
  const current = entry;
  return () => {
    current.onSuccess.delete(onSuccess);
    current.onFailure.delete(onFailure);
    if (current.onSuccess.size === 0 && current.onFailure.size === 0 && activeMaskedProbes.get(src) === current) {
      current.probe.onload = null;
      current.probe.onerror = null;
      activeMaskedProbes.delete(src);
    }
  };
}

/** Clears session-cached mark URLs so non-isolated test runs start from a clean slate. */
export function resetSettledRemoteSources(): void {
  settledSources.clear();
  for (const entry of activeMaskedProbes.values()) {
    entry.probe.onload = null;
    entry.probe.onerror = null;
  }
  activeMaskedProbes.clear();
}

function rememberSettledSource(src: string): void {
  if (settledSources.has(src)) return;
  if (settledSources.size >= MAX_SETTLED_SOURCES) {
    const oldest = settledSources.values().next().value;
    if (oldest !== undefined) settledSources.delete(oldest);
  }
  settledSources.add(src);
}

/** Inline bytes (`data:`, `blob:`) are read from memory rather than fetched over a link. */
function isInline(src: string): boolean {
  return /^(?:data|blob):/i.test(src);
}
