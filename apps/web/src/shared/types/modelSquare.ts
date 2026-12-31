import type { GatewayModelItem } from './gatewayModels';
import { isPluginModelRefreshResult, type PluginModelRefreshResult } from './plugin';

export interface ModelSquareProvider {
  id: string;
  family: string;
  name: string;
  endpoint_host?: string;
  is_oauth: boolean;
  icon_id?: string;
}
export interface ModelSquareRoute {
  provider_id: string;
  upstream_model: string;
  call_point: string;
}
export interface ModelReferenceLink { label: string; url: string }
/** How a model reasons, as the OpenRouter catalog describes it. */
export interface ModelReasoning {
  /** Reasoning cannot be switched off. */
  mandatory: boolean;
  default_enabled: boolean;
  supported_efforts: string[];
  default_effort?: string;
}
/** A model's specifications from the locally cached OpenRouter catalog. */
export interface ModelReference {
  id: string;
  name: string;
  description?: string;
  author?: string;
  context_length?: number;
  max_completion_tokens?: number;
  input_modalities: string[];
  output_modalities: string[];
  supported_parameters: string[];
  reasoning?: ModelReasoning;
  knowledge_cutoff?: string;
  hugging_face_id?: string;
}
export interface ModelSquareDirectory {
  models: GatewayModelItem[];
  providers: ModelSquareProvider[];
  routes: ModelSquareRoute[];
  partial: string[];
  model_info: Record<string, ModelReference>;
}
/** The three CPA model catalogs, in the order a refresh reports them. */
export const MODEL_CATALOGS = ['catalog', 'codex-catalog', 'devin-catalog'] as const;
export type ModelCatalog = typeof MODEL_CATALOGS[number];
export type ModelCatalogRefreshStatus = 'refreshed' | 'skipped' | 'error';
export interface ModelCatalogRefreshOutcome {
  catalog: ModelCatalog;
  status: ModelCatalogRefreshStatus;
  changed_providers: string[];
  error_code?: 'refresh_failed' | 'invalid_response';
}
export interface ModelCatalogRefreshRequest {
  include_plugins?: boolean;
  plugin_id?: string;
}
export type ModelCatalogPluginErrorCode =
  | 'plugin_model_refresh_failed'
  | 'plugin_model_refresh_unavailable'
  | 'plugin_fused'
  | 'plugin_not_found'
  | 'invalid_plugin_id';
export interface ModelCatalogRefreshResult {
  ok: boolean;
  catalogs: ModelCatalogRefreshOutcome[];
  changed_providers: string[];
  /** Present on CPA v8.1.42+ when plugin refresh was requested; omitted on older gateways. */
  plugins?: PluginModelRefreshResult[];
  plugin_error_code?: ModelCatalogPluginErrorCode;
  code?: 'catalog_refresh_failed';
}

const REFRESH_STATUSES: readonly string[] = ['refreshed', 'skipped', 'error'];
const REFRESH_ERROR_CODES: readonly string[] = ['refresh_failed', 'invalid_response'];
const REFRESH_PLUGIN_ERROR_CODES: readonly string[] = [
  'plugin_model_refresh_failed',
  'plugin_model_refresh_unavailable',
  'plugin_fused',
  'plugin_not_found',
  'invalid_plugin_id',
];

const isStringArray = (value: unknown): value is string[] => Array.isArray(value) && value.every(item => typeof item === 'string');

/**
 * True for a refresh report, whether it arrived as a 200 or as the body of a 502.
 *
 * A partial failure is a 502 that still carries every catalog's outcome, but a 502 can also come
 * from anything between the console and CPA; only a body of the report's own shape is read as one.
 * Every enumerated value is checked because the report's copy is looked up by it.
 */
export function isModelCatalogRefreshResult(value: unknown): value is ModelCatalogRefreshResult {
  if (!value || typeof value !== 'object') return false;
  const result = value as Partial<ModelCatalogRefreshResult>;
  return typeof result.ok === 'boolean'
    && (result.code === undefined || result.code === 'catalog_refresh_failed')
    && (result.plugin_error_code === undefined || REFRESH_PLUGIN_ERROR_CODES.includes(result.plugin_error_code))
    && (result.plugins === undefined || (Array.isArray(result.plugins) && result.plugins.every(isPluginModelRefreshResult)))
    && isStringArray(result.changed_providers)
    && Array.isArray(result.catalogs)
    && result.catalogs.length === MODEL_CATALOGS.length
    && result.catalogs.every((outcome, index) => outcome?.catalog === MODEL_CATALOGS[index]
      && REFRESH_STATUSES.includes(outcome.status)
      && (outcome.error_code === undefined || REFRESH_ERROR_CODES.includes(outcome.error_code))
      && isStringArray(outcome.changed_providers));
}

