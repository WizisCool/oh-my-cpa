import React from 'react';
import type { MarkArtwork as Artwork } from '../../types/brandMark';
import { RemoteImage } from './RemoteImage';

export interface MarkArtworkProps {
  artworks: readonly Artwork[];
  size: number | string;
  fallback: React.ReactNode;
  className?: string;
  style?: React.CSSProperties;
  loading?: 'eager' | 'lazy';
  children?: (artwork: Artwork | undefined, content: React.ReactNode) => React.ReactNode;
}

/** Failed sources belong to one candidate list; republished artwork starts with a clean slate. */
export const MarkArtwork = React.memo(function MarkArtwork({
  artworks,
  size,
  fallback,
  className,
  style,
  loading = 'eager',
  children,
}: MarkArtworkProps) {
  const candidateKey = artworks.length === 0
    ? ''
    : artworks.length === 1
      ? artworks[0].url
      : artworks.map((artwork) => artwork.url).join('\n');
  // Track failures scoped to the current candidateKey so recycled virtual-list rows switch
  // artwork in place without unmounting and remounting the image element. Clearing stored
  // failures on any candidateKey transition ensures A (fails) -> B (succeeds) -> A retries A.
  const [failedState, setFailedState] = React.useState<{ key: string; urls: ReadonlySet<string> } | null>(null);
  if (failedState !== null && failedState.key !== candidateKey) {
    setFailedState(null);
  }
  const failedURLs = failedState !== null && failedState.key === candidateKey ? failedState.urls : null;
  const artwork = failedURLs === null
    ? artworks[0]
    : artworks.find((candidate) => !failedURLs.has(candidate.url));
  const artworkUrl = artwork?.url;
  const handleError = React.useCallback(() => {
    if (!artworkUrl) return;
    setFailedState((prev) => {
      const next = new Set(prev !== null && prev.key === candidateKey ? prev.urls : undefined);
      next.add(artworkUrl);
      return { key: candidateKey, urls: next };
    });
  }, [artworkUrl, candidateKey]);
  const content = artwork ? (
    <RemoteImage
      src={artwork.url}
      size={size}
      isMasked={artwork.isMono}
      className={className}
      style={style}
      loading={loading}
      onError={handleError}
    />
  ) : fallback;
  return children ? <>{children(artwork, content)}</> : <>{content}</>;
});
