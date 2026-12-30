import { requestCostDisplay, requestCostReading } from './requestCostReading';
import type { TipCard, TipRow } from '../../../shared/components/common/tipCard';
import { requestTipCard } from './RequestTooltip';
import { tokenComposition, tokenSegmentColor, TOKEN_SEGMENT_LABELS } from '../../../shared/types/requestDetailSummary';
import { formatModelShare } from '../../../shared/types/dashboardModels';
import { useDisplayCurrency } from '../../../shared/types/CurrencyDisplayContext';
import type { DisplayCurrency } from '../../../shared/types/currencyDisplay';
import { useTimeZone } from '../../../shared/utils/TimeZoneProvider';
import React from 'react';

import { NonStreamOutlined, WebsocketOutlined, ThunderboltFilled, CopyOutlined, DollarOutlined, RightOutlined, SwapOutlined } from '../../../shared/components/icons';
import { formatRequestTimestampWithIso } from './requestTimestamp';
import { ProviderBrandIcon } from '../../../shared/components/LobeIcon';
import { useI18n } from '../../../shared/i18n';
import type { TFunc } from '../../../shared/i18n/catalog';
import { useOpenPriceEditor } from '../../pricing/components/PricingEditorContext';
import { copyText } from '../../../shared/utils/clipboard';
import { maskKeyText } from '../../../shared/utils/maskKey';
import { cacheScaleMix, formatCacheRate } from '../../../shared/theme/cacheScale';
import { durationScaleMix } from '../../../shared/theme/durationScale';
import { effortBadgeName } from '../../../shared/theme/effortScale';
import type { UsageEvent } from '../../../shared/types/usageEvents';
import {
  resolveProviderInfo,
  type CredentialIndex,
  type ProviderLookupEntry,
  type ProviderResolutionArchive,
  type ResolvedProviderInfo,
} from '../../../shared/types/usageEventIdentity';
import type { PluginOAuthLogos } from '../../../shared/types/pluginOAuthProviders';
import {
  eventCacheRate,
  eventTokensPerSecond,
  tpsCalculationHintKey,
  formatEventDuration,
  hasMeasurableTTFT,
  isFastTierEvent,
  fastTierHintKey,
  requestTransport,
} from '../../../shared/types/usageEventMetrics';
import {
  eventKeyLabel,
  eventResultLabelKey,
} from '../../../shared/types/usageEventLabels';
import { clientDisplayName, eventClientId } from '../../../shared/types/clientAgents';
import { ClientMark } from '../../../shared/components/common/ClientMark';
import { REQUEST_COLUMN_IDS, requestColumnAlignClass, type RequestColumnId } from './requestColumns';
import { ModelMark } from '../../../shared/components/ModelMark';
import { useTokenDisplayStyle } from '../../../shared/types/tokenDisplayContext';
import { formatTokens, formatTokensFull } from '../../../shared/types/tokenDisplay';
import type { TpsCalculationMode } from '../../../shared/types/tpsCalculation';
import { useToast } from '../../../shared/components/feedback';
import { isRangeCheckboxClick, rowClickIntent } from '../../../shared/types/rowSelection';
import './RequestList.css';
import './requestMarks.css';
import { StatusLabel } from '../../../shared/components/common/StatusLabel';
import { EffortTag, Tag } from '../../../shared/components/common/Tag';

const DEFAULT_INT_FORMATTER = new Intl.NumberFormat('en');

export function buildRequestModelTipCard(event: UsageEvent, isCallView: boolean, t: TFunc): TipCard | null {
  const rows: TipRow[] = [];
  const isAliased = Boolean(event.model_alias && event.model_alias !== event.model);
  if (isAliased) {
    rows.push({ label: t('events.call_model'), value: event.model_alias!, isMono: true });
    rows.push({ label: t('events.request_model'), value: event.model, isMono: true });
  }
  if (event.response_model && event.model_substituted) {
    if (!isAliased && event.model) rows.push({ label: t(isCallView ? 'events.call_model' : 'events.request_model'), value: event.model, isMono: true });
    rows.push({ label: t('events.served_model'), value: event.response_model, isMono: true });
  }
  return rows.length > 0 ? { rows } : null;
}

