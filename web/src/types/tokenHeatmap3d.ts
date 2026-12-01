import { hexToRgb, mixOklch } from '../theme/colorMath';
import { heatmapRampPosition } from '../theme/heatmapRamp';
import type { ThemeMode, ThemePalette } from '../theme/palette';
import {
  fitHeatmapCell,
  type HeatmapCellState,
  type HeatmapFlatGeometry,
  type HeatmapViewportHint,
} from './tokenHeatmap';

/**
 * Isometric geometry, rounded-square prism projection, camera zoom/pan, and OKLCH shading
 * helpers for the 3D token-activity heatmap.
 *
 * Pure math with zero DOM or React dependencies so every projection, painter's order,
 * rounded-prism silhouette, auto-zoom camera calculation, cursor-anchored wheel zoom, and
 * palette shading decision can be verified directly in the fast logic suite, and so the
 * whole module stays strictly inside the lazy 3D chunk.
 *
 * Each calendar day is a rounded square tile. When entering 3D the frame starts on the 2D grid's
 * own squares, measured from the DOM (`HeatmapFlatGeometry`): same pitch, side, corner radius,
 * scroll offset and colour, so the canvas takes over without a fade. The plane then tips back
 * into the isometric view (`azimuth = 32°`, `tilt = 0.5`) and measured days rise as rounded
 * square prisms. Returning to 2D plays the reverse and lands on the grid's squares again.
 */
export const ISO = Object.freeze({
  /** Resting foreshortening factor (`ry / rx`) in 3D isometric view. */
  tilt: 0.5,
  /** Un-foreshortened factor when lying flat as a 2D grid (`tiltMorph = 0`). */
  flatTilt: 1,
  /** Screen height per ground height unit, relative to cell pitch. */
  lift: 0.84,
  /** Half-side of each rounded square tile/prism in cell-pitch units (`side = 0.78`, gap `0.22`). */
  half: 0.39,
  /** Corner rounding share along each half-edge, matching OMC's `--radius-xs` cell corners. */
  cornerFrac: 0.22,
  /** Thickness of flat unrecorded / recorded-empty tiles once tipped into 3D. */
  disc: 0.08,
  /** Shortest measured column so recorded traffic always stands above empty tiles. */
  minHeight: 0.34,
  /** Tallest peak column in cell-pitch units (balanced for compact half-width panels). */
  tallest: 4.4,
  /** Resting azimuth in degrees. */
  azimuth: 32,
  /** Strictly horizontal 2D grid azimuth (`tiltMorph = 0`). */
  flatAzimuth: 0,
  /** Maximum horizontal drag rotation from the resting azimuth, in degrees. */
  maxTurn: 24,
  /** Minimum zoom factor (`1.0` frames the entire rolling year inside the stage). */
  minZoom: 1,
  /** Maximum zoom factor for close-up inspection on compact viewports. */
  maxZoom: 4.5,
  /** Stage 1 (2D -> 3D): plane tip-over duration in milliseconds. */
  tipDurationMs: 340,
  /** Delay before Stage 2 column extrusion begins (the plane is ~80% laid down by then). */
  extrudeStartMs: 220,
  /** Stage 2 (2D -> 3D): per-bar rise duration in milliseconds. */
  growMs: 420,
  /** Stage 2 wave: extra delay for the columns farthest from the centre of the view. */
  waveMs: 180,
  /** Stage 2 wave: extra delay per weekday row, so a week rises front to back. */
  rowWaveMs: 8,
  /** Reverse Stage 1 (3D -> 2D): columns retract into flat tiles. */
  retractMs: 220,
  /** Reverse Stage 2 (3D -> 2D): delay before the flat plate begins standing back upright. */
  standStartMs: 140,
  /** Reverse Stage 2 (3D -> 2D): plane stand-up duration in milliseconds. */
  standDurationMs: 300,
  /** Zoom factor of one wheel notch, one zoom button press or one `+`/`-` key. */
  zoomStep: 1.35,
});

/** Total length of the 3D -> 2D choreography, which the panel's fallback timer must outlast. */
export const ISO_EXIT_MS = Math.max(ISO.retractMs, ISO.standStartMs + ISO.standDurationMs);

/** Quantised ramp levels matching the 2D heatmap's twenty-one steps (`0..20`). */
export const ISO_RAMP_STEPS = 20;

export const ISO_STAGE_PAD = Object.freeze({ x: 14, top: 10, bottom: 12 });

/**
 * Ground room in front of the Sunday row for the month labels that lie on the plane in 3D, in
 * weekday rows. The field's extent includes it, so the camera frames the labels with the columns.
 */
export const ISO_LABEL_ROOM = 1.4;

/**
 * Month labels lying on the ground in 3D: their size relative to the 2D axis, and how far their
 * height is foreshortened beyond the plane's own `tilt`, which would squash a 12px label to 6px.
 */
export const ISO_GROUND_TEXT = Object.freeze({ scale: 1.1, depth: 1.3 });

/**
 * The legend's five swatches as 3D steps: footprint half-side in CSS pixels (small enough that the
 * rotated squares do not touch at the legend's 15px pitch), column heights from "less" to "more",
 * and the stagger of their rise, which follows the field's wave.
 */
export const ISO_LEGEND = Object.freeze({
  half: 4.4,
  heights: Object.freeze([2.5, 5, 7.5, 10, 12.5]),
  staggerMs: 45,
  /** Ramp step of each swatch, matching the 2D legend's quiet shares (100%, 75%, ... 0%). */
  rampSteps: Object.freeze([0, 5, 10, 15, 20]),
});

/** A 2D affine `(a, b, c, d, e, f)` in `CanvasRenderingContext2D.setTransform` order. */
export interface IsoAffine {
  a: number;
  b: number;
  c: number;
  d: number;
  e: number;
  f: number;
}

export function createIsoAffine(): IsoAffine {
  return { a: 1, b: 0, c: 0, d: 1, e: 0, f: 0 };
}

/**
 * Maps text pixels lying on the ground to canvas pixels: text x runs along the weeks, text y runs
 * toward the viewer along the weekdays, and the origin sits at ground point `(gx, gy)`.
 *
 * `textScale` sizes the text against screen pixels and `depthScale` stretches its height against
 * the plane's foreshortening; at the flat frame with `textScale = 1` and `depthScale = 1 / tilt`
 * the matrix is a plain translation, so the label is the grid's own label.
 */
export function isoGroundTextMatrix(
  view: IsoScreenTransform,
  gx: number,
  gy: number,
  textScale: number,
  depthScale: number,
  out: IsoAffine,
): IsoAffine {
  const rad = (view.azimuth * Math.PI) / 180;
  const cos = Math.cos(rad);
  const sin = Math.sin(rad);
  out.a = textScale * cos;
  out.b = textScale * sin * view.tilt;
  out.c = -textScale * sin * depthScale;
  out.d = textScale * cos * view.tilt * depthScale;
  out.e = view.ox + view.scale * (gx * cos - gy * sin);
  out.f = view.oy + view.scale * (gx * sin + gy * cos) * view.tilt;
  return out;
}

/** Whether a `width` x `height` text box under `m` lands fully inside the canvas, with `inset` to spare. */
export function isoAffineBoxInside(m: IsoAffine, width: number, height: number, canvasW: number, canvasH: number, inset = 2): boolean {
  for (let corner = 0; corner < 4; corner += 1) {
    const x = corner & 1 ? width : 0;
    const y = corner & 2 ? height : 0;
    const sx = m.a * x + m.c * y + m.e;
    const sy = m.b * x + m.d * y + m.f;
    if (sx < inset || sx > canvasW - inset || sy < inset || sy > canvasH - inset) return false;
  }
  return true;
}

