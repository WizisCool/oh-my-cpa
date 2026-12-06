
import React from 'react';
import type { MessageKey } from '../../../shared/i18n/catalog';
import { Select } from '@/shared/components/ui/select';
import { Button } from '@/shared/components/ui/button';
import { Segmented } from '@/shared/components/ui/segmented';
import { ClearOutlined, FilterOutlined } from '../../../shared/components/icons';

import { useT } from '../../../shared/i18n';
import { useTokenDisplayStyle } from '../../../shared/types/tokenDisplayContext';
import type { ModelChartView } from '../../../shared/types/tokenDisplay';
import type { EventFilterKey } from '../../../shared/types/usageEventQuery';
import { mergeFacetOptions } from '../../../shared/types/usageEventQuery';
import type { EventGrouping } from '../../../shared/types/usageEventViewPreference';
import { EVENT_GROUPING_VALUES } from '../../../shared/types/usageEventViewPreference';
import { providerFacetLabel, usageFacetLabel } from '../../../shared/types/usageEventLabels';
import { credentialOptionLabel, type CredentialIndex } from '../../../shared/types/usageEventIdentity';
import type {
  UsageEventQuery,
  UsageFacets,
  UsageResultFilter,
} from '../../../shared/types/usageEvents';
import { renderFacetOption, type FacetMarkRenderer } from './RequestFacetMark';
import { ResultMarker } from './ResultMarker';
import { TimeRangeControl } from './TimeRangeControl';
import { SearchInput } from '../../../shared/components/common/SearchInput';
import { ToolButton } from '../../../shared/components/common/ToolButton';
import { SearchSelect } from '../../../shared/components/common/SearchSelect';
import { useIsPhoneViewport } from '../../../shared/hooks/useIsPhoneViewport';
import './RequestToolbar.css';
import './requestMarks.css';

interface RequestToolbarProps {
  search: string;
  onSearchChange: (value: string) => void;
  query: UsageEventQuery;
  onTimeWindowChange: (window: { preset?: string; from?: number; to?: number }) => void;
  onResultChange: (result: UsageResultFilter) => void;
  committedParams: Partial<Record<EventFilterKey, string[]>>;
  onFilterChange: (key: EventFilterKey, values: string[]) => void;
  facets: UsageFacets | undefined;
  facetsFailed: boolean;
  credentials: CredentialIndex;
  resolveProviderName: (providerKey: string | null | undefined) => string;
  renderFacetMark: FacetMarkRenderer;
  filterCount: number;
  onOpenFilters: () => void;
  hasActiveFilter: boolean;
  activeFilterCount: number;
  onClearFilters: () => void;
  grouping: EventGrouping;
  onGroupingChange: (grouping: EventGrouping) => void;
  /** Desktop table column management control; omitted in phone/stacked modes. */
  columnsControl?: React.ReactNode;
}

/**
 * The request list's filter bar: the search box, the window, the result verdict,
 * the two facets worth an inline control, and the way into the rest.
 *
 * It owns the facet control's option shape for one reason: a selected value must
 * survive a capped response, and that is a property of the control rather than of
 * the page that supplies the facets.
 */
