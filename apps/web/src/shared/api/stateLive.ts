import { getAppConfig } from '../types/config';
import type { ConfigScalars } from '../types/configManagement';
import type { ManagementOAuthModelAlias } from '../types/managementOAuthModelAlias';
import type { ProviderErrorRule } from '../types/providers';
import { createPageActivityMonitor, UNAVAILABLE_RETRY_MS, type LiveChannelState } from './liveChannel';
import { registerTestResetter } from '../utils/testReset';

export type StateLiveEventType = 'ready' | 'state_sync' | 'sync_error';

export interface SafeProviderStatusItem {
  id: string;
  family: string;
  auth_index?: string;
  disabled: boolean;
}

export interface SafeAuthFileStatusItem {
  name: string;
  auth_index?: string;
  disabled: boolean;
}

export interface SafeProjectedStateSnapshot {
  revision: string;
  stored_layout: string;
  scalars: ConfigScalars;
  supported_keys: string[];
  client_keys_total: number;
  provider_statuses: SafeProviderStatusItem[];
  auth_file_statuses: SafeAuthFileStatusItem[];
  oauth_model_aliases: Record<string, ManagementOAuthModelAlias[]>;
  oauth_excluded_models: Record<string, string[]>;
  oauth_request_scoped_errors?: Record<string, ProviderErrorRule[]>;
}

export interface StateEnvelope<T> {
  version: number;
  data: T;
}

export interface StateLiveChannelsInfo {
  state?: boolean;
  usage?: boolean;
  updates?: boolean;
}

export interface StateSyncEvent {
  type: StateLiveEventType;
  version: number;
  scopes?: string[];
  code?: string;
  error?: string;
  data?: SafeProjectedStateSnapshot;
  channels?: StateLiveChannelsInfo;
  timestamp_ms?: number;
}

export type MultiplexedSignalName = 'usage' | 'updates';

export interface MultiplexedSignalListener<TName extends MultiplexedSignalName = MultiplexedSignalName> {
  onSignal: (signal: 'ready' | TName) => void;
  onState?: (state: LiveChannelState) => void;
}

export interface StateLiveListener {
  onEvent: (event: StateSyncEvent) => void;
  onState?: (state: LiveChannelState) => void;
}

export interface MinimalEventSource {
  readonly readyState: number;
  addEventListener: (type: string, listener: (event: MessageEvent<string> | Event) => void) => void;
  close: () => void;
}

export interface StateLiveChannelDeps {
  createSource: (url: string) => MinimalEventSource;
  url: () => string;
  isVisible: () => boolean;
  onVisibilityChange: (handler: () => void) => () => void;
  setTimer: (handler: () => void, ms: number) => unknown;
  clearTimer: (timer: unknown) => void;
}

const EVENT_SOURCE_CLOSED = 2;

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function isStringArray(value: unknown): value is string[] {
  return Array.isArray(value) && value.every((item) => typeof item === 'string');
}

