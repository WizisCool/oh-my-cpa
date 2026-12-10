import React from 'react';
import { cn } from '@/shared/lib/utils';
import { CredentialMark } from '../../shared/components/LobeIcon';
import { useT } from '../../shared/i18n';
import { FilterTransition, useFilterItemMotion } from '../../shared/motion/filter';
import { m } from '../../shared/motion';
import type { PluginOAuthLogos } from '../../shared/types/pluginOAuthProviders';
import {
  CredentialMenu,
  CredentialName,
  EditCredentialButton,
  CredentialState,
  CredentialSwitch,
  CredentialTraits,
  RefreshQuotaButton,
  SelectBox,
  credentialFacts,
  type CredentialActions,
} from './CredentialParts';
import { type CredentialViewProps } from './CredentialList';
import { BrandTile } from '../../shared/components/common/BrandTile';
import { isRecordBodyClick } from '../../shared/components/common/recordClick';
import { rowClickIntent } from '../../shared/types/rowSelection';
import { activityOf } from './fleetPresentation';
import { maskedCredentialLabel, type OAuthWorkspaceRecord } from './oauthWorkspaceLogic';
import { missingQuotaFallbackKey } from './credentialSections';
import { ActivitySpark, QuotaLines, QuotaMetrics } from './QuotaGauges';
import { MetaLine } from '../../shared/components/common/MetaLine';
import type { QuotaCapacityOwner } from '../quota/QuotaCapacityButton';
import { quotaSubscriptionPeriodKey } from '../quota/quotaCapacity';
import {
  formatCodexResetCreditExpiry,
  formatCountdown,
  formatResetReadError,
  formatShortDateTime,
  orderClaudeResetGrants,
  orderCodexResetCredits,
} from '../quota/quotaFormat';
import styles from './CredentialCards.module.css';

/**
 * The card view: the workspace for reading the fleet at a glance.
 *
 * The cards flow in one grid in the list's order - its providers in turn - and each card's mark
 * names its provider. A grid cut into a section per provider left a row with one card in it and the
 * rest of the width empty whenever a provider had few credentials, which is most of them.
 *
 * Every card has the same four bands, in the same places, whatever its credential reports: a head
 * with the selection, the provider mark, the name and the switch; a line of traits; the limits in
 * the list's two tracks; and a foot with the state on the left and the tools on the right. A card
 * opens the credential's details.
 */
