/**
 * OMC-native Generative UI theme bridge.
 *
 * Components read OMC's CSS custom properties (`--surface`, `--fg`, `--shadow-edge`, etc.)
 * directly so palette switches, dark/light mode, and font choices repaint automatically.
 * Only the resolved categorical chart palette is passed here for SVG/Recharts series colors.
 */

export type OpenUIThemeMode = 'light' | 'dark';

export interface OpenUITheme {
  series: readonly string[];
}

export function openUITheme(series: readonly string[]): OpenUITheme {
  return { series: series.filter((color): color is string => !!color) };
}
