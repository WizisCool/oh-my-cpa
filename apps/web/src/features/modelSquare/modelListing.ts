/**
 * Model Square's list, derived: what a row says, which rows a view holds and in what order.
 *
 * Everything the reader narrows or sorts by is worked out once per directory read and kept on the
 * listing, so a keystroke compares prepared strings instead of rebuilding five thousand rows.
 */
import type { ModelLedgerEntry } from '../../shared/types/modelSquareLedger';
import { formatRatePer1M } from '../../shared/types/pricingDisplay';
import {
  buildModelSquareEntries,
  knownManufacturer,
  resolveModelManufacturer,
  type ModelManufacturer,
  type ModelReference,
  type ModelSquareDirectory,
  type ModelSquareEntry,
} from '../../shared/types/modelSquare';

export const MODEL_CAPABILITIES = ['image', 'reasoning', 'tools', 'long', 'open', 'draws'] as const;
export type ModelCapability = typeof MODEL_CAPABILITIES[number];

/** The window from which a model is offered as a long-context one. */
export const LONG_CONTEXT_TOKENS = 1_000_000;

/** The catalog parameters any one of which says a model reasons. */
export const REASONING_PARAMETERS: readonly string[] = ['reasoning', 'include_reasoning'];

const COUNT_FORMAT = new Intl.NumberFormat('en');

/** An exact figure as every surface of the page prints it. */
export const formatCount = (value: number) => COUNT_FORMAT.format(value);

/** A call name in the parts a reader takes it in by: whose namespace, which model, which variant. */
export interface CallNameParts {
  prefix: string;
  name: string;
  variant: string;
}

export interface ModelListing {
  identity: string;
  entry: ModelSquareEntry;
  parts: CallNameParts;
  /** The upstream models behind the name, where the name itself does not say which they are. */
  upstreams: readonly string[];
  /** The model's own name, however this call name spells or prefixes it. */
  nameKey: string;
  /** The section it stands in: a maker the console knows, or `OTHER_MAKERS`. */
  section: string;
  capabilities: ReadonlySet<ModelCapability>;
  /** The narrowest window among the models behind the name, once all of them are known: what a conversation is sure to fit. */
  contextWindow?: number;
  /** What a search reads: lowercase fields, one to a line, their separators levelled to spaces. */
  searchText: string;
}

/** The section of every maker the console has no artwork for, of mixed aliases and of unidentified names. */
export const OTHER_MAKERS = 'other';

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

const SEPARATORS = /[\s._:/-]+/g;

/** `claude-opus-5-6`, `Claude Opus 5.6` and `anthropic/claude-opus-5.6` differ only in how they are written. */
export function normalizeModelText(text: string): string {
  return text.toLowerCase().replace(SEPARATORS, ' ').trim();
}

const nameKey = (identity: string) => normalizeModelText(splitCallName(identity).name);

/** A name key whose plain string order is its natural one: `gpt 5 10` after `gpt 5 9`. */
const naturalKey = (key: string) => key.replace(/\d+/g, digits => digits.padStart(8, '0'));
const compareText = (left: string, right: string) => (left < right ? -1 : left > right ? 1 : 0);

/** The upstream names a call name leaves unsaid; a relay's prefix or another separator says nothing new. */
function unsaidUpstreams(entry: ModelSquareEntry, own: string): string[] {
  const upstreams = [...new Set(entry.routes.map(route => route.upstream_model).filter(Boolean))];
  if (upstreams.every(upstream => nameKey(upstream) === own)) return [];
  const seen = new Set<string>();
  return upstreams.filter(upstream => {
    const key = nameKey(upstream);
    if (seen.has(key)) return false;
    seen.add(key);
    return true;
  });
}

interface ReferenceFacts { text: readonly string[]; capabilities: ReadonlySet<ModelCapability> }

const NO_FACTS: ReferenceFacts = { text: [], capabilities: new Set() };

