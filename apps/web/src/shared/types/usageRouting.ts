import { eventClientId } from './clientAgents';
import { DEFAULT_TPS_CALCULATION_MODE, type TpsCalculationMode } from './tpsCalculation';
import { cacheRateParts, eventTokensPerSecond } from './usageEventMetrics';
import type { UsageEvent } from './usageEvents';

/**
 * The live routing panel's wire types and the pure topology drawn from them: the clients that
 * called in the last minute, the models they named, and the credentials CPA sent each attempt to.
 *
 * The panel holds a rolling minute of attempts in the browser. CPA writes one
 * request record per attempt, so a record is a route a request actually took,
 * and several records sharing a request id are one request CPA moved to another
 * credential. The server answers the whole minute once and then only what was
 * recorded since (`after`); the browser ages records out on its own clock, which
 * is what lets a row leave the moment its last request turns a minute old rather
 * than at the next read.
 */

export interface UsageRoutingCooldown {
  auth_index: string;
  provider: string;
  status_code?: number;
  quota_exceeded: boolean;
  until_at_ms: number;
}

export interface UsageRoutingResponse {
  as_of_ms: number;
  window_ms: number;
  /** Attempts, newest first. */
  records: UsageEvent[];
  /** The window held more attempts than one read returns; the oldest were left out. */
  has_more: boolean;
  cooldowns: UsageRoutingCooldown[];
}

/** An attempt belongs to the minute it finished in, whenever it started. */
export function finishedAt(event: Pick<UsageEvent, 'timestamp_ms' | 'latency_ms'>): number {
  return event.timestamp_ms + Math.max(0, event.latency_ms || 0);
}

/**
 * Folds one read into the rolling window.
 *
 * A full read (`isIncremental` false) replaces the window: it is the server's
 * whole minute. An incremental read adds what was recorded since; a record the
 * window already holds is replaced by the newer projection of it.
 */
export function mergeRoutingRecords(
  previous: ReadonlyMap<number, UsageEvent> | undefined,
  records: readonly UsageEvent[],
  isIncremental: boolean,
): Map<number, UsageEvent> {
  const next = new Map(isIncremental && previous ? previous : []);
  for (const record of records) next.set(record.id, record);
  return next;
}

/** The records still inside the window at `nowMs`. */
export function liveRecords(records: ReadonlyMap<number, UsageEvent>, nowMs: number, windowMs: number): UsageEvent[] {
  const from = nowMs - windowMs;
  return [...records.values()].filter((record) => finishedAt(record) >= from);
}

/** Drops records that left the window, so a long-open dashboard holds a minute, not a day. */
export function pruneRoutingRecords(records: ReadonlyMap<number, UsageEvent>, nowMs: number, windowMs: number): Map<number, UsageEvent> {
  return new Map(liveRecords(records, nowMs, windowMs).map((record) => [record.id, record]));
}

export function newestRecordIdOf(records: ReadonlyMap<number, UsageEvent> | readonly UsageEvent[]): number | undefined {
  let newest: number | undefined;
  for (const record of records.values()) if (newest === undefined || record.id > newest) newest = record.id;
  return newest;
}

/** The model a caller asked for: the alias it named, else the model. */
export function callModelOf(event: Pick<UsageEvent, 'model' | 'model_alias'>): string {
  return event.model_alias?.trim() || event.model?.trim() || '';
}

export function modelIdOf(event: Pick<UsageEvent, 'model' | 'model_alias'>): string {
  return `model:${callModelOf(event)}`;
}

/** The client program a record names; a caller without a recognisable User-Agent is one `unknown` client. */
export function clientKeyOf(event: Pick<UsageEvent, 'client_agent'>): string {
  return eventClientId(event) ?? UNKNOWN_CLIENT;
}

export const UNKNOWN_CLIENT = 'unknown';

export function clientIdOf(event: Pick<UsageEvent, 'client_agent'>): string {
  return `client:${clientKeyOf(event)}`;
}

/** A credential is the runtime auth index CPA reported, else the provider that answered. */
export function targetIdOf(event: Pick<UsageEvent, 'auth_index' | 'provider'>): string {
  return event.auth_index?.trim() ? `auth:${event.auth_index.trim()}` : `provider:${event.provider || ''}`;
}

export interface RoutingAttempt {
  event: UsageEvent;
  targetId: string;
}

