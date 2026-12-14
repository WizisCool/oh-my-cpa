import React from 'react';
import { Button } from '@/shared/components/ui/button';
import { useT } from '../../../shared/i18n';
import { LogLinesPlaceholder } from '../../../shared/components/common/ContentPlaceholder';
import { EmptyState } from '../../../shared/components/common/EmptyState';
import './logs.css';

/** Number of matching rows to reveal at a time. */
const RENDER_CHUNK = 300;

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
 * Live mode follows the newest chunk. While reading history, only an explicit
 * request for older lines grows the list. New arrivals stay in the buffer.
 */
export function LogList<T>({ items, itemKey, renderItem, isLoading, emptyText, header, isWrapped = false }: LogListProps<T>) {
  const t = useT();
  const [history, setHistory] = React.useState<{ end: number; count: number } | null>(null);
  const [openKeys, setOpenKeys] = React.useState<ReadonlySet<string>>(() => new Set());
  const listRef = React.useRef<HTMLDivElement>(null);
  const distanceFromEnd = React.useRef<number | null>(null);

  const end = history ? Math.min(history.end, items.length) : items.length;
  const count = history?.count ?? RENDER_CHUNK;
  const offset = Math.max(0, end - count);
  const earlierCount = Math.min(offset, RENDER_CHUNK);
  const mounted = items.slice(offset, end);

  const showEarlier = () => {
    const node = listRef.current;
    if (!node) return;
    // Wrapped and expanded rows have variable heights. Measure the change before paint.
    distanceFromEnd.current = node.scrollHeight - node.scrollTop;
    setHistory({ end, count: count + earlierCount });
  };

  React.useLayoutEffect(() => {
    const node = listRef.current;
    if (!node) return;
    if (!history) {
      node.scrollTop = node.scrollHeight;
    } else if (node.scrollHeight <= node.clientHeight) {
      // Filtering can remove the scrollbar without firing a scroll event.
      setHistory(null);
    } else if (distanceFromEnd.current !== null) {
      node.scrollTop = node.scrollHeight - distanceFromEnd.current;
    }
    distanceFromEnd.current = null;
  });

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
          if (node.scrollHeight - node.scrollTop - node.clientHeight < 24) setHistory(null);
          else if (earlierCount > 0 && node.scrollTop <= 32) showEarlier();
          else if (!history) setHistory({ end, count });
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
      {history && items.length > 0 && (
        <Button className="logs-jump" size="sm" onClick={() => setHistory(null)}>
          {t('logs.jump_latest')}
        </Button>
      )}
    </>
  );
}
