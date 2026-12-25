import { useTimeZone } from '../../../shared/utils/TimeZoneProvider';
import React from 'react';
import { Collapse } from '@/shared/components/common/Collapse';
import { Fold } from '../../../shared/components/common/Fold';
import { usePrefersReducedMotion } from '../../../shared/hooks/usePrefersReducedMotion';
import { Button } from '@/shared/components/ui/button';
import { Segmented } from '@/shared/components/ui/segmented';
import { DeclarativeTabs } from '@/shared/components/common/DeclarativeTabs';
import { NumberInput } from '../../../shared/components/common/NumberInput';
import { ParagraphPlaceholder } from '../../../shared/components/common/ContentPlaceholder';
import dayjs from '../../../shared/utils/time';
import { cn } from '@/shared/lib/utils';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { EditOutlined, LinkOutlined, PlusOutlined, ThunderboltOutlined } from '../../../shared/components/icons';
import { api } from '../../../shared/api/client';
import { pricingErrorText } from './pricingErrors';
import { useT } from '../../../shared/i18n';
import { StatusLabel, type StatusTone } from '../../../shared/components/common/StatusLabel';
import type { ModelPrice, PriceTier, PriceVersion, PricingMode, PricingModelUpdate, UpstreamModel } from '../../../shared/types/pricing';
import {
  formatMultiplier,
  formatRatePer1M,
  modeOf,
  parseRateText,
  rateDelta,
  tierDraftsFrom,
  tiersFromDrafts,
  type RateFields,
  type TierDraft,
} from '../../../shared/types/pricingDisplay';
import { PriceSchedule, RateGrid, TierBadges, TieredPricingEditor, UpstreamPicker, UpstreamSummary, distinctEndpointTag } from './PricingParts';
import { endpointProvenance } from '../../../shared/types/pricingDisplay';
import { MetaLine } from '../../../shared/components/common/MetaLine';
import { PRICING_QUERY_KEYS, pricingBookSwr } from './pricingQueries';
import { channelIdentity } from './pricingIdentity';
import styles from './Pricing.module.css';
import { confirmModal, LoadFailure, Notice, useToast } from '../../../shared/components/feedback';
import { AppDrawer } from '../../../shared/components/common/AppDrawer';
import { ConfirmAction } from '../../../shared/components/common/ConfirmAction';
import { FactList } from '../../../shared/components/common/FactList';
import { SectionHeading } from '../../../shared/components/common/SectionHeading';
import { InfoHint } from '../../../shared/components/common/InfoHint';
import { ProviderBrandIcon } from '../../../shared/components/LobeIcon';
import { useProviderBranding } from '../../../shared/hooks/useProviderBranding';
import { useSwrQuery } from '../../../shared/performance/swrContract';
import { modelScopes, type PriceScope } from '../../../shared/types/pricingBook';

export interface PriceEditorDrawerProps {
  model: string;
  /** The scope the drawer opens on: a channel's own price, or the shared price when absent. */
  channel?: string;
  initialMode?: PricingMode;
  initialUpstream?: UpstreamModel;
  isOpen: boolean;
  onClose: () => void;
}

interface CustomRatesDraft {
  prompt: string;
  completion: string;
  cacheRead: string;
  cacheWrite: string;
}

const EMPTY_RATES: CustomRatesDraft = { prompt: '', completion: '', cacheRead: '', cacheWrite: '' };

function ratesDraftFrom(price: RateFields): CustomRatesDraft {
  return {
    prompt: String(price.prompt_price_per_1m),
    completion: String(price.completion_price_per_1m),
    cacheRead: String(price.cache_read_price_per_1m),
    cacheWrite: String(price.cache_write_price_per_1m),
  };
}

function upstreamRates(model: UpstreamModel): RateFields {
  return {
    prompt_price_per_1m: model.prompt_price_per_1m,
    completion_price_per_1m: model.completion_price_per_1m,
    cache_read_price_per_1m: model.cache_read_price_per_1m,
    cache_write_price_per_1m: model.cache_write_price_per_1m,
  };
}

const MODE_ICONS: Record<PricingMode, React.ReactNode> = {
  auto: <ThunderboltOutlined />,
  linked: <LinkOutlined />,
  custom: <EditOutlined />,
};

