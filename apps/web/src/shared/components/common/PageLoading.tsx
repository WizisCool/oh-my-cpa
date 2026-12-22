import React, { type ReactNode } from 'react';
import { QueryClientContext } from '@tanstack/react-query';
import { cn } from '@/shared/lib/utils';
import { useProgressTask } from '../../hooks/useProgressTask';
import { useIsRouteCommittedActive } from '../../performance/routeContract';
import { resolveOAuthSkeletonLayout, type OAuthWorkspaceLayout } from '../../types/oauth';
import {
  CodeLinesPlaceholder,
  LogLinesPlaceholder,
  ParagraphPlaceholder,
  TablePlaceholder,
} from './ContentPlaceholder';
import { ListPlaceholder, LoadingRegion, PageHeadPlaceholder, Placeholder } from './Placeholder';
import { Panel } from './Panel';
import { ThreadPlaceholder } from '../workspace/ThreadPlaceholder';
import { DashboardSkeleton } from '../../../features/dashboard/components/DashboardSkeleton';

/**
 * Every layout archetype a console route can declare in `ROUTE_DESCRIPTORS` (`routePreload.ts`).
 *
 * Adding a new page normally requires only picking the archetype that matches its structure.
 * Adding a new custom archetype requires one renderer entry in `PAGE_SKELETON_REGISTRY` below;
 * `ShellLoading`, `AppLayout`'s `RouteLoading`, and `PageSkeleton` all resolve from that single map.
 */
export type RouteLoadingBody =
  | 'dashboard'
  | 'insights'
  | 'trends'
  | 'ranking'
  | 'workspace'
  | 'catalog'
  | 'directory'
  | 'fleet'
  | 'routing'
  | 'table'
  | 'requests'
  | 'logs'
  | 'workbench'
  | 'settings'
  | 'system'
  | 'plugins'
  | 'plugins-store'
  | 'plugins-settings'
  | 'frame'
  | 'authorize'
  | 'list';

/** Backwards-compatible alias for non-dashboard route bodies. */
export type PageBody = Exclude<RouteLoadingBody, 'dashboard'>;

/** Optional route `handle` overriding the registry's `loadingBody`. */
export interface RouteLoadingHandle {
  loading: RouteLoadingBody;
}

const SETTING_PANEL_ROWS = [
  [
    { label: 112, desc: '56%', controlWidth: 40, controlHeight: 22 },
    { label: 136, desc: '68%', controlWidth: 132, controlHeight: 32 },
    { label: 96, desc: '48%', controlWidth: 168, controlHeight: 32 },
  ],
  [
    { label: 124, desc: '62%', controlWidth: 192, controlHeight: 32 },
    { label: 104, desc: '44%', controlWidth: 40, controlHeight: 22 },
  ],
] as const;

/** Four-tile (or N-tile) metric/filter strip matching `StatTiles`. */
export function StatTilesPlaceholder({
  count = 4,
  withDelta = false,
  row = 0,
  className,
}: {
  count?: number;
  withDelta?: boolean;
  row?: number;
  className?: string;
}) {
  return (
    <div
      className={cn('placeholder-stat-tiles', className)}
      style={{ '--placeholder-tile-count': count } as React.CSSProperties}
      aria-hidden="true"
    >
      {Array.from({ length: count }, (_, index) => (
        <div key={index} className="placeholder-stat-tile">
          <Placeholder width="54%" row={row + index} className="placeholder-line is-meta" />
          <Placeholder width={withDelta ? '66%' : 42} height={24} row={row + index} />
          {withDelta && <Placeholder width="38%" row={row + index + 1} className="placeholder-line is-meta" />}
        </div>
      ))}
    </div>
  );
}

/** Search + optional filter pills + optional trailing summary matching `Toolbar`. */
export function ToolbarPlaceholder({
  chips = 0,
  hasFilter = true,
  hasTrailingSummary = false,
  row = 0,
  className,
}: {
  chips?: number;
  hasFilter?: boolean;
  hasTrailingSummary?: boolean;
  row?: number;
  className?: string;
}) {
  return (
    <div
      className={cn('placeholder-toolbar placeholder-wave', className)}
      style={{ '--placeholder-row': row } as React.CSSProperties}
      aria-hidden="true"
    >
      <Placeholder width={236} height={32} row={row} className="is-control placeholder-toolbar-search" />
      {hasFilter && (
        <Placeholder width={116} height={32} row={row} className="is-control placeholder-toolbar-filter" />
      )}
      {chips > 0 && (
        <div className="placeholder-toolbar-chips">
          {Array.from({ length: chips }, (_, index) => (
            <Placeholder
              key={index}
              width={56 + (index % 3) * 16}
              height={28}
              row={row}
              className="is-control"
            />
          ))}
        </div>
      )}
      {hasTrailingSummary && (
        <Placeholder width={144} row={row} className="placeholder-line is-meta placeholder-toolbar-trailing" />
      )}
    </div>
  );
}

const CARD_TITLE_WIDTHS = ['58%', '68%', '52%', '74%', '62%', '66%'] as const;
const CARD_META_WIDTHS = ['44%', '54%', '38%', '48%', '58%', '42%'] as const;

