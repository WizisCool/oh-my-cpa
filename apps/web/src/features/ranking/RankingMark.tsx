import React from 'react';
import { useI18n } from '../../shared/i18n';
import styles from './RankingPage.module.css';

/** The ranking service's home, which the attribution links to. */
export const RANKING_PROJECT_URL = 'https://github.com/router-for-me/cpa-usage-ranking';
export const RANKING_PROJECT_NAME = 'CPA-Usage-Ranking';
/** The repository's own spelling, as GitHub names it under the upstream organization. */
export const RANKING_PROJECT_SLUG = 'router-for-me/cpa-usage-ranking';

/**
 * The CPA Usage Ranking mark (MIT, `shared/assets/ranking-logo.svg` in its repository): three rising bars
 * and a pulse dot, in the project's own colours. It is a brand mark, so it keeps its artwork in
 * both modes rather than taking the console's tokens.
 */
export const RankingMark: React.FC<{ size?: number; className?: string }> = ({ size = 16, className }) => {
  const id = React.useId().replace(/:/g, '');
  return (
    <svg width={size} height={size} viewBox="0 0 128 128" fill="none" aria-hidden="true" className={className}>
      <defs>
        <linearGradient id={`${id}-low`} x1="20" y1="68" x2="20" y2="112" gradientUnits="userSpaceOnUse">
          <stop stopColor="#FBA992" />
          <stop offset="1" stopColor="#F48768" />
        </linearGradient>
        <linearGradient id={`${id}-mid`} x1="52" y1="42" x2="52" y2="112" gradientUnits="userSpaceOnUse">
          <stop stopColor="#F78666" />
          <stop offset="1" stopColor="#EC623D" />
        </linearGradient>
        <linearGradient id={`${id}-high`} x1="84" y1="14" x2="84" y2="112" gradientUnits="userSpaceOnUse">
          <stop stopColor="#F36D47" />
          <stop offset="1" stopColor="#DC4720" />
        </linearGradient>
        <linearGradient id={`${id}-dot`} x1="102" y1="93" x2="118" y2="111" gradientUnits="userSpaceOnUse">
          <stop stopColor="#A67FF5" />
          <stop offset="1" stopColor="#8250D5" />
        </linearGradient>
      </defs>
      <rect x="9" y="68" width="22" height="44" rx="7" fill={`url(#${id}-low)`} />
      <rect x="41" y="42" width="22" height="70" rx="7" fill={`url(#${id}-mid)`} />
      <rect x="73" y="14" width="22" height="98" rx="7" fill={`url(#${id}-high)`} />
      <circle cx="110" cy="102" r="10" fill={`url(#${id}-dot)`} />
    </svg>
  );
};

/** Stands in for the service's name while the credit line is split around it. */
const NAME_SLOT = '\u0000';

/**
 * The standings' credit line, closing the board the way a table credits its data: the service's mark
 * and its name, linked to the source. The sentence comes from the catalog whole, so each language
 * keeps its own word order around the name.
 */
export const RankingAttribution: React.FC = () => {
  const { t } = useI18n();
  const [before = '', after = ''] = t('ranking.attribution', { name: NAME_SLOT }).split(NAME_SLOT);
  return (
    <a
      className={styles['attribution']}
      href={RANKING_PROJECT_URL}
      target="_blank"
      rel="noopener noreferrer"
      data-testid="ranking-attribution"
    >
      <RankingMark size={12} className={styles['attribution-mark']} />
      <span className="glyph-label">
        {before}
        <span className={styles['attribution-name']}>{RANKING_PROJECT_NAME}</span>
        {after}
      </span>
    </a>
  );
};
