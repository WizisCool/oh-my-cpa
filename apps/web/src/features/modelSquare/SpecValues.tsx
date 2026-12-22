import React from 'react';
import { cn } from '@/shared/lib/utils';
import { AudioOutlined, CheckOutlined, FileOutlined, FileTextOutlined, MinusOutlined, PictureOutlined, TypeOutlined, VideoOutlined } from '../../shared/components/icons';
import { useT } from '../../shared/i18n';
import { translateOr } from '../../shared/i18n/catalog';
import { REASONING_LABELS, type ReasoningMode } from './modelSpecs';
import styles from './SpecValues.module.css';

/** The modalities drawn with a glyph; one the catalog adds later reads as its own name. */
const MODALITY_ICONS: ReadonlyMap<string, React.FC> = new Map<string, React.FC>([
  ['text', TypeOutlined], ['image', PictureOutlined], ['audio', AudioOutlined], ['video', VideoOutlined], ['file', FileOutlined], ['pdf', FileTextOutlined],
]);

/** A reading nobody has given: said in words, so it is never taken for a "no" or a zero. */
export const NotGiven: React.FC = () => {
  const t = useT();
  return <span className={cn('glyph-label', styles.absent)} data-absent="">{t('models.unknown')}</span>;
};

export const Modalities: React.FC<{ values?: readonly string[] }> = ({ values }) => {
  const t = useT();
  if (!values) return <NotGiven />;
  return (
    <span className={styles.modalities}>
      {values.map(value => {
        const Icon = MODALITY_ICONS.get(value);
        return <span key={value} className={styles.modality}>{Icon && <Icon />}<span className="glyph-label">{translateOr(t, `models.modality.${value}`, value)}</span></span>;
      })}
    </span>
  );
};

export const Reasoning: React.FC<{ mode?: ReasoningMode }> = ({ mode }) => {
  const t = useT();
  return <Support isSupported={mode && mode !== 'none'}>{mode && t(REASONING_LABELS[mode])}</Support>;
};

export const Support: React.FC<{ isSupported?: boolean; absence?: string; children?: React.ReactNode }> = ({ isSupported, absence, children }) => {
  const t = useT();
  if (isSupported === undefined) return <NotGiven />;
  return (
    <span className={cn(styles.support, !isSupported && styles.absent)}>
      {isSupported ? <CheckOutlined className={styles.yes} /> : <MinusOutlined />}
      <span className="glyph-label">{isSupported ? children ?? t('models.supported') : absence ?? t('models.unsupported')}</span>
    </span>
  );
};
