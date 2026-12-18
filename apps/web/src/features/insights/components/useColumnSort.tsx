import React from 'react';
import type { ColumnDef, ColumnsType } from '@/shared/components/common/DataTable';
import { ArrowDownOutlined, ArrowUpDownOutlined, ArrowUpOutlined } from '../../../shared/components/icons';
import { useT } from '../../../shared/i18n';
import styles from '../insights.module.css';

export type SortOrder = 'ascending' | 'descending';
export type SortValue = number | string | null;

export interface SortableColumn<T> extends ColumnDef<T> {
  /** A column with a value sorts by it; a missing value sorts last either way. */
  sortValue?: (record: T) => SortValue;
  /** Direction on first click when this column is not active; defaults to descending. */
  defaultOrder?: SortOrder;
}

export interface ColumnSortOptions {
  /** Keeps the table anchored to an active sort column from initial render. */
  defaultSort?: { key: React.Key; order: SortOrder };
}

type Sort = { key: React.Key; order: SortOrder } | null;
type SortAnnouncement = { kind: 'sorted'; column: string; order: SortOrder } | { kind: 'reset' } | null;

const TEXT_COLLATOR = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });

function compareSortValues(a: SortValue, b: SortValue): number {
  if (typeof a === 'number' && typeof b === 'number') return a - b;
  return TEXT_COLLATOR.compare(String(a), String(b));
}

function columnLabel<T>(column: SortableColumn<T>): string {
  const title = typeof column.title === 'function' ? column.title({}) : column.title;
  return typeof title === 'string' || typeof title === 'number' ? String(title) : String(column.key ?? '');
}

/**
 * Sortable headers for an Insights table. Each sortable header renders a `<button type="button">`
 * inside its `<th scope="col">`, sets `aria-sort` exclusively on the active `<th>`, compares text
 * with `Intl.Collator` and numbers numerically, and exposes a screen-reader status announcement.
 */
export interface ColumnSort<T> {
  columns: ColumnsType<T>;
  data: readonly T[];
  /** The column in force, for a surface without headers to click (a phone's rows). */
  sortKey: React.Key | null;
  /** The direction in force; defaults to descending when no explicit column sort is active. */
  sortOrder: SortOrder;
  /** Orders by a column, using its default direction or the requested direction. */
  sortBy: (key: React.Key, order?: SortOrder) => void;
  /** Screen-reader live announcement updated after user-triggered sort changes. */
  statusText: string;
}

export function useColumnSort<T>(
  columns: readonly SortableColumn<T>[],
  data: readonly T[],
  options?: ColumnSortOptions,
): ColumnSort<T> {
  const t = useT();
  const defaultSort = options?.defaultSort ?? null;
  const [sort, setSort] = React.useState<Sort>(() => defaultSort);
  const [announcement, setAnnouncement] = React.useState<SortAnnouncement>(null);
  const active = sort ? columns.find((column) => column.key === sort.key && column.sortValue) : undefined;

  const sorted = React.useMemo(() => {
    if (!sort || !active?.sortValue) return data;
    const pick = active.sortValue;
    const sign = sort.order === 'ascending' ? 1 : -1;
    return [...data].sort((left, right) => {
      const a = pick(left);
      const b = pick(right);
      if (a === null || b === null) return a === b ? 0 : a === null ? 1 : -1;
      return compareSortValues(a, b) * sign;
    });
  }, [active, data, sort]);

  const applySort = React.useCallback((column: SortableColumn<T>, next: Sort) => {
    setSort(next);
    if (next) {
      setAnnouncement({ kind: 'sorted', column: columnLabel(column), order: next.order });
    } else {
      setAnnouncement({ kind: 'reset' });
    }
  }, []);

  const sortableLabel = t('insights.sort_sortable');
  const headed = columns.map((column): ColumnDef<T> => {
    const { sortValue, defaultOrder, ...base } = column;
    if (!sortValue || column.key === undefined) return base;
    const initialOrder: SortOrder = defaultOrder ?? 'descending';
    const oppositeOrder: SortOrder = initialOrder === 'descending' ? 'ascending' : 'descending';
    const order = sort?.key === column.key ? sort.order : undefined;
    const next = () => {
      if (order === undefined) {
        applySort(column, { key: column.key!, order: initialOrder });
      } else if (defaultSort) {
        applySort(column, { key: column.key!, order: order === 'descending' ? 'ascending' : 'descending' });
      } else if (order === initialOrder) {
        applySort(column, { key: column.key!, order: oppositeOrder });
      } else {
        applySort(column, null);
      }
    };
    return {
      ...base,
      sortOrder: order,
      title: (
        <button
          type="button"
          className={styles['sort-head']}
          aria-description={sortableLabel}
          onClick={next}
        >
          <span className="glyph-label">{typeof base.title === 'function' ? base.title({}) : base.title}</span>
          {order === 'descending' ? (
            <ArrowDownOutlined aria-hidden="true" />
          ) : order === 'ascending' ? (
            <ArrowUpOutlined aria-hidden="true" />
          ) : (
            <ArrowUpDownOutlined className={styles['sort-idle']} aria-hidden="true" />
          )}
        </button>
      ),
    };
  });

  const sortBy = React.useCallback((key: React.Key, order?: SortOrder) => {
    const target = columns.find((column) => column.key === key && column.sortValue);
    const resolvedOrder = order ?? target?.defaultOrder ?? 'descending';
    setSort({ key, order: resolvedOrder });
    if (target) {
      setAnnouncement({ kind: 'sorted', column: columnLabel(target), order: resolvedOrder });
    }
  }, [columns]);

  const statusText = announcement === null
    ? ''
    : announcement.kind === 'reset'
      ? t('insights.sort_status_reset')
      : t(announcement.order === 'ascending' ? 'insights.sort_status_asc' : 'insights.sort_status_desc', { column: announcement.column });

  return {
    columns: headed,
    data: sorted,
    sortKey: active ? sort!.key : null,
    sortOrder: active ? sort!.order : (defaultSort?.order ?? 'descending'),
    sortBy,
    statusText,
  };
}
