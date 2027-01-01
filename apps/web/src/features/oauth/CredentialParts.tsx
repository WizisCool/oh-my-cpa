import React from 'react';
import { cn } from '@/shared/lib/utils';
import { Button } from '@/shared/components/ui/button';
import { Checkbox } from '@/shared/components/ui/checkbox';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/shared/components/ui/dropdown-menu';
import { useConfirmModal } from '../../shared/components/feedback';
import { InlineNameEditor, RenameButton, inlineNameEditableClass } from '../../shared/components/common/InlineName';
import { InfoHint } from '../../shared/components/common/InfoHint';
import { Tooltip } from '../../shared/components/common/Tooltip';
import {
  AppstoreOutlined,
  BookOpenOutlined,
  CheckSquareOutlined,
  DeleteOutlined,
  DisconnectOutlined,
  DownloadOutlined,
  EditOutlined,
  LinkOutlined,
  LoginOutlined,
  MoreOutlined,
  NoteOutlined,
  ProfileOutlined,
  RenameOutlined,
  RollbackOutlined,
  StopOutlined,
  SyncOutlined,
  TimerResetOutlined,
} from '../../shared/components/icons';
import { useT, type TFunc } from '../../shared/i18n';
import { Switch } from '../../shared/components/common/Switch';
import { useOpenQuotaLedger, type OpenQuotaLedger } from '../quota/QuotaCapacityButton';
import { isEstimableQuotaWindow } from '../quota/quotaWindowSelection';
import { RedeemResetCreditDialog } from '../quota/RedeemResetCreditDialog';
import { isRangeCheckboxClick } from '../../shared/types/rowSelection';
import type { CredentialActions, CredentialFacts } from './credentialFacts';
import { maskedCredentialLabel, type OAuthWorkspaceRecord } from './oauthWorkspaceLogic';
import styles from './CredentialParts.module.css';

export function SelectBox({ record, isSelected, isBusy, actions }: {
  record: OAuthWorkspaceRecord;
  isSelected: boolean;
  isBusy: boolean;
  actions: CredentialActions;
}) {
  const t = useT();
  if (record.file.runtime_only) return <span className={styles['select-space']} />;
  return (
    <Checkbox
      checked={isSelected}
      disabled={isBusy || !record.canSelectForFileBatch}
      onCheckedChange={(_checked, details) => actions.onPick(record, isRangeCheckboxClick(details.event as MouseEvent))}
      onClick={(event) => event.stopPropagation()}
      aria-label={t('af.select_one', { name: record.file.name })}
    />
  );
}

/**
 * The credential's name on one line: the operator's own when there is one, else the masked account.
 * A rename edits the name where it stands; the operator's note is read from its glyph.
 */
export function CredentialName({ record, facts, isRenaming, onRename, onRenamed, actions }: {
  record: OAuthWorkspaceRecord;
  facts: CredentialFacts;
  isRenaming: boolean;
  onRename: () => void;
  onRenamed: () => void;
  actions: CredentialActions;
}) {
  const t = useT();
  const { file } = record;
  return (
    <div className={cn(styles.name, facts.isDisabled && styles['name-off'], facts.canRename && inlineNameEditableClass)}>
      {isRenaming ? (
        <InlineNameEditor
          initial={facts.displayName}
          label={`${t('af.field_display_name')}: ${file.name}`}
          placeholder={t('af.display_name_placeholder')}
          data-testid="oauth-credential-name-input"
          onCommit={async (next) => {
            const isSaved = await actions.onRename(record, next);
            if (isSaved) onRenamed();
            return isSaved;
          }}
          onCancel={onRenamed}
        />
      ) : (
        <span className={cn(styles.primary, 'glyph-label is-clipped')} data-tip={facts.headline} data-tip-overflow="" data-credential-display-name={facts.displayName ? 'true' : undefined}>
          {facts.headline}
        </span>
      )}
      {file.note && !isRenaming && (
        <InfoHint
          label={t('af.field_note')}
          icon={<NoteOutlined size={14} aria-hidden />}
          content={<span className={styles['note-tip']}>{file.note}</span>}
        />
      )}
      {/* Last on the line: hidden, it holds its width after everything the line already shows. */}
      {facts.canRename && !isRenaming && (
        <RenameButton label={file.name} disabled={facts.isBusy} onClick={onRename} data-testid="oauth-credential-rename" />
      )}
    </div>
  );
}

