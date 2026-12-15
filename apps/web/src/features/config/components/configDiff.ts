import { structuredPatch } from 'diff';
import { Document } from 'yaml';
import type { ConfigChange } from '../../../shared/types/configManagement';

interface DiffLine {
  kind: 'added' | 'removed' | 'context';
  oldLine?: number;
  newLine?: number;
  text: string;
}

export interface ConfigSaveReview {
  diff: ConfigDiff;
  description: string;
  confirm: () => Promise<void>;
}

interface ConfigDiff {
  hunks: DiffLine[][];
  added: number;
  removed: number;
}

export function sourceDiff(before: string, after: string): ConfigDiff {
  const diff: ConfigDiff = { added: 0, removed: 0, hunks: [] };
  const patch = structuredPatch('', '', before, after, '', '', { context: 2 });
  for (const hunk of patch.hunks) {
    let oldLine = hunk.oldStart;
    let newLine = hunk.newStart;
    const lines: DiffLine[] = [];
    for (const row of hunk.lines) {
      const text = row.slice(1).replace(/\r$/, '');
      switch (row[0]) {
        case '-':
          lines.push({ kind: 'removed', text, oldLine });
          oldLine++;
          diff.removed++;
          break;
        case '+':
          lines.push({ kind: 'added', text, newLine });
          newLine++;
          diff.added++;
          break;
        case ' ':
          lines.push({ kind: 'context', text, oldLine, newLine });
          oldLine++;
          newLine++;
      }
    }
    diff.hunks.push(lines);
  }
  return diff;
}

// Apply only the outgoing patch to a normalized copy. Expand YAML aliases
// so each path in the patch can be edited independently.
export function visualDiff(baseline: Document | null, changes: ConfigChange[]) {
  const original = baseline?.toJS();
  const preview = new Document(original ?? {}, { aliasDuplicateObjects: false });
  const before = original == null ? '' : preview.toString();
  for (const { path, value, remove } of changes) {
    if (remove) preview.deleteIn(path);
    else preview.setIn(path, preview.createNode(value));
  }
  return sourceDiff(before, preview.toString());
}
