import { DEFAULT_PLAYGROUND_PARAMETERS, hasCustomParameters } from './state';
import type { PlaygroundParameters } from './state';

/**
 * Saved Setup panels: a named system prompt, sampling and advanced request fields the operator
 * returns to. Stored as one preference document; the built-in `Model defaults` is not stored, it is
 * the empty panel every field of which the model decides.
 */
export const PLAYGROUND_PRESETS_PREFERENCE = 'playground_presets';
export const MAX_PLAYGROUND_PRESETS = 20;
export const MAX_PRESET_NAME_LENGTH = 60;

/** A stored preset, in the document's own spelling. Absent fields are the model's default. */
export interface PlaygroundPreset {
  name: string;
  system_prompt?: string;
  temperature?: number;
  top_p?: number;
  max_tokens?: number;
  user_agent?: string;
  custom_body?: string;
}

export const DEFAULT_PLAYGROUND_PRESETS: PlaygroundPreset[] = [];

function finiteNumber(value: unknown): number | undefined {
  return typeof value === 'number' && Number.isFinite(value) ? value : undefined;
}

function nonEmptyString(value: unknown): string | undefined {
  return typeof value === 'string' && value !== '' ? value : undefined;
}

/** The name a preset is saved under: trimmed, bounded, or nothing when it would be blank. */
export function presetName(value: string): string {
  return value.trim().slice(0, MAX_PRESET_NAME_LENGTH);
}

/**
 * Reads the stored document defensively: anything that is not a named entry is dropped, a later
 * duplicate name is dropped, fields of the wrong type read as unset, and the list is capped.
 */
export function parsePlaygroundPresets(raw: unknown): PlaygroundPreset[] | undefined {
  if (!Array.isArray(raw)) return undefined;
  const seen = new Set<string>();
  const presets: PlaygroundPreset[] = [];
  for (const item of raw) {
    if (typeof item !== 'object' || item === null || Array.isArray(item)) continue;
    const value = item as Record<string, unknown>;
    const name = typeof value.name === 'string' ? presetName(value.name) : '';
    if (!name || seen.has(name)) continue;
    seen.add(name);
    const temperature = finiteNumber(value.temperature);
    const topP = finiteNumber(value.top_p);
    const maxTokens = finiteNumber(value.max_tokens);
    const systemPrompt = nonEmptyString(value.system_prompt);
    const userAgent = nonEmptyString(value.user_agent);
    const customBody = nonEmptyString(value.custom_body);
    presets.push({
      name,
      ...(systemPrompt !== undefined ? { system_prompt: systemPrompt } : {}),
      ...(temperature !== undefined ? { temperature } : {}),
      ...(topP !== undefined ? { top_p: topP } : {}),
      ...(maxTokens !== undefined ? { max_tokens: maxTokens } : {}),
      ...(userAgent !== undefined ? { user_agent: userAgent } : {}),
      ...(customBody !== undefined ? { custom_body: customBody } : {}),
    });
    if (presets.length === MAX_PLAYGROUND_PRESETS) break;
  }
  return presets;
}

/** What the panel holds, saved under a name. Reasoning effort belongs to the composer, not here. */
export function presetFromParameters(name: string, parameters: PlaygroundParameters): PlaygroundPreset {
  return {
    name: presetName(name),
    ...(parameters.systemPrompt ? { system_prompt: parameters.systemPrompt } : {}),
    ...(parameters.temperature !== null ? { temperature: parameters.temperature } : {}),
    ...(parameters.topP !== null ? { top_p: parameters.topP } : {}),
    ...(parameters.maxTokens !== null ? { max_tokens: parameters.maxTokens } : {}),
    ...(parameters.userAgent ? { user_agent: parameters.userAgent } : {}),
    ...(parameters.customBody ? { custom_body: parameters.customBody } : {}),
  };
}

/**
 * The panel a preset loads. Every field the preset leaves out returns to the model's default; the
 * effort chosen in the composer stays. Without a preset this is `Model defaults`.
 */
export function parametersFromPreset(preset: PlaygroundPreset | undefined, current: PlaygroundParameters): PlaygroundParameters {
  return {
    ...DEFAULT_PLAYGROUND_PARAMETERS,
    reasoningEffort: current.reasoningEffort,
    ...(preset ? {
      systemPrompt: preset.system_prompt ?? '',
      temperature: preset.temperature ?? null,
      topP: preset.top_p ?? null,
      maxTokens: preset.max_tokens ?? null,
      userAgent: preset.user_agent ?? '',
      customBody: preset.custom_body ?? '',
    } : {}),
  };
}

/** Whether the panel differs from the preset it was loaded from (`undefined` is Model defaults). */
export function isPresetEdited(preset: PlaygroundPreset | undefined, parameters: PlaygroundParameters): boolean {
  if (!preset) return hasCustomParameters(parameters);
  const loaded = parametersFromPreset(preset, parameters);
  return (Object.keys(loaded) as (keyof PlaygroundParameters)[]).some(key => loaded[key] !== parameters[key]);
}

/** The first saved preset the panel matches exactly, so a reload names what is loaded. */
export function matchingPreset(presets: readonly PlaygroundPreset[], parameters: PlaygroundParameters): PlaygroundPreset | undefined {
  return presets.find(preset => !isPresetEdited(preset, parameters));
}

/** The list with `preset` saved: it replaces one of the same name in place, or is appended. */
export function withPreset(presets: readonly PlaygroundPreset[], preset: PlaygroundPreset): PlaygroundPreset[] {
  const index = presets.findIndex(item => item.name === preset.name);
  if (index >= 0) return presets.map((item, position) => (position === index ? preset : item));
  return [...presets, preset].slice(0, MAX_PLAYGROUND_PRESETS);
}

export function withoutPreset(presets: readonly PlaygroundPreset[], name: string): PlaygroundPreset[] {
  return presets.filter(item => item.name !== name);
}

/** Whether another preset can be added under `name`: a new name needs a free slot. */
export function canSavePreset(presets: readonly PlaygroundPreset[], name: string): boolean {
  const normalized = presetName(name);
  if (!normalized) return false;
  return presets.some(item => item.name === normalized) || presets.length < MAX_PLAYGROUND_PRESETS;
}