/** Hermite step from `edge0` to `edge1`, for the labels' cross-over during the tip. */
export function smoothstep(edge0: number, edge1: number, value: number): number {
  const p = clamp((value - edge0) / (edge1 - edge0), 0, 1);
  return p * p * (3 - 2 * p);
}

export type Rgb255 = readonly [number, number, number];

export interface Point2D {
  readonly x: number;
  readonly y: number;
}

/**
 * Shared screen-space footprint for all rounded square prisms on a single frame.
 *
 * Computed ONCE per frame from `(azimuth, tilt, scale)` and reused across all ~371 bars for
 * zero per-bar trigonometry, seam-free beveled gradient stops, and O(1) parallelogram picking.
 */
export interface IsoPrismFrame {
  readonly exX: number;
  readonly exY: number;
  readonly eyX: number;
  readonly eyY: number;
  /** Four square vertices around `(0, 0)`: P0 back, P1 right, P2 front, P3 left. */
  readonly p0: Point2D;
  readonly p1: Point2D;
  readonly p2: Point2D;
  readonly p3: Point2D;
  /** Rounded-corner trim points `(a_i -> p_i -> b_i)` along the clockwise perimeter. */
  readonly a0: Point2D;
  readonly b0: Point2D;
  readonly a1: Point2D;
  readonly b1: Point2D;
  readonly a2: Point2D;
  readonly b2: Point2D;
  readonly a3: Point2D;
  readonly b3: Point2D;
  /** Exact leftmost and rightmost vertical silhouette tangents via de Casteljau subdivision. */
  readonly leftPt: Point2D;
  readonly leftCtrl: Point2D;
  readonly rightPt: Point2D;
  readonly rightCtrl: Point2D;
  readonly leftX: number;
  readonly rightX: number;
  /** Normalised `[0..1]` horizontal gradient stops across `[leftX, rightX]` for the front bevel. */
  readonly uLeftBevel: number;
  readonly uFrontMid: number;
  readonly uRightBevel: number;
  /** Vertical half-extent of the footprint (`Math.abs(p2.y)`). */
  readonly halfHeightY: number;
  /** Inverse 2×2 basis determinant for fast local-coordinate hit testing. */
  readonly det: number;
}

export interface IsoBarGeometry {
  day: string;
  column: number;
  row: number;
  state: HeatmapCellState;
  tokens: number;
  requests: number;
  /** Quantised ramp step (`0..ISO_RAMP_STEPS`) for measured bars, or `-1` for flat tiles. */
  rampStep: number;
  /** Full resting height in cell-pitch units (`0` for unrecorded / empty tiles). */
  height: number;
  /** Entrance wave start delay in milliseconds. */
  delay: number;
  /** Animated hover/focus lift progress (`0..1`). */
  lift: number;
  /** Projected ground coordinates (cached per azimuth). */
  u: number;
  v: number;
  /** Screen-space geometry updated per draw frame. */
  sx: number;
  sy: number;
  /** Current top centre Y (includes tip-over, extrusion, and active lift). */
  st: number;
  /** Resting lifted top centre Y, used to anchor tooltips without frame jitter. */
  targetTopY: number;
}

export interface IsoExtent {
  minX: number;
  maxX: number;
  minY: number;
  maxY: number;
  w: number;
  h: number;
}

export interface IsoCamera {
  zoom: number;
  panU: number;
  panV: number;
}

export interface IsoPrismColors {
  top: string;
  left: string;
  mid: string;
  right: string;
  rim: string;
}

export interface IsoTileColors {
  top: string;
  left: string;
  right: string;
}

export interface IsoThemeColors {
  isDark: boolean;
  bg: Rgb255;
  fg: Rgb255;
  fg2: Rgb255;
  muted: string;
  /** Ink of the month labels lying on the ground, and the one-pixel shade that gives them thickness. */
  labelInk: string;
  labelShade: string;
  shade: Rgb255;
  shadowFill: string;
  unrecordedBase: Rgb255;
  emptyBase: Rgb255;
  /** Base RGB for each quantised ramp step `0..ISO_RAMP_STEPS`, derived in OKLCH. */
  rampBases: readonly Rgb255[];
}

export function clamp(value: number, min: number, max: number): number {
  return Math.min(Math.max(value, min), max);
}

export function lerp(from: number, to: number, t: number): number {
  return from + (to - from) * t;
}

/** Smooth deceleration curve (`1 - (1 - t)^3`) for plane tip-over and retraction. */
export function easeOutCubic(progress: number): number {
  const p = clamp(progress, 0, 1);
  return 1 - (1 - p) ** 3;
}

/** Symmetric S-curve for graceful tipping/standing motion. */
export function easeInOutCubic(progress: number): number {
  const p = clamp(progress, 0, 1);
  return p < 0.5 ? 4 * p * p * p : 1 - ((-2 * p + 2) ** 3) / 2;
}

/** Inverse of `easeInOutCubic`, so a reversed tip-over resumes from the plane's current angle. */
export function invertEaseInOutCubic(value: number): number {
  const y = clamp(value, 0, 1);
  return y < 0.5 ? Math.cbrt(y / 4) : 1 - Math.cbrt(2 * (1 - y)) / 2;
}

/**
 * Critically damped arrival for a column rising out of its tile: fast off the plate and settled
 * without overshoot, because the columns arrive on their own rather than under the hand.
 */
export function easeOutQuart(progress: number): number {
  const p = clamp(progress, 0, 1);
  return 1 - (1 - p) ** 4;
}

/**
 * Height (in cell-pitch units) for one calendar day.
 *
 * Uses the same square-root `heatmapRampPosition` curve as the 2D grid's colour scale so
 * column height and colour saturation agree across orders-of-magnitude token volumes.
 */
export function isoBarHeight(tokens: number, maxTokens: number, state: HeatmapCellState): number {
  if (state !== 'measured') return 0;
  const position = heatmapRampPosition(tokens, maxTokens);
  return ISO.minHeight + (ISO.tallest - ISO.minHeight) * position;
}

/**
 * Extra rise delay for one column of the Stage 2 wave.
 *
 * The wave starts at the centre of what the reader is looking at and runs outward, so the weeks in
 * view rise first instead of waiting for a sweep that began off screen.
 */
export function isoWaveDelay(column: number, row: number, anchorColumn: number, halfSpan: number): number {
  const reach = clamp(Math.abs(column - anchorColumn) / Math.max(halfSpan, 2), 0, 1);
  return reach * ISO.waveMs + row * ISO.rowWaveMs;
}

/** Longest delay `isoWaveDelay` can return. */
export const ISO_WAVE_MAX_MS = ISO.waveMs + 6 * ISO.rowWaveMs;

/** Ground-plane projection using precomputed `cos(rad)` and `sin(rad)` for the hot draw path. */
export function isoGroundTrig(
  column: number,
  row: number,
  columns: number,
  cos: number,
  sin: number,
): { u: number; v: number } {
  const x = column + 0.5 - columns / 2;
  const y = row + 0.5 - 3.5;
  return { u: x * cos - y * sin, v: x * sin + y * cos };
}

