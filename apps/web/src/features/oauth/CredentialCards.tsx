import React from 'react';
import { cn } from '@/shared/lib/utils';
import { CredentialMark } from '../../shared/components/LobeIcon';
import { BrandTile } from '../../shared/components/common/BrandTile';
import { EntityCard } from '../../shared/components/common/EntityCard';
import { MetaLine } from '../../shared/components/common/MetaLine';
import { isRecordBodyClick } from '../../shared/components/common/recordClick';
import { useT, type TFunc } from '../../shared/i18n';
import { FilterTransition, useFilterItemMotion } from '../../shared/motion/filter';
import type { PluginOAuthLogos } from '../../shared/types/pluginOAuthProviders';
import { rowClickIntent } from '../../shared/types/rowSelection';
import type { QuotaCapacityOwner } from '../quota/QuotaCapacityButton';
import { quotaSubscriptionPeriodKey } from '../quota/quotaCapacity';
import {
  formatCodexResetCreditExpiry,
  formatCountdown,
  formatShortDateTime,
  orderClaudeResetGrants,
  orderCodexResetCredits,
} from '../quota/quotaFormat';
import type { CredentialViewProps } from './CredentialList';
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
import { ActivitySpark, QuotaLines, QuotaMetrics } from './QuotaGauges';
import { credentialFacts, resetReadErrorOf, type CredentialActions } from './credentialFacts';
import { missingQuotaFallbackKey } from './credentialSections';
import { activityOf } from './fleetPresentation';
import { maskedCredentialLabel, type OAuthWorkspaceRecord } from './oauthWorkspaceLogic';
import styles from './CredentialCards.module.css';

/**
 * The card view: the workspace for reading the fleet at a glance.
 *
 * The cards flow in one grid in the list's order - its providers in turn - and each card names its
 * provider. A grid cut into a section per provider left a row with one card in it and the rest of
 * the width empty whenever a provider had few credentials, which is most of them.
 *
 * A card is the list's row on the console's one card anatomy (`EntityCard`): the identity in the head
 * with the tools at its corner, what the credential is set up with and its limits in the body, and in
 * the foot its state on the left and its switch on the right. A card opens the credential's details.
 */
export function CredentialCards({ groups, pluginLogos, selectedKeys, isSelecting, nowMS, actions }: CredentialViewProps) {
  // Each card carries its provider's name: with the sections gone, the mark is the only sign of it.
  const entries = React.useMemo(
    () => groups.flatMap((group) => group.records.map((record) => ({ record, providerName: group.title }))),
    [groups],
  );
  const keys = React.useMemo(() => entries.map(({ record }) => record.key), [entries]);
  return (
    <div className={styles.cards} data-selecting={isSelecting || undefined} data-testid="oauth-credential-section" data-provider="all">
      <FilterTransition itemKeys={keys}>
        {entries.map(({ record, providerName }) => (
          <CredentialCard
            key={record.key}
            record={record}
            providerName={providerName}
            isSelected={selectedKeys.has(record.key)}
            isSelecting={isSelecting}
            nowMS={nowMS}
            actions={actions}
            pluginLogos={pluginLogos}
          />
        ))}
      </FilterTransition>
    </div>
  );
}

