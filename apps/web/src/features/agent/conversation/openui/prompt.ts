import { omcPromptLibrary } from './spec';

/**
 * What the Agent's model is taught about OMC's native OpenUI Lang engine.
 *
 * The server owns the system prompt, so this module is not sent from the browser: the generator
 * (`pnpm openui:prompt`) runs it under Node and writes the result into `internal/agent/openui/openui.json`.
 *
 * Unlike the stock consumer-chat prompt (96.7 KB), this emits a tight ~6 KB grammar strictly
 * scoped to OMC's native 18-component surface, omitting redundant re-declarations of every JSON
 * tool schema (which the model already receives in function tool declarations).
 */

export const PRESENT_TOOL = 'present_openui';
export const PROMPT_TOOL = 'prompt_openui';
export const DATA_ROWS_TOOL = 'data_rows';

export const TOOL_DESCRIPTIONS = {
  present: 'Present an interactive OMC UI (KPIs, charts, sortable tables, comparisons, drill-downs) using OpenUI Lang. Put `root = Card(...)` first so layout streams live as you write.',
  prompt: 'Present a structured interactive form in OpenUI Lang and wait for the operator to submit it. Use only when ask_question cannot express the choice.',
} as const;

export const PARAMETER_DESCRIPTION = 'Valid OpenUI Lang program with Card as root (no markdown fences). Write `root = Card(...)` first for progressive streaming.';

/** One capability a program may name, as `internal/agent/openui/capabilities.json` lists it. */
export interface OpenUICapability {
  name: string;
  description: string;
  permission: 'read' | 'write' | 'destructive';
  input_schema: Record<string, unknown>;
  output_schema: Record<string, unknown>;
}

const STREAMING_EXAMPLE = `root = Card([hdr, kpis, chart, tbl, next])
q = Query("data_rows", {data_ref: "<data_ref>"}, {rows: []})
hdr = CardHeader("7-Day Usage Summary", "Oct 1 to Oct 7")
kpis = KpiGrid([Metric("Requests", @Sum(q.rows.requests)), Metric("Total Tokens", @Sum(q.rows.tokens))])
chart = LineChart(q.rows.label, [Series("Requests", q.rows.requests)])
tbl = Table([Col("Day", q.rows.label), Col("Requests", q.rows.requests, "number"), Col("Failure Rate", q.rows.failure_rate, "percent")], true, false)
next = FollowUps([FollowUp("Break down by model")])`;

export function omcOpenUIInstructions(capabilities: readonly OpenUICapability[]): string {
  const readCaps = capabilities.filter(c => c.permission === 'read').map(c => c.name);
  const writeCaps = capabilities.filter(c => c.permission !== 'read').map(c => c.name);

  const preamble = [
    `Use ${PRESENT_TOOL} when the answer benefits from structured visuals (KPIs, charts, sortable tables, comparisons, or interactive drill-downs). For short factual replies, confirmations, or pure prose explanations, answer directly in concise Markdown without calling ${PRESENT_TOOL}.`,
    `Use ${PROMPT_TOOL} only when you need a multi-field structured form that ask_question cannot express; include exactly one submit Button with @ToAssistant.`,
    'Set the `ui` argument to valid OpenUI Lang without markdown fences. Always write `root = Card(...)` on line 1 so the shell streams immediately as tokens arrive.',
  ].join(' ');

  const rules = [
    'Never invent, estimate, or pad figures, model names, aliases, or external image URLs. Every number must come from OMC capability results in this conversation; if missing, say "not recorded".',
    'Never repeat the same figure twice across a KPI tile, a single-row chart, and a table. Choose only the components the question genuinely needs.',
    `To plot or tabulate rows from a prior tool call, use Query("${DATA_ROWS_TOOL}", {data_ref: "<exact data_ref from data_sources>"}, {rows: []}) and pluck columns (q.rows.field) or aggregate with @Sum/@Count/@Avg/@Min/@Max/@Round/@Filter/@Sort.`,
    readCaps.length > 0
      ? `Query() may also call read capabilities directly for reactive $var filters: ${readCaps.join(', ')}.`
      : '',
    writeCaps.length > 0
      ? `Mutation() triggered by Button @Run may invoke approval-gated capabilities (${writeCaps.join(', ')}); never claim a pending mutation succeeded.`
      : '',
    'Never place Form, Input, Select, or Switch controls inside present_openui unless bound to a reactive $var filter for a read-only Query; forms awaiting user submission belong exclusively in prompt_openui.',
    'Table Col(..., "percent") expects 0-100 percentage points (for example 12.5 renders as 12.5%, matching OMC fields such as failure_rate, cache_rate, share_percent, and used_percent).',
  ].filter(Boolean);

  return omcPromptLibrary.prompt({
    preamble,
    examples: [STREAMING_EXAMPLE],
    additionalRules: rules,
    toolCalls: false,
    bindings: true,
  });
}
