import React from 'react';
import { cn } from '@/shared/lib/utils';
import { Checkbox } from '@/shared/components/ui/checkbox';
import { CredentialMark } from '../../shared/components/LobeIcon';
import { BrandTile } from '../../shared/components/common/BrandTile';
import { ReorderHandle, RowReorder, useReorderList, useReorderRow, type ReorderHandleProps } from '../../shared/components/common/RowReorder';
import { useIsPhoneViewport } from '../../shared/hooks/useIsPhoneViewport';
import { useT } from '../../shared/i18n';
import { FilterTransition, useFilterItemMotion } from '../../shared/motion/filter';
import { m } from '../../shared/motion';
import type { DropSide } from '../../shared/types/displayOrder';
import type { PluginOAuthLogos } from '../../shared/types/pluginOAuthProviders';
import type { QuotaCapacityOwner } from '../quota/QuotaCapacityButton';
import { quotaSubscriptionPeriodKey } from '../quota/quotaCapacity';
import {
  CredentialAccount,
  CredentialMenu,
  CredentialName,
  CredentialSwitch,
  EditCredentialButton,
  RefreshQuotaButton,
  SelectBox,
} from './CredentialParts';
import { CredentialFeatures, CredentialState } from './CredentialSignals';
import { credentialFacts, type CredentialActions } from './credentialFacts';
import { rowClickIntent } from '../../shared/types/rowSelection';
import { isRecordBodyClick } from '../../shared/components/common/recordClick';
import { maskedCredentialLabel, type OAuthWorkspaceRecord } from './oauthWorkspaceLogic';
import { missingQuotaFallbackKey } from './credentialSections';
import { QuotaLines, QuotaMetrics } from './QuotaGauges';
import styles from './CredentialList.module.css';

/** One provider's credentials on the page, and every one of its credentials the filters let through. */
export interface CredentialGroup {
  provider: string;
  title: string;
  records: OAuthWorkspaceRecord[];
  visibleRecords: OAuthWorkspaceRecord[];
}

export interface CredentialViewProps {
  groups: CredentialGroup[];
  pluginLogos?: PluginOAuthLogos;
  selectedKeys: ReadonlySet<string>;
  /** Whether a choice is under way: the checkboxes are drawn, and a plain click picks. */
  isSelecting: boolean;
  nowMS: number;
  actions: CredentialActions;
  /** Puts a dragged credential beside another; absent while the order is not the operator's own. */
  onReorder?: (record: OAuthWorkspaceRecord, target: OAuthWorkspaceRecord, side: DropSide) => unknown;
  /** Puts a dragged provider group beside another, in the workspace-wide provider order. */
  onReorderGroup?: { isEnabled: boolean; onMove: (provider: string, target: string, side: DropSide) => void };
}

const recordKey = (record: OAuthWorkspaceRecord) => record.key;

/**
 * The list view: the credentials of each provider as rows, built for reading and acting on many.
 *
 * A row is six zones that start at the same place on every row of every provider, in the order an
 * operator asks: which account, what it is set up with, how it is doing, how much it has left, then
 * the switch and the tools. Each zone takes one kind of fact and no other (`credentialFacts.ts`), so
 * a column can be read down the page and a new condition never asks for room of its own. All of them
 * start on one line of type: the name, the plan, the state and the first reading.
 *
 * The limits stand in two tracks: the five-hour limit in the first and the weekly one in the second,
 * so those two are found without a header, and further limits two to a line under them, or alone as
 * one long bar across both. A row opens the credential's details, and rows of one provider can be
 * dragged into the operator's own order; so can the providers' groups, by their bands, which
 * rearranges the same provider order the provider list keeps.
 *
 * Each provider is a surface of its own, so where one provider ends and the next begins reads at
 * a glance, while every surface keeps the one grid and the columns still run straight down the
 * page. No row above them names those columns: each row's own words say what it holds.
 */
