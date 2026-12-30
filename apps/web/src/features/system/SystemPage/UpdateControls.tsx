import React from 'react';
import { Button } from '@/shared/components/ui/button';
import { InfoCircleOutlined, LinkOutlined, UpgradeOutlined } from '../../../shared/components/icons';
import { ConfirmAction } from '../../../shared/components/common/ConfirmAction';
import { CopyButton } from '../../../shared/components/common/CopyButton';
import { SectionHeading } from '../../../shared/components/common/SectionHeading';
import { StageProgress } from '../../../shared/components/common/StageProgress';
import { Notice } from '../../../shared/components/feedback';
import { useT } from '../../../shared/i18n';
import type { SystemProductVersion, SystemUpdaterResponse } from '../../../shared/types/system';
import { UPDATE_STAGE_ORDER } from './versionPresentation';
import type { UpdateOffer } from './versionPresentation';
import styles from '../SystemPage.module.css';

/** Run on the Docker host; `-u 0` because the socket it mounts belongs to root. */
export const UPDATER_INSTALL_COMMAND = 'docker run --rm --pull always -u 0 -v /var/run/docker.sock:/var/run/docker.sock wiziscool/oh-my-cpa:latest updater install';
const UPDATER_GUIDE_URL = 'https://github.com/WizisCool/oh-my-cpa/blob/main/docs/install/upgrade.md#enabling-console-updates-on-an-existing-deployment';

interface UpdateActionProps {
  version: SystemProductVersion;
  productTitle: string;
  offer: UpdateOffer;
  /** The request that starts this product's update has not been answered yet. */
  isSubmitting: boolean;
  onUpdate: () => void;
}

/**
 * The button that replaces a running container. It keeps one label through every state and asks
 * once before acting, because what it interrupts differs by product and is said in the question.
 */
export const UpdateAction: React.FC<UpdateActionProps> = ({ version, productTitle, offer, isSubmitting, onUpdate }) => {
  const t = useT();
  if (offer.kind !== 'available' && offer.kind !== 'running') return null;
  const isRunning = offer.kind === 'running';
  const isHeld = offer.kind === 'available' && offer.isBusy;
  const isConsole = version.product === 'omc';
  return (
    <ConfirmAction
      title={t(isConsole ? 'sys.update_confirm_omc_title' : 'sys.update_confirm_cpa_title', { version: version.latest_version })}
      description={<div className={styles['update-confirm']}>{t(isConsole ? 'sys.update_confirm_omc_desc' : 'sys.update_confirm_cpa_desc')}</div>}
      confirmLabel={t('sys.update_now')}
      onConfirm={onUpdate}
      disabled={isRunning || isHeld || isSubmitting}
    >
      <Button
        variant="primary"
        size="sm"
        className={styles['update-action']}
        icon={<UpgradeOutlined />}
        loading={isRunning || isSubmitting}
        disabled={isHeld}
        aria-label={t('sys.update_now_named', { product: productTitle, version: version.latest_version })}
        data-testid="sys-apply-update"
      >
        {t('sys.update_now')}
      </Button>
    </ConfirmAction>
  );
};

/**
 * Where a running replacement has got to: the updater's own four stages, read as the stage in
 * words over a bar. It is one small control tall, so it stands in the action row it belongs to.
 */
export const UpdateProgress: React.FC<{ offer: UpdateOffer }> = ({ offer }) => {
  const t = useT();
  if (offer.kind !== 'running') return null;
  return (
    <StageProgress
      className={styles['update-progress']}
      role="status"
      data-testid="sys-update-stage"
      total={UPDATE_STAGE_ORDER.length}
      current={UPDATE_STAGE_ORDER.indexOf(offer.stage)}
      label={t(offer.stageKey)}
    />
  );
};

/**
 * Why this product is not updated from the page. A quiet mark rather than a warning: a pinned
 * image or a container that lives elsewhere is an operator's decision, not a fault, and the
 * sentence says which one it is.
 */
export const UpdateBlockedReason: React.FC<{ offer: UpdateOffer }> = ({ offer }) => {
  const t = useT();
  if (offer.kind !== 'blocked') return null;
  return (
    <div className={styles['update-blocked']} data-testid="sys-update-blocked">
      <span className={`${styles['update-blocked-icon']} glyph-lead`} aria-hidden="true"><InfoCircleOutlined /></span>
      <span className="glyph-label">{t(offer.reasonKey, { image: offer.image })}</span>
    </div>
  );
};

/**
 * What stands between this deployment and updating from the page, when it is something the
 * operator can act on. A native install, a disabled updater and the demonstration draw nothing:
 * there is no step to offer them.
 */
export const UpdaterSetup: React.FC<{ updater: SystemUpdaterResponse | undefined }> = ({ updater }) => {
  const t = useT();
  if (updater?.state === 'rejected') {
    return <Notice tone="warning" className={styles['check-alert']} title={t('sys.updater_rejected')} data-testid="sys-updater-rejected" />;
  }
  if (updater?.state !== 'not_installed') return null;
  return (
    <section className={styles['updater-setup']} aria-label={t('sys.updater_install_title')} data-testid="sys-updater-setup">
      <SectionHeading
        level="group"
        title={t('sys.updater_install_title')}
        description={(
          <>
            {t('sys.updater_install_desc')}{' '}
            <a href={UPDATER_GUIDE_URL} target="_blank" rel="noopener noreferrer" className={styles['repo-link']}>
              <span className="glyph-label">{t('sys.updater_install_guide')}</span> <LinkOutlined />
            </a>
          </>
        )}
      />
      <div className={styles['updater-command']}>
        <code>{UPDATER_INSTALL_COMMAND}</code>
        <CopyButton text={UPDATER_INSTALL_COMMAND} label={t('sys.updater_install_copy')} />
      </div>
    </section>
  );
};
