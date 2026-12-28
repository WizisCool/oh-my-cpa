import { useState } from 'react';
import { Button } from '@/shared/components/ui/button';
import { formatErrorCode } from '../../../shared/utils/format';
import { useMutation } from '@tanstack/react-query';
import { cn } from '@/shared/lib/utils';
import { api, apiErrorCode, describeError } from '../../../shared/api/client';
import { useT } from '../../../shared/i18n';
import type { ManagementAuthFile } from '../../../shared/types/managementAuthFile';
import { formatGatewayTimestamp } from '../../../shared/utils/time';
import { SectionHeading } from '../../../shared/components/common/SectionHeading';
import { StatusLabel } from '../../../shared/components/common/StatusLabel';
import { Notice, useConfirmModal, useToast } from '../../../shared/components/feedback';
import { CheckOutlined } from '../../../shared/components/icons';
import {
  isVerificationNotApplied,
  renewalDetail,
  renewalLabel,
  renewalTone,
  VERIFICATION_OUTCOME_MESSAGES,
  VERIFICATION_OUTCOME_TONES,
  verificationOutcomeFromError,
  verificationOutcomeFromResult,
  type VerificationOutcome,
} from './credentialRecovery';
import styles from './CredentialRecoveryPanel.module.css';


/** One piece of evidence: confirmed, refuted, or not yet observed at all. */
function EvidenceStep({ title, value, hint, action }: {
  title: string;
  value: boolean | undefined;
  hint?: string;
  action?: React.ReactNode;
}) {
  const t = useT();
  const evidence = value === undefined ? 'unknown' : value ? 'confirmed' : 'unconfirmed';
  return <li className={cn(styles['step'], styles[`is-${evidence}`])}>
    <span className={styles['step-marker']} aria-hidden="true">{value && <CheckOutlined />}</span>
    <div className={styles['step-body']}>
      <span className={styles['step-title']}>{title}</span>
      <span className={styles['step-state']}>{t(`recovery.${evidence}`)}</span>
      {hint && <span className={`text-muted-foreground ${styles['hint']}`}>{hint}</span>}
    </div>
    {action}
  </li>;
}

function verificationTargetKey(name: string, authIndex?: string): string {
  return `${name}\0${authIndex ?? ''}`;
}

