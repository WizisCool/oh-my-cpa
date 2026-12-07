import React from 'react';
import { cn } from '@/shared/lib/utils';

import { sharedResizeObserverHub } from '../../../../shared/performance/resizeObserverHub';
import { Panel } from '../../../../shared/components/common/Panel';
import { LoadingRegion, Placeholder } from '../../../../shared/components/common/Placeholder';
import { computeRoutingLayout, laneBetween, routingMetrics } from './routingLayout';
import wire from './RoutingWire.module.css';
import styles from './RoutingPanel.module.css';

/** A typical quiet minute: two clients, three models, three credentials. */
const COLUMNS = {
  client: ['client:a', 'client:b'],
  model: ['model:a', 'model:b', 'model:c'],
  target: ['auth:a', 'auth:b', 'auth:c'],
} as const;
const LINKS: ReadonlyArray<readonly [string, string]> = [
  ['client:a', 'model:a'], ['client:a', 'model:b'], ['client:b', 'model:c'],
  ['model:a', 'auth:a'], ['model:b', 'auth:b'], ['model:c', 'auth:c'], ['model:c', 'auth:b'],
];
const NAME_WIDTHS = [96, 120, 84, 108];

/**
 * The live map while its first read is pending: the same plane, fan and lanes as the loaded map, laid
 * out by the same function, in placeholder ink, so the map that replaces it lands where it stood.
 */
export const RoutingMapSkeleton = React.memo(function RoutingMapSkeleton({ className }: { className?: string }) {
  const planeRef = React.useRef<HTMLDivElement>(null);
  const [width, setWidth] = React.useState(0);
  React.useEffect(() => {
    const plane = planeRef.current;
    if (!plane) return undefined;
    return sharedResizeObserverHub.observe(plane, (size) => setWidth(Math.round(size.width)), { freezeOnTransition: false, allowZeroHeight: true });
  }, []);
  const metrics = routingMetrics(width);
  const layout = computeRoutingLayout({ width, columns: COLUMNS, links: LINKS });

  return (
    <LoadingRegion className={className}>
      <div
        className={cn(wire['wire'], styles['map'], 'placeholder-wave')}
        style={{ '--placeholder-row': 1 } as React.CSSProperties}
        data-testid="routing-skeleton"
        aria-hidden="true"
      >
        <div
          ref={planeRef}
          className={cn(styles['plane'], metrics.isCompact && styles['plane-compact'])}
          style={{
            height: metrics.planeHeight,
            '--tile-size': `${metrics.tile}px`,
            '--card-width': `${metrics.cardWidth}px`,
            '--card-height': `${metrics.cardHeight}px`,
          } as React.CSSProperties}
        >
          {width > 0 && (
            <>
              <svg className={styles['lanes']}>
                {LINKS.map(([from, to]) => (
                  <path
                    key={`${from}>${to}`}
                    className={cn(wire['edge'], styles['lane-placeholder'])}
                    d={laneBetween(layout.get(from)!, layout.get(to)!, metrics)}
                  />
                ))}
              </svg>
              {(['client', 'model', 'target'] as const).flatMap((stage) => COLUMNS[stage].map((id, index) => {
                const point = layout.get(id)!;
                return (
                  <div key={id} className={styles['node']} style={{ transform: `translate3d(${point.x}px, ${point.y}px, 0)` }}>
                    <Placeholder width={metrics.tile} height={metrics.tile} row={index + 1} className="is-control" />
                    <span className={styles['row-text']}>
                      <Placeholder width={Math.min(NAME_WIDTHS[index % NAME_WIDTHS.length], metrics.cardWidth - metrics.tile - 32)} row={index + 1} className="placeholder-line" />
                      {!metrics.isCompact && <Placeholder width={48} row={index + 1} className="placeholder-line is-meta" />}
                    </span>
                  </div>
                );
              }))}
            </>
          )}
        </div>
      </div>
    </LoadingRegion>
  );
});

/**
 * The whole card before its module or its first read arrives: the head's title and rate in placeholder
 * ink over the map, standing exactly where the loaded card lands.
 */
export function RoutingPanelPlaceholder({ row = 0 }: { row?: number }) {
  return (
    <Panel className={cn('dashboard-tile', styles['panel'])}>
      <div
        className={cn(styles['head'], 'placeholder-wave')}
        style={{ '--placeholder-row': row } as React.CSSProperties}
        aria-hidden="true"
      >
        <Placeholder width={120} row={row} className="placeholder-line is-meta" />
        <Placeholder width={72} row={row} className="placeholder-line is-meta" />
      </div>
      <RoutingMapSkeleton />
    </Panel>
  );
}
