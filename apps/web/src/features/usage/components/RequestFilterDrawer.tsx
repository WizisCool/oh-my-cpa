import type { MessageKey } from '../../../shared/i18n/catalog';
import { cn } from '@/shared/lib/utils';
import React from 'react';
import { Select } from '@/shared/components/ui/select';
import { ButtonGroup } from '@/shared/components/ui/button-group';
import { Button } from '@/shared/components/ui/button';
import { Input } from '@/shared/components/ui/input';
import { Segmented } from '@/shared/components/ui/segmented';
import { NumberInput } from '../../../shared/components/common/NumberInput';
import { InfoHint } from '../../../shared/components/common/InfoHint';
import type {
  UsageCostFilter,
  UsageFacetValue,
  UsageFacets,
  UsageFailureFilter,
  UsageRegexField,
  UsageResultFilter,
  UsageServedFilter,
  UsageTransportFilter,
} from '../../../shared/types/usageEvents';
import { providerFacetLabel, usageFacetLabel } from '../../../shared/types/usageEventLabels';
import { ResultMarker } from './ResultMarker';
import type { EventFilterKey } from '../../../shared/types/usageEventQuery';
import {
  USAGE_REGEX_FIELDS,
  formatUsageRegex,
  parseUsageRangeBound,
  parseUsageRegex,
} from '../../../shared/types/usageEvents';
import type { RangeFieldKey, RangeBound } from '../../../shared/types/usageEventFilters';
import type { UsageEventsFilterDraft, UsageEventsView } from '../../../shared/types/usageEventFilters';
import {
  EMPTY_FILTER_DRAFT,
  draftFromView,
  draftToView,
  isDraftDirty,
  validateFilterDraft,
} from '../../../shared/types/usageEventFilters';
import { useT } from '../../../shared/i18n';
import { displayEffortName } from '../../../shared/theme/effortScale';
import { renderFacetOption, type FacetMarkRenderer } from './RequestFacetMark';
import { AppDrawer } from '../../../shared/components/common/AppDrawer';
import styles from './RequestFilterDrawer.module.css';
import { SearchSelect } from '../../../shared/components/common/SearchSelect';
import { SectionHeading } from '../../../shared/components/common/SectionHeading';
import './requestMarks.css';
import { Tooltip } from '../../../shared/components/common/Tooltip';
import { useIsPhoneViewport } from '../../../shared/hooks/useIsPhoneViewport';

/**
 * canonicalViewKey gives the committed view a stable identity so the drawer can
 * tell "the operator reopened the same view" from "the view changed underneath".
 *
 * It is built by JSON-encoding sorted entries rather than by joining on `,` and
 * `&`: those characters are legal inside a model name, a source label and a caller
 * mask, so a delimiter-based key would report two different views as identical and
 * leave a stale draft in place.
 */
function canonicalViewKey(view: UsageEventsView): string {
  const entries = Object.keys(view.params)
    .sort()
    .map((key) => [key, [...(view.params[key as EventFilterKey] ?? [])]]);
  return JSON.stringify([view.result, entries]);
}

/** One facet's wiring: wire key, facet field, and the i18n label. */
interface FacetSpec {
  key: EventFilterKey;
  facet: keyof UsageFacets;
  labelKey: MessageKey;
}

/**
 * Facets are grouped the way an operator reasons about a request rather than the
 * way the database is shaped: what was asked, how it was routed, and what it
 * cost. One flat list of dropdowns is technically complete and
 * practically unusable, because finding a field means reading all of them.
 */
const REQUEST_FACETS: FacetSpec[] = [
  { key: 'auth_type', facet: 'auth_types', labelKey: 'events.auth_type' },
  { key: 'reasoning', facet: 'reasoning_efforts', labelKey: 'events.reasoning_effort' },
  { key: 'service_tier', facet: 'service_tiers', labelKey: 'events.service_tier' },
  { key: 'resolved_service_tier', facet: 'resolved_service_tiers', labelKey: 'events.resolved_tier' },
];