/** Ground-plane position of a cell centre, rotated by `azimuthDeg` around the field centre. */
export function isoGround(
  column: number,
  row: number,
  columns: number,
  azimuthDeg: number,
): { u: number; v: number } {
  const rad = (azimuthDeg * Math.PI) / 180;
  return isoGroundTrig(column, row, columns, Math.cos(rad), Math.sin(rad));
}

function lerpPoint(a: Point2D, b: Point2D, t: number): Point2D {
  return { x: a.x + (b.x - a.x) * t, y: a.y + (b.y - a.y) * t };
}

function evalQuad(a: Point2D, p: Point2D, b: Point2D, t: number): Point2D {
  const u = 1 - t;
  return {
    x: u * u * a.x + 2 * u * t * p.x + t * t * b.x,
    y: u * u * a.y + 2 * u * t * p.y + t * t * b.y,
  };
}

/** Solves `dQ_x / dt = 0` on quadratic Bezier `(a, p, b)` for exact vertical silhouette tangents. */
function quadExtremumX(a: Point2D, p: Point2D, b: Point2D, fallbackT: number): number {
  const denom = 2 * p.x - a.x - b.x;
  if (Math.abs(denom) < 1e-6) return fallbackT;
  return clamp((p.x - a.x) / denom, 0, 1);
}

/**
 * Builds the shared rounded-square prism footprint for one animation frame.
 * Works continuously for every azimuth in `[0°, 60°]` and tilt in `(0, 1]`, degenerating cleanly
 * to an axis-aligned rounded 2D square at `azimuth = 0°, tilt = 1`.
 *
 * `halfRatio` and `cornerFrac` default to the 3D proportions; the tip-over passes the 2D grid's own
 * square side and corner radius at its flat end so the two views draw the same square.
 */
export function buildIsoPrismFrame(
  azimuthDeg: number,
  tilt: number,
  scale: number,
  halfRatio: number = ISO.half,
  cornerFrac: number = ISO.cornerFrac,
  halfRatioY: number = halfRatio,
): IsoPrismFrame {
  const rad = (azimuthDeg * Math.PI) / 180;
  const cos = Math.cos(rad);
  const sin = Math.sin(rad);
  const halfX = halfRatio * scale;
  const halfY = halfRatioY * scale;

  const exX = halfX * cos;
  const exY = halfX * sin * tilt;
  const eyX = -halfY * sin;
  const eyY = halfY * cos * tilt;

  const p0: Point2D = { x: -exX - eyX, y: -exY - eyY }; // back
  const p1: Point2D = { x: exX - eyX, y: exY - eyY };   // right
  const p2: Point2D = { x: exX + eyX, y: exY + eyY };   // front
  const p3: Point2D = { x: -exX + eyX, y: -exY + eyY }; // left

  const c = clamp(cornerFrac, 0, 0.5);
  const a0 = lerpPoint(p0, p3, c);
  const b0 = lerpPoint(p0, p1, c);
  const a1 = lerpPoint(p1, p0, c);
  const b1 = lerpPoint(p1, p2, c);
  const a2 = lerpPoint(p2, p1, c);
  const b2 = lerpPoint(p2, p3, c);
  const a3 = lerpPoint(p3, p2, c);
  const b3 = lerpPoint(p3, p0, c);

  // Left silhouette tangent lies on the rounded corner at P3 (`b3 -> p3 -> a3`, ordered top-to-front).
  const tL = quadExtremumX(b3, p3, a3, 0);
  const leftPt = evalQuad(b3, p3, a3, tL);
  const leftCtrl = lerpPoint(p3, a3, tL);

  // Right silhouette tangent lies on the rounded corner at P1 (`b1 -> p1 -> a1`, ordered front-to-top).
  const tR = quadExtremumX(b1, p1, a1, 1);
  const rightPt = evalQuad(b1, p1, a1, tR);
  const rightCtrl = lerpPoint(b1, p1, tR);

  const leftX = leftPt.x;
  const rightX = rightPt.x;
  const spanX = Math.max(rightX - leftX, 1e-4);

  // Front corner bevel spans `[b2.x, a2.x]` (left-to-right across the front corner P2).
  const rawLeftBevel = (b2.x - leftX) / spanX;
  const rawRightBevel = (a2.x - leftX) / spanX;
  const uLeftBevel = clamp(Math.min(rawLeftBevel, rawRightBevel), 0.02, 0.94);
  const uRightBevel = clamp(Math.max(rawLeftBevel, rawRightBevel), uLeftBevel + 0.03, 0.98);
  const uFrontMid = (uLeftBevel + uRightBevel) / 2;

  return {
    exX,
    exY,
    eyX,
    eyY,
    p0,
    p1,
    p2,
    p3,
    a0,
    b0,
    a1,
    b1,
    a2,
    b2,
    a3,
    b3,
    leftPt,
    leftCtrl,
    rightPt,
    rightCtrl,
    leftX,
    rightX,
    uLeftBevel,
    uFrontMid,
    uRightBevel,
    halfHeightY: Math.abs(p2.y),
    det: exX * eyY - exY * eyX,
  };
}

/**
 * Projects every bar's ground `(u, v)` for `azimuthDeg` and returns the bounding extent in
 * ground units (at the given `tilt` and optional `heightScale` for flat-2D framing).
 *
 * Allocation-free over the bars, because it runs on every frame of a turn or tip-over. Pass
 * `writeBars = false` to measure an extent at another azimuth without moving the bars.
 */
export function projectIsoField(
  bars: readonly IsoBarGeometry[],
  columns: number,
  azimuthDeg: number,
  tilt: number = ISO.tilt,
  heightScale = 1,
  writeBars = true,
): IsoExtent {
  const safeColumns = Math.max(columns, 1);
  const rad = (azimuthDeg * Math.PI) / 180;
  const cos = Math.cos(rad);
  const sin = Math.sin(rad);

  const c0 = isoGroundTrig(-0.5, -0.5, safeColumns, cos, sin);
  const c1 = isoGroundTrig(safeColumns - 0.5, -0.5, safeColumns, cos, sin);
  // The front edge carries the month labels once the plane lies down (none on the flat frame).
  const frontRow = 6.5 + ISO_LABEL_ROOM * clamp(heightScale, 0, 1);
  const c2 = isoGroundTrig(-0.5, frontRow, safeColumns, cos, sin);
  const c3 = isoGroundTrig(safeColumns - 0.5, frontRow, safeColumns, cos, sin);

  const marginX = ISO.half * (Math.abs(cos) + Math.abs(sin)) + 0.14;
  const marginY = ISO.half * (Math.abs(cos) + Math.abs(sin)) * tilt + 0.18;

  const minX = Math.min(c0.u, c1.u, c2.u, c3.u) - marginX;
  const maxX = Math.max(c0.u, c1.u, c2.u, c3.u) + marginX;
  const maxY = Math.max(c0.v, c1.v, c2.v, c3.v) * tilt + marginY;
  let minY = Math.min(c0.v, c1.v, c2.v, c3.v) * tilt - marginY;

  const halfColumns = safeColumns / 2;
  let hasMeasured = false;
  for (const bar of bars) {
    const x = bar.column + 0.5 - halfColumns;
    const y = bar.row - 3;
    const v = x * sin + y * cos;
    if (writeBars) {
      bar.u = x * cos - y * sin;
      bar.v = v;
    }
    if (bar.height > 0 && heightScale > 0) {
      hasMeasured = true;
      const topY = v * tilt - marginY - bar.height * heightScale * ISO.lift;
      if (topY < minY) minY = topY;
    }
  }

  if (!hasMeasured && heightScale > 0) {
    minY -= 0.9 * heightScale;
  }

  const paddedMinY = minY - 0.25 * heightScale;
  return {
    minX,
    maxX,
    minY: paddedMinY,
    maxY,
    w: maxX - minX,
    h: maxY - paddedMinY,
  };
}

