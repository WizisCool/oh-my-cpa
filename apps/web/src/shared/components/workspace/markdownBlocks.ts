/**
 * Streaming Markdown in blocks: the part of an answer that can no longer change, and the tail that
 * is still arriving.
 *
 * A Markdown answer is re-parsed whole on every commit if it is rendered as one document, which
 * makes a long answer quadratic in its length. Split at the blank lines that end a block, every
 * finished block keeps its exact text from then on and is parsed once; only the tail is parsed
 * per commit. A split is made only where it cannot change what the document means: never inside a
 * fence, never where the next line continues a list item or an indented block, and never on a
 * line that has not finished arriving.
 */

export interface MarkdownBlocks {
  /** Finished blocks, in order. Earlier entries never change as more text arrives. */
  stable: string[];
  /** Everything after the last finished block, including a partial last line. */
  tail: string;
}

interface Fence {
  char: '`' | '~';
  length: number;
}

const FENCE = /^ {0,3}(`{3,}|~{3,})(.*)$/;
const LIST_MARKER = /^ {0,3}(?:[*+-]|\d{1,9}[.)])(?:[ \t]|$)/;

function isBlank(line: string): boolean {
  return line.trim() === '';
}

/** The fence a line opens, if it opens one. A backtick fence's info string may hold no backtick. */
function openingFence(line: string): Fence | undefined {
  const match = FENCE.exec(line);
  if (!match) return undefined;
  const marker = match[1];
  const char = marker[0] as Fence['char'];
  if (char === '`' && match[2].includes('`')) return undefined;
  return { char, length: marker.length };
}

function closesFence(line: string, fence: Fence): boolean {
  const match = /^ {0,3}(`{3,}|~{3,})[ \t]*$/.exec(line);
  return !!match && match[1][0] === fence.char && match[1].length >= fence.length;
}

/** Splits an answer into its finished blocks and the tail still being written. */
export function splitMarkdownBlocks(text: string): MarkdownBlocks {
  const lines = text.split('\n');
  const stable: string[] = [];
  let blockStart = 0;
  let fence: Fence | undefined;
  let hasList = false;
  let index = 0;
  while (index < lines.length) {
    const line = lines[index];
    if (fence) {
      if (closesFence(line, fence)) fence = undefined;
      index += 1;
      continue;
    }
    const opened = openingFence(line);
    if (opened) {
      fence = opened;
      index += 1;
      continue;
    }
    if (!isBlank(line)) {
      if (LIST_MARKER.test(line)) hasList = true;
      index += 1;
      continue;
    }
    // A blank line outside a fence. Whether it ends the block depends on the line that follows.
    // Its first character settles indentation, so a line still arriving decides that much; after
    // a list it has to be whole, because `1` could still become `1. item`.
    let next = index;
    while (next < lines.length && isBlank(lines[next])) next += 1;
    if (next >= lines.length || (next === lines.length - 1 && hasList)) break;
    const following = lines[next];
    // Indentation continues a list item or an indented code block; a marker after a list is the
    // same list. Keeping such a run together is always safe, so any doubt keeps it.
    const continues = /^[ \t]/.test(following) || (hasList && LIST_MARKER.test(following));
    if (!continues) {
      const block = lines.slice(blockStart, index).join('\n');
      if (block.trim()) stable.push(block);
      blockStart = next;
      hasList = false;
    }
    index = next;
  }
  return { stable, tail: lines.slice(blockStart).join('\n') };
}

/**
 * Whether the answer defines something a block elsewhere refers to - a reference-style link or a
 * footnote - which only a parse of the whole document can resolve.
 */
export function hasDocumentReferences(text: string): boolean {
  return /^ {0,3}\[[^\]\n]+\]:[ \t]*\S/m.test(text) || /\[\^[^\]\n]+\]/.test(text);
}

function countOutsideDoubles(text: string, char: '*' | '_'): number {
  let count = 0;
  for (let index = 0; index < text.length; index += 1) {
    if (text[index] !== char) continue;
    if (text[index + 1] === char) { index += 1; continue; }
    count += 1;
  }
  return count;
}

/**
 * The tail as it should be drawn while it is still arriving: an open fence is closed, a link whose
 * target has not arrived is shown as its words, and emphasis or code left open is closed, so raw
 * syntax never flashes on screen. Display only: what is copied or exported is the text as written.
 */
export function mendTail(tail: string): string {
  if (!tail) return tail;
  const lines = tail.split('\n');
  let fence: Fence | undefined;
  let paragraphStart = 0;
  for (let index = 0; index < lines.length; index += 1) {
    const line = lines[index];
    if (fence) {
      if (closesFence(line, fence)) {
        fence = undefined;
        paragraphStart = index + 1;
      }
      continue;
    }
    const opened = openingFence(line);
    if (opened) {
      fence = opened;
      continue;
    }
    if (isBlank(line)) paragraphStart = index + 1;
  }
  if (fence) return `${tail}${tail.endsWith('\n') ? '' : '\n'}${fence.char.repeat(fence.length)}`;

  const head = lines.slice(0, paragraphStart).join('\n');
  let paragraph = lines.slice(paragraphStart).join('\n');
  if (!paragraph.trim()) return tail;

  // A link or image whose target is still arriving reads as its words until it is whole.
  paragraph = paragraph
    .replace(/(!?)\[([^\]\n]*)\]\([^)\n]*$/, (_match, bang: string, label: string) => (bang ? '' : label))
    .replace(/(!?)\[([^\]\n]*)$/, (_match, bang: string, label: string) => (bang ? '' : label));

  let closers = '';
  const ticks = (paragraph.match(/`/g) ?? []).length;
  if (ticks % 2 === 1) {
    if (paragraph.endsWith('`')) paragraph = paragraph.slice(0, -1);
    else closers += '`';
  }
  // Emphasis is counted outside code spans; a closer has to touch the text it closes.
  const plain = (paragraph + closers).replace(/`[^`]*`/g, '').replace(/^[ \t]*[*+-][ \t]/gm, '');
  paragraph = closers ? paragraph + closers : paragraph.replace(/[ \t]+$/, '');
  closers = '';
  const singleStars = countOutsideDoubles(plain, '*');
  if (singleStars % 2 === 1) {
    if (/(^|\s)\*$/.test(paragraph)) paragraph = paragraph.slice(0, -1).replace(/[ \t]+$/, '');
    else closers += '*';
  }
  if (((plain.match(/\*\*/g) ?? []).length) % 2 === 1) {
    if (paragraph.endsWith('**')) paragraph = paragraph.slice(0, -2).replace(/[ \t]+$/, '');
    else closers += '**';
  }
  if (((plain.match(/__/g) ?? []).length) % 2 === 1) {
    if (paragraph.endsWith('__')) paragraph = paragraph.slice(0, -2).replace(/[ \t]+$/, '');
    else closers += '__';
  }
  if (/(^|\s)_$/.test(paragraph)) paragraph = paragraph.slice(0, -1).replace(/[ \t]+$/, '');
  return `${head}${paragraphStart > 0 ? '\n' : ''}${paragraph}${closers}`;
}