/** The account a named credential stands for: unmasked for WorkBuddy usernames, masked otherwise. */
export function CredentialAccount({ facts }: { facts: CredentialFacts }) {
  if (!facts.displayName || !facts.accountLabel) return null;
  return <span className={styles.account}>{facts.accountLabel}</span>;
}

/**
 * Whether the gateway may use the credential: a column of its own in the list, the card's head corner.
 *
 * The switch is small, and it sits on a row whose body opens the credential, so a press that landed a
 * few pixels off it used to open the drawer instead - the switch read as one that could not be hit.
 * Its target is therefore the whole box it stands in: a press anywhere in it flips the switch, and
 * never reaches the row.
 */
export function CredentialSwitch({ record, facts, actions, className }: {
  record: OAuthWorkspaceRecord;
  facts: CredentialFacts;
  actions: CredentialActions;
  className?: string;
}) {
  const t = useT();
  const { file } = record;
  const switchRef = React.useRef<HTMLButtonElement>(null);
  const isDisabled = facts.isFileBusy || file.runtime_only || !record.canSelectForFileBatch;
  return (
    <span
      className={cn(styles['switch-hit'], isDisabled && styles['switch-hit-disabled'], className)}
      data-control-hit=""
      onClick={(event) => {
        event.stopPropagation();
        if (event.target === event.currentTarget && !isDisabled) switchRef.current?.click();
      }}
    >
      <Switch
        ref={switchRef}
        size="small"
        checked={!facts.isDisabled}
        aria-busy={facts.isTogglingStatus || undefined}
        disabled={isDisabled}
        onChange={() => actions.onToggle(record)}
        aria-label={t('af.status_toggle_label', { name: file.name })}
      />
    </span>
  );
}

/** The configuration glyph: the credential's settings, one click from its row. */
export function EditCredentialButton({ record, facts, actions }: { record: OAuthWorkspaceRecord; facts: CredentialFacts; actions: CredentialActions }) {
  const t = useT();
  return (
    <Tooltip title={t('omc.fleet_action_configure')}>
      <Button
        variant="ghost"
        size="sm"
        className={styles['icon-action']}
        icon={<EditOutlined />}
        disabled={facts.isBusy || !record.canSelectForFileBatch}
        onClick={(event) => {
          event.stopPropagation();
          actions.onOpen(record, 'configuration');
        }}
        aria-label={`${t('omc.fleet_action_configure')}: ${record.file.name}`}
        data-testid="oauth-credential-configure"
      />
    </Tooltip>
  );
}

/** The refresh glyph: the action an operator takes most, marked when a refresh is the fix. */
export function RefreshQuotaButton({ record, facts, actions }: { record: OAuthWorkspaceRecord; facts: CredentialFacts; actions: CredentialActions }) {
  const t = useT();
  if (!record.canRefreshQuota) return <span className={styles['action-space']} aria-hidden="true" />;
  const label = facts.needsRefresh
    ? `${t('quota.btn_refresh_quota')}: ${record.file.name} (${t('omc.refresh_needed')})`
    : `${t('quota.btn_refresh_quota')}: ${record.file.name}`;
  return (
    <Tooltip title={t('quota.btn_refresh_quota')} card={facts.needsRefresh ? { heading: t('quota.btn_refresh_quota'), notes: [t('omc.refresh_needed')] } : null}>
      <Button
        variant="ghost"
        size="sm"
        className={cn(styles['icon-action'], facts.needsRefresh && styles['refresh-needed'])}
        icon={<SyncOutlined spin={facts.isRefreshing} />}
        disabled={facts.isBusy || facts.isRefreshing}
        onClick={(event) => {
          event.stopPropagation();
          actions.onRefreshQuota(record);
        }}
        aria-label={label}
        data-testid="oauth-credential-refresh"
        data-needs-refresh={facts.needsRefresh ? 'true' : undefined}
      />
    </Tooltip>
  );
}