export function CredentialRecoveryPanel({ file, canEdit, onRecover, onChanged }: {
  file: ManagementAuthFile;
  canEdit: boolean;
  onRecover?: () => void;
  onChanged: () => void;
}) {
  const t = useT();
  const modal = useConfirmModal();
  const toast = useToast();
  const targetKey = verificationTargetKey(file.name, file.auth_index);
  const [lastOutcome, setLastOutcome] = useState<{ target: string; outcome: VerificationOutcome } | null>(null);
  const activeOutcome = lastOutcome?.target === targetKey && !file.inference_verified ? lastOutcome.outcome : null;
  const verification = useMutation({
    mutationFn: (target: { name: string; authIndex?: string }) => api.verifyManagementAuthFile(target.name, target.authIndex),
    onMutate: () => setLastOutcome(null),
    onSuccess: (result, target) => {
      const outcome = verificationOutcomeFromResult(result);
      setLastOutcome({ target: verificationTargetKey(target.name, target.authIndex), outcome });
      const message = t(VERIFICATION_OUTCOME_MESSAGES[outcome]);
      if (VERIFICATION_OUTCOME_TONES[outcome] === 'success') toast.success(message);
      else toast.warning(message);
    },
    onError: (error, target) => {
      const outcome = verificationOutcomeFromError(error);
      setLastOutcome({ target: verificationTargetKey(target.name, target.authIndex), outcome });
      const key = VERIFICATION_OUTCOME_MESSAGES[outcome];
      if (VERIFICATION_OUTCOME_TONES[outcome] === 'warning') toast.warning(t(key));
      else {
        const msg = apiErrorCode(error) === 'sandbox_reset' ? t('recovery.verify_sandbox_reset') : describeError(error);
        toast.error(t(key, { msg }));
      }
    },
    onSettled: onChanged,
  });
  const isBlocked = !canEdit || !file.recovery_supported;
  const timestamp = (value: string | undefined) => value ? formatGatewayTimestamp(value) : t('recovery.unknown');
  const verify = () => modal.confirm({
    title: t('recovery.verify'),
    content: t('recovery.verify_warning', { name: file.display_name || file.name }),
    okText: t('recovery.verify'), cancelText: t('common.cancel'),
    onOk: () => verification.mutateAsync({ name: file.name, authIndex: file.auth_index }).then(
      () => undefined,
      // Mutation callbacks report failure and refresh evidence; retire this confirmation either way.
      () => undefined,
    ),
  });
  return <section className={styles['panel']} aria-label={t('recovery.title')} data-testid="credential-recovery">
    <SectionHeading title={t('recovery.title')} description={t('recovery.description')} />
    {!file.recovery_supported && <Notice tone="info" title={t('recovery.unknown')} description={t('recovery.upgrade_required')} />}

    {/* The status leads: whether CPA can keep this credential alive without the operator. */}
    <div className={styles['status']}>
      <div className={styles['status-head']}>
        <StatusLabel tone={renewalTone(file)} className={styles['status-headline']}>{t(renewalLabel(file))}</StatusLabel>
        <span className={`text-muted-foreground ${styles['status-detail']}`}>{t(renewalDetail(file))}</span>
      </div>
      <dl className={styles['status-facts']}>
        <div><dt>{t('recovery.last_refreshed')}</dt><dd className="tabular-nums">{timestamp(file.last_refresh)}</dd></div>
        <div><dt>{t('recovery.access_expires')}</dt><dd className="tabular-nums">{timestamp(file.access_token_expires_at)}</dd></div>
        <div><dt>{t('recovery.next_refresh')}</dt><dd className="tabular-nums">{timestamp(file.next_refresh_after)}</dd></div>
        {file.refresh_error && <div>
          <dt>{t('recovery.refresh_error')}</dt>
          <dd className="terminal-mono"><span className={styles['fact-error']}>{formatErrorCode({ code: file.refresh_error.code, status: file.refresh_error.http_status })}</span></dd>
        </div>}
      </dl>
    </div>

    {/* Quota blocking is CPA's current stage, not evidence: it outranks confirmed inference,
        so it is stated beside the status instead of overwriting a verified step. */}
    {file.recovery_stage === 'quota_blocked' && <Notice tone="warning" title={t('recovery.quota_blocked')} description={t('recovery.quota_blocked_hint')} />}
    {isVerificationNotApplied(activeOutcome) && (
      <Notice
        tone="warning"
        title={t('recovery.verify_not_applied')}
        description={t('recovery.verify_not_applied_hint')}
        onClose={() => setLastOutcome(null)}
        data-testid="credential-verify-not-applied"
      />
    )}

    <div className={styles['block']}>
      <SectionHeading level="label" as="h4" title={t('recovery.progress')} />
      {/* Once inference is confirmed, verifying again would spend tokens to relearn a known fact. */}
      <ol className={styles['steps']}>
        <EvidenceStep title={t('recovery.adopted')} value={file.adopted} />
        <EvidenceStep
          title={t('recovery.inference')}
          value={file.inference_verified}
          hint={file.inference_verified ? undefined : t('recovery.inference_hint')}
          action={file.inference_verified ? undefined : <Button size="sm" disabled={isBlocked} loading={verification.isPending} data-credential-verify onClick={verify}>
            {t('recovery.verify_now')}
          </Button>}
        />
        <EvidenceStep title={t('recovery.renewal')} value={file.renewal_verified} />
      </ol>
    </div>

    {onRecover && <div className={styles['block']}>
      <SectionHeading level="label" as="h4" title={t('recovery.sign_in')} />
      <div className={styles['recover']}>
        <span className={`text-muted-foreground ${styles['hint']}`}>{t('recovery.recover_hint')}</span>
        <Button variant={file.requires_sign_in ? 'primary' : 'secondary'} disabled={isBlocked} onClick={onRecover} data-credential-recover>
          {t('recovery.recover')}
        </Button>
      </div>
    </div>}
  </section>;
}