/** One logical request: its attempts in the order CPA made them. */
export interface RoutingRoute {
  key: string;
  requestId?: string;
  clientId: string;
  modelId: string;
  attempts: RoutingAttempt[];
  /** The newest record id of the route, which is what orders arrivals. */
  lastId: number;
  isFailed: boolean;
  isRerouted: boolean;
}

/**
 * Groups attempts into requests, newest first. A record without a request id is
 * a request of its own; attempts inside a request are in record order, which is
 * the order CPA reported them in.
 */
export function groupRoutes(records: readonly UsageEvent[]): RoutingRoute[] {
  const groups = new Map<string, UsageEvent[]>();
  for (const record of records) {
    const key = record.request_id?.trim() ? `req:${record.request_id.trim()}` : `rec:${record.id}`;
    const group = groups.get(key);
    if (group) group.push(record);
    else groups.set(key, [record]);
  }
  const routes: RoutingRoute[] = [];
  for (const [key, events] of groups) {
    events.sort((left, right) => left.id - right.id);
    const last = events[events.length - 1];
    routes.push({
      key,
      requestId: events[0].request_id?.trim() || undefined,
      clientId: clientIdOf(events[0]),
      modelId: modelIdOf(events[0]),
      attempts: events.map((event) => ({ event, targetId: targetIdOf(event) })),
      lastId: last.id,
      isFailed: last.failed,
      isRerouted: events.length > 1,
    });
  }
  return routes.sort((left, right) => right.lastId - left.lastId);
}


export type RoutingStage = 'client' | 'model' | 'target';

/**
 * One node of the map. A client or a model counts requests (what a caller sent); a credential counts
 * attempts (what CPA sent it), so a request CPA moved on counts once on the left and once per
 * credential it reached on the right.
 */
export interface RoutingNode {
  id: string;
  stage: RoutingStage;
  /** Requests (client, model) or attempts (credential) that finished in the window. */
  count: number;
  /**
   * Attempts a credential refused. A client or model counts requests whose newest attempt so far
   * failed, which a retry still running may yet recover; the map shows failures on credentials only.
   */
  failures: number;
  lastAtMs: number;
  latencyMs: number;
  /** The newest record behind the node, which is what names it. */
  sample: UsageEvent;
  cooldown?: UsageRoutingCooldown;
}

/** A link between two drawn nodes of neighbouring stages and the traffic it carried this minute. */
export interface RoutingEdge {
  id: string;
  from: string;
  to: string;
  count: number;
}

export interface RoutingTopology {
  clients: RoutingNode[];
  models: RoutingNode[];
  targets: RoutingNode[];
  edges: RoutingEdge[];
  /** Requests and attempts in the window; with a one-minute window both are per-minute rates. */
  requests: number;
  attempts: number;
  /** Nodes past the drawn limit, per stage, folded into one count each. */
  hidden: Record<RoutingStage, number>;
}

/** The window's throughput figures the card's header reads beside its request count. */
export interface RoutingPulse {
  tokens: number;
  /** Output tokens per second across the window's measurable attempts; null when none was. */
  tps: number | null;
  /** Cache hits over prompt tokens across the window (0..100); null without prompt tokens. */
  cacheRate: number | null;
}

/**
 * Sums the window's attempts into one reading each. TPS honours the operator's calculation mode and
 * weighs each attempt by its own measured duration, so one tiny reply cannot outvote a long stream;
 * the cache rate sums hits and prompts rather than averaging per-attempt percentages.
 */
export function routingPulse(
  records: readonly UsageEvent[],
  mode: TpsCalculationMode = DEFAULT_TPS_CALCULATION_MODE,
): RoutingPulse {
  let tokens = 0;
  let cached = 0;
  let prompt = 0;
  let rated = 0;
  let ratedMs = 0;
  for (const record of records) {
    tokens += Math.max(0, record.tokens?.total ?? 0);
    const parts = cacheRateParts(record.tokens);
    if (parts) {
      cached += parts.cached;
      prompt += parts.prompt;
    }
    const { tps } = eventTokensPerSecond(record, mode);
    if (tps === null) continue;
    const durationMs = mode === 'include_ttft' ? record.latency_ms : record.latency_ms - (record.ttft_ms ?? 0);
    rated += tps * durationMs;
    ratedMs += durationMs;
  }
  return {
    tokens,
    tps: ratedMs > 0 ? rated / ratedMs : null,
    cacheRate: prompt > 0 ? (cached / prompt) * 100 : null,
  };
}

