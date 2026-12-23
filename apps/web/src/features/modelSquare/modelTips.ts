/** What a row of the list tells on demand: the limits its columns round or leave out, and who serves it. */
import type { TipCard, TipRow } from '../../shared/components/common/tipCard';
import type { TFunc } from '../../shared/i18n';
import { effortBadgeName } from '../../shared/theme/effortScale';
import type { ServingConnection } from './modelConnections';
import { formatCount, type ModelListing } from './modelListing';
import { REASONING_LABELS, specsOf } from './modelSpecs';

function effortsRow(label: string, efforts: readonly string[]): TipRow {
  return { label, efforts, value: efforts.map(effortBadgeName).join(', ') };
}

/** A model's limits and efforts, or nothing where no catalog describes it. */
export function specCard(listing: ModelListing, t: TFunc, heading?: string): TipCard | undefined {
  const { entry, contextWindow } = listing;
  if (entry.profiles.every(({ metadata }) => metadata === undefined)) return undefined;
  const { outputLimit, reasoning, efforts, defaultEffort } = specsOf(entry);
  const tokens = (label: string, value: number | undefined): TipRow => (value === undefined
    ? { label, value: t('models.unknown'), tone: 'muted' }
    : { label, value: formatCount(value), isFigure: true });
  return {
    heading,
    rows: [
      tokens(t('models.context_window'), contextWindow),
      tokens(t('models.output_limit'), outputLimit),
      ...(efforts && efforts.length > 0
        ? [effortsRow(t('models.reasoning_efforts'), efforts)]
        : reasoning ? [{ label: t('models.reasoning'), value: t(REASONING_LABELS[reasoning]), tone: reasoning === 'none' ? 'muted' as const : undefined }] : []),
      ...(defaultEffort ? [effortsRow(t('models.default_effort'), [defaultEffort])] : []),
    ],
  };
}

/**
 * The connections behind a row of marks, by name. Beside each stands what tells it from the others:
 * the model it is asked for where the call name leaves that unsaid, or else where it leads.
 */
export function connectionCard(served: readonly ServingConnection[], isRenamed: boolean): TipCard {
  return {
    rows: served.map(({ connection, upstreams }) => ({
      label: connection.name,
      mark: connection.mark,
      ...(isRenamed && upstreams.length > 0 ? { value: upstreams.join(', '), isMono: true } : { value: connection.origin, tone: 'muted' as const }),
    })),
  };
}
