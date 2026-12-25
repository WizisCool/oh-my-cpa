import React from 'react';
import { cn } from '@/shared/lib/utils';

import { usePrefersReducedMotion } from '../../../../shared/hooks/usePrefersReducedMotion';
import { useT } from '../../../../shared/i18n';
import { useIsRouteActive } from '../../../../shared/performance/routeContract';
import { sharedResizeObserverHub } from '../../../../shared/performance/resizeObserverHub';
import { MOTION_ROUTE_ENTER, MOTION_ROUTE_EXIT, MOTION_ROUTE_PRESENCE } from '../../../../shared/theme/themeConfig';
import { isMotionReduced } from '../../../../shared/utils/motionPreference';
import { ProviderBrandIcon } from '../../../../shared/components/LobeIcon';
import { ModelMark } from '../../../../shared/components/ModelMark';
import { ClientMark } from '../../../../shared/components/common/ClientMark';
import { DesktopOutlined } from '../../../../shared/components/icons';
import { clientDisplayName } from '../../../../shared/types/clientAgents';
import {
  callModelOf,
  clientKeyOf,
  edgeIdOf,
  type PresencePhase,
  type RoutingEdge,
  type RoutingNode,
  type RoutingRoute,
  type RoutingTopology,
} from '../../../../shared/types/usageRouting';
import { tipCard } from '../../../../shared/components/common/tipCard';
import { useTimeZone } from '../../../../shared/utils/TimeZoneProvider';
import { CooldownLabel, cooldownUntilText } from './CooldownLabel';
import { createPacketPlayer } from './routingPackets';
import { targetIdentity, type IdentitySources } from './routingIdentity';
import { computeRoutingLayout, easingOf, laneBetween, routingMetrics, type RoutingLayout, type RoutingMetrics } from './routingLayout';
import { usePresence } from './usePresence';
import wire from './RoutingWire.module.css';
import styles from './RoutingPanel.module.css';

/**
 * A card that arrives fades in rising a few pixels into its place; a lane that arrives fades in once
 * its cards are mostly in, so it never reaches into empty space. Leaving is the same in reverse,
 * quicker, and the lane goes with its card rather than after it.
 */
const ENTER_RISE_PX = 4;
const LANE_DELAY_MS = Math.round(MOTION_ROUTE_ENTER.duration * 0.6);
const GLIDE_EASE = easingOf(MOTION_ROUTE_PRESENCE.easing);

/**
 * The models are the map's fixed centre and never move. A client or credential card breathes when
 * traffic reaches it: as a request docks, the card lifts a little and settles back. With no traffic
 * the map is still - a map that drifts on its own reads as unsteady, and motion running on beside
 * content distracts (WCAG 2.2.2) - so movement always means something came.
 *
 * The lift is 2px, a sixth of the 12px gap between neighbouring cards, so two cards breathing at once
 * never touch or overlap; it rises quickly and settles over most of a second on the console's
 * decelerating curve, with no overshoot. It runs on the compositor as an added `translate`, so it
 * costs the page no frames and composes with an entrance; the lanes stay as they are, since a lane
 * meets its card's side well inside the lift.
 */
const BREATH_LIFT_PX = 2;
const BREATH_RISE_MS = 160;
const BREATH_MS = 920;

export interface RoutingArrivals {
  id: number;
  routes: RoutingRoute[];
}

export interface RoutingMapProps {
  topology: RoutingTopology;
  nowMs: number;
  skewMs: number;
  sources: IdentitySources;
  arrivals: RoutingArrivals;
}

const STAGES: ReadonlyArray<{ stage: 'client' | 'model' | 'target'; key: 'clients' | 'models' | 'targets'; label: 'routing.clients' | 'routing.models' | 'routing.credentials' }> = [
  { stage: 'client', key: 'clients', label: 'routing.clients' },
  { stage: 'model', key: 'models', label: 'routing.models' },
  { stage: 'target', key: 'targets', label: 'routing.credentials' },
];

const nodeKey = (node: RoutingNode) => node.id;

const edgeKey = (edge: RoutingEdge) => edge.id;

