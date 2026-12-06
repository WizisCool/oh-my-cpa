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
export const MarkArtwork = React.memo(function MarkArtwork(props: MarkArtworkProps) {
  const { artworks } = props;
  const candidateKey = artworks.length === 0
    ? ''
    : artworks.length === 1
      ? artworks[0].url
      : artworks.map((artwork) => artwork.url).join('\n');
  return <ArtworkCandidates key={candidateKey} {...props} />;
});

function ArtworkCandidates({ artworks, size, fallback, className, style, loading = 'eager', children }: MarkArtworkProps) {
  const [failedURLs, setFailedURLs] = React.useState<ReadonlySet<string> | null>(null);
  const artwork = failedURLs === null
    ? artworks[0]
    : artworks.find((candidate) => !failedURLs.has(candidate.url));
  const content = artwork ? (
    <RemoteImage
      src={artwork.url}
      size={size}
      isMasked={artwork.isMono}
      className={className}
      style={style}
      loading={loading}
      onError={() => setFailedURLs((failed) => {
        const next = new Set(failed ?? undefined);
        next.add(artwork.url);
        return next;
      })}
    />
  ) : fallback;
  return children ? <>{children(artwork, content)}</> : <>{content}</>;
}
