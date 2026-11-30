import { isMotionReduced, subscribeMotionPreference } from '../../../utils/motionPreference';

import { MOTION_ROUTE, MOTION_ROUTE_GLOW, MOTION_ROUTE_LAND } from '../../../theme/themeConfig';
import type { UsageEvent } from '../../../types/usageEvents';

/**
 * The routing map's travelling requests: a short stroke of light leaves the
 * client, reaches the model it named, travels on to the credential CPA picked,
 * waits there while that credential answers, and comes back the way it went -
 * the sign-in showcase's pulse, driven by real traffic. A refused attempt
 * returns to the model and sets out again for the next credential CPA tried. Every request sets out in the map's one light, and
 * what comes back is the verdict - green for an answer, red for a refusal. The
 * lanes themselves stay neutral: the colour belongs to what travels them, never
 * to the connection.
 *
 * Two layouts share the player. The live map passes `clientId` and its own `lane`/`edge` keys, and a
 * request goes client -> model -> credential with the model as its hub. The sign-in showcase passes
 * neither, and a request goes model -> gateway -> credential on the `in:`/`out:` keys.
 *
 * Performance invariants:
 * - Node glow interpolation tracks active keyframes in memory rather than calling
 *   `getComputedStyle(element).opacity` or `getAnimations()`, either of which would force a
 *   style recalculation on every packet dock.
 * - Lane lengths come from the cubic's own geometry (`cubicLengthOf`) and are cached with their
 *   dasharray strings per path `d`, so frames make no SVG geometry queries and no redundant writes.
 */

/** At most this many requests replay from one read; the rest are already counted on the rows. */
export const MAX_REPLAYED_ROUTES = 8;
/** Requests on the map at once. A burst past it is skipped, never queued. */
export const MAX_LIVE_PACKETS = 16;
/** The gap between two requests of one read, so a burst reads as a sequence without lagging it. */
const ROUTE_STAGGER_MS = 70;
/** A hop from a client to its model, or back. */
const LANE_HOP_MS = Math.round(MOTION_ROUTE.duration * 0.85);
/** A hop from a model to a credential, or back. */
const EDGE_HOP_MS = MOTION_ROUTE.duration;
/** A refused request returns to the gateway quicker than an answer: nothing is carried back. */
const REFUSAL_HOP_MS = Math.round(MOTION_ROUTE.duration * 0.75);
/** How long a refusal shows at the credential before the request moves on. */
const REFUSAL_PAUSE_MS = 180;
/** The bright head of a travelling request, and the fainter tail it draws behind it, in pixels. */
const HEAD_PX = 18;
const TAIL_PX = 56;

export function holdFor(latencyMs: number): number {
  return Math.round(Math.min(480, Math.max(120, latencyMs / 20)));
}

/**
 * What a replay reads of a request: the live map passes its `RoutingRoute`s, the sign-in showcase a
 * scripted few. `clientId` is the tile a request leaves from and `modelId` the hub it passes; the
 * showcase, whose hub is the gateway, names its client tile as `modelId` and has no `clientId`.
 */
export interface PacketRoute {
  clientId?: string;
  modelId: string;
  attempts: ReadonlyArray<{ targetId: string; event: Pick<UsageEvent, 'latency_ms' | 'failed'> }>;
}

export type PacketTone = 'request' | 'success' | 'failure';

export interface PacketStage {
  /** The SVG group travelling requests are drawn in; it shares the lanes' coordinates. */
  layer: () => SVGGElement | null;
  path: (key: string) => SVGPathElement | null;
  /** A tile's light: the wash across it and the edge that brightens. */
  wash: (key: string) => HTMLElement | null;
  halo: (key: string) => HTMLElement | null;
  /** The gateway node, marked busy while any request is on the map; the live map has none. */
  gateway: () => HTMLElement | null;
  /**
   * The lane a hop travels: from a request's origin tile to its hub, and from the hub to a
   * credential. Defaults to the showcase's keys (`laneKey`, `edgeKey`), whose hub is the gateway.
   */
  lane?: (route: PacketRoute) => string;
  edge?: (route: PacketRoute, targetId: string) => string;
  /** A request docked at a node: the live map lets that node's card breathe. */
  onArrive?: (key: string) => void;
  classNames: {
    packet: string;
    packetHead: string;
    packetTail: string;
    gatewayBusy: string;
    washRequest: string;
    washSuccess: string;
    washFailure: string;
  };
}

export function laneKey(modelId: string): string {
  return `in:${modelId}`;
}

export function edgeKey(targetId: string): string {
  return `out:${targetId}`;
}

export const GATEWAY_NODE = 'gateway';

