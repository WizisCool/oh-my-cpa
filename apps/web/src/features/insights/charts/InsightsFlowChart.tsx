import React from 'react';
import { ChartContainer, type ChartConfig } from '@/shared/components/ui/chart';
import { useDirection } from '@/shared/components/ui/direction';
import {
  DEFAULT_TOOLTIP_DELAY_MS,
  TOOLTIP_HOVER_GRACE_MS,
  TooltipContent,
  TooltipReadout,
  TooltipRoot,
  useTooltipGroup,
  type TooltipReadoutRow,
} from '@/shared/components/ui/tooltip';
import { hoverIntentDelay, noteHintClosed } from '@/shared/components/common/tooltipIntent';
import { ArrowRightOutlined, KeyOutlined, LayersOutlined } from '@/shared/components/icons';
import { useT } from '@/shared/i18n';
import { cn } from '@/shared/lib/utils';
import { sharedResizeObserverHub } from '@/shared/performance/resizeObserverHub';
import { RADIUS } from '@/shared/theme/radius';
import { useTheme } from '@/shared/theme/ThemeContext';
import type { CubeMetric, FlowLink, FlowNode, InsightsDimension } from '@/shared/types/insightsCube';
import { formatShare } from '@/shared/types/insightsFormat';
import { useTokenDisplayStyle } from '@/shared/types/tokenDisplayContext';
import { useInsightsFormat } from '../useInsightsFormat';
import styles from './InsightsFlowChart.module.css';

export interface InsightsFlowChartProps {
  nodes: readonly FlowNode[];
  links: readonly FlowLink[];
  metric: CubeMetric;
  /** Optional explicit color mapping; defaults to the adaptive chromatic spine from the active palette. */
  colorOf?: (node: FlowNode) => string;
  labelOf: (node: FlowNode) => string;
  /** Optional brand/entity mark rendered beside each node and inside flow tooltips. */
  markOf?: (node: FlowNode) => React.ReactNode;
  isDimmed?: (node: FlowNode) => boolean;
  isSelected?: (node: FlowNode) => boolean;
  onSelect?: (dimension: InsightsDimension, value: string) => void;
  /** Optional pair filter invoked when clicking a connecting ribbon whose endpoints are both selectable. */
  onSelectLink?: (source: FlowNode, target: FlowNode) => void;
  label: string;
  height?: number;
}

const EDGE_BAR_WIDTH = 8;
const JUNCTION_ANCHOR_WIDTH = 4;
const NODE_GAP = 6;
const PAD_TOP = 10;
const PAD_BOTTOM = 10;
const EDGE_LABEL_GAP = 10;
const LABEL_ROW_HEIGHT = 24;
const MIN_NODE_BAR_H = 4;
const MIN_RIBBON_SLICE_H = 2;
const JUNCTION_BRIDGE_MIN_H = 24;
const SHOW_INLINE_SHARE_MIN_WIDTH = 800;
const TIP_BREAKDOWN_LIMIT = 5;

export interface LayoutBarSegment {
  ribbonKey: string;
  y0: number;
  y1: number;
  color: string;
}

export interface LayoutNode {
  node: FlowNode;
  x: number;
  y: number;
  w: number;
  h: number;
  slotY: number;
  slotH: number;
  total: number;
  share: number;
  color: string;
  label: string;
  isJunction: boolean;
  labelX: number;
  labelY: number;
  labelW: number;
  segments: LayoutBarSegment[];
}

export interface LayoutRibbon {
  key: string;
  stage: number;
  source: LayoutNode;
  target: LayoutNode;
  value: number;
  color: string;
  folded: boolean;
  sy0: number;
  sy1: number;
  ty0: number;
  ty1: number;
  path: string;
  topPath: string;
  bottomPath: string;
}

export interface LayoutColumnHeader {
  level: number;
  dimension: InsightsDimension;
  x: number;
  w: number;
}

export interface SankeyLayoutResult {
  layoutNodes: LayoutNode[];
  ribbons: LayoutRibbon[];
  columnHeaders: LayoutColumnHeader[];
  headerArrows: number[];
  totalFlow: number;
  colorLevel: number;
}

export interface FlowColorSpine {
  colorLevel: number;
  nodeColors: ReadonlyMap<string, string>;
  ribbonColor: (source: FlowNode, target: FlowNode) => string;
}

function formatFlowShare(share: number | null): string {
  if (share === null || !Number.isFinite(share)) return '—';
  if (share >= 0.9995) return '100%';
  return formatShare(share);
}

/**
 * Assigns one authoritative chromatic spine across the Sankey so both single-key and multi-key
 * views show continuous end-to-end flow hues without introducing competing palettes per column.
 *
 * In a 3-stage flow (`Key -> Model -> Provider`), every ribbon in both halves touches the middle
 * Model column, so Models own the series palette whenever at least two non-folded models exist.
 * Single-model flows promote Keys (if >= 2) or Providers (if >= 2) so routing splits stay legible.
 */
export function resolveFlowColorSpine(
  nodes: readonly FlowNode[],
  links: readonly FlowLink[],
  seriesPalette: readonly string[],
  mutedColor: string,
): FlowColorSpine {
  const outSum = new Map<string, number>();
  const inSum = new Map<string, number>();
  for (const link of links) {
    outSum.set(link.source, (outSum.get(link.source) ?? 0) + link.value);
    inSum.set(link.target, (inSum.get(link.target) ?? 0) + link.value);
  }
  const volumeOf = (id: string) => Math.max(outSum.get(id) ?? 0, inSum.get(id) ?? 0);

  const byLevel = new Map<number, FlowNode[]>();
  let maxLevel = 0;
  for (const node of nodes) {
    maxLevel = Math.max(maxLevel, node.level);
    const list = byLevel.get(node.level) ?? [];
    list.push(node);
    byLevel.set(node.level, list);
  }

  const namedCount = (level: number) => (byLevel.get(level) ?? []).filter((n) => !n.folded).length;
  let colorLevel = maxLevel >= 1 ? 1 : 0;
  if (maxLevel >= 2) {
    if (namedCount(1) >= 2) colorLevel = 1;
    else if (namedCount(0) >= 2) colorLevel = 0;
    else if (namedCount(2) >= 2) colorLevel = 2;
    else colorLevel = 1;
  } else if (maxLevel === 1) {
    if (namedCount(1) >= 2) colorLevel = 1;
    else colorLevel = 0;
  }

  const palette = seriesPalette.length > 0 ? seriesPalette : [mutedColor];
  const nodeColors = new Map<string, string>();

  for (const [level, levelNodes] of byLevel) {
    const sorted = [...levelNodes].sort((a, b) => {
      if (a.folded !== b.folded) return a.folded ? 1 : -1;
      const diff = volumeOf(b.id) - volumeOf(a.id);
      if (diff !== 0) return diff;
      return a.id.localeCompare(b.id);
    });
    let slot = 0;
    for (const node of sorted) {
      if (node.folded) {
        nodeColors.set(node.id, mutedColor);
      } else if (level === colorLevel) {
        nodeColors.set(node.id, palette[slot % palette.length]!);
        slot += 1;
      } else {
        nodeColors.set(node.id, palette[0]!);
      }
    }
  }

  const fallbackAccent = palette[0]!;
  const ribbonColor = (source: FlowNode, target: FlowNode): string => {
    if (source.folded || target.folded) {
      if (source.level === colorLevel && !source.folded) return nodeColors.get(source.id) ?? fallbackAccent;
      if (target.level === colorLevel && !target.folded) return nodeColors.get(target.id) ?? fallbackAccent;
      return mutedColor;
    }
    if (source.level === colorLevel) return nodeColors.get(source.id) ?? fallbackAccent;
    if (target.level === colorLevel) return nodeColors.get(target.id) ?? fallbackAccent;
    return fallbackAccent;
  };

  return { colorLevel, nodeColors, ribbonColor };
}

/**
 * Exact water-filling solver for the largest pixel-per-unit scale `k` satisfying
 * `sum(max(minSlot, k * v_i)) <= usableH`. Guarantees every node reserves a full non-overlapping
 * label row while preserving true proportional heights for larger flows.
 */
function solveColumnFlowScale(volumes: readonly number[], usableH: number, minSlot: number): number {
  const n = volumes.length;
  if (n === 0 || usableH <= 0) return 0;
  const sorted = [...volumes].sort((a, b) => a - b);
  let remainingSum = sorted.reduce((acc, value) => acc + Math.max(0, value), 0);
  if (remainingSum <= 0) return 0;

  let floored = 0;
  while (floored < n) {
    const remainingSpace = usableH - floored * minSlot;
    if (remainingSpace <= 0 || remainingSum <= 0) return 0;
    const candidate = remainingSpace / remainingSum;
    const smallest = Math.max(0, sorted[floored]!);
    if (smallest === 0 || candidate * smallest < minSlot - 1e-9) {
      remainingSum -= smallest;
      floored += 1;
    } else {
      return candidate;
    }
  }
  return 0;
}