export function CredentialList({ groups, pluginLogos, selectedKeys, isSelecting, nowMS, actions, onReorder, onReorderGroup }: CredentialViewProps) {
  const providers = React.useMemo(() => groups.map((group) => group.provider), [groups]);
  const canReorderGroups = Boolean(onReorderGroup?.isEnabled) && providers.length > 1;
  const moveGroup = (provider: string, target: string, side: DropSide) => onReorderGroup?.onMove(provider, target, side);
  // The stored order also names providers off this page or filtered out; a keyboard step passes the
  // group drawn beside this one, not one the operator cannot see.
  const stepGroup = (provider: string, direction: -1 | 1) => {
    const neighbour = providers[providers.indexOf(provider) + direction];
    if (neighbour) moveGroup(provider, neighbour, direction < 0 ? 'before' : 'after');
  };
  return (
    <div className={styles.list} data-selecting={isSelecting || undefined}>
      <RowReorder items={providers} isEnabled={canReorderGroups} onMove={moveGroup} onStep={stepGroup} collision="slot">
        <FilterTransition itemKeys={providers}>
          {groups.map((group) => (
            <ListGroup
              key={group.provider}
              group={group}
              pluginLogos={pluginLogos}
              selectedKeys={selectedKeys}
              isSelecting={isSelecting}
              nowMS={nowMS}
              actions={actions}
              onReorder={onReorder}
            />
          ))}
        </FilterTransition>
      </RowReorder>
    </div>
  );
}

type GroupProps = Omit<CredentialViewProps, 'groups' | 'onReorderGroup'> & { group: CredentialGroup };

/**
 * A provider's surface as a group of the list's own reorder. A group drag re-renders every group on
 * each pointer move, so the surface holds only the band and the sortable part; its rows sit behind
 * a memo whose props do not change while a group is in hand.
 */
function ListGroup(props: GroupProps) {
  const { group, pluginLogos, selectedKeys, isSelecting, actions } = props;
  const groupReorder = useReorderRow(group.provider);
  const filterMotion = useFilterItemMotion({ isHeld: groupReorder.isHeld });
  return (
    <m.section {...filterMotion} {...groupReorder.row} className={styles.group} data-testid="oauth-credential-section" data-provider={group.provider}>
      <GroupHead group={group} pluginLogos={pluginLogos} selectedKeys={selectedKeys} isSelecting={isSelecting} actions={actions} handle={groupReorder.handle} isBand />
      <GroupRows {...props} />
    </m.section>
  );
}

/** A provider's credentials, reordered among themselves by their own grips. */
const GroupRows = React.memo(function GroupRows({ group, pluginLogos, selectedKeys, isSelecting, nowMS, actions, onReorder }: GroupProps) {
  const byKey = React.useMemo(() => new Map(group.visibleRecords.map((record) => [record.key, record])), [group.visibleRecords]);
  const write = (key: string, targetKey: string, side: DropSide) => {
    const record = byKey.get(key);
    const target = byKey.get(targetKey);
    return record && target ? onReorder?.(record, target, side) : undefined;
  };
  const reorder = useReorderList(group.records, recordKey, write);
  const rowKeys = React.useMemo(() => reorder.ordered.map(recordKey), [reorder.ordered]);
  // A keyboard step moves past the neighbour the operator can see; past the page's edge it lands on
  // the next page, so there is nothing on this one to hold.
  const step = (key: string, direction: -1 | 1) => {
    const index = group.visibleRecords.findIndex((record) => record.key === key);
    const neighbour = group.visibleRecords[index + direction];
    if (index < 0 || !neighbour) return;
    const side = direction < 0 ? 'before' : 'after';
    if (rowKeys.includes(neighbour.key)) reorder.move(key, neighbour.key, side);
    else void write(key, neighbour.key, side);
  };
  return (
    <RowReorder items={rowKeys} isEnabled={Boolean(onReorder)} onMove={reorder.move} onStep={step}>
      <div className={styles.rows}>
        <FilterTransition itemKeys={rowKeys}>
          {reorder.ordered.map((record) => (
            <CredentialRow
              key={record.key}
              record={record}
              isSelected={selectedKeys.has(record.key)}
              isSelecting={isSelecting}
              hasHandle={Boolean(onReorder)}
              nowMS={nowMS}
              actions={actions}
              pluginLogos={pluginLogos}
              providerName={group.title}
            />
          ))}
        </FilterTransition>
      </div>
    </RowReorder>
  );
});

/**
 * A provider's title over its credentials: the selection of all of them, its mark on a tile, name and
 * count. It heads the provider's own surface, so the mark is drawn once per provider, not per row.
 */