/** What one catalog record contributes to every name that reaches it, worked out once however many do. */
function readReference(metadata: ModelReference): ReferenceFacts {
  const has: Readonly<Record<ModelCapability, boolean>> = {
    image: metadata.input_modalities.includes('image'),
    reasoning: metadata.reasoning !== undefined || REASONING_PARAMETERS.some(name => metadata.supported_parameters.includes(name)),
    tools: metadata.supported_parameters.includes('tools'),
    long: (metadata.context_length ?? 0) >= LONG_CONTEXT_TOKENS,
    open: Boolean(metadata.hugging_face_id),
    draws: metadata.output_modalities.includes('image'),
  };
  return {
    text: [metadata.name, metadata.id, metadata.author ?? ''].map(normalizeModelText),
    capabilities: new Set(MODEL_CAPABILITIES.filter(capability => has[capability])),
  };
}

/** A name that reaches several models can only be relied on for what every one of them does. */
function sharedCapabilities(facts: readonly ReferenceFacts[]): ReadonlySet<ModelCapability> {
  if (facts.length === 1) return facts[0].capabilities;
  return new Set([...facts[0].capabilities].filter(capability => facts.every(({ capabilities }) => capabilities.has(capability))));
}

function contextWindowOf(entry: ModelSquareEntry): number | undefined {
  const windows = entry.profiles.map(({ metadata }) => metadata?.context_length || undefined);
  return windows.every(window => window !== undefined) ? Math.min(...windows) : undefined;
}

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

/** Every advertised name, ready to list: newest generation first, one model's several names side by side. */
export function buildModelListings(directory: ModelSquareDirectory): ModelListing[] {
  const connectionNames = new Map(directory.providers.map(provider => [provider.id, normalizeModelText(provider.name)]));
  const references = new Map<ModelReference, ReferenceFacts>();
  const factsOf = (metadata: ModelReference | undefined) => {
    if (!metadata) return NO_FACTS;
    let facts = references.get(metadata);
    if (!facts) references.set(metadata, facts = readReference(metadata));
    return facts;
  };
  return buildModelSquareEntries(directory)
    .map(entry => {
      const key = nameKey(entry.identity);
      const maker = entry.manufacturer;
      const fields = new Set([
        normalizeModelText(entry.identity),
        // Typed in one go: `gpt5` finds `gpt-5`.
        key.replace(/ /g, ''),
        normalizeModelText(maker.name),
      ]);
      const facts = entry.profiles.map(({ metadata }) => factsOf(metadata));
      for (const text of facts.flatMap(item => item.text)) fields.add(text);
      for (const { identity, metadata } of entry.profiles) {
        if (identity !== entry.identity) fields.add(normalizeModelText(identity));
        if (maker.id === 'multiple') fields.add(normalizeModelText(resolveModelManufacturer(identity, metadata).name));
      }
      for (const route of entry.routes) fields.add(connectionNames.get(route.provider_id) ?? '');
      const listing: ModelListing = {
        identity: entry.identity,
        entry,
        parts: splitCallName(entry.identity),
        upstreams: unsaidUpstreams(entry, key),
        nameKey: key,
        section: knownManufacturer(maker.id)?.id ?? OTHER_MAKERS,
        capabilities: sharedCapabilities(facts),
        contextWindow: contextWindowOf(entry),
        searchText: ` ${[...fields].filter(Boolean).join('\n ')}`,
      };
      return { listing, generation: modelGeneration(entry.identity), key: naturalKey(key) };
    })
    .sort((left, right) => right.generation - left.generation
      || compareText(left.key, right.key)
      || left.listing.parts.prefix.length - right.listing.parts.prefix.length
      || compareText(left.listing.identity, right.listing.identity))
    .map(({ listing }) => listing);
}

/** What was typed, as the phrases a listing has to answer: words part at spaces, `5.6` stays together. */
export function searchPhrases(query: string): string[] {
  return query.split(/\s+/).map(normalizeModelText).filter(Boolean);
}

/**
 * Whether a listing answers every phrase. A phrase that opens with a digit has to open a number:
 * `5` finds `gpt-5` and `v5`, not the tail of `15b`.
 */
export function matchesPhrases({ searchText }: Pick<ModelListing, 'searchText'>, phrases: readonly string[]): boolean {
  return phrases.every(phrase => {
    if (!/^\d/.test(phrase)) return searchText.includes(phrase);
    for (let at = searchText.indexOf(phrase); at >= 0; at = searchText.indexOf(phrase, at + 1)) {
      if (!/\d/.test(searchText[at - 1] ?? '')) return true;
    }
    return false;
  });
}