export interface ModelManufacturer {
  id: string;
  name: string;
  iconId?: string;
  modelIconId?: string;
}

// A model's maker is distinct from the relay or protocol adapter carrying it.
const MODEL_MANUFACTURERS: Record<string, ModelManufacturer> = {
  openai: { id: 'openai', name: 'OpenAI', iconId: 'OpenAI', modelIconId: 'OpenAI' },
  anthropic: { id: 'anthropic', name: 'Anthropic', iconId: 'Anthropic', modelIconId: 'Claude' },
  google: { id: 'google', name: 'Google', iconId: 'Google', modelIconId: 'Gemini' },
  xai: { id: 'xai', name: 'xAI', iconId: 'XAI', modelIconId: 'Grok' },
  alibaba: { id: 'alibaba', name: 'Qwen', iconId: 'Qwen', modelIconId: 'Qwen' },
  deepseek: { id: 'deepseek', name: 'DeepSeek', iconId: 'DeepSeek', modelIconId: 'DeepSeek' },
  moonshotai: { id: 'moonshotai', name: 'Moonshot AI', iconId: 'Moonshot', modelIconId: 'Kimi' },
  zai: { id: 'zai', name: 'Z.ai', iconId: 'ZAI', modelIconId: 'Zhipu' },
  minimax: { id: 'minimax', name: 'MiniMax', iconId: 'Minimax', modelIconId: 'Minimax' },
  mistral: { id: 'mistral', name: 'Mistral AI', iconId: 'Mistral', modelIconId: 'Mistral' },
  meta: { id: 'meta', name: 'Meta', iconId: 'Meta', modelIconId: 'Meta' },
  cohere: { id: 'cohere', name: 'Cohere', iconId: 'Cohere', modelIconId: 'Cohere' },
  'bytedance-seed': { id: 'bytedance-seed', name: 'ByteDance', iconId: 'ByteDance', modelIconId: 'Doubao' },
  xiaomi: { id: 'xiaomi', name: 'Xiaomi', iconId: 'XiaomiMiMo', modelIconId: 'XiaomiMiMo' },
  inception: { id: 'inception', name: 'Inception', iconId: 'Inception', modelIconId: 'Inception' },
  bilibili: { id: 'bilibili', name: 'Bilibili', iconId: 'Bilibili', modelIconId: 'BilibiliIndex' },
  microsoft: { id: 'microsoft', name: 'Microsoft', iconId: 'Microsoft', modelIconId: 'Microsoft' },
  amazon: { id: 'amazon', name: 'Amazon', iconId: 'Aws', modelIconId: 'Nova' },
  baidu: { id: 'baidu', name: 'Baidu', iconId: 'Baidu', modelIconId: 'Wenxin' },
  tencent: { id: 'tencent', name: 'Tencent', iconId: 'Tencent', modelIconId: 'Hunyuan' },
  perplexity: { id: 'perplexity', name: 'Perplexity', iconId: 'Perplexity', modelIconId: 'Perplexity' },
  nvidia: { id: 'nvidia', name: 'NVIDIA', iconId: 'Nvidia', modelIconId: 'Nvidia' },
  stepfun: { id: 'stepfun', name: 'StepFun', iconId: 'Stepfun', modelIconId: 'Stepfun' },
};
const AUTHOR_ALIASES: Record<string, string> = { 'x-ai': 'xai', qwen: 'alibaba', 'z-ai': 'zai', zhipuai: 'zai', 'zai-org': 'zai', mistralai: 'mistral', 'meta-llama': 'meta', 'moonshotai-cn': 'moonshotai', 'deepseek-ai': 'deepseek', inceptionlabs: 'inception', 'amazon-nova': 'amazon', bytedance: 'bytedance-seed' };
const UNKNOWN_MANUFACTURER: ModelManufacturer = { id: 'unknown', name: '' };
/** One call name in front of several makers' models; it belongs to none of them. */
const MULTIPLE_MANUFACTURERS: ModelManufacturer = { id: 'multiple', name: '' };
const COPILOT_FALLBACK_MANUFACTURER: ModelManufacturer = {
  id: 'copilot',
  name: 'GitHub Copilot',
  iconId: 'GithubCopilot',
  modelIconId: 'GithubCopilot',
};
const MODEL_FAMILY_RULES: readonly [RegExp, string][] = [
  [/^(?:gpt(?:-|\d)|chatgpt-|o[134](?:-|$)|codex(?:-|$))/, 'openai'],
  [/^claude(?:-|$)/, 'anthropic'], [/^(?:gemini|gemma)(?:-|$)/, 'google'],
  [/^grok(?:-|$)/, 'xai'], [/^(?:qwen|qwq)(?:\d|[-.]|$)/, 'alibaba'],
  [/^deepseek(?:-|$)/, 'deepseek'], [/^(?:kimi|moonshot)(?:[-\d]|$)/, 'moonshotai'],
  [/^glm(?:[-\d]|$)/, 'zai'], [/^minimax(?:[-\d]|$)/, 'minimax'],
  [/^(?:mistral|mixtral|codestral|devstral|magistral|ministral|pixtral|voxtral)(?:[-\d]|$)/, 'mistral'],
  [/^(?:llama(?:[-\d.]|$)|muse-)/, 'meta'], [/^command(?:-|$)/, 'cohere'],
  [/^(?:doubao|seed)(?:-|$)/, 'bytedance-seed'], [/^mimo(?:-|$)/, 'xiaomi'],
  [/^mercury(?:[-\d]|$)/, 'inception'], [/^index-/, 'bilibili'], [/^(?:phi(?:[-\d]|$)|mai-)/, 'microsoft'],
  [/^nova-/, 'amazon'], [/^ernie(?:[-\d]|$)/, 'baidu'], [/^hunyuan(?:-|$)/, 'tencent'],
  [/^sonar(?:-|$)/, 'perplexity'], [/^nemotron(?:-|$)/, 'nvidia'], [/^step-/, 'stepfun'],
];