/** Four nodes a column: the map keeps one height (`routingLayout.ts`), so the board never moves. */
export const MAX_DRAWN_PER_STAGE = 4;

/** A link's key. The endpoints travel with the link, so the key is never split back apart. */
export function edgeIdOf(from: string, to: string): string {
  return JSON.stringify([from, to]);
}

interface Tally {
  node: RoutingNode;
  latencyTotal: number;
}

function tally(nodes: Map<string, Tally>, id: string, stage: RoutingStage, event: UsageEvent, isFailed: boolean) {
  const finished = finishedAt(event);
  const entry = nodes.get(id);
  if (!entry) {
    nodes.set(id, {
      node: { id, stage, count: 1, failures: isFailed ? 1 : 0, lastAtMs: finished, latencyMs: event.latency_ms, sample: event },
      latencyTotal: event.latency_ms,
    });
    return;
  }
  const { node } = entry;
  node.count += 1;
  node.failures += isFailed ? 1 : 0;
  entry.latencyTotal += event.latency_ms;
  node.latencyMs = Math.round(entry.latencyTotal / node.count);
  node.lastAtMs = Math.max(node.lastAtMs, finished);
  if (event.id > node.sample.id) node.sample = event;
}

function nameOf(node: RoutingNode): string {
  if (node.stage === 'client') return clientKeyOf(node.sample);
  if (node.stage === 'model') return callModelOf(node.sample);
  return `${node.sample.provider}\u0000${node.id}`;
}

/**
 * Orders the three columns so links cross as little as they can.
 *
 * Each column starts in name order and is then sorted by the mean position of the nodes it links to
 * in the neighbouring column (the barycentre heuristic), down the map and back up, twice. Positions
 * are unweighted: the layout follows who talks to whom, never how much, so a count overtaking
 * another does not reshuffle the map every read. Ties keep name order, so the result is stable.
 */
function orderColumns(columns: RoutingNode[][], edges: readonly RoutingEdge[]): RoutingNode[][] {
  const neighbours = new Map<string, string[]>();
  for (const edge of edges) {
    (neighbours.get(edge.from) ?? neighbours.set(edge.from, []).get(edge.from)!).push(edge.to);
    (neighbours.get(edge.to) ?? neighbours.set(edge.to, []).get(edge.to)!).push(edge.from);
  }
  const ordered = columns.map((column) => [...column].sort((left, right) => nameOf(left).localeCompare(nameOf(right))));
  const sortBy = (column: RoutingNode[], reference: RoutingNode[]) => {
    const position = new Map(reference.map((node, index) => [node.id, index]));
    const current = new Map(column.map((node, index) => [node.id, index]));
    const centre = (node: RoutingNode) => {
      const linked = (neighbours.get(node.id) ?? []).filter((id) => position.has(id));
      if (linked.length === 0) return current.get(node.id)!;
      return linked.reduce((sum, id) => sum + position.get(id)!, 0) / linked.length;
    };
    const centres = new Map(column.map((node) => [node.id, centre(node)]));
    column.sort((left, right) => centres.get(left.id)! - centres.get(right.id)! || current.get(left.id)! - current.get(right.id)!);
  };
  for (let sweep = 0; sweep < 2; sweep++) {
    for (let index = 1; index < ordered.length; index++) sortBy(ordered[index], ordered[index - 1]);
    for (let index = ordered.length - 2; index >= 0; index--) sortBy(ordered[index], ordered[index + 1]);
  }
  for (let index = 1; index < ordered.length; index++) sortBy(ordered[index], ordered[index - 1]);
  return ordered;
}

/** One recorded request's client, model and a credential it reached: a path the map can draw whole. */
interface RoutingChain {
  clientId: string;
  targetId: string;
  /** Attempts that took this exact path in the window. */
  count: number;
  lastId: number;
}

/**
 * Builds the map from the window's attempts: who called (client), what they named (model), and
 * which credential or provider CPA sent each attempt to.
 *
 * The models are chosen first, by volume and recency. Every drawn model then keeps one whole chain it
 * really took - a client and a credential from the same recorded request - because a card with a lane
 * in and none out, or the reverse, reads as a wire that broke. One endpoint per model and side always
 * fits in the four a column holds, so those chains are picked first: a model whose endpoint pair is
 * already kept adds nothing, then the chain that needs the fewest new endpoints wins, preferring the
 * one whose endpoints the columns would draw on volume anyway, so the map does not reshuffle for a
 * quiet model's sake. The rest of each column is filled in the existing order - a resting credential
 * first, then volume - among the clients and credentials that reach a drawn model, so no card stands
 * without a lane. A credential past a refusal is therefore drawn when it fits, but it never takes the
 * slot a drawn model's only credential needs. A link is drawn between drawn nodes only; its count is
 * what it carried this minute.
 */