type ActionKey =
  | 'details' | 'ledger' | 'refresh' | 'select' | 'edit' | 'models' | 'model-rules' | 'rename' | 'reauth' | 'clear-cooldown' | 'release-affinity' | 'redeem' | 'siwc' | 'download' | 'delete';

/**
 * Every action one credential can take, in one order, behind a row's or card's ellipsis. What
 * cannot be done now is offered disabled rather than hidden, so the menu does not change shape
 * between credentials.
 */
function actionList(record: OAuthWorkspaceRecord, facts: CredentialFacts, t: TFunc, hasRefresh: boolean, hasLedger: boolean) {
  const { file } = record;
  const canFile = record.canSelectForFileBatch;
  return [
    { key: 'details' as const, icon: <ProfileOutlined />, label: t('common.details'), disabled: facts.isBusy },
    {
      key: 'ledger' as const, icon: <BookOpenOutlined />, label: t('quota.ledger_title'), disabled: facts.isBusy,
      hidden: !hasLedger || !record.hasUniqueAuthIndex || !record.quota?.windows?.some(isEstimableQuotaWindow),
    },
    {
      key: 'refresh' as const, icon: <SyncOutlined />, label: t('quota.btn_refresh_quota'),
      disabled: facts.isBusy || facts.isRefreshing, hidden: !hasRefresh || !record.canRefreshQuota,
    },
    { key: 'select' as const, icon: <CheckSquareOutlined />, label: t('omc.fleet_action_select'), disabled: facts.isBusy || !canFile },
    { key: 'edit' as const, icon: <EditOutlined />, label: t('omc.fleet_action_configure'), disabled: facts.isBusy || !canFile },
    { key: 'models' as const, icon: <AppstoreOutlined />, label: t('af.models_btn'), disabled: facts.isBusy || file.runtime_only },
    { key: 'model-rules' as const, icon: <StopOutlined />, label: t('af.rules_disable_models'), disabled: facts.isBusy || !record.canEditFile },
    { key: 'rename' as const, icon: <RenameOutlined />, label: t('af.rename'), disabled: facts.isBusy || !facts.canRename },
    { key: 'reauth' as const, icon: <LoginOutlined />, label: t('omc.reauthenticate'), disabled: facts.isBusy || !record.canEditFile, hidden: !record.authorizationProviderId },
    { key: 'clear-cooldown' as const, icon: <TimerResetOutlined />, label: t('quota.clear_cooldown'), disabled: facts.isBusy || !record.canClearCooldown, hidden: !record.canClearCooldown },
    { key: 'release-affinity' as const, icon: <DisconnectOutlined />, label: t('orch.release_affinity'), disabled: facts.isBusy || !record.canReleaseSessionAffinity, hidden: !record.canReleaseSessionAffinity },
    { key: 'redeem' as const, icon: <RollbackOutlined />, label: t('omc.fleet_action_redeem'), disabled: facts.isBusy || !record.canRedeemCredit, hidden: !record.canRedeemCredit },
    { key: 'siwc' as const, icon: <LinkOutlined />, label: t('siwc.menu'), disabled: facts.isBusy, hidden: !facts.siwc },
    { key: 'download' as const, icon: <DownloadOutlined />, label: t('af.download_credential'), disabled: facts.isBusy || file.runtime_only || !canFile },
    { key: 'delete' as const, icon: <DeleteOutlined />, label: t('af.delete_credential'), disabled: facts.isBusy || file.runtime_only || !canFile, danger: true },
  ].filter((action) => !action.hidden);
}