const MODEL_MARK_CACHE_LIMIT = 1024;
const modelMarkIconCache = new Map<string, string | undefined>();

function resolveModelMarkIconIdUncached(primary: string, fallback: string, metadata?: ModelReference): string | undefined {
  if (primary) {
    const maker = resolveModelManufacturer(primary, metadata);
    const candidate = maker.modelIconId || maker.iconId;
    if (candidate) return candidate;
  }
  if (fallback && fallback !== primary) {
    const maker = resolveModelManufacturer(fallback, undefined);
    const candidate = maker.modelIconId || maker.iconId;
    if (candidate) return candidate;
  }
  return undefined;
}

/**
 * The catalog mark a model is drawn with: its maker's model mark, else the maker's own. A name
 * that resolves to no maker - a custom alias, say - is tried again as the upstream it routes to.
 */
export function modelMarkIconId(model: string, fallbackModel = '', metadata?: ModelReference): string | undefined {
  const primary = model.trim();
  const fallback = fallbackModel.trim();
  if (!metadata) {
    const cacheKey = fallback && fallback !== primary ? `${primary}\0${fallback}` : primary;
    if (modelMarkIconCache.has(cacheKey)) return modelMarkIconCache.get(cacheKey);
    const resolved = resolveModelMarkIconIdUncached(primary, fallback);
    if (modelMarkIconCache.size >= MODEL_MARK_CACHE_LIMIT) modelMarkIconCache.clear();
    modelMarkIconCache.set(cacheKey, resolved);
    return resolved;
  }
  return resolveModelMarkIconIdUncached(primary, fallback, metadata);
}

export function resolveModelManufacturer(identity: string, metadata?: ModelReference): ModelManufacturer {
  if (!identity) return UNKNOWN_MANUFACTURER;
  const author = (metadata?.author || (metadata?.id ?? identity).split('/').slice(0, -1).join('/')).toLowerCase();
  const slug = identity.split('/').at(-1)?.toLowerCase() ?? '';
  const maker = MODEL_MANUFACTURERS[AUTHOR_ALIASES[author] ?? author] ?? MODEL_MANUFACTURERS[MODEL_FAMILY_RULES.find(([pattern]) => pattern.test(slug))?.[1] ?? ''];
  if (!maker) {
    if (author === 'copilot') return COPILOT_FALLBACK_MANUFACTURER;
    return metadata && author ? { id: author, name: author } : UNKNOWN_MANUFACTURER;
  }
  if (maker.id === 'openai' && slug.includes('codex')) return { ...maker, modelIconId: 'Codex' };
  if (maker.id === 'google' && slug.startsWith('gemma')) return { ...maker, modelIconId: 'Gemma' };
  return maker;
}

