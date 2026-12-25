import React from 'react';
import type { ToolApprovalResponse } from '@assistant-ui/react';
import { Button } from '@/shared/components/ui/button';
import { PasswordInput } from '@/shared/components/ui/input';
import { ParagraphPlaceholder } from '../../../shared/components/common/ContentPlaceholder';
import { CopyButton } from '../../../shared/components/common/CopyButton';
import { Kbd } from '../../../shared/components/common/Kbd';
import { Tag } from '../../../shared/components/common/Tag';
import { Tooltip } from '../../../shared/components/common/Tooltip';
import { ArrowRightOutlined, LinkOutlined } from '../../../shared/components/icons';
import { CodeBlock } from '../../../shared/components/workspace/ModelMarkdown';
import workspace from '../../../shared/components/workspace/Workspace.module.css';
import { useI18n } from '../../../shared/i18n';
import { capabilityDescription, capabilityTitle } from '../../../shared/i18n/capabilities';
import { translateOr } from '../../../shared/i18n/catalog';
import { useShortcut } from '../../../shared/keyboard/shortcuts';
import { toBrowserTime } from '../../../shared/types/serverClock';
import { createVisibleClock } from '../../../shared/types/visibleClock';
import { failureCode, startOperationOAuth } from '../api';
import { changeRows, failureKey } from '../state';
import type { Capability, Operation } from '../state';
import styles from '../AgentPage.module.css';

export interface ApprovalCardProps {
  operation: Operation | undefined;
  capability?: Capability;
  /**
   * `consent` is the card on the authorization screen, which states the request and its permission
   * itself: the card then carries only the preview, the private input and the decision.
   */
  variant?: 'inline' | 'consent';
  /** The framework's approval response; resolves once the decision is recorded. */
  respond: (response: ToolApprovalResponse) => Promise<void>;
}

/** A sign-in page is a web page; an address of any other scheme is not opened. */
function isWebURL(address: string): boolean {
  return /^https?:\/\//i.test(address);
}

/** Under this much left, the countdown is exact and takes the warning ink. */
const LAST_MINUTE_SECONDS = 60;
const clock = createVisibleClock(1000);

/**
 * Seconds a request has left, or undefined when it never expires. Whole minutes until the last one,
 * so a card that waits an hour is not redrawn every second of it.
 */
function useSecondsLeft(expiresAtMS: number | undefined): number | undefined {
  const deadline = expiresAtMS ? toBrowserTime(expiresAtMS) : undefined;
  return React.useSyncExternalStore(clock.subscribe, () => {
    if (deadline === undefined) return undefined;
    const seconds = Math.max(0, Math.ceil((deadline - clock.getActiveSnapshot()) / 1000));
    return seconds > LAST_MINUTE_SECONDS ? Math.ceil(seconds / 60) * 60 : seconds;
  });
}

/**
 * The agent asking to change something, decided where the call is.
 *
 * One allow-or-deny decision, bound on the server to the revision the preview was read
 * at, which is what makes one click safe: a target that changed in between is refused, not
 * overwritten. The card sits in the transcript under the call that raised it, so the answer the
 * operator is deciding about stays in view instead of behind a modal. Private input - a credential,
 * an OAuth hand-off - is collected here and goes only to the decision endpoint; deciding continues
 * the run without a separate step.
 */
export function ApprovalCard({ operation, ...props }: ApprovalCardProps) {
  if (!operation) {
    return (
      <div className={styles['approval']} data-testid="agent-authorization">
        <ParagraphPlaceholder rows={2} />
      </div>
    );
  }
  return <PreparedApproval operation={operation} {...props} />;
}