export function GroupHead({ group, pluginLogos, selectedKeys, isSelecting, actions, handle, isBand = false, className }: {
  group: CredentialGroup;
  pluginLogos?: PluginOAuthLogos;
  selectedKeys: ReadonlySet<string>;
  isSelecting: boolean;
  actions: CredentialActions;
  /** The grip the group is dragged by among the other providers' groups. */
  handle?: ReorderHandleProps;
  /** Whether the head is a band inside the list's table, on the rows' checkbox column. */
  isBand?: boolean;
  className?: string;
}) {
  const t = useT();
  const isPhone = useIsPhoneViewport();
  const selectable = group.records.filter((record) => record.canSelectForFileBatch);
  const selectedCount = selectable.filter((record) => selectedKeys.has(record.key)).length;
  const canDrag = Boolean(handle?.isEnabled);
  return (
    <header
      className={cn(styles['group-head'], isBand && styles.band, className)}
      data-draggable={canDrag || undefined}
      onPointerDown={canDrag ? (event) => {
        if (startsGroupDrag(event)) handle?.onPointerDown?.(event);
      } : undefined}
    >
      <span className={cn(styles.lead, 'select-reveal')} data-hidden={isSelecting ? undefined : ''}>
        <Checkbox
          checked={selectable.length > 0 && selectedCount === selectable.length}
          indeterminate={selectedCount > 0 && selectedCount < selectable.length}
          disabled={selectable.length === 0}
          onCheckedChange={(checked) => actions.onSelect(selectable, checked)}
          aria-label={t('omc.section_select', { provider: group.title })}
        />
      </span>
      <span className={styles['group-identity']}>
        <BrandTile size={26} aria-hidden="true">
          <CredentialMark credential={{ provider: group.provider }} pluginLogos={pluginLogos} size={16} />
        </BrandTile>
        <h2 className={cn(styles['group-title'], 'glyph-label is-clipped')}>{group.title}</h2>
        <span className={cn(styles['group-count'], 'glyph-label')}>{group.visibleRecords.length}</span>
      </span>
      {/* The band is what a pointer grabs, so the grip has no pointer handler of its own: it is the
          group's keyboard handle, and a finger's way in on a touch screen. */}
      {handle && (
        <ReorderHandle
          {...handle}
          onPointerDown={undefined}
          name={group.title}
          variant={isPhone ? 'inline' : 'edge'}
          className={cn(styles.handle, styles['group-grip'])}
        />
      )}
    </header>
  );
}

/**
 * Whether a pointer picks the group up here: anywhere on its band, as a window is moved by its title
 * bar, but never on a control the band holds. A touch on the band is the page's to scroll, so a
 * finger starts a drag on the grip alone, which the browser has been told not to scroll.
 */
function startsGroupDrag(event: React.PointerEvent<HTMLElement>): boolean {
  const target = event.target instanceof Element ? event.target : undefined;
  const isGrip = Boolean(target?.closest('[data-reorder-handle]'));
  if (event.pointerType === 'touch') return isGrip;
  return isGrip || !target?.closest('button, a, input, label, [role="button"], [role="checkbox"]');
}