/**
 * The context window the reference catalog lists for a call point, or undefined when it lists none.
 *
 * A call point can route to several upstream models; the smallest window among them is the one a
 * conversation is sure to fit, whichever route the gateway picks.
 */
export function referenceContextWindow(directory: ModelSquareDirectory | undefined, callPoint: string): number | undefined {
  if (!directory || !callPoint) return undefined;
  const identities = [callPoint, ...directory.routes.filter(route => route.call_point === callPoint).map(route => route.upstream_model)];
  const windows = identities
    .map(identity => directory.model_info[identity]?.context_length)
    .filter((window): window is number => typeof window === 'number' && window > 0);
  return windows.length > 0 ? Math.min(...windows) : undefined;
}

export interface ModelSquareEntry {
  identity: string;
  manufacturer: ModelManufacturer;
  routes: ModelSquareRoute[];
  profiles: { identity: string; metadata?: ModelReference }[];
}

/** Every advertised call name with the connections that answer it and the models behind it, in the directory's order. */
export function buildModelSquareEntries(directory: ModelSquareDirectory): ModelSquareEntry[] {
  const advertised = new Set(directory.models.map(model => model.id));
  const routesByIdentity = new Map<string, ModelSquareRoute[]>();
  for (const route of directory.routes) {
    if (!advertised.has(route.call_point)) continue;
    const routes = routesByIdentity.get(route.call_point) ?? [];
    if (!routes.some(item => item.provider_id === route.provider_id && item.upstream_model === route.upstream_model)) routes.push(route);
    routesByIdentity.set(route.call_point, routes);
  }
  return directory.models.map(model => {
    const routes = routesByIdentity.get(model.id) ?? [{ provider_id: '', upstream_model: '', call_point: model.id }];
    // A profile is a distinct model, not a distinct route: two connections reaching the same
    // source record under different upstream names describe one model once.
    const profiles: ModelSquareEntry['profiles'] = [];
    for (const identity of new Set(routes.map(route => route.upstream_model || route.call_point))) {
      const metadata = directory.model_info[identity];
      if (metadata && profiles.some(profile => profile.metadata?.id === metadata.id)) continue;
      profiles.push({ identity, metadata });
    }
    // A described model leads, so the details open on what is known about it.
    profiles.sort((left, right) => Number(!left.metadata) - Number(!right.metadata));
    const makers = profiles.map(profile => resolveModelManufacturer(profile.identity, profile.metadata));
    const manufacturer = makers.every(maker => maker.id === makers[0].id) ? makers[0] : MULTIPLE_MANUFACTURERS;
    return { identity: model.id, manufacturer, routes, profiles };
  });
}

/** The maker as the console knows it, before one of its models brings a mark of its own (Codex, Gemma). */
export function knownManufacturer(id: string): ModelManufacturer | undefined {
  if (id === COPILOT_FALLBACK_MANUFACTURER.id) return COPILOT_FALLBACK_MANUFACTURER;
  return Object.prototype.hasOwnProperty.call(MODEL_MANUFACTURERS, id) ? MODEL_MANUFACTURERS[id] : undefined;
}

/** The section of every maker the console has no artwork for, of mixed aliases and of unidentified names. */
export const OTHER_MAKERS = 'other';

/** A call name in the parts a reader takes it in by: whose namespace, which model, which variant. */
export interface CallNameParts {
  prefix: string;
  name: string;
  variant: string;
}

export function splitCallName(identity: string): CallNameParts {
  const slash = identity.lastIndexOf('/');
  const rest = identity.slice(slash + 1);
  const colon = rest.indexOf(':');
  return {
    prefix: identity.slice(0, slash + 1),
    name: colon > 0 ? rest.slice(0, colon) : rest,
    variant: colon > 0 ? rest.slice(colon) : '',
  };
}

const MODEL_SEPARATORS = /[\s._:/-]+/g;

/** `claude-opus-5-6`, `Claude Opus 5.6` and `anthropic/claude-opus-5.6` differ only in how they are written. */
export function normalizeModelText(text: string): string {
  return text.toLowerCase().replace(MODEL_SEPARATORS, ' ').trim();
}