export function buildRoutingTopology(
  records: readonly UsageEvent[],
  cooldowns: readonly UsageRoutingCooldown[],
  nowMs: number,
): RoutingTopology {
  const routes = groupRoutes(records);
  const clients = new Map<string, Tally>();
  const models = new Map<string, Tally>();
  const targets = new Map<string, Tally>();
  const edgeCounts = new Map<string, RoutingEdge>();
  const bump = (from: string, to: string) => {
    const id = edgeIdOf(from, to);
    const edge = edgeCounts.get(id);
    if (edge) edge.count += 1;
    else edgeCounts.set(id, { id, from, to, count: 1 });
  };

  for (const route of routes) {
    const last = route.attempts[route.attempts.length - 1].event;
    tally(clients, route.clientId, 'client', last, route.isFailed);
    tally(models, route.modelId, 'model', last, route.isFailed);
    bump(route.clientId, route.modelId);
    for (const attempt of route.attempts) {
      tally(targets, attempt.targetId, 'target', attempt.event, attempt.event.failed);
      bump(route.modelId, attempt.targetId);
    }
  }

  const resting = new Map<string, UsageRoutingCooldown>();
  for (const cooldown of cooldowns) {
    if (cooldown.until_at_ms > nowMs) resting.set(`auth:${cooldown.auth_index}`, cooldown);
  }

  const busiest = (left: RoutingNode, right: RoutingNode) => right.count - left.count || right.lastAtMs - left.lastAtMs;
  /** A column in the order it is drawn: what is pinned first, then volume and recency. */
  const priority = (nodes: Map<string, Tally>, isPinned: (node: RoutingNode) => boolean = () => false) => {
    const all = [...nodes.values()].map((entry) => entry.node).sort(busiest);
    return [...all.filter(isPinned), ...all.filter((node) => !isPinned(node))];
  };
  const drawnModels = priority(models).slice(0, MAX_DRAWN_PER_STAGE);
  const drawnModelIds = new Set(drawnModels.map((node) => node.id));

  // The chains the drawn models stand on, one entry per client and credential a single request took.
  const modelChains = new Map<string, Map<string, RoutingChain>>();
  for (const route of routes) {
    if (!drawnModelIds.has(route.modelId)) continue;
    let chains = modelChains.get(route.modelId);
    if (!chains) modelChains.set(route.modelId, (chains = new Map()));
    for (const attempt of route.attempts) {
      const key = edgeIdOf(route.clientId, attempt.targetId);
      const chain = chains.get(key);
      if (chain) {
        chain.count += 1;
        chain.lastId = Math.max(chain.lastId, attempt.event.id);
      } else {
        chains.set(key, { clientId: route.clientId, targetId: attempt.targetId, count: 1, lastId: attempt.event.id });
      }
    }
  }
  const chains = [...modelChains.values()].flatMap((perModel) => [...perModel.values()]);
  const reachedClients = new Set(chains.map((chain) => chain.clientId));
  const reachedTargets = new Set(chains.map((chain) => chain.targetId));

  const clientOrder = priority(clients);
  const targetOrder = priority(targets);
  const clientsInOrder = clientOrder.filter((node) => reachedClients.has(node.id));
  const targetsInOrder = priority(targets, (node) => resting.has(node.id)).filter((node) => reachedTargets.has(node.id));

  // The columns' own order, so the chain a drawn model keeps is the one they would draw anyway.
  const positions = (nodes: RoutingNode[]) => new Map(nodes.map((node, index) => [node.id, index]));
  const clientPosition = positions(clientOrder);
  const targetPosition = positions(targetOrder);
  const keptClients = new Set<string>();
  const keptTargets = new Set<string>();
  const missing = (chain: RoutingChain) => (keptClients.has(chain.clientId) ? 0 : 1) + (keptTargets.has(chain.targetId) ? 0 : 1);
  const columnPosition = (chain: RoutingChain) => clientPosition.get(chain.clientId)! + targetPosition.get(chain.targetId)!;
  for (const model of drawnModels) {
    // A model whose chain already stands whole needs nothing more: reserving another endpoint for it
    // would spend a slot the column can fill with its own order, and crowd out a resting credential.
    const candidates = [...(modelChains.get(model.id)?.values() ?? [])];
    if (candidates.length === 0 || candidates.some((chain) => missing(chain) === 0)) continue;
    const [chain] = candidates.sort((left, right) => missing(left) - missing(right)
      || columnPosition(left) - columnPosition(right)
      || right.count - left.count
      || right.lastId - left.lastId);
    keptClients.add(chain.clientId);
    keptTargets.add(chain.targetId);
  }

  /** What a drawn model needs comes first, then the column fills in its own order. */
  const draw = (ordered: RoutingNode[], kept: Set<string>) => [
    ...ordered.filter((node) => kept.has(node.id)),
    ...ordered.filter((node) => !kept.has(node.id)),
  ].slice(0, MAX_DRAWN_PER_STAGE);
  const drawnClients = draw(clientsInOrder, keptClients);
  const drawnTargets = draw(targetsInOrder, keptTargets).map((node) => ({ ...node, cooldown: resting.get(node.id) }));

  const isDrawn = new Set([...drawnClients, ...drawnModels, ...drawnTargets].map((node) => node.id));
  const edges: RoutingEdge[] = [];
  for (const edge of edgeCounts.values()) {
    if (isDrawn.has(edge.from) && isDrawn.has(edge.to)) edges.push(edge);
  }
  const [orderedClients, orderedModels, orderedTargets] = orderColumns([drawnClients, drawnModels, drawnTargets], edges);

  return {
    clients: orderedClients,
    models: orderedModels,
    targets: orderedTargets,
    edges,
    requests: routes.length,
    attempts: records.length,
    hidden: {
      client: clients.size - drawnClients.length,
      model: models.size - drawnModels.length,
      target: targets.size - drawnTargets.length,
    },
  };
}

