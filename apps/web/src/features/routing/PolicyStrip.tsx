import React from 'react';
import { Button } from '@/shared/components/ui/button';
import { Input } from '@/shared/components/ui/input';
import { Segmented } from '@/shared/components/ui/segmented';
import { NumberInput } from '../../shared/components/common/NumberInput';
import { useT } from '../../shared/i18n';
import type { MessageKey } from '../../shared/i18n/catalog';
import { Panel } from '../../shared/components/common/Panel';
import { SectionHeading } from '../../shared/components/common/SectionHeading';
import { SettingRow } from '../../shared/components/common/SettingRow';
import { Switch } from '../../shared/components/common/Switch';
import { Fold } from '../../shared/components/common/Fold';
import { DisconnectOutlined, DownOutlined, RightOutlined } from '../../shared/components/icons';
import { isValidCooldownStatusCode, type RoutingSettings, type RoutingStrategy } from '../../shared/types/routing';
import { parseStrictFiniteNumber } from '../../shared/utils/format';
import styles from './RoutingPage.module.css';

const STRATEGIES: { value: RoutingStrategy; labelKey: MessageKey; descKey: MessageKey }[] = [
  { value: 'round-robin', labelKey: 'orch.strategy_rr', descKey: 'orch.strategy_rr_desc' },
  { value: 'weighted-round-robin', labelKey: 'orch.strategy_wrr', descKey: 'orch.strategy_wrr_desc' },
  { value: 'fill-first', labelKey: 'orch.strategy_ff', descKey: 'orch.strategy_ff_desc' },
];

/** How three requests land on two peers under a strategy, drawn as three dots each. */
const StrategyGlyph: React.FC<{ strategy: RoutingStrategy }> = ({ strategy }) => {
  const lanes = strategy === 'fill-first' ? [3, 0] : strategy === 'weighted-round-robin' ? [2, 1] : [2, 2];
  return (
    <span className={styles['strategy-glyph']} aria-hidden="true">
      {lanes.map((count, lane) => (
        <span key={lane} className={styles['strategy-lane']}>
          {Array.from({ length: 3 }, (_, index) => (
            <span key={index} className={index < count ? styles['strategy-dot'] : styles['strategy-dot-idle']} />
          ))}
        </span>
      ))}
    </span>
  );
};

export interface PolicyStripProps {
  settings: RoutingSettings;
  onChange: (settings: RoutingSettings) => void;
  cooldownStatusDraft?: string | null;
  onCooldownStatusDraftChange?: (draft: string | null) => void;
  disabled?: boolean;
  onOpenReleaseSession?: () => void;
}

/**
 * The gateway-wide half of the arrangement, beside the route it governs: how a tier shares its
 * requests, whether a session stays on one credential, and how far a failing request travels. The
 * strategy is the one choice every tier reads, so it leads; failover is folded until it is wanted.
 */