/** A name key whose plain string order is its natural one: `gpt 5 10` after `gpt 5 9`. */
export const naturalModelKey = (key: string) => key.replace(/\d+/g, digits => digits.padStart(8, '0'));
export const compareModelText = (left: string, right: string) => (left < right ? -1 : left > right ? 1 : 0);

/**
 * The generation a model name states, or -1 when it states none. Makers write it with a point or a
 * hyphen (`5.6`, `5-6`); a size (`27b`), a date (`2512`) and a count of anything else are not one.
 * It is read as the decimal its maker means by it: `grok-4.20` came before `grok-4.3`.
 */
export function modelGeneration(identity: string): number {
  const { name } = splitCallName(identity.toLowerCase());
  const match = /(?<![\d.])(\d{1,2})(?:[.-](\d{1,2})(?![\d.]|[a-z]*b(?:[-_]|$)))?(?![\d]|\.\d|b(?:[-_]|$)|x\d)/.exec(name);
  return match ? Number(`${match[1]}.${match[2] ?? 0}`) : -1;
}

export interface ModelMakerGroup {
  /** Known manufacturer id, or `OTHER_MAKERS` for unidentified call points. */
  id: string;
  maker?: ModelManufacturer;
  models: string[];
}

/**
 * Groups callable model names by manufacturer and orders both groups and rows the way Model Square
 * does: makers with more models lead (ties alphabetically, unidentified makers last), and each
 * group lists newest generations first with unprefixed names ahead of prefixed aliases.
 *
 * Maker order is derived from the full list before filtering by `query`, so groups stay in place
 * while the operator types. A query matches either the call point or its resolved maker's name.
 */
export function groupCallPointsByMaker(callPoints: readonly string[], query = ''): ModelMakerGroup[] {
  const unique = [...new Set(callPoints)];
  if (unique.length === 0) return [];
  const counts = new Map<string, number>();
  const entries = unique.map(callPoint => {
    const maker = knownManufacturer(resolveModelManufacturer(callPoint).id);
    const id = maker?.id ?? OTHER_MAKERS;
    counts.set(id, (counts.get(id) ?? 0) + 1);
    const parts = splitCallName(callPoint);
    return {
      callPoint,
      id,
      maker,
      generation: modelGeneration(callPoint),
      key: naturalModelKey(normalizeModelText(parts.name)),
      prefixLength: parts.prefix.length,
    };
  });
  const needle = query.trim().toLowerCase();
  const byMaker = new Map<string, typeof entries>();
  for (const entry of entries) {
    if (needle && !entry.callPoint.toLowerCase().includes(needle) && !(entry.maker?.name.toLowerCase().includes(needle))) continue;
    const bucket = byMaker.get(entry.id);
    if (bucket) bucket.push(entry);
    else byMaker.set(entry.id, [entry]);
  }
  const order = [...counts.entries()]
    .map(([id, count]) => ({ id, count, maker: knownManufacturer(id) }))
    .sort((left, right) => Number(!left.maker) - Number(!right.maker)
      || right.count - left.count
      || (left.maker?.name ?? '').localeCompare(right.maker?.name ?? ''));
  return order.flatMap(({ id, maker }) => {
    const bucket = byMaker.get(id);
    if (!bucket) return [];
    bucket.sort((left, right) => right.generation - left.generation
      || compareModelText(left.key, right.key)
      || left.prefixLength - right.prefixLength
      || compareModelText(left.callPoint, right.callPoint));
    return [{ id, maker, models: bucket.map(entry => entry.callPoint) }];
  });
}

/** Where to read more about a model: its own OpenRouter page when the catalog matched it, else a search. */
export function buildModelReferenceLinks(identity: string, metadata?: ModelReference): ModelReferenceLink[] {
  const canonical = metadata?.id ?? identity;
  const name = canonical.split('/').at(-1) || identity;
  return [
    { label: 'OpenRouter', url: metadata ? `https://openrouter.ai/${canonical.split('/').map(encodeURIComponent).join('/')}` : `https://openrouter.ai/models?q=${encodeURIComponent(name)}` },
    { label: 'pi.dev', url: `https://pi.dev/models?name=${encodeURIComponent(name)}` },
  ];
}

export function isSafeReferenceURL(value: string): boolean {
  try { const url = new URL(value); return url.protocol === 'https:' && !url.username && !url.password; } catch { return false; }
}