function PreparedApproval({ operation, capability, variant = 'inline', respond }: ApprovalCardProps & { operation: Operation }) {
  const { t } = useI18n();
  const cardRef = React.useRef<HTMLElement>(null);
  const [secret, setSecret] = React.useState('');
  const [oauth, setOAuth] = React.useState<{ url: string; user_code: string }>();
  const [pendingAction, setPendingAction] = React.useState<'approve' | 'reject' | 'oauth' | ''>('');
  const [error, setError] = React.useState('');
  const secondsLeft = useSecondsLeft(operation.expires_at_ms);

  const permission = operation.permission ?? capability?.permission ?? 'write';
  const isDestructive = permission === 'destructive';
  const isConsent = variant === 'consent';
  const isExpired = secondsLeft === 0;
  const blockedReason = isExpired
    ? t('agent.decision.expired')
    : operation.human_input === 'secret' && !secret
      ? t('agent.decision.secret_first')
      : operation.human_input === 'oauth' && !oauth
        ? t('agent.decision.oauth_first')
        : undefined;
  const canApprove = !pendingAction && !blockedReason;

  const decide = async (approve: boolean) => {
    if (pendingAction) return;
    setPendingAction(approve ? 'approve' : 'reject');
    setError('');
    try {
      await respond(approve && operation.human_input === 'secret' ? { approved: true, text: secret } : { approved: approve });
      setSecret('');
    } catch (cause) {
      setError(failureCode(cause));
    } finally {
      setPendingAction('');
    }
  };

  // The key decides this card only while the reader is in it: a page can hold more than one thing
  // that waits, and the composer sends with a key of its own.
  useShortcut('mod+enter', event => {
    if (!canApprove || !cardRef.current?.contains(document.activeElement)) return;
    event.preventDefault();
    void decide(true);
  }, !isConsent);

  const startOAuth = async () => {
    if (pendingAction) return;
    setPendingAction('oauth');
    setError('');
    // Opened while the click still counts as the reader's, and pointed at the provider once its
    // address is known: a tab opened after the request returns is a blocked popup.
    const tab = window.open('about:blank', '_blank');
    if (tab) tab.opener = null;
    try {
      const flow = await startOperationOAuth(operation.id);
      setOAuth(flow);
      if (isWebURL(flow.url)) tab?.location.replace(flow.url);
      else tab?.close();
    } catch (cause) {
      tab?.close();
      setError(failureCode(cause));
    } finally {
      setPendingAction('');
    }
  };

  const approveButton = (
    <Button
      variant="primary"
      danger={isDestructive}
      loading={pendingAction === 'approve'}
      disabled={!canApprove}
      onClick={() => void decide(true)}
    >
      {t('agent.approve')}
    </Button>
  );

  return (
    <section
      ref={cardRef}
      className={styles['approval']}
      data-destructive={isDestructive || undefined}
      data-variant={variant}
      data-testid="agent-authorization"
      data-approval-id={operation.id}
      aria-label={t('agent.operation.title')}
      tabIndex={-1}
    >
      {!isConsent && (
        <header className={styles['approval-head']}>
          <span className={styles['approval-title']}>{capabilityTitle(operation.capability, t)}</span>
          <Tag tone={isDestructive ? 'danger' : 'warn'}>{translateOr(t, `agent.permission.${permission}`, permission)}</Tag>
          {secondsLeft !== undefined && (
            <span className={styles['approval-expiry']} data-urgent={secondsLeft <= LAST_MINUTE_SECONDS || undefined} data-testid="agent-authorization-expiry">
              {isExpired
                ? t('agent.decision.expired')
                : secondsLeft <= LAST_MINUTE_SECONDS
                  ? t('agent.decision.expires_seconds', { count: secondsLeft })
                  : t('agent.decision.expires_minutes', { count: secondsLeft / 60 })}
            </span>
          )}
        </header>
      )}
      <OperationPreview operation={operation} capability={capability} />
      {isDestructive && <p className={styles['approval-irreversible']}>{t('agent.operation.irreversible')}</p>}
      {operation.human_input === 'secret' && (
        <div className={workspace['field']}>
          <label className={workspace['field-label']} htmlFor={`secret-${operation.id}`}>{t('agent.private_input')}</label>
          <PasswordInput
            id={`secret-${operation.id}`}
            autoComplete="new-password"
            aria-describedby={`secret-hint-${operation.id}`}
            value={secret}
            onChange={event => setSecret(event.target.value)}
          />
          <p id={`secret-hint-${operation.id}`} className={styles['approval-secret-hint']}>{t('agent.decision.secret_hint')}</p>
        </div>
      )}
      {operation.human_input === 'oauth' && (
        <ol className={styles['oauth-steps']}>
          <li><div className={styles['oauth-step']}>
            <span>{t('agent.decision.oauth_open')}</span>
            {oauth && isWebURL(oauth.url) ? (
              <Button size="sm" icon={<LinkOutlined />} render={<a href={oauth.url} target="_blank" rel="noopener noreferrer" />}>{t('agent.decision.oauth_reopen')}</Button>
            ) : (
              <Button size="sm" icon={<LinkOutlined />} loading={pendingAction === 'oauth'} disabled={!!pendingAction || isExpired} onClick={() => void startOAuth()}>{t('agent.decision.oauth_start')}</Button>
            )}
          </div></li>
          {oauth?.user_code && (
            <li><div className={styles['oauth-step']}>
              <span>{t('agent.decision.oauth_code')}</span>
              <code className={styles['oauth-code']}>{oauth.user_code}</code>
              <CopyButton text={oauth.user_code} label={t('agent.decision.oauth_copy')} />
            </div></li>
          )}
          <li><div className={styles['oauth-step']}>{t('agent.decision.oauth_approve')}</div></li>
        </ol>
      )}
      {error && (
        <div className={styles['failure']} role="alert">
          <span>{t(failureKey(error))}</span>
          <code>{error}</code>
        </div>
      )}
      <footer className={styles['operation-actions']} data-testid="agent-authorization-actions">
        <Button disabled={!!pendingAction} loading={pendingAction === 'reject'} onClick={() => void decide(false)}>{t('agent.reject')}</Button>
        {blockedReason
          ? <Tooltip title={blockedReason}>{approveButton}</Tooltip>
          : isConsent ? approveButton : <Tooltip title={<Kbd keys="mod+enter" />}>{approveButton}</Tooltip>}
      </footer>
    </section>
  );
}

