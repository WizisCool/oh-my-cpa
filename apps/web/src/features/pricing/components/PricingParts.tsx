import type { MessageKey } from '../../../shared/i18n/catalog';
import { MetaLine } from '../../../shared/components/common/MetaLine';
import { LIST_PRICE_TAG, endpointProvenance } from '../../../shared/types/pricingDisplay';
import { joinPhrases } from '../../../shared/utils/format';
import { useTimeZone } from '../../../shared/utils/TimeZoneProvider';
import React from 'react';
import { TimeRangeField } from '@/shared/components/ui/time-picker';
import { Button } from '@/shared/components/ui/button';
import { Input } from '@/shared/components/ui/input';
import { Checkbox } from '@/shared/components/ui/checkbox';
import { Segmented } from '@/shared/components/ui/segmented';
import { ResponsiveSegmented } from '../../../shared/components/common/ResponsiveSegmented';
import { ToggleGroup, ToggleGroupItem } from '@/shared/components/ui/toggle-group';
import { NumberInput } from '../../../shared/components/common/NumberInput';
import { ParagraphPlaceholder } from '../../../shared/components/common/ContentPlaceholder';
import { timeZoneOptions } from '../../../shared/utils/time';
import { cn } from '@/shared/lib/utils';
import { ClockCircleOutlined, CloseOutlined, DeleteOutlined, PlusOutlined, ThunderboltOutlined } from '../../../shared/components/icons';
import { useT, type TFunc } from '../../../shared/i18n';
import { formatTokensFull } from '../../../shared/types/tokenDisplay';
import type { PriceTier, UpstreamModel } from '../../../shared/types/pricing';
import {
  ALL_ISO_WEEKDAYS,
  HOLIDAY_CALENDAR_CN,
  MAX_EXCLUDE_DATES_PER_TIER,
  canonicalExcludeDates,
  groupContiguousWeekdays,
  normalizeHolidayCalendar,
  parseExcludeDateSpec,
} from '../../../shared/types/pricingHolidays';
import {
  MAX_TIERS,
  RATE_KEYS,
  canonicalServiceTiers,
  clockShiftMinutes,
  convertTierDraftUnit,
  formatHHMM,
  formatMultiplier,
  formatRatePer1M,
  formatTokenCount,
  hasPricingSchedule,
  hasTimeWindow,
  laneRates,
  newLaneId,
  newTierDraft,
  parseRateText,
  parseTokenCount,
  priceSchedule,
  rateField,
  searchUpstreamModels,
  serviceLanes,
  shiftClockText,
  tierTimeZone,
  type RateFields,
  type RateKey,
  type TierDraft,
  type TierDraftError,
  type TierKind,
  type TierRateUnit,
} from '../../../shared/types/pricingDisplay';
import styles from './Pricing.module.css';
import { SearchInput } from '../../../shared/components/common/SearchInput';
import { SearchSelect } from '../../../shared/components/common/SearchSelect';
import { EmptyState } from '../../../shared/components/common/EmptyState';
import { Pager } from '../../../shared/components/common/Pager';
import { Tooltip } from '../../../shared/components/common/Tooltip';
import { Tag } from '../../../shared/components/common/Tag';
import { Fold } from '../../../shared/components/common/Fold';
import { SectionHeading } from '../../../shared/components/common/SectionHeading';
import { InfoHint } from '../../../shared/components/common/InfoHint';
import { AnimatePresence, MotionScope, m, useIsPresent, useSpringTransition } from '../../../shared/motion';

function formatTierWeekdays(t: TFunc, weekdays: readonly number[] | undefined): string {
  if (!weekdays || weekdays.length === 0) return '';
  const runs = groupContiguousWeekdays(weekdays);
  if (runs.length === 1 && runs[0][0] === 1 && runs[0][1] === 7) return '';
  const dayLabel = (isoDay: number) => t(`insights.weekday.${isoDay - 1}` as MessageKey);
  const parts: string[] = [];
  for (const [start, end] of runs) {
    if (end - start >= 2) {
      parts.push(t('pricing.tier.weekday_range', { start: dayLabel(start), end: dayLabel(end) }));
    } else if (end > start) {
      parts.push(dayLabel(start), dayLabel(end));
    } else {
      parts.push(dayLabel(start));
    }
  }
  return joinPhrases(t, parts);
}

function formatExcludeSpec(spec: string): string {
  return spec.replace('..', '–');
}

function formatTierExclusions(t: TFunc, tier: PriceTier): string[] {
  const parts: string[] = [];
  if (normalizeHolidayCalendar(tier.holiday_calendar) === HOLIDAY_CALENDAR_CN) {
    parts.push(t('pricing.tier.holiday_cn'));
  }
  const dates = tier.exclude_dates ?? [];
  if (dates.length > 0 && dates.length <= 2) {
    parts.push(t('pricing.tier.exclude_dates', { dates: joinPhrases(t, dates.map(formatExcludeSpec)) }));
  } else if (dates.length > 2) {
    parts.push(t('pricing.tier.exclude_dates_more', { first: formatExcludeSpec(dates[0]), rest: dates.length - 1 }));
  }
  return parts;
}