function CredentialCard({ record, providerName, isSelected, isSelecting, nowMS, actions, pluginLogos }: {
  record: OAuthWorkspaceRecord;
  providerName: string;
  isSelected: boolean;
  /** Whether a choice is under way, which draws the checkbox and makes a click on a card pick it. */
  isSelecting: boolean;
  nowMS: number;
  actions: CredentialActions;
  pluginLogos?: PluginOAuthLogos;
}) {
  const t = useT();
  const filterMotion = useFilterItemMotion();
  const facts = credentialFacts(record, actions, nowMS, t);
  const [isRenaming, setIsRenaming] = React.useState(false);
  const { file } = record;
  const activity = activityOf(record);
  const metrics = facts.quotaMetrics;
  const hasLines = facts.quotaLines.length > 0;
  const owner: QuotaCapacityOwner | undefined = file.auth_index
    ? {
      authIndex: file.auth_index,
      credentialName: maskedCredentialLabel(record),
      mark: <CredentialMark credential={{ provider: record.displayProvider, hint: file.name }} pluginLogos={pluginLogos} size={22} />,
      subscriptionPeriodKey: quotaSubscriptionPeriodKey(record.quota, nowMS),
    }
    : undefined;
  const resets = cardResets(record, nowMS, t);
  const hasReading = hasLines || metrics.length > 0;
  return (
    <EntityCard
      {...filterMotion}
      className={cn(styles.card, isSelected && styles['card-selected'], facts.isDisabled && styles['card-disabled'])}
      onMouseDown={(event) => { if (event.shiftKey) event.preventDefault(); }}
      onClick={(event) => {
        if (isRenaming || !isRecordBodyClick(event)) return;
        const intent = rowClickIntent(event, isSelecting);
        if (intent === 'open') actions.onOpen(record, 'overview');
        else if (record.canSelectForFileBatch && !facts.isBusy) actions.onPick(record, intent === 'range');
      }}
      data-rename-host
      data-record={record.key}
      aria-label={maskedCredentialLabel(record)}
      tabIndex={-1}
      onKeyDown={(event) => { if (event.key === 'Enter' && event.target === event.currentTarget) actions.onOpen(record, 'overview'); }}
      data-testid="oauth-credential-record"
      data-identity={record.key}
      data-file-name={file.name}
      data-auth-index={file.auth_index ?? ''}
      data-quota-focus-anchor={record.quota ? record.authIndex : undefined}
      mark={(
        // A choice draws the checkbox where the mark stands, so starting one moves nothing.
        <span className={styles.mark} data-selecting={isSelecting ? 'true' : undefined}>
          <BrandTile size={36} className={styles['mark-tile']} aria-hidden="true">
            <CredentialMark credential={{ provider: record.displayProvider, hint: file.name }} pluginLogos={pluginLogos} size={20} />
          </BrandTile>
          {isSelecting && <span className={styles.select}><SelectBox record={record} isSelected={isSelected} isBusy={facts.isBusy} actions={actions} /></span>}
        </span>
      )}
      name={<CredentialName record={record} facts={facts} isRenaming={isRenaming} onRename={() => setIsRenaming(true)} onRenamed={() => setIsRenaming(false)} actions={actions} />}
      subline={(
        <MetaLine>
          {providerName}
          {facts.displayName && facts.accountLabel ? <CredentialAccount facts={facts} /> : null}
        </MetaLine>
      )}
      aside={(
        <>
          <EditCredentialButton record={record} facts={facts} actions={actions} />
          <RefreshQuotaButton record={record} facts={facts} actions={actions} />
          <CredentialMenu record={record} facts={facts} actions={actions} onRename={() => setIsRenaming(true)} />
        </>
      )}
      footerStart={<CredentialState record={record} facts={facts} actions={actions} nowMS={nowMS} isInline />}
      footerEnd={(
        <>
          {activity.buckets.length > 0 && (
            <span className={styles.activity} data-tip={t('omc.fleet_traffic_12h')}>
              <ActivitySpark buckets={activity.buckets} failures={activity.failures} label={t('omc.fleet_traffic_12h')} />
            </span>
          )}
          <CredentialSwitch record={record} facts={facts} actions={actions} className={styles.switch} />
        </>
      )}
    >
      <CredentialFeatures record={record} facts={facts} actions={actions} nowMS={nowMS} providerName={providerName} hasResets={resets.rows.length === 0} className={styles.features} />
      <div className={styles.readings} data-quota-missing={!hasReading ? 'true' : undefined}>
        {/* The list's two tracks: the five-hour and weekly limits side by side, further limits under them. */}
        {hasLines && <QuotaLines lines={facts.quotaLines} provider={record.displayProvider} providerName={providerName} observedAtMS={record.quota?.observed_at_ms} isMuted={facts.isQuotaMuted} isRefreshing={facts.isRefreshing} nowMS={nowMS} owner={owner} />}
        {metrics.length > 0 && <QuotaMetrics metrics={metrics} isMuted={facts.isQuotaMuted} isStandalone={!hasLines} />}
        {!hasReading && <span className={styles.quiet}>{facts.missingQuotaReason ?? t(missingQuotaFallbackKey(record, facts.isDisabled))}</span>}
      </div>
      <CardResets resets={resets} isMuted={facts.isQuotaMuted} />
    </EntityCard>
  );
}