/**
 * What to mark in a name for what was typed: every phrase, whichever separator the name puts between
 * its parts. It captures, so splitting a text by it leaves the matches at the odd places.
 */
export function highlightPattern(query: string): RegExp | undefined {
  const phrases = searchPhrases(query).sort((left, right) => right.length - left.length);
  if (phrases.length === 0) return undefined;
  const escaped = phrases.map(phrase => phrase.split(' ').map(word => word.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('[\\s._:/-]+'));
  return new RegExp(`(${escaped.join('|')})`, 'gi');
}

/** What the row says about the money: the figures, or why there are none to give. */
export type ModelPriceReading =
  | { status: 'unknown' }
  | { status: 'unpriced' }
  /** Some connections of the name have a price and others do not. */
  | { status: 'partial' }
  | { status: 'priced'; input: PriceSpan; output: PriceSpan };

export interface PriceSpan { min: number; max: number }

/** `$5.00`, or `$1.25–5.00` where the connections of one name charge differently. */
export function formatPriceSpan({ min, max }: PriceSpan): string {
  return min === max ? formatRatePer1M(min) : `${formatRatePer1M(min)}–${formatRatePer1M(max).slice(1)}`;
}

/**
 * One reading for a name whose connections may each have a price. Connections that agree read as one
 * figure; ones that differ read as the span between them, so no single figure stands for the others.
 */
export function readModelPrice({ price, pricingTargets }: ModelLedgerEntry): ModelPriceReading {
  if (pricingTargets.length < 2) {
    if (price.status !== 'priced') return price;
    const { prompt_price_per_1m: input, completion_price_per_1m: output } = price.price;
    return { status: 'priced', input: { min: input, max: input }, output: { min: output, max: output } };
  }
  const prices = pricingTargets.flatMap(target => target.price ? [target.price] : []);
  if (prices.length === 0) return { status: 'unpriced' };
  if (prices.length < pricingTargets.length) return { status: 'partial' };
  const span = (rates: number[]): PriceSpan => ({ min: Math.min(...rates), max: Math.max(...rates) });
  return { status: 'priced', input: span(prices.map(item => item.prompt_price_per_1m)), output: span(prices.map(item => item.completion_price_per_1m)) };
}

export type ModelSortKey = 'context' | 'input' | 'output' | 'requests';
export interface ModelSort { key: ModelSortKey; isDescending: boolean }

/** The way a column is first wanted: the largest window, the cheapest price, the busiest model. */
const FIRST_DESCENDING: Readonly<Record<ModelSortKey, boolean>> = { context: true, input: false, output: false, requests: true };

export const MODEL_SORT_KEYS = Object.keys(FIRST_DESCENDING) as readonly ModelSortKey[];

/** A column's next state: its own first direction, then the other, then back to the page's own order. */
export function nextModelSort(current: ModelSort | undefined, key: ModelSortKey): ModelSort | undefined {
  const isDescending = FIRST_DESCENDING[key];
  if (current?.key !== key) return { key, isDescending };
  return current.isDescending === isDescending ? { key, isDescending: !isDescending } : undefined;
}

export function parseModelSort(raw: string | null): ModelSort | undefined {
  const isDescending = raw?.startsWith('-') ?? false;
  const key = (isDescending ? raw?.slice(1) : raw) as ModelSortKey | undefined;
  return key && Object.prototype.hasOwnProperty.call(FIRST_DESCENDING, key) ? { key, isDescending } : undefined;
}

export const formatModelSort = (sort: ModelSort) => `${sort.isDescending ? '-' : ''}${sort.key}`;

function sortValue(listing: ModelListing, key: ModelSortKey, ledgerOf: (identity: string) => ModelLedgerEntry): number | undefined {
  if (key === 'context') return listing.contextWindow;
  const entry = ledgerOf(listing.identity);
  if (key === 'requests') return entry.recentRequests;
  const reading = readModelPrice(entry);
  return reading.status === 'priced' ? reading[key].min : undefined;
}

/** The listings by one column. What has no reading goes last whichever way the column runs. */
export function sortModelListings(listings: readonly ModelListing[], sort: ModelSort, ledgerOf: (identity: string) => ModelLedgerEntry): ModelListing[] {
  const direction = sort.isDescending ? -1 : 1;
  const { key } = sort;
  return listings
    .map((listing, index) => ({ listing, index, value: sortValue(listing, key, ledgerOf) }))
    .sort((left, right) => {
      if (left.value === undefined || right.value === undefined) return Number(left.value === undefined) - Number(right.value === undefined) || left.index - right.index;
      return direction * (left.value - right.value) || left.index - right.index;
    })
    .map(({ listing }) => listing);
}

/** What the rail holds the list to: everything, a reading of the ledger, or one maker. */
export type ModelScope = { kind: 'all' } | { kind: 'used' } | { kind: 'unpriced' } | { kind: 'maker'; id: string };

export function isInScope(listing: ModelListing, scope: ModelScope, ledgerOf: (identity: string) => ModelLedgerEntry): boolean {
  switch (scope.kind) {
    case 'all': return true;
    case 'used': return (ledgerOf(listing.identity).recentRequests ?? 0) > 0;
    case 'unpriced': {
      const { status } = readModelPrice(ledgerOf(listing.identity));
      return status === 'unpriced' || status === 'partial';
    }
    // A maker without a section of its own is still an address: `?maker=aion-labs` lists that maker.
    case 'maker': return listing.section === scope.id || listing.entry.manufacturer.id === scope.id;
  }
}

export interface ModelFilters {
  phrases: readonly string[];
  capabilities: readonly ModelCapability[];
  /** One connection's id, or empty for any. */
  connection: string;
}

export function filterModelListings(listings: readonly ModelListing[], { phrases, capabilities, connection }: ModelFilters): ModelListing[] {
  if (phrases.length === 0 && capabilities.length === 0 && !connection) return listings as ModelListing[];
  return listings.filter(listing => capabilities.every(capability => listing.capabilities.has(capability))
    && (!connection || listing.entry.routes.some(route => route.provider_id === connection))
    && matchesPhrases(listing, phrases));
}

export interface MakerCount { id: string; maker?: ModelManufacturer; count: number }

/**
 * The makers in the order the page lists them: the ones with most models first, by name where they
 * tie, and everything without a section of its own last.
 */
export function countMakers(listings: readonly ModelListing[]): MakerCount[] {
  const counts = new Map<string, number>();
  for (const { section } of listings) counts.set(section, (counts.get(section) ?? 0) + 1);
  return [...counts]
    .map(([id, count]) => ({ id, count, maker: knownManufacturer(id) }))
    .sort((left, right) => Number(!left.maker) - Number(!right.maker)
      || right.count - left.count
      || (left.maker?.name ?? '').localeCompare(right.maker?.name ?? ''));
}

export interface ModelSection { id: string; listings: readonly ModelListing[] }

/** The listings under their makers, in the order given; a maker the filters emptied has no section. */
export function groupByMaker(listings: readonly ModelListing[], order: readonly MakerCount[]): ModelSection[] {
  const groups = new Map<string, ModelListing[]>();
  for (const listing of listings) {
    const group = groups.get(listing.section);
    if (group) group.push(listing);
    else groups.set(listing.section, [listing]);
  }
  return order.flatMap(({ id }) => {
    const group = groups.get(id);
    return group ? [{ id, listings: group }] : [];
  });
}

/** `1M`, `200K`, `8,192`: the round figure a window is known by, whether its maker counts in thousands or in 1024s. */
export function formatContextWindow(tokens: number): string {
  if (tokens < 10_000) return formatCount(tokens);
  const [step, unit] = tokens >= 1_000_000 ? [1_000_000, 'M'] : [1000, 'K'];
  const isBinary = tokens % 1000 !== 0 && tokens % 1024 === 0;
  return `${Math.round((tokens / (isBinary ? (unit === 'M' ? 1024 * 1024 : 1024) : step)) * 100) / 100}${unit}`;
}