export function CredentialCards({ groups, pluginLogos, selectedKeys, isSelecting, nowMS, actions, pageSelection }: CredentialViewProps & {
  /** The selection of every credential on the page, held above the grid. */
  pageSelection?: React.ReactNode;
}) {
  const t = useT();
  // Each card carries its provider's name: with the sections gone, the mark is the only sign of it.
  const entries = React.useMemo(
    () => groups.flatMap((group) => group.records.map((record) => ({ record, providerName: group.title }))),
    [groups],
  );
  const keys = React.useMemo(() => entries.map(({ record }) => record.key), [entries]);
  return (
    <div className={styles.cards} data-selecting={isSelecting || undefined}>
      {pageSelection && (
        // Held in place out of a choice, so starting or ending one never moves the cards.
        <div className={styles['page-select']}>
          {pageSelection}
          <span aria-hidden="true">{t('omc.fleet_select_page')}</span>
        </div>
      )}
      <div className={styles.grid} data-testid="oauth-credential-section" data-provider="all">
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
  const metrics = record.quota?.plan?.metrics ?? [];
  const hasLines = facts.quotaLines.length > 0;
  const owner: QuotaCapacityOwner | undefined = file.auth_index
    ? {
      authIndex: file.auth_index,
      credentialName: maskedCredentialLabel(record),
      mark: <CredentialMark credential={{ provider: record.displayProvider, hint: file.name }} pluginLogos={pluginLogos} size={22} />,
      subscriptionPeriodKey: quotaSubscriptionPeriodKey(record.quota, nowMS),
    }
    : undefined;
  return (
    <m.article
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
      data-testid="oauth-credential-record"
      data-identity={record.key}
      data-file-name={file.name}
      data-auth-index={file.auth_index ?? ''}
      data-quota-focus-anchor={record.quota ? record.authIndex : undefined}
    >
      <header className={styles.head}>
        <span className={cn(styles.select, 'select-reveal')} data-hidden={isSelecting ? undefined : ''}>
          <SelectBox record={record} isSelected={isSelected} isBusy={facts.isBusy} actions={actions} />
        </span>
        <BrandTile className={styles.mark} size={28} role="img" aria-label={providerName} data-tip={providerName}>
          <CredentialMark credential={{ provider: record.displayProvider, hint: file.name }} pluginLogos={pluginLogos} size={18} />
        </BrandTile>
        <div className={styles.identity}>
          <CredentialName record={record} facts={facts} isRenaming={isRenaming} onRename={() => setIsRenaming(true)} onRenamed={() => setIsRenaming(false)} actions={actions} />
        </div>
        <CredentialSwitch record={record} facts={facts} actions={actions} className={styles.switch} />
      </header>

      <div className={styles.traits}>
        {/* Named as well as drawn: a mark that falls back to a neutral glyph says nothing of whose it is. */}
        <span className={styles.provider}>{providerName}</span>
        <CredentialTraits record={record} facts={facts} actions={actions} nowMS={nowMS} showResetError={false} />
      </div>

      <div className={styles.readings} data-quota-missing={!hasLines && metrics.length === 0 ? 'true' : undefined}>
        {/* The list's two tracks: the five-hour and weekly limits side by side, further limits under them. */}
        {hasLines && <QuotaLines lines={facts.quotaLines} provider={record.displayProvider} observedAtMS={record.quota?.observed_at_ms} isMuted={facts.isQuotaMuted} isRefreshing={facts.isRefreshing} nowMS={nowMS} owner={owner} />}
        {metrics.length > 0 && <QuotaMetrics metrics={metrics} isMuted={facts.isQuotaMuted} isStandalone={!hasLines} />}
        <CardResetSummary record={record} isMuted={facts.isQuotaMuted} isStandalone={!hasLines && metrics.length === 0} nowMS={nowMS} />
        {!hasLines && metrics.length === 0 && (
          <span className={styles.quiet}>{facts.explanation ?? t(missingQuotaFallbackKey(record, facts.isDisabled, 'card'))}</span>
        )}
      </div>

      <footer className={styles.foot}>
        <div className={styles['foot-state']}>
          <CredentialState record={record} facts={facts} actions={actions} nowMS={nowMS} />
        </div>
        {activity.buckets.length > 0 && (
          <span className={styles.activity} data-tip={t('omc.fleet_traffic_12h')}>
            <ActivitySpark buckets={activity.buckets} failures={activity.failures} label={t('omc.fleet_traffic_12h')} />
          </span>
        )}
        <div className={styles['foot-tools']}>
          <EditCredentialButton record={record} facts={facts} actions={actions} />
          <RefreshQuotaButton record={record} facts={facts} actions={actions} />
          <CredentialMenu record={record} facts={facts} actions={actions} onRename={() => setIsRenaming(true)} />
        </div>
      </footer>
    </m.article>
  );
}

const CARD_RESET_MAX_ROWS = 3;

/**
 * Compact flat reset rows on the card's own ground, below the quota tracks.
 * Shows individual credit/grant expiries soonest-first without nesting a panel inside the card.
 */
function CardResetSummary({ record, isMuted, isStandalone, nowMS }: {
  record: OAuthWorkspaceRecord;
  isMuted: boolean;
  isStandalone: boolean;
  nowMS: number;
}) {
  const t = useT();
  const codexCredits = record.quota?.reset_credits;
  const hasCodexCredits = (codexCredits?.available_count ?? 0) > 0;
  const orderedCredits = hasCodexCredits && codexCredits ? orderCodexResetCredits(codexCredits.credits) : [];
  const codexError = formatResetReadError(codexCredits?.error, t);

  const liveGrants = orderClaudeResetGrants(record.quota?.reset_grants, nowMS);
  const grantsError = formatResetReadError(record.quota?.reset_grants_error, t);

  const showCodex = orderedCredits.length > 0 || Boolean(codexError);
  const showClaude = liveGrants.length > 0 || Boolean(grantsError);
  if (!showCodex && !showClaude) return null;

  return (
    <div
      className={cn(styles['reset-summary'], isMuted && styles['reset-summary-muted'], isStandalone && styles['reset-summary-standalone'])}
      data-card-resets={showCodex ? 'codex' : 'claude'}
    >
      {showCodex && (
        <div className={styles['reset-block']}>
          {orderedCredits.length > 0 && (
            <>
              <div className={styles['reset-head']}>
                <span>{t('quota.reset_credits_title')}</span>
              </div>
              <div className={styles['reset-rows']}>
                {orderedCredits.slice(0, CARD_RESET_MAX_ROWS).map((credit, index) => {
                  const expiry = formatCodexResetCreditExpiry(credit, nowMS, t);
                  return (
                    <div
                      className={styles['reset-row']}
                      key={`${credit.id || 'credit'}-${index}`}
                      data-card-reset-credit={credit.id || String(index)}
                    >
                      <span className={styles['reset-label']}>{t('quota.reset_credit_item', { n: index + 1 })}</span>
                      <MetaLine className={styles['reset-value']}>
                        <span data-expired={expiry.isExpired ? 'true' : undefined}>{expiry.primary}</span>
                        {expiry.dateText && <span className={styles['reset-date']}>{expiry.dateText}</span>}
                      </MetaLine>
                    </div>
                  );
                })}
                {orderedCredits.length > CARD_RESET_MAX_ROWS && (
                  <span className={styles['reset-more']}>{t('quota.reset_more_count', { n: orderedCredits.length - CARD_RESET_MAX_ROWS })}</span>
                )}
              </div>
            </>
          )}
          {codexError && (
            <span className={styles['reset-error']} data-card-reset-error="codex">{codexError}</span>
          )}
        </div>
      )}

      {showClaude && (
        <div className={styles['reset-block']}>
          {liveGrants.length > 0 && (
            <>
              <div className={styles['reset-head']}>
                <span>{t('quota.resets_title')}</span>
              </div>
              <div className={styles['reset-rows']}>
                {liveGrants.slice(0, CARD_RESET_MAX_ROWS).map((grant) => {
                  const endText = grant.ends_at_ms
                    ? formatCountdown(grant.ends_at_ms, nowMS, t) ?? formatShortDateTime(grant.ends_at_ms)
                    : null;
                  return (
                    <div className={styles['reset-row']} key={grant.id} data-card-reset-grant={grant.id}>
                      <span className={styles['reset-label']} data-tip={grant.label} data-tip-overflow="">
                        {grant.label || t('quota.reset_grant_untitled')}
                      </span>
                      <MetaLine className={styles['reset-value']}>
                        <span>{t('quota.reset_grant_summary', { left: grant.resets_left, total: grant.resets_total })}</span>
                        {endText && <span className={styles['reset-date']}>{endText}</span>}
                      </MetaLine>
                    </div>
                  );
                })}
                {liveGrants.length > CARD_RESET_MAX_ROWS && (
                  <span className={styles['reset-more']}>{t('quota.reset_more_count', { n: liveGrants.length - CARD_RESET_MAX_ROWS })}</span>
                )}
              </div>
            </>
          )}
          {grantsError && (
            <span className={styles['reset-error']} data-card-reset-error="claude">{grantsError}</span>
          )}
        </div>
      )}
    </div>
  );
}