/**
 * The routes that gained an attempt past `seenId`, oldest first, so the map
 * replays them in the order they happened. Without a `seenId` nothing replays:
 * the panel opening is not the moment those requests ran.
 */
export function arrivedRoutes(routes: readonly RoutingRoute[], seenId: number | undefined): RoutingRoute[] {
  if (seenId === undefined) return [];
  return routes.filter((route) => route.lastId > seenId).sort((left, right) => left.lastId - right.lastId);
}

/**
 * The routes whose last attempt finished at or after `sinceMs` (server clock).
 *
 * A request that finished while the reader could not see the page is not "now", however late the
 * read that brings it lands: the live stream is closed while the tab is hidden, so the read on return
 * carries everything that ran in the meantime, and replaying it would play the time away at speed.
 */
export function routesFinishedSince(routes: readonly RoutingRoute[], sinceMs: number): RoutingRoute[] {
  return routes.filter((route) => route.attempts.some((attempt) => finishedAt(attempt.event) >= sinceMs));
}

export type PresencePhase = 'entering' | 'present' | 'exiting';

export interface Presence<T> {
  key: string;
  item: T;
  phase: PresencePhase;
}

/**
 * Reconciles what is on screen with what should be, so a node or a link can animate out before it
 * is removed.
 *
 * A key that is new enters; one still wanted stays (and takes the newest item); one no longer
 * wanted keeps its last item and exits in the place it was, so the nodes around it close the gap
 * only once it has gone. A key that returns while it is still exiting is simply present again.
 */
export function reconcilePresence<T>(
  previous: readonly Presence<T>[],
  next: readonly T[],
  keyOf: (item: T) => string,
): Presence<T>[] {
  const wanted = new Set(next.map(keyOf));
  const previousKeys = new Set(previous.map((entry) => entry.key));
  const result: Presence<T>[] = next.map((item) => {
    const key = keyOf(item);
    return { key, item, phase: previousKeys.has(key) ? 'present' : 'entering' };
  });
  // An exiting entry goes back right after the nearest entry that preceded it
  // and is still on screen, so it leaves from the place the reader saw it.
  previous.forEach((entry, index) => {
    if (wanted.has(entry.key)) return;
    let position = 0;
    for (let cursor = index - 1; cursor >= 0; cursor--) {
      const found = result.findIndex((other) => other.key === previous[cursor].key);
      if (found >= 0) {
        position = found + 1;
        break;
      }
    }
    result.splice(position, 0, { key: entry.key, item: entry.item, phase: 'exiting' });
  });
  return result;
}