export function buildRequestTokensTipCard(event: UsageEvent, t: TFunc): TipCard {
  const tokenParts = tokenComposition(event.tokens);
  const tokensDrawn = tokenParts.segments.reduce((sum, segment) => sum + segment.value, 0);
  return {
    heading: `${formatTokensFull(event.tokens.total)} ${t('dash.unit_tokens')}`,
    rows: tokenParts.segments.map((segment) => ({
      label: t(TOKEN_SEGMENT_LABELS[segment.key]),
      value: formatTokensFull(segment.value),
      share: tokenParts.isReconciled ? formatModelShare(segment.value, tokensDrawn) : undefined,
      color: tokenSegmentColor(segment.key),
      isFigure: true,
    })),
    notes: [
      tokenParts.unplacedReasoning > 0
        && t('events.token_unplaced_reasoning', { count: formatTokensFull(tokenParts.unplacedReasoning) }),
    ],
  };
}

export function buildRequestCacheTip(event: UsageEvent, t: TFunc): string {
  const cache = eventCacheRate(event.tokens);
  return cache.hasData
    ? t('events.cache_rate_tooltip', {
        rate: formatCacheRate(cache.rate),
        count: DEFAULT_INT_FORMATTER.format(cache.cached),
      })
    : t('events.cache_no_data');
}

export function buildRequestTpsTip(event: UsageEvent, tpsMode: TpsCalculationMode, t: TFunc): string | null {
  const tpsInfo = eventTokensPerSecond(event, tpsMode);
  if (tpsInfo.basis === null) return null;
  return `${t(tpsCalculationHintKey(tpsInfo.basis))} (${tpsInfo.formatted})`;
}

const LAZY_MODEL_TIP_ATTRS = { 'data-request-tooltip': '', 'data-request-tip': 'model' } as const;
const LAZY_TOKENS_TIP_ATTRS = { 'data-request-tooltip': '', 'data-request-tip': 'tokens' } as const;
const LAZY_COST_METERED_TIP_ATTRS = { 'data-request-tooltip': '', 'data-request-tip': 'cost-metered' } as const;
const LAZY_COST_UNPRICED_TIP_ATTRS = { 'data-request-tooltip': '', 'data-request-tip': 'cost-unpriced' } as const;
const LAZY_CACHE_TIP_ATTRS = { 'data-request-tooltip': '', 'data-request-tip': 'cache' } as const;
const LAZY_TPS_TIP_ATTRS = { 'data-request-tooltip': '', 'data-request-tip': 'tps' } as const;

export interface RequestRowProps {
  event: UsageEvent;
  credentials: CredentialIndex;
  providerIcons?: Record<string, string>;
  configuredProviders?: ProviderLookupEntry[];
  /** Logos published by installed plugins, keyed by the OAuth provider they register. */
  pluginLogos?: PluginOAuthLogos;
  multiPortalKeys?: ReadonlySet<string>;
  /** Titles plugins give the OAuth providers they register. */
  pluginTitles?: ReadonlyMap<string, string>;
  /** The provider catalog read has not settled, so a resolved name is a placeholder for now. */
  isProviderCatalogUnknown?: boolean;
  archive?: ProviderResolutionArchive;
  /** Pre-read model icon overrides from the list owner so each row avoids its own QueryObserver. */
  modelIcons?: Record<string, string>;
  /** Optional list-level memoized provider resolver returning stable references per identity key. */
  resolveProvider?: (event: UsageEvent) => ResolvedProviderInfo;
  /** Defer structured TipCard and verbose tooltip serialization until the cell is hovered/focused. */
  isLazyTooltips?: boolean;
  onOpen: (id: number) => void;
  isSelected?: boolean;
  /** Whether the row is picked. */
  isChecked?: boolean;
  /** Whether a choice is under way: the row shows its checkbox, and a plain click picks it. */
  isSelecting?: boolean;
  /** A pick of the row; `isRange` is a Shift click, which runs from the last row picked. */
  onToggleSelect: (id: number, isRange: boolean) => void;
  /** Column sequence matching the header and CSS grid template. */
  columnOrder?: readonly RequestColumnId[];
}