/**
 * Clamps `(panU, panV)` so the camera stays locked to the rotated calendar strip rather than
 * drifting into the empty bottom-left / top-right voids of the axis-aligned bounding box.
 * Dragging horizontally therefore naturally glides along the diagonal 3D timeline.
 */
export function clampIsoPan(
  panU: number,
  panV: number,
  fit: IsoExtent,
  availW: number,
  availH: number,
  scale: number,
  columns?: number,
  azimuthDeg: number = ISO.azimuth,
  tilt: number = ISO.tilt,
): { panU: number; panV: number; maxPanU: number; maxPanV: number } {
  if (!(scale > 0)) return { panU: 0, panV: 0, maxPanU: 0, maxPanV: 0 };
  const maxPanU = Math.max(0, fit.w / 2 - availW / (2 * scale));
  const maxPanV = Math.max(0, fit.h / 2 - availH / (2 * scale));
  if (maxPanU === 0 && maxPanV === 0) {
    return { panU: 0, panV: 0, maxPanU: 0, maxPanV: 0 };
  }

  let nextU = maxPanU === 0 ? 0 : clamp(panU, -maxPanU, maxPanU);
  let nextV = maxPanV === 0 ? 0 : clamp(panV, -maxPanV, maxPanV);

  // When strip dimensions are known and tilted, constrain the camera focus to the rotated 53×7
  // calendar corridor so diagonal panning never wanders into empty canvas corners.
  if (columns && columns > 1 && Math.abs(azimuthDeg) > 1 && tilt > 0.1) {
    const rad = (azimuthDeg * Math.PI) / 180;
    const cos = Math.cos(rad);
    const sin = Math.sin(rad);
    const fitCx = (fit.minX + fit.maxX) / 2;
    const fitCy = (fit.minY + fit.maxY) / 2;

    const uCenter = fitCx + nextU;
    const vCenter = (fitCy + nextV) / tilt;
    const stripX = uCenter * cos + vCenter * sin;
    const stripY = -uCenter * sin + vCenter * cos;

    const halfCols = columns / 2;
    const halfWCols = (availW / (2 * scale)) / Math.max(Math.abs(cos), 0.15);
    const halfHCols = (availH / (2 * scale)) / Math.max(Math.abs(sin) * tilt, 0.15);
    const halfVisibleCols = Math.min(halfCols, Math.min(halfWCols, halfHCols) * 0.82);
    const maxStripX = Math.max(0, halfCols - halfVisibleCols);
    const maxStripY = Math.max(0, Math.min(2.4, 3.5 - (availH / (2 * scale * tilt)) * 0.25));

    const clampedX = clamp(stripX, -maxStripX, maxStripX);
    const clampedY = clamp(stripY, -maxStripY, maxStripY);

    const reconU = clampedX * cos - clampedY * sin - fitCx;
    const reconV = (clampedX * sin + clampedY * cos) * tilt - fitCy;
    nextU = maxPanU === 0 ? 0 : clamp(reconU, -maxPanU, maxPanU);
    nextV = maxPanV === 0 ? 0 : clamp(reconV, -maxPanV, maxPanV);
  }

  return { panU: nextU, panV: nextV, maxPanU, maxPanV };
}

/** Where the field sits on screen for one frame: `screen = (ox, oy) + scale * (u, v * tilt)`. */
export interface IsoScreenTransform {
  azimuth: number;
  tilt: number;
  scale: number;
  ox: number;
  oy: number;
  /** Half of a square's side along columns, in ground units (column pitch = 1). */
  halfRatio: number;
  /** Half of a square's side along rows before `tilt`, keeping flat squares `cell × cell` when `rowPitch !== colPitch`. */
  halfRatioY: number;
  /** Corner rounding share along each half-edge (see `buildIsoPrismFrame`). */
  cornerFrac: number;
  /** Canvas x left of which nothing is drawn (the 2D grid's pinned weekday gutter). */
  clipLeft: number;
}

/** The flat (2D) end of the tip-over, plus the week the motion is anchored on. */
export interface IsoFlatEndpoint {
  scale: number;
  tilt: number;
  ox: number;
  oy: number;
  halfRatio: number;
  halfRatioY: number;
  cornerFrac: number;
  clipLeft: number;
  /** The week at the centre of the 2D view; it stays under the reader's eye through the motion. */
  anchorColumn: number;
  /** Half the number of weeks in view, which sizes the Stage 2 wave. */
  halfSpan: number;
}

export function createIsoScreenTransform(): IsoScreenTransform {
  return {
    azimuth: ISO.azimuth,
    tilt: ISO.tilt,
    scale: 1,
    ox: 0,
    oy: 0,
    halfRatio: ISO.half,
    halfRatioY: ISO.half,
    cornerFrac: ISO.cornerFrac,
    clipLeft: 0,
  };
}

/**
 * The flat endpoint matching the measured 2D grid exactly.
 *
 * One ground unit is one week pitch, the vertical pitch rides on `tilt` (the grid may space weeks
 * wider than weekdays when it stretches to the panel's height), and the square side and corner
 * radius are the grid's own, so the first and last frames of the tip-over are the grid's squares.
 */
export function isoFlatEndpointFromGeometry(
  geometry: HeatmapFlatGeometry,
  columns: number,
  stageWidth: number,
): IsoFlatEndpoint | null {
  const { colPitch, rowPitch, cell } = geometry;
  if (!(colPitch > 0) || !(rowPitch > 0) || !(cell > 0)) return null;
  const safeColumns = Math.max(columns, 1);
  const visibleLeft = Math.max(geometry.clipLeft, geometry.originX);
  const visibleRight = Math.min(stageWidth, geometry.originX + safeColumns * colPitch);
  const centerX = (visibleLeft + visibleRight) / 2;
  return {
    scale: colPitch,
    tilt: rowPitch / colPitch,
    ox: geometry.originX + (safeColumns / 2 - 0.5) * colPitch + cell / 2,
    oy: geometry.originY + 3 * rowPitch + cell / 2,
    halfRatio: cell / (2 * colPitch),
    halfRatioY: cell / (2 * rowPitch),
    cornerFrac: clamp(geometry.radius / cell, 0, 0.5),
    clipLeft: Math.max(0, geometry.clipLeft),
    anchorColumn: clamp((centerX - geometry.originX - cell / 2) / colPitch, 0, safeColumns - 1),
    halfSpan: Math.max(1, (visibleRight - visibleLeft) / colPitch / 2),
  };
}

/**
 * A flat endpoint framed by a camera over `flatExtent`, for a tip-over with no measured grid to
 * land on (the grid has not laid out yet). The tip still starts flat on the same weeks.
 */