/**
 * Partitions a node bar of height `totalH` across its ordered incident links so even sub-1%
 * ribbons remain visible (`>= floor`) while all slices sum to `totalH` with zero overhang.
 */
function allocateBarSlices(values: readonly number[], totalH: number, minSlice: number): number[] {
  const m = values.length;
  if (m === 0 || totalH <= 0) return [];
  const floor = Math.min(minSlice, totalH / m);
  const scale = solveColumnFlowScale(values, totalH, floor);
  if (scale <= 0) return values.map(() => totalH / m);
  return values.map((value) => Math.max(floor, scale * Math.max(0, value)));
}

export function buildSankeyLayout(
  nodes: readonly FlowNode[],
  links: readonly FlowLink[],
  width: number,
  height: number,
  colorOf: (node: FlowNode) => string,
  labelOf: (node: FlowNode) => string,
  direction: 'ltr' | 'rtl' = 'ltr',
  colorLevelOverride?: number,
): SankeyLayoutResult {
  if (nodes.length === 0 || width <= 220) {
    return { layoutNodes: [], ribbons: [], columnHeaders: [], headerArrows: [], totalFlow: 0, colorLevel: 0 };
  }

  const outSum = new Map<string, number>();
  const inSum = new Map<string, number>();
  for (const link of links) {
    outSum.set(link.source, (outSum.get(link.source) ?? 0) + link.value);
    inSum.set(link.target, (inSum.get(link.target) ?? 0) + link.value);
  }

  const maxLevel = Math.max(1, ...nodes.map((n) => n.level));
  const innerHeight = Math.max(80, height - PAD_TOP - PAD_BOTTOM);

  const byLevel = new Map<number, FlowNode[]>();
  for (const node of nodes) {
    const bucket = byLevel.get(node.level) ?? [];
    bucket.push(node);
    byLevel.set(node.level, bucket);
  }

  const namedCount = (level: number) => (byLevel.get(level) ?? []).filter((n) => !n.folded).length;
  const colorLevel = colorLevelOverride ?? (
    maxLevel >= 2
      ? (namedCount(1) >= 2 ? 1 : namedCount(0) >= 2 ? 0 : namedCount(2) >= 2 ? 2 : 1)
      : (namedCount(1) >= 2 ? 1 : 0)
  );

  // Generous label lanes keep model and key names untruncated across desktop widths while
  // preserving lush curved ribbon spans on both halves.
  const isThreeColumn = maxLevel === 2;
  const sideLabelW = Math.round(Math.min(204, Math.max(108, width * (isThreeColumn ? 0.18 : 0.21))));
  const leftBarLtrX = sideLabelW + EDGE_LABEL_GAP;
  const rightBarLtrX = width - sideLabelW - EDGE_LABEL_GAP - EDGE_BAR_WIDTH;
  const innerSpan = Math.max(60, rightBarLtrX - (leftBarLtrX + EDGE_BAR_WIDTH));
  const midNodeW = isThreeColumn
    ? Math.round(Math.min(244, Math.max(136, Math.min(width * 0.225, innerSpan * 0.42))))
    : EDGE_BAR_WIDTH;

  const trackForLevel = (level: number): { ltrX: number; w: number; isJunction: boolean; ltrLabelX: number; labelW: number } => {
    if (level === 0) {
      return {
        ltrX: leftBarLtrX,
        w: EDGE_BAR_WIDTH,
        isJunction: false,
        ltrLabelX: 0,
        labelW: sideLabelW,
      };
    }
    if (level === maxLevel) {
      return {
        ltrX: rightBarLtrX,
        w: EDGE_BAR_WIDTH,
        isJunction: false,
        ltrLabelX: rightBarLtrX + EDGE_BAR_WIDTH + EDGE_LABEL_GAP,
        labelW: sideLabelW,
      };
    }
    const ratio = level / maxLevel;
    const centerLtr = leftBarLtrX + EDGE_BAR_WIDTH + ratio * innerSpan;
    const ltrX = Math.round(centerLtr - midNodeW / 2);
    return {
      ltrX,
      w: midNodeW,
      isJunction: isThreeColumn,
      ltrLabelX: ltrX + JUNCTION_ANCHOR_WIDTH + 4,
      labelW: Math.max(40, midNodeW - (JUNCTION_ANCHOR_WIDTH + 4) * 2),
    };
  };

  const nodeMap = new Map<string, LayoutNode>();
  const layoutNodes: LayoutNode[] = [];
  const columnHeaders: LayoutColumnHeader[] = [];
  let totalFlow = 0;

  const sortedLevels = [...byLevel.keys()].sort((a, b) => a - b);
  const knownNodeIds = new Set(nodes.map((node) => node.id));
  const outCountById = new Map<string, number>();
  const inCountById = new Map<string, number>();
  const incomingLinksByTarget = new Map<string, FlowLink[]>();
  for (const link of links) {
    if (link.value <= 0 || !knownNodeIds.has(link.source) || !knownNodeIds.has(link.target)) continue;
    outCountById.set(link.source, (outCountById.get(link.source) ?? 0) + 1);
    inCountById.set(link.target, (inCountById.get(link.target) ?? 0) + 1);
    const list = incomingLinksByTarget.get(link.target) ?? [];
    list.push(link);
    incomingLinksByTarget.set(link.target, list);
  }
  const levelRankById = new Map<string, number>();

  interface PreparedColumn {
    level: number;
    levelNodes: FlowNode[];
    totals: number[];
    sumTotal: number;
    slotGap: number;
    minSlot: number;
    scale: number;
  }

  const preparedColumns: PreparedColumn[] = [];
  for (const level of sortedLevels) {
    const rawNodes = byLevel.get(level) ?? [];
    const volumeOf = (n: FlowNode) => Math.max(outSum.get(n.id) ?? 0, inSum.get(n.id) ?? 0);

    // Keys and Models rank largest-first with folded remainders at the foot.
    // The trailing Provider column orders by squared-volume barycenter of its incoming Models
    // so heavy streams flow straight across without tangling over neighboring providers.
    const barycenterOf = (n: FlowNode): number => {
      const incoming = incomingLinksByTarget.get(n.id);
      if (!incoming || incoming.length === 0) return Number.POSITIVE_INFINITY;
      let weightedSum = 0;
      let totalWeight = 0;
      for (const link of incoming) {
        const srcRank = levelRankById.get(link.source);
        if (srcRank === undefined) continue;
        const w = link.value * link.value;
        weightedSum += w * srcRank;
        totalWeight += w;
      }
      return totalWeight > 0 ? weightedSum / totalWeight : Number.POSITIVE_INFINITY;
    };

    const useBarycenter = isThreeColumn && level === maxLevel;
    const levelNodes = [...rawNodes].sort((a, b) => {
      if (a.folded !== b.folded) return a.folded ? 1 : -1;
      if (useBarycenter) {
        const bcDiff = barycenterOf(a) - barycenterOf(b);
        if (Math.abs(bcDiff) > 1e-6) return bcDiff;
      }
      const diff = volumeOf(b) - volumeOf(a);
      if (diff !== 0) return diff;
      return a.id.localeCompare(b.id);
    });
    levelNodes.forEach((node, idx) => levelRankById.set(node.id, idx));

    const totals = levelNodes.map(volumeOf);
    const sumTotal = totals.reduce((a, b) => a + b, 0);
    if (level === 0 || sumTotal > totalFlow) totalFlow = Math.max(totalFlow, sumTotal);

    const count = levelNodes.length;
    const slotGap = count > 1
      ? Math.min(NODE_GAP, Math.max(2, Math.floor((innerHeight - count * 14) / (count - 1))))
      : 0;
    const usableH = Math.max(0, innerHeight - Math.max(0, count - 1) * slotGap);
    const minSlot = count > 0 ? Math.min(LABEL_ROW_HEIGHT, usableH / count) : 0;
    const scale = sumTotal > 0 ? solveColumnFlowScale(totals, usableH, minSlot) : 0;
    preparedColumns.push({ level, levelNodes, totals, sumTotal, slotGap, minSlot, scale });
  }

  // One unified pixel-per-unit flow scale across every column conserves ribbon thickness from
  // stage to stage while keeping every node's label dead-centered inside its own row slot.
  const activeScales = preparedColumns.filter((col) => col.sumTotal > 0).map((col) => col.scale);
  const flowScale = activeScales.length > 0 ? Math.min(...activeScales) : 0;

  for (const col of preparedColumns) {
    const { level, levelNodes, totals, sumTotal, slotGap, minSlot } = col;
    const track = trackForLevel(level);
    const x = direction === 'rtl' ? width - track.ltrX - track.w : track.ltrX;
    const labelX = direction === 'rtl' ? width - track.ltrLabelX - track.labelW : track.ltrLabelX;

    if (levelNodes[0]) {
      columnHeaders.push({
        level,
        dimension: levelNodes[0].dimension,
        x: labelX,
        w: track.labelW,
      });
    }

    let cursorY = PAD_TOP;
    levelNodes.forEach((node, idx) => {
      const total = totals[idx] ?? 0;
      const slotH = flowScale > 0 ? Math.max(minSlot, flowScale * total) : minSlot;
      const incidentLinks = Math.max(outCountById.get(node.id) ?? 0, inCountById.get(node.id) ?? 0, 1);
      const minBarH = Math.min(slotH, Math.max(MIN_NODE_BAR_H, incidentLinks * MIN_RIBBON_SLICE_H));
      const h = flowScale > 0 ? Math.min(slotH, Math.max(minBarH, flowScale * total)) : minBarH;
      const y = cursorY + (slotH - h) / 2;
      const item: LayoutNode = {
        node,
        x,
        y,
        w: track.w,
        h,
        slotY: cursorY,
        slotH,
        total,
        share: sumTotal > 0 ? total / sumTotal : 0,
        color: colorOf(node),
        label: labelOf(node),
        isJunction: track.isJunction,
        labelX,
        labelY: cursorY + slotH / 2,
        labelW: track.labelW,
        segments: [],
      };
      cursorY += slotH + slotGap;
      nodeMap.set(node.id, item);
      layoutNodes.push(item);
    });
  }

  // Center header chevrons over the open ribbon span between each pair of adjacent columns.
  const headerArrows: number[] = [];
  for (let level = 0; level < maxLevel; level += 1) {
    const t0 = trackForLevel(level);
    const t1 = trackForLevel(level + 1);
    const spanLtrX = t0.ltrX + t0.w;
    const spanW = Math.max(0, t1.ltrX - spanLtrX);
    const spanX = direction === 'rtl' ? width - spanLtrX - spanW : spanLtrX;
    headerArrows.push(spanX + spanW / 2);
  }

  // Sort outgoing edges per source by target.y and incoming edges per target by source.y
  // so ribbons exit and enter every bar in exact vertical order with zero self-crossings.
  const validLinks = links
    .map((link) => ({
      link,
      source: nodeMap.get(link.source),
      target: nodeMap.get(link.target),
    }))
    .filter((item): item is { link: FlowLink; source: LayoutNode; target: LayoutNode } =>
      Boolean(item.source && item.target && item.link.value > 0),
    );

  const outgoingBySource = new Map<string, typeof validLinks>();
  const incomingByTarget = new Map<string, typeof validLinks>();
  for (const item of validLinks) {
    const out = outgoingBySource.get(item.source.node.id) ?? [];
    out.push(item);
    outgoingBySource.set(item.source.node.id, out);

    const inc = incomingByTarget.get(item.target.node.id) ?? [];
    inc.push(item);
    incomingByTarget.set(item.target.node.id, inc);
  }

  const sourceSlot = new Map<string, { y0: number; y1: number }>();
  for (const [sourceId, items] of outgoingBySource) {
    const source = nodeMap.get(sourceId)!;
    items.sort((a, b) => a.target.labelY - b.target.labelY || b.link.value - a.link.value);
    const slices = allocateBarSlices(items.map((item) => item.link.value), source.h, MIN_RIBBON_SLICE_H);
    let offset = 0;
    items.forEach((item, idx) => {
      const sh = slices[idx] ?? 0;
      const key = `${item.link.source}->${item.link.target}`;
      sourceSlot.set(key, { y0: source.y + offset, y1: source.y + offset + sh });
      offset += sh;
    });
  }

  const targetSlot = new Map<string, { y0: number; y1: number }>();
  for (const [targetId, items] of incomingByTarget) {
    const target = nodeMap.get(targetId)!;
    items.sort((a, b) => a.source.labelY - b.source.labelY || b.link.value - a.link.value);
    const slices = allocateBarSlices(items.map((item) => item.link.value), target.h, MIN_RIBBON_SLICE_H);
    let offset = 0;
    items.forEach((item, idx) => {
      const th = slices[idx] ?? 0;
      const key = `${item.link.source}->${item.link.target}`;
      targetSlot.set(key, { y0: target.y + offset, y1: target.y + offset + th });
      offset += th;
    });
  }

  const pickRibbonColor = (source: LayoutNode, target: LayoutNode): string => {
    if (source.node.level === colorLevel) return source.color;
    if (target.node.level === colorLevel) return target.color;
    return source.color;
  };

  // Paint folded and larger ribbons beneath smaller streams so thin paths remain easy to hover.
  const ribbons: LayoutRibbon[] = validLinks
    .map(({ link, source, target }) => {
      const key = `${link.source}->${link.target}`;
      const s = sourceSlot.get(key)!;
      const t = targetSlot.get(key)!;
      const x0 = direction === 'rtl' ? source.x : source.x + source.w;
      const x1 = direction === 'rtl' ? target.x + target.w : target.x;
      const cx = (x0 + x1) / 2;
      const sy0 = s.y0;
      const sy1 = s.y1;
      const ty0 = t.y0;
      const ty1 = t.y1;
      const path = `M ${x0} ${sy0} C ${cx} ${sy0}, ${cx} ${ty0}, ${x1} ${ty0} L ${x1} ${ty1} C ${cx} ${ty1}, ${cx} ${sy1}, ${x0} ${sy1} Z`;
      const topPath = `M ${x0} ${sy0} C ${cx} ${sy0}, ${cx} ${ty0}, ${x1} ${ty0}`;
      const bottomPath = `M ${x0} ${sy1} C ${cx} ${sy1}, ${cx} ${ty1}, ${x1} ${ty1}`;
      return {
        key,
        stage: source.node.level,
        source,
        target,
        value: link.value,
        color: pickRibbonColor(source, target),
        folded: source.node.folded || target.node.folded,
        sy0,
        sy1,
        ty0,
        ty1,
        path,
        topPath,
        bottomPath,
      };
    })
    .sort((a, b) => Number(b.folded) - Number(a.folded) || b.value - a.value);

  // Build stacked colored bar segments on edge nodes so ribbons land color-to-color into every bar.
  for (const item of layoutNodes) {
    if (item.node.level === colorLevel || item.node.folded) {
      item.segments = [{ ribbonKey: item.node.id, y0: item.y, y1: item.y + item.h, color: item.color }];
      continue;
    }
    const attached = item.node.level === 0
      ? ribbons
        .filter((r) => r.source.node.id === item.node.id)
        .sort((a, b) => a.sy0 - b.sy0)
        .map((r) => ({ ribbonKey: r.key, y0: r.sy0, y1: r.sy1, color: r.color }))
      : ribbons
        .filter((r) => r.target.node.id === item.node.id)
        .sort((a, b) => a.ty0 - b.ty0)
        .map((r) => ({ ribbonKey: r.key, y0: r.ty0, y1: r.ty1, color: r.color }));

    item.segments = attached.length > 0
      ? attached
      : [{ ribbonKey: item.node.id, y0: item.y, y1: item.y + item.h, color: item.color }];
  }

  return { layoutNodes, ribbons, columnHeaders, headerArrows, totalFlow, colorLevel };
}