/** Hoisted list-level preferences & callbacks so virtualized rows skip 6 Context reads per row. */
export interface RequestRowContext {
  timeZone: string;
  lang: ReturnType<typeof useI18n>['lang'];
  t: TFunc;
  toast: ReturnType<typeof useToast>;
  openPriceEditor: ReturnType<typeof useOpenPriceEditor>;
  currency: DisplayCurrency;
  tokenStyle: ReturnType<typeof useTokenDisplayStyle>['style'];
  tpsMode: TpsCalculationMode;
  modelView: ReturnType<typeof useTokenDisplayStyle>['modelView'];
  showModelIcons: boolean;
}

export interface RequestRowViewProps extends RequestRowProps {
  rowContext: RequestRowContext;
}

export const RequestRowView = React.memo<RequestRowViewProps>(
  ({
    event,
    credentials,
    providerIcons = {},
    configuredProviders = [],
    pluginLogos = {},
    multiPortalKeys,
    pluginTitles,
    isProviderCatalogUnknown = false,
    archive,
    modelIcons,
    resolveProvider,
    isLazyTooltips = false,
    onOpen,
    isSelected = false,
    isChecked = false,
    isSelecting = false,
    onToggleSelect,
    columnOrder = REQUEST_COLUMN_IDS,
    rowContext,
  }) => {
    const {
      timeZone,
      lang,
      t,
      toast,
      openPriceEditor,
      currency,
      tokenStyle,
      tpsMode,
      modelView,
      showModelIcons,
    } = rowContext;
    const cost = isLazyTooltips
      ? requestCostDisplay(event, currency, lang, t)
      : requestCostReading(event, currency, lang, t);
    const isCallView = modelView === 'call';
    const callModel = event.model_alias || event.model;
    const requestModel = event.model;
    const hasServedModel = Boolean(event.model_substituted && event.response_model);
    const hasRoutedModel = isCallView && callModel !== requestModel && Boolean(requestModel);
    const displayModel = (isCallView ? callModel : requestModel) || t('events.not_captured');
    const hasModelTip = Boolean((event.model_alias && event.model_alias !== event.model) || hasServedModel);

    // The hint earns its place only when the request named more than one model: the call alias, the
    // model it was sent as and the one that answered, one row each. A single model is the cell's own
    // text, so it is offered only when the cell cuts it off.
    const modelTip = React.useMemo(() => {
      if (isLazyTooltips || !hasModelTip) return null;
      const card = buildRequestModelTipCard(event, isCallView, t);
      return card ? requestTipCard(card) : null;
    }, [isLazyTooltips, hasModelTip, event, isCallView, t]);

    const providerInfo = resolveProvider
      ? resolveProvider(event)
      : resolveProviderInfo(
          event,
          credentials,
          providerIcons,
          configuredProviders,
          pluginLogos,
          isProviderCatalogUnknown,
          pluginTitles,
          multiPortalKeys,
          archive,
        );

    // File-backed credentials (OAuth and file-backed API-key plugins) name their
    // credential profile on the second line; configured API-key providers print
    // their configured account-id and/or server-resolved key mask instead
    // (re-rendered here so this surface can never print an unmasked secret even
    // if a future response carried one).
    const isFileBackedCredential = providerInfo.isOAuth || Boolean(providerInfo.isFileCredential);
    const providerKeyMask = isFileBackedCredential ? '' : maskKeyText(event.provider_key_mask);
    const accountId = event.account_id?.trim() || '';

    // 2. Cache rate calculation, plus its stop on the 0–100% colour scale.
    //    The scale stops are design tokens; the badge mixes them in OKLCH via
    //    CSS, so no colour is named here.
    const cache = eventCacheRate(event.tokens);
    const cacheLabel = cache.hasData ? formatCacheRate(cache.rate) : '—';
    const cacheScale = cacheScaleMix(cache.rate);
    const cacheScaleStyle = cache.hasData
      ? ({
          '--cache-rate-from': cacheScale.from,
          '--cache-rate-to': cacheScale.to,
          '--cache-rate-from-share': cacheScale.fromShare,
        } as React.CSSProperties)
      : undefined;

    const tpsInfo = eventTokensPerSecond(event, tpsMode);
    // Duration is one reading on one ramp: the stops are tokens and CSS mixes them,
    // so no colour is named here. TTFT is request detail, not a verdict on the
    // request, and stays in the secondary ink its label uses.
    const durationScale = durationScaleMix(event.latency_ms);
    const durationScaleStyle = durationScale
      ? ({
          '--duration-from': durationScale.from,
          '--duration-to': durationScale.to,
          '--duration-from-share': durationScale.fromShare,
        } as React.CSSProperties)
      : undefined;
    const effortLabel = effortBadgeName(event.reasoning_effort);
    const tokenParts = tokenComposition(event.tokens);
    const transport = requestTransport(event);
    const isFastTier = isFastTierEvent(event);

    const keyLabel = eventKeyLabel(event);
    const clientId = eventClientId(event);
    const userAgent = event.user_agent?.trim();
    const resultLabel = t(eventResultLabelKey(event));
    const copyRequestId = () => {
      if (!event.request_id) return;
      // The quick-copy control carries no success state of its own, so a silent
      // failure would read exactly like a copy that worked.
      void copyText(event.request_id).then((copied) => {
        if (!copied) toast.error(t('common.copy_failed'));
      });
    };

    const { shortTime: formattedTime, fullTime, isoTime } = React.useMemo(
      () => formatRequestTimestampWithIso(event.timestamp_ms),
      [event.timestamp_ms, timeZone],
    );

    const cells: Record<RequestColumnId, React.ReactNode> = {
      time: (
        <div key="time" className={`req-col req-col-time ${requestColumnAlignClass('time')}`}>
          <time dateTime={isoTime} className="req-time-text" data-request-tooltip={fullTime}>
            {formattedTime}
          </time>
          <div className="req-time-sub">
            <span
              className="req-time-sub-id glyph-label is-clipped"
              data-request-tooltip={event.request_id || undefined}
              data-request-tooltip-overflow=""
            >
              {event.request_id || t('events.no_request_id')}
            </span>
            {event.request_id ? (
              <button
                type="button"
                className="req-id-quick-copy"
                data-request-tooltip={t('common.copy')}
                aria-label={`${t('common.copy')}: ${event.request_id}`}
                onClick={(e) => {
                  e.stopPropagation();
                  copyRequestId();
                }}
                onKeyDown={(e) => e.stopPropagation()}
              >
                <CopyOutlined />
              </button>
            ) : null}
          </div>
        </div>
      ),
      result: (
        <div key="result" className={`req-col req-col-result ${requestColumnAlignClass('result')}`}>
          {event.failed && event.fail_status_code ? (
            // The status is what the list knows; the popup reads the upstream's
            // error body for this record when the pill is hovered or focused.
            <StatusLabel
              variant="chip"
              tone="danger"
              className="req-result-pill has-detail"
              data-request-failure={event.id}
              data-request-tooltip={`HTTP ${event.fail_status_code}`}
            >
              {resultLabel}
            </StatusLabel>
          ) : (
            <StatusLabel
              variant="chip"
              tone={event.failed ? 'danger' : 'success'}
              className="req-result-pill"
              data-request-tooltip={resultLabel}
              data-request-tooltip-overflow=""
            >
              {resultLabel}
            </StatusLabel>
          )}
        </div>
      ),
      provider: (
        <div key="provider" className={`req-col req-col-provider ${requestColumnAlignClass('provider')}`}>
          <div className="req-provider-icon-wrapper">
            <ProviderBrandIcon mark={providerInfo} size={20} />
          </div>
          <div className="req-provider-content">
            <div className="req-provider-title-row">
              <strong
                className="req-provider-title"
                data-request-tooltip={providerInfo.title}
                data-request-tooltip-overflow=""
              >
                {providerInfo.title}
              </strong>
              {providerInfo.isOAuth && (
                <Tag size="small" className="req-badge-oauth" data-request-tooltip={t('events.oauth_badge')}>
                  OAuth
                </Tag>
              )}
              {providerInfo.isIdentityUnknown && (
                <Tag size="small" tone="warn" className="req-badge-unresolved" data-request-tooltip={t('events.provider_unresolved')}>
                  {t('events.provider_unresolved_badge')}
                </Tag>
              )}
            </div>
            {isFileBackedCredential && providerInfo.credential && (
              <span
                className="req-provider-credential"
                data-request-tooltip={providerInfo.credential}
                data-request-tooltip-overflow=""
              >
                {providerInfo.credential}
              </span>
            )}
            {!isFileBackedCredential && (accountId || providerKeyMask) && (
              accountId && providerKeyMask ? (
                <span
                  className="req-provider-credential req-provider-meta"
                  data-request-tooltip={t('events.account_id_with_key_tip', { account: accountId, key: providerKeyMask })}
                >
                  <span className="req-provider-account" data-testid="request-account-id">{accountId}</span>
                  <span className="req-provider-key">{providerKeyMask}</span>
                </span>
              ) : accountId ? (
                <span
                  className="req-provider-credential req-provider-account"
                  data-testid="request-account-id"
                  data-request-tooltip={t('events.account_id_tip', { account: accountId })}
                >
                  {accountId}
                </span>
              ) : (
                <span
                  className="req-provider-credential req-provider-key"
                  data-request-tooltip={providerKeyMask}
                  data-request-tooltip-overflow=""
                >
                  {providerKeyMask}
                </span>
              )
            )}
          </div>
        </div>
      ),
      model: (
        <div key="model" className={`req-col req-col-model ${requestColumnAlignClass('model')}`}>
          <div className="req-model-primary">
            {showModelIcons && (
              <ModelMark
                model={displayModel}
                fallbackModel={event.model}
                modelIcons={modelIcons}
                size={16}
                className="req-model-mark"
              />
            )}
            <strong
              className="req-model-name glyph-label is-clipped"
              {...(isLazyTooltips
                ? (hasModelTip
                    ? LAZY_MODEL_TIP_ATTRS
                    : { 'data-request-tooltip': displayModel, 'data-request-tooltip-overflow': '' })
                : (modelTip ?? { 'data-request-tooltip': displayModel, 'data-request-tooltip-overflow': '' }))}
            >
              {displayModel}
            </strong>
            {!event.generate && (
              <Tag size="small" className="req-preflight-badge" data-request-tooltip={t('events.preflight_hint')}>
                {t('events.preflight')}
              </Tag>
            )}
          </div>
          {/* Substitutions take priority over routing detail to keep the cell
              within two lines; the routed name remains in the primary tooltip. */}
          {hasServedModel && event.response_model ? (
            <span
              className="req-model-served"
              data-testid="request-served-model"
              data-request-tooltip={t('events.served_model_differs', { served: event.response_model })}
            >
              <SwapOutlined className="req-model-served-icon" aria-hidden />
              <span className="req-model-served-name glyph-label is-clipped">{event.response_model}</span>
            </span>
          ) : hasRoutedModel ? (
            <span
              className="req-model-routed"
              data-testid="request-routed-model"
              data-request-tooltip={`${t('events.request_model')}: ${requestModel}`}
            >
              <RightOutlined className="rtl-mirror req-model-served-icon" aria-hidden />
              <span className="req-model-served-name glyph-label is-clipped">{requestModel}</span>
            </span>
          ) : null}
        </div>
      ),
      mode: (() => {
        const hasModeMarks = Boolean(event.reasoning_effort || isFastTier || transport === 'websocket' || transport === 'http');
        return (
          <div key="mode" className={`req-col req-col-mode ${requestColumnAlignClass('mode')}${hasModeMarks ? '' : ' is-empty'}`}>
            {hasModeMarks ? (
              <div className="req-mode-marks">
                {event.reasoning_effort && (
                  <EffortTag
                    effort={event.reasoning_effort}
                    className="req-effort-badge"
                    data-request-tooltip={`${t('events.reasoning_effort')}: ${effortLabel}`}
                  />
                )}
                {isFastTier && (
                  <span
                    className="req-mode-mark req-fast-icon"
                    role="img"
                    aria-label={t(fastTierHintKey(event), { tier: event.resolved_service_tier ?? '' })}
                    data-testid="request-fast-tier"
                    data-request-tooltip={t(fastTierHintKey(event), { tier: event.resolved_service_tier ?? '' })}
                  >
                    <ThunderboltFilled />
                  </span>
                )}
                {transport === 'websocket' && (
                  <span
                    className="req-mode-mark req-websocket-icon"
                    role="img"
                    aria-label={t('events.websocket_hint')}
                    data-request-tooltip={t('events.websocket_hint')}
                  >
                    <WebsocketOutlined />
                  </span>
                )}
                {transport === 'http' && (
                  <span
                    className="req-mode-mark req-non-stream-icon"
                    role="img"
                    aria-label={t('events.non_stream_hint')}
                    data-request-tooltip={t('events.non_stream_hint')}
                  >
                    <NonStreamOutlined />
                  </span>
                )}
              </div>
            ) : (
              <span className="req-mode-none">—</span>
            )}
          </div>
        );
      })(),
      tps: (
        <div key="tps" className={`req-col req-col-tps ${requestColumnAlignClass('tps')}${tpsInfo.basis === null ? ' is-empty' : ''}`}>
          {tpsInfo.basis !== null ? (
            <span
              className="req-tps-val"
              {...(isLazyTooltips
                ? LAZY_TPS_TIP_ATTRS
                : { 'data-request-tooltip': `${t(tpsCalculationHintKey(tpsInfo.basis))} (${tpsInfo.formatted})` })}
            >
              {tpsInfo.formatted}
            </span>
          ) : (
            <span className="req-tps-none">—</span>
          )}
        </div>
      ),
      latency: (
        <div key="latency" className={`req-col req-col-latency ${requestColumnAlignClass('latency')}`}>
          {durationScaleStyle ? (
            <strong className="req-latency-val req-timing-value" style={durationScaleStyle}>
              {formatEventDuration(event.latency_ms)}
            </strong>
          ) : (
            <strong className="req-latency-val">
              {formatEventDuration(event.latency_ms)}
            </strong>
          )}
          {hasMeasurableTTFT(event) && (
            <span className="req-ttft-val">
              TTFT {formatEventDuration(event.ttft_ms)}
            </span>
          )}
        </div>
      ),
      tokens: (
        <div key="tokens" className={`req-col req-col-tokens ${requestColumnAlignClass('tokens')}`}>
          {/* The total over a bar of where the tokens went, the drawer's composition at the list's
              scale: the bar answers how the request spent its tokens at a glance, and the card
              that both carry reads every part exactly. */}
          <div
            className="req-tokens"
            {...(isLazyTooltips ? LAZY_TOKENS_TIP_ATTRS : requestTipCard(buildRequestTokensTipCard(event, t)))}
          >
            <div className="req-tokens-total">
              <strong>{formatTokens(event.tokens.total, tokenStyle)}</strong>
              <small>tokens</small>
            </div>
            {tokenParts.isReconciled && (
              <div className="req-token-bar" aria-hidden>
                {tokenParts.segments.map((segment) => (
                  <span
                    key={segment.key}
                    className={`req-bar-seg is-${segment.key}`}
                    style={{ flexGrow: segment.value }}
                  />
                ))}
              </div>
            )}
          </div>
        </div>
      ),
      cost: (
        // Missing prices can be configured for future requests; unresolved
        // accounting cannot be repaired by changing the model's price.
        <div key="cost" className={`req-col req-col-cost ${requestColumnAlignClass('cost')}`}>
          {cost.kind === 'metered' ? (
            <strong
              className="req-cost-val req-cost-meter"
              tabIndex={0}
              {...(isLazyTooltips
                ? LAZY_COST_METERED_TIP_ATTRS
                : (cost.estimate ? requestTipCard(cost.estimate) : undefined))}
            >
              {cost.value}
            </strong>
          ) : cost.kind === 'estimated' ? (
            <strong className="req-cost-val">{cost.value}</strong>
          ) : (
            <>
              <span
                className="req-cost-none"
                {...(isLazyTooltips
                  ? LAZY_COST_UNPRICED_TIP_ATTRS
                  : (cost.reason ? { 'data-request-tooltip': cost.reason } : undefined))}
              >
                —
              </span>
              {openPriceEditor && event.model && event.model !== 'unknown' && event.pricing_status !== 'legacy_unpriced' && (!event.token_accounting || event.token_accounting.status === 'complete') && (
                <button
                  type="button"
                  className="req-cost-set"
                  aria-label={t('cost.set_price', { model: event.model })}
                  data-request-tooltip={t('cost.set_price', { model: event.model })}
                  // The row opens the record; this control opens the price editor instead.
                  onClick={(e) => {
                    e.stopPropagation();
                    openPriceEditor(event.model);
                  }}
                  onKeyDown={(e) => e.stopPropagation()}
                  data-testid="request-set-price"
                >
                  <DollarOutlined />
                </button>
              )}
            </>
          )}
        </div>
      ),
      cache: (
        <div key="cache" className={`req-col req-col-cache ${requestColumnAlignClass('cache')}`}>
          {/* One badge for every reading: 0% keeps the pill and the dot — it
              is a real value, not a missing one. Only the no-data case drops
              to the neutral stop. The cached count lives in the tooltip: as a
              second line here it wrapped at six-digit volumes and pushed the
              row taller. */}
          <span
            className={`req-cache-pill${cache.hasData ? '' : ' is-empty'}`}
            style={cacheScaleStyle}
            {...(isLazyTooltips
              ? LAZY_CACHE_TIP_ATTRS
              : {
                  'data-request-tooltip': cache.hasData
                    ? t('events.cache_rate_tooltip', {
                        rate: cacheLabel,
                        count: DEFAULT_INT_FORMATTER.format(cache.cached),
                      })
                    : t('events.cache_no_data'),
                })}
          >
            <i className="req-cache-bullet" />
            {cacheLabel}
          </span>
        </div>
      ),
      key: (
        <div key="key" className={`req-col req-col-key ${requestColumnAlignClass('key')}`}>
          <span className="req-key-val" data-request-tooltip={keyLabel} data-request-tooltip-overflow="">
            {keyLabel}
          </span>
        </div>
      ),
      client: (
        <div key="client" className={`req-col req-col-client ${requestColumnAlignClass('client')}`}>
          {clientId ? (
            <span className="req-client" data-request-tooltip={userAgent || undefined}>
              <span className="req-client-mark" aria-hidden="true">
                <ClientMark id={clientId} category={event.client_agent_category} />
              </span>
              <span className="req-client-name">{clientDisplayName(clientId, t)}</span>
            </span>
          ) : (
            <span className="req-client-name is-empty">—</span>
          )}
        </div>
      ),
    };

    return (
      <div
        data-record={event.id}
        role="button"
        tabIndex={0}
        data-request-event-id={event.id}
        className={`request-row${isSelected ? ' is-selected' : ''}${isChecked ? ' is-checked' : ''}${tpsInfo.basis !== null ? ' has-tps' : ''}`}
        // Shift extends a choice, so it must not also start a text selection across the rows.
        onMouseDown={(e) => { if (e.shiftKey) e.preventDefault(); }}
        onClick={(e) => {
          const intent = rowClickIntent(e, isSelecting);
          if (intent === 'open') onOpen(event.id);
          else onToggleSelect(event.id, intent === 'range');
        }}
        onKeyDown={(e) => {
          if (e.target !== e.currentTarget) return;
          if (e.key === 'Enter' || e.key === ' ') {
            e.preventDefault();
            onOpen(event.id);
          }
        }}
        aria-label={`${t('common.details')}: ${displayModel}, ${event.request_id || event.id}`}
      >
        {/* The checkbox picks the row; neither a click nor a key on it may also reach the row. It
            stays mounted so its column can open and close around it. */}
        <label
          className="req-select select-reveal"
          data-hidden={isSelecting ? undefined : ''}
          onClick={(e) => e.stopPropagation()}
          onKeyDown={(e) => e.stopPropagation()}
        >
          <input
            type="checkbox"
            className="req-select-box"
            checked={isChecked}
            aria-label={t('events.select_row', { id: event.request_id || event.id })}
            onChange={(e) => onToggleSelect(event.id, isRangeCheckboxClick(e.nativeEvent as MouseEvent))}
          />
        </label>

        {columnOrder.map((colId) => cells[colId])}

        {/* Row Action Chevron */}
        <RightOutlined className="rtl-mirror request-chevron" />
      </div>
    );
  },
);

RequestRowView.displayName = 'RequestRowView';

export const RequestRow = React.memo<RequestRowProps>(function RequestRow(props) {
  const timeZone = useTimeZone();
  const { lang, t } = useI18n();
  const toast = useToast();
  const openPriceEditor = useOpenPriceEditor();
  const { currency } = useDisplayCurrency();
  const { style: tokenStyle, tpsMode, modelView, showModelIcons } = useTokenDisplayStyle();
  const rowContext = React.useMemo<RequestRowContext>(
    () => ({
      timeZone,
      lang,
      t,
      toast,
      openPriceEditor,
      currency,
      tokenStyle,
      tpsMode,
      modelView,
      showModelIcons,
    }),
    [timeZone, lang, t, toast, openPriceEditor, currency, tokenStyle, tpsMode, modelView, showModelIcons],
  );
  return <RequestRowView {...props} rowContext={rowContext} />;
});




