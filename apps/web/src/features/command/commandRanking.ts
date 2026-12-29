import type React from 'react';

/** What a command leads to, which is also the group it is listed under. */
export type CommandKind = 'page' | 'setting' | 'preference' | 'credential' | 'connection' | 'model' | 'action';

export interface Command {
  id: string;
  kind: CommandKind;
  label: string;
  /** Where it lives or what it is, after the name: a section, a provider. */
  detail?: string;
  /** The machine's own name for it, printed as code and searchable: a YAML path, a routing prefix. */
  code?: string;
  icon?: React.ReactNode;
  /** Words it also answers to that are not printed: an address, an English name. */
  keywords?: string;
  /** Acts where the reader is, so focus goes back there; any other command moves them on. */
  isInPlace?: boolean;
  run: () => void;
}

export interface CommandGroup {
  kind: CommandKind;
  commands: Command[];
}

/** Enough of a kind to find the one meant; typing one more letter is quicker than reading more. */
const LIMITS: Readonly<Record<CommandKind, number>> = { page: 6, credential: 6, connection: 6, model: 6, action: 5, preference: 6, setting: 8 };
/** Settings come last among equals, the console's own before CPA's: there are far more of them than of anything else. */
const KIND_ORDER: readonly CommandKind[] = ['page', 'credential', 'connection', 'model', 'action', 'preference', 'setting'];

const LABEL_START = 8;
const WORD_START = 5;
const IN_LABEL = 3;
const IN_KEYWORDS = 1;

function wordScore(label: string, keywords: string, word: string): number {
  const at = label.indexOf(word);
  if (at === 0) return LABEL_START;
  if (at > 0) return /[\s/._-]/.test(label[at - 1]) ? WORD_START : IN_LABEL;
  return keywords.includes(word) ? IN_KEYWORDS : 0;
}

/** How well a command answers what was typed; 0 when a word of it is found nowhere. */
export function commandScore(command: Pick<Command, 'label' | 'detail' | 'code' | 'keywords'>, words: readonly string[]): number {
  const label = command.label.toLowerCase();
  const keywords = `${command.detail ?? ''}\n${command.code ?? ''}\n${command.keywords ?? ''}`.toLowerCase();
  let total = 0;
  for (const word of words) {
    const score = wordScore(label, keywords, word);
    if (score === 0) return 0;
    total += score;
  }
  // Of two names that both start with the word, the shorter one is the closer match.
  return total + 1 / (1 + label.length);
}

/**
 * The commands to list for what was typed. With nothing typed the list is the console's map: its
 * pages and what can be done from anywhere. With a query the group holding the best match leads,
 * and groups that match equally well keep their usual order.
 */
export function rankCommands(commands: readonly Command[], query: string): CommandGroup[] {
  const words = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
  if (words.length === 0) {
    return KIND_ORDER
      .filter((kind) => kind === 'page' || kind === 'action')
      .map((kind) => ({ kind, commands: commands.filter((command) => command.kind === kind) }))
      .filter((group) => group.commands.length > 0);
  }
  const ranked = commands
    .map((command, index) => ({ command, index, score: commandScore(command, words) }))
    .filter((entry) => entry.score > 0)
    .sort((left, right) => right.score - left.score || left.index - right.index);
  return KIND_ORDER
    .map((kind) => ({ kind, entries: ranked.filter((entry) => entry.command.kind === kind).slice(0, LIMITS[kind]) }))
    .filter((group) => group.entries.length > 0)
    .sort((left, right) => Math.floor(right.entries[0].score) - Math.floor(left.entries[0].score))
    .map(({ kind, entries }) => ({ kind, commands: entries.map((entry) => entry.command) }));
}