export const RequestToolbar = React.memo(function RequestToolbar({
  search,
  onSearchChange,
  query,
  onTimeWindowChange,
  onResultChange,
  committedParams,
  onFilterChange,
  facets,
  facetsFailed,
  credentials,
  resolveProviderName,
  renderFacetMark,
  filterCount,
  onOpenFilters,
  hasActiveFilter,
  activeFilterCount,
  onClearFilters,
  grouping,
  onGroupingChange,
  columnsControl,
}: RequestToolbarProps) {
  const t = useT();
  const { modelView, setModelView } = useTokenDisplayStyle();
  const isPhone = useIsPhoneViewport();

  /**
   * Facet options carry the window's request count; `expandProps` was dropped
   * because the count in the label is what makes the option worth reading.
   * A selected value missing from a capped response is re-added, so the control
   * can never render blank while its filter is still applied.
   */
  const facetMulti = (
    key: EventFilterKey,
    labelKey: MessageKey,
    values: UsageFacets[keyof UsageFacets] | undefined,
  ) => {
    const selected = committedParams[key] ?? [];
    return (
      <SearchSelect
        className="req-facet-select"
        mode="multiple"
        label={t(labelKey)}
        placeholder={t(labelKey)}
        value={selected}
        allowClear
        maxTagCount="responsive"
        showSearch={{ optionFilterProp: 'label' }}
        optionRender={(option) => renderFacetOption(renderFacetMark, key, option)}
        onChange={(next) => onFilterChange(key, next as string[])}
        options={mergeFacetOptions(
          values,
          selected,
          // The provider dimension is stored as CPA's key, so it is labelled with
          // the operator's own name for that line; the value stays the key.
          key === 'provider'
            ? (entry) => providerFacetLabel(resolveProviderName(entry.value), entry.requests)
            : usageFacetLabel,
          (value) =>
            key === 'provider'
              ? resolveProviderName(value)
              : key === 'auth_index'
                ? (credentialOptionLabel(credentials.get(value)) ? `${credentialOptionLabel(credentials.get(value))} (${value})` : value)
                : value,
        )}
        notFoundContent={facetsFailed ? t('events.facets_error') : undefined}
      />
    );
  };

  const searchInput = (
    <SearchInput
      className="request-search"
      label={t('events.search_hint')}
      placeholder={t('events.search_placeholder')}
      value={search}
      onChange={onSearchChange}
    />
  );
  const timeWindow = (
    <TimeRangeControl
      preset={query.preset}
      from={query.from}
      to={query.to}
      onChange={onTimeWindowChange}
    />
  );
  const resultFilter = (
    <Segmented
      className="req-result-segmented"
      aria-label={t('events.col_result')}
      value={query.result}
      onChange={(value) => {
        onResultChange(value as UsageResultFilter);
      }}
      options={(['all', 'success', 'failed'] as const).map((value) => ({
        value,
        // The marker reuses the Result column's own vocabulary, so
        // "success" and "failed" mean the same thing in the filter and
        // in the list it filters. 'all' gets none: it is the absence of
        // a verdict, and two bullets would read as a third outcome.
        label: (
          <span className="req-result-option">
            {value !== 'all' && <ResultMarker kind={value} />}
            <span className="glyph-label">{t(`events.filter_${value}`)}</span>
          </span>
        ),
      }))}
    />
  );
  const moreFilters = (
    <Button
      className="req-more-filters"
      aria-label={t('events.more_filters')}
      icon={<FilterOutlined />}
      onClick={onOpenFilters}
    >
      {/* Beside the search box on a phone the glyph and the count are the control; its name
          stays in the accessible label. */}
      {isPhone ? null : t('events.more_filters')}
      {filterCount > 0 ? <span className="req-more-filters-count">{filterCount}</span> : null}
    </Button>
  );
  const facetsNote = facetsFailed && (
    <span className="req-facets-note" role="status">
      {t('events.facets_error')}
    </span>
  );
  // The reset comes last in its row, so its arrival moves nothing that was already there. On a
  // phone it is the glyph beside the filter button; the search field gives up the room.
  const resetFilters = hasActiveFilter && (isPhone ? (
    <ToolButton variant="ghost" className="req-reset-filters" onClick={onClearFilters} icon={<ClearOutlined />} label={t('events.reset')} />
  ) : (
    <Button variant="ghost" className="req-reset-filters" onClick={onClearFilters} aria-label={t('events.reset')}>
      {t('events.reset')}
      <span className="req-reset-count">{activeFilterCount || 1}</span>
    </Button>
  ));
  const groupingSelect = (
    <Select
      aria-label={t('events.group_by')}
      value={grouping}
      onChange={(value) => onGroupingChange(value as EventGrouping)}
      options={EVENT_GROUPING_VALUES.map((value) => ({
        value,
        label: t(`events.group_${value}`),
      }))}
    />
  );
  const modelViewToggle = (
    <Segmented
      className="req-model-view-toggle"
      value={modelView}
      onChange={(value) => setModelView(value as ModelChartView)}
      options={[
        { value: 'call', label: t('dash.models.view_call') },
        { value: 'model', label: t('dash.models.view_model') },
      ]}
      aria-label={t('events.model_view_toggle')}
    />
  );

  // A phone gets the same controls in three fixed rows, each filling the width: what is typed and
  // the way into every filter; the window and the verdict; how the list is grouped and named. The
  // model and provider facets are in the filter panel there, beside the other facets. Nothing slides
  // sideways under the thumb, which fought the list's own scroll.
  if (isPhone) {
    return (
      <section className="request-toolbar is-phone" aria-label={t('events.filters')}>
        <div className="request-filters">
          {searchInput}
          {moreFilters}
          {resetFilters}
        </div>
        <div className="request-phone-row">
          {timeWindow}
          {resultFilter}
        </div>
        <div className="request-phone-row">
          {groupingSelect}
          {modelViewToggle}
        </div>
        {facetsNote}
      </section>
    );
  }

  return (
    <section className="request-toolbar" aria-label={t('events.filters')}>
      <div className="request-filters">
        {searchInput}
        {timeWindow}
        {resultFilter}
        {facetMulti('model', 'events.col_model', facets?.models)}
        {facetMulti('provider', 'events.provider', facets?.providers)}
        {moreFilters}
      </div>
      <div className="request-toolbar-bottom">
        <div className="request-actions">
          {groupingSelect}
          {modelViewToggle}
          {resetFilters}
        </div>
        {(facetsNote || columnsControl) && (
          <div className="request-toolbar-end">
            {facetsNote}
            {columnsControl}
          </div>
        )}
      </div>
    </section>
  );
});