function formatTierSchedule(t: TFunc, tier: PriceTier, consoleZone?: string): string[] {
  if (!hasPricingSchedule(tier)) return [];
  const parts: string[] = [];
  const weekdays = formatTierWeekdays(t, tier.weekdays);
  if (weekdays) parts.push(weekdays);
  const zone = tierTimeZone(tier);
  if (hasTimeWindow(tier)) {
    const start = formatHHMM(tier.utc_start);
    const end = formatHHMM(tier.utc_end);
    let window = t('pricing.tier.window', { start, end, zone });
    const shift = consoleZone ? clockShiftMinutes(zone, consoleZone, Date.now()) : 0;
    if (shift !== 0) {
      window += ` (${t('pricing.schedule.window_local', { start: shiftClockText(start, shift), end: shiftClockText(end, shift) })})`;
    }
    parts.push(window);
  } else {
    parts.push(t('pricing.tier.all_day', { zone }));
  }
  return [...parts, ...formatTierExclusions(t, tier)];
}

/** The words for one tier's condition, which every surface that names a tier shares. */
export function describeTier(t: TFunc, tier: PriceTier): string {
  const parts: string[] = [];
  if (tier.service_tiers?.length) parts.push(t('pricing.tier.service', { tiers: tier.service_tiers.join(' / ') }));
  if (tier.min_prompt_tokens) parts.push(t('pricing.tier.long_context', { n: formatTokenCount(tier.min_prompt_tokens) }));
  return joinPhrases(t, [...parts, ...formatTierSchedule(t, tier)]);
}

/** Small marks naming a price's tiers; a price without tiers draws nothing. */
export const TierBadges: React.FC<{ tiers: PriceTier[] | null | undefined }> = ({ tiers }) => {
  useTimeZone();
  const t = useT();
  if (!tiers || tiers.length === 0) return null;
  return (
    <span className={styles['tier-badges']}>
      {tiers.map((tier, index) => (
        <Tag key={index} size="small">
          {tier.service_tiers?.length ? <ThunderboltOutlined aria-hidden="true" /> : null}
          {hasPricingSchedule(tier) && <ClockCircleOutlined aria-hidden="true" />}
          {describeTier(t, tier)}
        </Tag>
      ))}
    </span>
  );
};

/** The four rates of a price, laid out the same wherever a price is read. */
export const RateGrid: React.FC<{
  rates: { prompt: number; completion: number; cacheRead: number; cacheWrite: number };
  className?: string;
}> = ({ rates, className }) => {
  useTimeZone();
  const t = useT();
  const cells: Array<[string, number]> = [
    [t('pricing.rate.prompt'), rates.prompt],
    [t('pricing.rate.completion'), rates.completion],
    [t('pricing.rate.cache_read'), rates.cacheRead],
    [t('pricing.rate.cache_write'), rates.cacheWrite],
  ];
  return (
    <dl className={cn(styles['rate-grid'], className)}>
      {cells.map(([label, value]) => (
        <div key={label} className={styles['rate-cell']}>
          <dt>{label}</dt>
          <dd>{formatRatePer1M(value)}</dd>
        </div>
      ))}
    </dl>
  );
};

export function distinctEndpointTag(provider?: string, tag?: string): string {
  const cleanTag = tag?.trim() ?? '';
  if (!cleanTag || cleanTag.toLowerCase() === LIST_PRICE_TAG) return '';
  const cleanProvider = provider?.trim() ?? '';
  if (cleanProvider && cleanTag.toLowerCase() === cleanProvider.toLowerCase()) return '';
  return cleanTag;
}

/** One OpenRouter model: who publishes it, what it is called, and what it costs. */
export const UpstreamSummary: React.FC<{ model: UpstreamModel; extra?: React.ReactNode }> = ({ model, extra }) => {
  useTimeZone();
  const t = useT();
  const tag = distinctEndpointTag(model.endpoint_provider, model.endpoint_tag);
  return (
    <div className={styles['upstream-summary']} data-testid="pricing-upstream-summary">
      <div className={styles['upstream-head']}>
        <div className={styles['upstream-identity']}>
          <span className={styles['upstream-id']}>{model.id}</span>
          {(model.name || model.context_length > 0 || model.endpoint_provider || tag) && (
            <MetaLine className={styles['upstream-name']}>
              {model.name || ''}
              {model.context_length > 0 && t('pricing.context_length', { n: formatTokensFull(model.context_length) })}
              {endpointProvenance(t, model.endpoint_provider, model.endpoint_tag)}
              {tag ? <span className={styles['upstream-endpoint-tag']}>{tag}</span> : ''}
            </MetaLine>
          )}
        </div>
        {extra}
      </div>
      {model.tiers && model.tiers.length > 0 ? (
        <PriceSchedule price={model} tiers={model.tiers} />
      ) : (
        <RateGrid rates={{
          prompt: model.prompt_price_per_1m,
          completion: model.completion_price_per_1m,
          cacheRead: model.cache_read_price_per_1m,
          cacheWrite: model.cache_write_price_per_1m,
        }}
        />
      )}
    </div>
  );
};

export interface UpstreamPickerProps {
  models: readonly UpstreamModel[];
  suggestions: readonly UpstreamModel[];
  selectedId: string;
  isLoading: boolean;
  onSelect: (model: UpstreamModel) => void;
}

/**
 * Chooses an OpenRouter model. The whole stored list is filtered in the browser, so typing costs
 * no request; before anything is typed, the server's suggestions for this model come first.
 */