/** Frames a refused save waits for its first mark to be drawn before it stops looking. */
const REVEAL_FRAMES = 6;

export function modeTone(mode: PricingMode | null): StatusTone {
  if (mode === null) return 'warn';
  return mode === 'custom' ? 'accent' : 'success';
}

/**
 * Decides how one model is priced: follow OpenRouter automatically, follow one chosen OpenRouter
 * model, or use the operator's own rates. Every decision prices requests from now on; the drawer
 * says so once, beside the Save button.
 *
 * A model has one shared price and, for any channel that bills differently, that channel's own.
 * The scope tabs name where an edit lands: a channel without its own price shows the shared price
 * it bills at, and pricing it separately is a deliberate step rather than a side effect of editing.
 */
export const PriceEditorDrawer: React.FC<PriceEditorDrawerProps> = ({ model, channel: initialChannel, initialMode, initialUpstream, isOpen, onClose }) => {
  useTimeZone();
  const t = useT();
  const toast = useToast();
  const queryClient = useQueryClient();
  const branding = useProviderBranding();
  const book = useSwrQuery(pricingBookSwr, undefined, { enabled: isOpen });

  const [scope, setScope] = React.useState(initialChannel ?? '');
  const channel = scope || undefined;
  const scopes = React.useMemo((): PriceScope[] => {
    const listed = modelScopes(book.data, model);
    return listed.some((item) => item.channel === scope) ? listed : [...listed, { channel: scope, hasOwnPrice: false }];
  }, [book.data, model, scope]);
  const scopeLabel = (value: string) => channelIdentity(value, book.data?.providers, branding).label;

  const detail = useQuery({
    queryKey: PRICING_QUERY_KEYS.model(model, channel),
    queryFn: () => api.getPricingModel(model, channel),
    enabled: isOpen,
    staleTime: 10_000,
  });
  const current: ModelPrice | null = detail.data?.price ?? null;
  const currentMode = current ? modeOf(current) : null;
  const automatic = detail.data?.automatic ?? null;
  const suggestions = React.useMemo(() => detail.data?.suggestions ?? [], [detail.data]);
  const candidate = detail.data?.candidate ?? null;

  const [mode, setMode] = React.useState<PricingMode | null>(channel ? null : initialMode ?? null);
  const [linked, setLinked] = React.useState<UpstreamModel | null>(initialUpstream ?? null);
  const [rates, setRates] = React.useState<CustomRatesDraft>(EMPTY_RATES);
  const [tierDrafts, setTierDrafts] = React.useState<TierDraft[]>([]);
  const [multiplier, setMultiplier] = React.useState<number>(1);
  const [isSeeded, setIsSeeded] = React.useState(false);
  /** Counts refused saves; 0 while the form has not been asked to be complete. */
  const [saveAttempt, setSaveAttempt] = React.useState(0);
  const isRevealPending = React.useRef(false);
  const fieldIdBase = React.useId();
  const bodyRef = React.useRef<HTMLDivElement>(null);
  const isMotionReduced = usePrefersReducedMotion();
  /** A channel without its own price is read-only until the operator chooses to price it separately. */
  const [isOverriding, setIsOverriding] = React.useState(false);
  const isInherited = Boolean(channel && detail.data?.is_inherited);
  const isReadOnly = isInherited && !isOverriding;

  // The first answer decides the starting point: the model's own mode, or for an unpriced model
  // the cheapest route that is still a decision the console can defend - the automatic match, or
  // hand-set rates. A model that only resembles another in name is offered as a choice, never
  // preselected: resemblance is not identity.
  React.useEffect(() => {
    if (!detail.data || isSeeded) return;
    const price = detail.data.price;
    const startMode = (channel ? 'custom' : initialMode)
      ?? (price ? modeOf(price) : detail.data.automatic ? 'auto' : 'custom');
    setMode(startMode);
    if (price) {
      setMultiplier(price.price_multiplier || 1);
      if (channel || modeOf(price) === 'custom') {
        setRates(ratesDraftFrom(price));
        setTierDrafts(tierDraftsFrom(price.tiers, price));
      }
    }
    if (!initialUpstream && startMode === 'linked') {
      const pinned = price && modeOf(price) === 'linked' ? price.upstream_id : '';
      // An existing pin is the model this price follows, even when it is not among the
      // suggestions; the catalog read fills it in. Only a pinless start falls back to the
      // exact match, and never to a merely similar listing.
      setLinked(pinned ? detail.data.suggestions.find((item) => item.id === pinned) ?? null : detail.data.automatic?.model ?? null);
    }
    setIsSeeded(true);
  }, [detail.data, channel, initialMode, initialUpstream, isSeeded]);

  // The draft as first seeded, so changing scope only asks before discarding an actual edit. A pin
  // resolved from the catalog after seeding is the same choice, so a link is compared by its id.
  const draftKey = JSON.stringify([mode, mode === 'linked' ? linked?.id ?? current?.upstream_id ?? '' : '', rates, tierDrafts, multiplier, isOverriding]);
  const baselineRef = React.useRef<string | null>(null);
  React.useEffect(() => {
    if (isSeeded && baselineRef.current === null) baselineRef.current = draftKey;
  }, [isSeeded, draftKey]);
  const isDirty = baselineRef.current !== null && baselineRef.current !== draftKey;

  const enterScope = (next: string) => {
    baselineRef.current = null;
    setScope(next);
    setMode(next ? null : initialMode ?? null);
    setLinked(next ? null : initialUpstream ?? null);
    setRates(EMPTY_RATES);
    setTierDrafts([]);
    setMultiplier(1);
    setIsOverriding(false);
    setIsSeeded(false);
    setSaveAttempt(0);
    // Another scope's tiers are not this one's last saveable state.
    ladderRef.current = null;
    hasLadderRef.current = false;
  };
  const changeScope = (next: string) => {
    // A save closes the editor when it lands, which would drop another scope's edits unasked.
    if (next === scope || save.isPending || remove.isPending) return;
    if (!isDirty) {
      enterScope(next);
      return;
    }
    confirmModal({
      title: t('pricing.scope.discard'),
      okText: t('pricing.scope.discard_ok'),
      danger: true,
      onOk: () => enterScope(next),
    });
  };

  const catalog = useQuery({
    queryKey: PRICING_QUERY_KEYS.catalog,
    queryFn: api.getPricingCatalog,
    enabled: isOpen && mode === 'linked',
    staleTime: 10 * 60_000,
  });
  // A pinned model may not be among the suggestions; resolve it from the stored list once loaded.
  React.useEffect(() => {
    if (mode !== 'linked' || linked || !current?.upstream_id || !catalog.data) return;
    setLinked(catalog.data.models.find((item) => item.id === current.upstream_id) ?? null);
  }, [mode, linked, current, catalog.data]);

  /** The OpenRouter figures a custom price is compared against: only an exact match or the operator's own pin. */
  const reference: UpstreamModel | null = automatic?.model ?? linked ?? null;

  const customRates = React.useMemo(() => ({
    prompt: parseRateText(rates.prompt),
    completion: parseRateText(rates.completion),
    cacheRead: parseRateText(rates.cacheRead),
    cacheWrite: parseRateText(rates.cacheWrite),
  }), [rates]);
  /** The custom base rates as billed, which tier multiples are taken from; null while incomplete. */
  const baseRates = React.useMemo((): RateFields | null => {
    const { prompt, completion, cacheRead, cacheWrite } = customRates;
    if (prompt === undefined || Number.isNaN(prompt) || completion === undefined || Number.isNaN(completion)) return null;
    if (Number.isNaN(cacheRead ?? 0) || Number.isNaN(cacheWrite ?? 0)) return null;
    return {
      prompt_price_per_1m: prompt,
      completion_price_per_1m: completion,
      // An empty cache rate is billed at the input rate, the same rule OpenRouter prices follow.
      cache_read_price_per_1m: cacheRead ?? prompt,
      cache_write_price_per_1m: cacheWrite ?? prompt,
    };
  }, [customRates]);
  const tierResult = React.useMemo(() => tiersFromDrafts(tierDrafts, baseRates), [tierDrafts, baseRates]);
  const isCustomValid = baseRates !== null && 'tiers' in tierResult;
  const showsErrors = saveAttempt > 0;
  // Once the form is whole again the marks are gone, and a tier added after that starts quiet.
  React.useEffect(() => {
    if (isCustomValid && saveAttempt > 0) setSaveAttempt(0);
  }, [isCustomValid, saveAttempt]);
  // The first mark a refused save made, brought into view. It may sit in another service-tier lane,
  // which the tier editor switches to in its own render - one this component's effects never see -
  // so the lookup is retried on the next few frames until that lane has drawn it.
  React.useEffect(() => {
    if (saveAttempt === 0 || !isRevealPending.current) return undefined;
    let frame = 0;
    let tries = 0;
    const reveal = () => {
      // Only what refused the save is marked `data-invalid`; an invalid field kept inside a closed
      // fold is not it.
      const target = bodyRef.current?.querySelector('[data-invalid]');
      if (target) {
        isRevealPending.current = false;
        target.scrollIntoView?.({ block: 'center', behavior: isMotionReduced ? 'auto' : 'smooth' });
      } else if (tries < REVEAL_FRAMES) {
        tries += 1;
        frame = requestAnimationFrame(reveal);
      }
    };
    reveal();
    return () => cancelAnimationFrame(frame);
  }, [saveAttempt, isMotionReduced]);

  /** The price the form describes right now, as it would be saved; null until it is complete. */
  const draftPrice = React.useMemo((): (RateFields & { price_multiplier: number; tiers: PriceTier[] }) | null => {
    const withMultiplier = (fields: RateFields, tiers: PriceTier[] | null) => ({ ...fields, price_multiplier: multiplier, tiers: tiers ?? [] });
    if (mode === 'auto') return automatic ? withMultiplier(upstreamRates(automatic.model), automatic.model.tiers) : null;
    if (mode === 'linked') return linked ? withMultiplier(upstreamRates(linked), linked.tiers) : null;
    if (mode === 'custom' && baseRates && 'tiers' in tierResult) return withMultiplier(baseRates, tierResult.tiers);
    return null;
  }, [mode, automatic, linked, tierResult, baseRates, multiplier]);

  // The ladder reads the last tiers that could be saved, so a tier still being filled in neither
  // empties it nor folds it away; it folds only when the price is left without tiers. Both refs
  // are derived from the draft alone, so writing them while rendering is repeatable.
  const ladderRef = React.useRef<typeof draftPrice>(null);
  const hasLadderRef = React.useRef(false);
  if (mode === 'custom' && draftPrice) {
    hasLadderRef.current = draftPrice.tiers.length > 0;
    if (hasLadderRef.current) ladderRef.current = draftPrice;
  }
  const ladder = ladderRef.current;
  const isLadderOpen = mode === 'custom' && tierDrafts.length > 0 && hasLadderRef.current;

  // The model's key is a prefix of every scope's, so one invalidation rereads the shared price and
  // each channel's.
  const invalidate = () => {
    void queryClient.invalidateQueries({ queryKey: PRICING_QUERY_KEYS.book });
    void queryClient.invalidateQueries({ queryKey: PRICING_QUERY_KEYS.attention });
    void queryClient.invalidateQueries({ queryKey: PRICING_QUERY_KEYS.model(model) });
  };

  const save = useMutation({
    mutationFn: () => {
      const payload: PricingModelUpdate = { mode: mode ?? 'custom', price_multiplier: multiplier };
      if (mode === 'linked' && linked) payload.upstream_id = linked.id;
      if (mode === 'custom' && draftPrice) {
        payload.prompt_price_per_1m = draftPrice.prompt_price_per_1m;
        payload.completion_price_per_1m = draftPrice.completion_price_per_1m;
        payload.cache_read_price_per_1m = draftPrice.cache_read_price_per_1m;
        payload.cache_write_price_per_1m = draftPrice.cache_write_price_per_1m;
        payload.tiers = draftPrice.tiers;
      }
      return api.updatePricingModel(model, payload, channel);
    },
    onSuccess: () => {
      toast.success(t('pricing.saved', { model }));
      invalidate();
      onClose();
    },
    onError: (error) => toast.error(t('pricing.save_failed', { msg: pricingErrorText(t, error) })),
  });

  const remove = useMutation({
    mutationFn: () => api.deletePricingModel(model, channel),
    onSuccess: () => {
      toast.success(t('pricing.removed', { model }));
      invalidate();
      onClose();
    },
    onError: (error) => toast.error(t('pricing.delete_failed', { msg: pricingErrorText(t, error) })),
  });

  const dismissCandidate = useMutation({
    mutationFn: (upstreamId: string) => api.dismissPricingCandidate(model, upstreamId),
    onSuccess: () => {
      toast.info(t('pricing.candidate.dismissed', { model }));
      invalidate();
    },
    onError: (error) => toast.error(t('pricing.candidate.dismiss_failed', { msg: pricingErrorText(t, error) })),
  });
  // The candidate only stays on screen while the draft has not taken it up yet; once the operator
  // switched to it, the mode's own summary shows the same model and the save answers it.
  const isCandidateAdopted = candidate !== null && (candidate.kind === 'automatic'
    ? mode === 'auto'
    : mode === 'linked' && linked?.id === candidate.model.id);
  const adoptCandidate = () => {
    if (!candidate) return;
    if (candidate.kind === 'automatic') {
      setMode('auto');
    } else {
      setMode('linked');
      setLinked(candidate.model);
    }
  };

  // A custom price is checked when it is saved rather than while it is typed: Save stays live, and a
  // refused save marks what is missing and brings the first of it into view.
  const canSave = !isReadOnly && (mode === 'auto' ? automatic !== null : mode === 'linked' ? linked !== null : mode === 'custom');
  const submit = () => {
    if (mode === 'custom' && !isCustomValid) {
      isRevealPending.current = true;
      setSaveAttempt((count) => count + 1);
      return;
    }
    save.mutate();
  };

  const title = (
    <div className={styles['drawer-title']}>
      <span className={styles['drawer-model']} data-tip={model} data-tip-overflow="">{model}</span>
      <StatusLabel tone={modeTone(currentMode)}>
        {currentMode ? t(`pricing.mode.${currentMode}`) : t('pricing.mode.unpriced')}
      </StatusLabel>
    </div>
  );

  const footer = isReadOnly ? (
    <Button onClick={onClose}>{t('common.close')}</Button>
  ) : (
    <>
        {current && !detail.data?.is_inherited && (
          <ConfirmAction
            title={t(channel ? 'pricing.editor.restore_confirm' : 'pricing.delete_confirm', { model })}
            confirmLabel={t(channel ? 'pricing.editor.restore_shared' : 'pricing.editor.remove')}
            isDanger
            onConfirm={() => remove.mutate()}
          >
            <Button danger variant="ghost" loading={remove.isPending}>{t(channel ? 'pricing.editor.restore_shared' : 'pricing.editor.remove')}</Button>
          </ConfirmAction>
        )}
        <Button onClick={onClose}>{t('common.cancel')}</Button>
        <Button variant="primary" disabled={!canSave} loading={save.isPending} onClick={submit} data-testid="pricing-editor-save">
          {t('common.save')}
        </Button>
    </>
  );

  return (
    <AppDrawer
      widthKey="price_editor"
      title={title}
      open={isOpen}
      onClose={onClose}
      footer={footer}
      footerStart={isReadOnly ? undefined : t('pricing.editor.forward_note')}
      destroyOnHidden
      className={styles.drawer}
      data-testid="pricing-editor"
    >
      {scopes.length > 1 && (
        <DeclarativeTabs
          className={styles.scopes}
          listClassName="scroll-fade-x"
          activeKey={scope}
          onChange={changeScope}
          items={scopes.map((item) => ({
            key: item.channel,
            disabled: item.channel !== scope && (save.isPending || remove.isPending),
            label: item.channel ? (
              <span className={styles['scope-tab']} data-testid="pricing-scope-tab">
                <ProviderBrandIcon mark={channelIdentity(item.channel, book.data?.providers, branding)} size={16} />
                <span className="glyph-label">{scopeLabel(item.channel)}</span>
                {item.hasOwnPrice && <span className={styles['scope-own']} role="img" aria-label={t('pricing.scope.own_price')} />}
              </span>
            ) : (
              <span data-testid="pricing-scope-tab">{t('pricing.scope.shared')}</span>
            ),
          }))}
        />
      )}
      {detail.isLoading || mode === null ? (
        detail.isError ? (
          <LoadFailure title={t('pricing.load_error')} error={detail.error} onRetry={() => void detail.refetch()} />
        ) : (
          <ParagraphPlaceholder rows={8} />
        )
      ) : isReadOnly ? (
        <InheritedPrice
          price={current}
          channelLabel={scopeLabel(scope)}
          channelMultiplier={book.data ? book.data.channels.find((item) => item.channel === scope)?.multiplier ?? 1 : undefined}
          onOverride={() => {
            // Start from the price on screen, which a refresh may have changed since seeding.
            if (current) {
              setRates(ratesDraftFrom(current));
              setTierDrafts(tierDraftsFrom(current.tiers, current));
              setMultiplier(current.price_multiplier || 1);
            }
            setIsOverriding(true);
          }}
        />
      ) : (
        <div className={styles['drawer-body']} key={scope} ref={bodyRef}>
          {candidate && !isCandidateAdopted && (
            <Notice
              tone="info"
              data-testid="pricing-editor-candidate"
              title={t(candidate.kind === 'automatic' ? 'pricing.candidate.automatic' : 'pricing.candidate.suggested', {
                id: candidate.model.id,
                rates: `${formatRatePer1M(candidate.model.prompt_price_per_1m)} / ${formatRatePer1M(candidate.model.completion_price_per_1m)}`,
              })}
              description={t(candidate.kind === 'automatic' ? 'pricing.candidate.automatic_hint' : 'pricing.candidate.suggested_hint')}
              action={(
                <div className={styles['candidate-actions']}>
                  <Button size="sm" variant="primary" onClick={adoptCandidate} data-testid="pricing-editor-candidate-adopt">
                    {t(candidate.kind === 'automatic' ? 'pricing.candidate.follow' : 'pricing.attention.adopt')}
                  </Button>
                  <Button
                    size="sm"
                    loading={dismissCandidate.isPending}
                    onClick={() => dismissCandidate.mutate(candidate.model.id)}
                    data-testid="pricing-editor-candidate-dismiss"
                  >
                    {t('pricing.candidate.dismiss')}
                  </Button>
                </div>
              )}
            />
          )}
          {!channel && <section className={styles.section}>
            <Segmented<PricingMode>
              block
              value={mode}
              onChange={(value) => {
                setMode(value);
                // Switching to custom starts from the reference rates rather than from blanks, so
                // the operator edits a price instead of retyping one.
                if (value === 'custom' && rates.prompt === '' && reference) {
                  setRates(ratesDraftFrom(upstreamRates(reference)));
                  if (tierDrafts.length === 0) setTierDrafts(tierDraftsFrom(reference.tiers, upstreamRates(reference)));
                }
                if (value === 'linked' && !linked && automatic) setLinked(automatic.model);
              }}
              options={(['auto', 'linked', 'custom'] as const).map((value) => ({
                value,
                label: (
                  <span className={styles['mode-option']} data-testid={`pricing-mode-${value}`}>
                    {MODE_ICONS[value]}
                    <span className="glyph-label">{t(`pricing.mode.${value}`)}</span>
                  </span>
                ),
              }))}
            />
            <p className={styles['mode-hint']}>{t(`pricing.mode.${mode}_hint`)}</p>
          </section>}

          {mode === 'auto' && (
            <section className={styles.section}>
              {automatic ? (
                <UpstreamSummary
                  model={automatic.model}
                  extra={<span className={styles['match-kind']}>{t(`pricing.match.${automatic.match_kind || 'exact'}`)}</span>}
                />
              ) : (
                <Notice tone="warning" title={t('pricing.editor.auto_none')} />
              )}
            </section>
          )}

          {mode === 'linked' && (
            <section className={styles.section}>
              {linked && <UpstreamSummary model={linked} />}
              {catalog.isSuccess && catalog.data.models.length === 0 ? (
                <Notice tone="info" title={t('pricing.editor.catalog_empty')} />
              ) : (
                <UpstreamPicker
                  models={catalog.data?.models ?? []}
                  suggestions={suggestions}
                  selectedId={linked?.id ?? ''}
                  isLoading={catalog.isLoading}
                  onSelect={setLinked}
                />
              )}
            </section>
          )}

          {mode === 'custom' && (
            <section className={styles.section}>
              <SectionHeading
                title={t('pricing.editor.rates')}
                extra={reference && (
                  <Button size="sm" variant="link" onClick={() => {
                    setRates(ratesDraftFrom(upstreamRates(reference)));
                    setTierDrafts(tierDraftsFrom(reference.tiers, upstreamRates(reference)));
                  }}
                  >
                    {t('pricing.editor.fill_reference', { id: reference.id })}
                  </Button>
                )}
              />
              <div className={styles['rate-inputs']}>
                {([
                  ['prompt', 'pricing.rate.prompt', 'prompt_price_per_1m', true],
                  ['completion', 'pricing.rate.completion', 'completion_price_per_1m', true],
                  ['cacheRead', 'pricing.rate.cache_read', 'cache_read_price_per_1m', false],
                  ['cacheWrite', 'pricing.rate.cache_write', 'cache_write_price_per_1m', false],
                ] as const).map(([field, labelKey, referenceField, isRequired]) => {
                  const value = parseRateText(rates[field]);
                  const isMissing = showsErrors && isRequired && value === undefined;
                  const isInvalid = (value !== undefined && Number.isNaN(value)) || isMissing;
                  const errorId = `${fieldIdBase}-${field}-error`;
                  const delta = reference && value !== undefined && !Number.isNaN(value) ? rateDelta(reference[referenceField], value) : null;
                  return (
                    <label key={field} className={styles['rate-input']} data-invalid={showsErrors && isInvalid ? '' : undefined}>
                      <span>
                        {t(labelKey)}
                        {isRequired && <span className={styles.required} aria-hidden="true">*</span>}
                      </span>
                      <NumberInput<string>
                        min="0"
                        stringMode
                        controls={false}
                        value={rates[field] === '' ? null : rates[field]}
                        status={isInvalid ? 'error' : undefined}
                        aria-required={isRequired || undefined}
                        aria-describedby={isMissing ? errorId : undefined}
                        onChange={(next) => setRates((previous) => ({ ...previous, [field]: next == null ? '' : String(next) }))}
                        placeholder={isRequired ? '0.00' : t('pricing.editor.cache_inherit')}
                        prefix="$"
                        style={{ direction: 'ltr' }}
                        data-testid={`pricing-rate-${field}`}
                      />
                      {reference && (
                        <span className={styles['rate-reference']}>
                          {t('pricing.editor.reference', { price: formatRatePer1M(reference[referenceField]) })}
                          {delta !== null && Math.abs(delta) >= 0.0005 && (
                            <span className={cn(styles['rate-delta'], delta > 0 ? styles['rate-up'] : styles['rate-down'])}>
                              {delta > 0 ? '+' : ''}{(delta * 100).toFixed(delta > -0.1 && delta < 0.1 ? 1 : 0)}%
                            </span>
                          )}
                        </span>
                      )}
                      {isMissing && <span id={errorId} className={styles['field-error']}>{t('pricing.editor.rate_required')}</span>}
                    </label>
                  );
                })}
              </div>
            </section>
          )}

          {mode === 'custom' && (
            <div>
              <TieredPricingEditor
                drafts={tierDrafts}
                base={baseRates}
                invalid={showsErrors && 'error' in tierResult ? tierResult : null}
                saveAttempt={saveAttempt}
                onChange={setTierDrafts}
              />
              {/* The ladder folds with the tiers it reads; its gap travels inside the fold. */}
              <Fold isOpen={isLadderOpen} className={styles['ladder-fold']}>
                {ladder && (
                  <section className={styles.section}>
                    <SectionHeading title={t('pricing.editor.schedule')} />
                    <PriceSchedule price={ladder} tiers={ladder.tiers} />
                  </section>
                )}
              </Fold>
            </div>
          )}

          <section className={styles.section}>
            <div className={styles['multiplier-field']}>
              <div className={styles['field-heading']}>
                <label htmlFor={`${fieldIdBase}-multiplier`} className="glyph-label">{t('pricing.editor.multiplier')}</label>
                <InfoHint content={t('pricing.editor.multiplier_hint')} target={t('pricing.editor.multiplier')} />
              </div>
              <NumberInput
                id={`${fieldIdBase}-multiplier`}
                min={0.01}
                max={100}
                step={0.05}
                value={multiplier}
                onChange={(value) => setMultiplier(typeof value === 'number' && value > 0 ? value : 1)}
                suffix="×"
                data-testid="pricing-multiplier"
              />
            </div>
          </section>

          <Collapse
            ghost
            size="sm"
            items={[{
              key: 'history',
              label: t('pricing.editor.history'),
              children: <PriceHistory versions={detail.data?.versions ?? []} />,
            }]}
          />
        </div>
      )}
    </AppDrawer>
  );
};