export const PolicyStrip: React.FC<PolicyStripProps> = ({
  settings,
  onChange,
  cooldownStatusDraft = null,
  onCooldownStatusDraftChange,
  disabled,
  onOpenReleaseSession,
}) => {
  const t = useT();
  const [isFailoverOpen, setIsFailoverOpen] = React.useState(false);
  const set = <K extends keyof RoutingSettings>(key: K, value: RoutingSettings[K]) => onChange({ ...settings, [key]: value });
  const current = STRATEGIES.find((strategy) => strategy.value === settings.strategy) ?? STRATEGIES[0];
  const whole = (value: number | null, minimum: number) => Math.max(minimum, Math.trunc(value ?? minimum));
  const isCooldownStatusInvalid = cooldownStatusDraft !== null || !isValidCooldownStatusCode(settings.cooldown_status_code);
  const cooldownStatusValue = cooldownStatusDraft !== null
    ? cooldownStatusDraft
    : (settings.cooldown_status_code === 0 ? null : settings.cooldown_status_code);

  return (
    <Panel className={styles['policy']}>
      <SectionHeading level="group" as="h2" title={t('orch.policy')} description={t('orch.policy_desc')} />
      <div className={styles['policy-strategy']}>
        <span className={styles['policy-label']}>{t('orch.strategy')}</span>
        <Segmented<RoutingStrategy>
          vertical
          block
          className={styles['strategy-control']}
          value={settings.strategy}
          disabled={disabled}
          onChange={(value) => set('strategy', value)}
          options={STRATEGIES.map((strategy) => ({
            value: strategy.value,
            label: (
              <span className={styles['strategy-option']}>
                <StrategyGlyph strategy={strategy.value} />
                <span className="glyph-label">{t(strategy.labelKey)}</span>
              </span>
            ),
          }))}
        />
        <span className={styles['policy-hint']}>{t(current.descKey)}</span>
      </div>
      <SettingRow
        label={t('cfg.f_affinity')}
        hint={t('cfg.f_affinity_desc')}
        control={(
          <span className={styles['policy-inline']}>
            {settings.session_affinity && (
              <Input
                size="sm"
                className={styles['ttl-input']}
                aria-label={t('cfg.f_affinity_ttl')}
                placeholder="1h"
                value={settings.session_affinity_ttl}
                disabled={disabled}
                onChange={(event) => set('session_affinity_ttl', event.target.value)}
              />
            )}
            <Switch
              checked={settings.session_affinity}
              disabled={disabled}
              aria-label={t('cfg.f_affinity')}
              onChange={(checked) => set('session_affinity', checked)}
            />
          </span>
        )}
      />
      {settings.session_affinity && onOpenReleaseSession && (
        <div className={styles['policy-affinity-action']}>
          <Button
            size="sm"
            variant="secondary"
            icon={<DisconnectOutlined />}
            disabled={disabled}
            onClick={onOpenReleaseSession}
          >
            {t('orch.release_session_btn')}
          </Button>
        </div>
      )}
      <button
        type="button"
        className={styles['failover-toggle']}
        aria-expanded={isFailoverOpen}
        aria-controls="routing-failover"
        onClick={() => setIsFailoverOpen((isOpen) => !isOpen)}
      >
        {isFailoverOpen ? <DownOutlined /> : <RightOutlined className="rtl-mirror" />}
        <span className="glyph-label">{t('orch.failover')}</span>
        <span className={`${styles['policy-hint']} glyph-label`}>
          {t('orch.failover_summary', { rounds: settings.request_retry })}
        </span>
      </button>
      <Fold isOpen={isFailoverOpen} id="routing-failover">
        <div className={styles['failover']}>
          <SettingRow
            label={t('cfg.request_retry')}
            control={<NumberInput size="sm" min={0} precision={0} aria-label={t('cfg.request_retry')} value={settings.request_retry} disabled={disabled} onChange={(value) => set('request_retry', whole(value, 0))} />}
          />
          <SettingRow
            label={t('cfg.max_retry_credentials')}
            control={<NumberInput size="sm" min={0} precision={0} aria-label={t('cfg.max_retry_credentials')} value={settings.max_retry_credentials} disabled={disabled} onChange={(value) => set('max_retry_credentials', whole(value, 0))} />}
          />
          <SettingRow
            label={t('cfg.max_retry_interval')}
            control={<NumberInput size="sm" min={0} precision={0} aria-label={t('cfg.max_retry_interval')} value={settings.max_retry_interval} disabled={disabled} onChange={(value) => set('max_retry_interval', whole(value, 0))} />}
          />
          <SettingRow
            label={t('cfg.f_transient_cooldown')}
            control={<NumberInput size="sm" min={-1} precision={0} aria-label={t('cfg.f_transient_cooldown')} value={settings.transient_error_cooldown_seconds} disabled={disabled} onChange={(value) => set('transient_error_cooldown_seconds', whole(value ?? 0, -1))} />}
          />
          <SettingRow
            label={t('cfg.f_cooldown_status_code')}
            hint={t('cfg.f_cooldown_status_code_desc')}
            description={isCooldownStatusInvalid ? (
              <span id="routing-cooldown-status-err" className={styles['policy-error']} role="alert">
                {t('cfg.f_cooldown_status_code_err_range')}
              </span>
            ) : undefined}
            control={(
              <NumberInput<number | string>
                size="sm"
                precision={0}
                stringMode
                controls={false}
                keyboard={false}
                placeholder="429"
                aria-label={t('cfg.f_cooldown_status_code')}
                aria-invalid={isCooldownStatusInvalid || undefined}
                aria-describedby={isCooldownStatusInvalid ? 'routing-cooldown-status-err' : undefined}
                status={isCooldownStatusInvalid ? 'error' : undefined}
                value={cooldownStatusValue}
                disabled={disabled}
                onChange={(value) => {
                  if (value === null || value === '') {
                    onCooldownStatusDraftChange?.(null);
                    set('cooldown_status_code', 0);
                    return;
                  }
                  if (typeof value === 'string') {
                    const parsed = parseStrictFiniteNumber(value);
                    if (parsed !== null) {
                      onCooldownStatusDraftChange?.(null);
                      set('cooldown_status_code', parsed);
                    } else {
                      onCooldownStatusDraftChange?.(value);
                    }
                    return;
                  }
                  onCooldownStatusDraftChange?.(null);
                  set('cooldown_status_code', value);
                }}
              />
            )}
          />
          <SettingRow
            label={t('cfg.f_disable_cooling')}
            control={<Switch checked={settings.disable_cooling} disabled={disabled} aria-label={t('cfg.f_disable_cooling')} onChange={(checked) => set('disable_cooling', checked)} />}
          />
        </div>
      </Fold>
    </Panel>
  );
};
