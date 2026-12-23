import React from 'react';

interface Placement {
  top: number;
  height: number;
}

interface HighlightState {
  key: string | null;
  /** Selection key whose scroll-into-view reveal actually executed (tracks StrictMode cancels separately). */
  revealedKey: string | null;
  /** True once at least one reveal callback has executed so StrictMode cleanup keeps first reveal instant. */
  hasCompletedReveal: boolean;
  layoutKey: string | null;
  placement: Placement | null;
}

/** A page row, or a mark standing in for one (a folded group's icon on the collapsed rail). */
function findRow(frame: HTMLElement, key: string): HTMLElement | null {
  const escaped = CSS.escape(key);
  return frame.querySelector<HTMLElement>(`[data-route-path="${escaped}"], [data-highlight-key="${escaped}"]`);
}

function measureRow(frame: HTMLElement, key: string): Placement | null {
  const row = findRow(frame, key);
  if (!row) return null;
  const frameBox = frame.getBoundingClientRect();
  const box = row.getBoundingClientRect();
  if (box.height === 0) return null;
  return { top: box.top - frameBox.top, height: box.height };
}

/**
 * Keeps an externally selected or freshly revealed row inside the rail's scroll viewport. The
 * viewport glides there, so the eye can follow the list to the row rather than find it moved.
 */
function revealRowIfClipped(frame: HTMLElement, key: string, isFirstPlacement: boolean) {
  const viewport = frame.parentElement;
  if (!viewport || viewport.clientHeight === 0 || viewport.scrollHeight <= viewport.clientHeight) return;
  const row = findRow(frame, key);
  if (!row) return;
  const viewBox = viewport.getBoundingClientRect();
  const box = row.getBoundingClientRect();
  if (box.height === 0) return;
  // Clear of the viewport's edge fade, so the row lands fully legible.
  const edgeGap = 20;
  let top: number | null = null;
  if (box.top < viewBox.top + edgeGap) {
    top = Math.max(0, viewport.scrollTop - (viewBox.top + edgeGap - box.top));
  } else if (box.bottom > viewBox.bottom - edgeGap) {
    top = viewport.scrollTop + box.bottom - (viewBox.bottom - edgeGap);
  }
  if (top === null) return;
  // The rail's first frame opens already showing the current page: a glide on load is motion the
  // reader did not cause and would only watch.
  const isReduced = document.documentElement.dataset.reducedMotion === 'true';
  viewport.scrollTo({ top, behavior: isReduced || isFirstPlacement ? 'auto' : 'smooth' });
}

function samePlacement(a: Placement | null, b: Placement | null): boolean {
  return a !== null && b !== null && Math.abs(a.top - b.top) < 0.5 && Math.abs(a.height - b.height) < 0.5;
}

function applyPlacement(layer: HTMLElement, placement: Placement) {
  layer.style.transform = `translate3d(0, ${placement.top}px, 0)`;
  const nextHeight = `${placement.height}px`;
  if (layer.style.height !== nextHeight) {
    layer.style.height = nextHeight;
  }
}

/** Moves a layer without letting its transition play: the move is a reflow, not a selection. */
function snap(layer: HTMLElement, placement: Placement, opacity: '0' | '1') {
  layer.style.transition = 'none';
  applyPlacement(layer, placement);
  layer.style.opacity = opacity;
  void layer.offsetWidth;
  layer.style.transition = '';
}

/**
 * The selected navigation row's wash, drawn as a layer under the menu so it can travel.
 *
 * It is one mark for the whole rail: wherever the next page is, in this group or past another's
 * caption, the wash glides there on the selection thumb's spring (`--motion-glide`), and a second
 * choice made on the way turns it from where it is. It differs from `useSelectionThumb` in what a
 * rail needs: rows nested in folding groups, a scroll that follows the selection, and a transition
 * of transform and opacity only, so a heavy page mounting never stutters the glide.
 *
 * Layout changes - collapsing the rail, a plugin page appearing, the sheet opening - move the
 * wash with no transition, since the selection itself did not change. A reorder can move the
 * selected row without resizing anything, so `layoutKey` names the rail's order for that case.
 */
