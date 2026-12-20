import React from 'react';
import { useDirection } from '../ui/direction';
import { isMotionReduced } from '../../utils/motionPreference';
import { ElasticEdge, type ElasticEdgeBounds, type ElasticEdgeHost } from './elasticEdge';

export interface PanelResizeHandleProps {
  /** The logical panel side the handle sits on and drags. */
  edge: 'start' | 'end';
  /** The custom property the live width is written to, on the handle's parent element. */
  liveProperty: string;
  /** The panel being resized; its parent element when omitted. */
  panel?(): HTMLElement | null;
  /** The id of the panel section the separator resizes. */
  controls?: string;
  label: string;
  describe(width: number): string;
  bounds(): ElasticEdgeBounds;
  defaultWidth(): number;
  onCommit(width: number): void;
  onReset(): void;
}

/**
 * A panel's resizable edge: drag it to resize, click it to return to the panel's own width. The
 * grip is the border itself swelling where the pointer rests. It renders once and is then driven
 * by `ElasticEdge` outside React: a re-render per animation frame would re-reconcile whatever the
 * panel holds. While the edge moves, the live width goes to `liveProperty` on the handle's parent,
 * which also carries `data-resizing` so the panel can drop any width transition of its own.
 */
export function PanelResizeHandle({ edge, liveProperty, panel, controls, label, ...callbacks }: PanelResizeHandleProps) {
  const direction = useDirection();
  const physicalEdge: ElasticEdgeHost['edge'] = (edge === 'start') === (direction === 'ltr') ? 'left' : 'right';
  const handleRef = React.useRef<HTMLDivElement>(null);
  const glyphRef = React.useRef<SVGSVGElement>(null);
  const inkRef = React.useRef<SVGPathElement>(null);
  const gradientRef = React.useRef<SVGLinearGradientElement>(null);
  // `url(#…)` needs an id without the colons React's ids carry.
  const gradientId = `panel-edge-${React.useId().replace(/[^a-zA-Z0-9]/g, '')}`;
  const liveRef = React.useRef<HTMLSpanElement>(null);
  // The engine outlives renders; it reads the newest callbacks through this ref.
  const latest = React.useRef({ ...callbacks, panel });
  latest.current = { ...callbacks, panel };

  React.useEffect(() => {
    const handle = handleRef.current;
    const host = handle?.parentElement;
    if (!handle || !host || !glyphRef.current || !inkRef.current || !gradientRef.current) return undefined;
    const measure = () => (latest.current.panel?.() ?? host).getBoundingClientRect();
    const engine = new ElasticEdge({
      handle,
      glyph: glyphRef.current,
      ink: inkRef.current,
      gradient: gradientRef.current,
      edge: physicalEdge,
      readWidth: () => measure().width,
      readAnchor: () => (physicalEdge === 'left' ? measure().right : measure().left),
      bounds: () => latest.current.bounds(),
      defaultWidth: () => latest.current.defaultWidth(),
      setLiveWidth: (width) => {
        if (width === null) {
          host.style.removeProperty(liveProperty);
          delete host.dataset.resizing;
        } else {
          host.style.setProperty(liveProperty, `${width.toFixed(1)}px`);
          host.dataset.resizing = 'true';
        }
      },
      commit: (width) => latest.current.onCommit(width),
      reset: () => latest.current.onReset(),
      describe: (width) => latest.current.describe(width),
      announce: (text) => { if (liveRef.current) liveRef.current.textContent = text; },
      isReducedMotion: isMotionReduced,
    });
    return () => engine.destroy();
  }, [physicalEdge, liveProperty]);

  return (
    <>
      <div
        ref={handleRef}
        className="panel-resize"
        data-edge={edge}
        role="separator"
        tabIndex={0}
        data-focus-ring="outer"
        aria-orientation="vertical"
        aria-controls={controls}
        aria-label={label}
      >
        <svg ref={glyphRef} className="panel-resize-grip" viewBox="0 0 24 200" width="24" height="200" aria-hidden="true">
          <defs>
            {/* The swell's ink at full strength only through its middle, gone at both ends. */}
            <linearGradient ref={gradientRef} id={gradientId} gradientUnits="userSpaceOnUse" x1="0" x2="0" y1="0" y2="200">
              <stop offset="0" stopColor="currentColor" stopOpacity="0" />
              <stop offset="0.3" stopColor="currentColor" stopOpacity="1" />
              <stop offset="0.7" stopColor="currentColor" stopOpacity="1" />
              <stop offset="1" stopColor="currentColor" stopOpacity="0" />
            </linearGradient>
          </defs>
          <path ref={inkRef} className="panel-resize-ink" stroke={`url(#${gradientId})`} />
        </svg>
      </div>
      <span ref={liveRef} className="sr-only" aria-live="polite" />
    </>
  );
}