function CredentialRow({ record, isSelected, isSelecting, hasHandle, nowMS, actions, pluginLogos, providerName }: {
  record: OAuthWorkspaceRecord;
  /** The section's heading, which the row's plan and readings need not repeat. */
  providerName: string;
  isSelected: boolean;
  /** Whether a choice is under way, which draws the checkbox and makes a plain click pick. */
  isSelecting: boolean;
  hasHandle: boolean;
  nowMS: number;
  actions: CredentialActions;
  pluginLogos?: PluginOAuthLogos;
}) {
  const t = useT();
  const facts = credentialFacts(record, actions, nowMS, t);
  const [isRenaming, setIsRenaming] = React.useState(false);
  const reorder = useReorderRow(record.key);
  const filterMotion = useFilterItemMotion({ isHeld: reorder.isHeld });
  const isPhone = useIsPhoneViewport();
  const { file } = record;
  const metrics = facts.quotaMetrics;
  const owner: QuotaCapacityOwner | undefined = file.auth_index
    ? {
      authIndex: file.auth_index,
      credentialName: maskedCredentialLabel(record),
      mark: <CredentialMark credential={{ provider: record.displayProvider, hint: file.name }} pluginLogos={pluginLogos} size={22} />,
      subscriptionPeriodKey: quotaSubscriptionPeriodKey(record.quota, nowMS),
    }
    : undefined;
  const hasLines = facts.quotaLines.length > 0;
  const missingQuotaText = facts.missingQuotaReason ?? t(missingQuotaFallbackKey(record, facts.isDisabled));
  // Provider summary figures sit below the limit readings, or stand alone for a provider without any.
  const quota = hasLines || metrics.length > 0 ? (
    <>
      {hasLines && <QuotaLines lines={facts.quotaLines} provider={record.displayProvider} providerName={providerName} observedAtMS={record.quota?.observed_at_ms} isMuted={facts.isQuotaMuted} isRefreshing={facts.isRefreshing} nowMS={nowMS} owner={owner} />}
      {metrics.length > 0 && <QuotaMetrics metrics={metrics} isMuted={facts.isQuotaMuted} isStandalone={!hasLines} />}
    </>
  ) : <span className={styles.missing} data-tip={missingQuotaText} data-tip-overflow="">{missingQuotaText}</span>;
  return (
    <m.div
      {...filterMotion}
      {...reorder.row}
      className={cn(styles.row, isSelected && styles['row-selected'])}
      data-testid="oauth-credential-record"
      data-identity={record.key}
      data-file-name={file.name}
      data-auth-index={file.auth_index ?? ''}
      data-quota-focus-anchor={record.quota ? record.authIndex : undefined}
    >
      {hasHandle && !isPhone && <ReorderHandle {...reorder.handle} name={maskedCredentialLabel(record)} variant="edge" className={styles.handle} />}
      <div
        className={styles.line}
        data-rename-host
        data-record={record.key}
        role="group"
        aria-label={maskedCredentialLabel(record)}
        tabIndex={-1}
        onKeyDown={(event) => { if (event.key === 'Enter' && event.target === event.currentTarget) actions.onOpen(record, 'overview'); }}
        // Shift extends a selection, so it must not also start a text selection across the rows.
        onMouseDown={(event) => { if (event.shiftKey) event.preventDefault(); }}
        onClick={(event) => {
          if (isRenaming || !isRecordBodyClick(event)) return;
          const intent = rowClickIntent(event, isSelecting);
          if (intent === 'open') actions.onOpen(record, 'overview');
          else if (record.canSelectForFileBatch && !facts.isBusy) actions.onPick(record, intent === 'range');
        }}
      >
        {/* Mounted while hidden, so the checkbox column can open and close around it. */}
        <div className={cn(styles.lead, 'select-reveal')} data-hidden={isSelecting ? undefined : ''}>
          <SelectBox record={record} isSelected={isSelected} isBusy={facts.isBusy} actions={actions} />
        </div>
        <div className={styles.who}>
          <CredentialName record={record} facts={facts} isRenaming={isRenaming} onRename={() => setIsRenaming(true)} onRenamed={() => setIsRenaming(false)} actions={actions} />
          <CredentialAccount facts={facts} />
        </div>
        <CredentialFeatures record={record} facts={facts} actions={actions} nowMS={nowMS} providerName={providerName} className={styles.features} />
        <div className={styles.state}>
          <CredentialState record={record} facts={facts} actions={actions} nowMS={nowMS} isQuiet={isPhone} isInline={isPhone} />
        </div>
        <div className={styles.quota} data-quota-missing={!hasLines && metrics.length === 0 ? 'true' : undefined}>
          {quota}
        </div>
        <div className={styles.toggle}>
          <CredentialSwitch record={record} facts={facts} actions={actions} className={styles['toggle-hit']} />
        </div>
        {/* A phone keeps the grip, the menu and the switch beside the name; configure and refresh
            move into the menu. */}
        <div className={styles.controls}>
          {hasHandle && isPhone && <ReorderHandle {...reorder.handle} name={maskedCredentialLabel(record)} variant="inline" />}
          {!isPhone && <EditCredentialButton record={record} facts={facts} actions={actions} />}
          {!isPhone && <RefreshQuotaButton record={record} facts={facts} actions={actions} />}
          <CredentialMenu record={record} facts={facts} actions={actions} onRename={() => setIsRenaming(true)} hasRefresh={isPhone} />
        </div>
      </div>
    </m.div>
  );
}