/** Responsive grid of cards matching `EntityCard` or `ModelSquarePage`'s `.model-row` cards. */
export function CardsPlaceholder({
  count = 6,
  variant = 'entity',
  row = 0,
  className,
}: {
  count?: number;
  variant?: 'entity' | 'model';
  row?: number;
  className?: string;
}) {
  return (
    <div className={cn('placeholder-cards', variant === 'model' && 'is-model-cards', className)} aria-hidden="true">
      {Array.from({ length: count }, (_, index) => {
        const cardRow = row + Math.floor(index / 2);
        const waveStyle = { '--placeholder-row': cardRow } as React.CSSProperties;
        if (variant === 'model') {
          return (
            <div key={index} className="placeholder-card is-model">
              <div className="placeholder-card-head placeholder-wave" style={waveStyle}>
                <div className="placeholder-card-identity">
                  <Placeholder width={CARD_TITLE_WIDTHS[index % CARD_TITLE_WIDTHS.length]} row={cardRow} className="placeholder-line" />
                  <Placeholder width={CARD_META_WIDTHS[index % CARD_META_WIDTHS.length]} row={cardRow} className="placeholder-line is-meta" />
                </div>
                <Placeholder width={20} height={20} row={cardRow} className="is-control" />
              </div>
              <div className="placeholder-card-foot placeholder-wave" style={waveStyle}>
                <Placeholder width={72} row={cardRow + 1} className="placeholder-line is-meta" />
                <div className="placeholder-card-marks">
                  <Placeholder width={16} height={16} row={cardRow + 1} className="is-circle" />
                  <Placeholder width={16} height={16} row={cardRow + 1} className="is-circle" />
                </div>
              </div>
            </div>
          );
        }
        return (
          <div key={index} className="placeholder-card">
            <div className="placeholder-card-head placeholder-wave" style={waveStyle}>
              <Placeholder width={32} height={32} row={cardRow} className="is-control" />
              <div className="placeholder-card-identity">
                <Placeholder width={CARD_TITLE_WIDTHS[index % CARD_TITLE_WIDTHS.length]} row={cardRow} className="placeholder-line" />
                <Placeholder width={CARD_META_WIDTHS[index % CARD_META_WIDTHS.length]} row={cardRow} className="placeholder-line is-meta" />
              </div>
              <Placeholder width={24} height={24} row={cardRow} className="is-control" />
            </div>
            <div className="placeholder-card-body placeholder-wave" style={waveStyle}>
              <Placeholder width="92%" row={cardRow + 1} className="placeholder-line is-meta" />
              <Placeholder width="68%" row={cardRow + 1} className="placeholder-line is-meta" />
            </div>
            <div className="placeholder-card-foot placeholder-wave" style={waveStyle}>
              <Placeholder width={56} height={20} row={cardRow + 2} />
              <Placeholder width={36} height={20} row={cardRow + 2} className="is-pill" />
            </div>
          </div>
        );
      })}
    </div>
  );
}

/** Lightweight chart silhouette placeholder (trend curve, sankey flow, or activity rhythm). */
export function ChartLinesPlaceholder({
  height = 280,
  kind = 'trend',
  row = 0,
}: {
  height?: number;
  kind?: 'trend' | 'flow' | 'rhythm';
  row?: number;
}) {
  const uid = React.useId().replace(/:/g, '');
  if (kind === 'flow') {
    return (
      <div
        className="placeholder-chart-flow placeholder-wave"
        style={{ height, '--placeholder-row': row } as React.CSSProperties}
        aria-hidden="true"
      >
        {[4, 5, 3].map((nodes, col) => (
          <div key={col} className="placeholder-chart-flow-col">
            {Array.from({ length: nodes }, (_, idx) => (
              <Placeholder
                key={idx}
                width="100%"
                height={26 + ((idx + col) % 3) * 14}
                row={row + idx}
                className="is-control"
              />
            ))}
          </div>
        ))}
      </div>
    );
  }
  if (kind === 'rhythm') {
    return (
      <div
        className="placeholder-chart-rhythm placeholder-wave"
        style={
          {
            ...(height !== undefined ? { maxHeight: height, overflow: 'hidden' } : {}),
            '--placeholder-row': row,
          } as React.CSSProperties
        }
        aria-hidden="true"
      >
        {Array.from({ length: 24 * 7 }, (_, cell) => {
          const col = cell % 24;
          const isMid = (cell * 3 + col) % 5 === 0;
          return (
            <span
              key={cell}
              className={cn('placeholder-rhythm-cell', isMid && 'is-mid')}
              style={{ '--placeholder-row': row + (col % 6) } as React.CSSProperties}
            />
          );
        })}
      </div>
    );
  }
  const gradId = `chart-skel-${uid}`;
  return (
    <div
      className="placeholder-chart-trend placeholder-wave"
      style={{ height, '--placeholder-row': row } as React.CSSProperties}
      aria-hidden="true"
    >
      <div className="placeholder-chart-legend">
        {[68, 84, 58, 76].map((width, idx) => (
          <span key={idx} className="placeholder-chart-legend-item">
            <Placeholder width={8} height={8} row={row} />
            <Placeholder width={width} row={row} className="placeholder-line is-meta" />
          </span>
        ))}
      </div>
      <div className="placeholder-chart-canvas">
        <div className="placeholder-chart-guides">
          <span className="placeholder-chart-guide" />
          <span className="placeholder-chart-guide" />
          <span className="placeholder-chart-guide" />
        </div>
        <svg className="placeholder-chart-svg" viewBox="0 0 400 120" preserveAspectRatio="none">
          <defs>
            <linearGradient id={gradId} x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" stopColor="currentColor" stopOpacity="0.16" />
              <stop offset="100%" stopColor="currentColor" stopOpacity="0" />
            </linearGradient>
          </defs>
          <path
            d="M 0 92 C 42 88, 68 54, 110 62 C 148 69, 178 24, 224 30 C 266 36, 296 76, 338 58 C 364 47, 384 56, 400 50 L 400 120 L 0 120 Z"
            fill={`url(#${gradId})`}
          />
          <path
            d="M 0 92 C 42 88, 68 54, 110 62 C 148 69, 178 24, 224 30 C 266 36, 296 76, 338 58 C 364 47, 384 56, 400 50"
            fill="none"
            stroke="currentColor"
            strokeOpacity="0.24"
            strokeWidth="2"
            strokeLinecap="round"
          />
        </svg>
      </div>
    </div>
  );
}