const ROUTING_FACETS: FacetSpec[] = [
  { key: 'auth_index', facet: 'auth_indexes', labelKey: 'events.credential_filter' },
  { key: 'account_id', facet: 'account_ids', labelKey: 'events.account_id' },
  { key: 'source', facet: 'sources', labelKey: 'events.source' },
  { key: 'api_key', facet: 'api_group_keys', labelKey: 'events.caller' },
  { key: 'executor', facet: 'executors', labelKey: 'events.executor' },
];

/**
 * The alias is an exact-match dimension, not a substring search: CPA reports the
 * alias the client asked for, and the filter compares it for equality. Rendering
 * it as a text box would leave every edit silently ignored, so it gets the same
 * multi-select as the other exact dimensions.
 */
/** The two facets the desktop bar draws inline; a phone's bar has no room for them, so the panel does. */
const INLINE_FACETS: FacetSpec[] = [
  { key: 'model', facet: 'models', labelKey: 'events.col_model' },
  { key: 'provider', facet: 'providers', labelKey: 'events.provider' },
];

const ALIAS_FACETS: FacetSpec[] = [
  { key: 'model_alias', facet: 'model_aliases', labelKey: 'events.call_model' },
];

/** What the reader calls each field a pattern can be matched against. */
export const REGEX_FIELD_LABELS: Record<UsageRegexField, MessageKey> = {
  model: 'events.request_model',
  model_alias: 'events.call_model',
  response_model: 'events.served_model',
  provider: 'events.provider',
  endpoint: 'events.endpoint',
  ua: 'events.col_ua',
  request_id: 'events.col_request_id',
};

const TEXT_FIELDS: Array<{ key: EventFilterKey; labelKey: MessageKey }> = [
  { key: 'ua', labelKey: 'events.col_ua' },
  { key: 'endpoint', labelKey: 'events.endpoint' },
  { key: 'request_id', labelKey: 'events.col_request_id' },
];
export interface RequestFilterDrawerProps {
  open: boolean;
  onClose: () => void;
  /** The committed view. Opening the drawer copies it into a draft. */
  committed: UsageEventsView;
  facets?: UsageFacets;
  facetsFailed: boolean;
  credentialName: (authIndex: string) => string;
  /** Labels the provider dimension with the operator's name for that line; the
   *  stored value stays CPA's key, which is what the filter is applied on. */
  providerName: (providerKey: string) => string;
  renderFacetMark: FacetMarkRenderer;
  /** Called once with the validated draft when the operator applies it. */
  onApply: (view: UsageEventsView) => void;
}

/**
 * The advanced filter drawer.
 *
 * Edits are a draft rather than live state. A range field is unusable if every
 * keystroke re-queries: typing "30000" would briefly filter at 300, 3000 and
 * 30000 ms, and the operator would watch the list empty and refill. Apply commits
 * the panel in one navigation; Cancel and Escape discard it.
 */