function parseSafeSnapshot(raw: unknown): SafeProjectedStateSnapshot | undefined {
  if (!isRecord(raw) || !isRecord(raw.scalars)) return undefined;
  const statuses: SafeProviderStatusItem[] = [];
  if (Array.isArray(raw.provider_statuses)) {
    for (const item of raw.provider_statuses) {
      if (isRecord(item) && typeof item.id === 'string' && typeof item.family === 'string' && typeof item.disabled === 'boolean') {
        statuses.push({
          id: item.id,
          family: item.family,
          ...(typeof item.auth_index === 'string' && item.auth_index !== ''
            ? { auth_index: item.auth_index }
            : {}),
          disabled: item.disabled,
        });
      }
    }
  }
  const oauthAliases: Record<string, ManagementOAuthModelAlias[]> = {};
  if (isRecord(raw.oauth_model_aliases)) {
    for (const [provider, entries] of Object.entries(raw.oauth_model_aliases)) {
      if (Array.isArray(entries)) {
        oauthAliases[provider] = entries.filter(
          (entry): entry is ManagementOAuthModelAlias =>
            isRecord(entry) && typeof entry.name === 'string' && typeof entry.alias === 'string',
        );
      }
    }
  }
  const oauthExcluded: Record<string, string[]> = {};
  if (isRecord(raw.oauth_excluded_models)) {
    for (const [provider, rules] of Object.entries(raw.oauth_excluded_models)) {
      if (isStringArray(rules)) {
        oauthExcluded[provider] = rules;
      }
    }
  }
  let oauthErrorRules: Record<string, ProviderErrorRule[]> | undefined;
  if (isRecord(raw.oauth_request_scoped_errors)) {
    oauthErrorRules = {};
    for (const [provider, rules] of Object.entries(raw.oauth_request_scoped_errors)) {
      if (!Array.isArray(rules)) continue;
      const parsed: ProviderErrorRule[] = [];
      for (const entry of rules) {
        if (!isRecord(entry) || typeof entry.status !== 'number' || typeof entry.action !== 'string') continue;
        parsed.push({
          status: entry.status,
          action: entry.action,
          ...(isStringArray(entry.match) && entry.match.length > 0 ? { match: entry.match } : {}),
          ...(isStringArray(entry.match_regex) && entry.match_regex.length > 0 ? { match_regex: entry.match_regex } : {}),
        });
      }
      if (parsed.length > 0) oauthErrorRules[provider] = parsed;
    }
  }
  const authStatuses: SafeAuthFileStatusItem[] = [];
  if (Array.isArray(raw.auth_file_statuses)) {
    for (const item of raw.auth_file_statuses) {
      if (isRecord(item) && typeof item.name === 'string' && typeof item.disabled === 'boolean') {
        authStatuses.push({
          name: item.name,
          ...(typeof item.auth_index === 'string' && item.auth_index !== ''
            ? { auth_index: item.auth_index }
            : {}),
          disabled: item.disabled,
        });
      }
    }
  }
  return {
    revision: typeof raw.revision === 'string' ? raw.revision : '',
    stored_layout: typeof raw.stored_layout === 'string' ? raw.stored_layout : 'unknown',
    scalars: raw.scalars as unknown as ConfigScalars,
    supported_keys: isStringArray(raw.supported_keys) ? raw.supported_keys : [],
    client_keys_total: typeof raw.client_keys_total === 'number' ? raw.client_keys_total : 0,
    provider_statuses: statuses,
    auth_file_statuses: authStatuses,
    oauth_model_aliases: oauthAliases,
    oauth_excluded_models: oauthExcluded,
    ...(oauthErrorRules !== undefined ? { oauth_request_scoped_errors: oauthErrorRules } : {}),
  };
}

/**
 * Parses a raw SSE MessageEvent payload into a strongly typed StateSyncEvent.
 * Malformed frames return null rather than throwing inside the EventSource callback.
 */
export function parseStateSyncEvent(fallbackType: StateLiveEventType, rawData: unknown): StateSyncEvent | null {
  if (typeof rawData !== 'string' || rawData.trim() === '') {
    return { type: fallbackType, version: 0 };
  }
  try {
    const parsed: unknown = JSON.parse(rawData);
    if (!isRecord(parsed)) return null;
    const rawType = parsed.type;
    const type: StateLiveEventType =
      rawType === 'ready' || rawType === 'state_sync' || rawType === 'sync_error'
        ? rawType
        : fallbackType;
    const version = typeof parsed.version === 'number' && Number.isFinite(parsed.version) ? parsed.version : 0;
    const scopes = isStringArray(parsed.scopes) ? parsed.scopes : undefined;
    const code = typeof parsed.code === 'string' ? parsed.code : undefined;
    const error = typeof parsed.error === 'string' ? parsed.error : undefined;
    const timestampMs = typeof parsed.timestamp_ms === 'number' ? parsed.timestamp_ms : undefined;
    const data = parsed.data !== undefined ? parseSafeSnapshot(parsed.data) : undefined;
    let channels: StateLiveChannelsInfo | undefined;
    if (isRecord(parsed.channels)) {
      channels = {
        ...(typeof parsed.channels.state === 'boolean' ? { state: parsed.channels.state } : {}),
        ...(typeof parsed.channels.usage === 'boolean' ? { usage: parsed.channels.usage } : {}),
        ...(typeof parsed.channels.updates === 'boolean' ? { updates: parsed.channels.updates } : {}),
      };
    }
    return {
      type,
      version,
      ...(scopes ? { scopes } : {}),
      ...(code ? { code } : {}),
      ...(error ? { error } : {}),
      ...(data ? { data } : {}),
      ...(channels ? { channels } : {}),
      ...(timestampMs !== undefined ? { timestamp_ms: timestampMs } : {}),
    };
  } catch {
    return null;
  }
}

/**
 * Resolves a state SSE endpoint path (such as '/api/events') against OMCPA_BASE_PATH.
 */
export function resolveStateEventsURL(endpoint = '/api/events'): string {
  const { apiBaseUrl } = getAppConfig();
  const baseRoot = apiBaseUrl.replace(/\/api\/v1\/?$/, '') || '';
  if (endpoint.startsWith('/api/')) {
    return `${baseRoot}${endpoint}`;
  }
  const clean = endpoint.startsWith('/') ? endpoint : `/${endpoint}`;
  return clean.startsWith(apiBaseUrl) ? clean : `${apiBaseUrl}${clean}`;
}

