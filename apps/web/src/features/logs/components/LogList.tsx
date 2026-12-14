import React from 'react';
import { Button } from '@/shared/components/ui/button';
import { useT } from '../../../shared/i18n';
import { LogLinesPlaceholder } from '../../../shared/components/common/ContentPlaceholder';
import { EmptyState } from '../../../shared/components/common/EmptyState';
import './logs.css';

/** Number of matching rows to reveal at a time. */
const RENDER_CHUNK = 300;
/** Distance from the bottom edge that snaps back to live mode (or reveals newer buffered rows). */
const BOTTOM_SNAP_PX = 24;
/** Distance from the top edge that reveals an earlier chunk while scrolling up. */
const TOP_LOAD_PX = 32;

interface HistoryWindow {
  /** Key of the last mounted item; anchors the tail across appends, head trims, and filters. */
  endKey: string;
  /** Maximum number of rows mounted ending at `endKey`. */
  count: number;
}

interface LayoutSnapshot {
  firstKey: string | null;
  endKey: string | null;
  mountedLength: number;
  hasMore: boolean;
  scrollHeight: number;
  scrollTop: number;
  clientHeight: number;
}

function findKeyIndex<T>(
  items: readonly T[],
  itemKey: (item: T, index: number) => string,
  targetKey: string,
  hintIndex: number,
): number {
  if (hintIndex >= 0 && hintIndex < items.length && itemKey(items[hintIndex], hintIndex) === targetKey) {
    return hintIndex;
  }
  for (let index = items.length - 1; index >= 0; index -= 1) {
    if (itemKey(items[index], index) === targetKey) return index;
  }
  return -1;
}

interface LogListProps<T> {
  items: readonly T[];
  itemKey: (item: T, index: number) => string;
  renderItem: (item: T, isOpen: boolean) => React.ReactNode;
  isLoading: boolean;
  emptyText: string;
  /** Rendered above the rows, inside the scroller - a marker such as "records were lost". */
  header?: React.ReactNode;
  /** Long lines wrap inside the list instead of scrolling it sideways. */
  isWrapped?: boolean;
}

/**
 * LogList is the scrolling tail both log sources render into.
 *
 * Live mode follows the newest chunk. While reading history, the mounted window stays
 * anchored to its trailing item key so appends and ring-buffer head trims do not shift
 * what the reader is looking at; only explicit scrolling grows the window.
 */