type HighlightState = 'rest' | 'active' | 'secondary' | 'dim';

type ActiveTarget =
  | { kind: 'node'; id: string }
  | { kind: 'ribbon'; key: string };

interface TipState {
  target: ActiveTarget;
  open: boolean;
  isPinned?: boolean;
  point?: { x: number; y: number };
}

interface FlowGraphIndex {
  maxLevel: number;
  nodeById: ReadonlyMap<string, LayoutNode>;
  ribbonByKey: ReadonlyMap<string, LayoutRibbon>;
  inByNode: ReadonlyMap<string, readonly LayoutRibbon[]>;
  outByNode: ReadonlyMap<string, readonly LayoutRibbon[]>;
  levelCounts: ReadonlyMap<number, number>;
}

interface HighlightMap {
  ribbonState: Map<string, HighlightState>;
  nodeState: Map<string, HighlightState>;
}

function buildFlowGraphIndex(layoutNodes: readonly LayoutNode[], ribbons: readonly LayoutRibbon[]): FlowGraphIndex {
  let maxLevel = 0;
  const nodeById = new Map<string, LayoutNode>();
  const levelCounts = new Map<number, number>();
  for (const item of layoutNodes) {
    maxLevel = Math.max(maxLevel, item.node.level);
    nodeById.set(item.node.id, item);
    levelCounts.set(item.node.level, (levelCounts.get(item.node.level) ?? 0) + 1);
  }

  const ribbonByKey = new Map<string, LayoutRibbon>();
  const inByNode = new Map<string, LayoutRibbon[]>();
  const outByNode = new Map<string, LayoutRibbon[]>();
  for (const ribbon of ribbons) {
    ribbonByKey.set(ribbon.key, ribbon);
    const inc = inByNode.get(ribbon.target.node.id) ?? [];
    inc.push(ribbon);
    inByNode.set(ribbon.target.node.id, inc);

    const out = outByNode.get(ribbon.source.node.id) ?? [];
    out.push(ribbon);
    outByNode.set(ribbon.source.node.id, out);
  }
  for (const list of inByNode.values()) list.sort((a, b) => b.value - a.value);
  for (const list of outByNode.values()) list.sort((a, b) => b.value - a.value);

  return { maxLevel, nodeById, ribbonByKey, inByNode, outByNode, levelCounts };
}

