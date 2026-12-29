import React from 'react';
import { cn } from '@/shared/lib/utils';
import { Button } from '@/shared/components/ui/button';
import { useQuery } from '@tanstack/react-query';

import { api } from '../../../shared/api/client';
import { useT } from '../../../shared/i18n';
import { useNavLayout } from '../../../shared/hooks/useNavLayout';
import { isHideableNavKey, navEntryLabel, type NavDropSide, type NavGroup } from '../../../shared/types/sidebarNav';
import { DownOutlined, UpOutlined } from '../../../shared/components/icons';
import { ReorderHandle, RowReorder, useReorderList, useReorderRow } from '../../../shared/components/common/RowReorder';
import { collectPluginPages } from '../../plugins/components/pluginPages';
import { buildNavGroups } from '../../../shared/components/common/navigation';
import { SectionHeading } from '../../../shared/components/common/SectionHeading';
import { SettingRow } from '../../../shared/components/common/SettingRow';
import { Switch } from '../../../shared/components/common/Switch';
import { Tooltip } from '../../../shared/components/common/Tooltip';
import { AppModal } from '../../../shared/components/common/AppModal';
import { DialogSettingRow } from './DialogSettingRow';
import styles from './SidebarEntriesRow.module.css';

/**
 * The sidebar's own layout - which entries it shows, and in what order. The page holds one row that says
 * how many entries are out of it; the list of them all is a dialog, since it is longer than any other
 * setting and is arranged once.
 *
 * The dialog lists the sidebar's own navigation model rather than a copy of it, so an entry a release
 * adds and a page a running plugin registered are rows here without this file being touched. A hidden
 * entry stays a row in its place, which is where it returns when it is shown again, and its page stays
 * reachable by address.
 *
 * Entries are ordered within a group and never across one: a group says what an entry is, so moving one
 * over a heading would reclassify it. Every row carries step buttons beside its drag handle, because a
 * drag reaches neither a keyboard nor every touch screen.
 *
 * This page's own entry cannot be hidden, or the console could be put in a state it offers no way out of.
 */
export const SidebarEntriesRow: React.FC = () => {
  const t = useT();
  const [isPanelOpen, setIsPanelOpen] = React.useState(false);

  // The rail is built from the installed plugin list, so this panel names the plugin pages too.
  // Both queries are the ones the shell already holds, read for the same reason: no extra request
  // is made, and the list cannot disagree with the rail about what a plugin page is.
  const { data: health } = useQuery({ queryKey: ['health'], queryFn: api.getHealth });
  const isCpaManageable = health !== undefined && health.cpa_management_api !== 'unsupported' && health.cpa_management_api !== 'disabled';
  const { data: pluginList } = useQuery({
    queryKey: ['management-plugins'],
    queryFn: api.getPlugins,
    enabled: isCpaManageable,
    staleTime: 60_000,
  });
  const navGroups = React.useMemo(() => buildNavGroups(collectPluginPages(pluginList?.plugins)), [pluginList]);
  const { hidden, isHidden, loaded, order, orderedGroups, toggle, showAll, move, step, resetOrder } = useNavLayout(navGroups);
  // The stored document can name a key the current model does not draw - a plugin page whose
  // plugin stopped, for one - and such a key is not an entry the operator took out of the rail.
  // The row and the panel's reset both count what the rail would draw, so neither reports a
  // hidden entry that is not there, and the two cannot disagree about whether anything is hidden.
  const hiddenCount = React.useMemo(() => {
    const drawn = new Set(orderedGroups.flatMap((group) => group.items.map((entry) => entry.key)));
    return hidden.filter((key) => drawn.has(key)).length;
  }, [hidden, orderedGroups]);
  const hasCustomOrder = Object.keys(order).length > 0;

  return (
    <>
      <DialogSettingRow
        id="sidebar-entries"
        label={t('omc.sidebar_entries')}
        value={hiddenCount > 0 ? t('omc.sidebar_hidden_count', { n: hiddenCount }) : t('omc.sidebar_all_shown')}
        onEdit={() => setIsPanelOpen(true)}
      />
      <SidebarNavPanel
        open={isPanelOpen}
        groups={orderedGroups}
        isHidden={isHidden}
        canWrite={loaded}
        hasHidden={hiddenCount > 0}
        hasCustomOrder={hasCustomOrder}
        toggle={toggle}
        showAll={showAll}
        resetOrder={resetOrder}
        move={move}
        step={step}
        onClose={() => setIsPanelOpen(false)}
      />
    </>
  );
};

/**
 * Every destination the sidebar can draw, in its own order, each with a switch, its step buttons and a
 * drag handle. The two resets stay docked under the list: "Show all" is visibility only and "Reset
 * order" is order only, so neither silently undoes the other.
 */
