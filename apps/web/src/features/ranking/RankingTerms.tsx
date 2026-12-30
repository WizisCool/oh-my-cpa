import React from 'react';
import { Checkbox } from '@/shared/components/ui/checkbox';
import { EmptyState } from '../../shared/components/common/EmptyState';
import { Fold } from '../../shared/components/common/Fold';
import { SectionHeading } from '../../shared/components/common/SectionHeading';
import { CheckOutlined, CloseOutlined } from '../../shared/components/icons';
import { useI18n } from '../../shared/i18n';
import type { MessageKey } from '../../shared/i18n/catalog';
import type { PreviewModelShare } from '../../shared/types/ranking';
import { RANKING_PROJECT_SLUG, RANKING_PROJECT_URL, RankingMark } from './RankingMark';
import { RankingPreviewRows } from './RankingPreviewModal';
import styles from './RankingPage.module.css';

const SENT: readonly MessageKey[] = [
  'ranking.terms.sent_usage',
  'ranking.terms.sent_requests',
  'ranking.terms.sent_profile',
  'ranking.terms.sent_client',
  'ranking.terms.sent_identity',
];

const WITHHELD: readonly MessageKey[] = [
  'ranking.terms.withheld_content',
  'ranking.terms.withheld_secrets',
  'ranking.terms.withheld_records',
  'ranking.terms.withheld_account',
];

const RULES: readonly { title: MessageKey; body: MessageKey }[] = [
  { title: 'ranking.terms.rule_genuine_title', body: 'ranking.terms.rule_genuine_body' },
  { title: 'ranking.terms.rule_inflate_title', body: 'ranking.terms.rule_inflate_body' },
  { title: 'ranking.terms.rule_identity_title', body: 'ranking.terms.rule_identity_body' },
];

function hostOf(serviceURL: string): string {
  try {
    return new URL(serviceURL).host;
  } catch {
    return serviceURL;
  }
}

export interface RankingTermsProps {
  serviceURL: string;
  /** Whether the deployment reports to the official service rather than one its operator set. */
  isDefaultService: boolean;
  isAgreed: boolean;
  onAgreedChange: (isAgreed: boolean) => void;
  isPreviewExpanded: boolean;
  previewShares: readonly PreviewModelShare[];
  isPreviewLoaded: boolean;
}

/**
 * What joining the board means, read at a glance before the GitHub authorization: where the
 * figures go, what leaves this deployment and what never does, and the rules a seat keeps. The
 * reader agrees before the next step opens.
 */
export const RankingTerms: React.FC<RankingTermsProps> = ({
  serviceURL,
  isDefaultService,
  isAgreed,
  onAgreedChange,
  isPreviewExpanded,
  previewShares,
  isPreviewLoaded,
}) => {
  const { t } = useI18n();
  return (
    <div className={styles['terms']} data-testid="ranking-terms">
      {/* Where the figures go and who runs it, before anything about what they are. */}
      <section className={styles['terms-section']} aria-labelledby="ranking-terms-destination">
        <SectionHeading level="label" id="ranking-terms-destination" title={t('ranking.terms.destination_heading')} />
        <div className={styles['terms-destination']}>
          <RankingMark size={32} />
          <div className={styles['terms-destination-text']}>
            {isDefaultService ? (
              <a
                className={styles['terms-destination-name']}
                href={RANKING_PROJECT_URL}
                target="_blank"
                rel="noopener noreferrer"
              >
                {RANKING_PROJECT_SLUG}
              </a>
            ) : (
              <span className={styles['terms-destination-name']}>{hostOf(serviceURL)}</span>
            )}
            <span className={styles['terms-destination-host']}>
              {t(isDefaultService ? 'ranking.terms.official' : 'ranking.terms.custom')}
            </span>
          </div>
        </div>
      </section>

      <section className={styles['terms-section']} aria-labelledby="ranking-terms-scope">
        <SectionHeading level="label" id="ranking-terms-scope" title={t('ranking.terms.scope_heading')} />
        <div className={styles['terms-scope']}>
          <div>
            <h4 className={styles['terms-scope-title']}>{t('ranking.terms.sent_heading')}</h4>
            <ul className={styles['terms-list']} data-kind="sent">
              {SENT.map((key) => (
                <li key={key}>
                  <span className={`${styles['terms-mark']} glyph-lead`} aria-hidden="true"><CheckOutlined /></span>
                  <span className="glyph-label">{t(key)}</span>
                </li>
              ))}
            </ul>
          </div>
          <div>
            <h4 className={styles['terms-scope-title']}>{t('ranking.terms.withheld_heading')}</h4>
            <ul className={styles['terms-list']} data-kind="withheld">
              {WITHHELD.map((key) => (
                <li key={key}>
                  <span className={`${styles['terms-mark']} glyph-lead`} aria-hidden="true"><CloseOutlined /></span>
                  <span className="glyph-label">{t(key)}</span>
                </li>
              ))}
            </ul>
          </div>
        </div>
        <Fold isOpen={isPreviewExpanded}>
          <div className={styles['terms-preview']}>
            {previewShares.length > 0 ? (
              <RankingPreviewRows shares={previewShares} />
            ) : isPreviewLoaded ? (
              <EmptyState size="compact" title={t('ranking.drawer.preview_empty')} />
            ) : null}
          </div>
        </Fold>
      </section>

      <section className={styles['terms-section']} aria-labelledby="ranking-terms-rules">
        <SectionHeading level="label" id="ranking-terms-rules" title={t('ranking.terms.rules_heading')} />
        <ul className={styles['terms-rules']}>
          {RULES.map((rule) => (
            <li key={rule.title}>
              <strong>{t(rule.title)}</strong>
              <span>{t(rule.body)}</span>
            </li>
          ))}
        </ul>
        <p className={styles['terms-penalty']}>{t('ranking.terms.penalty')}</p>
      </section>

      <Checkbox
        checked={isAgreed}
        onCheckedChange={(checked) => onAgreedChange(checked)}
        className={styles['terms-agree']}
        data-testid="ranking-terms-agree"
      >
        {t('ranking.terms.agree')}
      </Checkbox>
    </div>
  );
};