function easeInOutQuad(progress: number): number {
  return progress < 0.5 ? 2 * progress ** 2 : 1 - (-2 * progress + 2) ** 2 / 2;
}

const REQUEST_COLOR = 'var(--map-light)';
const VERDICT_COLORS: Record<Exclude<PacketTone, 'request'>, string> = {
  success: 'var(--success)',
  failure: 'var(--danger)',
};

interface Flight {
  packet: Packet;
  pathKey: string;
  isBack: boolean;
  startedAt: number;
  durationMs: number;
  resolve: (hasArrived: boolean) => void;
}

interface Packet {
  holder: SVGGElement;
  strokes: SVGPathElement[];
  appliedD: string;
  appliedDashKey: string;
}

interface GlowTrack {
  startedAt: number;
  from: number;
  peak: number;
  /** The glow running on the element, cancelled when the next one starts. */
  animation?: Animation;
}

interface PathGeometryCache {
  d: string;
  length: number;
  dashHead: string;
  dashTail: string;
}

const SVG_NS = 'http://www.w3.org/2000/svg';
const STROKE_PX = [HEAD_PX, TAIL_PX] as const;

function currentGlowOpacity(track: GlowTrack | undefined, now: number): number {
  if (!track) return 0;
  const elapsed = now - track.startedAt;
  const total = MOTION_ROUTE_GLOW.duration;
  if (!(elapsed > 0) || elapsed >= total) return 0;
  const riseEnd = total / 6;
  if (elapsed <= riseEnd) {
    const t = elapsed / riseEnd;
    return track.from + (track.peak - track.from) * t;
  }
  const decayT = (elapsed - riseEnd) / (total - riseEnd);
  return track.peak * (1 - decayT);
}

const CUBIC_PATH = /^M\s*(-?[\d.]+)[\s,]+(-?[\d.]+)\s*C\s*(-?[\d.]+)[\s,]+(-?[\d.]+)[\s,]+(-?[\d.]+)[\s,]+(-?[\d.]+)[\s,]+(-?[\d.]+)[\s,]+(-?[\d.]+)\s*$/;
// Five-point Gauss-Legendre nodes and weights on [0, 1].
const GAUSS_T = [0.0469100770, 0.2307653449, 0.5, 0.7692346551, 0.9530899230];
const GAUSS_W = [0.1184634425, 0.2393143352, 0.2844444444, 0.2393143352, 0.1184634425];

/**
 * The length of a lane drawn as one cubic Bezier ("M x y C x1 y1 x2 y2 x y"), by quadrature; any
 * other shape returns undefined and is measured by the browser. A lane that bends with a breathing
 * card changes every frame, and the browser's `getTotalLength` is far too slow to call that often.
 */
export function cubicLengthOf(d: string): number | undefined {
  const match = CUBIC_PATH.exec(d);
  if (!match) return undefined;
  const [x0, y0, x1, y1, x2, y2, x3, y3] = match.slice(1).map(Number);
  let length = 0;
  for (let index = 0; index < GAUSS_T.length; index++) {
    const t = GAUSS_T[index];
    const u = 1 - t;
    const dx = 3 * u * u * (x1 - x0) + 6 * u * t * (x2 - x1) + 3 * t * t * (x3 - x2);
    const dy = 3 * u * u * (y1 - y0) + 6 * u * t * (y2 - y1) + 3 * t * t * (y3 - y2);
    length += GAUSS_W[index] * Math.hypot(dx, dy);
  }
  return length;
}