export function isoFlatEndpointFromCamera(
  camera: IsoCamera,
  flatExtent: IsoExtent,
  width: number,
  height: number,
  columns: number,
): IsoFlatEndpoint {
  const safeColumns = Math.max(columns, 1);
  const availW = Math.max(1, width - ISO_STAGE_PAD.x * 2);
  const availH = Math.max(1, height - ISO_STAGE_PAD.top - ISO_STAGE_PAD.bottom);
  const scale = Math.max(1e-4, Math.min(availW / flatExtent.w, availH / flatExtent.h) * camera.zoom);
  const ox = width / 2 - ((flatExtent.minX + flatExtent.maxX) / 2 + camera.panU) * scale;
  const oy = ISO_STAGE_PAD.top + availH / 2 - ((flatExtent.minY + flatExtent.maxY) / 2 + camera.panV) * scale;
  return {
    scale,
    tilt: ISO.flatTilt,
    ox,
    oy,
    halfRatio: ISO.half,
    halfRatioY: ISO.half,
    cornerFrac: ISO.cornerFrac,
    clipLeft: 0,
    anchorColumn: clamp((width / 2 - ox) / scale + safeColumns / 2 - 0.5, 0, safeColumns - 1),
    halfSpan: Math.max(1, availW / scale / 2),
  };
}

/**
 * The settled 3D transform for `camera` at `azimuthDeg`, with the pan clamped to the calendar strip.
 * Writes into `out` so the per-frame path allocates nothing.
 */
export function isoSettledTransform(
  camera: IsoCamera,
  fit: IsoExtent,
  width: number,
  height: number,
  columns: number,
  azimuthDeg: number,
  out: IsoScreenTransform,
): { panU: number; panV: number; maxPanU: number; maxPanV: number } {
  const availW = Math.max(1, width - ISO_STAGE_PAD.x * 2);
  const availH = Math.max(1, height - ISO_STAGE_PAD.top - ISO_STAGE_PAD.bottom);
  const scale = Math.min(availW / fit.w, availH / fit.h) * camera.zoom;
  const clamped = clampIsoPan(camera.panU, camera.panV, fit, availW, availH, scale, columns, azimuthDeg, ISO.tilt);
  const fitCx = (fit.minX + fit.maxX) / 2;
  const fitCy = (fit.minY + fit.maxY) / 2;
  out.azimuth = azimuthDeg;
  out.tilt = ISO.tilt;
  out.scale = scale;
  out.ox = width / 2 - (fitCx + clamped.panU) * scale;
  out.oy = ISO_STAGE_PAD.top + availH / 2 - (fitCy + clamped.panV) * scale;
  out.halfRatio = ISO.half;
  out.halfRatioY = ISO.half;
  out.cornerFrac = ISO.cornerFrac;
  out.clipLeft = 0;
  return clamped;
}

/**
 * One frame of the tip-over between the flat 2D endpoint and a settled 3D transform.
 *
 * Scale moves geometrically (a zoom reads as even speed only in log space) and the anchor week
 * travels in a straight line between its two screen positions while the plane turns around it, so
 * the weeks the reader was looking at stay under their eye from the first frame to the last.
 */
export function resolveIsoMorph(
  flat: IsoFlatEndpoint,
  settled: IsoScreenTransform,
  columns: number,
  progress: number,
  out: IsoScreenTransform,
): IsoScreenTransform {
  const e = clamp(progress, 0, 1);
  const xA = flat.anchorColumn + 0.5 - Math.max(columns, 1) / 2;
  const rad3 = (settled.azimuth * Math.PI) / 180;
  const a0x = flat.ox + flat.scale * xA;
  const a0y = flat.oy;
  const a3x = settled.ox + settled.scale * xA * Math.cos(rad3);
  const a3y = settled.oy + settled.scale * xA * Math.sin(rad3) * settled.tilt;
  const scale = flat.scale * (settled.scale / flat.scale) ** e;
  const azimuth = lerp(ISO.flatAzimuth, settled.azimuth, e);
  const tilt = lerp(flat.tilt, settled.tilt, e);
  const rad = (azimuth * Math.PI) / 180;
  out.azimuth = azimuth;
  out.tilt = tilt;
  out.scale = scale;
  out.ox = lerp(a0x, a3x, e) - scale * xA * Math.cos(rad);
  out.oy = lerp(a0y, a3y, e) - scale * xA * Math.sin(rad) * tilt;
  out.halfRatio = lerp(flat.halfRatio, settled.halfRatio, e);
  out.halfRatioY = lerp(flat.halfRatioY, settled.halfRatioY, e);
  out.cornerFrac = lerp(flat.cornerFrac, settled.cornerFrac, e);
  // The gutter's cover slides away over the first third of the tip so the older weeks behind it
  // are uncovered as the plane leaves the grid, and slides back as it lands.
  out.clipLeft = flat.clipLeft * (1 - easeOutCubic(e / 0.3));
  return out;
}

/** The parts of a `WheelEvent` the zoom decision reads, so it can be decided without a DOM. */
export interface IsoWheelSample {
  deltaMode: number;
  deltaY: number;
}

/**
 * Zoom factor for one Ctrl/⌘ + wheel event (a trackpad pinch arrives as one too).
 *
 * A mouse notch steps by `ISO.zoomStep`, whatever the platform's delta for a notch; a trackpad's
 * stream of small deltas scales continuously, so a pinch tracks the fingers.
 */
export function isoWheelZoomFactor(sample: IsoWheelSample): number {
  const { deltaMode, deltaY } = sample;
  if (deltaY === 0) return 1;
  const isNotch = deltaMode !== 0 || (Number.isInteger(deltaY) && Math.abs(deltaY) >= 50);
  if (isNotch) return deltaY < 0 ? ISO.zoomStep : 1 / ISO.zoomStep;
  return Math.exp(-clamp(deltaY, -50, 50) * 0.012);
}

/**
 * Ground-unit pan for a horizontal wheel of `deltaPx`, gliding along the calendar strip rather than
 * across it, so a sideways swipe walks the weeks the way it scrolls the 2D grid.
 */
export function isoStripPan(deltaPx: number, scale: number, azimuthDeg: number, tilt: number = ISO.tilt): { du: number; dv: number } {
  if (!(scale > 0)) return { du: 0, dv: 0 };
  const rad = (azimuthDeg * Math.PI) / 180;
  const du = deltaPx / scale;
  return { du, dv: du * ((Math.sin(rad) * tilt) / Math.max(Math.cos(rad), 0.2)) };
}

/**
 * Computes the next camera `(zoom, panU, panV)` when zooming around canvas point `(px, py)` so the
 * ground point under the cursor stays anchored in place.
 */
export function zoomIsoAtPoint(
  camera: IsoCamera,
  nextZoomRaw: number,
  px: number,
  py: number,
  width: number,
  height: number,
  fit: IsoExtent,
  baseScale: number,
  columns?: number,
  azimuthDeg: number = ISO.azimuth,
  tilt: number = ISO.tilt,
): IsoCamera {
  const availW = Math.max(1, width - ISO_STAGE_PAD.x * 2);
  const availH = Math.max(1, height - ISO_STAGE_PAD.top - ISO_STAGE_PAD.bottom);
  const screenCx = width / 2;
  const screenCy = ISO_STAGE_PAD.top + availH / 2;

  const prevZoom = clamp(camera.zoom, ISO.minZoom, ISO.maxZoom);
  const nextZoom = clamp(nextZoomRaw, ISO.minZoom, ISO.maxZoom);
  const s0 = Math.max(1e-4, baseScale * prevZoom);
  const s1 = Math.max(1e-4, baseScale * nextZoom);

  const rawPanU = camera.panU + (px - screenCx) * (1 / s0 - 1 / s1);
  const rawPanV = camera.panV + (py - screenCy) * (1 / s0 - 1 / s1);
  const clamped = clampIsoPan(rawPanU, rawPanV, fit, availW, availH, s1, columns, azimuthDeg, tilt);
  return { zoom: nextZoom, panU: clamped.panU, panV: clamped.panV };
}