export function NavSelectionHighlight({ selectedKey, layoutKey, hidden = false, children }: {
  selectedKey: string;
  layoutKey: string;
  hidden?: boolean;
  children: React.ReactNode;
}) {
  const frameRef = React.useRef<HTMLDivElement | null>(null);
  const layerRef = React.useRef<HTMLSpanElement | null>(null);
  const stateRef = React.useRef<HighlightState>({
    key: null,
    revealedKey: null,
    hasCompletedReveal: false,
    layoutKey: null,
    placement: null,
  });
  // Read by the resize observer, so it holds only the latest committed selection.
  const selectionRef = React.useRef({ selectedKey, layoutKey });

  React.useLayoutEffect(() => {
    selectionRef.current = { selectedKey, layoutKey };
    const frame = frameRef.current;
    const layer = layerRef.current;
    if (!frame || !layer) return;
    const state = stateRef.current;
    // Only a new selection, or its row appearing (the rail's first frame, its group opening), brings
    // the row into view. Defer scrolling to post-paint rAF so reading viewport geometry never forces
    // a synchronous full-document Blink layout while a newly activated route view is committing.
    let revealFrameId: number | undefined;
    const cancelPendingReveal = () => {
      if (revealFrameId !== undefined && typeof cancelAnimationFrame === 'function') {
        cancelAnimationFrame(revealFrameId);
      }
    };
    if (state.revealedKey !== selectedKey) {
      const isFirstPlacement = !state.hasCompletedReveal;
      if (typeof requestAnimationFrame === 'function') {
        revealFrameId = requestAnimationFrame(() => {
          revealRowIfClipped(frame, selectedKey, isFirstPlacement);
          state.revealedKey = selectedKey;
          state.hasCompletedReveal = true;
        });
      } else {
        revealRowIfClipped(frame, selectedKey, isFirstPlacement);
        state.revealedKey = selectedKey;
        state.hasCompletedReveal = true;
      }
    }
    const placement = measureRow(frame, selectedKey);

    if (!placement) {
      // The selected page is hidden, folded away, in another column or inside a closed sheet:
      // nothing to mark here, so the wash fades where it stood rather than blinking out.
      layer.style.opacity = '0';
      state.placement = null;
      state.key = null;
      state.revealedKey = null;
      state.layoutKey = layoutKey;
      return cancelPendingReveal;
    }

    if (state.placement === null) {
      // A wash arriving from nowhere - the rail's first frame, or the current page's group opening
      // again - fades in on its row instead of appearing.
      snap(layer, placement, '0');
      layer.style.opacity = '1';
    } else if (state.key === selectedKey || state.layoutKey !== layoutKey) {
      snap(layer, placement, '1');
    } else {
      applyPlacement(layer, placement);
    }
    state.placement = placement;
    state.key = selectedKey;
    state.layoutKey = layoutKey;
    return cancelPendingReveal;
  }, [selectedKey, layoutKey]);

  React.useEffect(() => {
    const frame = frameRef.current;
    if (!frame || typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(() => {
      const state = stateRef.current;
      const layer = layerRef.current;
      if (!layer) return;
      const placement = measureRow(frame, selectionRef.current.selectedKey);
      if (!placement) {
        if (state.placement !== null) {
          layer.style.opacity = '0';
          state.placement = null;
        }
        return;
      }
      if (samePlacement(placement, state.placement)) return;
      snap(layer, placement, '1');
      state.placement = placement;
      state.key = selectionRef.current.selectedKey;
      state.layoutKey = selectionRef.current.layoutKey;
    });
    observer.observe(frame);
    const menu = frame.querySelector('.app-menu');
    if (menu) observer.observe(menu);
    return () => observer.disconnect();
  }, []);

  return (
    <div ref={frameRef} className="app-menu-frame" hidden={hidden}>
      <span ref={layerRef} className="app-menu-highlight" aria-hidden="true" />
      {children}
    </div>
  );
}