function computeFilteredHighlights(
  layoutNodes: readonly LayoutNode[],
  ribbons: readonly LayoutRibbon[],
  graph: FlowGraphIndex,
  isDimmed: (node: FlowNode) => boolean,
): HighlightMap {
  const ribbonState = new Map<string, HighlightState>();
  const nodeState = new Map<string, HighlightState>();
  const admitted = new Set<string>();
  for (const item of layoutNodes) {
    if (!isDimmed(item.node)) admitted.add(item.node.id);
  }

  const ribbonsByStage = new Map<number, LayoutRibbon[]>();
  for (const ribbon of ribbons) {
    const list = ribbonsByStage.get(ribbon.stage) ?? [];
    list.push(ribbon);
    ribbonsByStage.set(ribbon.stage, list);
  }

  // Forward reachability from level 0 -> maxLevel through admitted nodes.
  const forward = new Set<string>();
  for (const item of layoutNodes) {
    if (item.node.level === 0 && admitted.has(item.node.id)) forward.add(item.node.id);
  }
  for (let stage = 0; stage < graph.maxLevel; stage += 1) {
    for (const ribbon of ribbonsByStage.get(stage) ?? []) {
      if (forward.has(ribbon.source.node.id) && admitted.has(ribbon.target.node.id)) {
        forward.add(ribbon.target.node.id);
      }
    }
  }

  // Backward reachability from maxLevel -> level 0 through admitted nodes.
  const backward = new Set<string>();
  for (const item of layoutNodes) {
    if (item.node.level === graph.maxLevel && admitted.has(item.node.id)) backward.add(item.node.id);
  }
  for (let stage = graph.maxLevel - 1; stage >= 0; stage -= 1) {
    for (const ribbon of ribbonsByStage.get(stage) ?? []) {
      if (backward.has(ribbon.target.node.id) && admitted.has(ribbon.source.node.id)) {
        backward.add(ribbon.source.node.id);
      }
    }
  }

  const live = new Set<string>();
  for (const id of forward) {
    if (backward.has(id)) live.add(id);
  }

  for (const ribbon of ribbons) {
    const onPath = live.has(ribbon.source.node.id) && live.has(ribbon.target.node.id);
    ribbonState.set(ribbon.key, onPath ? 'active' : 'dim');
  }
  for (const item of layoutNodes) {
    nodeState.set(item.node.id, live.has(item.node.id) ? 'rest' : 'dim');
  }
  return { ribbonState, nodeState };
}

/**
 * Computes active/secondary/dim visual states across every column and ribbon.
 * When filters are active (no pointer hover), forward + backward reachability across every stage
 * ensures selecting a trailing Provider or leading Key dims unrelated ribbons and nodes end-to-end.
 */
export function computeFlowHighlights(
  target: ActiveTarget | null,
  layoutNodes: readonly LayoutNode[],
  ribbons: readonly LayoutRibbon[],
  isDimmed?: (node: FlowNode) => boolean,
  graphIndex?: FlowGraphIndex,
): HighlightMap {
  const graph = graphIndex ?? buildFlowGraphIndex(layoutNodes, ribbons);
  const ribbonState = new Map<string, HighlightState>();
  const nodeState = new Map<string, HighlightState>();

  if (!target) {
    if (!isDimmed) {
      for (const item of layoutNodes) nodeState.set(item.node.id, 'rest');
      for (const ribbon of ribbons) ribbonState.set(ribbon.key, 'rest');
      return { ribbonState, nodeState };
    }
    return computeFilteredHighlights(layoutNodes, ribbons, graph, isDimmed);
  }

  const targetExists = target.kind === 'ribbon'
    ? graph.ribbonByKey.has(target.key)
    : graph.nodeById.has(target.id);
  if (!targetExists) {
    if (!isDimmed) {
      for (const item of layoutNodes) nodeState.set(item.node.id, 'rest');
      for (const ribbon of ribbons) ribbonState.set(ribbon.key, 'rest');
      return { ribbonState, nodeState };
    }
    return computeFilteredHighlights(layoutNodes, ribbons, graph, isDimmed);
  }

  for (const item of layoutNodes) nodeState.set(item.node.id, 'dim');
  for (const ribbon of ribbons) ribbonState.set(ribbon.key, 'dim');

  if (target.kind === 'ribbon') {
    const picked = graph.ribbonByKey.get(target.key);
    if (picked) {
      ribbonState.set(picked.key, 'active');
      nodeState.set(picked.source.node.id, 'active');
      nodeState.set(picked.target.node.id, 'active');
    }
    return { ribbonState, nodeState };
  }

  const focusNode = graph.nodeById.get(target.id);
  if (!focusNode) return { ribbonState, nodeState };

  const promoteNode = (id: string, state: HighlightState) => {
    const current = nodeState.get(id);
    if (current === 'active') return;
    if (state === 'active' || current !== 'secondary') nodeState.set(id, state);
  };
  const promoteRibbon = (key: string, state: HighlightState) => {
    const current = ribbonState.get(key);
    if (current === 'active') return;
    if (state === 'active' || current !== 'secondary') ribbonState.set(key, state);
  };

  promoteNode(focusNode.node.id, 'active');

  for (const ribbon of graph.outByNode.get(focusNode.node.id) ?? []) {
    promoteRibbon(ribbon.key, 'active');
    promoteNode(ribbon.target.node.id, 'active');
    if (focusNode.node.level === 0) {
      const midId = ribbon.target.node.id;
      const isExclusive = (graph.inByNode.get(midId)?.length ?? 0) <= 1;
      const downstreamState: HighlightState = isExclusive ? 'active' : 'secondary';
      for (const next of graph.outByNode.get(midId) ?? []) {
        promoteRibbon(next.key, downstreamState);
        promoteNode(next.target.node.id, downstreamState);
      }
    }
  }

  for (const ribbon of graph.inByNode.get(focusNode.node.id) ?? []) {
    promoteRibbon(ribbon.key, 'active');
    promoteNode(ribbon.source.node.id, 'active');
    if (focusNode.node.level >= 2) {
      const midId = ribbon.source.node.id;
      const isExclusive = (graph.outByNode.get(midId)?.length ?? 0) <= 1;
      const upstreamState: HighlightState = isExclusive ? 'active' : 'secondary';
      for (const prev of graph.inByNode.get(midId) ?? []) {
        promoteRibbon(prev.key, upstreamState);
        promoteNode(prev.source.node.id, upstreamState);
      }
    }
  }

  return { ribbonState, nodeState };
}

function defaultMarkForNode(node: FlowNode): React.ReactNode {
  if (node.folded) return <LayersOutlined aria-hidden="true" />;
  if (node.dimension === 'key') return <KeyOutlined aria-hidden="true" />;
  return null;
}

