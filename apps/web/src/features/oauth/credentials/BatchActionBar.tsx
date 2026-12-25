import React from 'react';
import { Button } from '@/shared/components/ui/button';
import { DropdownMenu, DropdownMenuContent, DropdownMenuGroup, DropdownMenuItem, DropdownMenuTrigger } from '@/shared/components/ui/dropdown-menu';
import { DropdownCaret } from '@/shared/components/ui/dropdown-caret';
import {
  CheckCircleOutlined,
  CheckSquareOutlined,
  DisconnectOutlined,
  StopOutlined,
  DeleteOutlined,
  SyncOutlined,
} from '../../../shared/components/icons';
import { useIsPhoneViewport } from '../../../shared/hooks/useIsPhoneViewport';
import { useT } from '../../../shared/i18n';
import { ConfirmAction } from '../../../shared/components/common/ConfirmAction';
import { SelectionBar } from '../../../shared/components/common/SelectionBar';
import { ToolButton } from '../../../shared/components/common/ToolButton';
import styles from './BatchActionBar.module.css';

interface BatchActionBarProps {
  selectedCount: number;
  selectablePageCount: number;
  /** How many of the page's selectable records are already chosen, so the page scope can let go. */
  selectedPageCount: number;
  selectableFilteredCount: number;
  canSelectFiltered: boolean;
  isSelectionReady: boolean;
  onSelectFiltered: () => void;
  isMutating: boolean;
  onSelectPage: (isSelected: boolean) => void;
  onClearSelection: () => void;
  /** Each batch handler settles when its work does, so the bar knows which action is still running. */
  onEnable: () => Promise<unknown> | void;
  onDisable: () => Promise<unknown> | void;
  onRefresh: () => Promise<unknown> | void;
  canRefresh: boolean;
  onReleaseSessionAffinity: () => Promise<unknown> | void;
  canReleaseSessionAffinity: boolean;
  onDelete: () => Promise<unknown> | void;
  hiddenCount?: number;
}

type BatchAction = 'enable' | 'disable' | 'refresh' | 'release-affinity' | 'delete';

/**
 * The OAuth list's selection bar. Desktop and phone share one anatomy - the way out, the count,
 * how to widen the choice, then the actions with delete set apart - and differ only in whether the
 * actions carry their words. Every action is the same quiet weight, so none reads as the page's
 * main task, and only the one that is running shows it.
 */
