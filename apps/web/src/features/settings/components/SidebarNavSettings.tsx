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
import { SettingsGroup } from '../../../shared/components/common/SettingsGroup';
import { SettingRow } from '../../../shared/components/common/SettingRow';
import { Switch } from '../../../shared/components/common/Switch';
import styles from './SidebarNavSettings.module.css';
import { Tooltip } from '../../../shared/components/common/Tooltip';
import { AppModal } from '../../../shared/components/common/AppModal';

/**
 * SidebarNavSettings is the rail's own layout setting - which entries it shows, and in what order -
 * one row on the OMC settings page, and the panel that row opens.
 *
 * The list is a dialog rather than a run of rows on the page. Which destinations a deployment cares
 * about is a decision an operator makes once, and the rail already has sixteen of them before any
 * plugin registers a page: inline, that would add a longer list than everything else on the page
 * put together, pushing the settings an operator does change each time below a list they change
 * once. The row states what the panel holds - how many entries are out of the rail - so the setting
 * reads without opening it, and the panel is where the rail itself is listed.
 *
 * The panel lists the rail rather than a hand-kept copy of it, from the same navigation model the
 * rail builds itself from, so the two cannot drift - a destination that exists is a row here, an
 * entry a later release adds is a row without the panel being touched, and the pages a running
 * plugin registered are rows too. An operator who does not use the Agent, the Playground or the
 * audit trail turns those off and gets a rail that is only what they use; the pages stay reachable
 * by URL and by whatever links point at them.
 *
 * Ordering is the same list's second job, and it is inside a group only: a group says what an entry
 * is, so dragging one across a heading would reclassify it rather than arrange it. A drag needs the
 * handle, so the panel's rows are not accidentally draggable while a switch is being operated, and
 * every row also carries earlier and later buttons, because a native drag reaches neither a
 * keyboard nor a touch screen.
 *
 * The rows are the console's ordinary setting rows - name, and a switch - with the entry's own icon
 * beside the name, because the icon is what the rail shows at 58px and it is how the operator
 * recognizes the entry they mean to move or hide. A hidden entry is dimmed but stays a row: it keeps
 * its position in the order, which is where it returns when it is shown again.
 *
 * One entry cannot be hidden: this page. A preference that could hide the surface that owns it
 * would let an operator put the console into a state they cannot undo from the console, so that row
 * is shown, switched on and disabled, with its reason stated. It can still be moved: the lock is
 * about reaching the setting, not about where the setting sits.
 *
 * Neither the row nor the panel carries a per-entry sentence: the group name says what it is, and
 * "Dashboard" needs no gloss, so repeating the name would add no information.
 */
export const SidebarNavSettings: React.FC = () => {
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
    <SettingsGroup title={t('omc.section_sidebar')} testId="sidebar-nav-settings">
      <SettingRow
        label={t('omc.sidebar_entries')}
        description={hiddenCount > 0 ? t('omc.sidebar_hidden_count', { n: hiddenCount }) : t('omc.sidebar_all_shown')}
        control={<Button onClick={() => setIsPanelOpen(true)}>{t('omc.sidebar_manage')}</Button>}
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
    </SettingsGroup>
  );
};

/**
 * SidebarNavPanel is the rail, listed: every destination the rail can draw, in the rail's own order,
 * each with a switch and a pair of step buttons, and each dragged into place by its handle.
 *
 * The header's controls act on the list below it rather than sitting on the settings page, because
 * they are the list's own: with the rail intact neither has anything to do, and they are only ever
 * wanted after a change made here. "Show all" is visibility only and "Reset order" is order only, so
 * neither silently undoes the other.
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
    <AppModal open={open} title={t('omc.section_sidebar')} onCancel={onClose} footer={null} destroyOnHidden>
      <div className={styles.dialog} data-testid="sidebar-nav-dialog">
        <SectionHeading
          level="label"
          as="h4"
          className={styles['panel-head']}
          title={t('omc.sidebar_entries')}
          extra={
            <>
              <Button size="sm" onClick={resetOrder} disabled={!canWrite || !hasCustomOrder}>
                {t('omc.sidebar_reset_order')}
              </Button>
              <Button size="sm" onClick={showAll} disabled={!canWrite || !hasHidden}>
                {t('omc.sidebar_show_all')}
              </Button>
            </>
          }
        />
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