const InsightsFlowChartView: React.FC<InsightsFlowChartProps> = ({
  nodes,
  links,
  metric,
  colorOf,
  labelOf,
  markOf,
  isDimmed,
  isSelected,
  onSelect,
  onSelectLink,
  label,
  height = 352,
}) => {
  const { theme } = useTheme();
  const t = useT();
  const direction = useDirection();
  const uid = React.useId().replace(/:/g, '');
  const tipPopupId = `${uid}-tip`;
  const tipGroup = useTooltipGroup();
  const tipGroupRef = React.useRef(tipGroup);
  const { style } = useTokenDisplayStyle();
  const { formatMetric, formatMetricExact } = useInsightsFormat();

  const rootRef = React.useRef<HTMLDivElement | null>(null);
  const stageRef = React.useRef<HTMLDivElement | null>(null);
  const popupRef = React.useRef<HTMLDivElement | null>(null);
  const labelElsRef = React.useRef<Map<string, HTMLElement>>(new Map());
  const openTimerRef = React.useRef<number | undefined>(undefined);
  const closeTimerRef = React.useRef<number | undefined>(undefined);
  const pendingTipTargetRef = React.useRef<ActiveTarget | null>(null);
  const isPointerInPopupRef = React.useRef(false);
  const isPointerPressingRef = React.useRef(false);
  const lastPointerTypeRef = React.useRef<string>('mouse');

  const [width, setWidth] = React.useState(880);
  const [highlight, setHighlight] = React.useState<ActiveTarget | null>(null);
  const [tip, setTip] = React.useState<TipState | null>(null);
  const tipRef = React.useRef<TipState | null>(tip);
  React.useLayoutEffect(() => {
    tipGroupRef.current = tipGroup;
    tipRef.current = tip;
  }, [tip, tipGroup]);

  const clearTimers = React.useCallback(() => {
    if (openTimerRef.current !== undefined) {
      window.clearTimeout(openTimerRef.current);
      openTimerRef.current = undefined;
    }
    pendingTipTargetRef.current = null;
    if (closeTimerRef.current !== undefined) {
      window.clearTimeout(closeTimerRef.current);
      closeTimerRef.current = undefined;
    }
  }, []);

  const closeTipImmediate = React.useCallback(() => {
    clearTimers();
    isPointerInPopupRef.current = false;
    if (tipRef.current?.open) noteHintClosed();
    setTip((curr) => (curr ? null : curr));
  }, [clearTimers]);

  const dismissAll = React.useCallback(() => {
    closeTipImmediate();
    setHighlight((curr) => (curr ? null : curr));
  }, [closeTipImmediate]);

  const scheduleTipClose = React.useCallback(() => {
    clearTimers();
    const graceMs = Math.max(tipGroupRef.current?.closeDelay ?? TOOLTIP_HOVER_GRACE_MS, TOOLTIP_HOVER_GRACE_MS);
    closeTimerRef.current = window.setTimeout(() => {
      closeTimerRef.current = undefined;
      if (isPointerInPopupRef.current) return;
      if (tipRef.current?.open && !tipRef.current.isPinned) noteHintClosed();
      setTip((curr) => (!curr || curr.isPinned ? curr : null));
      setHighlight(null);
    }, graceMs);
  }, [clearTimers]);

  const openTipFor = React.useCallback(
    (target: ActiveTarget, options?: { immediate?: boolean; isPinned?: boolean; point?: { x: number; y: number } }) => {
      clearTimers();
      const immediate = Boolean(options?.immediate || options?.isPinned);
      const nextState: TipState = {
        target,
        open: true,
        isPinned: options?.isPinned,
        point: options?.point,
      };
      const isWarm = Boolean(tipRef.current?.open || tipGroupRef.current?.isWarm() || hoverIntentDelay() === 0);
      if (immediate || isWarm) {
        setTip(nextState);
        return;
      }
      const delayMs = tipGroupRef.current?.delay ?? DEFAULT_TOOLTIP_DELAY_MS;
      pendingTipTargetRef.current = target;
      openTimerRef.current = window.setTimeout(() => {
        openTimerRef.current = undefined;
        pendingTipTargetRef.current = null;
        setTip(nextState);
      }, delayMs);
    },
    [clearTimers],
  );

  React.useEffect(() => () => {
    clearTimers();
  }, [clearTimers]);

  React.useEffect(() => {
    const clearPress = () => {
      isPointerPressingRef.current = false;
    };
    const markKeyboard = () => {
      lastPointerTypeRef.current = 'keyboard';
    };
    window.addEventListener('pointerup', clearPress, true);
    window.addEventListener('pointercancel', clearPress, true);
    window.addEventListener('keydown', markKeyboard, true);
    return () => {
      window.removeEventListener('pointerup', clearPress, true);
      window.removeEventListener('pointercancel', clearPress, true);
      window.removeEventListener('keydown', markKeyboard, true);
    };
  }, []);

  React.useEffect(() => {
    const el = rootRef.current;
    if (!el) return undefined;
    const initial = Math.round(el.clientWidth);
    if (initial > 0) setWidth(initial);
    return sharedResizeObserverHub.observe(
      el,
      ({ width: next }) => {
        const rounded = Math.round(next);
        if (rounded > 0) setWidth((curr) => (curr === rounded ? curr : rounded));
      },
      { epsilonPx: 1, allowZeroHeight: true },
    );
  }, []);

  React.useEffect(() => {
    if (!tip?.open && !highlight) return undefined;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') dismissAll();
    };
    const onOutside = (event: Event) => {
      if (!tip?.isPinned) return;
      const node = event.target;
      if (!(node instanceof Node) || (!stageRef.current?.contains(node) && !popupRef.current?.contains(node))) {
        dismissAll();
      }
    };
    document.addEventListener('keydown', onKeyDown, true);
    document.addEventListener('pointerdown', onOutside, true);
    if (tip?.isPinned) {
      document.addEventListener('scroll', dismissAll, { capture: true, passive: true });
    }
    return () => {
      document.removeEventListener('keydown', onKeyDown, true);
      document.removeEventListener('pointerdown', onOutside, true);
      if (tip?.isPinned) {
        document.removeEventListener('scroll', dismissAll, true);
      }
    };
  }, [dismissAll, highlight, tip?.isPinned, tip?.open]);

  const spine = React.useMemo(
    () => resolveFlowColorSpine(nodes, links, theme.palette.series, theme.palette.muted),
    [links, nodes, theme.palette.muted, theme.palette.series],
  );

  const resolvedColorOf = React.useCallback(
    (node: FlowNode) => colorOf?.(node) ?? spine.nodeColors.get(node.id) ?? theme.palette.muted,
    [colorOf, spine.nodeColors, theme.palette.muted],
  );

  const { layoutNodes, ribbons, columnHeaders, headerArrows, totalFlow } = React.useMemo(
    () => buildSankeyLayout(nodes, links, width, height, resolvedColorOf, labelOf, direction, spine.colorLevel),
    [direction, height, labelOf, links, nodes, resolvedColorOf, spine.colorLevel, width],
  );

  const graph = React.useMemo(
    () => buildFlowGraphIndex(layoutNodes, ribbons),
    [layoutNodes, ribbons],
  );

  // Clear stale highlights, pinned tooltips, or pending tooltip opens when a data refresh drops their target.
  React.useEffect(() => {
    const hasTarget = (target: ActiveTarget | null) => {
      if (!target) return true;
      return target.kind === 'node' ? graph.nodeById.has(target.id) : graph.ribbonByKey.has(target.key);
    };
    if (pendingTipTargetRef.current && !hasTarget(pendingTipTargetRef.current)) {
      if (openTimerRef.current !== undefined) {
        window.clearTimeout(openTimerRef.current);
        openTimerRef.current = undefined;
      }
      pendingTipTargetRef.current = null;
    }
    setHighlight((curr) => (curr && !hasTarget(curr) ? null : curr));
    if (tipRef.current && !hasTarget(tipRef.current.target)) {
      isPointerInPopupRef.current = false;
      if (tipRef.current.open) noteHintClosed();
      setTip(null);
    }
  }, [graph]);

  const nodeMarks = React.useMemo(() => {
    const map = new Map<string, React.ReactNode>();
    for (const item of layoutNodes) {
      const provided = markOf?.(item.node);
      map.set(item.node.id, provided !== undefined && provided !== null ? provided : defaultMarkForNode(item.node));
    }
    return map;
  }, [layoutNodes, markOf]);

  const activeHighlight = highlight ?? (tip?.open ? tip.target : null);
  const highlights = React.useMemo(
    () => computeFlowHighlights(activeHighlight, layoutNodes, ribbons, isDimmed, graph),
    [activeHighlight, graph, isDimmed, layoutNodes, ribbons],
  );

  const readoutData = React.useMemo<{
    heading: React.ReactNode;
    rows: TooltipReadoutRow[];
    notes?: React.ReactNode[];
  } | null>(() => {
    if (!tip?.open) return null;
    const target = tip.target;
    const metricLabel = t(`insights.metric.${metric}`);

    if (target.kind === 'ribbon') {
      const ribbon = graph.ribbonByKey.get(target.key);
      if (!ribbon) return null;
      const srcMark = nodeMarks.get(ribbon.source.node.id);
      const dstMark = nodeMarks.get(ribbon.target.node.id);
      const formatted = formatMetric(metric, ribbon.value, style);
      const exact = formatMetricExact(metric, ribbon.value);
      const srcShare = ribbon.source.total > 0 ? ribbon.value / ribbon.source.total : 0;
      const dstShare = ribbon.target.total > 0 ? ribbon.value / ribbon.target.total : 0;
      const overallShare = totalFlow > 0 ? ribbon.value / totalFlow : 0;

      const rows: TooltipReadoutRow[] = [
        {
          key: 'value',
          name: metricLabel,
          value: formatted,
          note: exact && exact !== formatted ? exact : undefined,
        },
        {
          key: 'src',
          name: t('insights.flow.share_of', { name: ribbon.source.label }),
          value: formatFlowShare(srcShare),
          meter: { value: srcShare * 100, color: ribbon.color },
        },
        {
          key: 'dst',
          name: t('insights.flow.share_of', { name: ribbon.target.label }),
          value: formatFlowShare(dstShare),
          meter: { value: dstShare * 100, color: ribbon.color },
        },
      ];
      if (
        overallShare < 0.9995
        && Math.abs(overallShare - srcShare) >= 0.0005
        && Math.abs(overallShare - dstShare) >= 0.0005
      ) {
        rows.push({
          key: 'total',
          name: t('insights.flow.share_total'),
          value: formatFlowShare(overallShare),
        });
      }

      return {
        heading: (
          <span className={styles['tip-heading']}>
            <span className={styles['tip-endpoint']}>
              {srcMark && (
                <span
                  className={cn(styles['tip-mark'], (ribbon.source.node.folded || ribbon.source.node.dimension === 'key') && styles['tip-mark-glyph'])}
                  aria-hidden="true"
                >
                  {srcMark}
                </span>
              )}
              <span className={styles['tip-endpoint-name']}><bdi>{ribbon.source.label}</bdi></span>
            </span>
            <ArrowRightOutlined className={cn(styles['tip-arrow'], 'rtl-mirror')} aria-hidden="true" />
            <span className={styles['tip-endpoint']}>
              {dstMark && (
                <span
                  className={cn(styles['tip-mark'], (ribbon.target.node.folded || ribbon.target.node.dimension === 'key') && styles['tip-mark-glyph'])}
                  aria-hidden="true"
                >
                  {dstMark}
                </span>
              )}
              <span className={styles['tip-endpoint-name']}><bdi>{ribbon.target.label}</bdi></span>
            </span>
          </span>
        ),
        rows,
      };
    }

    const item = graph.nodeById.get(target.id);
    if (!item) return null;
    const nodeMark = nodeMarks.get(item.node.id);
    const formattedTotal = formatMetric(metric, item.total, style);
    const exactTotal = formatMetricExact(metric, item.total);

    const outgoing = graph.outByNode.get(item.node.id) ?? [];
    const incoming = graph.inByNode.get(item.node.id) ?? [];
    const partners = item.node.level === 0
      ? outgoing.map((r) => ({ node: r.target, value: r.value }))
      : item.node.level === 1 && outgoing.length > 0
        ? outgoing.map((r) => ({ node: r.target, value: r.value }))
        : incoming.map((r) => ({ node: r.source, value: r.value }));

    const shownPartners = partners.slice(0, TIP_BREAKDOWN_LIMIT);
    const tailValue = partners.slice(TIP_BREAKDOWN_LIMIT).reduce((sum, p) => sum + p.value, 0);

    // Every breakdown row carries a uniform 16px mark (with LayersOutlined for folded tails) and no
    // mixed color-dot swatches, keeping icon and label columns aligned cleanly across all rows.
    const rows: TooltipReadoutRow[] = shownPartners.map((partner) => {
      const partnerMark = nodeMarks.get(partner.node.node.id);
      const isGlyph = partner.node.node.folded || partner.node.node.dimension === 'key';
      return {
        key: partner.node.node.id,
        name: <bdi>{partner.node.label}</bdi>,
        mark: partnerMark ? (
          <span className={cn(styles['tip-mark'], isGlyph && styles['tip-mark-glyph'])} aria-hidden="true">
            {partnerMark}
          </span>
        ) : undefined,
        value: formatMetric(metric, partner.value, style),
        share: formatFlowShare(item.total > 0 ? partner.value / item.total : null),
      };
    });

    if (tailValue > 0) {
      rows.push({
        key: '__tail__',
        name: t('insights.folded'),
        mark: (
          <span className={cn(styles['tip-mark'], styles['tip-mark-glyph'])} aria-hidden="true">
            <LayersOutlined />
          </span>
        ),
        value: formatMetric(metric, tailValue, style),
        share: formatFlowShare(item.total > 0 ? tailValue / item.total : null),
      });
    }

    rows.push({
      key: '__total__',
      name: t('insights.total'),
      value: formattedTotal,
      share: formatFlowShare(item.share),
      isTotal: true,
    });

    const notes: React.ReactNode[] = [];
    if (exactTotal && exactTotal !== formattedTotal) {
      notes.push(`${metricLabel}: ${exactTotal}`);
    }

    const isNodeGlyph = item.node.folded || item.node.dimension === 'key';
    return {
      heading: (
        <span className={styles['tip-heading']}>
          {nodeMark && (
            <span className={cn(styles['tip-mark'], isNodeGlyph && styles['tip-mark-glyph'])} aria-hidden="true">
              {nodeMark}
            </span>
          )}
          <span className={styles['tip-endpoint-name']}><bdi>{item.label}</bdi></span>
        </span>
      ),
      rows,
      notes: notes.length > 0 ? notes : undefined,
    };
  }, [formatMetric, formatMetricExact, graph, metric, nodeMarks, style, t, tip, totalFlow]);

  const tooltipAnchor = React.useMemo<{
    anchor: HTMLElement | { contextElement?: Element; getBoundingClientRect: () => DOMRect };
    side: 'top' | 'bottom' | 'left' | 'right';
    align: 'start' | 'center' | 'end';
    sideOffset: number;
  } | null>(() => {
    if (!tip?.open) return null;
    if (tip.target.kind === 'node') {
      const el = labelElsRef.current.get(tip.target.id);
      const item = graph.nodeById.get(tip.target.id);
      if (!el || !item) return null;
      const isTrailing = item.node.level === graph.maxLevel;
      const side = isTrailing
        ? (direction === 'rtl' ? 'right' : 'left')
        : (direction === 'rtl' ? 'left' : 'right');
      // Clear the node's own vertical bar/anchor by 8px so the popup sits cleanly inside the open ribbon span.
      const barClearance = item.isJunction
        ? JUNCTION_ANCHOR_WIDTH + 4
        : EDGE_LABEL_GAP + EDGE_BAR_WIDTH;
      const align = item.labelY < height * 0.2
        ? 'start'
        : item.labelY > height * 0.72
          ? 'end'
          : 'center';
      return { anchor: el, side, align, sideOffset: barClearance + 8 };
    }
    const stage = stageRef.current;
    const ribbon = graph.ribbonByKey.get(tip.target.key);
    if (!stage || !ribbon) return null;
    const pt = tip.point ?? {
      x: direction === 'rtl'
        ? (ribbon.source.x + ribbon.target.x + ribbon.target.w) / 2
        : (ribbon.source.x + ribbon.source.w + ribbon.target.x) / 2,
      y: ((ribbon.sy0 + ribbon.sy1) / 2 + (ribbon.ty0 + ribbon.ty1) / 2) / 2,
    };
    return {
      anchor: {
        contextElement: stage,
        getBoundingClientRect: () => {
          const rect = stage.getBoundingClientRect();
          const left = rect.left + pt.x;
          const top = rect.top + pt.y;
          return {
            x: left,
            y: top,
            left,
            top,
            right: left,
            bottom: top,
            width: 0,
            height: 0,
            toJSON: () => ({ x: left, y: top, left, top, right: left, bottom: top, width: 0, height: 0 }),
          } as DOMRect;
        },
      },
      side: 'top',
      align: 'center',
      sideOffset: 10,
    };
  }, [direction, graph, height, tip]);

  const handleRibbonActivate = React.useCallback(
    (ribbon: LayoutRibbon, point: { x: number; y: number }) => {
      if (lastPointerTypeRef.current === 'touch') {
        lastPointerTypeRef.current = 'mouse';
        const isSamePinned = tipRef.current?.isPinned
          && tipRef.current.target.kind === 'ribbon'
          && tipRef.current.target.key === ribbon.key;
        if (isSamePinned) {
          dismissAll();
        } else {
          setHighlight({ kind: 'ribbon', key: ribbon.key });
          openTipFor({ kind: 'ribbon', key: ribbon.key }, { immediate: true, isPinned: true, point });
        }
        return;
      }

      closeTipImmediate();
      const src = ribbon.source.node;
      const dst = ribbon.target.node;
      const srcSelectable = !src.folded && ((graph.levelCounts.get(src.level) ?? 0) > 1 || Boolean(isSelected?.(src)));
      const dstSelectable = !dst.folded && ((graph.levelCounts.get(dst.level) ?? 0) > 1 || Boolean(isSelected?.(dst)));

      if (srcSelectable && dstSelectable && onSelectLink) {
        onSelectLink(src, dst);
      } else if (dstSelectable) {
        onSelect?.(dst.dimension, dst.value);
      } else if (srcSelectable) {
        onSelect?.(src.dimension, src.value);
      } else if (!dst.folded) {
        onSelect?.(dst.dimension, dst.value);
      } else if (!src.folded) {
        onSelect?.(src.dimension, src.value);
      }
    },
    [closeTipImmediate, dismissAll, graph.levelCounts, isSelected, onSelect, onSelectLink, openTipFor],
  );

  const config = React.useMemo<ChartConfig>(() => ({}), []);
  const stage0Ribbons = React.useMemo(() => ribbons.filter((r) => r.stage === 0), [ribbons]);
  const stage1Ribbons = React.useMemo(() => ribbons.filter((r) => r.stage > 0), [ribbons]);
  const ribbonGradId = React.useMemo(
    () => new Map(ribbons.map((ribbon, idx) => [ribbon.key, `${uid}-grad-${idx}`])),
    [ribbons, uid],
  );
  const nodeDefIdx = React.useMemo(
    () => new Map(layoutNodes.map((item, idx) => [item.node.id, idx])),
    [layoutNodes],
  );
  const showInlineShare = width >= SHOW_INLINE_SHARE_MIN_WIDTH;

  const renderRibbonGroup = (groupRibbons: readonly LayoutRibbon[]) => (
    <g>
      {groupRibbons.map((ribbon) => {
        const state = highlights.ribbonState.get(ribbon.key) ?? 'rest';
        const isEdgeLit = Boolean(activeHighlight) && state === 'active';
        const gradId = ribbonGradId.get(ribbon.key);
        const src = ribbon.source.node;
        const dst = ribbon.target.node;
        const clickable = Boolean(onSelect || onSelectLink) && (!src.folded || !dst.folded);
        const ribbonTarget: ActiveTarget = { kind: 'ribbon', key: ribbon.key };
        const ribbonMidpoint = {
          x: direction === 'rtl'
            ? (ribbon.source.x + ribbon.target.x + ribbon.target.w) / 2
            : (ribbon.source.x + ribbon.source.w + ribbon.target.x) / 2,
          y: (ribbon.sy0 + ribbon.sy1 + ribbon.ty0 + ribbon.ty1) / 4,
        };
        const isDescribedByTip = Boolean(tip?.open && tip.target.kind === 'ribbon' && tip.target.key === ribbon.key);
        const srcSelectable = !src.folded && ((graph.levelCounts.get(src.level) ?? 0) > 1 || Boolean(isSelected?.(src)));
        const dstSelectable = !dst.folded && ((graph.levelCounts.get(dst.level) ?? 0) > 1 || Boolean(isSelected?.(dst)));
        const ribbonSelected = Boolean(
          isSelected && (
            srcSelectable && dstSelectable && onSelectLink
              ? isSelected(src) && isSelected(dst)
              : dstSelectable
                ? isSelected(dst)
                : srcSelectable
                  ? isSelected(src)
                  : !dst.folded
                    ? isSelected(dst)
                    : !src.folded && isSelected(src)
          ),
        );
        return (
          <g key={ribbon.key}>
            <path
              d={ribbon.path}
              fill={gradId ? `url(#${gradId})` : ribbon.color}
              className={styles['ribbon']}
              data-ribbon="true"
              data-ribbon-key={ribbon.key}
              data-state={state}
              data-clickable={clickable || undefined}
              data-folded={ribbon.folded || undefined}
              aria-describedby={isDescribedByTip ? tipPopupId : undefined}
              {...(clickable
                ? {
                    role: 'button' as const,
                    tabIndex: 0,
                    'aria-label': `${ribbon.source.label} → ${ribbon.target.label}`,
                    'aria-pressed': ribbonSelected,
                    onFocus: () => {
                      if (isPointerPressingRef.current || lastPointerTypeRef.current === 'touch') return;
                      setHighlight(ribbonTarget);
                      openTipFor(ribbonTarget, { immediate: true, point: ribbonMidpoint });
                    },
                    onBlur: (e: React.FocusEvent) => {
                      if (e.relatedTarget instanceof Node && popupRef.current?.contains(e.relatedTarget)) return;
                      setHighlight((curr) => (curr?.kind === 'ribbon' && curr.key === ribbon.key ? null : curr));
                      closeTipImmediate();
                    },
                    onKeyDown: (e: React.KeyboardEvent) => {
                      if (e.key === 'Enter' || e.key === ' ') {
                        e.preventDefault();
                        e.stopPropagation();
                        isPointerPressingRef.current = false;
                        lastPointerTypeRef.current = 'keyboard';
                        handleRibbonActivate(ribbon, ribbonMidpoint);
                      }
                    },
                  }
                : {})}
              onPointerDown={(e) => {
                lastPointerTypeRef.current = e.pointerType;
                isPointerPressingRef.current = true;
                if (e.pointerType !== 'touch') {
                  closeTipImmediate();
                }
              }}
              onPointerEnter={(e) => {
                if (e.pointerType === 'touch') return;
                const rect = stageRef.current?.getBoundingClientRect();
                const point = rect ? { x: e.clientX - rect.left, y: e.clientY - rect.top } : undefined;
                setHighlight(ribbonTarget);
                openTipFor(ribbonTarget, { point });
              }}
              onPointerLeave={(e) => {
                if (e.pointerType === 'touch') return;
                if (e.relatedTarget instanceof Node && popupRef.current?.contains(e.relatedTarget)) return;
                setHighlight((curr) => (curr?.kind === 'ribbon' && curr.key === ribbon.key ? null : curr));
                scheduleTipClose();
              }}
              onClick={(e) => {
                e.stopPropagation();
                isPointerPressingRef.current = false;
                const rect = stageRef.current?.getBoundingClientRect();
                const point = rect ? { x: e.clientX - rect.left, y: e.clientY - rect.top } : ribbonMidpoint;
                handleRibbonActivate(ribbon, point);
              }}
            />
            <path
              d={ribbon.topPath}
              stroke={ribbon.color}
              className={styles['ribbon-edge']}
              data-active={isEdgeLit || undefined}
            />
            <path
              d={ribbon.bottomPath}
              stroke={ribbon.color}
              className={styles['ribbon-edge']}
              data-active={isEdgeLit || undefined}
            />
          </g>
        );
      })}
    </g>
  );

  return (
    <ChartContainer
      ref={rootRef}
      config={config}
      responsive={false}
      role="region"
      aria-label={label}
      data-testid="insights-flow-chart"
      className="w-full"
    >
      <div
        className={styles['root']}
        data-dir={direction}
        onPointerLeave={(e) => {
          if (e.pointerType === 'touch') return;
          if (e.relatedTarget instanceof Node && popupRef.current?.contains(e.relatedTarget)) return;
          setHighlight(null);
          scheduleTipClose();
        }}
      >
        {columnHeaders.length > 0 && (
          <div className={styles['headers']} aria-hidden="true">
            {columnHeaders.map((col) => (
              <span
                key={col.level}
                className={styles['header-col']}
                style={{ left: col.x, width: col.w }}
              >
                {t(`insights.dim.${col.dimension}`)}
              </span>
            ))}
            {headerArrows.map((arrowX, idx) => (
              <span key={idx} className={styles['header-arrow']} style={{ left: arrowX }}>
                <ArrowRightOutlined className="rtl-mirror" />
              </span>
            ))}
          </div>
        )}

        <div
          ref={stageRef}
          className={styles['stage']}
          style={{ height }}
          onClick={(e) => {
            if (e.target === e.currentTarget) dismissAll();
          }}
        >
          <svg
            width="100%"
            height={height}
            viewBox={`0 0 ${width} ${height}`}
            className={styles['svg']}
            data-flow-canvas="true"
            onClick={(e) => {
              if (e.target === e.currentTarget) dismissAll();
            }}
          >
            <defs>
              {ribbons.map((ribbon, idx) => {
                const gradId = `${uid}-grad-${idx}`;
                const x1 = direction === 'rtl' ? ribbon.source.x : ribbon.source.x + ribbon.source.w;
                const x2 = direction === 'rtl' ? ribbon.target.x + ribbon.target.w : ribbon.target.x;
                return (
                  <linearGradient key={gradId} id={gradId} gradientUnits="userSpaceOnUse" x1={x1} y1={0} x2={x2} y2={0}>
                    <stop offset="0%" stopColor={ribbon.color} stopOpacity={1} />
                    <stop offset="32%" stopColor={ribbon.color} stopOpacity={0.86} />
                    <stop offset="68%" stopColor={ribbon.color} stopOpacity={0.86} />
                    <stop offset="100%" stopColor={ribbon.color} stopOpacity={0.96} />
                  </linearGradient>
                );
              })}
              {layoutNodes
                .filter((item) => item.isJunction && item.h >= JUNCTION_BRIDGE_MIN_H)
                .map((item) => {
                  const bridgeId = `${uid}-bridge-${nodeDefIdx.get(item.node.id)}`;
                  const edgeAlpha = item.node.folded ? 0.08 : 0.18;
                  const midAlpha = item.node.folded ? 0.03 : 0.05;
                  return (
                    <linearGradient
                      key={bridgeId}
                      id={bridgeId}
                      gradientUnits="userSpaceOnUse"
                      x1={item.x}
                      y1={0}
                      x2={item.x + item.w}
                      y2={0}
                    >
                      <stop offset="0%" stopColor={item.color} stopOpacity={edgeAlpha} />
                      <stop offset="28%" stopColor={item.color} stopOpacity={midAlpha} />
                      <stop offset="72%" stopColor={item.color} stopOpacity={midAlpha} />
                      <stop offset="100%" stopColor={item.color} stopOpacity={edgeAlpha} />
                    </linearGradient>
                  );
                })}
              {layoutNodes
                .filter((item) => !item.isJunction)
                .map((item) => {
                  const clipId = `${uid}-clip-${nodeDefIdx.get(item.node.id)}`;
                  return (
                    <clipPath key={clipId} id={clipId}>
                      <rect x={item.x} y={item.y} width={item.w} height={item.h} rx={RADIUS.xs} />
                    </clipPath>
                  );
                })}
            </defs>

            {renderRibbonGroup(stage0Ribbons)}
            {stage1Ribbons.length > 0 && renderRibbonGroup(stage1Ribbons)}

            <g className={styles['nodes-layer']}>
              {layoutNodes.map((item, idx) => {
                const state = highlights.nodeState.get(item.node.id) ?? 'rest';
                const clickable = !item.node.folded && Boolean(onSelect);
                const nodeTarget: ActiveTarget = { kind: 'node', id: item.node.id };

                const onDown = (e: React.PointerEvent) => {
                  lastPointerTypeRef.current = e.pointerType;
                  isPointerPressingRef.current = true;
                  closeTipImmediate();
                };
                const onEnter = (e: React.PointerEvent) => {
                  if (e.pointerType === 'touch') return;
                  setHighlight(nodeTarget);
                  openTipFor(nodeTarget);
                };
                const onLeave = (e: React.PointerEvent) => {
                  if (e.pointerType === 'touch') return;
                  if (e.relatedTarget instanceof Node && popupRef.current?.contains(e.relatedTarget)) return;
                  setHighlight((curr) => (curr?.kind === 'node' && curr.id === item.node.id ? null : curr));
                  scheduleTipClose();
                };
                const onActivate = () => {
                  const wasTouch = lastPointerTypeRef.current === 'touch';
                  lastPointerTypeRef.current = 'mouse';
                  isPointerPressingRef.current = false;
                  if (wasTouch) setHighlight(null);
                  if (clickable) {
                    closeTipImmediate();
                    onSelect?.(item.node.dimension, item.node.value);
                  }
                };

                if (item.isJunction) {
                  const showBridge = item.h >= JUNCTION_BRIDGE_MIN_H;
                  return (
                    <g
                      key={item.node.id}
                      className={styles['bar-group']}
                      data-folded={item.node.folded || undefined}
                      onPointerDown={onDown}
                      onPointerEnter={onEnter}
                      onPointerLeave={onLeave}
                      onClick={onActivate}
                    >
                      <rect x={item.x} y={item.slotY} width={item.w} height={item.slotH} fill="transparent" />
                      {showBridge && (
                        <rect
                          x={item.x + JUNCTION_ANCHOR_WIDTH - 1}
                          y={item.y}
                          width={Math.max(0, item.w - (JUNCTION_ANCHOR_WIDTH - 1) * 2)}
                          height={item.h}
                          fill={`url(#${uid}-bridge-${idx})`}
                          className={styles['bridge-fill']}
                          data-state={state}
                        />
                      )}
                      <rect
                        x={item.x}
                        y={item.y}
                        width={JUNCTION_ANCHOR_WIDTH}
                        height={item.h}
                        rx={RADIUS.xs}
                        fill={item.color}
                        className={styles['bar-segment']}
                        data-state={state}
                      />
                      <rect
                        x={item.x + item.w - JUNCTION_ANCHOR_WIDTH}
                        y={item.y}
                        width={JUNCTION_ANCHOR_WIDTH}
                        height={item.h}
                        rx={RADIUS.xs}
                        fill={item.color}
                        className={styles['bar-segment']}
                        data-state={state}
                      />
                    </g>
                  );
                }

                return (
                  <g
                    key={item.node.id}
                    className={styles['bar-group']}
                    data-folded={item.node.folded || undefined}
                    onPointerDown={onDown}
                    onPointerEnter={onEnter}
                    onPointerLeave={onLeave}
                    onClick={onActivate}
                  >
                    <rect x={item.x} y={item.slotY} width={item.w} height={item.slotH} fill="transparent" />
                    <g clipPath={`url(#${uid}-clip-${idx})`}>
                      {item.segments.map((seg, segIdx) => {
                        const segState = (activeHighlight || isDimmed)
                          ? (highlights.ribbonState.get(seg.ribbonKey) ?? state)
                          : state;
                        const prev = segIdx > 0 ? item.segments[segIdx - 1] : null;
                        const hasDivider = Boolean(
                          prev && prev.color !== seg.color && (seg.y1 - seg.y0) >= 3 && (prev.y1 - prev.y0) >= 3,
                        );
                        return (
                          <React.Fragment key={`${seg.ribbonKey}-${segIdx}`}>
                            <rect
                              x={item.x}
                              y={seg.y0}
                              width={item.w}
                              height={Math.max(1, seg.y1 - seg.y0)}
                              fill={seg.color}
                              className={styles['bar-segment']}
                              data-state={segState}
                            />
                            {hasDivider && (
                              <line
                                x1={item.x}
                                y1={seg.y0}
                                x2={item.x + item.w}
                                y2={seg.y0}
                                stroke="var(--bg)"
                                strokeWidth={1}
                              />
                            )}
                          </React.Fragment>
                        );
                      })}
                    </g>
                  </g>
                );
              })}
            </g>
          </svg>

          <div className={styles['labels-layer']}>
            {layoutNodes.map((item) => {
              const state = highlights.nodeState.get(item.node.id) ?? 'rest';
              const isDirectlyHovered = activeHighlight?.kind === 'node' && activeHighlight.id === item.node.id;
              const isDescribedByTip = Boolean(tip?.open && tip.target.kind === 'node' && tip.target.id === item.node.id);
              const hasBridge = item.isJunction && item.h >= JUNCTION_BRIDGE_MIN_H;
              const clickable = !item.node.folded && Boolean(onSelect);
              const selected = Boolean(isSelected?.(item.node));
              const mark = nodeMarks.get(item.node.id);
              const isGlyphMark = item.node.folded || item.node.dimension === 'key';
              const nodeTarget: ActiveTarget = { kind: 'node', id: item.node.id };
              const Element = clickable ? 'button' : 'div';
              return (
                <Element
                  key={item.node.id}
                  ref={(el: HTMLElement | null) => {
                    if (el) labelElsRef.current.set(item.node.id, el);
                    else labelElsRef.current.delete(item.node.id);
                  }}
                  aria-describedby={isDescribedByTip ? tipPopupId : undefined}
                  {...(clickable
                    ? {
                        type: 'button' as const,
                        'aria-pressed': selected,
                        onClick: () => {
                          const wasTouch = lastPointerTypeRef.current === 'touch';
                          lastPointerTypeRef.current = 'mouse';
                          isPointerPressingRef.current = false;
                          closeTipImmediate();
                          if (wasTouch) setHighlight(null);
                          onSelect?.(item.node.dimension, item.node.value);
                        },
                        onFocus: () => {
                          if (isPointerPressingRef.current || lastPointerTypeRef.current === 'touch') return;
                          setHighlight(nodeTarget);
                          openTipFor(nodeTarget, { immediate: true });
                        },
                        onBlur: (e: React.FocusEvent) => {
                          if (e.relatedTarget instanceof Node && popupRef.current?.contains(e.relatedTarget)) return;
                          setHighlight((curr) => (curr?.kind === 'node' && curr.id === item.node.id ? null : curr));
                          closeTipImmediate();
                        },
                      }
                    : {})}
                  className={styles['node-label']}
                  data-state={state}
                  data-hovered={isDirectlyHovered || undefined}
                  data-has-bridge={hasBridge || undefined}
                  data-clickable={clickable || undefined}
                  data-selected={selected || undefined}
                  data-folded={item.node.folded || undefined}
                  style={{
                    left: item.labelX,
                    top: item.labelY,
                    width: item.labelW,
                  }}
                  onPointerDown={(e) => {
                    lastPointerTypeRef.current = e.pointerType;
                    isPointerPressingRef.current = true;
                    closeTipImmediate();
                  }}
                  onPointerEnter={(e) => {
                    if (e.pointerType === 'touch') return;
                    setHighlight(nodeTarget);
                    openTipFor(nodeTarget);
                  }}
                  onPointerLeave={(e) => {
                    if (e.pointerType === 'touch') return;
                    if (e.relatedTarget instanceof Node && popupRef.current?.contains(e.relatedTarget)) return;
                    setHighlight((curr) => (curr?.kind === 'node' && curr.id === item.node.id ? null : curr));
                    scheduleTipClose();
                  }}
                >
                  {mark && (
                    <span
                      className={cn(styles['node-mark'], isGlyphMark && styles['node-mark-glyph'])}
                      aria-hidden="true"
                    >
                      {mark}
                    </span>
                  )}
                  <span className={cn(styles['node-name'], 'glyph-label is-clipped')}>
                    <bdi>{item.label}</bdi>
                  </span>
                  {showInlineShare && (
                    <span className={cn(styles['node-share'], 'glyph-label')}>
                      {formatFlowShare(item.share)}
                    </span>
                  )}
                </Element>
              );
            })}
          </div>

          {tip?.open && readoutData && tooltipAnchor && (
            <TooltipRoot
              open
              onOpenChange={(nextOpen) => {
                if (!nextOpen) closeTipImmediate();
              }}
            >
              <TooltipContent
                ref={popupRef}
                id={tipPopupId}
                role="tooltip"
                anchor={tooltipAnchor.anchor}
                side={tooltipAnchor.side}
                align={tooltipAnchor.align}
                sideOffset={tooltipAnchor.sideOffset}
                interactive
                className="max-w-[min(300px,calc(100vw-24px))] rounded-lg px-3 py-2"
                onPointerEnter={(e) => {
                  if (e.pointerType === 'touch') return;
                  isPointerInPopupRef.current = true;
                  clearTimers();
                  setHighlight(tip.target);
                }}
                onPointerLeave={(e) => {
                  if (e.pointerType === 'touch') return;
                  isPointerInPopupRef.current = false;
                  if (!tip.isPinned) scheduleTipClose();
                }}
              >
                <TooltipReadout
                  heading={readoutData.heading}
                  rows={readoutData.rows}
                  notes={readoutData.notes}
                />
              </TooltipContent>
            </TooltipRoot>
          )}
        </div>
      </div>
    </ChartContainer>
  );
};

export const InsightsFlowChart = React.memo(InsightsFlowChartView);
export default InsightsFlowChart;
