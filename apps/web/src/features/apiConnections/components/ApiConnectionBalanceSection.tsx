import React from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { Button } from '@/shared/components/ui/button';
import { Field } from '@/shared/components/ui/field';
import { api, describeError } from '../../../shared/api/client';
import { DEFAULT_SWR_STALE_TIME_MS, QUERY_KEYS } from '../../../shared/api/queryKeys';
import { useT } from '../../../shared/i18n';
import { formatCurrency, USD_CURRENCY } from '../../../shared/types/currencyDisplay';
import type { OfficialProviderSpec } from '../../../shared/types/knownProviders';
import type { OpenCodeGoUsage, ProviderBalanceItem, ProviderKeyBalance, RefreshProviderBalancesPayload } from '../../../shared/types/providers';
import type { QuotaWindow } from '../../../shared/types/quota';
import { QuotaWindowCards } from '../../quota/QuotaWindowCards';
import { useVisibleNow } from '../../../shared/hooks/useVisibleNow';
import { ExternalLinkOutlined, PinOutlined, SyncOutlined } from '../../../shared/components/icons';
import { ToolButton } from '../../../shared/components/common/ToolButton';
import { FactList, type Fact } from '../../../shared/components/common/FactList';
import { SecretInput } from '../../../shared/components/common/SecretInput';
import { StatusLabel } from '../../../shared/components/common/StatusLabel';
import { Notice, useToast } from '../../../shared/components/feedback';
import { EditorSection } from './EditorSection';
import type { FormKeyItem } from './apiConnectionModels';
import { BalanceFigure } from './BalanceFigure';
import {
  balanceCopyKeys,
  formatKeyBalanceError,
  formatObservedBalanceTime,
  formatProviderCurrencyAmount,
  newerProviderBalanceReading,
  OPENCODE_GO_WINDOWS,
  summarizeApiConnectionBalanceBadge,
} from './apiConnectionBalances';
import styles from './ApiConnectionBalanceSection.module.css';

/**
 * One key's OpenCode Go limits as quota window cards. The reset countdowns read the console's
 * shared visible clock, as the OAuth quota cards do, so they keep counting while the drawer sits
 * open; the clock re-renders only these cards and never reads usage again.
 */
function OpenCodeGoUsageCards({ usage }: { usage: OpenCodeGoUsage }) {
  const nowMS = useVisibleNow();
  return <QuotaWindowCards windows={openCodeGoQuotaWindows(usage)} nowMS={nowMS} />;
}

/** OpenCode Go's limits as the quota windows the OAuth pages draw, so a limit reads the same everywhere. */
function openCodeGoQuotaWindows(usage: OpenCodeGoUsage): QuotaWindow[] {
  return OPENCODE_GO_WINDOWS.map((window) => {
    const meter = usage[window.id];
    return {
      id: window.id,
      label: '',
      kind: window.kind,
      scope: 'standard',
      used_percent: meter.is_limited ? 100 : meter.used_percent,
      reset_at_ms: meter.resets_at_ms,
      reset_accuracy: 'exact',
    };
  });
}

/** The write-only account key a balance is read with, for a provider that needs one. */
export interface BalanceKeyDraft {
  /** A key typed in this session; empty keeps whatever is stored. */
  draft: string;
  onDraftChange: (value: string) => void;
  isStored: boolean;
  storedMask?: string;
  /** The stored key is marked to be removed by the next save. */
  isRemoved: boolean;
  onRemovedChange: (isRemoved: boolean) => void;
}

interface ApiConnectionBalanceSectionProps {
  official: OfficialProviderSpec;
  baseURL: string;
  apiConnectionId?: string;
  isConnectionDisabled?: boolean;
  keys: readonly FormKeyItem[];
  balanceKey: BalanceKeyDraft;
  storedBalance?: ProviderBalanceItem;
  /** The credential the connection's balance tag is pinned to. */
  pinnedKeyIndex?: number;
  /** Fix a credential to the tag, or let the tag go back to the primary one. */
  onPinKey?: (keyIndex: number) => void;
  onUnpinKey?: () => void;
  /** The API keys on screen differ from the stored ones. */
  isStoredDirty: boolean;
  onStoredBalanceUpdated?: (item: ProviderBalanceItem) => void | Promise<void>;
  isOpen: boolean;
  onToggle: () => void;
}

