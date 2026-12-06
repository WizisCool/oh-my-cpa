import React from 'react';
import type { ColumnDef, ColumnsType } from '@/shared/components/common/DataTable';
import { ArrowDownOutlined, ArrowUpOutlined } from '../../../shared/components/icons';
import styles from '../insights.module.css';

export interface SortableColumn<T> extends ColumnDef<T> {
  /** A column with a value sorts by it; a missing value sorts last either way. */
  sortValue?: (record: T) => number | null;
}

export type SortOrder = 'ascending' | 'descending';

type Sort = { key: React.Key; order: SortOrder } | null;

/**
 * Sortable headers for an Insights table. The header text becomes a button that orders the rows
 * by the column - largest first, then smallest, then back to the page's ranking - and only the
 * column in force carries `aria-sort`.
 */
export interface ColumnSort<T> {
  columns: ColumnsType<T>;
  data: readonly T[];
  /** The column in force, for a surface without headers to click (a phone's rows). */
  sortKey: React.Key | null;
  /** The direction in force; defaults to descending when no explicit column sort is active. */
  sortOrder: SortOrder;
  /** Orders by a column, largest first by default, or in the requested direction. */
  sortBy: (key: React.Key, order?: SortOrder) => void;
}

export function useColumnSort<T>(columns: readonly SortableColumn<T>[], data: readonly T[]): ColumnSort<T> {
  const [sort, setSort] = React.useState<Sort>(null);
  const active = sort ? columns.find((column) => column.key === sort.key && column.sortValue) : undefined;
  const sorted = React.useMemo(() => {
    if (!sort || !active?.sortValue) return data;
    const pick = active.sortValue;
    const sign = sort.order === 'ascending' ? 1 : -1;
    return [...data].sort((left, right) => {
      const a = pick(left);
      const b = pick(right);
      if (a === null || b === null) return a === b ? 0 : a === null ? 1 : -1;
      return (a - b) * sign;
    });
  }, [active, data, sort]);
  const headed = columns.map(({ sortValue, ...column }): ColumnDef<T> => {
    if (!sortValue || column.key === undefined) return column;
    const order = sort?.key === column.key ? sort.order : undefined;
    const next = () => setSort(order === undefined
      ? { key: column.key!, order: 'descending' }
      : order === 'descending' ? { key: column.key!, order: 'ascending' } : null);
    return {
      ...column,
      sortOrder: order,
      title: (
        <button type="button" className={styles['sort-head']} onClick={next}>
          <span className="glyph-label">{typeof column.title === 'function' ? column.title({}) : column.title}</span>
          {order === 'descending' && <ArrowDownOutlined aria-hidden="true" />}
          {order === 'ascending' && <ArrowUpOutlined aria-hidden="true" />}
        </button>
      ),
    };
  });
  const sortBy = React.useCallback((key: React.Key, order: SortOrder = 'descending') => setSort({ key, order }), []);
  return { columns: headed, data: sorted, sortKey: active ? sort!.key : null, sortOrder: active ? sort!.order : 'descending', sortBy };
}