const SidebarNavPanel: React.FC<{
  open: boolean;
  groups: readonly NavGroup[];
  isHidden: (key: string) => boolean;
  canWrite: boolean;
  hasHidden: boolean;
  hasCustomOrder: boolean;
  toggle: (key: string, visible: boolean) => void;
  showAll: () => void;
  resetOrder: () => void;
  move: (key: string, targetKey: string, side: NavDropSide) => unknown;
  step: (key: string, direction: -1 | 1) => void;
  onClose: () => void;
}> = ({ open, groups, isHidden, canWrite, hasHidden, hasCustomOrder, toggle, showAll, resetOrder, move, step, onClose }) => {
  const t = useT();

  return (
    <AppModal
      open={open}
      title={t('omc.sidebar_entries')}
      onCancel={onClose}
      footer={null}
      footerStart={(
        <>
          <Button onClick={showAll} disabled={!canWrite || !hasHidden}>
            {t('omc.sidebar_show_all')}
          </Button>
          <Button onClick={resetOrder} disabled={!canWrite || !hasCustomOrder}>
            {t('omc.sidebar_reset_order')}
          </Button>
        </>
      )}
      destroyOnHidden
    >
      <div className={styles.dialog} data-testid="sidebar-nav-dialog">
        {groups.map((group) => (
          <React.Fragment key={group.key}>
            <SectionHeading level="label" as="h4" className={styles.subhead} title={t(group.labelKey)} />
            <NavGroupList group={group} isHidden={isHidden} canWrite={canWrite} toggle={toggle} move={move} step={step} />
          </React.Fragment>
        ))}
      </div>
    </AppModal>
  );
};

/** One group's entries, dragged within the group's heading and never across it. */
const NavGroupList: React.FC<{
  group: NavGroup;
  isHidden: (key: string) => boolean;
  canWrite: boolean;
  toggle: (key: string, visible: boolean) => void;
  move: (key: string, targetKey: string, side: NavDropSide) => unknown;
  step: (key: string, direction: -1 | 1) => void;
}> = ({ group, isHidden, canWrite, toggle, move, step }) => {
  const reorder = useReorderList(group.items, navEntryKey, move);
  return (
    <div className={styles.group}>
      <RowReorder items={reorder.ordered.map(navEntryKey)} isEnabled={canWrite} onMove={reorder.move} onStep={step}>
        {reorder.ordered.map((entry, index) => (
          <NavEntryRow
            key={entry.key}
            entry={entry}
            index={index}
            count={reorder.ordered.length}
            isEntryHidden={isHidden(entry.key)}
            canWrite={canWrite}
            toggle={toggle}
            step={step}
          />
        ))}
      </RowReorder>
    </div>
  );
};

const navEntryKey = (entry: NavGroup['items'][number]) => entry.key;

/** One rail entry in the panel: a drag target in its group, with its grip, step buttons and switch. */
const NavEntryRow: React.FC<{
  entry: NavGroup['items'][number];
  index: number;
  count: number;
  isEntryHidden: boolean;
  canWrite: boolean;
  toggle: (key: string, visible: boolean) => void;
  step: (key: string, direction: -1 | 1) => void;
}> = ({ entry, index, count, isEntryHidden, canWrite, toggle, step }) => {
  const t = useT();
  const { row, handle } = useReorderRow(entry.key);
  const label = navEntryLabel(entry, t);
  const isLocked = !isHideableNavKey(entry.key);
  return (
    <div {...row} className={cn(styles.entry, isEntryHidden && styles['is-hidden'])} data-nav-row={entry.key}>
      <SettingRow
        label={
          <span className={styles['row-label']}>
            <span className={styles.handle} data-nav-handle={entry.key}>
              <ReorderHandle {...handle} name={label} variant="inline" />
            </span>
            <span className={styles['entry-icon']}>{entry.icon}</span>
            {label}
          </span>
        }
        description={isLocked ? t('omc.sidebar_locked') : undefined}
        controlWidth="fit"
        control={
          <span className={styles.control}>
            <span className={styles.steps}>
              <Tooltip title={t('omc.sidebar_move_earlier')}>
                <Button
                  size="sm"
                  variant="ghost"
                  icon={<UpOutlined />}
                  aria-label={t('common.action_on', { action: t('omc.sidebar_move_earlier'), target: label })}
                  disabled={!canWrite || index === 0}
                  onClick={() => step(entry.key, -1)}
                />
              </Tooltip>
              <Tooltip title={t('omc.sidebar_move_later')}>
                <Button
                  size="sm"
                  variant="ghost"
                  icon={<DownOutlined />}
                  aria-label={t('common.action_on', { action: t('omc.sidebar_move_later'), target: label })}
                  disabled={!canWrite || index === count - 1}
                  onClick={() => step(entry.key, 1)}
                />
              </Tooltip>
            </span>
            <span className={styles.toggle} data-nav-toggle={entry.key}>
              <Switch
                checked={!isEntryHidden}
                disabled={isLocked || !canWrite}
                aria-label={label}
                onChange={(next) => toggle(entry.key, next)}
              />
            </span>
          </span>
        }
      />
    </div>
  );
};
