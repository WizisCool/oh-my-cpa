import React from 'react';
import { cn } from '@/shared/lib/utils';
import styles from './OverlayScrollArea.module.css';

/** How long the thumb stays after the last scroll event before it fades. */
const SCROLL_IDLE_MS = 800;
/**
 * How recent a wheel, touch or key must be for a scroll to count as the hand's. A scroll the page
 * makes itself - bringing the current entry into view - moves the content without raising the thumb.
 */
const SCROLL_INTENT_MS = 1000;
const MIN_THUMB_PX = 24;

interface OverlayScrollAreaProps {
  className?: string;
  viewportClassName?: string;
  children: React.ReactNode;
}

interface ThumbGeometry {
  trackHeight: number;
  thumbHeight: number;
  scrollRange: number;
}

function readGeometry(viewport: HTMLElement, track: HTMLElement): ThumbGeometry | null {
  const scrollRange = viewport.scrollHeight - viewport.clientHeight;
  if (scrollRange <= 1) return null;
  const trackHeight = track.clientHeight;
  const thumbHeight = Math.max(MIN_THUMB_PX, Math.round((viewport.clientHeight / viewport.scrollHeight) * trackHeight));
  return { trackHeight, thumbHeight, scrollRange };
}

/**
 * A vertically scrolling region with an overlay thumb.
 *
 * Scrolling itself stays native - wheel, touch, keyboard and `scrollIntoView` all act on a
 * real scroll container - and only the indicator is drawn here. The thumb is positioned by
 * direct style writes inside an animation frame: routing each scroll event through React
 * state would re-render the whole navigation on every frame of a fling. The edges fade by the
 * scroll position alone (`.scroll-fade-y`), so content never ends at a hard cut.
 */
export function OverlayScrollArea({ className, viewportClassName, children }: OverlayScrollAreaProps) {
  const rootRef = React.useRef<HTMLDivElement | null>(null);
  const viewportRef = React.useRef<HTMLDivElement | null>(null);
  const trackRef = React.useRef<HTMLDivElement | null>(null);
  const thumbRef = React.useRef<HTMLDivElement | null>(null);

  React.useEffect(() => {
    const root = rootRef.current;
    const viewport = viewportRef.current;
    const track = trackRef.current;
    const thumb = thumbRef.current;
    if (!root || !viewport || !track || !thumb) return;

    let frame = 0;
    let idleTimer = 0;
    let intentAt = -Infinity;
    // A scroll the hand started stays the hand's until it goes idle, so a touch fling's momentum,
    // which outlasts the last touch, keeps its thumb.
    let isUserScrolling = false;
    const markIntent = () => {
      intentAt = performance.now();
    };

    const draw = () => {
      frame = 0;
      // The track has no height while hidden, so it is revealed before it is measured.
      track.hidden = viewport.scrollHeight - viewport.clientHeight <= 1;
      const geometry = readGeometry(viewport, track);
      if (!geometry) return;
      const travel = geometry.trackHeight - geometry.thumbHeight;
      const offset = Math.round((viewport.scrollTop / geometry.scrollRange) * travel);
      thumb.style.height = `${geometry.thumbHeight}px`;
      thumb.style.transform = `translateY(${offset}px)`;
    };
    const scheduleDraw = () => {
      if (frame === 0) frame = requestAnimationFrame(draw);
    };
    const handleScroll = () => {
      scheduleDraw();
      if (!isUserScrolling && performance.now() - intentAt > SCROLL_INTENT_MS) return;
      isUserScrolling = true;
      root.dataset.scrolling = '';
      window.clearTimeout(idleTimer);
      idleTimer = window.setTimeout(() => {
        isUserScrolling = false;
        delete root.dataset.scrolling;
      }, SCROLL_IDLE_MS);
    };

    const handleThumbPointerDown = (event: PointerEvent) => {
      if (event.button !== 0) return;
      const geometry = readGeometry(viewport, track);
      if (!geometry) return;
      event.preventDefault();
      event.stopPropagation();
      const startY = event.clientY;
      const startScrollTop = viewport.scrollTop;
      const scrollPerPixel = geometry.scrollRange / Math.max(1, geometry.trackHeight - geometry.thumbHeight);
      markIntent();
      thumb.setPointerCapture(event.pointerId);
      root.dataset.dragging = '';
      const handleMove = (move: PointerEvent) => {
        markIntent();
        viewport.scrollTop = startScrollTop + (move.clientY - startY) * scrollPerPixel;
      };
      const handleRelease = () => {
        delete root.dataset.dragging;
        thumb.removeEventListener('pointermove', handleMove);
        thumb.removeEventListener('pointerup', handleRelease);
        thumb.removeEventListener('pointercancel', handleRelease);
      };
      thumb.addEventListener('pointermove', handleMove);
      thumb.addEventListener('pointerup', handleRelease);
      thumb.addEventListener('pointercancel', handleRelease);
    };
    // A press on the bare track pages toward it, as a native scrollbar does.
    const handleTrackPointerDown = (event: PointerEvent) => {
      if (event.button !== 0 || event.target !== track) return;
      markIntent();
      const isAboveThumb = event.clientY < thumb.getBoundingClientRect().top;
      const isReduced = document.documentElement.dataset.reducedMotion === 'true';
      viewport.scrollBy({ top: (isAboveThumb ? -1 : 1) * viewport.clientHeight * 0.9, behavior: isReduced ? 'auto' : 'smooth' });
    };

    const observer = new ResizeObserver(scheduleDraw);
    observer.observe(viewport);
    for (const child of viewport.children) observer.observe(child);
    viewport.addEventListener('scroll', handleScroll, { passive: true });
    for (const type of ['wheel', 'touchmove', 'keydown'] as const) viewport.addEventListener(type, markIntent, { passive: true });
    thumb.addEventListener('pointerdown', handleThumbPointerDown);
    track.addEventListener('pointerdown', handleTrackPointerDown);
    scheduleDraw();

    return () => {
      observer.disconnect();
      viewport.removeEventListener('scroll', handleScroll);
      for (const type of ['wheel', 'touchmove', 'keydown'] as const) viewport.removeEventListener(type, markIntent);
      thumb.removeEventListener('pointerdown', handleThumbPointerDown);
      track.removeEventListener('pointerdown', handleTrackPointerDown);
      if (frame !== 0) cancelAnimationFrame(frame);
      window.clearTimeout(idleTimer);
      delete root.dataset.scrolling;
      delete root.dataset.dragging;
    };
  }, []);

  return (
    <div ref={rootRef} className={cn(styles['root'], className)}>
      <div ref={viewportRef} className={cn(styles['viewport'], 'scroll-fade-y', viewportClassName)}>{children}</div>
      <div ref={trackRef} className={styles['track']} aria-hidden="true" hidden>
        <div ref={thumbRef} className={styles['thumb']} />
      </div>
    </div>
  );
}