/** Stacked panels, mixing setting-row pairs and prose bodies like Config, System, and Settings. */
export function PanelsPlaceholder({ count = 3 }: { count?: number }) {
  return (
    <LoadingRegion className="placeholder-panels">
      {Array.from({ length: count }, (_, index) => {
        const rows = SETTING_PANEL_ROWS[index];
        return (
          <Panel
            key={index}
            title={<Placeholder width={112 + (index % 2) * 28} row={index} className="placeholder-line" />}
          >
            {rows ? (
              <div className="placeholder-panel-rows">
                {rows.map((row, rowIndex) => (
                  <div key={rowIndex} className="placeholder-panel-row">
                    <div className="placeholder-panel-row-copy">
                      <Placeholder width={row.label} row={index + rowIndex} className="placeholder-line" />
                      <Placeholder width={row.desc} row={index + rowIndex} className="placeholder-line is-meta" />
                    </div>
                    <Placeholder
                      width={row.controlWidth}
                      height={row.controlHeight}
                      row={index + rowIndex}
                      className={row.controlHeight === 22 ? 'is-pill' : 'is-control'}
                    />
                  </div>
                ))}
              </div>
            ) : (
              <ParagraphPlaceholder rows={4} />
            )}
          </Panel>
        );
      })}
    </LoadingRegion>
  );
}

/** Trends (`/trends`): range controls, 4-col tiles, the quota trend card with its lens, and the speed bench above the fold. */
export function TrendsSkeleton({
  hasHeader = true,
  isImmediate = false,
}: {
  hasHeader?: boolean;
  isImmediate?: boolean;
}) {
  return (
    <div className={cn(hasHeader && 'terminal-page')}>
      <LoadingRegion isImmediate={isImmediate} className="placeholder-stack">
        {hasHeader && (
          <PageHeadPlaceholder
            titleWidth={88}
            actions={(
              <div className="placeholder-head-tools">
                <Placeholder width={186} height={32} className="is-control" />
                <Placeholder width={32} height={32} className="is-control" />
              </div>
            )}
          />
        )}
        <StatTilesPlaceholder count={4} withDelta row={0} />
        <Panel
          title={<Placeholder width={148} row={1} className="placeholder-line" />}
          extra={<Placeholder width={132} height={28} row={1} className="is-control" />}
        >
          <div className="placeholder-stack">
            <Placeholder width={220} height={28} row={2} className="is-control" />
            <Placeholder width={96} height={24} row={2} />
            <ChartLinesPlaceholder height={260} kind="trend" row={2} />
            <Placeholder width="100%" height={28} row={2} className="is-control" />
          </div>
        </Panel>
        <Panel
          title={<Placeholder width={120} row={3} className="placeholder-line" />}
          extra={<Placeholder width="min(420px, calc(100vw - 72px))" height={28} row={3} className="is-control" />}
        >
          <ChartLinesPlaceholder height={280} kind="trend" row={3} />
        </Panel>
      </LoadingRegion>
    </div>
  );
}

/** Insights (`/insights`): range controls, 4-col MetricTiles, trend curve panel, token parts, and the rankings' fixed places. */
export function InsightsSkeleton({
  hasHeader = true,
  isImmediate = false,
}: {
  hasHeader?: boolean;
  isImmediate?: boolean;
}) {
  return (
    <div className={cn(hasHeader && 'terminal-page')}>
      <LoadingRegion isImmediate={isImmediate} className="placeholder-stack">
        {hasHeader && (
          <PageHeadPlaceholder
            titleWidth={112}
            actions={(
              <div className="placeholder-head-tools">
                <Placeholder width={186} height={32} className="is-control" />
                <Placeholder width={84} height={32} className="is-control" />
              </div>
            )}
          />
        )}
        <StatTilesPlaceholder count={4} withDelta row={0} />
        <Panel
          title={<Placeholder width={132} row={1} className="placeholder-line" />}
          extra={<Placeholder width={164} height={26} row={1} className="is-control" />}
        >
          <ChartLinesPlaceholder height={260} kind="trend" row={2} />
        </Panel>
        <Panel
          title={<Placeholder width={120} row={3} className="placeholder-line" />}
          extra={<Placeholder width={132} height={26} row={3} className="is-control" />}
        >
          <div className="placeholder-anatomy placeholder-wave" style={{ '--placeholder-row': 3 } as React.CSSProperties}>
            <Placeholder width="100%" height={12} row={3} />
            <div className="placeholder-anatomy-parts">
              {[0, 1, 2, 3, 4].map((part) => (
                <div key={part} className="placeholder-ranking-row">
                  <Placeholder width={72 + (part % 3) * 12} row={3} className="placeholder-line is-meta" />
                  <Placeholder width={56} height={18} row={3} />
                </div>
              ))}
            </div>
          </div>
        </Panel>
        <div className="placeholder-insights-rankings" aria-hidden="true">
          {[0, 1, 2, 3, 4].map((panel) => (
            <Panel
              key={panel}
              title={<Placeholder width={84 + (panel % 2) * 20} row={3} className="placeholder-line" />}
            >
              <div className="placeholder-ranking-rows placeholder-wave" style={{ '--placeholder-row': 4 + panel } as React.CSSProperties}>
                {[88, 66, 48, 30].map((bar, item) => (
                  <div key={item} className="placeholder-ranking-row">
                    <div className="placeholder-ranking-copy">
                      <Placeholder width={92 + ((panel + item) % 3) * 18} row={4 + item} className="placeholder-line" />
                      <Placeholder width={42} row={4 + item} className="placeholder-line is-meta" />
                    </div>
                    <Placeholder width={`${bar}%`} height={6} row={4 + item} className="is-mark" />
                  </div>
                ))}
              </div>
            </Panel>
          ))}
        </div>
      </LoadingRegion>
    </div>
  );
}

const STAND_PLACES = [1, 2, 3] as const;
const STANDING_NAME_WIDTHS = ['46%', '58%', '40%', '64%', '52%', '36%', '60%', '44%'] as const;

