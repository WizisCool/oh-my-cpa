import React from 'react';
import { brandDrawing, brandMarkPaths } from '../../shared/assets/brand/markup';
import { useI18n } from '../../shared/i18n';
import ecpaMarkSrc from './ecpa-mark.webp';
import styles from './RankingPage.module.css';

interface ClientMarkProps {
  size: number;
}

/**
 * A management panel that reports to the ranking: its product name, and its mark on a square canvas
 * of `size` inside a tile every panel shares. Marks are framed by weight, as on an icon grid: an open
 * or irregular drawing spans the canvas, and a solid square one sits on the inner keyline
 * (`SQUARE_KEYLINE_INSET`), so marks of any style read at one size.
 */
export interface RankingClientIdentity {
  name: string;
  Mark: React.FC<ClientMarkProps>;
}

// The inner keyline, as whole pixels off each side: an even step keeps the mark on the tile's pixel
// grid, where a fractional margin would leave it half a pixel off centre on a 1x screen.
const SQUARE_KEYLINE_INSET = 1;

const OMC_MARK_DRAWING = brandDrawing('mark');
const OMC_MARK_PATHS = brandMarkPaths();

/**
 * Draws the OMC brand mark directly against theme CSS tokens so dense leaderboard rows avoid
 * per-row theme context subscriptions, template string substitution, and duplicate SVG ids.
 */
const OmcMark: React.FC<ClientMarkProps> = React.memo(({ size }) => {
  const height = size - 2 * SQUARE_KEYLINE_INSET;
  const width = Math.round((height * OMC_MARK_DRAWING.width) / OMC_MARK_DRAWING.height);
  return (
    <svg
      viewBox={OMC_MARK_DRAWING.viewBox}
      width={width}
      height={height}
      role="presentation"
      aria-hidden="true"
      focusable="false"
    >
      <path fill="var(--fg)" d={OMC_MARK_PATHS.ink} />
      <path fill="var(--accent)" d={OMC_MARK_PATHS.accent} />
    </svg>
  );
});

/**
 * The card fan from CPA Usage Keeper's logo, without its wordmark, cropped to a square.
 * Source: https://github.com/Willxup/cpa-usage-keeper (assets/keeper-logo-light.svg).
 * MIT License, Copyright (c) 2026 Will.
 */
const KeeperMark: React.FC<ClientMarkProps> = React.memo(({ size }) => (
  <svg viewBox="13.5 -3.2 168 168" width={size} height={size} aria-hidden="true" focusable="false">
    <g transform="translate(12 20)">
      <rect x="12" y="52" width="52" height="60" rx="10" fill="#2563eb" fillOpacity=".9" transform="rotate(-38 38 82)" />
      <rect x="29" y="27" width="48" height="64" rx="10" fill="#06b6d4" fillOpacity=".82" transform="rotate(-13 53 59)" />
      <rect x="61" y="8" width="50" height="68" rx="10" fill="#10b981" fillOpacity=".78" transform="rotate(24 86 42)" />
      <rect x="96" y="26" width="48" height="64" rx="10" fill="#fbbf24" fillOpacity=".82" transform="rotate(41 120 58)" />
      <rect x="116" y="51" width="47" height="61" rx="10" fill="#fb5a5a" fillOpacity=".82" transform="rotate(15 139.5 81.5)" />
      <rect x="94" y="70" width="58" height="40" rx="10" fill="#db2777" fillOpacity=".82" transform="rotate(2 123 90)" />
    </g>
  </svg>
));

/**
 * EasyCLIProxyAPI's square app icon, downsampled to 64x64 WebP.
 * Source: https://github.com/router-for-me/EasyCLIProxyAPI (src-tauri/icons/icon.png).
 * MIT License, Copyright (c) 2026 Router-For.ME.
 */
const EcpaMark: React.FC<ClientMarkProps> = React.memo(({ size }) => {
  const inset = size - 2 * SQUARE_KEYLINE_INSET;
  return (
    <img
      src={ecpaMarkSrc}
      alt=""
      width={inset}
      height={inset}
      style={{ width: inset, height: inset }}
      loading="lazy"
      decoding="async"
      aria-hidden="true"
      draggable={false}
      className={styles['client-mark-img']}
    />
  );
});

const ECPA_CLIENT: RankingClientIdentity = { name: 'EasyCLIProxyAPI', Mark: EcpaMark };

/**
 * The panels the console knows, keyed by the public slug each sends as `reporting_client`. A new
 * panel is one entry here, mark included; a slug missing from this table is not shown.
 */
const RANKING_CLIENTS: Readonly<Record<string, RankingClientIdentity>> = {
  'oh-my-cpa': { name: 'Oh-My-CPA', Mark: OmcMark },
  keeper: { name: 'Keeper', Mark: KeeperMark },
  'easy-cliproxyapi': ECPA_CLIENT,
  ecpa: ECPA_CLIENT,
};

export function resolveRankingClient(slug: string): RankingClientIdentity | undefined {
  return Object.prototype.hasOwnProperty.call(RANKING_CLIENTS, slug) ? RANKING_CLIENTS[slug] : undefined;
}

// The artwork inside a 20px tile, the height of the tag that can sit beside it.
const MARK_SIZE = 14;

/**
 * The known panels a seat reports through, in the service's order, each as its mark in a tile. A
 * mark is a focus stop so its name reads from the keyboard as from the pointer.
 */
export const RankingClientList: React.FC<{ slugs?: readonly string[]; className?: string }> = React.memo(({ slugs, className }) => {
  const { t } = useI18n();
  if (!slugs || slugs.length === 0) return null;
  let clients: Array<{ slug: string; name: string; Mark: React.FC<ClientMarkProps> }>;
  if (slugs.length === 1) {
    const first = resolveRankingClient(slugs[0]!);
    if (!first) return null;
    clients = [{ slug: slugs[0]!, ...first }];
  } else {
    const seen = new Set<RankingClientIdentity>();
    clients = [];
    for (let i = 0; i < slugs.length; i += 1) {
      const slug = slugs[i]!;
      const client = resolveRankingClient(slug);
      if (!client || seen.has(client)) continue;
      seen.add(client);
      clients.push({ slug, ...client });
    }
    if (clients.length === 0) return null;
  }
  return (
    <span
      role="list"
      aria-label={t('ranking.table.clients_label')}
      className={className ? `${styles['clients']} ${className}` : styles['clients']}
      data-testid="ranking-row-clients"
    >
      {clients.map(({ slug, name, Mark }) => {
        const tip = t('ranking.table.client_reported', { client: name });
        return (
          <span key={slug} role="listitem" className={styles['client-tile']}>
            <span
              role="img"
              aria-label={tip}
              data-tip={tip}
              tabIndex={0}
              className={styles['client-mark']}
            >
              <Mark size={MARK_SIZE} />
            </span>
          </span>
        );
      })}
    </span>
  );
});