function useRunAction(record: OAuthWorkspaceRecord, actions: CredentialActions, onRename: () => void, onRedeem: () => void, openLedger?: OpenQuotaLedger) {
  const t = useT();
  const modal = useConfirmModal();
  return (key: ActionKey) => {
    switch (key) {
      case 'details': actions.onOpen(record, 'overview'); break;
      case 'ledger': if (record.authIndex) openLedger?.(record.authIndex); break;
      case 'refresh': actions.onRefreshQuota(record); break;
      case 'select': actions.onSelect([record], true); break;
      case 'edit': actions.onOpen(record, 'configuration'); break;
      case 'models': actions.onOpen(record, 'models'); break;
      case 'model-rules': actions.onOpen(record, 'excluded'); break;
      case 'rename': onRename(); break;
      case 'reauth': actions.onReauthenticate(record); break;
      case 'clear-cooldown': actions.onClearCooldown(record); break;
      case 'release-affinity': actions.onReleaseSessionAffinity?.(record); break;
      case 'redeem': onRedeem(); break;
      case 'siwc': actions.onOpenSIWC(record); break;
      case 'download': actions.onDownload(record); break;
      case 'delete':
        modal.confirm({
          title: t('af.delete_one_title'),
          content: record.file.name,
          okText: t('common.delete'),
          cancelText: t('common.cancel'),
          okButtonProps: { danger: true },
          onOk: () => actions.onDelete(record),
        });
        break;
    }
  };
}

export function CredentialMenu({ record, facts, actions, onRename, hasRefresh = false }: {
  record: OAuthWorkspaceRecord;
  facts: CredentialFacts;
  actions: CredentialActions;
  onRename: () => void;
  /** Offers the quota refresh, for a row that has no refresh glyph of its own. */
  hasRefresh?: boolean;
}) {
  const t = useT();
  const [isRedeemOpen, setIsRedeemOpen] = React.useState(false);
  const openLedger = useOpenQuotaLedger();
  const run = useRunAction(record, actions, onRename, () => setIsRedeemOpen(true), openLedger);
  const list = actionList(record, facts, t, hasRefresh, Boolean(openLedger));
  const splitIndex = list.findIndex((action) => action.key === 'download');
  const groups = splitIndex > 0 ? [list.slice(0, splitIndex), list.slice(splitIndex)] : [list];
  const [isOpen, setIsOpen] = React.useState(false);
  return (
    <>
      <DropdownMenu open={isOpen} onOpenChange={setIsOpen}>
        <DropdownMenuTrigger
          render={
            <Tooltip title={t('keys.actions_more')} open={isOpen ? false : undefined}>
              <Button
                variant="ghost"
                size="sm"
                className={styles['icon-action']}
                icon={<MoreOutlined />}
                onClick={(event) => event.stopPropagation()}
                aria-label={`${t('keys.actions_more')}: ${record.file.name}`}
              />
            </Tooltip>
          }
        />
        <DropdownMenuContent
          placement="bottomRight"
          className="max-h-[min(420px,var(--available-height))] overscroll-contain"
          onClick={(event) => event.stopPropagation()}
        >
          {groups.map((group, groupIndex) => (
            <React.Fragment key={group[0]?.key ?? groupIndex}>
              {groupIndex > 0 && <DropdownMenuSeparator />}
              <DropdownMenuGroup>
                {group.map((action) => (
                  <DropdownMenuItem
                    key={action.key}
                    icon={action.icon}
                    disabled={action.disabled}
                    danger={action.danger}
                    onClick={(event) => {
                      event.stopPropagation();
                      run(action.key as ActionKey);
                    }}
                  >
                    {action.label}
                  </DropdownMenuItem>
                ))}
              </DropdownMenuGroup>
            </React.Fragment>
          ))}
        </DropdownMenuContent>
      </DropdownMenu>
      {(record.canRedeemCredit || isRedeemOpen) && (
        <RedeemResetCreditDialog
          open={isRedeemOpen}
          credits={record.quota?.reset_credits}
          targetName={maskedCredentialLabel(record)}
          onConfirm={(creditId) => actions.onRedeemCredit(record, creditId)}
          onClose={() => setIsRedeemOpen(false)}
        />
      )}
    </>
  );
}
