/** What the catalog says about a model, read the same way by the details and the comparison. */
import type { MessageKey } from '../../shared/i18n/catalog';
import type { ModelLedgerEntry } from '../../shared/types/modelSquareLedger';
import type { ModelReference, ModelSquareEntry } from '../../shared/types/modelSquare';
import { effortStep } from '../../shared/theme/effortScale';
import { readModelPrice, REASONING_PARAMETERS, type ModelListing, type PriceSpan } from './modelListing';

// OpenRouter names the parameters a model accepts; these stand for capabilities an operator asks about.
const TOOL_PARAMETERS = ['tools'];
const STRUCTURED_OUTPUT_PARAMETERS = ['structured_outputs', 'response_format'];

export type ReasoningMode = 'mandatory' | 'default_on' | 'default_off' | 'supported' | 'none';

export const REASONING_LABELS: Readonly<Record<ReasoningMode, MessageKey>> = {
  mandatory: 'models.reasoning_mandatory',
  default_on: 'models.reasoning_default_on',
  default_off: 'models.reasoning_default_off',
  supported: 'models.supported',
  none: 'models.unsupported',
};

/** A reading left out is one the catalog does not give, which is never a "no". */
export interface ModelSpecs {
  contextWindow?: number;
  outputLimit?: number;
  inputs?: readonly string[];
  outputs?: readonly string[];
  reasoning?: ReasoningMode;
  /** The efforts a request may ask for, lightest first. */
  efforts?: readonly string[];
  defaultEffort?: string;
  hasTools?: boolean;
  hasStructuredOutput?: boolean;
  knowledge?: string;
  isOpenWeight?: boolean;
}

/** `Anthropic: Claude Opus 5.6` names its maker twice where a mark or a heading already does. */
export const modelDisplayName = (metadata: ModelReference) => metadata.name.replace(/^[^:]{1,40}:\s+/, '') || metadata.name;

/** The modalities the console draws, in the order every surface lists them. */
const MODALITY_ORDER = ['text', 'image', 'pdf', 'file', 'audio', 'video'];

// The catalog lists a model's modalities in no particular order, which would read as a difference.
function inOrder(modalities: readonly string[]): readonly string[] | undefined {
  if (modalities.length === 0) return undefined;
  const place = (modality: string) => (MODALITY_ORDER.includes(modality) ? MODALITY_ORDER.indexOf(modality) : MODALITY_ORDER.length);
  return [...modalities].sort((left, right) => place(left) - place(right));
}

// A level the scale does not rank follows the ones it does, in the catalog's own order.
function byWeight(efforts: readonly string[]): readonly string[] | undefined {
  if (efforts.length === 0) return undefined;
  const weight = (effort: string) => effortStep(effort) ?? Infinity;
  return [...efforts].sort((left, right) => (weight(left) === weight(right) ? 0 : weight(left) - weight(right)));
}

export function readSpecs(metadata: ModelReference | undefined): ModelSpecs {
  if (!metadata) return {};
  const parameters = metadata.supported_parameters;
  // Parameters are the catalog's only word on a capability; with none listed it has said nothing.
  const accepts = (names: readonly string[]) => (parameters.length > 0 ? names.some(name => parameters.includes(name)) : undefined);
  const { reasoning } = metadata;
  const acceptsReasoning = accepts(REASONING_PARAMETERS);
  return {
    contextWindow: metadata.context_length || undefined,
    outputLimit: metadata.max_completion_tokens || undefined,
    inputs: inOrder(metadata.input_modalities),
    outputs: inOrder(metadata.output_modalities),
    reasoning: reasoning
      ? reasoning.mandatory ? 'mandatory' : reasoning.default_enabled ? 'default_on' : 'default_off'
      : acceptsReasoning === undefined ? undefined : acceptsReasoning ? 'supported' : 'none',
    efforts: reasoning && byWeight(reasoning.supported_efforts),
    defaultEffort: reasoning?.default_effort || undefined,
    hasTools: accepts(TOOL_PARAMETERS),
    hasStructuredOutput: accepts(STRUCTURED_OUTPUT_PARAMETERS),
    knowledge: metadata.knowledge_cutoff || undefined,
    isOpenWeight: Boolean(metadata.hugging_face_id),
  };
}

export const COMPARISON_LIMIT = 4;

export type ComparisonKey = 'context' | 'output_limit' | 'input_price' | 'output_price' | 'inputs' | 'outputs' | 'reasoning' | 'tools' | 'structured' | 'knowledge' | 'weights' | 'requests';