/**
 * Builds a shared, visibility-aware SSE state channel over injectable browser primitives
 * so unit tests can exercise reconnects, hidden-tab suspension, and sync_error parsing
 * deterministically without a real DOM.
 */
export function createStateLiveChannel(deps: StateLiveChannelDeps) {
  const listeners = new Set<StateLiveListener>();
  const signalListeners: Record<MultiplexedSignalName, Set<MultiplexedSignalListener>> = {
    usage: new Set(),
    updates: new Set(),
  };
  let source: MinimalEventSource | null = null;
  let openGeneration = 0;
  let openedWithUsage: boolean | null = null;
  let state: LiveChannelState = 'connecting';
  let channelSupport: StateLiveChannelsInfo | null = null;
  let retryTimer: unknown = null;
  let channelRetryTimer: unknown = null;
  let detachVisibility: (() => void) | null = null;

  const totalSubscribers = () =>
    listeners.size + signalListeners.usage.size + signalListeners.updates.size;

  const wantsUsageChannel = () => signalListeners.usage.size > 0;

  const buildEventSourceURL = (includeUsage: boolean): string => {
    const base = deps.url();
    if (includeUsage) return base;
    const sep = base.includes('?') ? '&' : '?';
    return `${base}${sep}usage=0`;
  };

  const clearChannelRetryTimer = () => {
    if (channelRetryTimer !== null) {
      deps.clearTimer(channelRetryTimer);
      channelRetryTimer = null;
    }
  };

  const effectiveStateListenerState = (): LiveChannelState => {
    if (state === 'live' && channelSupport && channelSupport.state === false) {
      return 'unavailable';
    }
    return state;
  };

  const effectiveSignalState = (name: MultiplexedSignalName): LiveChannelState => {
    // Require affirmative server declaration before suppressing fallback polling
    // so reconnecting to an older server after rollback never stalls live reads.
    if (state === 'live' && channelSupport?.[name] !== true) {
      return 'unavailable';
    }
    return state;
  };

  const setState = (next: LiveChannelState) => {
    if (next === state) return;
    state = next;
    if (next !== 'live') channelSupport = null;
    const stateListenerState = effectiveStateListenerState();
    for (const listener of listeners) listener.onState?.(stateListenerState);
    for (const name of ['usage', 'updates'] as const) {
      const sigState = effectiveSignalState(name);
      for (const listener of signalListeners[name]) listener.onState?.(sigState);
    }
  };

  const emit = (event: StateSyncEvent) => {
    for (const listener of listeners) listener.onEvent(event);
  };

  const close = () => {
    clearChannelRetryTimer();
    if (retryTimer !== null) {
      deps.clearTimer(retryTimer);
      retryTimer = null;
    }
    if (source) {
      openGeneration += 1;
      source.close();
      source = null;
    }
    openedWithUsage = null;
  };

  const scheduleRefusedChannelRetry = () => {
    // When a multiplexed server explicitly refused a requested channel (e.g. due to
    // transient subscriber cap) while admitting another channel on the same stream,
    // reconnect periodically so the refused channel can recover once capacity frees.
    const refusedActiveState =
      listeners.size > 0 && channelSupport?.state === false;
    const refusedActiveUsage =
      signalListeners.usage.size > 0 && openedWithUsage === true && channelSupport?.usage === false;
    const refusedActiveUpdates =
      signalListeners.updates.size > 0 && channelSupport?.updates === false;
    if (!refusedActiveState && !refusedActiveUsage && !refusedActiveUpdates) {
      clearChannelRetryTimer();
      return;
    }
    if (channelRetryTimer !== null || !deps.isVisible()) return;
    channelRetryTimer = deps.setTimer(() => {
      channelRetryTimer = null;
      if (totalSubscribers() === 0 || !deps.isVisible()) return;
      close();
      open();
    }, UNAVAILABLE_RETRY_MS);
  };

  const bindEventType = (opened: MinimalEventSource, gen: number, eventType: StateLiveEventType) => {
    opened.addEventListener(eventType, (rawEvent) => {
      if (source !== opened || openGeneration !== gen) return;
      const dataField = rawEvent && typeof rawEvent === 'object' && 'data' in rawEvent
        ? (rawEvent as MessageEvent<string>).data
        : '{}';
      const parsed = parseStateSyncEvent(eventType, dataField);
      if (eventType === 'ready') {
        channelSupport = parsed?.channels ?? null;
        state = 'live';
        const stateListenerState = effectiveStateListenerState();
        for (const listener of listeners) listener.onState?.(stateListenerState);
        for (const name of ['usage', 'updates'] as const) {
          const sigState = effectiveSignalState(name);
          for (const listener of signalListeners[name]) {
            listener.onState?.(sigState);
            if (sigState === 'live') listener.onSignal('ready');
          }
        }
        scheduleRefusedChannelRetry();
      }
      if (parsed) {
        emit(parsed);
      }
    });
  };

  const bindSignalType = (opened: MinimalEventSource, gen: number, name: MultiplexedSignalName) => {
    opened.addEventListener(name, () => {
      if (source !== opened || openGeneration !== gen) return;
      for (const listener of signalListeners[name]) listener.onSignal(name);
    });
  };

  const open = () => {
    if (source || retryTimer !== null || totalSubscribers() === 0 || !deps.isVisible()) return;
    setState('connecting');
    const includeUsage = wantsUsageChannel();
    const gen = ++openGeneration;
    let opened: MinimalEventSource;
    try {
      opened = deps.createSource(buildEventSourceURL(includeUsage));
    } catch {
      setState('unavailable');
      retryTimer = deps.setTimer(() => {
        retryTimer = null;
        open();
      }, UNAVAILABLE_RETRY_MS);
      return;
    }
    source = opened;
    openedWithUsage = includeUsage;
    bindEventType(opened, gen, 'ready');
    bindEventType(opened, gen, 'state_sync');
    bindEventType(opened, gen, 'sync_error');
    bindSignalType(opened, gen, 'usage');
    bindSignalType(opened, gen, 'updates');
    opened.addEventListener('error', () => {
      if (source !== opened || openGeneration !== gen) return;
      clearChannelRetryTimer();
      if (opened.readyState === EVENT_SOURCE_CLOSED) {
        source = null;
        openedWithUsage = null;
        setState('unavailable');
        retryTimer = deps.setTimer(() => {
          retryTimer = null;
          open();
        }, UNAVAILABLE_RETRY_MS);
      } else {
        setState('connecting');
      }
    });
  };

  const reconcileUsageChannel = () => {
    if (!source || !deps.isVisible() || totalSubscribers() === 0) return;
    const includeUsage = wantsUsageChannel();
    if (openedWithUsage === includeUsage) return;
    close();
    open();
  };

  const handleVisibility = () => {
    if (deps.isVisible()) {
      open();
    } else {
      close();
      setState('connecting');
    }
  };

  const ensureVisibilityHook = () => {
    if (!detachVisibility) {
      detachVisibility = deps.onVisibilityChange(handleVisibility);
    }
  };

  const cleanupIfEmpty = () => {
    if (totalSubscribers() > 0) {
      reconcileUsageChannel();
      return;
    }
    close();
    detachVisibility?.();
    detachVisibility = null;
    channelSupport = null;
    state = 'connecting';
  };

  return {
    subscribe(listener: StateLiveListener): () => void {
      listeners.add(listener);
      listener.onState?.(effectiveStateListenerState());
      ensureVisibilityHook();
      open();
      return () => {
        if (!listeners.delete(listener)) return;
        cleanupIfEmpty();
      };
    },
    subscribeSignal<TName extends MultiplexedSignalName>(
      name: TName,
      listener: MultiplexedSignalListener<TName>,
    ): () => void {
      const bucket = signalListeners[name];
      const wrapped = listener as MultiplexedSignalListener;
      bucket.add(wrapped);
      const signalState = effectiveSignalState(name);
      wrapped.onState?.(signalState);
      if (signalState === 'live') {
        wrapped.onSignal('ready');
      }
      ensureVisibilityHook();
      if (source) {
        reconcileUsageChannel();
      } else {
        open();
      }
      if (state === 'live') {
        scheduleRefusedChannelRetry();
      }
      return () => {
        if (!bucket.delete(wrapped)) return;
        cleanupIfEmpty();
      };
    },
    getSignalState: (name: MultiplexedSignalName) => effectiveSignalState(name),
    getState: () => state,
  };
}

const sharedChannels = new Map<string, ReturnType<typeof createStateLiveChannel>>();

registerTestResetter(() => {
  sharedChannels.clear();
});

/**
 * Returns the tab-wide singleton SSE channel for the given endpoint.
 */
export function stateLiveChannel(endpoint = '/api/events') {
  const resolvedUrl = resolveStateEventsURL(endpoint);
  let channel = sharedChannels.get(resolvedUrl);
  if (!channel) {
    const activity = createPageActivityMonitor();
    channel = createStateLiveChannel({
      createSource: (url) => new EventSource(url, { withCredentials: true }),
      url: () => resolvedUrl,
      isVisible: activity.isActive,
      onVisibilityChange: activity.subscribe,
      setTimer: (handler, ms) => window.setTimeout(handler, ms),
      clearTimer: (timer) => window.clearTimeout(timer as number),
    });
    sharedChannels.set(resolvedUrl, channel);
  }
  return channel;
}