/** One board's standings: the column heads and rows at the board's own grid, a name and its reading. */
export function RankingStandingsPlaceholder({ rows = 8, row = 0 }: { rows?: number; row?: number }) {
  return (
    <div className="placeholder-standings" aria-hidden="true">
      <div className="placeholder-standing is-head placeholder-wave" style={{ '--placeholder-row': row } as React.CSSProperties}>
        <Placeholder width={24} row={row} className="placeholder-line is-meta placeholder-standing-rank" />
        <Placeholder width={48} row={row} className="placeholder-line is-meta" />
        <Placeholder width={40} row={row} className="placeholder-line is-meta placeholder-standing-end" />
      </div>
      {Array.from({ length: rows }, (_, index) => {
        const rowIndex = row + 1 + index;
        return (
          <div key={index} className="placeholder-standing placeholder-wave" style={{ '--placeholder-row': rowIndex } as React.CSSProperties}>
            <Placeholder width={12} row={rowIndex} className="placeholder-line placeholder-standing-rank" />
            <span className="placeholder-standing-who">
              <Placeholder width={24} height={24} row={rowIndex} className="is-circle" />
              <Placeholder width={STANDING_NAME_WIDTHS[index % STANDING_NAME_WIDTHS.length]} row={rowIndex} className="placeholder-line" />
            </span>
            <span className="placeholder-standing-metric">
              <Placeholder width={64} height={4} row={rowIndex} className="is-mark placeholder-standing-bar" />
              <Placeholder width={48} row={rowIndex} className="placeholder-line" />
            </span>
          </div>
        );
      })}
    </div>
  );
}

/**
 * The ranking board's body as the page lays it out: the podium's three stands with the champion
 * raised in the middle, the board's line and the standings from fourth, with the specialty boards
 * beside them on a wide board and above the list on a narrow one. `barEnd` is a real control the
 * board's line already carries while the standings load.
 */
