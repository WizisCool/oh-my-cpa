import React from 'react';

import { useT } from '../../../shared/i18n';
import {
  REQUEST_COLUMNS,
  requestColumnAlignClass,
  type RequestColumnDefinition,
  type RequestColumnGrip,
  type RequestColumnId,
  type RequestResizeEdge,
  type RequestColumnWidths,
} from './requestColumns';
import './RequestList.css';

interface RequestStreamHeaderProps {
  columns?: readonly RequestColumnDefinition[];
  colWidths: RequestColumnWidths;
  /** Which edge of each column carries its grip (`resolveResizeEdges`); a column without one has none. */
  resizeEdges: ReadonlyMap<RequestColumnId, RequestResizeEdge>;
  /** Effective width and reachable bounds per grip (`requestColumnGrip`), matching pointer and keyboard resizing. */
  resizeGrips?: ReadonlyMap<RequestColumnId, RequestColumnGrip>;
  handleResizeStart: (colId: RequestColumnId, event: React.PointerEvent<HTMLSpanElement>) => void;
  handleResetColumn: (colId: RequestColumnId) => void;
  handleResizeKeyDown: (colId: RequestColumnId, event: React.KeyboardEvent) => void;
  /** Whether a choice is under way, which is when the list has a selection column. */
  isSelecting: boolean;
  /** How the loaded rows stand against the selection. */
  selectionState: 'none' | 'some' | 'all';
  onToggleAll: (isSelected: boolean) => void;
}

/**
 * The request list's column header row and its resize grips.
 *
 * The header is a sibling of the rows rather than part of them: the list scrolls
 * and the header must not, so the two are independent grids that agree only
 * because they read the same width map.
 * The gripper is what makes a column's width the operator's decision, and every
 * one of them is operable from the keyboard as well as by pointer.
 */
export const RequestStreamHeader = React.memo(function RequestStreamHeader({
  columns = REQUEST_COLUMNS,
  colWidths,
  resizeEdges,
  resizeGrips,
  handleResizeStart,
  handleResetColumn,
  handleResizeKeyDown,
  isSelecting,
  selectionState,
  onToggleAll,
}: RequestStreamHeaderProps) {
  const t = useT();
  // `indeterminate` is a property with no attribute, so it is set on the element.
  const selectAllRef = React.useRef<HTMLInputElement>(null);
  React.useEffect(() => {
    if (selectAllRef.current) selectAllRef.current.indeterminate = selectionState === 'some';
  }, [selectionState, isSelecting]);

  return (

          <div className="request-table-header">
            <label className="req-th req-select req-th-select select-reveal" data-hidden={isSelecting ? undefined : ''}>
              <input
                ref={selectAllRef}
                type="checkbox"
                className="req-select-box"
                checked={selectionState === 'all'}
                aria-label={t('events.select_all')}
                // A partial selection completes rather than clears: the rows already
                // ticked are the ones the operator chose, and losing them to one click
                // on the header would undo their work.
                onChange={() => onToggleAll(selectionState !== 'all')}
              />
            </label>
            {columns.map((col) => {
              const edge = resizeEdges.get(col.id);
              const grip = resizeGrips?.get(col.id);
              const columnLabel = t(col.labelKey);
              return (
              <div
                key={col.id}
                className={`req-th req-th-${col.id} ${requestColumnAlignClass(col.id)}`}
              >
                <span className="req-th-label">{columnLabel}</span>
                {edge && (
                  <span
                    className={`req-col-resizer is-edge-${edge}`}
                    role="separator"
                    aria-orientation="vertical"
                    aria-label={t('events.col_resizer', { column: columnLabel })}
                    aria-valuenow={grip?.rendered ?? colWidths[col.id] ?? col.defaultWidth}
                    aria-valuemin={grip?.renderedMin ?? col.minWidth}
                    aria-valuemax={grip?.renderedMax ?? col.maxWidth}
                    tabIndex={0}
                    onPointerDown={(e) => handleResizeStart(col.id, e)}
                    onDoubleClick={() => handleResetColumn(col.id)}
                    onKeyDown={(e) => handleResizeKeyDown(col.id, e)}
                  />
                )}
              </div>
              );
            })}
            <span className="req-th req-th-chevron" />
          </div>
  );
});
