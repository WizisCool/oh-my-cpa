import React from 'react';
import { cn } from '@/shared/lib/utils';
import { AppModal } from '../../shared/components/common/AppModal';
import { CopyButton } from '../../shared/components/common/CopyButton';
import { InfoHint } from '../../shared/components/common/InfoHint';
import { Switch } from '../../shared/components/common/Switch';
import { useT } from '../../shared/i18n';
import type { MessageKey } from '../../shared/i18n/catalog';
import type { ModelLedger } from '../../shared/types/modelSquareLedger';
import { formatContextWindow, formatCount, formatPriceSpan, type ModelListing } from './modelListing';
import { ModelGlyph, modelIconOf } from './ModelMarks';
import { compareListings, type ComparisonCell, type ComparisonKey, type ReasoningMode } from './modelSpecs';
import { Modalities, NotGiven, Reasoning, Support } from './SpecValues';
import styles from './ModelCompare.module.css';

const ROW_LABELS: Readonly<Record<ComparisonKey, MessageKey>> = {
  context: 'models.context_window',
  output_limit: 'models.output_limit',
  input_price: 'models.input_price',
  output_price: 'models.output_price',
  inputs: 'models.input_modalities',
  outputs: 'models.output_modalities',
  reasoning: 'models.reasoning',
  tools: 'models.tool_call',
  structured: 'models.structured_output',
  knowledge: 'models.knowledge',
  weights: 'models.can.open',
  requests: 'models.requests_24h',
};

export interface ModelCompareProps {
  open: boolean;
  listings: readonly ModelListing[];
  ledger: ModelLedger;
  modelIcons: Record<string, string>;
  onClose: () => void;
}

/**
 * The chosen names side by side. What they share steps back, so the eye lands on what sets them
 * apart; the longest window and the lowest price are set in weight, never in colour alone.
 */
export const ModelCompare: React.FC<ModelCompareProps> = ({ open, listings, ledger, modelIcons, onClose }) => {
  const t = useT();
  const [isDifferenceOnly, setIsDifferenceOnly] = React.useState(false);
  const rows = React.useMemo(() => (open ? compareListings(listings, ledger.entryFor) : []), [ledger, listings, open]);
  const shown = isDifferenceOnly ? rows.filter(row => !row.isSame) : rows;
  return (
    <AppModal
      open={open}
      onCancel={onClose}
      size="wide"
      title={t('models.compare_title')}
      footer={null}
      destroyOnHidden
      data-testid="model-compare"
    >
      <label className={styles.option}><Switch checked={isDifferenceOnly} onChange={setIsDifferenceOnly} aria-label={t('models.compare_differences')} /><span>{t('models.compare_differences')}</span></label>
      <div className={styles.scroller}>
        <table className={styles.table} style={{ '--compare-count': listings.length } as React.CSSProperties}>
          <thead>
            <tr>
              <td />
              {listings.map(listing => (
                <th key={listing.identity} scope="col">
                  <span className={styles.head}>
                    <ModelGlyph iconId={modelIconOf(listing, modelIcons)} isMixed={listing.entry.profiles.length > 1} size={18} />
                    <code>{listing.identity}</code>
                    <CopyButton text={listing.identity} label={t('models.copy_named', { model: listing.identity })} />
                  </span>
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {shown.map(row => (
              <tr key={row.key} data-same={row.isSame || undefined}>
                <th scope="row">
                  <span className={styles.label}><span className="glyph-label">{t(ROW_LABELS[row.key])}</span>{(row.key === 'input_price' || row.key === 'output_price') && <InfoHint content={t('models.per_million')} target={t(ROW_LABELS[row.key])} />}</span>
                </th>
                {row.cells.map((cell, index) => (
                  <td key={listings[index].identity} className={cn(cell.isBest && styles.best)}><CellValue row={row.key} cell={cell} /></td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
        {shown.length === 0 && <p className={styles.alike}>{t('models.compare_alike')}</p>}
      </div>
    </AppModal>
  );
};

const CellValue: React.FC<{ row: ComparisonKey; cell: ComparisonCell }> = ({ row, cell: { value } }) => {
  const t = useT();
  if (value === undefined) return <NotGiven />;
  if (row === 'weights') return <Support isSupported={value === true} absence={t('models.weights_closed')}>{t('models.weights_open')}</Support>;
  if (typeof value === 'boolean') return <Support isSupported={value} />;
  if (typeof value === 'object' && 'min' in value) return <>{formatPriceSpan(value)}</>;
  if (typeof value === 'object') return value.length > 0 ? <Modalities values={value} /> : <NotGiven />;
  if (row === 'reasoning') return <Reasoning mode={value as ReasoningMode} />;
  if (typeof value === 'string') return <>{value}</>;
  if (row === 'context' || row === 'output_limit') return <>{formatContextWindow(value)}</>;
  return <>{formatCount(value)}</>;
};