export interface ComparisonCell {
  /** What the cell holds, `undefined` where nobody has said. */
  value: string | number | boolean | readonly string[] | PriceSpan | undefined;
  /** The best of the row by this reading alone; never set where every model answers alike or one does not answer. */
  isBest: boolean;
}

export interface ComparisonRow {
  key: ComparisonKey;
  cells: readonly ComparisonCell[];
  /** Every model answers alike, so the row settles nothing. */
  isSame: boolean;
}

/** One name's reading for a row. A name in front of several models has only what they all share. */
function shared<Key extends keyof ModelSpecs>(all: readonly ModelSpecs[], key: Key, join?: (values: NonNullable<ModelSpecs[Key]>[]) => ModelSpecs[Key]): ModelSpecs[Key] | undefined {
  const values = all.map(specs => specs[key]);
  if (values.some(value => value === undefined)) return undefined;
  if (values.every(value => JSON.stringify(value) === JSON.stringify(values[0]))) return values[0];
  return join?.(values as NonNullable<ModelSpecs[Key]>[]);
}

const both = (lists: (readonly string[])[]) => lists[0].filter(item => lists.every(list => list.includes(item)));

/** What a call name can be relied on for: its model's own readings, or what all its models share. */
export function specsOf(entry: ModelSquareEntry): ModelSpecs {
  const all = entry.profiles.map(({ metadata }) => readSpecs(metadata));
  if (all.length === 1) return all[0];
  const every = (values: boolean[]) => values.every(Boolean);
  const least = (values: number[]) => Math.min(...values);
  return {
    contextWindow: shared(all, 'contextWindow', least),
    outputLimit: shared(all, 'outputLimit', least),
    inputs: shared(all, 'inputs', both),
    outputs: shared(all, 'outputs', both),
    reasoning: shared(all, 'reasoning'),
    efforts: shared(all, 'efforts', both),
    defaultEffort: shared(all, 'defaultEffort'),
    hasTools: shared(all, 'hasTools', every),
    hasStructuredOutput: shared(all, 'hasStructuredOutput', every),
    knowledge: shared(all, 'knowledge'),
    isOpenWeight: shared(all, 'isOpenWeight', every),
  };
}

/** A reading as the span it covers, so a price that depends on the connection ranks by all it may be. */
function spanOf(value: ComparisonCell['value']): PriceSpan | undefined {
  if (typeof value === 'number') return { min: value, max: value };
  return typeof value === 'object' && 'min' in value ? value : undefined;
}

export function compareListings(listings: readonly ModelListing[], ledgerOf: (identity: string) => ModelLedgerEntry): ComparisonRow[] {
  const columns = listings.map(({ entry, identity }) => {
    const specs = specsOf(entry);
    const ledger = ledgerOf(identity);
    const price = readModelPrice(ledger);
    return {
      context: specs.contextWindow,
      output_limit: specs.outputLimit,
      input_price: price.status === 'priced' ? price.input : undefined,
      output_price: price.status === 'priced' ? price.output : undefined,
      inputs: specs.inputs,
      outputs: specs.outputs,
      reasoning: specs.reasoning,
      tools: specs.hasTools,
      structured: specs.hasStructuredOutput,
      knowledge: specs.knowledge,
      weights: specs.isOpenWeight,
      requests: ledger.recentRequests,
    } satisfies Record<ComparisonKey, ComparisonCell['value']>;
  });
  const WANTED: Partial<Record<ComparisonKey, 'most' | 'least'>> = { context: 'most', output_limit: 'most', input_price: 'least', output_price: 'least' };
  return (Object.keys(columns[0] ?? {}) as ComparisonKey[]).map(key => {
    const values = columns.map(column => column[key]);
    const isSame = values.every(value => JSON.stringify(value) === JSON.stringify(values[0]));
    const wanted = WANTED[key];
    const spans = values.flatMap(value => spanOf(value) ?? []);
    const canRank = !isSame && wanted !== undefined && spans.length === values.length;
    // The best is no worse than any other whichever connection answers.
    const isBest = (span: PriceSpan) => spans.every(other => other === span || (wanted === 'most' ? span.min >= other.max : span.max <= other.min));
    return {
      key,
      isSame,
      cells: values.map(value => {
        const span = canRank ? spanOf(value) : undefined;
        return { value, isBest: span !== undefined && isBest(span) };
      }),
    };
  });
}