export const UpstreamPicker: React.FC<UpstreamPickerProps> = ({ models, suggestions, selectedId, isLoading, onSelect }) => {
  useTimeZone();
  const t = useT();
  const [query, setQuery] = React.useState('');
  const [page, setPage] = React.useState(1);
  const results = React.useMemo(() => {
    if (query.trim() === '') {
      const suggested = new Set(suggestions.map((model) => model.id));
      return [...suggestions, ...searchUpstreamModels(models, '', models.length).filter((model) => !suggested.has(model.id))];
    }
    return searchUpstreamModels(models, query, models.length);
  }, [models, suggestions, query]);
  const pageSize = 12;
  const safePage = Math.min(page, Math.max(1, Math.ceil(results.length / pageSize)));
  const suggestedIds = React.useMemo(() => new Set(suggestions.map((model) => model.id)), [suggestions]);
  return (
    <div className={styles.picker}>
      <SearchInput
        value={query}
        onChange={(text) => { setQuery(text); setPage(1); }}
        label={t('pricing.editor.pick_search')}
      />
      <div className={styles['picker-list']} role="listbox" aria-label={t('pricing.editor.pick_title')}>
        {results.length === 0 && isLoading ? (
          <ParagraphPlaceholder rows={6} />
        ) : results.length === 0 ? (
          <EmptyState size="compact" title={t('pricing.editor.pick_empty')} />
        ) : results.slice((safePage - 1) * pageSize, safePage * pageSize).map((model) => {
          const isSelected = model.id === selectedId;
          return (
            <button
              type="button"
              role="option"
              aria-selected={isSelected}
              key={model.id}
              className={cn(styles['picker-option'], isSelected && styles['picker-option-selected'])}
              onClick={() => onSelect(model)}
            >
              <span className={styles['picker-option-id']}>{model.id}</span>
              {query.trim() === '' && suggestedIds.has(model.id) && (
                <span className={styles['picker-suggested']}>{t('pricing.editor.pick_suggested')}</span>
              )}
              {model.endpoint_provider && (
                <span className={styles['picker-option-provider']}>{endpointProvenance(t, model.endpoint_provider, model.endpoint_tag)}</span>
              )}
              <span className={styles['picker-option-rates']}>
                {formatRatePer1M(model.prompt_price_per_1m)} / {formatRatePer1M(model.completion_price_per_1m)}
              </span>
            </button>
          );
        })}
      </div>
      <Pager page={safePage} pageSize={pageSize} total={results.length} onChange={setPage} />
    </div>
  );
};

const RATE_LABEL_KEYS: Record<RateKey, MessageKey> = {
  prompt: 'pricing.rate.prompt',
  completion: 'pricing.rate.completion',
  cacheRead: 'pricing.rate.cache_read',
  cacheWrite: 'pricing.rate.cache_write',
};

/** Thresholds providers actually publish, offered as one-click choices. */
const THRESHOLD_PRESETS = [128_000, 200_000, 256_000, 272_000, 1_000_000];

/**
 * A tier's condition as the ladder names it. A window is named on its own clock, with the same
 * hours as the console zone reads them today when the two clocks differ.
 */
function useScheduleCondition() {
  const t = useT();
  const consoleZone = useTimeZone();
  return React.useCallback((tier: PriceTier | null, upTo: number | null): string => {
    if (!tier) return upTo ? t('pricing.schedule.base_below', { n: formatTokenCount(upTo) }) : t('pricing.schedule.base');
    const parts: string[] = [];
    if (tier.service_tiers?.length) parts.push(t('pricing.tier.service', { tiers: tier.service_tiers.join(' / ') }));
    if (tier.min_prompt_tokens) parts.push(t('pricing.schedule.context', { n: formatTokenCount(tier.min_prompt_tokens) }));
    return joinPhrases(t, [...parts, ...formatTierSchedule(t, tier, consoleZone)]);
  }, [t, consoleZone]);
}

/**
 * A price read as a ladder: what a request pays at each step. A rate a tier leaves to the base is
 * muted, and one it changes names the multiple, so "input doubles above 272K" reads at a glance.
 */