export const BatchActionBar: React.FC<BatchActionBarProps> = ({
  selectedCount,
  selectablePageCount,
  selectedPageCount,
  selectableFilteredCount,
  canSelectFiltered,
  isSelectionReady,
  onSelectFiltered,
  isMutating,
  onSelectPage,
  onClearSelection,
  onEnable,
  onDisable,
  onRefresh,
  canRefresh,
  onReleaseSessionAffinity,
  canReleaseSessionAffinity,
  onDelete,
  hiddenCount = 0,
}) => {
  const t = useT();
  const isPhone = useIsPhoneViewport();
  // `isMutating` is the workspace's busy flag, shared with uploads and row actions, so the spinner
  // follows the handler this bar started and ends when that handler settles.
  const [runningAction, setRunningAction] = React.useState<BatchAction | null>(null);

  if (selectedCount === 0) {
    return null;
  }

  const deleteDescription = hiddenCount > 0
    ? `${t('af.delete_selected_desc')} ${t('omc.delete_hidden_scope', { hidden: hiddenCount, total: selectedCount })}`
    : t('af.delete_selected_desc');
  const run = (action: BatchAction, handler: () => Promise<unknown> | void) => () => {
    setRunningAction(action);
    return Promise.resolve(handler()).finally(() => {
      setRunningAction((current) => (current === action ? null : current));
    });
  };
  const isScopeDisabled = isMutating || !isSelectionReady;
  // The page scope lets go of exactly what it took: once the whole page is chosen it offers to
  // release it, so a choice spread over several pages can still drop the one on screen.
  const isPageSelected = selectablePageCount > 0 && selectedPageCount >= selectablePageCount;
  const pageScopeLabel = isPageSelected ? t('af.deselect_page') : t('af.select_page');
  const togglePage = () => onSelectPage(!isPageSelected);

  const actions: Array<{ key: BatchAction; icon: React.ReactNode; label: string; onClick: () => void; isDisabled?: boolean }> = [
    { key: 'enable', icon: <CheckCircleOutlined />, label: t('af.batch_enable'), onClick: run('enable', onEnable) },
    { key: 'disable', icon: <StopOutlined />, label: t('af.batch_disable'), onClick: run('disable', onDisable) },
    { key: 'refresh', icon: <SyncOutlined />, label: t('af.batch_refresh'), onClick: run('refresh', onRefresh), isDisabled: !canRefresh },
    {
      key: 'release-affinity',
      icon: <DisconnectOutlined />,
      label: t('orch.release_affinity'),
      onClick: run('release-affinity', onReleaseSessionAffinity),
      isDisabled: !canReleaseSessionAffinity,
    },
  ];
  const isRunning = (action: BatchAction) => isMutating && runningAction === action;
  const deleteButton = isPhone ? (
    <ToolButton size="sm" variant="ghost" danger icon={<DeleteOutlined />} label={t('af.delete_selected')} loading={isRunning('delete')} disabled={isMutating} />
  ) : (
    <Button size="sm" variant="ghost" danger icon={<DeleteOutlined />} loading={isRunning('delete')} disabled={isMutating}>
      {t('af.delete_selected')}
    </Button>
  );

  return (
    <SelectionBar
      className={styles.bar}
      label={t('af.selected_n', { n: selectedCount })}
      summary={t('af.selected_n', { n: selectedCount })}
      note={hiddenCount > 0 ? t('omc.hidden_selection', { n: hiddenCount }) : undefined}
      onClear={onClearSelection}
      clearLabel={t('af.clear_selection')}
      isClearDisabled={isMutating}
      selection={isPhone ? (
        <DropdownMenu>
          <DropdownMenuTrigger
            disabled={isScopeDisabled}
            render={(
              <Button
                size="sm"
                variant="ghost"
                className={styles['scope-menu']}
                icon={<CheckSquareOutlined />}
                aria-label={t('pro.select_all')}
                data-tip={t('pro.select_all')}
                disabled={isScopeDisabled}
              >
                <DropdownCaret />
              </Button>
            )}
          />
          <DropdownMenuContent placement="topLeft">
            <DropdownMenuGroup>
              <DropdownMenuItem disabled={selectablePageCount === 0} onClick={togglePage}>{pageScopeLabel}</DropdownMenuItem>
              <DropdownMenuItem disabled={!canSelectFiltered} onClick={onSelectFiltered}>{t('af.select_filtered', { n: selectableFilteredCount })}</DropdownMenuItem>
            </DropdownMenuGroup>
          </DropdownMenuContent>
        </DropdownMenu>
      ) : (
        <>
          <Button size="sm" variant="link" disabled={isScopeDisabled || selectablePageCount === 0} onClick={togglePage}>
            {pageScopeLabel}
          </Button>
          <Button size="sm" variant="link" disabled={isScopeDisabled || !canSelectFiltered} onClick={onSelectFiltered}>
            {t('af.select_filtered', { n: selectableFilteredCount })}
          </Button>
        </>
      )}
    >
      {actions.map(({ key, icon, label, onClick, isDisabled }) => (isPhone ? (
        <ToolButton key={key} size="sm" variant="ghost" icon={icon} label={label} loading={isRunning(key)} disabled={isMutating || isDisabled} onClick={onClick} />
      ) : (
        <Button key={key} size="sm" variant="ghost" icon={icon} loading={isRunning(key)} disabled={isMutating || isDisabled} onClick={onClick}>
          {label}
        </Button>
      )))}
      <span className="selection-bar-divider" aria-hidden="true" />
      <ConfirmAction
        title={t('af.delete_selected_title')}
        description={deleteDescription}
        confirmLabel={t('common.delete')}
        isDanger
        // The dialog closes on confirm as before; the bar's delete button carries the wait.
        onConfirm={() => { void run('delete', onDelete)(); }}
      >
        {deleteButton}
      </ConfirmAction>
    </SelectionBar>
  );
};