const CARD_RESET_MAX_ROWS = 3;

interface CardReset {
  key: string;
  kind: 'credit' | 'grant';
  label: string;
  value: string;
  date?: string;
  isExpired?: boolean;
}

/** The credential's banked resets, soonest to expire first, whichever way its provider banks them. */
function cardResets(record: OAuthWorkspaceRecord, nowMS: number, t: TFunc): { title: string; rows: CardReset[]; error: string | null } {
  const { quota } = record;
  const error = resetReadErrorOf(record, t);
  const credits = quota?.reset_credits;
  if (credits && credits.available_count > 0) {
    return {
      title: t('quota.reset_credits_title'),
      rows: orderCodexResetCredits(credits.credits).map((credit, index): CardReset => {
        const expiry = formatCodexResetCreditExpiry(credit, nowMS, t);
        return {
          key: credit.id || String(index),
          kind: 'credit',
          label: t('quota.reset_credit_item', { n: index + 1 }),
          value: expiry.primary,
          date: expiry.dateText ?? undefined,
          isExpired: expiry.isExpired,
        };
      }),
      error,
    };
  }
  return {
    title: t('quota.resets_title'),
    rows: orderClaudeResetGrants(quota?.reset_grants, nowMS).map((grant): CardReset => ({
      key: grant.id,
      kind: 'grant',
      label: grant.label || t('quota.reset_grant_untitled'),
      value: t('quota.reset_grant_summary', { left: grant.resets_left, total: grant.resets_total }),
      date: grant.ends_at_ms ? formatCountdown(grant.ends_at_ms, nowMS, t) ?? formatShortDateTime(grant.ends_at_ms) : undefined,
    })),
    error,
  };
}

/** Each banked reset and when it expires, as plain rows on the card's own ground. */
function CardResets({ resets: { title, rows, error }, isMuted }: { resets: { title: string; rows: CardReset[]; error: string | null }; isMuted: boolean }) {
  const t = useT();
  if (rows.length === 0) return null;
  return (
    <div className={cn(styles.resets, isMuted && styles['resets-muted'])}>
      <span className={styles['resets-title']}>{title}</span>
      {rows.slice(0, CARD_RESET_MAX_ROWS).map((row, index) => (
        <div
          className={styles['reset-row']}
          key={`${row.key}-${index}`}
          data-card-reset-credit={row.kind === 'credit' ? row.key : undefined}
          data-card-reset-grant={row.kind === 'grant' ? row.key : undefined}
        >
          <span className={styles['reset-label']} data-tip={row.label} data-tip-overflow="">{row.label}</span>
          <MetaLine className={styles['reset-value']}>
            <span data-expired={row.isExpired ? 'true' : undefined}>{row.value}</span>
            {row.date ? <span className={styles['reset-date']}>{row.date}</span> : null}
          </MetaLine>
        </div>
      ))}
      {rows.length > CARD_RESET_MAX_ROWS && (
        <span className={styles['resets-title']}>{t('quota.reset_more_count', { n: rows.length - CARD_RESET_MAX_ROWS })}</span>
      )}
      {error && <span className={styles['resets-error']} data-quota-reset-error="">{error}</span>}
    </div>
  );
}