/** Elements registered by key, with ref callbacks that keep their identity across renders. */
function useRegistry<T extends Element>() {
  return React.useMemo(() => {
    const elements = new Map<string, T>();
    const callbacks = new Map<string, (element: T | null) => void>();
    return {
      entries: () => elements.entries(),
      get: (key: string) => elements.get(key) ?? null,
      ref: (key: string) => {
        let callback = callbacks.get(key);
        if (!callback) {
          callback = (element: T | null) => {
            if (element) {
              elements.set(key, element);
              return;
            }
            // A detached card or lane leaves no lookup and no callback behind, so a long-lived map
            // holds only what it draws.
            elements.delete(key);
            callbacks.delete(key);
          };
          callbacks.set(key, callback);
        }
        return callback;
      },
    };
  }, []);
}

/** The opacity an element rests at, from its stylesheet; a fade runs to and from it. */
function restingOpacityOf(element: Element): number {
  const value = Number(getComputedStyle(element).opacity);
  return Number.isFinite(value) ? value : 1;
}

/**
 * Fades an element in on mount (after `delayMs`, drifting from `away`) and out when it leaves. The
 * visible end is its own resting opacity - a card's 1, a lane's quiet track - read once when the
 * fade starts, so neither end of the fade snaps.
 */
function usePresenceMotion(ref: React.RefObject<Element | null>, phase: PresencePhase, delayMs: number, away = 'none') {
  const isReducedMotion = usePrefersReducedMotion();
  const entranceRef = React.useRef<Animation | undefined>(undefined);
  React.useLayoutEffect(() => {
    const element = ref.current;
    if (!element || phase !== 'entering' || isMotionReduced() || typeof element.animate !== 'function') return undefined;
    // `translate` composes with the transform the map places the tile by, so the drift and the
    // placement never fight.
    const rest = restingOpacityOf(element);
    entranceRef.current = element.animate(
      [{ opacity: 0, translate: away === 'none' ? '0' : away }, { opacity: rest, translate: '0' }],
      { duration: MOTION_ROUTE_ENTER.duration, easing: MOTION_ROUTE_ENTER.easing, delay: delayMs, fill: 'backwards' },
    );
    return () => entranceRef.current?.cancel();
    // Only a mount enters; a later policy change stops motion without replaying the entrance.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  React.useLayoutEffect(() => {
    if (isReducedMotion) entranceRef.current?.cancel();
  }, [isReducedMotion]);
  React.useLayoutEffect(() => {
    const element = ref.current;
    if (!element || phase !== 'exiting' || isReducedMotion || typeof element.animate !== 'function') return undefined;
    const animation = element.animate(
      [{ opacity: restingOpacityOf(element), translate: '0' }, { opacity: 0, translate: away === 'none' ? '0' : away }],
      { duration: MOTION_ROUTE_EXIT.duration, easing: MOTION_ROUTE_EXIT.easing, fill: 'forwards' },
    );
    return () => animation.cancel();
  }, [phase, away, isReducedMotion, ref]);
}

/**
 * The live map: clients, the models they named and the credentials CPA tried, on one plane, with
 * each request recorded while the reader watches travelling its lanes and returning its verdict.
 *
 * Cards are placed by transform from a layout computed from the plane's width, and lanes are drawn
 * from that same layout, so nothing is measured back from the page. One frame loop glides cards to a
 * new layout when a node arrives or leaves, and lifts a card for a breath when a request reaches it;
 * between those the loop stops and the map is still.
 */