/**
 * What a prepared operation will change: the capability's sentence, its target, and each field with
 * what it holds now beside what it will hold. What does not read as fields stays a JSON document.
 *
 * The authorization screen keeps drawing it after the decision, so an outcome is always read
 * beside the change it is the outcome of.
 */
export function OperationPreview({ operation, capability }: { operation: Operation; capability?: Capability }) {
  const { t } = useI18n();
  const { rows, details } = changeRows(operation.preview.changes);
  const description = capabilityDescription(operation.capability, capability?.description ?? '', t);
  return (
    <>
      {description && <p className={styles['approval-description']}>{description}</p>}
      <dl className={styles['operation-fields']}>
        <div className={styles['operation-field-row']}>
          <dt>{t('agent.operation.target')}</dt>
          <dd><code>{operation.preview.target}</code></dd>
        </div>
        {rows.map(row => (
          <div key={row.field} className={styles['operation-field-row']}>
            <dt><code>{row.field}</code></dt>
            <dd>
              {row.before === undefined ? row.after : (
                <span className={styles['change']}>
                  <del className={styles['change-before']}>{row.before}</del>
                  <ArrowRightOutlined className={`rtl-mirror ${styles['change-arrow']}`} aria-hidden="true" />
                  <ins className={styles['change-after']}>{row.after}</ins>
                </span>
              )}
            </dd>
          </div>
        ))}
      </dl>
      {details !== undefined && (
        <CodeBlock lang="json" block>{JSON.stringify(details, null, 2)}</CodeBlock>
      )}
    </>
  );
}