export function LogList<T>({ items, itemKey, renderItem, isLoading, emptyText, header, isWrapped = false }: LogListProps<T>) {
  const t = useT();
  const [history, setHistory] = React.useState<HistoryWindow | null>(null);
  const [openKeys, setOpenKeys] = React.useState<ReadonlySet<string>>(() => new Set());
  const listRef = React.useRef<HTMLDivElement>(null);
  const lastEndIndexRef = React.useRef(-1);
  const distanceFromEndRef = React.useRef<number | null>(null);
  const lastLayoutRef = React.useRef<LayoutSnapshot | null>(null);
  const prevIsWrappedRef = React.useRef(isWrapped);

  const historyEndIndex = history
    ? findKeyIndex(items, itemKey, history.endKey, lastEndIndexRef.current)
    : -1;
  const isHistoryActive = history !== null && historyEndIndex >= 0;

  const end = isHistoryActive ? historyEndIndex + 1 : items.length;
  const count = isHistoryActive ? history.count : RENDER_CHUNK;
  const offset = Math.max(0, end - count);
  const earlierCount = Math.min(offset, RENDER_CHUNK);
  const laterCount = isHistoryActive ? Math.min(items.length - end, RENDER_CHUNK) : 0;
  const mounted = items.slice(offset, end);
  const firstKey = mounted.length > 0 ? itemKey(mounted[0], offset) : null;
  const endKey = mounted.length > 0 ? itemKey(mounted[mounted.length - 1], end - 1) : null;
  const hasHeader = Boolean(header);

  const snapshotLayout = (node: HTMLDivElement) => {
    if (node.clientHeight <= 0) return;
    lastLayoutRef.current = {
      firstKey,
      endKey,
      mountedLength: mounted.length,
      hasMore: earlierCount > 0,
      scrollHeight: node.scrollHeight,
      scrollTop: node.scrollTop,
      clientHeight: node.clientHeight,
    };
  };

  const enterHistory = () => {
    if (endKey === null) return;
    setHistory({ endKey, count: Math.max(mounted.length, RENDER_CHUNK) });
  };

  const showEarlier = () => {
    const node = listRef.current;
    if (!node || endKey === null || earlierCount === 0) return;
    // Wrapped and expanded rows have variable heights. Measure the change before paint.
    distanceFromEndRef.current = node.scrollHeight - node.scrollTop;
    setHistory({ endKey, count: mounted.length + earlierCount });
  };

  const showLater = () => {
    if (laterCount === 0) return;
    const nextEnd = end + laterCount;
    setHistory({
      endKey: itemKey(items[nextEnd - 1], nextEnd - 1),
      count: mounted.length + laterCount,
    });
  };

  React.useLayoutEffect(() => {
    const node = listRef.current;
    const prevLayout = lastLayoutRef.current;
    const isWrapChanged = prevIsWrappedRef.current !== isWrapped;
    prevIsWrappedRef.current = isWrapped;
    lastEndIndexRef.current = historyEndIndex;

    if (!node) {
      distanceFromEndRef.current = null;
      return;
    }

    if (history && !isHistoryActive) {
      // The anchored row disappeared (filtered out, cleared, or evicted from the buffer).
      setHistory(null);
      node.scrollTop = node.scrollHeight;
    } else if (!isHistoryActive) {
      node.scrollTop = node.scrollHeight;
    } else if (node.clientHeight > 0 && node.scrollHeight <= node.clientHeight) {
      // Filtering can remove the scrollbar without firing a scroll event.
      setHistory(null);
    } else if (distanceFromEndRef.current !== null) {
      node.scrollTop = Math.max(0, node.scrollHeight - distanceFromEndRef.current);
    } else if (isWrapChanged && prevLayout && node.clientHeight > 0) {
      const prevMaxScroll = prevLayout.scrollHeight - prevLayout.clientHeight;
      const nextMaxScroll = node.scrollHeight - node.clientHeight;
      if (prevMaxScroll > 0 && nextMaxScroll > 0) {
        const ratio = prevLayout.scrollTop / prevMaxScroll;
        const maxSafe = Math.max(0, nextMaxScroll - BOTTOM_SNAP_PX);
        const minSafe = earlierCount > 0 ? Math.min(TOP_LOAD_PX + 1, maxSafe) : 0;
        node.scrollTop = Math.min(maxSafe, Math.max(minSafe, Math.round(ratio * nextMaxScroll)));
      }
    } else if (
      offset === 0
      && prevLayout
      && prevLayout.endKey !== null
      && prevLayout.endKey === endKey
      && ((prevLayout.firstKey !== firstKey && mounted.length < prevLayout.mountedLength)
        || (prevLayout.hasMore && earlierCount === 0))
    ) {
      // Oldest mounted rows (or the "show more" button) disappeared from the head; keep the reader anchored.
      const prevDistanceFromEnd = prevLayout.scrollHeight - prevLayout.scrollTop;
      node.scrollTop = Math.max(0, node.scrollHeight - prevDistanceFromEnd);
    }

    distanceFromEndRef.current = null;
    snapshotLayout(node);
  }, [history, isHistoryActive, historyEndIndex, firstKey, endKey, mounted.length, offset, earlierCount, isLoading, isWrapped, hasHeader]);

  // Keep the measured scrollHeight fresh after expanding or collapsing rows without moving scrollTop.
  React.useLayoutEffect(() => {
    const node = listRef.current;
    if (node) snapshotLayout(node);
  }, [openKeys]);

  const toggle = (key: string) => {
    setOpenKeys((previous) => {
      const next = new Set(previous);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  };

  return (
    <>
      <div
        className={`log-list${isWrapped ? ' is-wrapped' : ''}`}
        ref={listRef}
        onScroll={(event) => {
          const node = event.currentTarget;
          snapshotLayout(node);
          if (node.scrollHeight - node.scrollTop - node.clientHeight < BOTTOM_SNAP_PX) {
            if (laterCount > 0) showLater();
            else setHistory(null);
          } else if (earlierCount > 0 && node.scrollTop <= TOP_LOAD_PX) {
            showEarlier();
          } else if (!isHistoryActive) {
            enterHistory();
          }
        }}
      >
        {header}
        {isLoading ? (
          <LogLinesPlaceholder rows={8} className="log-state" />
        ) : mounted.length === 0 ? (
          <EmptyState size="compact" title={emptyText} />
        ) : (
          <>
            {earlierCount > 0 && (
              <button type="button" className="log-more" onClick={showEarlier}>
                {t('logs.show_more', { n: earlierCount })}
              </button>
            )}
            {mounted.map((item, index) => {
              const key = itemKey(item, offset + index);
              const isOpen = openKeys.has(key);
              return (
                <div
                  key={key}
                  className={`log-row${isOpen ? ' is-open' : ''}`}
                  role="button"
                  tabIndex={0}
                  aria-expanded={isOpen}
                  onClick={() => toggle(key)}
                  onKeyDown={(event) => {
                    if (event.key === 'Enter' || event.key === ' ') {
                      event.preventDefault();
                      toggle(key);
                    }
                  }}
                >
                  {renderItem(item, isOpen)}
                </div>
              );
            })}
          </>
        )}
      </div>
      {isHistoryActive && items.length > 0 && (
        <Button className="logs-jump" size="sm" onClick={() => setHistory(null)}>
          {t('logs.jump_latest')}
        </Button>
      )}
    </>
  );
}