/**
 * Estimates the 2D grid's newest visible week span for a given stage width using the exact same
 * `fitHeatmapCell` formula as the 2D grid.
 */
export function estimate2dViewportHint(
  stageWidth: number,
  columns: number,
  isNarrowViewport = false,
): HeatmapViewportHint {
  const safeColumns = Math.max(columns, 1);
  const targetCell = isNarrowViewport ? 14 : 18;
  const gap = isNarrowViewport ? 3 : 4;
  const gutter = 28; // --heatmap-label (20px) + --heatmap-label-gap (8px)
  const fieldWidth = Math.max(1, stageWidth - gutter);
  const fittedCell = fitHeatmapCell(fieldWidth, safeColumns, targetCell, gap);
  if (fittedCell === null) {
    return { startColumn: 0, endColumn: safeColumns - 1, totalColumns: safeColumns, isPinnedToNewest: true };
  }
  const visibleColumns = clamp(
    Math.floor((fieldWidth + gap) / (fittedCell + gap)),
    1,
    safeColumns,
  );
  return {
    startColumn: Math.max(0, safeColumns - visibleColumns),
    endColumn: safeColumns - 1,
    totalColumns: safeColumns,
    isPinnedToNewest: true,
  };
}

/**
 * Computes an automatic 3D camera `(zoom, panU, panV)` framing `[startColumn..endColumn]` from
 * the given `viewportHint` at `(azimuthDeg, tilt, heightScale)`.
 */
export function computeIsoCameraForViewport(
  bars: readonly IsoBarGeometry[],
  columns: number,
  width: number,
  height: number,
  fullFit: IsoExtent,
  viewportHint: HeatmapViewportHint,
  azimuthDeg: number = ISO.azimuth,
  tilt: number = ISO.tilt,
  heightScale = 1,
): IsoCamera {
  const safeColumns = Math.max(columns, 1);
  const availW = Math.max(1, width - ISO_STAGE_PAD.x * 2);
  const availH = Math.max(1, height - ISO_STAGE_PAD.top - ISO_STAGE_PAD.bottom);
  const baseScale = Math.min(availW / fullFit.w, availH / fullFit.h);

  const startCol = clamp(viewportHint.startColumn, 0, safeColumns - 1);
  const endCol = clamp(viewportHint.endColumn, startCol, safeColumns - 1);
  const visibleSpan = endCol - startCol + 1;

  if (visibleSpan >= safeColumns - 0.5 || bars.length === 0) {
    return { zoom: ISO.minZoom, panU: 0, panV: 0 };
  }

  const rad = (azimuthDeg * Math.PI) / 180;
  const cos = Math.cos(rad);
  const sin = Math.sin(rad);
  const marginX = ISO.half * (Math.abs(cos) + Math.abs(sin)) + 0.14;
  const marginY = ISO.half * (Math.abs(cos) + Math.abs(sin)) * tilt + 0.18;

  const minCol = Math.floor(startCol);
  const maxCol = Math.ceil(endCol);
  let sliceMinX = Number.POSITIVE_INFINITY;
  let sliceMaxX = Number.NEGATIVE_INFINITY;
  let sliceMinY = Number.POSITIVE_INFINITY;
  let sliceMaxY = Number.NEGATIVE_INFINITY;

  for (const bar of bars) {
    if (bar.column < minCol || bar.column > maxCol) continue;
    const pos = isoGroundTrig(bar.column, bar.row, safeColumns, cos, sin);
    const left = pos.u - marginX;
    const right = pos.u + marginX;
    const labelRoom = bar.row === 6 ? ISO_LABEL_ROOM * heightScale * tilt : 0;
    const bottom = pos.v * tilt + marginY + labelRoom;
    const top = pos.v * tilt - marginY - Math.max(bar.height, ISO.disc) * heightScale * ISO.lift - 0.25 * heightScale;
    if (left < sliceMinX) sliceMinX = left;
    if (right > sliceMaxX) sliceMaxX = right;
    if (top < sliceMinY) sliceMinY = top;
    if (bottom > sliceMaxY) sliceMaxY = bottom;
  }

  if (!Number.isFinite(sliceMinX) || !Number.isFinite(sliceMinY)) {
    return { zoom: ISO.minZoom, panU: 0, panV: 0 };
  }

  const sliceW = Math.max(1, sliceMaxX - sliceMinX);
  const sliceH = Math.max(1, sliceMaxY - sliceMinY);
  const desiredScale = Math.min(availW / sliceW, availH / sliceH);
  const zoom = clamp(desiredScale / Math.max(baseScale, 1e-4), ISO.minZoom, ISO.maxZoom);
  const actualScale = baseScale * zoom;

  const fullCenterX = (fullFit.minX + fullFit.maxX) / 2;
  const fullCenterY = (fullFit.minY + fullFit.maxY) / 2;
  const sliceCenterX = (sliceMinX + sliceMaxX) / 2;
  const sliceCenterY = (sliceMinY + sliceMaxY) / 2;

  const clamped = clampIsoPan(
    sliceCenterX - fullCenterX,
    sliceCenterY - fullCenterY,
    fullFit,
    availW,
    availH,
    actualScale,
    safeColumns,
    azimuthDeg,
    tilt,
  );
  return { zoom, panU: clamped.panU, panV: clamped.panV };
}

/**
 * Canonical resting / Reset camera for the 3D view: always anchored to the **newest** weeks
 * matching the 2D panel width's comfortable window (and full year when all weeks fit).
 */
export function computeIsoNewestCamera(
  bars: readonly IsoBarGeometry[],
  columns: number,
  width: number,
  height: number,
  fullFit: IsoExtent,
  isNarrowViewport = false,
): IsoCamera {
  const newestHint = estimate2dViewportHint(width, columns, isNarrowViewport);
  return computeIsoCameraForViewport(bars, columns, width, height, fullFit, newestHint);
}

/**
 * The week span the 3D view is showing, for the 2D grid to land on when the reader returns.
 *
 * The isometric view shows far more weeks than the grid's window (the strip runs diagonally and an
 * end of the year is nearly always somewhere on screen), so the honest common ground is the week
 * at the centre of the view: the span is symmetric around the Wednesday spine bar nearest the
 * centre, and narrowed rather than clipped at the ends of the year so that centre survives. The
 * grid centres itself on it, which is what keeps a 2D -> 3D -> 2D round trip on the same weeks.
 * The span is pinned to the newest week only when the view's centre already reaches it.
 */