export const PriceSchedule: React.FC<{
  price: RateFields;
  tiers: readonly PriceTier[] | null | undefined;
  /** The tier a sample request falls in, marked in the ladder; -1 marks the base row. */
  activeTierIndex?: number | null;
}> = ({ price, tiers, activeTierIndex = null }) => {
  useTimeZone();
  const t = useT();
  const condition = useScheduleCondition();
  const rows = priceSchedule(price, tiers);
  return (
    <div className={styles['schedule-wrap']}>
      <table className={styles.schedule} data-testid="pricing-schedule">
        <thead>
          <tr>
            <th scope="col">{t('pricing.schedule.condition')}</th>
            {RATE_KEYS.map((key) => <th key={key} scope="col">{t(RATE_LABEL_KEYS[key])}</th>)}
          </tr>
        </thead>
        <tbody>
          {rows.map((row) => (
            <tr key={row.tierIndex} className={cn(activeTierIndex === row.tierIndex && styles['schedule-active'])}>
              <th scope="row">
                {row.tier?.service_tiers?.length ? <ThunderboltOutlined aria-hidden="true" /> : null}
                {row.tier && hasPricingSchedule(row.tier) && <ClockCircleOutlined aria-hidden="true" />}
                {condition(row.tier, row.upTo)}
              </th>
              {RATE_KEYS.map((key) => {
                const rate = row.rates[rateField(key)];
                const from = price[rateField(key)];
                const isInherited = row.tier !== null && row.inherited.has(key);
                const ratio = !isInherited && row.tier && from > 0 ? rate / from : null;
                return (
                  <td key={key} className={cn(isInherited && styles['schedule-inherited'])} data-tip={isInherited ? t('pricing.schedule.inherited') : undefined}>
                    {formatRatePer1M(rate)}
                    {ratio !== null && Math.abs(ratio - 1) > 1e-9 && (
                      <span className={cn(styles['schedule-ratio'], ratio > 1 ? styles['rate-up'] : styles['rate-down'])}>
                        {formatMultiplier(Number(ratio.toPrecision(4)))}
                      </span>
                    )}
                  </td>
                );
              })}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
};

/**
 * A tier's window, billing clock, active weekdays, and holiday/date exclusions.
 * Hours, weekdays, and dates are read on the vendor's billing clock; nothing is
 * converted on the way to the server. "All day" switches the hours off in place rather than
 * taking the field away, so the clock beside it never moves.
 */
const WindowField: React.FC<{
  draft: TierDraft;
  onChange: (patch: Partial<TierDraft>) => void;
  action?: React.ReactNode;
  /** The refused save's message when it was these hours that blocked it. */
  hoursErrorId?: string;
}> = ({ draft, onChange, action, hoursErrorId }) => {
  const t = useT();
  const consoleZone = useTimeZone();
  const [isAddingDates, setIsAddingDates] = React.useState(false);
  const [startDate, setStartDate] = React.useState('');
  const [endDate, setEndDate] = React.useState('');

  const zones = React.useMemo(() => timeZoneOptions(consoleZone, draft.timeZone, t('pricing.editor.window_zone_console')), [consoleZone, draft.timeZone, t]);
  const shift = clockShiftMinutes(draft.timeZone, consoleZone, Date.now());
  const hasHours = !draft.isAllDay && draft.windowStart !== '' && draft.windowEnd !== '';
  const candidateSpec = startDate ? (endDate ? `${startDate}..${endDate}` : startDate) : '';
  const isCandidateInvalid = candidateSpec !== '' && parseExcludeDateSpec(candidateSpec) === null;
  const isExcludeLimitReached = draft.excludeDates.length >= MAX_EXCLUDE_DATES_PER_TIER;
  const canAddDate = candidateSpec !== '' && !isCandidateInvalid && !isExcludeLimitReached;

  const addExcludeDate = () => {
    if (!canAddDate) return;
    const merged = canonicalExcludeDates([...draft.excludeDates, candidateSpec]);
    if (!merged) return;
    onChange({ excludeDates: merged });
    setStartDate('');
    setEndDate('');
  };

  return (
    <div className={styles['tier-window-block']}>
      <div className={styles['tier-window']}>
        <div className={styles['tier-field']}>
          <span>{t('pricing.editor.window_range')}</span>
          <div className={styles['tier-range']}>
            <TimeRangeField
              startValue={draft.windowStart}
              endValue={draft.windowEnd}
              disabled={draft.isAllDay}
              aria-label={t('pricing.editor.window_range')}
              aria-invalid={Boolean(hoursErrorId)}
              aria-describedby={hoursErrorId}
              onChange={({ start, end }) => onChange({ windowStart: start, windowEnd: end })}
            />
            <Checkbox checked={draft.isAllDay} onCheckedChange={(checked) => onChange({ isAllDay: checked })}>
              {t('pricing.editor.window_all_day')}
            </Checkbox>
          </div>
        </div>
        <div className={cn(styles['tier-field'], styles['tier-zone'])}>
          <span>{t('pricing.editor.window_zone')}</span>
          <SearchSelect
            label={t('pricing.editor.window_zone')}
            showSearch={{ filterOption: (input, option) => String(option?.searchText ?? '').includes(input.replace(/_/g, ' ').toLowerCase()) }}
            // Virtualized explicitly so the long IANA time-zone list stays lightweight inside the
            // 320px popup instead of mounting every zone option at once.
            virtual
            popupMatchSelectWidth={320}
            value={draft.timeZone}
            onChange={(timeZone) => onChange({ timeZone })}
            options={zones}
            data-testid="pricing-tier-time-zone"
          />
        </div>
        {action}
      </div>
      {hasHours && shift !== 0 && (
        <span className={styles['tier-note']}>
          {t('pricing.editor.window_as_local', { start: shiftClockText(draft.windowStart, shift), end: shiftClockText(draft.windowEnd, shift) })}
        </span>
      )}

      <div className={styles['tier-field']}>
        <span>{t('pricing.editor.window_weekdays')}</span>
        <ToggleGroup
          multiple
          size="sm"
          block
          className={styles['tier-weekdays']}
          value={draft.weekdays.map(String)}
          onValueChange={(values) => onChange({ weekdays: values.map(Number).sort((a, b) => a - b) })}
          aria-label={t('pricing.editor.window_weekdays')}
          data-testid="pricing-tier-weekdays"
        >
          {ALL_ISO_WEEKDAYS.map((day) => (
            <ToggleGroupItem key={day} value={String(day)} className={styles['tier-weekday-item']}>
              {t(`insights.weekday.${day - 1}` as MessageKey)}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
      </div>

      <div className={styles['tier-exclusions']}>
        <div className={styles['tier-exclusion-controls']}>
          <Checkbox
            checked={draft.holidayCalendar === HOLIDAY_CALENDAR_CN}
            onCheckedChange={(checked) => onChange({ holidayCalendar: checked ? HOLIDAY_CALENDAR_CN : '' })}
            data-testid="pricing-tier-holiday-cn"
          >
            {t('pricing.editor.exclude_cn_holidays')}
          </Checkbox>
          {!isExcludeLimitReached && (
            <Button
              size="sm"
              variant={isAddingDates ? 'active' : 'ghost'}
              icon={<PlusOutlined />}
              aria-expanded={isAddingDates}
              onClick={() => setIsAddingDates((open) => !open)}
              data-testid="pricing-tier-add-exclude-dates"
            >
              {t('pricing.editor.exclude_dates_add')}
            </Button>
          )}
        </div>

        <Fold isOpen={isAddingDates && !isExcludeLimitReached}>
          <div className={styles['tier-exclude-adder']} data-testid="pricing-tier-exclude-adder">
            <Input
              type="date"
              size="sm"
              value={startDate}
              onChange={(event) => setStartDate(event.target.value)}
              aria-label={t('pricing.editor.exclude_date_start')}
              className={styles['tier-date-input']}
              data-testid="pricing-tier-exclude-start"
            />
            <span className={styles['tier-date-sep']} aria-hidden="true">–</span>
            <Input
              type="date"
              size="sm"
              value={endDate}
              min={startDate || undefined}
              status={isCandidateInvalid ? 'error' : undefined}
              onChange={(event) => setEndDate(event.target.value)}
              aria-label={t('pricing.editor.exclude_date_end')}
              className={styles['tier-date-input']}
              data-testid="pricing-tier-exclude-end"
            />
            <Button
              size="sm"
              disabled={!canAddDate}
              onClick={addExcludeDate}
              data-testid="pricing-tier-exclude-confirm"
            >
              {t('pricing.editor.exclude_date_confirm')}
            </Button>
          </div>
          {isCandidateInvalid && (
            <p className={styles['field-error']} role="alert">{t('pricing.editor.tier_error_exclude_dates')}</p>
          )}
        </Fold>

        {draft.excludeDates.length > 0 && (
          <div className={styles['tier-exclude-tags']} data-testid="pricing-tier-exclude-tags">
            {draft.excludeDates.map((spec) => {
              const display = formatExcludeSpec(spec);
              return (
                <Tag key={spec} size="small" className={styles['tier-exclude-tag']}>
                  <span>{display}</span>
                  <button
                    type="button"
                    className={styles['tier-exclude-remove']}
                    aria-label={t('pricing.editor.exclude_date_remove', { date: display })}
                    onClick={() => onChange({ excludeDates: draft.excludeDates.filter((item) => item !== spec) })}
                  >
                    <CloseOutlined />
                  </button>
                </Tag>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
};

/** The four rates of one tier, entered as multiples of the rates it sits on or as prices. */
const TierRateFields: React.FC<{
  draft: TierDraft;
  base: RateFields | null;
  onChange: (patch: Partial<TierDraft>) => void;
  onUnitChange: (unit: TierRateUnit) => void;
}> = ({ draft, base, onChange, onUnitChange }) => {
  const t = useT();
  const isMultiple = draft.rateUnit === 'multiple';
  return (
    <div className={styles['tier-rates-block']}>
      <div className={styles['tier-rates-head']}>
        <span className={styles['tier-rates-label']}>{t('pricing.editor.tier_rates')}</span>
        <Segmented<TierRateUnit>
          size="sm"
          value={draft.rateUnit}
          disabled={!base}
          onChange={onUnitChange}
          options={[
            { value: 'multiple', label: t('pricing.editor.rate_unit_multiple') },
            { value: 'price', label: t('pricing.editor.rate_unit_price') },
          ]}
        />
      </div>
      <div className={styles['tier-rates']}>
        {RATE_KEYS.map((key) => {
          const value = parseRateText(draft[key]);
          const from = base ? base[rateField(key)] : null;
          const isInvalid = value !== undefined && Number.isNaN(value);
          let note = '';
          if (isMultiple && from !== null && value !== undefined && !isInvalid) note = t('pricing.editor.multiple_result', { price: formatRatePer1M(value * from) });
          return (
            <label key={key} className={styles['tier-field']}>
              <span>{t(RATE_LABEL_KEYS[key])}</span>
              <NumberInput<string>
                min="0"
                stringMode
                controls={false}
                value={draft[key] === '' ? null : draft[key]}
                status={isInvalid ? 'error' : undefined}
                prefix={isMultiple ? '×' : '$'}
                style={isMultiple ? undefined : { direction: 'ltr' }}
                onChange={(next) => onChange({ [key]: next == null ? '' : String(next) })}
                placeholder={isMultiple ? '1' : (from === null ? '' : formatRatePer1M(from).slice(1))}
                data-testid={`pricing-tier-${key}`}
              />
              {note && <span className={styles['tier-note']}>{note}</span>}
            </label>
          );
        })}
      </div>
    </div>
  );
};

/**
 * How a tier, or a group of them, arrives and leaves: it unfolds from the place it is added and
 * folds shut where it stood, so the editor grows under the reader's eye instead of redrawing.
 * The animated box has no padding or border of its own (Motion measures `auto` in the state it is
 * heading for), and clips rather than hides while it moves: a hidden box is a scroll container,
 * which `scrollIntoView` on a card arriving inside it would scroll. The clip is not trusted to be
 * lifted afterwards - Motion can leave a `transitionEnd` unapplied - so the box reaches past the
 * card far enough to hold its edge ring and drop shadow whether it clips or not. Each target keeps its identity
 * across renders, so a re-render during an exit never reads as a new target.
 */
function useTierFold() {
  const settle = useSpringTransition('settle');
  const leave = useSpringTransition('leave');
  return React.useMemo(() => ({
    initial: { height: 0, opacity: 0, overflow: 'clip' },
    animate: { height: 'auto', opacity: 1, transition: settle, transitionEnd: { overflow: 'visible' } },
    exit: { height: 0, opacity: 0, overflow: 'clip', transition: leave },
  }), [settle, leave]);
}

/**
 * A tier or group inside the fold. Once it starts to leave it is inert: its handlers still hold
 * the drafts from before the removal, and a click on the folding card would write it back.
 */
const FoldItem: React.FC<{ fold: ReturnType<typeof useTierFold>; children: React.ReactNode }> = ({ fold, children }) => {
  const isPresent = useIsPresent();
  return (
    <m.div className={styles['tier-fold']} inert={!isPresent} initial={fold.initial} animate={fold.animate} exit={fold.exit}>
      {children}
    </m.div>
  );
};

/** How long a new card is followed while its fold opens: the `settle` spring and a frame to spare. */
const FOLLOW_MS = 400;

/**
 * One tier's card. A card the operator just added scrolls itself into view as it unfolds, so the
 * new tier is where the eye lands rather than somewhere below the fold. Its error shows only once
 * a save has asked for the tiers: a card still being filled in is not yet wrong.
 */
const TierCard: React.FC<{
  isFresh: boolean;
  error: React.ReactNode;
  action?: React.ReactNode;
  children: React.ReactNode;
  'data-testid'?: string;
}> = ({ isFresh, error, action, children, 'data-testid': testId = 'pricing-tier-row' }) => {
  const ref = React.useRef<HTMLDivElement>(null);
  const isFreshOnMount = React.useRef(isFresh);
  React.useEffect(() => {
    const card = ref.current;
    if (!isFreshOnMount.current || !card) return undefined;
    // The panel can only scroll as far as its content already reaches, and the fold is still
    // opening, so the card is followed as the tiers grow rather than aimed at once: its bottom edge
    // stays in view all the way down. Without motion the fold has already opened and one call lands.
    const follow = () => card.scrollIntoView?.({ block: 'nearest' });
    follow();
    const tiers = card.closest('[data-tier-groups]');
    if (!tiers || typeof ResizeObserver === 'undefined') return undefined;
    const observer = new ResizeObserver(follow);
    observer.observe(tiers);
    const settled = window.setTimeout(() => observer.disconnect(), FOLLOW_MS);
    return () => {
      observer.disconnect();
      window.clearTimeout(settled);
    };
  }, []);
  return (
    <div className={styles['tier-slot']}>
      <div ref={ref} className={cn(styles['tier-row'], error && styles['tier-row-invalid'])} data-invalid={error ? '' : undefined} data-testid={testId}>
        {action && <div className={styles['tier-card-action']}>{action}</div>}
        {children}
        {error}
      </div>
    </div>
  );
};

export interface TieredPricingEditorProps {
  drafts: TierDraft[];
  /** The base rates multiples are taken from; null while the base is incomplete. */
  base: RateFields | null;
  /** The first tier that cannot be saved, once a save has asked; null while nothing is shown. */
  invalid: { index: number; error: TierDraftError } | null;
  /** Counts the saves the tiers refused; each one brings the refusing tier's lane forward. */
  saveAttempt: number;
  onChange: (drafts: TierDraft[]) => void;
}

/** Service tiers offered when a lane is named; any other name the upstream reports can be typed. */
const SERVICE_TIER_SUGGESTIONS = ['priority', 'fast', 'flex'];

/**
 * Edits a custom price's tiers as the questions operators actually ask - "does a long prompt
 * cost more?", "is some time of day cheaper?" and "what does the priority lane cost?". One section
 * holds them all behind a single row of add buttons, so a price without tiers reads as one short
 * line rather than three empty sections; a kind of tier gets its heading and explanation once it
 * has a tier to explain. Each service tier (priority, fast...) is a lane of its own, as providers
 * publish it: its own rates and its own long-context steps. The lane switch only appears once a
 * lane exists, so a price without one edits as before.
 */
export const TieredPricingEditor: React.FC<TieredPricingEditorProps> = ({ drafts, base, invalid, saveAttempt, onChange }) => {
  const t = useT();
  const consoleZone = useTimeZone();
  const fold = useTierFold();
  const lanes = serviceLanes(drafts);
  const [activeLane, setActiveLane] = React.useState('');
  const lane = lanes.includes(activeLane) ? activeLane : '';
  // A refused save brings the refusing tier forward, even from another lane.
  React.useEffect(() => {
    if (saveAttempt > 0 && invalid) setActiveLane(drafts[invalid.index]?.lane ?? '');
    // Only a new save attempt moves the operator; their own lane choice afterwards stands.
  }, [saveAttempt]);
  /** The card the last add created, which scrolls itself into view when it mounts. */
  const freshKey = React.useRef<string | null>(null);
  React.useEffect(() => {
    freshKey.current = null;
  });
  const isFull = drafts.length >= MAX_TIERS;
  const laneBase = laneRates(drafts, lane, base);
  const laneDraft = drafts.find((draft) => draft.lane === lane && draft.kind === 'service');
  const laneTiers = laneDraft?.serviceTiers ?? [];
  const update = (key: string, patch: Partial<TierDraft>) =>
    onChange(drafts.map((draft) => (draft.key === key ? { ...draft, ...patch } : draft)));
  const remove = (key: string) => onChange(drafts.filter((draft) => draft.key !== key));
  // A new window starts on the console's clock, the one the operator reads everything else in;
  // a vendor billing on another clock is one pick away.
  const add = (kind: TierKind) => {
    const draft = newTierDraft(kind === 'context'
      ? { kind, lane, serviceTiers: laneTiers, minPromptTokens: formatTokenCount(200_000), timeZone: consoleZone }
      : { kind, lane, serviceTiers: laneTiers, timeZone: consoleZone });
    freshKey.current = draft.key;
    onChange([...drafts, draft]);
  };
  const addLane = () => {
    const used = new Set(drafts.flatMap((draft) => draft.serviceTiers));
    const suggestion = SERVICE_TIER_SUGGESTIONS.find((name) => !used.has(name));
    const id = newLaneId();
    const draft = newTierDraft({ kind: 'service', lane: id, serviceTiers: suggestion ? [suggestion] : [] });
    freshKey.current = draft.key;
    onChange([...drafts, draft]);
    setActiveLane(id);
  };
  const renameLane = (names: string[]) => {
    const serviceTiers = canonicalServiceTiers(names.filter((name) => name.trim() !== ''));
    onChange(drafts.map((draft) => (draft.lane === lane ? { ...draft, serviceTiers } : draft)));
  };
  const removeLane = () => {
    onChange(drafts.filter((draft) => draft.lane !== lane));
    setActiveLane('');
  };
  const laneLabel = (id: string) => {
    const names = drafts.find((draft) => draft.lane === id)?.serviceTiers ?? [];
    return names.length > 0 ? names.join(' / ') : t('pricing.editor.lane_unnamed');
  };
  const errorIdBase = React.useId();
  const errorId = (index: number) => `${errorIdBase}-${drafts[index]?.key ?? index}`;
  /** The id of the refused save's message on this tier, when it names `error`; else undefined. */
  const errorIdIf = (index: number, error: TierDraftError) => (invalid?.index === index && invalid.error === error ? errorId(index) : undefined);
  const errorFor = (index: number) => (invalid?.index === index ? (
    <p id={errorId(index)} className={styles['field-error']} role="alert">{t(`pricing.editor.tier_error_${invalid.error}`)}</p>
  ) : null);
  const removeButton = (label: string, onClick: () => void, testId?: string) => (
    <Tooltip title={label}>
      <Button
        variant="ghost" className="row-action-btn"
        size="sm"
        danger
        icon={<DeleteOutlined />}
        aria-label={label}
        onClick={onClick}
        data-testid={testId}
      />
    </Tooltip>
  );
  const rates = (draft: TierDraft, rateBase: RateFields | null) => (
    <TierRateFields
      draft={draft}
      base={rateBase}
      onChange={(patch) => update(draft.key, patch)}
      onUnitChange={(unit) => rateBase && onChange(drafts.map((item) => (item.key === draft.key ? convertTierDraftUnit(item, rateBase, unit) : item)))}
    />
  );
  const sectionDrafts = (kind: TierKind) => drafts.map((draft, index) => ({ draft, index })).filter(({ draft }) => draft.lane === lane && draft.kind === kind);
  const laneIndex = laneDraft ? drafts.indexOf(laneDraft) : -1;

  const contextCard = (draft: TierDraft, index: number) => {
    const threshold = parseTokenCount(draft.minPromptTokens);
    const isPreset = threshold !== undefined && THRESHOLD_PRESETS.includes(threshold);
    return (
      <TierCard isFresh={draft.key === freshKey.current} error={errorFor(index)}>
        <div className={styles['tier-condition']}>
          <label className={styles['tier-threshold']}>
            <span>{t('pricing.editor.context_threshold')}</span>
            <Input
              value={draft.minPromptTokens}
              onChange={(event) => update(draft.key, { minPromptTokens: event.target.value })}
              placeholder="200K"
              suffix={t('pricing.editor.tokens_suffix')}
              status={(threshold !== undefined && Number.isNaN(threshold)) || errorIdIf(index, 'condition') ? 'error' : undefined}
              aria-describedby={errorIdIf(index, 'condition')}
              data-testid="pricing-tier-threshold"
            />
          </label>
          <div className={styles['tier-presets']}>
            {THRESHOLD_PRESETS.map((preset) => (
              <button
                key={preset}
                type="button"
                className={cn(styles['tier-preset'], threshold === preset && styles['tier-preset-active'])}
                aria-pressed={threshold === preset}
                onClick={() => update(draft.key, { minPromptTokens: formatTokenCount(preset) })}
              >
                {formatTokenCount(preset)}
              </button>
            ))}
          </div>
          {removeButton(t('pricing.editor.tier_remove'), () => remove(draft.key))}
        </div>
        {threshold !== undefined && !Number.isNaN(threshold) && !isPreset && (
          <span className={styles['tier-note']}>{t('pricing.editor.context_threshold_full', { n: formatTokensFull(threshold) })}</span>
        )}
        <div className={styles['tier-schedule']}>
          <Checkbox checked={draft.isScheduled} onCheckedChange={(checked) => update(draft.key, { isScheduled: checked })}>
            {t('pricing.editor.context_windowed')}
          </Checkbox>
          <Fold isOpen={draft.isScheduled} className={styles['tier-schedule-body']}>
            <WindowField draft={draft} onChange={(patch) => update(draft.key, patch)} hoursErrorId={errorIdIf(index, 'window')} />
          </Fold>
        </div>
        {rates(draft, laneBase)}
      </TierCard>
    );
  };

  const windowCard = (draft: TierDraft, index: number) => (
    <TierCard isFresh={draft.key === freshKey.current} error={errorFor(index)}>
      <WindowField
        draft={draft}
        onChange={(patch) => update(draft.key, patch)}
        action={removeButton(t('pricing.editor.tier_remove'), () => remove(draft.key))}
        hoursErrorId={errorIdIf(index, 'window')}
      />
      {rates(draft, laneBase)}
    </TierCard>
  );

  const group = (kind: Exclude<TierKind, 'service'>) => {
    const entries = sectionDrafts(kind);
    const card = kind === 'context' ? contextCard : windowCard;
    return (
      <AnimatePresence initial={false}>
        {entries.length > 0 && (
          <FoldItem key={kind} fold={fold}>
            <div className={styles['tier-group']} data-testid={kind === 'context' ? 'pricing-context-tiers' : 'pricing-window-tiers'}>
              <div className={styles['tier-group-head']}>
                <h4 className="glyph-label">{t(kind === 'context' ? 'pricing.editor.context_title' : 'pricing.editor.window_title')}</h4>
                <InfoHint
                  content={t(kind === 'context' ? (lane ? 'pricing.editor.lane_context_hint' : 'pricing.editor.context_hint') : 'pricing.editor.window_hint')}
                  target={t(kind === 'context' ? 'pricing.editor.context_title' : 'pricing.editor.window_title')}
                />
              </div>
              {/* The group itself unfolds with its first tier, so that tier arrives with it. */}
              <AnimatePresence initial={false}>
                {entries.map(({ draft, index }) => (
                  <FoldItem key={draft.key} fold={fold}>
                    {card(draft, index)}
                  </FoldItem>
                ))}
              </AnimatePresence>
            </div>
          </FoldItem>
        )}
      </AnimatePresence>
    );
  };

  return (
    <MotionScope>
      <section className={styles['tier-sections']}>
        <SectionHeading title={t('pricing.editor.tiers_title')} hint={t('pricing.editor.tiers_hint')} />

        <Fold isOpen={lanes.length > 0} className={styles['tier-lanes']}>
          <ResponsiveSegmented<string>
            block
            maxInline={3}
            value={lane}
            onChange={setActiveLane}
            aria-label={t('pricing.editor.lane_title')}
            options={[
              { value: '', label: t('pricing.editor.lane_standard') },
              ...lanes.map((id) => ({ value: id, label: laneLabel(id) })),
            ]}
            data-testid="pricing-lane-switch"
          />
        </Fold>

        {/* Keyed by lane: switching lanes swaps one set of tiers for another at once, while adding
            or removing a tier inside a lane is drawn as the fold it is. */}
        <div key={lane} className={styles['tier-groups']} data-tier-groups="">
          {lane && laneDraft && (
            <TierCard
              isFresh={laneDraft.key === freshKey.current}
              error={errorFor(laneIndex)}
              action={removeButton(t('pricing.editor.lane_remove'), removeLane, 'pricing-lane-remove')}
              data-testid="pricing-service-lane"
            >
              <div className={styles['tier-group-head']}>
                <h4 className="glyph-label">{t('pricing.editor.lane_title')}</h4>
                <InfoHint content={t('pricing.editor.lane_hint')} target={t('pricing.editor.lane_title')} />
              </div>
              <label className={styles['tier-field']}>
                <span>{t('pricing.editor.lane_tiers')}</span>
                <SearchSelect
                  label={t('pricing.editor.lane_tiers')}
                  mode="tags"
                  value={laneTiers}
                  onChange={renameLane}
                  tokenSeparators={[',', ' ']}
                  placeholder={t('pricing.editor.lane_tiers_placeholder')}
                  options={SERVICE_TIER_SUGGESTIONS.map((name) => ({ value: name, label: name }))}
                  data-testid="pricing-lane-tiers"
                />
              </label>
              {rates(laneDraft, base)}
            </TierCard>
          )}
          {group('context')}
          {group('window')}
        </div>

        <div className={styles['tier-add']}>
          <Button size="sm" icon={<PlusOutlined />} disabled={isFull} onClick={() => add('context')} data-testid="pricing-add-context-tier">
            {t('pricing.editor.context_add')}
          </Button>
          <Button size="sm" icon={<PlusOutlined />} disabled={isFull} onClick={() => add('window')} data-testid="pricing-add-window-tier">
            {t('pricing.editor.window_add')}
          </Button>
          <Button size="sm" icon={<PlusOutlined />} disabled={isFull} onClick={addLane} data-testid="pricing-add-service-lane">
            {t('pricing.editor.lane_add')}
          </Button>
          {isFull && <span className={styles['tier-note']}>{t('pricing.editor.tier_limit', { n: MAX_TIERS })}</span>}
        </div>
      </section>
    </MotionScope>
  );
};