export const RoutingMap = React.memo(function RoutingMap({ topology, nowMs, skewMs, sources, arrivals }: RoutingMapProps) {
  const t = useT();
  const planeRef = React.useRef<HTMLDivElement>(null);
  const layerRef = React.useRef<SVGGElement>(null);
  const tiles = useRegistry<HTMLElement>();
  const lanes = useRegistry<SVGPathElement>();
  const washes = useRegistry<HTMLElement>();
  const halos = useRegistry<HTMLElement>();
  const isReducedMotion = usePrefersReducedMotion();
  const isRouteActive = useIsRouteActive();
  const exitMs = isReducedMotion ? 0 : MOTION_ROUTE_EXIT.duration;

  const clients = usePresence(topology.clients, nodeKey, exitMs);
  const models = usePresence(topology.models, nodeKey, exitMs);
  const targets = usePresence(topology.targets, nodeKey, exitMs);
  const edges = usePresence(topology.edges, edgeKey, exitMs);
  const columns = { clients, models, targets };

  const [width, setWidth] = React.useState(0);
  React.useEffect(() => {
    const plane = planeRef.current;
    if (!plane) return undefined;
    return sharedResizeObserverHub.observe(plane, (size) => setWidth(Math.round(size.width)), { freezeOnTransition: false, allowZeroHeight: true });
  }, []);
  const metrics = routingMetrics(width);

  // The layout is drawn from the nodes and links still present. A node or lane that is fading out
  // is not laid out: it fades where it was last shown (the frame loop holds its place), so the
  // rest are placed as the map will stand and never crowd past the plane.
  const layout = React.useMemo<RoutingLayout>(() => {
    const present = <T,>(entries: ReadonlyArray<{ key: string; item: T; phase: PresencePhase }>) =>
      entries.filter((entry) => entry.phase !== 'exiting');
    return computeRoutingLayout({
      width,
      columns: {
        client: present(clients).map((entry) => entry.key),
        model: present(models).map((entry) => entry.key),
        target: present(targets).map((entry) => entry.key),
      },
      links: present(edges).map((entry) => [entry.item.from, entry.item.to] as const),
    });
  }, [width, clients, models, targets, edges]);

  // Each drawn lane's two cards, kept for a lane that is fading out as well as for a live one.
  const laneEndsRef = React.useRef(new Map<string, readonly [string, string]>());
  laneEndsRef.current = new Map(edges.map((entry) => [entry.key, [entry.item.from, entry.item.to] as const]));

  const paint = React.useCallback((positions: RoutingLayout, shape: RoutingMetrics) => {
    for (const [id, element] of tiles.entries()) {
      const point = positions.get(id);
      if (!point) continue;
      const transform = `translate3d(${point.x.toFixed(2)}px, ${point.y.toFixed(2)}px, 0)`;
      if (element.style.transform !== transform) element.style.transform = transform;
    }
    for (const [id, path] of lanes.entries()) {
      const ends = laneEndsRef.current.get(id);
      const from = ends && positions.get(ends[0]);
      const to = ends && positions.get(ends[1]);
      const d = from && to ? laneBetween(from, to, shape) : '';
      if (path.getAttribute('d') !== d) path.setAttribute('d', d);
    }
  }, [tiles, lanes]);

  // One frame loop glides every card toward a new layout and redraws its lanes in the same frame,
  // writing each card's transform and each lane's path once a frame, and then stops: a still map
  // costs no frames.
  const targetRef = React.useRef<RoutingLayout>(new Map());
  const shownRef = React.useRef<RoutingLayout>(new Map());
  const glideRef = React.useRef<{ from: RoutingLayout; startedAt: number } | undefined>(undefined);
  const breathsRef = React.useRef(new Map<string, Animation>());
  const modelIdsRef = React.useRef(new Set<string>());
  modelIdsRef.current = new Set(topology.models.map((node) => node.id));
  const metricsRef = React.useRef(metrics);
  metricsRef.current = metrics;
  const frameRef = React.useRef(0);
  // Cards fading out, which stay where they were last shown until they unmount. One whose place a
  // present card now takes goes at once instead - a fade there would show two cards in one slot -
  // and so do its lanes.
  const leavingRef = React.useRef(new Set<string>());
  const hiddenRef = React.useRef(new Set<string>());
  const withLeaving = React.useCallback((positions: RoutingLayout, shown: RoutingLayout): RoutingLayout => {
    // A card hidden while it left is seen again the moment it is back in the map.
    for (const id of hiddenRef.current) {
      if (leavingRef.current.has(id)) continue;
      const element = tiles.get(id);
      if (element) element.style.visibility = '';
      hiddenRef.current.delete(id);
    }
    if (leavingRef.current.size === 0) return positions;
    const result = new Map(positions);
    const { cardWidth, cardHeight } = metricsRef.current;
    for (const id of leavingRef.current) {
      const point = shown.get(id);
      if (!point || result.has(id)) continue;
      const isCovered = [...positions].some(([other, at]) => other !== id
        && Math.abs(at.x - point.x) < cardWidth && Math.abs(at.y - point.y) < cardHeight);
      const element = tiles.get(id);
      if (element) element.style.visibility = isCovered ? 'hidden' : '';
      if (isCovered) hiddenRef.current.add(id);
      else hiddenRef.current.delete(id);
      if (isCovered) continue;
      result.set(id, point);
    }
    return result;
  }, [tiles]);

  const tick = React.useCallback((now: number) => {
    frameRef.current = 0;
    const target = targetRef.current;
    let base = target;
    const glide = glideRef.current;
    if (glide) {
      const progress = GLIDE_EASE(Math.min(1, (now - glide.startedAt) / MOTION_ROUTE_PRESENCE.duration));
      base = new Map();
      for (const [id, point] of target) {
        const from = glide.from.get(id) ?? point;
        base.set(id, { x: from.x + (point.x - from.x) * progress, y: from.y + (point.y - from.y) * progress });
      }
      if (progress >= 1) glideRef.current = undefined;
    }
    base = withLeaving(base, glide?.from ?? shownRef.current);
    shownRef.current = base;
    paint(base, metricsRef.current);
    if (glideRef.current) frameRef.current = requestAnimationFrame(tick);
  }, [paint, withLeaving]);

  const kick = React.useCallback(() => {
    if (!frameRef.current) frameRef.current = requestAnimationFrame(tick);
  }, [tick]);
  const settleBreaths = React.useCallback(() => {
    for (const animation of breathsRef.current.values()) animation.cancel();
    breathsRef.current.clear();
  }, []);
  React.useEffect(() => () => {
    cancelAnimationFrame(frameRef.current);
    settleBreaths();
  }, [settleBreaths]);

  /** A request reached `nodeId`: an outer card breathes, unless motion is reduced or it already is. */
  const breathe = React.useCallback((nodeId: string) => {
    const element = tiles.get(nodeId);
    if (isMotionReduced() || !element || typeof element.animate !== 'function' || modelIdsRef.current.has(nodeId)) return;
    const breaths = breathsRef.current;
    if (breaths.has(nodeId)) return;
    const animation = element.animate(
      [
        { translate: '0 0', easing: 'cubic-bezier(0, 0, 0.4, 1)' },
        { translate: `0 ${-BREATH_LIFT_PX}px`, offset: BREATH_RISE_MS / BREATH_MS, easing: MOTION_ROUTE_PRESENCE.easing },
        { translate: '0 0' },
      ],
      { duration: BREATH_MS, composite: 'add' },
    );
    breaths.set(nodeId, animation);
    const settle = () => { if (breaths.get(nodeId) === animation) breaths.delete(nodeId); };
    animation.finished.then(settle, settle);
  }, [tiles]);

  React.useLayoutEffect(() => {
    if (!(width > 0)) return;
    const from = shownRef.current;
    targetRef.current = layout;
    leavingRef.current = new Set([...clients, ...models, ...targets].filter((entry) => entry.phase === 'exiting').map((entry) => entry.key));
    // A card seen for the first time starts where it will stand; its entrance is a fade, not a slide.
    const isMoving = [...layout].some(([id, point]) => {
      const was = from.get(id);
      return was !== undefined && (Math.abs(was.x - point.x) > 0.5 || Math.abs(was.y - point.y) > 0.5);
    });
    if (isMoving && !isReducedMotion && isRouteActive) {
      glideRef.current = { from, startedAt: performance.now() };
      // Paint the start this frame, so a card that mounts is never seen at the plane's corner.
      paint(withLeaving(new Map([...layout].map(([id, point]) => [id, from.get(id) ?? point])), from), metrics);
      kick();
    } else {
      glideRef.current = undefined;
      shownRef.current = withLeaving(layout, from);
      paint(shownRef.current, metrics);
    }
  // `metrics` derives from `width` alone; the presence lists change exactly when `layout` does.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [layout, width, paint, kick, isReducedMotion, isRouteActive]);

  // Hidden behind another route or with motion reduced, anything still moving lands where it rests.
  React.useEffect(() => {
    if (isRouteActive && !isReducedMotion) return;
    cancelAnimationFrame(frameRef.current);
    frameRef.current = 0;
    glideRef.current = undefined;
    settleBreaths();
    shownRef.current = targetRef.current;
    if (targetRef.current.size > 0) paint(targetRef.current, metricsRef.current);
  }, [isRouteActive, isReducedMotion, paint, settleBreaths]);

  const playerRef = React.useRef<ReturnType<typeof createPacketPlayer> | undefined>(undefined);
  React.useEffect(() => {
    if (!isRouteActive) return undefined;
    const player = createPacketPlayer({
      layer: () => layerRef.current,
      path: lanes.get,
      wash: washes.get,
      halo: halos.get,
      lane: (route) => edgeIdOf(route.clientId, route.modelId),
      edge: (route, targetId) => edgeIdOf(route.modelId, targetId),
      onArrive: breathe,
      classNames: {
        packet: wire['packet'],
        packetHead: wire['packet-head'],
        packetTail: wire['packet-tail'],
        washRequest: wire['wash-request'],
        washSuccess: wire['wash-success'],
        washFailure: wire['wash-failure'],
      },
    });
    playerRef.current = player;
    return () => {
      player.dispose();
      playerRef.current = undefined;
    };
  }, [lanes, washes, halos, isRouteActive, breathe]);

  React.useEffect(() => {
    if (!isRouteActive || arrivals.routes.length === 0) return;
    playerRef.current?.play(arrivals.routes);
  }, [arrivals, isRouteActive]);

  return (
    <div className={cn(wire['wire'], styles['map'])} data-testid="routing-map">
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
        <svg className={styles['lanes']} aria-hidden="true">
          {edges.map(({ key, phase }) => (
            <Lane key={key} phase={phase} pathRef={lanes.ref(key)} />
          ))}
          <g ref={layerRef} data-testid="routing-packets" />
        </svg>
        {width > 0 && STAGES.map(({ stage, key, label }) => (
          <div key={stage} role="list" aria-label={t(label, { count: topology[key].length + topology.hidden[stage] })}>
            {columns[key].map(({ key: id, item, phase }) => (
              <Node
                key={id}
                node={item}
                phase={phase}
                isCompact={metrics.isCompact}
                nowMs={nowMs}
                skewMs={skewMs}
                sources={sources}
                tileRef={tiles.ref(id)}
                washRef={washes.ref(id)}
                haloRef={halos.ref(id)}
              />
            ))}
          </div>
        ))}
      </div>
    </div>
  );
});

function Lane({ phase, pathRef }: { phase: PresencePhase; pathRef: (element: SVGPathElement | null) => void }) {
  const ref = React.useRef<SVGPathElement | null>(null);
  const setRef = React.useCallback((element: SVGPathElement | null) => {
    ref.current = element;
    pathRef(element);
  }, [pathRef]);
  usePresenceMotion(ref, phase, LANE_DELAY_MS);
  return <path ref={setRef} className={wire['edge']} data-testid="routing-lane" data-phase={phase} />;
}

interface NodeFace {
  name: string;
  /** The second line: a credential's key or account, a model's served name when an alias was called. */
  meta: string;
  mark: React.ReactNode;
}

function nodeFace(node: RoutingNode, sources: IdentitySources, t: ReturnType<typeof useT>): NodeFace {
  if (node.stage === 'client') {
    const id = clientKeyOf(node.sample);
    return {
      name: clientDisplayName(id, t),
      meta: '',
      mark: <ClientMark id={id === 'unknown' ? undefined : id} category={node.sample.client_agent_category} fallback={<DesktopOutlined />} />,
    };
  }
  if (node.stage === 'model') {
    const name = callModelOf(node.sample);
    const served = node.sample.model?.trim();
    return { name, meta: served && served !== name ? served : '', mark: <ModelMark model={name} fallbackModel={served} size={20} /> };
  }
  const identity = targetIdentity(node.sample, sources);
  return { name: identity.title, meta: identity.credential, mark: <ProviderBrandIcon mark={identity} size={20} /> };
}

interface NodeProps {
  node: RoutingNode;
  phase: PresencePhase;
  /** A phone: the card is its mark alone, and says the rest in a readout it opens by focus or tap. */
  isCompact: boolean;
  nowMs: number;
  skewMs: number;
  sources: IdentitySources;
  tileRef: (element: HTMLElement | null) => void;
  washRef: (element: HTMLElement | null) => void;
  haloRef: (element: HTMLElement | null) => void;
}

/**
 * A card: the mark, the name, and one quiet line - a client's and a model's traffic this minute, a
 * credential's account or key.
 *
 * A card says only what is its own. Only a credential carries a verdict, because only a credential
 * refuses: a refusal or a rest is stated where it happened, never repeated on the client and model
 * the same request passed through. Traffic itself is not a state to badge; it is what travels the
 * lanes and lights the cards it reaches.
 */
const Node = React.memo(function Node({ node, phase, isCompact, nowMs, skewMs, sources, tileRef, washRef, haloRef }: NodeProps) {
  const t = useT();
  const timeZone = useTimeZone();
  const ref = React.useRef<HTMLDivElement | null>(null);
  usePresenceMotion(ref, phase, 0, `0 ${ENTER_RISE_PX}px`);
  const setRef = React.useCallback((element: HTMLDivElement | null) => {
    ref.current = element;
    tileRef(element);
  }, [tileRef]);
  const face = nodeFace(node, sources, t);
  const rate = t('routing.rate', { count: node.count.toLocaleString('en') });
  const isResting = node.stage === 'target' && Boolean(node.cooldown && node.cooldown.until_at_ms > nowMs);
  const isRefusing = node.stage === 'target' && node.failures > 0 && !isResting;
  // A compact card shows its mark alone, so everything the wide card says is one focus or tap away,
  // through the console's shared tooltip layer.
  const readout = isCompact
    ? tipCard({
      heading: face.name,
      rows: [
        { value: face.meta || rate },
        ...(isResting && node.cooldown ? [{ value: cooldownUntilText(t, node.cooldown, skewMs, timeZone), tone: 'warn' as const }] : []),
        ...(isRefusing ? [{ value: t('routing.failed_count', { count: node.failures }), tone: 'danger' as const }] : []),
      ],
    })
    : {};
  return (
    <div
      ref={setRef}
      role="listitem"
      className={cn(styles['node'], isResting && styles['node-resting'])}
      data-testid={`routing-${node.stage}`}
      data-node={node.id}
      data-phase={phase}
      tabIndex={isCompact ? 0 : undefined}
      {...readout}
    >
      <span ref={haloRef} className={cn(wire['halo'], styles['card-halo'])} aria-hidden="true" />
      <span ref={washRef} className={cn(wire['wash'], styles['card-wash'])} aria-hidden="true" />
      <span className={cn(wire['tile'], styles['mark-well'])} aria-hidden="true">{face.mark}</span>
      {isCompact && (isResting || isRefusing) && (
        <span className={cn(styles['corner-mark'], isResting ? styles['corner-resting'] : styles['corner-refusing'])} aria-hidden="true" />
      )}
      <span className={styles['row-text']}>
        <span className={styles['row-name']} data-tip={face.name} data-tip-overflow="">{face.name}</span>
        {/* A phone hides the text from sight only (.plane-compact .row-text), so a screen reader still
            hears a credential's state and countdown. */}
        <span className={styles['row-meta']}>
          <span data-tip={face.meta || undefined} data-tip-overflow="">{face.meta || rate}</span>
          {isResting && node.cooldown && <CooldownLabel cooldown={node.cooldown} nowMs={nowMs} skewMs={skewMs} size="small" />}
          {isRefusing && <span className={styles['row-failures']}>{t('routing.failed_count', { count: node.failures })}</span>}
        </span>
      </span>
    </div>
  );
});