export function computeIsoVisibleWindow(
  bars: readonly IsoBarGeometry[],
  columns: number,
  width: number,
  height: number,
  zoom: number,
  edge: IsoStripEdge = null,
): HeatmapViewportHint {
  const total = Math.max(columns, 1);
  if (bars.length === 0 || !(width > 0) || !(height > 0) || zoom <= ISO.minZoom + 0.03) {
    return { startColumn: 0, endColumn: total - 1, totalColumns: total, isPinnedToNewest: true };
  }

  const lastColumn = bars[bars.length - 1]!.column;
  const availH = Math.max(1, height - ISO_STAGE_PAD.top - ISO_STAGE_PAD.bottom);
  const cx = width / 2;
  const cy = ISO_STAGE_PAD.top + availH / 2;

  let centerColumn = -1;
  let bestDistSq = Number.POSITIVE_INFINITY;
  let spineMin = Number.POSITIVE_INFINITY;
  let spineMax = Number.NEGATIVE_INFINITY;
  for (const bar of bars) {
    if (bar.row !== 3) continue;
    const dx = bar.sx - cx;
    const dy = bar.sy - cy;
    const distSq = dx * dx + dy * dy;
    if (distSq < bestDistSq) {
      bestDistSq = distSq;
      centerColumn = bar.column;
    }
    if (
      bar.sx >= ISO_STAGE_PAD.x
      && bar.sx <= width - ISO_STAGE_PAD.x
      && bar.sy >= ISO_STAGE_PAD.top
      && bar.sy <= height - ISO_STAGE_PAD.bottom
    ) {
      if (bar.column < spineMin) spineMin = bar.column;
      if (bar.column > spineMax) spineMax = bar.column;
    }
  }
  if (centerColumn < 0) centerColumn = Math.floor(lastColumn / 2);

  const visibleHalf = Number.isFinite(spineMin) && Number.isFinite(spineMax)
    ? Math.max(1, (spineMax - spineMin) / 2)
    : Math.max(1, total / (2 * zoom));
  const span = Math.min(visibleHalf * 2, lastColumn);
  if (edge === 'oldest') {
    return { startColumn: 0, endColumn: span, totalColumns: total, isPinnedToNewest: false };
  }
  if (edge === 'newest') {
    return { startColumn: lastColumn - span, endColumn: lastColumn, totalColumns: total, isPinnedToNewest: true };
  }
  const half = Math.max(0, Math.min(visibleHalf, centerColumn, lastColumn - centerColumn));
  return {
    startColumn: centerColumn - half,
    endColumn: centerColumn + half,
    totalColumns: total,
    isPinnedToNewest: false,
  };
}

/** Which end of the year a camera is held against, if any. */
export type IsoStripEdge = 'oldest' | 'newest' | null;

/**
 * Whether `camera` sits against an end of the calendar strip, so it cannot travel further toward
 * the oldest or the newest week.
 *
 * An edge is a fact about the camera, not about what is on screen: zoomed in on mid-year, the
 * diagonal strip still shows an end of the year, but a camera framing the oldest weeks is held by
 * the corridor clamp and its centre is pulled inward. Returning to 2D from a held camera lands on
 * that edge of the grid; any other camera lands on the week at its centre.
 */
export function isoCameraEdge(
  camera: IsoCamera,
  fit: IsoExtent,
  width: number,
  height: number,
  columns: number,
  azimuthDeg: number = ISO.azimuth,
): IsoStripEdge {
  const availW = Math.max(1, width - ISO_STAGE_PAD.x * 2);
  const availH = Math.max(1, height - ISO_STAGE_PAD.top - ISO_STAGE_PAD.bottom);
  const scale = Math.min(availW / fit.w, availH / fit.h) * camera.zoom;
  const here = clampIsoPan(camera.panU, camera.panV, fit, availW, availH, scale, columns, azimuthDeg, ISO.tilt);
  // A camera with barely any travel shows nearly the whole year; it is not held at either end.
  if (here.maxPanU < 1.5) return null;
  const isHeld = (direction: 1 | -1) => {
    const step = isoStripPan(direction * 12, scale, azimuthDeg);
    const moved = clampIsoPan(here.panU + step.du, here.panV + step.dv, fit, availW, availH, scale, columns, azimuthDeg, ISO.tilt);
    return Math.hypot(moved.panU - here.panU, moved.panV - here.panV) < Math.hypot(step.du, step.dv) * 0.25;
  };
  const isHeldOld = isHeld(-1);
  const isHeldNew = isHeld(1);
  if (isHeldOld === isHeldNew) return null;
  return isHeldOld ? 'oldest' : 'newest';
}

/**
 * Returns bar indices sorted back-to-front by ground depth `v` (with `u` as tie-breaker).
 * Reuses `out` when provided to avoid allocating per frame during drag turns.
 */
export function isoPaintOrder(bars: readonly IsoBarGeometry[], out?: number[]): number[] {
  const order = out && out.length === bars.length ? out : new Array<number>(bars.length);
  for (let i = 0; i < bars.length; i += 1) order[i] = i;
  order.sort((a, b) => (bars[a]!.v - bars[b]!.v) || (bars[a]!.u - bars[b]!.u));
  return order;
}

function insidePrismFace(
  prism: IsoPrismFrame,
  px: number,
  py: number,
  cx: number,
  cy: number,
  limit = 1,
): boolean {
  if (Math.abs(prism.det) < 1e-6) return false;
  const dx = px - cx;
  const dy = py - cy;
  const lx = (dx * prism.eyY - dy * prism.eyX) / prism.det;
  const ly = (-dx * prism.exY + dy * prism.exX) / prism.det;
  return Math.abs(lx) <= limit && Math.abs(ly) <= limit;
}

function insidePrismSideWall(
  prism: IsoPrismFrame,
  px: number,
  py: number,
  sx: number,
  st: number,
  sy: number,
): boolean {
  if (sy <= st + 0.25) return false;
  const dx = px - sx;
  if (dx < prism.leftX || dx > prism.rightX) return false;
  // Front-left face between P3 and P2.
  if (dx >= prism.p3.x && dx <= prism.p2.x) {
    const span = prism.p2.x - prism.p3.x;
    const t = span > 1e-4 ? (dx - prism.p3.x) / span : 0;
    const edgeY = prism.p3.y + t * (prism.p2.y - prism.p3.y);
    if (py >= st + edgeY && py <= sy + edgeY) return true;
  }
  // Front-right face between P2 and P1.
  if (dx >= prism.p2.x && dx <= prism.p1.x) {
    const span = prism.p1.x - prism.p2.x;
    const t = span > 1e-4 ? (dx - prism.p2.x) / span : 0;
    const edgeY = prism.p2.y + t * (prism.p1.y - prism.p2.y);
    if (py >= st + edgeY && py <= sy + edgeY) return true;
  }
  return false;
}

/**
 * Picks the front-most rounded-square prism under `(px, py)` in CSS canvas pixels.
 *
 * Pass 1 tests the exact prism silhouette (top parallelogram, front-left & front-right walls,
 * bottom parallelogram) front to back.
 * Pass 2 falls back to each cell's full ground pitch so gaps between tiles never flicker.
 * Pass 3 (optional, for coarse touch pointers) picks the nearest prism within `touchPaddingPx`.
 */
