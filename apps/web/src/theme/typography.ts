/**
 * The console's type scale, in pixels. `index.css` declares the same steps as `--text-*` for
 * stylesheets, with the role each step serves; this copy is for what cannot read a custom
 * property: chart labels drawn in SVG attributes, canvas painters and the code editor.
 */
export const TEXT = { caption: 12, body: 13, title: 16, heading: 20, figure: 24, display: 32 } as const;

export type TextStep = keyof typeof TEXT;