/**
 * A channel billing at the shared price: what it pays, and the one way to make it pay something
 * else. Nothing here is editable, so the drawer cannot change the shared price from a channel's tab.
 */
const InheritedPrice: React.FC<{
  price: ModelPrice | null;
  channelLabel: string;
  /** Undefined until the price book is read, so an unknown multiplier is never shown as 1x. */
  channelMultiplier?: number;
  onOverride: () => void;
}> = ({ price, channelLabel, channelMultiplier, onOverride }) => {
  const t = useT();
  const mode = price ? modeOf(price) : null;
  return (
    <div className={styles['drawer-body']} data-testid="pricing-scope-inherited">
      <section className={styles.section}>
        <SectionHeading
          title={t('pricing.scope.inherits')}
          extra={<StatusLabel tone={modeTone(mode)}>{mode ? t(`pricing.mode.${mode}`) : t('pricing.mode.unpriced')}</StatusLabel>}
        />
        {price && (
          <RateGrid rates={{
            prompt: price.prompt_price_per_1m,
            completion: price.completion_price_per_1m,
            cacheRead: price.cache_read_price_per_1m,
            cacheWrite: price.cache_write_price_per_1m,
          }}
          />
        )}
        {price && (price.tiers?.length ?? 0) > 0 && <PriceSchedule price={price} tiers={price.tiers} />}
        <FactList
          emphasis="quiet"
          facts={[
            ...(price && price.price_multiplier !== 1 ? [{ key: 'model', label: t('pricing.editor.multiplier'), value: formatMultiplier(price.price_multiplier) }] : []),
            ...(channelMultiplier === undefined ? [] : [{ key: 'channel', label: t('pricing.scope.channel_multiplier'), value: formatMultiplier(channelMultiplier) }]),
          ]}
        />
      </section>
      <Button variant="dashed" block icon={<PlusOutlined />} onClick={onOverride} data-testid="pricing-scope-override">
        {t('pricing.scope.override', { channel: channelLabel })}
      </Button>
    </div>
  );
};