export function isoPickBar(
  bars: readonly IsoBarGeometry[],
  order: readonly number[],
  prism: IsoPrismFrame,
  px: number,
  py: number,
  touchPaddingPx = 0,
): number {
  for (let k = order.length - 1; k >= 0; k -= 1) {
    const idx = order[k]!;
    const bar = bars[idx]!;
    if (
      insidePrismFace(prism, px, py, bar.sx, bar.st, 1)
      || insidePrismSideWall(prism, px, py, bar.sx, bar.st, bar.sy)
      || insidePrismFace(prism, px, py, bar.sx, bar.sy, 1)
    ) {
      return idx;
    }
  }

  const footprintLimit = 0.5 / ISO.half;
  for (let k = order.length - 1; k >= 0; k -= 1) {
    const idx = order[k]!;
    const bar = bars[idx]!;
    if (insidePrismFace(prism, px, py, bar.sx, bar.sy, footprintLimit)) {
      return idx;
    }
  }

  if (touchPaddingPx > 0) {
    let bestIdx = -1;
    let bestDistSq = touchPaddingPx * touchPaddingPx + 1e-6;
    const halfW = Math.max(Math.abs(prism.leftX), Math.abs(prism.rightX));
    for (let k = order.length - 1; k >= 0; k -= 1) {
      const idx = order[k]!;
      const bar = bars[idx]!;
      const clampedY = clamp(py, bar.st - prism.halfHeightY, bar.sy + prism.halfHeightY);
      const dx = Math.max(0, Math.abs(px - bar.sx) - halfW);
      const dy = py - clampedY;
      const distSq = dx * dx + dy * dy;
      // Strict `<` breaks distance ties in favour of the front-most prism visited first.
      if (distSq < bestDistSq) {
        bestDistSq = distSq;
        bestIdx = idx;
      }
    }
    return bestIdx;
  }

  return -1;
}

function hexToRgb255(hex: string): Rgb255 {
  const [r, g, b] = hexToRgb(hex);
  return [r * 255, g * 255, b * 255];
}

function mixRgb(a: Rgb255, b: Rgb255, amount: number): Rgb255 {
  return [
    a[0] + (b[0] - a[0]) * amount,
    a[1] + (b[1] - a[1]) * amount,
    a[2] + (b[2] - a[2]) * amount,
  ];
}

export function rgbaString(color: Rgb255, alpha = 1): string {
  const r = Math.round(clamp(color[0], 0, 255));
  const g = Math.round(clamp(color[1], 0, 255));
  const b = Math.round(clamp(color[2], 0, 255));
  return alpha >= 0.999 ? `rgb(${r}, ${g}, ${b})` : `rgba(${r}, ${g}, ${b}, ${alpha.toFixed(3)})`;
}

function perceivedLuma(c: Rgb255): number {
  return 0.2126 * c[0] + 0.7152 * c[1] + 0.0722 * c[2];
}

const WHITE: Rgb255 = [255, 255, 255];

/**
 * Derives all 3D canvas base colours directly from OMC's resolved `ThemePalette` once per theme
 * change, using the same OKLCH ramp interpolation (`heatmapQuiet` -> `heatmapBusy`) as the 2D grid.
 */
export function buildIsoThemeColors(
  palette: ThemePalette,
  mode: ThemeMode,
  resolvedRamp?: readonly Rgb255[] | null,
): IsoThemeColors {
  const isDark = mode === 'dark';
  const bg = hexToRgb255(palette.bg);
  const fg = hexToRgb255(palette.fg);
  const fg2 = hexToRgb255(palette.fg2);
  const shade = hexToRgb255(palette.shade);
  const unrecordedBase = hexToRgb255(palette.heatmapZeroUnrecorded);
  const emptyBase = hexToRgb255(palette.heatmapZeroRecorded);

  // The same stops the 2D grid mixes in CSS, so a flat prism top is the grid square's colour; in 3D
  // the quietest measured day still stands apart from a blank tile by its height. `resolvedRamp` is
  // the browser's own rendering of the grid's `color-mix()`: engines differ on when a near-grey stop
  // loses its hue, and only the engine's answer matches the squares it draws. The OKLCH mix here is
  // the fallback where it cannot be read back.
  const rampBases: Rgb255[] = new Array(ISO_RAMP_STEPS + 1);
  for (let step = 0; step <= ISO_RAMP_STEPS; step += 1) {
    const resolved = resolvedRamp?.length === ISO_RAMP_STEPS + 1 ? resolvedRamp[step] : undefined;
    rampBases[step] = resolved ?? hexToRgb255(mixOklch(palette.heatmapQuiet, palette.heatmapBusy, step / ISO_RAMP_STEPS));
  }

  return {
    isDark,
    bg,
    fg,
    fg2,
    muted: palette.muted,
    // The ground labels are foreshortened, so they take the secondary ink rather than the axis's
    // quieter muted one to stay legible at the same size.
    labelInk: rgbaString(fg2, isDark ? 0.82 : 0.86),
    labelShade: rgbaString(isDark ? shade : fg, isDark ? 0.85 : 0.12),
    shade,
    shadowFill: rgbaString(shade, isDark ? 0.42 : 0.09),
    unrecordedBase,
    emptyBase,
    rampBases,
  };
}

/** Shades a flat tile (`unrecorded` or `empty`) with subtle left/right bevel faces. */
export function shadeIsoTile(base: Rgb255, theme: IsoThemeColors, dim: number, glow: number): IsoTileColors {
  let color = base;
  if (dim > 0) {
    const grey = perceivedLuma(color);
    const quiet = mixRgb([grey, grey, grey], theme.bg, theme.isDark ? 0.45 : 0.55);
    color = mixRgb(color, quiet, dim * 0.55);
  }
  if (glow > 0) {
    color = mixRgb(color, theme.isDark ? WHITE : theme.fg, glow * (theme.isDark ? 0.14 : 0.08));
  }
  const shadowTarget = theme.isDark ? theme.shade : theme.fg;
  return {
    top: rgbaString(color),
    left: rgbaString(mixRgb(color, shadowTarget, theme.isDark ? 0.24 : 0.1)),
    right: rgbaString(mixRgb(color, shadowTarget, theme.isDark ? 0.42 : 0.18)),
  };
}

/**
 * Shades a raised measured rounded-square prism: lit top face, softer lit left-front face,
 * smooth front-corner bevel, deeper shaded right-front face, and a crisp upper-left edge highlight.
 *
 * `lit` scales the top face's highlight: `0` on the flat frame, where the top must be the 2D
 * square's exact colour, `1` once the plane has tipped into the light.
 */
export function shadeIsoPrism(
  base: Rgb255,
  theme: IsoThemeColors,
  dim: number,
  glow: number,
  lit = 1,
): IsoPrismColors {
  let color = base;
  if (dim > 0) {
    const grey = perceivedLuma(color);
    const quiet = mixRgb([grey, grey, grey], theme.bg, theme.isDark ? 0.45 : 0.55);
    color = mixRgb(color, quiet, dim * 0.62);
  }
  // Hover lifts a column toward the ink that contrasts with the card: light on a dark ground, and
  // the foreground on a light one, where washing toward the card would fade it instead.
  if (glow > 0) {
    color = mixRgb(color, theme.isDark ? WHITE : theme.fg, glow * (theme.isDark ? 0.12 : 0.08));
  }
  const shadowTarget = theme.isDark ? theme.shade : theme.fg;
  return {
    top: rgbaString(mixRgb(color, WHITE, (theme.isDark ? 0.16 : 0.14) * clamp(lit, 0, 1))),
    left: rgbaString(mixRgb(color, WHITE, theme.isDark ? 0.04 : 0.05)),
    mid: rgbaString(mixRgb(color, shadowTarget, theme.isDark ? 0.14 : 0.08)),
    right: rgbaString(mixRgb(color, shadowTarget, theme.isDark ? 0.36 : 0.22)),
    rim: rgbaString(mixRgb(color, WHITE, theme.isDark ? 0.42 : 0.5), theme.isDark ? 0.52 : 0.68),
  };
}