/**
 * The official balance group of the API connection editor, for an endpoint the console recognises.
 *
 * DeepSeek reads each API key's balance and OpenCode Go each key's usage limits. OpenRouter reads the account's credits, which only a
 * management key may do, so its group asks for that key and reads nothing until one is entered.
 * The group owns its reading rather than the drawer: a saved line re-reads the stored
 * credentials and updates the page's cache, while an edited draft reads the credentials on
 * screen and keeps that reading only as long as the draft it was taken from. Closed, the head
 * carries the same one-line reading as the API connection table's badge.
 */
export function ApiConnectionBalanceSection({
  official,
  baseURL,
  apiConnectionId,
  isConnectionDisabled = false,
  keys,
  balanceKey,
  storedBalance,
  pinnedKeyIndex,
  onPinKey,
  onUnpinKey,
  isStoredDirty,
  onStoredBalanceUpdated,
  isOpen,
  onToggle,
}: ApiConnectionBalanceSectionProps) {
  const t = useT();
  const toast = useToast();
  const queryClient = useQueryClient();
  const copy = balanceCopyKeys(official.id);
  const fieldId = React.useId();
  const [isChecking, setIsChecking] = React.useState(false);
  const requestSeqRef = React.useRef(0);

  const keyLink = official.balanceKey;
  const typedBalanceKey = balanceKey.draft.trim();
  const hasStoredBalanceKey = balanceKey.isStored && !balanceKey.isRemoved;

  const usableKeys = React.useMemo(
    () => keys
      .map((item, idx) => ({
        key_index: idx,
        api_key: (item.apiKey ?? '').trim(),
        proxy_url: (item.proxyUrl ?? '').trim(),
      }))
      .filter((item) => item.api_key !== ''),
    [keys],
  );

  // What the reading is taken with: the stored credentials while the screen still matches them,
  // otherwise the draft on screen.
  const isStoredCurrent = keyLink ? hasStoredBalanceKey && typedBalanceKey === '' : !isStoredDirty;
  const canReadStored = Boolean(apiConnectionId) && isStoredCurrent;
  const draftRequest: RefreshProviderBalancesPayload | undefined = keyLink
    ? (typedBalanceKey ? { base_url: baseURL.trim(), balance_key: typedBalanceKey } : undefined)
    : (usableKeys.length > 0 ? { base_url: baseURL.trim(), keys: usableKeys } : undefined);
  const canCheck = canReadStored || draftRequest !== undefined;
  const draftSignature = JSON.stringify(draftRequest ?? null);

  // A reading in flight belongs to the credentials it was sent with; once they change it is
  // dropped on arrival, so the spinner stops with it.
  React.useEffect(() => {
    requestSeqRef.current += 1;
    setIsChecking(false);
  }, [apiConnectionId, draftSignature]);

  const [draftResult, setDraftResult] = React.useState<{
    signature: string;
    item: ProviderBalanceItem;
  } | null>(null);

  // Disabled connections are omitted from the page balance query, so the drawer reads any cached
  // observation directly for this connection without triggering an automatic upstream check.
  const disabledStoredBalanceQuery = useQuery({
    queryKey: QUERY_KEYS.providerBalance(apiConnectionId ?? ''),
    queryFn: async ({ signal }) => {
      const res = await api.getProviderBalances({ providerId: apiConnectionId, signal, connection: true });
      return res.providers.find((item) => item.provider_id === apiConnectionId) ?? null;
    },
    enabled: Boolean(apiConnectionId && isConnectionDisabled && isStoredCurrent && !storedBalance),
    staleTime: DEFAULT_SWR_STALE_TIME_MS,
    meta: { silent: true },
  });

  const resolvedStoredBalance = storedBalance ?? (disabledStoredBalanceQuery.data ?? undefined);
  const isConnectionDisabledRef = React.useRef(isConnectionDisabled);
  isConnectionDisabledRef.current = isConnectionDisabled;
  const activeDraftItem = draftResult && draftResult.signature === draftSignature
    ? draftResult.item
    : undefined;
  const activeBalance = (isStoredCurrent && resolvedStoredBalance) ? resolvedStoredBalance : activeDraftItem;

  const handleCheck = async () => {
    if (isChecking || !canCheck) return;
    const seq = ++requestSeqRef.current;
    const captureSignature = draftSignature;
    const isStoredRead = canReadStored;
    setIsChecking(true);
    try {
      const response = await api.refreshProviderBalances(
        isStoredRead ? { provider_id: apiConnectionId, include_disabled: true } : draftRequest,
        { connection: true },
      );
      const isDisabledNow = isConnectionDisabledRef.current;
      if (seq !== requestSeqRef.current) {
        // The screen moved on, so the reading no longer describes it; but a stored read was still
        // saved by the server, so the drawer/page re-reads its cache rather than keep the old figure.
        if (isStoredRead) {
          void queryClient.invalidateQueries({
            queryKey: isDisabledNow && apiConnectionId
              ? QUERY_KEYS.providerBalance(apiConnectionId)
              : QUERY_KEYS.providerBalances,
          });
        }
        return;
      }
      const item = response.providers[0];
      if (!item) return;
      if (isStoredRead) {
        if (isDisabledNow && apiConnectionId) {
          await queryClient.cancelQueries({
            queryKey: QUERY_KEYS.providerBalance(apiConnectionId),
            exact: true,
          });
          if (seq !== requestSeqRef.current) {
            void queryClient.invalidateQueries({
              queryKey: QUERY_KEYS.providerBalance(apiConnectionId),
            });
            return;
          }
          queryClient.setQueryData<ProviderBalanceItem | null>(
            QUERY_KEYS.providerBalance(apiConnectionId),
            (previous) => (previous ? newerProviderBalanceReading(previous, item) : item),
          );
        } else {
          await onStoredBalanceUpdated?.(item);
        }
        if (response.persist_error) {
          toast.warning(t('pro.balance_persist_warning'));
        }
      } else {
        setDraftResult({ signature: captureSignature, item });
      }
    } catch (err) {
      if (seq !== requestSeqRef.current) return;
      toast.error(describeError(err));
    } finally {
      if (seq === requestSeqRef.current) {
        setIsChecking(false);
      }
    }
  };

  const hasReading = Boolean(activeBalance && activeBalance.keys.some((k) => k.status !== 'unfetched'));
  const reading = hasReading ? activeBalance : undefined;
  const latestObservedMS = reading?.keys.reduce(
    (max, key) => Math.max(max, key.observed_at_ms ?? 0),
    0,
  ) ?? 0;
  const badge = summarizeApiConnectionBalanceBadge(reading, t, pinnedKeyIndex);
  const isMultiKey = (reading?.keys.length ?? 0) > 1;

  const note = !canCheck
    ? t(keyLink ? 'pro.balance_key_needed' : copy.keyRequired)
    : !reading
      ? t('pro.balance_not_queried')
      : latestObservedMS > 0
        ? t('pro.balance_updated_at', { time: formatObservedBalanceTime(latestObservedMS) })
        : '';

  // Closed, the head says what the body would: the reading, or that a key-gated balance is off.
  const summary = badge ? (
    <span className={styles['summary']} data-tone={badge.tone} data-figure={badge.status === 'ok' || undefined}>
      {badge.segments ? <BalanceFigure summary={badge} /> : badge.staticText}
    </span>
  ) : keyLink && !canCheck ? (
    <span className={styles['summary']}>{t('pro.balance_off')}</span>
  ) : undefined;

  const buildFacts = (key: ProviderKeyBalance): Fact[] => {
    if (key.status !== 'ok') return [];
    if (key.deepseek) {
      const multiCurrency = key.deepseek.balances.length > 1;
      return key.deepseek.balances.flatMap((bal) => [
        {
          key: `total-${bal.currency}`,
          label: multiCurrency
            ? t('pro.balance_total_currency', { currency: bal.currency })
            : t('pro.balance_total'),
          value: formatProviderCurrencyAmount(bal.currency, bal.total_balance),
        },
        {
          key: `topped-${bal.currency}`,
          label: t('pro.balance_topped_up'),
          value: formatProviderCurrencyAmount(bal.currency, bal.topped_up_balance),
        },
        {
          key: `granted-${bal.currency}`,
          label: t('pro.balance_granted'),
          value: formatProviderCurrencyAmount(bal.currency, bal.granted_balance),
        },
      ]);
    }
    if (key.openrouter) {
      return [
        {
          key: 'or-remaining',
          label: t('pro.balance_remaining_credits'),
          value: formatCurrency(key.openrouter.remaining_credits, USD_CURRENCY),
        },
        {
          key: 'or-purchased',
          label: t('pro.balance_total_credits'),
          value: formatCurrency(key.openrouter.total_credits, USD_CURRENCY),
        },
        {
          key: 'or-used',
          label: t('pro.balance_total_usage'),
          value: formatCurrency(key.openrouter.total_usage, USD_CURRENCY),
        },
      ];
    }
    return [];
  };

  const renderKey = (key: ProviderKeyBalance) => {
    // An account key reads one account, and the field above already names it; API keys are
    // told apart by their masks and their state.
    const state = key.status === 'ok' && key.deepseek ? (
      <StatusLabel size="small" tone={key.deepseek.is_available ? 'success' : 'danger'}>
        {t(key.deepseek.is_available ? 'pro.balance_available' : 'pro.balance_unavailable')}
      </StatusLabel>
    ) : null;
    const hasHead = !keyLink && (isMultiKey || Boolean(key.key_mask) || state !== null);
    const facts = buildFacts(key);
    const usage = key.status === 'ok' ? key.opencode_go : undefined;
    return (
      <div key={`${key.key_index}:${key.key_mask}`} className={styles['key']}>
        {hasHead && (
          <div className={styles['key-head']}>
            <span className={styles['key-id']}>
              {isMultiKey && (
                <span className={styles['key-label']}>{t('pro.key_label', { n: key.key_index + 1 })}</span>
              )}
              {key.key_mask && <span className={styles['key-mask']}>{key.key_mask}</span>}
            </span>
            <span className={styles['key-head-end']}>
              {state}
              {/* A pin names a saved credential by its position; a draft list has none to name. */}
              {isMultiKey && isStoredCurrent && (onPinKey || onUnpinKey) && (
                <ToolButton
                  variant={pinnedKeyIndex === key.key_index ? 'active' : 'ghost'}
                  size="icon-sm"
                  icon={<PinOutlined />}
                  label={t(pinnedKeyIndex === key.key_index ? 'pro.balance_key_unpin' : 'pro.balance_key_pin')}
                  aria-pressed={pinnedKeyIndex === key.key_index}
                  onClick={() => (pinnedKeyIndex === key.key_index ? onUnpinKey?.() : onPinKey?.(key.key_index))}
                />
              )}
            </span>
          </div>
        )}
        {key.status === 'error' ? (
          <Notice tone="warning" description={formatKeyBalanceError(key) || t('pro.balance_error_short')} />
        ) : key.status === 'unfetched' ? (
          <div className={styles['key-empty']}>{t('pro.balance_not_queried')}</div>
        ) : usage ? (
          <OpenCodeGoUsageCards usage={usage} />
        ) : (
          facts.length > 0 && <FactList facts={facts} />
        )}
      </div>
    );
  };

  const title = t(copy.title);

  return (
    <EditorSection title={title} isOpen={isOpen} onToggle={onToggle} summary={summary}>
      {keyLink && (
        <Field
          label={t('pro.balance_key_label')}
          htmlFor={fieldId}
          className={styles['key-field']}
          extra={
            <>
              {t('pro.balance_key_desc')}{' '}
              <a className={styles['create-link']} href={keyLink.createURL} target="_blank" rel="noreferrer noopener">
                {t('pro.balance_key_create')}
                <ExternalLinkOutlined />
              </a>
            </>
          }
        >
          <div className={styles['key-row']}>
            <SecretInput
              id={fieldId}
              value={balanceKey.draft}
              onChange={(event) => balanceKey.onDraftChange(event.target.value)}
              placeholder={hasStoredBalanceKey && balanceKey.storedMask ? balanceKey.storedMask : 'sk-or-v1-...'}
              className={styles['key-input']}
            />
            {balanceKey.isStored && (
              <Button
                variant="ghost"
                danger={!balanceKey.isRemoved}
                onClick={() => {
                  balanceKey.onRemovedChange(!balanceKey.isRemoved);
                  if (!balanceKey.isRemoved) balanceKey.onDraftChange('');
                }}
              >
                {t(balanceKey.isRemoved ? 'pro.balance_key_undo_remove' : 'pro.balance_key_remove')}
              </Button>
            )}
          </div>
        </Field>
      )}
      <div className={styles['toolbar']}>
        <span className={styles['note']}>{note}</span>
        <Button
          icon={<SyncOutlined />}
          loading={isChecking}
          disabled={!canCheck}
          onClick={() => void handleCheck()}
        >
          {t(copy.refreshOne)}
        </Button>
      </div>
      {reading && (
        <div className={styles['keys']} aria-busy={isChecking || undefined}>
          {reading.keys.map(renderKey)}
        </div>
      )}
    </EditorSection>
  );
}