export function RankingBoardPlaceholder({ barEnd }: { barEnd?: ReactNode }) {
  return (
    <div className="placeholder-board">
      <div className="placeholder-board-main">
        <div className="placeholder-podium" aria-hidden="true">
          {STAND_PLACES.map((place) => (
            <div key={place} className="placeholder-stand" data-place={place}>
              <div className="placeholder-stand-head">
                <Placeholder width={place === 1 ? 48 : 40} height={place === 1 ? 48 : 40} row={0} className="is-circle" />
                <span className="placeholder-stand-who">
                  <Placeholder width={place === 1 ? '64%' : '56%'} row={0} className="placeholder-line" />
                  <Placeholder width="36%" row={0} className="placeholder-line is-meta" />
                </span>
              </div>
              <div className="placeholder-stand-reading">
                <Placeholder width="44%" height={place === 1 ? 24 : 18} row={1} className="placeholder-stand-value" />
                <Placeholder width="100%" height={4} row={1} className="is-mark" />
              </div>
            </div>
          ))}
        </div>
        <div className="placeholder-board-bar">
          <Placeholder width={220} row={2} className="placeholder-line is-meta" />
          {barEnd}
        </div>
        <RankingStandingsPlaceholder rows={6} row={2} />
      </div>
      <div className="placeholder-leaders" aria-hidden="true">
        <span className="placeholder-leaders-heading">
          <Placeholder width={48} row={1} className="placeholder-line is-meta" />
        </span>
        <div className="placeholder-leader-list">
          {[0, 1, 2].map((leader) => (
            <div key={leader} className="placeholder-leader">
              <span className="placeholder-leader-head">
                <Placeholder width={64 + (leader % 2) * 16} row={2} className="placeholder-line is-meta" />
              </span>
              {STAND_PLACES.map((place) => (
                <span key={place} className="placeholder-leader-line">
                  <Placeholder width={24} height={24} row={2 + place} className="is-circle" />
                  <Placeholder width={20} height={20} row={2 + place} className="is-circle" />
                  <Placeholder width={`${56 - place * 8}%`} row={2 + place} className="placeholder-line" />
                  <Placeholder width={40} row={2 + place} className="placeholder-line placeholder-standing-end" />
                </span>
              ))}
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}

/** Community ranking (`/ranking`): the seat line, then the board panel with its tabs and period. */
export function RankingSkeleton({
  hasHeader = true,
  isImmediate = false,
}: {
  hasHeader?: boolean;
  isImmediate?: boolean;
}) {
  return (
    <div className={cn(hasHeader && 'terminal-page')}>
      <LoadingRegion isImmediate={isImmediate} className="placeholder-stack">
        {/* The real head's own boxes: the title in its line, the seat line under it, and on a phone
            the seat line alone beside the one action, as the page draws them. */}
        {hasHeader && (
          <div className="terminal-page-head">
            <div className="terminal-page-heading">
              <div className="terminal-title placeholder-head-line">
                <Placeholder width={96} className="placeholder-title" />
              </div>
              <div className="terminal-subtitle placeholder-seat-line">
                <Placeholder width={232} row={1} className="placeholder-line is-meta" />
              </div>
            </div>
            <div className="terminal-page-actions">
              <Placeholder width={32} height={32} className="is-control placeholder-desktop-only" />
              <Placeholder width={32} height={32} className="is-control" />
            </div>
          </div>
        )}
        <Panel
          className="placeholder-board-panel"
          title={(
            <span className="placeholder-board-tabs">
              <Placeholder width={64} className="placeholder-line" />
              <Placeholder width={48} className="placeholder-line is-meta" />
            </span>
          )}
          extra={<Placeholder width={280} height={28} className="is-control placeholder-desktop-only" />}
        >
          <RankingBoardPlaceholder />
        </Panel>
      </LoadingRegion>
    </div>
  );
}

/** Model Square (`/model-square`): search, maker chip strip, and grouped model cards. */
export function CatalogSkeleton({
  hasHeader = true,
  isImmediate = false,
}: {
  hasHeader?: boolean;
  isImmediate?: boolean;
}) {
  return (
    <div className={cn(hasHeader && 'terminal-page')}>
      <LoadingRegion isImmediate={isImmediate} className="placeholder-stack">
        {hasHeader && (
          <PageHeadPlaceholder
            titleWidth={128}
            subtitleWidth={164}
            actions={<Placeholder width={116} height={32} className="is-control" />}
          />
        )}
        <ToolbarPlaceholder hasFilter={false} />
        <div className="placeholder-chip-strip" aria-hidden="true">
          {[56, 74, 82, 68, 92, 64, 72].map((width, idx) => (
            <Placeholder key={idx} width={width} height={30} row={1} className="is-control" />
          ))}
        </div>
        <div className="placeholder-catalog-section">
          <div className="placeholder-catalog-heading">
            <Placeholder width={20} height={20} row={2} className="is-circle" />
            <Placeholder width={96} row={2} className="placeholder-line" />
            <Placeholder width={44} row={2} className="placeholder-line is-meta" />
          </div>
          <CardsPlaceholder count={6} variant="model" row={2} />
        </div>
      </LoadingRegion>
    </div>
  );
}

/** API Connections, API Keys, and Audit (`/api-connections`, `/api-keys`, `/audit`): StatTiles + Toolbar + Table/List. */
export function DirectorySkeleton({
  hasHeader = true,
  isImmediate = false,
}: {
  hasHeader?: boolean;
  isImmediate?: boolean;
}) {
  return (
    <div className={cn(hasHeader && 'terminal-page terminal-page-stack')}>
      <LoadingRegion isImmediate={isImmediate} className="placeholder-stack">
        {hasHeader && (
          <PageHeadPlaceholder
            titleWidth={140}
            subtitleWidth={196}
            actions={<Placeholder width={108} height={32} className="is-control" />}
          />
        )}
        <StatTilesPlaceholder count={4} row={0} />
        <ToolbarPlaceholder hasFilter hasTrailingSummary row={1} />
        <div className="placeholder-desktop-only">
          <TablePlaceholder rows={6} hasHeader className="placeholder-frame" />
        </div>
        <div className="placeholder-phone-only">
          <ListPlaceholder rows={5} isFramed />
        </div>
      </LoadingRegion>
    </div>
  );
}

/** OAuth Management (`/oauth-management`): provider strip + health lenses + credential list or EntityCard grid. */
export function FleetSkeleton({
  hasHeader = true,
  layout,
  isImmediate = false,
}: {
  hasHeader?: boolean;
  layout?: OAuthWorkspaceLayout;
  isImmediate?: boolean;
}) {
  const queryClient = React.useContext(QueryClientContext);
  const preferences = queryClient?.getQueryData<Record<string, unknown>>(['preferences']);
  const resolvedLayout = layout ?? resolveOAuthSkeletonLayout(preferences);
  return (
    <div className={cn(hasHeader && 'terminal-page')}>
      <LoadingRegion isImmediate={isImmediate} className="placeholder-stack">
        {hasHeader && (
          <PageHeadPlaceholder
            titleWidth={148}
            actions={(
              <div className="placeholder-head-tools">
                <Placeholder width={96} height={32} className="is-control" />
                <Placeholder width={96} height={32} className="is-control" />
              </div>
            )}
          />
        )}
        <div className="placeholder-chip-strip placeholder-desktop-only" aria-hidden="true">
          {[96, 108, 88, 114, 92, 104].map((width, idx) => (
            <Placeholder key={idx} width={width} height={34} row={0} className="is-control" />
          ))}
        </div>
        <ToolbarPlaceholder chips={4} hasFilter hasTrailingSummary row={1} />
        {resolvedLayout === 'list' ? (
          <ListPlaceholder rows={6} isFramed />
        ) : (
          <CardsPlaceholder count={6} variant="entity" row={2} />
        )}
      </LoadingRegion>
    </div>
  );
}

/** Routing (`/routing`): 2-column workspace with TierLadder on left and sticky PolicyStrip on right. */
export function RoutingSkeleton({
  hasHeader = true,
  isImmediate = false,
}: {
  hasHeader?: boolean;
  isImmediate?: boolean;
}) {
  return (
    <div className={cn(hasHeader && 'terminal-page terminal-page-stack')}>
      <LoadingRegion isImmediate={isImmediate} className="placeholder-stack">
        {hasHeader && <PageHeadPlaceholder titleWidth={132} />}
        <div className="placeholder-routing-workspace">
          <div className="placeholder-routing-board">
            <div className="placeholder-routing-entry">
              <Placeholder width={10} height={10} row={0} className="is-circle" />
              <Placeholder width={116} row={0} className="placeholder-line" />
              <Placeholder width={220} height={32} row={0} className="is-control placeholder-routing-lens" />
            </div>
            {[0, 1].map((tier) => (
              <div key={tier} className="placeholder-routing-tier">
                <div className="placeholder-routing-gutter">
                  <Placeholder width={24} height={24} row={tier + 1} className="is-circle" />
                  <div className="placeholder-routing-gutter-copy">
                    <Placeholder width={64} row={tier + 1} className="placeholder-line" />
                    <Placeholder width={44} row={tier + 1} className="placeholder-line is-meta" />
                  </div>
                </div>
                <div className="placeholder-routing-cards">
                  {[132, 148, 118].slice(0, tier === 0 ? 3 : 2).map((w, cardIdx) => (
                    <Placeholder key={cardIdx} width={w} height={48} row={tier + 1} className="is-control" />
                  ))}
                </div>
              </div>
            ))}
          </div>
          <Panel
            className="placeholder-routing-aside"
            title={<Placeholder width={92} row={1} className="placeholder-line" />}
          >
            <Placeholder width="100%" height={36} row={1} className="is-control" />
            <div className="placeholder-panel-rows">
              {[0, 1, 2].map((idx) => (
                <div key={idx} className="placeholder-panel-row">
                  <div className="placeholder-panel-row-copy">
                    <Placeholder width={96 + idx * 14} row={idx + 2} className="placeholder-line" />
                    <Placeholder width="72%" row={idx + 2} className="placeholder-line is-meta" />
                  </div>
                  <Placeholder width={40} height={22} row={idx + 2} className="is-pill" />
                </div>
              ))}
            </div>
          </Panel>
        </div>
      </LoadingRegion>
    </div>
  );
}

/**
 * Usage Events & Pricing (`/usage/events`, `/pricing`): head + toolbar + framed table / phone list.
 * The request list stands on the wide measure, so its frame does too.
 */
export function TableSkeleton({
  hasHeader = true,
  isWide = false,
  isImmediate = false,
}: {
  hasHeader?: boolean;
  isWide?: boolean;
  isImmediate?: boolean;
}) {
  return (
    <div className={cn(hasHeader && 'terminal-page', hasHeader && isWide && 'is-wide')}>
      <LoadingRegion isImmediate={isImmediate} className="placeholder-stack">
        {hasHeader && (
          <PageHeadPlaceholder
            titleWidth={144}
            actions={(
              <div className="placeholder-head-tools">
                <Placeholder width={132} height={32} className="is-control" />
                <Placeholder width={32} height={32} className="is-control" />
              </div>
            )}
          />
        )}
        <ToolbarPlaceholder chips={3} hasFilter row={0} />
        <div className="placeholder-desktop-only">
          <TablePlaceholder rows={8} hasHeader className="placeholder-frame" />
        </div>
        <div className="placeholder-phone-only">
          <ListPlaceholder rows={6} isFramed />
        </div>
      </LoadingRegion>
    </div>
  );
}

/** Logs (`/logs`): segmented source switch + Panel with toolbar, tabs, and monospace log lines. */
export function LogsSkeleton({
  hasHeader = true,
  isImmediate = false,
}: {
  hasHeader?: boolean;
  isImmediate?: boolean;
}) {
  return (
    <div className={cn(hasHeader && 'terminal-page logs-page')}>
      <LoadingRegion isImmediate={isImmediate} className="placeholder-stack">
        {hasHeader && (
          <PageHeadPlaceholder
            titleWidth={96}
            actions={<Placeholder width={180} height={32} className="is-control" />}
          />
        )}
        <Panel className="logs-panel">
          <ToolbarPlaceholder chips={4} hasFilter={false} hasTrailingSummary row={0} />
          <div className="placeholder-logs-tabs" aria-hidden="true">
            <Placeholder width={64} row={1} className="placeholder-line" />
            <Placeholder width={72} row={1} className="placeholder-line is-meta" />
          </div>
          <LogLinesPlaceholder rows={9} />
        </Panel>
      </LoadingRegion>
    </div>
  );
}

/** Captioned settings groups, the shape both settings pages load into. */
function SettingGroupsPlaceholder() {
  return (
    <div>
      {SETTING_PANEL_ROWS.map((rows, groupIdx) => (
        <div key={groupIdx} className="settings-section">
          <div className="settings-section-head">
            <Placeholder width={88 + groupIdx * 24} row={groupIdx} className="placeholder-line" />
          </div>
          <div className="settings-group placeholder-settings-card">
            <div className="placeholder-panel-rows">
              {rows.map((row, rowIdx) => (
                <div key={rowIdx} className="placeholder-panel-row">
                  <div className="placeholder-panel-row-copy">
                    <Placeholder width={row.label} row={groupIdx + rowIdx} className="placeholder-line" />
                    <Placeholder width={row.desc} row={groupIdx + rowIdx} className="placeholder-line is-meta" />
                  </div>
                  <Placeholder
                    width={row.controlWidth}
                    height={row.controlHeight}
                    row={groupIdx + rowIdx}
                    className={row.controlHeight === 22 ? 'is-pill' : 'is-control'}
                  />
                </div>
              ))}
            </div>
          </div>
        </div>
      ))}
    </div>
  );
}

/** Config Workbench (`/config`): sticky config toolbar + 216px left section nav + right setting panels. */
export function WorkbenchSkeleton({
  hasHeader = true,
  isImmediate = false,
}: {
  hasHeader?: boolean;
  isImmediate?: boolean;
}) {
  return (
    <div className={cn(hasHeader && 'terminal-page config-page')}>
      <LoadingRegion isImmediate={isImmediate} className="placeholder-stack">
        {hasHeader && (
          <PageHeadPlaceholder
            titleWidth={128}
            actions={(
              <div className="placeholder-head-tools">
                <Placeholder width={160} height={32} className="is-control placeholder-desktop-only" />
                <Placeholder width={132} height={32} className="is-control" />
                <Placeholder width={76} height={32} className="is-control" />
              </div>
            )}
          />
        )}
        <div className="placeholder-workbench">
          <div className="placeholder-workbench-nav placeholder-desktop-only" aria-hidden="true">
            {[74, 88, 66, 82, 72, 92, 68].map((width, idx) => (
              <div key={idx} className={cn('placeholder-workbench-nav-item', idx === 0 && 'is-selected')}>
                <Placeholder width={14} height={14} row={idx} />
                <Placeholder width={width} row={idx} className="placeholder-line" />
              </div>
            ))}
          </div>
          <SettingGroupsPlaceholder />
        </div>
      </LoadingRegion>
    </div>
  );
}

/** OMC Settings (`/omc-settings`): open caption headings above hairline-divided settings cards. */
export function SettingsSkeleton({ isImmediate = false }: { isImmediate?: boolean }) {
  return (
    <div className="terminal-page is-form omc-settings-page">
      <LoadingRegion isImmediate={isImmediate} className="placeholder-stack">
        <PageHeadPlaceholder titleWidth={136} />
        <SettingGroupsPlaceholder />
      </LoadingRegion>
    </div>
  );
}

/** System Information (`/system`): Versions hero card + 2-column Health/Storage grid + Maintenance card. */
export function SystemSkeleton({
  hasHeader = true,
  isImmediate = false,
}: {
  hasHeader?: boolean;
  isImmediate?: boolean;
}) {
  return (
    <div className={cn(hasHeader && 'terminal-page terminal-page-stack system-page')}>
      <LoadingRegion isImmediate={isImmediate} className="placeholder-stack">
        {hasHeader && <PageHeadPlaceholder titleWidth={128} />}
        <Panel
          title={<Placeholder width={116} row={0} className="placeholder-line" />}
          extra={<Placeholder width={92} height={28} row={0} className="is-control" />}
        >
          <div className="placeholder-system-products">
            {[0, 1].map((product) => (
              <div key={product} className="placeholder-system-product">
                <div className="placeholder-system-product-head">
                  <Placeholder width={108 + product * 16} height={18} row={product} className="placeholder-line" />
                  <Placeholder width={164} row={product} className="placeholder-line is-meta" />
                </div>
                <div className="placeholder-system-versions">
                  <Placeholder width={product ? 200 : 144} height={30} row={product + 1} />
                  {product === 1 && <Placeholder width={96} height={32} row={product + 1} className="is-control placeholder-system-action" />}
                </div>
                <Placeholder width={132} row={product + 2} className="placeholder-line is-meta" />
              </div>
            ))}
          </div>
        </Panel>
        <div className="placeholder-system-grid">
          {[0, 1].map((card) => (
            <Panel key={card} title={<Placeholder width={96 + card * 24} row={2} className="placeholder-line" />}>
              <div className="placeholder-panel-rows">
                {[0, 1, 2].map((line) => (
                  <div key={line} className="placeholder-panel-row">
                    <Placeholder width={84 + line * 16} row={3 + line} className="placeholder-line" />
                    <Placeholder width={62} row={3 + line} className="placeholder-line is-meta" />
                  </div>
                ))}
              </div>
            </Panel>
          ))}
        </div>
        <Panel title={<Placeholder width={128} row={4} className="placeholder-line" />}>
          <div className="placeholder-panel-rows">
            {[0, 1].map((row) => (
              <div key={row} className="placeholder-panel-row">
                <div className="placeholder-panel-row-copy">
                  <Placeholder width={124} row={5 + row} className="placeholder-line" />
                  <Placeholder width="64%" row={5 + row} className="placeholder-line is-meta" />
                </div>
                <Placeholder width={108} height={32} row={5 + row} className="is-control" />
              </div>
            ))}
          </div>
        </Panel>
      </LoadingRegion>
    </div>
  );
}

/** Plugins (`/plugins`, `/plugins/store`, `/plugins/settings`): tabs + status strip + tab content. */
export function PluginsSkeleton({
  tab = 'installed',
  hasHeader = true,
  isImmediate = false,
}: {
  tab?: 'installed' | 'store' | 'settings';
  hasHeader?: boolean;
  isImmediate?: boolean;
}) {
  return (
    <div className={cn(hasHeader && 'terminal-page terminal-page-stack plugins-page')}>
      <LoadingRegion isImmediate={isImmediate} className="placeholder-stack">
        {hasHeader && (
          <PageHeadPlaceholder
            titleWidth={128}
            actions={<Placeholder width={236} height={32} className="is-control" />}
          >
            <div className="placeholder-plugins-status" aria-hidden="true">
              <Placeholder width={96} row={0} className="placeholder-line is-meta" />
              <Placeholder width={124} row={0} className="placeholder-line is-meta" />
              <Placeholder width={72} row={0} className="placeholder-line is-meta" />
            </div>
          </PageHeadPlaceholder>
        )}
        {tab === 'settings' ? (
          <PanelsPlaceholder count={2} />
        ) : (
          <Panel>
            <div className="placeholder-stack">
              <ToolbarPlaceholder chips={tab === 'store' ? 3 : 2} hasFilter={tab === 'store'} row={1} />
              <CardsPlaceholder count={tab === 'store' ? 6 : 3} variant="entity" row={2} />
            </div>
          </Panel>
        )}
      </LoadingRegion>
    </div>
  );
}

/** Plugin Page Host (`/plugin-pages/:pluginId/:pageIndex`): identity bar + embedded stage frame. */
export function PluginHostSkeleton({
  hasBar = true,
  isImmediate = false,
  className,
}: {
  hasBar?: boolean;
  isImmediate?: boolean;
  className?: string;
}) {
  return (
    <LoadingRegion isImmediate={isImmediate} className={cn('placeholder-plugin-host', className)}>
      {hasBar && (
        <div className="placeholder-plugin-bar" aria-hidden="true">
          <Placeholder width={32} height={32} row={0} className="is-control" />
          <div className="placeholder-plugin-identity">
            <Placeholder width={136} row={0} className="placeholder-line" />
            <Placeholder width={212} row={0} className="placeholder-line is-meta" />
          </div>
          <div className="placeholder-plugin-actions">
            <Placeholder width={28} height={28} row={0} className="is-control" />
            <Placeholder width={28} height={28} row={0} className="is-control" />
            <Placeholder width={28} height={28} row={0} className="is-control" />
          </div>
        </div>
      )}
      <div className="placeholder-plugin-stage" aria-hidden="true">
        <div className="placeholder-plugin-stage-inner">
          <PageHeadPlaceholder titleWidth={160} actions={<Placeholder width={96} height={32} className="is-control" />} />
          <PanelsPlaceholder count={2} />
        </div>
      </div>
    </LoadingRegion>
  );
}

/** Consent request card inside `AuthorizePage` (`/authorize/:id`). */
export function AuthorizeCardSkeleton({
  isFullCard = false,
  isImmediate = false,
}: {
  isFullCard?: boolean;
  isImmediate?: boolean;
}) {
  return (
    <LoadingRegion isImmediate={isImmediate} className={cn(isFullCard && 'auth-card shell-loading-auth-card placeholder-auth-card')}>
      {isFullCard && (
        <>
          <Placeholder width="56%" height={26} row={0} className="placeholder-title" />
          <Placeholder width="92%" row={1} className="placeholder-line" />
        </>
      )}
      <div className="placeholder-auth-request" aria-hidden="true">
        <div className="placeholder-auth-request-head">
          <Placeholder width="52%" row={2} className="placeholder-line" />
          <Placeholder width={40} height={22} row={2} className="is-pill" />
        </div>
        <Placeholder width="38%" row={2} className="placeholder-line is-meta" />
        <Placeholder width="100%" height={72} row={3} className="is-surface" />
        <div className="placeholder-auth-request-actions">
          <Placeholder width="48%" height={36} row={3} className="is-control" />
          <Placeholder width="48%" height={36} row={3} className="is-control" />
        </div>
      </div>
      {isFullCard && (
        <Placeholder width={96} row={4} className="placeholder-line is-meta" />
      )}
    </LoadingRegion>
  );
}

/** Simple framed list fallback for generic list routes. */
export function ListSkeleton({ isImmediate = false }: { isImmediate?: boolean }) {
  return (
    <div className="terminal-page">
      <LoadingRegion isImmediate={isImmediate}>
        <PageHeadPlaceholder />
        <ListPlaceholder rows={6} isFramed />
      </LoadingRegion>
    </div>
  );
}

/**
 * Single declarative lookup from `RouteLoadingBody` to its skeleton renderer.
 * Both `ShellLoading` (cold boot) and `AppLayout`'s `RouteLoading` (chunk navigation) render
 * through `RouteSkeleton` so every route has one authoritative first-paint frame.
 */
export const PAGE_SKELETON_REGISTRY: Record<RouteLoadingBody, React.FC<{ isImmediate?: boolean }>> = {
  dashboard: ({ isImmediate }) => <DashboardSkeleton isImmediate={isImmediate} />,
  insights: ({ isImmediate }) => <InsightsSkeleton isImmediate={isImmediate} />,
  trends: ({ isImmediate }) => <TrendsSkeleton isImmediate={isImmediate} />,
  ranking: ({ isImmediate }) => <RankingSkeleton isImmediate={isImmediate} />,
  workspace: ({ isImmediate }) => <ThreadPlaceholder hasHeader hasComposer isImmediate={isImmediate} />,
  catalog: ({ isImmediate }) => <CatalogSkeleton isImmediate={isImmediate} />,
  directory: ({ isImmediate }) => <DirectorySkeleton isImmediate={isImmediate} />,
  fleet: ({ isImmediate }) => <FleetSkeleton isImmediate={isImmediate} />,
  routing: ({ isImmediate }) => <RoutingSkeleton isImmediate={isImmediate} />,
  table: ({ isImmediate }) => <TableSkeleton isImmediate={isImmediate} />,
  requests: ({ isImmediate }) => <TableSkeleton isWide isImmediate={isImmediate} />,
  logs: ({ isImmediate }) => <LogsSkeleton isImmediate={isImmediate} />,
  workbench: ({ isImmediate }) => <WorkbenchSkeleton isImmediate={isImmediate} />,
  settings: ({ isImmediate }) => <SettingsSkeleton isImmediate={isImmediate} />,
  system: ({ isImmediate }) => <SystemSkeleton isImmediate={isImmediate} />,
  plugins: ({ isImmediate }) => <PluginsSkeleton tab="installed" isImmediate={isImmediate} />,
  'plugins-store': ({ isImmediate }) => <PluginsSkeleton tab="store" isImmediate={isImmediate} />,
  'plugins-settings': ({ isImmediate }) => <PluginsSkeleton tab="settings" isImmediate={isImmediate} />,
  frame: ({ isImmediate }) => (
    <div className="terminal-page">
      <PluginHostSkeleton isImmediate={isImmediate} />
    </div>
  ),
  authorize: ({ isImmediate }) => (
    <div className="auth-main">
      <AuthorizeCardSkeleton isFullCard isImmediate={isImmediate} />
    </div>
  ),
  list: ({ isImmediate }) => <ListSkeleton isImmediate={isImmediate} />,
};

/** Renders the registered skeleton body for a route. */
export function RouteSkeleton({
  body = 'list',
  isImmediate = false,
}: {
  body?: RouteLoadingBody;
  isImmediate?: boolean;
}) {
  const Renderer = PAGE_SKELETON_REGISTRY[body] ?? PAGE_SKELETON_REGISTRY.list;
  return <Renderer isImmediate={isImmediate} />;
}

/** Backwards-compatible alias for `RouteSkeleton`. */
export function PageSkeleton({ body, isImmediate = false }: { body: RouteLoadingBody; isImmediate?: boolean }) {
  return <RouteSkeleton body={body} isImmediate={isImmediate} />;
}

/** List rows standing in for one list or panel inside a page that is already drawn. */
export function ListLoading({
  className,
  rows = 4,
  isFramed = false,
  label,
}: {
  className?: string;
  rows?: number;
  isFramed?: boolean;
  label?: string;
}) {
  return (
    <LoadingRegion className={cn('block-loading', className)} label={label}>
      <ListPlaceholder rows={rows} isFramed={isFramed} />
    </LoadingRegion>
  );
}

/**
 * A Suspense fallback - a lazy route's frame, an editor, a drawer's body: draws the placeholder it
 * is given and counts the module download as work in flight, because nothing else knows the
 * download is happening.
 */
export function SuspenseFallback({ children }: { children: ReactNode }) {
  const isCommittedActive = useIsRouteCommittedActive();
  useProgressTask(isCommittedActive);
  return <>{children}</>;
}

export { CodeLinesPlaceholder, LogLinesPlaceholder };
