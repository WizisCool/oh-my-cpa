import { Fragment } from 'react';

import { AppModal } from '../../../shared/components/common/AppModal';
import { MetaLine } from '../../../shared/components/common/MetaLine';
import { useT } from '../../../shared/i18n';
import type { ConfigSaveReview } from './configDiff';
import styles from './ConfigSaveDialog.module.css';

const ROW_ELEMENTS = { added: 'ins', removed: 'del', context: 'div' } as const;

interface ConfigSaveDialogProps {
  review: ConfigSaveReview | null;
  onCancel: () => void;
}

export function ConfigSaveDialog({ review, onCancel }: ConfigSaveDialogProps) {
  const t = useT();
  if (!review) return null;
  const { hunks, added, removed } = review.diff;

  return (
    <AppModal
      open
      size="large"
      title={t('cfg.source_save_confirm')}
      description={review.description}
      footerStart={
        <MetaLine className="tabular-nums">
          <span className={styles['added']}>+{added}</span>
          <span className={styles['removed']}>−{removed}</span>
        </MetaLine>
      }
      okText={t('common.save')}
      onOk={review.confirm}
      onCancel={onCancel}
    >
      <div className={styles['diff']}>
        {hunks.map((lines, index) => (
          <Fragment key={index}>
            {index > 0 && <div className={styles['gap']} aria-hidden="true" />}
            {lines.map(({ kind, oldLine, newLine, text }, i) => {
              const Row = ROW_ELEMENTS[kind];
              return (
                <Row key={i} className={styles['line']}>
                  <span className={styles['number']}>{oldLine}</span>
                  <span className={styles['number']}>{newLine}</span>
                  <span className={styles['sign']} aria-hidden="true" />
                  <code className={styles['text']}>{text}</code>
                </Row>
              );
            })}
          </Fragment>
        ))}
      </div>
    </AppModal>
  );
}