/** A model's price versions, newest first, each with the moment it took effect. */
const PriceHistory: React.FC<{ versions: PriceVersion[] }> = ({ versions }) => {
  useTimeZone();
  const t = useT();
  if (versions.length === 0) return <p className={styles['mode-hint']}>{t('pricing.editor.history_empty')}</p>;
  return (
    <ol className={styles.history}>
      {versions.map((version) => (
        <li key={version.id} className={cn(styles['history-item'], !version.available && styles['history-retired'])}>
          <time dateTime={new Date(version.effective_from_ms).toISOString()}>
            {dayjs(version.effective_from_ms).format('YYYY-MM-DD HH:mm')}
          </time>
          {version.available ? (
            <>
              <MetaLine className={styles['history-source']}>
                {version.price.source === 'manual'
                  ? t('pricing.source.manual')
                  : version.price.source === 'modelsdev'
                    ? t('pricing.source.modelsdev')
                    : version.price.upstream_id || t('pricing.source.openrouter')}
                {endpointProvenance(t, version.price.endpoint_provider, version.price.endpoint_tag)}
                {distinctEndpointTag(version.price.endpoint_provider, version.price.endpoint_tag) ? (
                  <span className={styles['upstream-endpoint-tag']}>
                    {distinctEndpointTag(version.price.endpoint_provider, version.price.endpoint_tag)}
                  </span>
                ) : ''}
              </MetaLine>
              <RateGrid
                className={styles['history-rates']}
                rates={{
                  prompt: version.price.prompt_price_per_1m,
                  completion: version.price.completion_price_per_1m,
                  cacheRead: version.price.cache_read_price_per_1m,
                  cacheWrite: version.price.cache_write_price_per_1m,
                }}
              />
              {version.price.price_multiplier !== 1 && <span className={styles['history-source']}>{formatMultiplier(version.price.price_multiplier)}</span>}
              <TierBadges tiers={version.price.tiers} />
            </>
          ) : (
            <span className={styles['history-source']}>{t('pricing.editor.history_retired')}</span>
          )}
        </li>
      ))}
    </ol>
  );
};
