/**
 * The console's type scale, in pixels. `index.css` declares the same steps as `--text-*` for
 * stylesheets, with the role each step serves; this copy is for what cannot read a custom
 * property: canvas painters, the code editor and exported images.
 *
 * The scale has two optical tiers (docs/dev/design.md, Optical scale). `TEXT` is the standard one.
 * A desktop screen of about 2K or wider at 100% scaling has smaller pixels than a 1080p monitor and
 * is read from further away than a laptop, so inside `LARGE_TIER_QUERY` every step takes the large
 * tier (`TEXT_LARGE`): about a thirteenth larger, held on whole pixels so glyphs stay sharp.
 */
export const TEXT = { caption: 12, body: 13, title: 16, heading: 20, figure: 24, display: 32 } as const;
export const TEXT_LARGE = { caption: 13, body: 14, title: 17, heading: 22, figure: 26, display: 34 } as const;

/** The viewport the large tier starts at; `index.css` raises the steps under the same query. */
export const LARGE_TIER_QUERY = '(min-width: 2200px)';

export type TextStep = keyof typeof TEXT;

export function isLargeTier(): boolean {
  return typeof window !== 'undefined' && typeof window.matchMedia === 'function' && window.matchMedia(LARGE_TIER_QUERY).matches;
}

/**
 * The size a step draws at on this screen. A live drawing (a canvas label, the code editor) reads
 * this rather than `TEXT`, so it stays the size of the text around it; an exported image keeps
 * `TEXT`, since it is read on another screen.
 */
export function textSize(step: TextStep): number {
  return (isLargeTier() ? TEXT_LARGE : TEXT)[step];
}