export const RequestFilterDrawer: React.FC<RequestFilterDrawerProps> = ({
  open,
  onClose,
  committed,
  facets,
  facetsFailed,
  credentialName,
  providerName,
  renderFacetMark,
  onApply,
}) => {
  const t = useT();
  const isPhone = useIsPhoneViewport();
  const [draft, setDraft] = React.useState<UsageEventsFilterDraft>(EMPTY_FILTER_DRAFT);
  const [pendingRegexField, setPendingRegexField] = React.useState<UsageRegexField>('model');

  /**
   * Identity of the committed view. A draft is only ever valid against the view it
   * was seeded from, so a change made elsewhere while the panel is open (a chip
   * removed, a drill-down navigated, the Back button) invalidates it rather than
   * letting Apply restore filters the operator already cleared.
   */
  const committedKey = React.useMemo(() => canonicalViewKey(committed), [committed]);
  const seededKeyRef = React.useRef<string | null>(null);

  React.useEffect(() => {
    if (!open) {
      seededKeyRef.current = null;
      return;
    }
    if (seededKeyRef.current === committedKey) return;
    seededKeyRef.current = committedKey;
    setDraft(draftFromView(committed));
  }, [open, committedKey, committed]);

  const errors = React.useMemo(() => validateFilterDraft(draft), [draft]);
  const isDirty = isDraftDirty(draft, committed);

  const setMulti = (key: EventFilterKey, values: string[]) =>
    setDraft((prev) => ({ ...prev, multi: { ...prev.multi, [key]: values } }));
  const setText = (key: EventFilterKey, value: string) =>
    setDraft((prev) => ({ ...prev, text: { ...prev.text, [key]: value } }));
  const setRange = (key: RangeFieldKey, side: 'min' | 'max', value: RangeBound | undefined) =>
    setDraft((prev) => ({
      ...prev,
      ranges: { ...prev.ranges, [key]: { ...prev.ranges[key], [side]: value } },
    }));

  const handleApply = () => {
    if (Object.keys(errors).length > 0) return;
    onApply(draftToView(draft));
  };

  /**
   * Facet options carry the window's request count. A selected value missing from
   * a capped response is re-added, so the control can never render blank for a
   * filter that is still applied.
   */
  const facetOptions = (spec: FacetSpec): Array<{ value: string; label: string }> => {
    const values: UsageFacetValue[] = facets?.[spec.facet] ?? [];
    const options = values.map((entry) => ({
      value: entry.value,
      label:
        spec.key === 'auth_index'
          ? usageFacetLabel({ ...entry, alias: credentialName(entry.value) })
          : spec.key === 'provider'
            ? providerFacetLabel(providerName(entry.value), entry.requests)
            : spec.key === 'reasoning'
              ? usageFacetLabel({ ...entry, value: displayEffortName(entry.value) })
              : usageFacetLabel(entry),
    }));
    const known = new Set(options.map((option) => option.value));
    for (const value of draft.multi[spec.key] ?? []) {
      if (known.has(value)) continue;
      known.add(value);
      options.push({
        value,
        label:
          spec.key === 'auth_index'
            ? (credentialName(value) === value ? value : `${credentialName(value)} (${value})`)
            : spec.key === 'provider'
              ? providerName(value)
              : spec.key === 'reasoning'
                ? displayEffortName(value)
                : value,
      });
    }
    return options;
  };

  const section = (titleKey: MessageKey, children: React.ReactNode) => (
    <section className={styles['group']}>
      <SectionHeading as="h3" level="label" className={cn('req-filter-group-title', styles['group-title'])} title={t(titleKey)} />
      <div className={styles['group-body']}>{children}</div>
    </section>
  );

  /**
   * `errorKeys` is a list rather than one key because a range can fail in two
   * independent ways: a single bound can be unusable, and the pair can be
   * reversed. Showing only the first kind silently swallowed the reversed-range
   * message, which was the one that explained why Apply was disabled.
   */
  // Keyed by the control's id: the rows are rendered from the facet and field lists, and the id is
  // the one value already unique across them.
  const row = (labelKey: MessageKey, labelFor: string, control: React.ReactNode, errorKeys?: string[], hintKey?: MessageKey) => (
    <div className={cn('req-filter-row', styles['row'])} key={labelFor}>
      {hintKey ? (
        <div className={styles['label-heading']}>
          <label className={`${styles['label']} glyph-label`} htmlFor={labelFor}>
            {t(labelKey)}
          </label>
          <InfoHint content={t(hintKey)} target={t(labelKey)} />
        </div>
      ) : (
        <label className={styles['label']} htmlFor={labelFor}>
          {t(labelKey)}
        </label>
      )}
      <div className={styles['control']}>
        {control}
        {errorKeys?.map((key) =>
          errors[key] ? (
            <p className={cn('req-filter-error', styles['error'])} key={key}>
              {t(errors[key]!)}
            </p>
          ) : null,
        )}
      </div>
    </div>
  );

  const multiRow = (spec: FacetSpec) =>
    row(
      spec.labelKey,
      `req-multi-${spec.key}`,
      <SearchSelect
        id={`req-multi-${spec.key}`}
        // Aliases accept values the window does not report, because an operator
        // filtering by alias is often looking for one that has stopped appearing -
        // a rename or a retired alias is exactly when they go looking. The other
        // dimensions are facets of what exists, so they stay selection-only.
        mode={spec.key === 'model_alias' ? 'tags' : 'multiple'}
        className={styles['select']}
        label={t(spec.labelKey)}
        placeholder={t(spec.labelKey)}
        value={draft.multi[spec.key] ?? []}
        onChange={(values) => setMulti(spec.key, values as string[])}
        options={facetOptions(spec)}
        optionRender={(option) => renderFacetOption(renderFacetMark, spec.key, option)}
        maxTagCount="responsive"
        allowClear
        // A comma is a legal character in an alias, so it must not be a token
        // separator: typing one would silently split the value in two.
        tokenSeparators={[]}
        showSearch={{ optionFilterProp: 'label' }}
        notFoundContent={facetsFailed ? t('events.facets_error') : undefined}
      />,
    );

  const textRow = (field: { key: EventFilterKey; labelKey: MessageKey }) =>
    row(
      field.labelKey,
      `req-text-${field.key}`,
      <Input
        id={`req-text-${field.key}`}
        aria-label={t(field.labelKey)}
        value={draft.text[field.key] ?? ''}
        allowClear
        onChange={(event) => setText(field.key, event.target.value)}
        onPressEnter={handleApply}
      />,
    );

  // The pattern and its field are one committed value. The field is also kept
  // here, because a reader picks it before typing and an empty pattern is no
  // filter - without this the choice would reset on every cleared input.
  const committedRegex = parseUsageRegex(draft.text.regex);
  const regexField = committedRegex?.field ?? pendingRegexField;
  const regexRow = row(
    'events.regex',
    'req-regex-pattern',
    <ButtonGroup className={styles['regex']}>
      <Select<UsageRegexField>
        className={styles['regex-field']}
        aria-label={t('events.regex_field')}
        value={regexField}
        popupMatchSelectWidth={false}
        onChange={(field) => {
          setPendingRegexField(field);
          setText('regex', formatUsageRegex(field, committedRegex?.pattern ?? ''));
        }}
        options={USAGE_REGEX_FIELDS.map((field) => ({ value: field, label: t(REGEX_FIELD_LABELS[field]) }))}
      />
      <Input
        id="req-regex-pattern"
        dir="ltr"
        className={styles['regex-pattern']}
        aria-label={t('events.regex')}
        placeholder="^claude-.*-(opus|sonnet)"
        value={committedRegex?.pattern ?? ''}
        allowClear
        spellCheck={false}
        autoCapitalize="off"
        autoCorrect="off"
        status={errors.regex ? 'error' : undefined}
        onChange={(event) => setText('regex', formatUsageRegex(regexField, event.target.value))}
        onPressEnter={handleApply}
      />
    </ButtonGroup>,
    ['regex'],
    'events.regex_hint',
  );

  const rangeRow = (key: 'latency' | 'tokens' | 'cost', labelKey: MessageKey, unit: string) => {
    // Cost is a nano-dollar decimal, which no number input can represent without
    // rounding, so that one field is a text input constrained by its own
    // validator. Latency and tokens are integral by definition.
    const isDecimal = key === 'cost';
    const bound = (side: 'min' | 'max') => {
      const value = draft.ranges[key]?.[side];
      return value === undefined ? '' : String(value);
    };
    const setBound = (side: 'min' | 'max', raw: string) => {
      const trimmed = raw.trim();
      if (!trimmed) return setRange(key, side, undefined);
      // Parsed immediately so the stored draft is always the normalised value the
      // wire will receive, and an out-of-grammar entry keeps the raw text visible
      // with an error next to it rather than being silently discarded.
      const parsed = parseUsageRangeBound(key, trimmed);
      setRange(key, side, parsed === undefined ? trimmed : parsed);
    };
    const errorKeys = [`${key}_min`, `${key}_max`, key].filter((candidate) => errors[candidate]);
    return row(
      labelKey,
      `req-range-${key}-min`,
      <div className={styles['range-pair']}>
        {isDecimal ? (
          <Input
            id={`req-range-${key}-min`}
            className={styles['range-input']}
            aria-label={t('common.action_on', { action: t(labelKey), target: t('events.range_min') })}
            placeholder={t('events.range_min')}
            value={bound('min')}
            status={errors[`${key}_min`] ? 'error' : undefined}
            onChange={(event) => setBound('min', event.target.value)}
          />
        ) : (
          <NumberInput
            id={`req-range-${key}-min`}
            className={styles['range-input']}
            aria-label={t('common.action_on', { action: t(labelKey), target: t('events.range_min') })}
            placeholder={t('events.range_min')}
            min={0}
            precision={0}
            value={bound('min') === '' ? null : Number(bound('min'))}
            onChange={(value) => setRange(key, 'min', typeof value === 'number' ? value : undefined)}
            status={errors[`${key}_min`] ? 'error' : undefined}
          />
        )}
        <span className={styles['range-sep']} aria-hidden="true">
          —
        </span>
        {isDecimal ? (
          <Input
            id={`req-range-${key}-max`}
            className={styles['range-input']}
            aria-label={t('common.action_on', { action: t(labelKey), target: t('events.range_max') })}
            placeholder={t('events.range_max')}
            value={bound('max')}
            status={errors[`${key}_max`] ? 'error' : undefined}
            onChange={(event) => setBound('max', event.target.value)}
          />
        ) : (
          <NumberInput
            id={`req-range-${key}-max`}
            className={styles['range-input']}
            aria-label={t('common.action_on', { action: t(labelKey), target: t('events.range_max') })}
            placeholder={t('events.range_max')}
            min={0}
            precision={0}
            value={bound('max') === '' ? null : Number(bound('max'))}
            onChange={(value) => setRange(key, 'max', typeof value === 'number' ? value : undefined)}
            status={errors[`${key}_max`] ? 'error' : undefined}
          />
        )}
        <span className={styles['range-unit']}>{unit}</span>
      </div>,
      errorKeys,
    );
  };

  return (
    <AppDrawer
      widthKey="request_filters"
      className={cn('req-filter-drawer', styles['drawer'])}
      title={t('events.advanced_filters')}
      open={open}
      onClose={onClose}
      width="narrow"
      footerStart={<Button onClick={() => setDraft(EMPTY_FILTER_DRAFT)}>{t('events.reset')}</Button>}
      footer={
          <>
            <Button data-testid="req-filter-cancel" onClick={onClose}>
              {t('common.cancel')}
            </Button>
            <Button
              data-testid="req-filter-apply"
              variant="primary"
              disabled={!isDirty || Object.keys(errors).length > 0}
              onClick={handleApply}
            >
              {t('events.apply_filters')}
            </Button>
          </>
      }
    >
      {facetsFailed && (
        <p className={styles['note']} role="status">
          {t('events.facets_error')}
        </p>
      )}

      {section(
        'events.group_request',
        <>
          {row(
            'events.col_result',
            'req-result-segmented',
            <Segmented
              id="req-result-segmented"
              aria-label={t('events.col_result')}
              value={draft.result}
              onChange={(value) => {
                const nextResult = value as UsageResultFilter;
                setDraft((prev) => ({
                  ...prev,
                  result: nextResult,
                  failure: nextResult === 'success' ? 'all' : prev.failure,
                }));
              }}
              options={[
                {
                  value: 'all',
                  label: (
                    <span className="req-result-option"><span className="glyph-label">{t('events.filter_all')}</span></span>
                  ),
                },
                {
                  value: 'success',
                  label: (
                    <span className="req-result-option">
                      <ResultMarker kind="success" />
                      <span className="glyph-label">{t('events.filter_success')}</span>
                    </span>
                  ),
                },
                {
                  value: 'failed',
                  label: (
                    <span className="req-result-option">
                      <ResultMarker kind="failed" />
                      <span className="glyph-label">{t('events.filter_failed')}</span>
                    </span>
                  ),
                },
              ]}
            />,
          )}
          {row(
            'events.failure_category',
            'req-failure-select',
            <Select<UsageFailureFilter>
              id="req-failure-select"
              aria-label={t('events.failure_category')}
              className={styles['select']}
              value={draft.failure}
              popupMatchSelectWidth={false}
              onChange={(failure) => setDraft((prev) => ({
                ...prev,
                failure,
                result: failure !== 'all' && prev.result === 'success' ? 'failed' : prev.result,
              }))}
              options={[
                { value: 'all', label: t('events.filter_all') },
                { value: 'rate_limited_429', label: t('events.failure_rate_limited_429') },
                { value: 'upstream_5xx', label: t('events.failure_upstream_5xx') },
                { value: 'stream_truncated', label: t('events.failure_stream_truncated') },
                { value: 'force_cooldown', label: t('events.failure_force_cooldown') },
                { value: 'other_failures', label: t('events.failure_other_failures') },
              ]}
            />,
          )}
          {REQUEST_FACETS.map(multiRow)}
          {row(
            'events.transport',
            'req-transport-select',
            // A select rather than a segmented control: four options do not fit one row of the
            // narrow drawer, and a clipped label is the only thing an operator cannot read.
            <Select<UsageTransportFilter>
              id="req-transport-select"
              aria-label={t('events.transport')}
              className={styles['select']}
              value={draft.transport}
              popupMatchSelectWidth={false}
              onChange={(transport) => setDraft((prev) => ({ ...prev, transport }))}
              options={[
                { value: 'all', label: t('events.filter_all') },
                { value: 'websocket', label: t('events.transport_websocket') },
                { value: 'sse', label: t('events.transport_sse') },
                { value: 'http', label: t('events.transport_http') },
              ]}
            />,
          )}
          {ALIAS_FACETS.map(multiRow)}
          {row(
            'events.served_model',
            'req-served-segmented',
            <Segmented
              id="req-served-segmented"
              aria-label={t('events.served_model')}
              value={draft.served}
              onChange={(value) => setDraft((prev) => ({ ...prev, served: value as UsageServedFilter }))}
              options={[
                { value: 'all', label: t('events.filter_all') },
                // Both states are statements about what the upstream reported, so
                // each says which records it leaves out: a request whose upstream
                // named no model is in neither.
                {
                  value: 'substituted',
                  label: (
                    <Tooltip title={t('events.served_substituted_hint')}>
                      <span className="glyph-label">{t('events.served_substituted')}</span>
                    </Tooltip>
                  ),
                },
                {
                  value: 'matched',
                  label: (
                    <Tooltip title={t('events.served_matched_hint')}>
                      <span className="glyph-label">{t('events.served_matched')}</span>
                    </Tooltip>
                  ),
                },
              ]}
            />,
          )}
        </>
      )}

      {section(
        'events.group_routing',
        <>
          {isPhone && INLINE_FACETS.map(multiRow)}
          {ROUTING_FACETS.map(multiRow)}
          {TEXT_FIELDS.map(textRow)}
          {regexRow}
        </>
      )}

      {section(
        'events.group_performance',
        <>
          {rangeRow('latency', 'events.col_latency', t('events.unit_ms'))}
          {rangeRow('tokens', 'events.col_tokens', t('events.unit_tokens'))}
        </>
      )}

      {section(
        'events.group_cost',
        <>
          {row(
            'events.cost_state',
            'req-cost-segmented',
            <Segmented
              id="req-cost-segmented"
              aria-label={t('events.cost_state')}
              value={draft.cost}
              onChange={(value) => setDraft((prev) => ({ ...prev, cost: value as UsageCostFilter }))}
              options={[
                { value: 'all', label: t('events.cost_any') },
                // "Unpriced" does not clear by waiting: a record keeps it until an operator
                // prices it from Model Pricing, so the option's hint names that place.
                {
                  value: 'priced',
                  label: (
                    <Tooltip title={t('events.cost_priced_hint')}>
                      <span className="glyph-label">{t('events.cost_priced')}</span>
                    </Tooltip>
                  ),
                },
                {
                  value: 'unpriced',
                  label: (
                    <Tooltip title={t('events.cost_unpriced_hint')}>
                      <span className="glyph-label">{t('events.cost_unpriced_short')}</span>
                    </Tooltip>
                  ),
                },
              ]}
            />,
          )}
          {rangeRow('cost', 'events.col_cost', t('events.unit_usd'))}
        </>
      )}
    </AppDrawer>
  );
};
