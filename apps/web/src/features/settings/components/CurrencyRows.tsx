import React from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { api } from '../../../shared/api/client';
import { useI18n, useT, LANGUAGES } from '../../../shared/i18n';
import { useExchangeRates } from '../../../shared/hooks/useExchangeRates';
import { useDisplayCurrency } from '../../../shared/types/CurrencyDisplayContext';
import { DISPLAY_CURRENCIES, EXCHANGE_RATES_QUERY_KEY, currencySymbol, formatCurrency, type DisplayCurrencyCode } from '../../../shared/types/currencyDisplay';
import { CountryFlag } from '../../../shared/components/common/CountryFlag';
import { SearchSelect } from '../../../shared/components/common/SearchSelect';
import { ToolButton } from '../../../shared/components/common/ToolButton';
import { ReloadOutlined } from '../../../shared/components/icons';
import { SettingRow } from '../../../shared/components/common/SettingRow';
import { useToast } from '../../../shared/components/feedback';
import { usePreference } from '../../../shared/hooks/usePreference';
import {
  DEFAULT_EXCHANGE_RATE_REFRESH,
  EXCHANGE_RATE_REFRESH_INTERVALS,
  EXCHANGE_RATE_REFRESH_PREFERENCE,
  parseExchangeRateRefresh,
  type ExchangeRateRefreshSettings,
} from '../../../shared/types/exchangeRateRefresh';
import { omcSettingRowId } from '../../../shared/types/omcSettings';
import { CURRENCY_FLAGS } from './currencyFlags';
import { IntervalSelect } from './IntervalSelect';
import styles from './CurrencyRows.module.css';

/** The currency prices are shown in, and the rates that turn US dollars into it. */
export const CurrencyRows: React.FC = () => {
  const t = useT();
  const { lang } = useI18n();
  const toast = useToast();
  const queryClient = useQueryClient();
  const rates = useExchangeRates();
  const schedule = usePreference<ExchangeRateRefreshSettings>(
    EXCHANGE_RATE_REFRESH_PREFERENCE,
    DEFAULT_EXCHANGE_RATE_REFRESH,
    parseExchangeRateRefresh,
  );
  const { currency, selectedCurrency, setCurrency, isLoaded } = useDisplayCurrency();
  const names = React.useMemo(() => new Intl.DisplayNames([LANGUAGES.find((entry) => entry.id === lang)!.locale], { type: 'currency' }), [lang]);
  const refresh = useMutation({
    mutationFn: api.refreshExchangeRates,
    onSuccess: (data) => {
      queryClient.setQueryData(EXCHANGE_RATES_QUERY_KEY, data);
      toast.success(t('omc.exchange_updated'));
    },
    onError: () => {
      toast.error(t('omc.exchange_update_failed'));
      void queryClient.invalidateQueries({ queryKey: EXCHANGE_RATES_QUERY_KEY });
    },
  });
  const options = React.useMemo(() => {
    const available = new Set<string>(['USD', ...(rates.data?.rates.map((entry) => entry.currency) ?? [])]);
    return DISPLAY_CURRENCIES.map((code) => ({ value: code, label: `${code} ${names.of(code)}`, name: names.of(code) ?? code, disabled: !available.has(code) }));
  }, [rates.data?.rates, names]);
  const hasRates = Boolean(rates.data?.updated_at_ms);
  const hasRefreshError = rates.isError || Boolean(rates.data?.last_error);
  // Only a converted reading needs its rate stated; USD is the accounting unit itself. The date is
  // the quote's own observation day, which can trail the download; word joiners keep it in one
  // piece where the reading wraps.
  const quoteDate = rates.data?.rates.find((entry) => entry.currency === currency.code)?.date;
  const rate = currency.code !== 'USD' && currency.rate !== null && quoteDate
    ? t('omc.exchange_rate', { value: formatCurrency(1, currency, 'rate'), date: quoteDate.replace(/-/g, '\u2060-\u2060') })
    : undefined;
  const renderCurrency = (code: DisplayCurrencyCode, name: string) => <span className={styles['currency-option']}>
    <CountryFlag markup={CURRENCY_FLAGS[code]} />
    <span className={styles['currency-code']}>{code}</span>
    <span className={styles['currency-name']}>{name}</span>
    <span className={styles['currency-symbol']}>{currencySymbol(code)}</span>
  </span>;

  return (
    <>
      <SettingRow
        id={omcSettingRowId('display-currency')}
        label={t('omc.display_currency')}
        hint={t('omc.display_currency_desc')}
        description={rates.data && !hasRates ? t('omc.exchange_empty') : undefined}
        controlWidth="medium"
        control={(
          <SearchSelect
            label={t('omc.display_currency')}
            classNames={{ popup: { root: styles['currency-popup'] } }}
            popupMatchSelectWidth={false}
            value={selectedCurrency}
            options={options}
            onChange={setCurrency}
            loading={rates.isPending}
            // A read that lands after a choice would replace the optimistic value in the shared
            // cache, so the choice waits for the stored document instead.
            disabled={!isLoaded}
            showSearch={{ optionFilterProp: 'label' }}
            listHeight={360}
            labelRender={({ value }) => renderCurrency(value as DisplayCurrencyCode, names.of(String(value)) ?? String(value))}
            optionRender={(option) => renderCurrency(option.value as DisplayCurrencyCode, option.data.name)}
          />
        )}
      />
      <SettingRow
        id={omcSettingRowId('exchange-rates')}
        label={t('omc.exchange_rate_refresh_interval')}
        adornment={(
          <ToolButton
            size="sm"
            variant="ghost"
            icon={<ReloadOutlined spin={refresh.isPending} />}
            label={t('omc.exchange_refresh')}
            aria-busy={refresh.isPending}
            onClick={() => { if (!refresh.isPending) refresh.mutate(); }}
          />
        )}
        description={hasRefreshError || currency.rate === null
          ? <span className="setting-note is-warn" role="status">{t(currency.rate === null ? 'omc.exchange_missing' : 'omc.exchange_cached')}</span>
          : undefined}
        value={rate}
        controlWidth="short"
        control={(
          <IntervalSelect
            label={t('omc.exchange_rate_refresh_interval')}
            unit="hour"
            value={schedule.value.interval_hours}
            presets={EXCHANGE_RATE_REFRESH_INTERVALS}
            isDisabled={!schedule.loaded}
            onChange={(hours) => { void schedule.set({ interval_hours: hours }); }}
          />
        )}
      />
    </>
  );
};