export function createPacketPlayer(stage: PacketStage) {
  const flights = new Set<Flight>();
  const animations = new Set<Animation>();
  const timers = new Set<ReturnType<typeof setTimeout>>();
  const waits = new Map<ReturnType<typeof setTimeout>, () => void>();
  const packets = new Set<Packet>();
  const glowTracks = new WeakMap<HTMLElement, GlowTrack>();
  const pathGeometry = new WeakMap<SVGPathElement, PathGeometryCache>();

  let frame = 0;
  let inFlight = 0;
  let isDisposed = false;
  let generation = 0;
  const isCurrent = (trip: number) => !isDisposed && trip === generation;

  const track = (animation: Animation): Promise<void> => {
    animations.add(animation);
    return animation.finished.then(() => { animations.delete(animation); }, () => { animations.delete(animation); });
  };
  const wait = (ms: number) => new Promise<void>((resolve) => {
    const timer = setTimeout(() => { waits.delete(timer); resolve(); }, ms);
    waits.set(timer, resolve);
  });

  const setBusy = () => stage.gateway()?.classList.toggle(stage.classNames.gatewayBusy, inFlight > 0 && !isDisposed);

  const glow = (element: HTMLElement, peak: number) => {
    if (typeof element.animate !== 'function') return;
    const now = performance.now();
    const previous = glowTracks.get(element);
    const from = currentGlowOpacity(previous, now);
    const targetPeak = Math.max(from, peak);
    // The previous glow is known, so it is cancelled directly: `getAnimations()` would flush style.
    previous?.animation?.cancel();
    const animation = element.animate(
      [
        { opacity: from, easing: MOTION_ROUTE_LAND.easing },
        { opacity: targetPeak, offset: 1 / 6, easing: MOTION_ROUTE_GLOW.easing },
        { opacity: 0 },
      ],
      { duration: MOTION_ROUTE_GLOW.duration },
    );
    glowTracks.set(element, { startedAt: now, from, peak: targetPeak, animation });
    void track(animation);
  };

  const acknowledge = (key: string, tone: PacketTone, isWashed = true) => {
    stage.onArrive?.(key);
    const halo = stage.halo(key);
    if (halo) glow(halo, 0.85);
    const wash = stage.wash(key);
    if (wash && isWashed) {
      const { washRequest, washSuccess, washFailure } = stage.classNames;
      wash.classList.remove(washRequest, washSuccess, washFailure);
      wash.classList.add(tone === 'success' ? washSuccess : tone === 'failure' ? washFailure : washRequest);
      wash.dataset.tone = tone;
      glow(wash, 1);
    }
  };

  const measurePath = (path: SVGPathElement): PathGeometryCache | null => {
    const d = path.getAttribute('d') ?? '';
    if (!d) return null;
    const cached = pathGeometry.get(path);
    if (cached && cached.d === d) return cached;
    const length = cubicLengthOf(d) ?? (typeof path.getTotalLength === 'function' ? path.getTotalLength() : 0);
    if (!(length > 0)) return null;
    const gap = (length + 2 * TAIL_PX).toFixed(1);
    const entry: PathGeometryCache = {
      d,
      length,
      dashHead: `${HEAD_PX} ${gap}`,
      dashTail: `${TAIL_PX} ${gap}`,
    };
    pathGeometry.set(path, entry);
    return entry;
  };

  const tick = (now: number) => {
    frame = 0;
    for (const flight of flights) {
      const path = stage.path(flight.pathKey);
      const geometry = path ? measurePath(path) : null;
      if (!geometry) {
        flights.delete(flight);
        flight.resolve(false);
        continue;
      }
      const { d, length, dashHead, dashTail } = geometry;
      const progress = Math.min(1, Math.max(0, (now - flight.startedAt) / flight.durationMs));
      const travelled = easeInOutQuad(progress) * (length + TAIL_PX);
      const packet = flight.packet;
      if (packet.appliedD !== d) {
        packet.strokes[0].setAttribute('d', d);
        packet.strokes[1].setAttribute('d', d);
        packet.appliedD = d;
      }
      if (packet.appliedDashKey !== dashHead) {
        packet.strokes[0].style.strokeDasharray = dashHead;
        packet.strokes[1].style.strokeDasharray = dashTail;
        packet.appliedDashKey = dashHead;
      }
      for (let index = 0; index < STROKE_PX.length; index++) {
        const dash = STROKE_PX[index];
        const offset = flight.isBack ? travelled - length : dash - travelled;
        packet.strokes[index].style.strokeDashoffset = offset.toFixed(1);
      }
      if (progress >= 1) {
        flights.delete(flight);
        flight.resolve(true);
      }
    }
    if (flights.size > 0 && !isDisposed) frame = requestAnimationFrame(tick);
  };

  const fly = (trip: number, packet: Packet, pathKey: string, color: string, isBack: boolean, durationMs: number): Promise<boolean> => {
    if (!isCurrent(trip) || !stage.path(pathKey)) return Promise.resolve(false);
    packet.holder.style.setProperty('--packet-color', color);
    return new Promise<boolean>((resolve) => {
      flights.add({ packet, pathKey, isBack, startedAt: performance.now(), durationMs, resolve });
      if (!frame) frame = requestAnimationFrame(tick);
    });
  };

  const launch = (): Packet | undefined => {
    const layer = stage.layer();
    if (!layer) return undefined;
    const holder = document.createElementNS(SVG_NS, 'g');
    holder.setAttribute('class', stage.classNames.packet);
    const strokes = [stage.classNames.packetHead, stage.classNames.packetTail].map((className) => {
      const stroke = document.createElementNS(SVG_NS, 'path');
      stroke.setAttribute('class', className);
      return stroke;
    });
    holder.append(strokes[1], strokes[0]);
    layer.appendChild(holder);
    const packet: Packet = { holder, strokes, appliedD: '', appliedDashKey: '' };
    packets.add(packet);
    return packet;
  };

  const land = (packet: Packet) => {
    packet.holder.remove();
    packets.delete(packet);
  };

  const replay = async (route: PacketRoute) => {
    const trip = generation;
    const packet = launch();
    if (!packet) return;
    inFlight++;
    setBusy();
    // The live map's hub is the request's model; the showcase's is the gateway. On the live map a
    // verdict belongs to the credential alone: the model and client the packet returns through only
    // catch its light, while the packet itself still carries the verdict's colour home.
    const origin = route.clientId ?? route.modelId;
    const hub = route.clientId ? route.modelId : GATEWAY_NODE;
    const passing = (tone: PacketTone): PacketTone => (route.clientId ? 'request' : tone);
    try {
      const home = stage.lane ? stage.lane(route) : laneKey(route.modelId);
      acknowledge(origin, 'request');
      if (!(await fly(trip, packet, home, REQUEST_COLOR, false, LANE_HOP_MS))) return;
      acknowledge(hub, 'request');

      for (let index = 0; index < route.attempts.length; index++) {
        const attempt = route.attempts[index];
        const edge = stage.edge ? stage.edge(route, attempt.targetId) : edgeKey(attempt.targetId);
        if (!(await fly(trip, packet, edge, REQUEST_COLOR, false, EDGE_HOP_MS))) return;
        acknowledge(attempt.targetId, 'request', false);
        await wait(holdFor(attempt.event.latency_ms));
        if (!isCurrent(trip)) return;
        const isLast = index === route.attempts.length - 1;
        if (attempt.event.failed) {
          acknowledge(attempt.targetId, 'failure');
          await wait(REFUSAL_PAUSE_MS);
          if (!isCurrent(trip)) return;
          if (!isLast) {
            if (!(await fly(trip, packet, edge, VERDICT_COLORS.failure, true, REFUSAL_HOP_MS))) return;
            acknowledge(hub, passing('failure'));
            continue;
          }
        } else {
          acknowledge(attempt.targetId, 'success');
        }
        const tone = attempt.event.failed ? 'failure' : 'success';
        if (!(await fly(trip, packet, edge, VERDICT_COLORS[tone], true, EDGE_HOP_MS))) return;
        acknowledge(hub, passing(tone));
        if (!(await fly(trip, packet, home, VERDICT_COLORS[tone], true, LANE_HOP_MS))) return;
        acknowledge(origin, passing(tone));
        break;
      }
    } finally {
      inFlight--;
      setBusy();
      land(packet);
    }
  };

  const halt = () => {
    generation++;
    if (frame) cancelAnimationFrame(frame);
    frame = 0;
    for (const flight of flights) flight.resolve(false);
    flights.clear();
    for (const timer of timers) clearTimeout(timer);
    timers.clear();
    for (const [timer, resolve] of waits) {
      clearTimeout(timer);
      resolve();
    }
    waits.clear();
    for (const animation of animations) animation.cancel();
    animations.clear();
    for (const packet of packets) packet.holder.remove();
    packets.clear();
    stage.gateway()?.classList.remove(stage.classNames.gatewayBusy);
  };
  const isPageHidden = () => typeof document !== 'undefined' && document.visibilityState === 'hidden';
  const onVisibilityChange = () => {
    if (isPageHidden()) halt();
  };
  if (typeof document !== 'undefined') document.addEventListener('visibilitychange', onVisibilityChange);
  const unsubscribeMotion = subscribeMotionPreference(() => {
    if (isMotionReduced()) halt();
  });

  return {
    play(routes: readonly PacketRoute[]) {
      if (isDisposed || isPageHidden() || isMotionReduced()) return;
      // Only a request whose every lane is drawn can make its trip, so the limit counts those alone.
      const playable = routes.filter((route) =>
        stage.path(stage.lane ? stage.lane(route) : laneKey(route.modelId))
        && route.attempts.every((attempt) => stage.path(stage.edge ? stage.edge(route, attempt.targetId) : edgeKey(attempt.targetId))));
      playable.slice(-MAX_REPLAYED_ROUTES).forEach((route, index) => {
        const timer = setTimeout(() => {
          timers.delete(timer);
          if (isDisposed || isPageHidden() || isMotionReduced() || inFlight >= MAX_LIVE_PACKETS) return;
          void replay(route);
        }, index * ROUTE_STAGGER_MS);
        timers.add(timer);
      });
    },
    dispose() {
      isDisposed = true;
      unsubscribeMotion();
      if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', onVisibilityChange);
      halt();
    },
  };
}
