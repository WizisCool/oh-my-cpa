import React from 'react';
import { usePrefersReducedMotion } from '../../hooks/usePrefersReducedMotion';

/**
 * Text that decodes into place: each character runs through random glyphs and settles, left to
 * right, as if being deciphered. It plays when the text first appears and whenever it changes, as
 * on a change of language, and a change mid-way simply starts the new text's decode. A glyph is
 * drawn from the character's own script - Latin letters and digits for those, and for Han the Han
 * characters of the old and the new text, which the page has already loaded, so scrambling never
 * fetches another font shard - so in the console's monospaced face every character keeps its width
 * and the line never shifts while it settles.
 *
 * Screen readers read the text itself; the scrambled copy is hidden from them, and once settled the
 * text is rendered plainly.
 */

const LATIN = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789';
/** Frames between glyph changes: a glyph read for a moment reads as code, one per frame as noise. */
const STEP_MS = 40;

const isWide = (character: string) => (character.codePointAt(0) ?? 0) >= 0x2e80;
const pick = <T,>(items: ArrayLike<T>) => items[Math.floor(Math.random() * items.length)];

function glyphFor(character: string, wide: readonly string[]): string {
  if (isWide(character)) return wide.length > 0 ? pick(wide) : character;
  if (/[A-Za-z0-9]/.test(character)) return pick(LATIN);
  return character;
}

export function ScrambleText({ text, durationMs = 560 }: { text: string; durationMs?: number }) {
  const [shown, setShown] = React.useState<string | undefined>(undefined);
  const previousRef = React.useRef('');
  const isReduced = usePrefersReducedMotion();
  const wasReducedRef = React.useRef(isReduced);

  React.useEffect(() => {
    const previous = previousRef.current;
    const wasReduced = wasReducedRef.current;
    previousRef.current = text;
    wasReducedRef.current = isReduced;
    // Reduced motion stops a decode at once and shows the text; turning it back on has nothing new
    // to decode.
    if (isReduced || typeof requestAnimationFrame !== 'function') {
      setShown(undefined);
      return undefined;
    }
    if (wasReduced && previous === text) return undefined;
    const characters = Array.from(text);
    const wide = [...new Set(Array.from(previous + text).filter(isWide))];
    const startedAt = performance.now();
    let lastStep = 0;
    let frame = 0;
    const step = (now: number) => {
      const progress = (now - startedAt) / durationMs;
      if (progress >= 1) {
        setShown(undefined);
        return;
      }
      if (now - lastStep >= STEP_MS) {
        lastStep = now;
        // A short lead of scrambled glyphs before the first settles, then they settle in a sweep.
        const settled = Math.floor(Math.max(0, progress * 1.25 - 0.25) * characters.length);
        setShown(characters.map((character, index) => (index < settled ? character : glyphFor(character, wide))).join(''));
      }
      frame = requestAnimationFrame(step);
    };
    frame = requestAnimationFrame(step);
    return () => cancelAnimationFrame(frame);
  }, [text, durationMs, isReduced]);

  if (shown === undefined) return <>{text}</>;
  return (
    <>
      <span aria-hidden="true">{shown}</span>
      <span className="sr-only">{text}</span>
    </>
  );
}
