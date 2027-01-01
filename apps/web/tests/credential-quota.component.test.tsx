import React from 'react';
import { act, render, screen, fireEvent, within, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { MemoryRouter, RouterProvider, createMemoryRouter } from 'react-router-dom';
import { onlineManager } from '@tanstack/react-query';
import { I18nProvider, makeT } from '../src/shared/i18n';
import {
  CredentialQuota,
  CredentialQuotaPanel,
  type CredentialQuotaPanelProps,
} from '../src/features/dashboard/components/CredentialQuota';
import { DashboardProviders } from '../src/features/dashboard/components/DashboardProviders';
import { RoutingPanel } from '../src/features/dashboard/components/routing/RoutingPanel';
import { dashboardTailSwr } from '../src/features/dashboard/components/dashboardQueries';
import { RouteActivityContext, RouteCommittedActiveContext, RoutePollingContext } from '../src/shared/performance/routeContract';
import { useSwrQuery } from '../src/shared/performance/swrContract';
import { livePollInterval } from '../src/shared/types/dashboard';
import { setReducedMotionPreference } from '../src/shared/utils/motionPreference';
import {
  ModelPanelsProvider,
  ModelTrendPanel,
  ModelUsagePanel,
} from '../src/features/dashboard/components/ModelUsagePanels';
import { TokenHeatmap } from '../src/features/dashboard/components/TokenHeatmap';
import { ThemeProvider } from '../src/shared/theme/ThemeContext';
import { TokenDisplayProvider } from '../src/shared/types/tokenDisplayContext';
import { CurrencyDisplayProvider } from '../src/shared/types/CurrencyDisplayContext';
import { buildCredentialQuotaBoard, credentialQuotaRefreshTargets } from '../src/features/dashboard/components/credentialQuotaLogic';
import { resolveCredentialMark } from '../src/shared/types/brandMark';
import { CredentialQuotaBody } from '../src/features/quota/CredentialQuotaBody';
import { QuotaCapacityButton, QuotaCapacityScope } from '../src/features/quota/QuotaCapacityButton';
import QuotaLedgerDrawer from '../src/features/quota/QuotaLedgerDrawer';
import QuotaCapacityDialog from '../src/features/quota/QuotaCapacityDialog';
import { CredentialList } from '../src/features/oauth/CredentialList';
import { CredentialCards } from '../src/features/oauth/CredentialCards';
import { ProviderStrip } from '../src/features/oauth/ProviderStrip';
import type { CredentialActions } from '../src/features/oauth/credentialFacts';
import { OAuthManagementPage } from '../src/features/oauth/OAuthManagementPage';
import { BatchActionBar } from '../src/features/oauth/credentials/BatchActionBar';
import { installOmcApi, json } from './support/omcApi';
import { openSelect, renderWithOmc, preferReducedMotionForTest } from './support/render';
import { buildCredentialSections } from '../src/features/oauth/credentialSections';
import { buildOAuthWorkspaceProjection } from '../src/features/oauth/oauthWorkspaceLogic';
import type { ManagementAuthFile } from '../src/shared/types/managementAuthFile';
import type { CodexResetCreditsInfo, QuotaCycleLedgerEntry, QuotaItem, QuotaWindow, QuotaWindowCapacity } from '../src/shared/types/quota';

const NOW_MS = Date.parse('2026-10-10T08:00:00Z');
const HOUR_MS = 3_600_000;

function file(name: string, overrides: Partial<ManagementAuthFile> = {}): ManagementAuthFile {
  return { name, auth_index: name, type: 'codex', disabled: false, unavailable: false, runtime_only: false, success: 0, failed: 0, ...overrides };
}

function quotaWindow(kind: 'five_hour' | 'weekly', remaining: number, resetInHours: number): QuotaWindow {
  return { id: kind, label: kind, kind, scope: 'standard', remaining_percent: remaining, reset_at_ms: NOW_MS + resetInHours * HOUR_MS, reset_accuracy: 'exact' };
}

function quota(authIndex: string, windows: QuotaWindow[], overrides: Partial<QuotaItem> = {}): QuotaItem {
  return {
    auth_index: authIndex,
    name: authIndex,
    type: 'codex',
    provider: 'codex',
    disabled: false,
    status: 'healthy',
    observed_at_ms: NOW_MS,
    windows,
    recommendation: { status: 'healthy', priority: 'none', action: 'none', reason: '' },
    capabilities: { refresh_supported: true, clear_cooldown_supported: true, reset_credit_supported: false, auto_pause_supported: true },
    quota_exceeded: false,
    ...overrides,
  };
}

const FILES: ManagementAuthFile[] = [
  file('ample', { email: 'ample@example.com' }),
  file('low'),
  file('cooling'),
  file('expired'),
  file('unread'),
  file('off', { disabled: true }),
  file('configured-key', { runtime_only: true }),
];

const QUOTAS: QuotaItem[] = [
  quota('ample', [quotaWindow('five_hour', 92, 3), quotaWindow('weekly', 80, 100)]),
  quota('low', [quotaWindow('weekly', 12, 30), quotaWindow('five_hour', 64, 2)]),
  quota('cooling', [quotaWindow('five_hour', 40, 2)], { status: 'cooldown', active_cooldown: { is_active: true, recover_at_ms: NOW_MS + 25 * 60_000 } }),
  quota('expired', [], { status: 'error', recommendation: { status: 'needs_reauth', priority: 'critical', action: 'reauth', reason: 'token revoked' } }),
];

function QuotaSurface(props: Partial<CredentialQuotaPanelProps>) {
  return <React.StrictMode><MemoryRouter basename="/omc" initialEntries={['/omc/dashboard']}>
    <I18nProvider><CredentialQuotaPanel nowMS={NOW_MS} {...props} /></I18nProvider>
  </MemoryRouter></React.StrictMode>;
}

const panelState = () => screen.getByTestId('dashboard-credential-quota').getAttribute('data-quota-panel-state');

beforeEach(() => {
  preferReducedMotionForTest();
  window.localStorage.setItem('omc-lang', 'en');
});

describe('credential quota board', () => {
  it('orders credentials by urgency, slots windows accurately, and resolves refresh targets', () => {
    const board = buildCredentialQuotaBoard(FILES, QUOTAS);
    expect(board.rows.map((row) => [row.fileName, row.state])).toEqual([
      ['expired', 'reauth'],
      ['cooling', 'cooldown'],
      ['low', 'low'],
      ['ample', 'healthy'],
      ['unread', 'unread'],
    ]);
    expect(board).toMatchObject({ servingCount: 3, blockedCount: 2, disabledCount: 1 });
    const low = board.rows.find((row) => row.fileName === 'low')!;
    expect(low.slots.map((entry) => entry?.kind)).toEqual(['five_hour', 'weekly']);
    expect(low.bindingWindow?.kind).toBe('weekly');
    expect(low.remainingPercent).toBe(12);

    const weeklyOnly = buildCredentialQuotaBoard([file('weekly-only')], [quota('weekly-only', [quotaWindow('weekly', 60, 30)])]);
    expect(weeklyOnly.rows[0].slots.map((entry) => entry?.kind)).toEqual([undefined, 'weekly']);

    const spent = buildCredentialQuotaBoard(
      [file('spent')],
      [quota('spent', [quotaWindow('five_hour', 0, 2), quotaWindow('weekly', 0, 40)], { status: 'exhausted' })],
    );
    expect(spent.rows[0]).toMatchObject({ state: 'exhausted', recoverAtMS: NOW_MS + 40 * HOUR_MS });

    const quotas = [
      ...QUOTAS,
      quota('off', []),
      quota('unread', [], { capabilities: { refresh_supported: false, clear_cooldown_supported: false, reset_credit_supported: false, auto_pause_supported: true } }),
    ];
    expect(credentialQuotaRefreshTargets(FILES, quotas)).toEqual(['ample', 'low', 'cooling', 'expired']);
    expect(credentialQuotaRefreshTargets([file('twin'), file('twin')], [quota('twin', [])])).toEqual([]);
  });

  it('carries the portal that issued a credential, so the row draws its mark over the plugin logo', () => {
    const portalLogo = 'data:image/svg+xml,%3Csvg%20id%3D%22harbor-cn%22/%3E';
    const pluginLogo = 'data:image/svg+xml,%3Csvg%20id%3D%22harbor%22/%3E';
    const issued = file('harbor-cn-account', { type: 'harbor', oauth_provider: 'Harbor-CN' });
    // The row model has to carry the issuing portal, because the artwork resolver only walks
    // the keys it is handed: dropping it here is what drew the plugin's own logo.
    const row = buildCredentialQuotaBoard([issued], [], new Set(['harbor', 'harbor-cn'])).rows[0];
    expect(row.credential).toMatchObject({ provider: 'harbor-cn', family: 'harbor' });
    expect(resolveCredentialMark(row.credential, { harbor: pluginLogo, 'harbor-cn': portalLogo }).logo).toBe(portalLogo);
    // A gateway that reports no portal keeps the family's artwork.
    expect(buildCredentialQuotaBoard([file('plain', { type: 'harbor' })], []).rows[0].credential).toMatchObject({ provider: 'harbor' });
  });
});

describe('credential quota presentation', () => {
  it('renders loading, error, empty, and ready states with masked accounts', () => {
    const retry = vi.fn();
    const { rerender } = render(<QuotaSurface isLoading />);
    expect(panelState()).toBe('loading');
    expect(screen.getByRole('status').getAttribute('aria-busy')).toBe('true');

    rerender(<QuotaSurface isError error={new Error('read failed')} onRetry={retry} />);
    expect(panelState()).toBe('unknown');
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(retry).toHaveBeenCalledTimes(1);

    rerender(<QuotaSurface files={[]} quotas={[]} />);
    expect(panelState()).toBe('empty');
    expect(screen.getByRole('link').getAttribute('href')).toBe('/omc/oauth-management?action=connect');

    rerender(<QuotaSurface files={FILES} quotas={QUOTAS} />);
    expect(panelState()).toBe('ready');
    const [fleetKey, list] = screen.getAllByRole('list');
    expect(within(fleetKey).getAllByRole('listitem').map((item) => item.textContent)).toEqual(['Serving3', 'Blocked2', 'Disabled1']);
    const rows = within(list).getAllByRole('listitem');
    expect(rows).toHaveLength(5);
    expect(within(rows[0]).getByText('Sign-in required')).toBeTruthy();
    expect(within(rows[1]).getByText('Cooling down')).toBeTruthy();
    expect(within(rows[3]).getByText('am•••e@example.com')).toBeTruthy();
    expect(within(rows[4]).getByText('No quota reading')).toBeTruthy();
  });

  it('persists keyboard reordering alongside existing dashboard order keys', async () => {
    const api = installOmcApi();
    api.state.preferences.omc_dashboard_order = { other_list: ['keep'], credential_quota: ['ample', 'low'] };
    const files = FILES.filter((entry) => !entry.disabled && !entry.runtime_only);
    renderWithOmc(<MemoryRouter><CredentialQuotaPanel nowMS={NOW_MS} files={files} quotas={QUOTAS} isSortable /></MemoryRouter>);
    const handleName = (name: string) => `${makeT('en')('common.reorder_handle')}: ${name}`;
    const low = await screen.findByRole('button', { name: handleName('low') });
    const urgency = buildCredentialQuotaBoard(files, QUOTAS).rows.map((row) => row.fileName).filter((name) => name !== 'ample' && name !== 'low');
    fireEvent.keyDown(low, { key: 'ArrowUp' });
    await waitFor(() => expect(api.preferenceWrites()).toHaveLength(1));
    expect(api.preferenceWrites()[0]).toEqual({
      key: 'omc_dashboard_order',
      value: { other_list: ['keep'], credential_quota: ['low', 'ample', ...urgency] },
    });
  });
});

describe('credential quota body details', () => {
  const renderBody = (item: QuotaItem) => render(
    <MemoryRouter>
      <I18nProvider>
        <CredentialQuotaBody item={item} credentialLabel={item.name} nowMS={NOW_MS} isDemo={false} />
      </I18nProvider>
    </MemoryRouter>,
  );

  it('displays reset grants and credit balances', () => {
    renderBody(quota('claude-grants', [], {
      provider: 'claude',
      reset_grants: [
        { id: 'grant-weekly', label: 'Weekly Reset', resets_total: 2, resets_left: 1, ends_at_ms: NOW_MS + 3 * 24 * 60_000, clears: ['five_hour'] },
        { id: 'grant-spent', label: 'Spent', resets_total: 1, resets_left: 0 },
      ],
      plan: {
        plan_type: 'max', plan_label: 'Claude Max', tier: 'elite',
        extra_usage: { is_enabled: false, monthly_limit_cents: 0, used_credits_cents: 0, user_disabled: true },
        balances: [
          { id: 'iguana_necktie', limit_usd: 50, used_usd: 15, remaining_usd: 35, reset_at_ms: NOW_MS + 24 * HOUR_MS },
        ],
      },
    }));
    expect(screen.getByText('Weekly Reset')).toBeTruthy();
    expect(document.querySelector('[data-quota-reset="grant"]')?.textContent).toMatch(/left\s*1\s*\/\s*2/);
    expect(screen.queryByText('Spent')).toBeNull();
    expect(screen.getByText('Cloud session credits')).toBeTruthy();
    expect(screen.getByText(/\$35\.00 left/)).toBeTruthy();
  });

  it('lists every Codex reset credit in expiry order instead of only the earliest one', () => {
    const onRedeem = vi.fn();
    const { rerender } = render(
      <MemoryRouter>
        <I18nProvider>
          <CredentialQuotaBody
            item={quota('codex-credits', [quotaWindow('five_hour', 20, 3)], {
              capabilities: { refresh_supported: true, clear_cooldown_supported: true, reset_credit_supported: true, auto_pause_supported: true },
              reset_credits: {
                available_count: 3,
                applicable_available_count: 1,
                credits: [
                  { id: 'c-3', status: 'available', expires_at_ms: NOW_MS + 20 * 24 * HOUR_MS },
                  { id: 'c-1', status: 'available', expires_at_ms: NOW_MS + 3 * 24 * HOUR_MS },
                  { id: 'c-2', status: 'available', expires_at_ms: NOW_MS + 10 * 24 * HOUR_MS },
                ],
              },
            })}
            credentialLabel="codex-credits"
            nowMS={NOW_MS}
            isDemo={false}
            onRedeemCredit={onRedeem}
          />
        </I18nProvider>
      </MemoryRouter>,
    );

    const card = document.querySelector<HTMLElement>('[data-quota-reset="credits"]')!;
    expect(card).toBeTruthy();
    expect(within(card).getByText('Reset credits')).toBeTruthy();
    expect(within(card).getByText('3')).toBeTruthy();
    expect(within(card).getByText('Applicable 1')).toBeTruthy();

    const rows = Array.from(card.querySelectorAll<HTMLElement>('[data-quota-reset-credit]'));
    expect(rows.map((row) => row.getAttribute('data-quota-reset-credit'))).toEqual(['c-1', 'c-2', 'c-3']);
    expect(rows[0].textContent).toContain('Credit #1');
    expect(rows[0].textContent).toContain('3d left');
    expect(rows[1].textContent).toContain('Credit #2');
    expect(rows[1].textContent).toContain('10d left');
    expect(rows[2].textContent).toContain('Credit #3');
    expect(rows[2].textContent).toContain('20d left');
    expect(within(card).getByRole('button', { name: 'Reset quota' })).toBeTruthy();

    // Also retains stale/expired and undated entries when available_count > 0, and stays clean when credits list is absent.
    rerender(
      <MemoryRouter>
        <I18nProvider>
          <CredentialQuotaBody
            item={quota('codex-credits', [quotaWindow('five_hour', 20, 3)], {
              capabilities: { refresh_supported: true, clear_cooldown_supported: true, reset_credit_supported: true, auto_pause_supported: true },
              reset_credits: {
                available_count: 2,
                applicable_available_count: 2,
                credits: [
                  { id: 'c-expired', status: 'available', expires_at_ms: NOW_MS - HOUR_MS },
                  { id: 'c-undated', status: 'available' },
                ],
              },
            })}
            credentialLabel="codex-credits"
            nowMS={NOW_MS}
            isDemo={false}
            onRedeemCredit={onRedeem}
          />
        </I18nProvider>
      </MemoryRouter>,
    );
    const staleRows = Array.from(document.querySelectorAll<HTMLElement>('[data-quota-reset-credit]'));
    expect(staleRows).toHaveLength(2);
    expect(staleRows[0].querySelector('[data-expired="true"]')?.textContent).toBe('Expired');
    expect(staleRows[1].textContent).toContain('—');

    rerender(
      <MemoryRouter>
        <I18nProvider>
          <CredentialQuotaBody
            item={quota('codex-credits', [quotaWindow('five_hour', 20, 3)], {
              capabilities: { refresh_supported: true, clear_cooldown_supported: true, reset_credit_supported: true, auto_pause_supported: true },
              reset_credits: { available_count: 2, applicable_available_count: 2 },
            })}
            credentialLabel="codex-credits"
            nowMS={NOW_MS}
            isDemo={false}
            onRedeemCredit={onRedeem}
          />
        </I18nProvider>
      </MemoryRouter>,
    );
    expect(document.querySelector('[data-quota-reset="credits"]')).toBeTruthy();
    expect(document.querySelector('[data-quota-reset-list="credits"]')).toBeNull();

    rerender(
      <MemoryRouter>
        <I18nProvider>
          <CredentialQuotaBody
            item={quota('codex-credits', [quotaWindow('five_hour', 20, 3)], {
              capabilities: { refresh_supported: true, clear_cooldown_supported: true, reset_credit_supported: true, auto_pause_supported: true },
              reset_credits: {
                available_count: 0,
                applicable_available_count: 0,
                credits: [{ id: 'c-stale', status: 'available', expires_at_ms: NOW_MS + HOUR_MS }],
              },
            })}
            credentialLabel="codex-credits"
            nowMS={NOW_MS}
            isDemo={false}
            onRedeemCredit={onRedeem}
          />
        </I18nProvider>
      </MemoryRouter>,
    );
    expect(document.querySelector('[data-quota-reset="credits"]')).toBeNull();
    expect(document.querySelector('[data-reset-zero="codex"]')?.textContent).toContain('0');
  });

  it('confirms observed zero resets only with reset-read evidence', () => {
    const { rerender } = renderBody(quota('claude-ordered', [quotaWindow('five_hour', 60, 3)], {
      provider: 'claude',
      reset_grants_observed: true,
      reset_grants: [
        { id: 'grant-later', label: 'Monthly Bonus', resets_total: 2, resets_left: 2, ends_at_ms: NOW_MS + 10 * 24 * HOUR_MS },
        { id: 'grant-soon', label: 'Weekly Reset', resets_total: 2, resets_left: 1, ends_at_ms: NOW_MS + 2 * 24 * HOUR_MS },
      ],
      reset_grants_error: 'rate_limited',
    }));
    const grantNodes = Array.from(document.querySelectorAll<HTMLElement>('[data-quota-reset-grant]'));
    expect(grantNodes.map((node) => node.getAttribute('data-quota-reset-grant'))).toEqual(['grant-soon', 'grant-later']);

    // Without reset-read evidence (e.g. after a failed initial grants read and restart), do not claim 0.
    rerender(
      <MemoryRouter>
        <I18nProvider>
          <CredentialQuotaBody
            item={quota('claude-unconfirmed', [quotaWindow('five_hour', 80, 3)], { provider: 'claude' })}
            credentialLabel="claude-unconfirmed"
            nowMS={NOW_MS}
            isDemo={false}
          />
        </I18nProvider>
      </MemoryRouter>,
    );
    expect(document.querySelector('[data-reset-zero="claude"]')).toBeNull();

    // Confirmed empty grants read displays explicit 0 in the meta row.
    rerender(
      <MemoryRouter>
        <I18nProvider>
          <CredentialQuotaBody
            item={quota('claude-zero', [quotaWindow('five_hour', 80, 3)], { provider: 'claude', reset_grants_observed: true })}
            credentialLabel="claude-zero"
            nowMS={NOW_MS}
            isDemo={false}
          />
        </I18nProvider>
      </MemoryRouter>,
    );
    expect(document.querySelector('[data-quota-reset="grants"]')).toBeNull();
    expect(document.querySelector('[data-reset-zero="claude"]')?.textContent).toContain('0');

    // A failed Codex read with a zero count does not claim 0 either; its notice says what failed.
    rerender(
      <MemoryRouter>
        <I18nProvider>
          <CredentialQuotaBody
            item={quota('codex-err', [quotaWindow('five_hour', 80, 3)], {
              provider: 'codex',
              reset_credits: { available_count: 0, applicable_available_count: 0, error: 'HTTP 403' },
            })}
            credentialLabel="codex-err"
            nowMS={NOW_MS}
            isDemo={false}
          />
        </I18nProvider>
      </MemoryRouter>,
    );
    expect(document.querySelector('[data-reset-zero="codex"]')).toBeNull();
  });

  it('opens the chosen reset card or the earliest expiry and spends only after confirmation', async () => {
    const onRedeem = vi.fn(async () => undefined);
    const body = (resetCredits: CodexResetCreditsInfo, isDemo = false, isRefreshing = false) => (
      <MemoryRouter>
        <I18nProvider>
          <CredentialQuotaBody
            item={quota('codex-select', [quotaWindow('five_hour', 20, 3)], {
              capabilities: { refresh_supported: true, clear_cooldown_supported: true, reset_credit_supported: true, auto_pause_supported: true },
              reset_credits: resetCredits,
            })}
            credentialLabel="Primary Codex"
            nowMS={NOW_MS}
            isDemo={isDemo}
            isRefreshing={isRefreshing}
            onRedeemCredit={onRedeem}
          />
        </I18nProvider>
      </MemoryRouter>
    );
    const threeCredits: CodexResetCreditsInfo = {
      available_count: 3,
      applicable_available_count: 3,
      credits: [
        { id: 'c-3', status: 'available', expires_at_ms: NOW_MS + 20 * 24 * HOUR_MS },
        { id: 'c-1', status: 'available', expires_at_ms: NOW_MS + 3 * 24 * HOUR_MS },
        { id: 'c-2', status: 'available', expires_at_ms: NOW_MS + 10 * 24 * HOUR_MS },
      ],
    };
    const { rerender } = render(body(threeCredits));
    const openDialog = async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Reset quota' }));
      return screen.findByRole('dialog');
    };
    const choices = (dialog: HTMLElement) =>
      within(within(dialog).getByRole('radiogroup', { name: 'Credit to redeem' })).getAllByRole('radio');

    // A card opens the chooser on that ID without spending it or preselecting anything in the drawer.
    const cards = Array.from(document.querySelectorAll<HTMLElement>('[data-quota-reset-credit]'));
    expect(cards.map((card) => card.getAttribute('data-quota-reset-credit'))).toEqual(['c-1', 'c-2', 'c-3']);
    expect(screen.queryByRole('radio')).toBeNull();
    expect(document.querySelector('[data-quota-reset="credits"] [aria-checked], [data-quota-reset="credits"] [data-selected]')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: /Credit #2/ }));
    const picked = await screen.findByRole('dialog');
    expect(choices(picked)[1].getAttribute('aria-checked')).toBe('true');
    fireEvent.click(within(picked).getByRole('button', { name: 'Cancel' }));
    expect(onRedeem).not.toHaveBeenCalled();

    // Reset quota opens the dialog on the earliest-expiring credit; picking only moves the choice.
    let dialog = await openDialog();
    expect(dialog.textContent).toContain('Primary Codex');
    let radios = choices(dialog);
    expect(radios.map((radio) => radio.getAttribute('data-redeem-credit'))).toEqual(['c-1', 'c-2', 'c-3']);
    expect(radios[0].getAttribute('aria-checked')).toBe('true');
    expect(radios[0].textContent).toContain('Expires first');
    fireEvent.click(radios[1]);
    expect(radios[1].getAttribute('aria-checked')).toBe('true');
    fireEvent.keyDown(radios[1], { key: 'ArrowDown' });
    expect(radios[2].getAttribute('aria-checked')).toBe('true');
    fireEvent.keyDown(radios[2], { key: 'Home' });
    expect(radios[0].getAttribute('aria-checked')).toBe('true');
    fireEvent.keyDown(radios[0], { key: 'End' });
    expect(radios[2].getAttribute('aria-checked')).toBe('true');

    // Cancel spends nothing, and the next opening starts from the default again.
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    expect(onRedeem).not.toHaveBeenCalled();
    dialog = await openDialog();
    radios = choices(dialog);
    expect(radios[0].getAttribute('aria-checked')).toBe('true');

    // If a background refresh removes the selected credit while the dialog is open, confirmation is
    // blocked instead of silently switching to another credit; the operator must pick again.
    rerender(body({
      available_count: 1,
      applicable_available_count: 1,
      credits: [{ id: 'c-2', status: 'available', expires_at_ms: NOW_MS + 10 * 24 * HOUR_MS }],
    }));
    const confirmWhileStale = within(dialog).getByRole('button', { name: 'Redeem credit' }) as HTMLButtonElement;
    expect(confirmWhileStale.disabled).toBe(true);
    expect(dialog.textContent).toContain(makeT('en')('quota.reset_credit_selection_changed'));
    const remainingRadios = choices(dialog);
    expect(remainingRadios.map((radio) => radio.getAttribute('data-redeem-credit'))).toEqual(['c-2']);
    expect(remainingRadios[0].getAttribute('aria-checked')).toBe('false');
    fireEvent.click(remainingRadios[0]);
    expect(remainingRadios[0].getAttribute('aria-checked')).toBe('true');
    expect(confirmWhileStale.disabled).toBe(false);
    // If a refresh drops the credit details entirely after an explicit credit was chosen,
    // confirmation stays blocked rather than downgrading to automatic backend selection.
    rerender(body({ available_count: 1, applicable_available_count: 1 }));
    expect(confirmWhileStale.disabled).toBe(true);
    expect(dialog.textContent).toContain(makeT('en')('quota.reset_credit_none_eligible'));
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    expect(onRedeem).not.toHaveBeenCalled();

    rerender(body(threeCredits));
    fireEvent.click(screen.getByRole('button', { name: /Credit #3/ }));
    dialog = await screen.findByRole('dialog');
    expect(choices(dialog)[2].getAttribute('aria-checked')).toBe('true');
    fireEvent.click(within(dialog).getByRole('button', { name: 'Redeem credit' }));
    await waitFor(() => expect(onRedeem).toHaveBeenCalledWith('codex-select', 'c-3'));
    expect(onRedeem).toHaveBeenCalledTimes(1);

    // One spendable credit is shown plainly and still confirmed by its ID.
    rerender(body({
      available_count: 2,
      applicable_available_count: 2,
      credits: [
        { id: 'c-expired', status: 'available', expires_at_ms: NOW_MS - HOUR_MS },
        { id: 'c-undated', status: 'available' },
      ],
    }));
    expect(screen.queryByRole('button', { name: /Credit #1/ })).toBeNull();
    dialog = await openDialog();
    expect(within(dialog).queryByRole('radio')).toBeNull();
    expect(dialog.querySelector('[data-redeem-credit="c-undated"]')?.textContent).toContain('Credit #2');
    fireEvent.click(within(dialog).getByRole('button', { name: 'Redeem credit' }));
    await waitFor(() => expect(onRedeem).toHaveBeenLastCalledWith('codex-select', 'c-undated'));

    // Without a listed bank the dialog says the earliest-expiring credit goes and sends no ID.
    rerender(body({ available_count: 2, applicable_available_count: 2 }));
    dialog = await openDialog();
    expect(dialog.textContent).toContain('earliest-expiring reset credit for Primary Codex');
    fireEvent.click(within(dialog).getByRole('button', { name: 'Redeem credit' }));
    await waitFor(() => expect(onRedeem).toHaveBeenLastCalledWith('codex-select', undefined));

    // Opening unlisted, then picking a credit after details load, still blocks automatic fallback
    // if details vanish again while the dialog remains open.
    dialog = await openDialog();
    rerender(body(threeCredits));
    fireEvent.click(choices(dialog)[1]);
    rerender(body({ available_count: 2, applicable_available_count: 2 }));
    const blockedAfterUnlist = within(dialog).getByRole('button', { name: 'Redeem credit' }) as HTMLButtonElement;
    expect(blockedAfterUnlist.disabled).toBe(true);
    expect(dialog.textContent).toContain(makeT('en')('quota.reset_credit_none_eligible'));
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));

    // Every listed credit expired: the entry is disabled and says why.
    rerender(body({
      available_count: 1,
      applicable_available_count: 1,
      credits: [{ id: 'c-expired', status: 'available', expires_at_ms: NOW_MS - HOUR_MS }],
    }));
    let entry = screen.getByRole('button', { name: 'Reset quota' }) as HTMLButtonElement;
    expect(entry.disabled).toBe(true);
    expect(entry.getAttribute('data-tip')).toBe(makeT('en')('quota.reset_credit_none_eligible'));

    rerender(body(threeCredits, false, true));
    const refreshingCard = screen.getByRole('button', { name: /Credit #2/ }) as HTMLButtonElement;
    expect(refreshingCard.disabled).toBe(true);
    fireEvent.click(refreshingCard);
    expect(screen.queryByRole('dialog')).toBeNull();
    rerender(body(threeCredits, false, false));
    expect(screen.getByRole('button', { name: /Credit #2/ })).toBe(refreshingCard);

    rerender(body(threeCredits, true));
    entry = screen.getByRole('button', { name: 'Reset quota' }) as HTMLButtonElement;
    expect(entry.disabled).toBe(true);
    expect(entry.getAttribute('data-tip')).toBe(makeT('en')('demo.blocked'));
    fireEvent.click(document.querySelector('[data-quota-reset-credit="c-2"]')!);
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(onRedeem).toHaveBeenCalledTimes(3);
  });

});

function renderCredentialRow(
  item: QuotaItem,
  { onRefresh, onOpen = vi.fn(), onRename = vi.fn(async () => true), onRedeemCredit = vi.fn(), onReauthenticate = vi.fn(), onClearCooldown = vi.fn(), fileOverrides = {} }: {
    onRefresh?: () => void;
    onOpen?: CredentialActions['onOpen'];
    onRename?: CredentialActions['onRename'];
    onRedeemCredit?: CredentialActions['onRedeemCredit'];
    onReauthenticate?: CredentialActions['onReauthenticate'];
    onClearCooldown?: CredentialActions['onClearCooldown'];
    fileOverrides?: Partial<ManagementAuthFile>;
  } = {},
) {
  const { records } = buildOAuthWorkspaceProjection([file(item.auth_index, fileOverrides)], [item], []);
  const [section] = buildCredentialSections(records, records);
  const actions: CredentialActions = {
    isBusy: () => false, isRefreshingQuota: () => false, siwcBadge: () => undefined,
    onSelect: vi.fn(), onPick: vi.fn(), onToggle: vi.fn(), onDownload: vi.fn(), onDelete: vi.fn(), onOpen, onRename,
    onRefreshQuota: onRefresh ?? vi.fn(), onClearCooldown, onRedeemCredit, onReauthenticate, onOpenSIWC: vi.fn(),
  };
  if (!onRefresh) section.records = section.records.map((record) => ({ ...record, canRefreshQuota: false }));
  return render(
    <MemoryRouter>
      <I18nProvider>
        <CredentialList groups={[{ ...section, title: 'Codex' }]} selectedKeys={new Set()} isSelecting={false} nowMS={NOW_MS} actions={actions} />
      </I18nProvider>
    </MemoryRouter>,
  );
}

describe('credential list row', () => {
  it('opens the selected credential exclusions from its menu', async () => {
    const onOpen = vi.fn();
    renderCredentialRow(quota('codex-menu-models', []), { onOpen });
    fireEvent.click(screen.getByRole('button', { name: 'More actions: codex-menu-models' }));
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Disable models' }));
    expect(onOpen).toHaveBeenCalledWith(expect.objectContaining({ authIndex: 'codex-menu-models' }), 'excluded');
  });

  it('opens targeted sign-in from a quota authentication failure', () => {
    const onReauthenticate = vi.fn();
    const onRefresh = vi.fn();
    renderCredentialRow(quota('expired', [], {
      status: 'error',
      recommendation: { status: 'needs_reauth', priority: 'critical', action: 'reauth', reason: '' },
      last_refresh: { attempted_at_ms: NOW_MS - 60_000, outcome: 'failed', error: 'HTTP 401' },
    }), { onReauthenticate, onRefresh, fileOverrides: { unavailable: true, requires_sign_in: false } });

    const status = screen.getByTestId('oauth-credential-status');
    fireEvent.click(within(status).getByRole('button', { name: /Reauthenticate/ }));
    expect(onReauthenticate).toHaveBeenCalledWith(expect.objectContaining({ authIndex: 'expired' }));
    expect(screen.getByTestId('oauth-credential-refresh').hasAttribute('data-needs-refresh')).toBe(false);
    expect(onRefresh).not.toHaveBeenCalled();
  });

  it('clears a cooldown from the state that reports it', async () => {
    const onClearCooldown = vi.fn();
    const onOpen = vi.fn();
    renderCredentialRow(quota('cooling', [quotaWindow('five_hour', 40, 2)], {
      status: 'cooldown', active_cooldown: { is_active: true, recover_at_ms: NOW_MS + 25 * 60_000 },
    }), { onClearCooldown, onOpen });
    fireEvent.click(screen.getByTestId('oauth-credential-verdict'));
    const detail = await screen.findByTestId('oauth-credential-verdict-detail');
    expect(detail.textContent).toContain('Expected recovery');
    fireEvent.click(within(detail).getByRole('button', { name: 'Clear cooldown' }));
    expect(onClearCooldown).toHaveBeenCalledWith(expect.objectContaining({ authIndex: 'cooling' }));
    expect(onOpen).not.toHaveBeenCalled();
  });

  it('explains a problem credential in its row and to the keyboard', async () => {
    renderCredentialRow(quota('warning', []), { fileOverrides: { status_message: 'Credential needs attention' } });
    const state = screen.getByTestId('oauth-credential-status');
    expect(state.querySelector('[data-credential-cause]')?.textContent).toBe('Credential needs attention');
    const verdict = state.querySelector<HTMLElement>('[data-status-explained="true"]')!;
    fireEvent.keyDown(document, { key: 'Tab' });
    verdict.focus();
    expect((await screen.findByRole('tooltip')).textContent).toContain('Credential needs attention');
  });

  it('opens an in-place popover with formatted raw JSON when a problem verdict carries an upstream JSON error', async () => {
    const raw = '{"error":{"code":429,"message":"You have exhausted your capacity on this model.","status":"RESOURCE_EXHAUSTED"}}';
    renderCredentialRow(quota('ag-429', []), { fileOverrides: { status_message: raw } });
    const state = screen.getByTestId('oauth-credential-status');
    expect(state.querySelector('[data-credential-cause]')?.textContent).toBe('You have exhausted your capacity on this model.');
    fireEvent.click(screen.getByTestId('oauth-credential-verdict'));
    const detail = await screen.findByTestId('oauth-credential-verdict-detail');
    expect(detail.textContent).toContain('You have exhausted your capacity on this model.');
    expect(detail.textContent).toContain('"RESOURCE_EXHAUSTED"');
  });

  it('shows the five-hour and weekly limits in place with reset times, unused window duration, and derived estimate markers', () => {
    const { container } = renderCredentialRow(quota('codex-full', [
      { ...quotaWindow('weekly', 100, 48), reset_accuracy: 'derived' },
      { ...quotaWindow('five_hour', 100, 5), used_percent: 0 },
    ]));
    const cells = container.querySelectorAll<HTMLElement>('[data-quota-window-label]');
    expect(within(cells[0]).getByText('100%')).toBeTruthy();
    expect(within(cells[0]).getByText('5h', { exact: true })).toBeTruthy();
    expect(within(cells[1]).getByText('~2d left')).toBeTruthy();
  });

  it('shows Claude and Codex reset badges on List and inline expiry rows on Card view', async () => {
    const onOpen = vi.fn();
    const claudeItem = quota('claude-grants-row', [quotaWindow('five_hour', 50, 2)], {
      type: 'claude',
      provider: 'claude',
      reset_grants_error: 'rate_limited',
      reset_grants: [
        { id: 'grant-later', label: 'Monthly', resets_total: 2, resets_left: 2, ends_at_ms: NOW_MS + 9 * 24 * HOUR_MS },
        { id: 'grant-soon', label: 'Weekly', resets_total: 2, resets_left: 1, ends_at_ms: NOW_MS + 2 * 24 * HOUR_MS },
      ],
    });
    const codexItem = quota('codex-credits-card', [quotaWindow('five_hour', 30, 2)], {
      type: 'codex',
      provider: 'codex',
      capabilities: { refresh_supported: true, clear_cooldown_supported: true, reset_credit_supported: true, auto_pause_supported: true },
      reset_credits: {
        available_count: 2,
        applicable_available_count: 2,
        credits: [
          { id: 'c-late', status: 'available', expires_at_ms: NOW_MS + 14 * 24 * HOUR_MS },
          { id: 'c-early', status: 'available', expires_at_ms: NOW_MS + 3 * 24 * HOUR_MS },
        ],
      },
    });
    const claudeErrorItem = quota('claude-error-row', [quotaWindow('five_hour', 70, 2)], {
      type: 'claude',
      provider: 'claude',
      reset_grants_error: 'rate_limited',
    });

    const listView = renderCredentialRow(claudeItem, {
      onOpen,
      fileOverrides: { type: 'claude', provider: 'claude' },
    });
    const badge = within(listView.container).getByRole('button', { name: /3 resets left/i });
    fireEvent.click(badge);
    expect(onOpen).toHaveBeenCalledTimes(1);
    listView.unmount();

    const errListView = renderCredentialRow(claudeErrorItem, {
      fileOverrides: { type: 'claude', provider: 'claude' },
    });
    fireEvent.click(within(errListView.container).getByRole('button', { name: /Reset info unavailable/i }));
    expect((await screen.findByTestId('oauth-credential-notices')).textContent).toContain('rate limited');
    errListView.unmount();

    const files = [
      file('codex-credits-card', { type: 'codex', provider: 'codex' }),
      file('claude-grants-row', { type: 'claude', provider: 'claude' }),
      file('claude-error-row', { type: 'claude', provider: 'claude' }),
    ];
    const { records } = buildOAuthWorkspaceProjection(files, [codexItem, claudeItem, claudeErrorItem], []);
    const sections = buildCredentialSections(records, records);
    const actions: CredentialActions = {
      isBusy: () => false, isRefreshingQuota: () => false, siwcBadge: () => undefined,
      onSelect: vi.fn(), onPick: vi.fn(), onToggle: vi.fn(), onDownload: vi.fn(), onDelete: vi.fn(), onOpen, onRename: vi.fn(async () => true),
      onRefreshQuota: vi.fn(), onClearCooldown: vi.fn(), onRedeemCredit: vi.fn(), onReauthenticate: vi.fn(), onOpenSIWC: vi.fn(),
    };
    const cardView = render(
      <MemoryRouter>
        <I18nProvider>
          <CredentialCards
            groups={sections.map((section) => ({ ...section, title: section.provider }))}
            selectedKeys={new Set()}
            isSelecting={false}
            nowMS={NOW_MS}
            actions={actions}
          />
        </I18nProvider>
      </MemoryRouter>,
    );
    const codexCreditRows = Array.from(cardView.container.querySelectorAll<HTMLElement>('[data-card-reset-credit]'));
    expect(codexCreditRows.map((row) => row.getAttribute('data-card-reset-credit'))).toEqual(['c-early', 'c-late']);

    const claudeGrantRows = Array.from(cardView.container.querySelectorAll<HTMLElement>('[data-card-reset-grant]'));
    expect(claudeGrantRows.map((row) => row.getAttribute('data-card-reset-grant'))).toEqual(['grant-soon', 'grant-later']);

    // Resets a card lists in full are not counted by a mark as well, a failed read beside retained
    // grants stays visible on the card, and a failed read with no retained grants is a notice.
    expect(cardView.container.querySelector('[data-quota-credits]')).toBeNull();
    expect(cardView.container.querySelector('[data-quota-reset-error]')?.textContent).toContain('rate limited');
    expect(within(cardView.container).getByRole('button', { name: /Reset info unavailable/i })).toBeTruthy();
    cardView.unmount();
  });

  it('hides capacity trigger when a window has no capacity estimate and shows estimated full total when available', () => {
    const { container } = renderCredentialRow(quota('codex-forecast-row', [
      {
        ...quotaWindow('five_hour', 80, 3),
        capacity: {
          basis: 'current_window', sample_requests: 10, sample_priced_requests: 10,
          requests: 50, tokens: 500_000, cost_nanos: 12_340_000_000,
        },
      },
      {
        ...quotaWindow('weekly', 100, 48),
        capacity_unavailable: 'low_usage',
      },
    ]));
    const cells = container.querySelectorAll<HTMLElement>('[data-quota-window-label]');
    expect(within(cells[0]).getByRole('button', { name: '≈ $12.34' })).toBeTruthy();
    expect(within(cells[1]).queryByText('Usage details')).toBeNull();
    expect(within(cells[1]).queryByRole('button')).toBeNull();
  });

  it('keeps an open row capacity dialog mounted if a refresh clears live capacity', async () => {
    const api = installOmcApi();
    api.on('GET', '/management/quota/codex-refresh/capacity', () => ({
      window_id: 'five_hour',
      current: null,
      previous: null,
      capacity_unavailable: 'no_traffic',
    }));
    const withForecast = quota('codex-refresh', [{
      ...quotaWindow('five_hour', 80, 3),
      capacity: {
        basis: 'current_window', sample_requests: 10, sample_priced_requests: 10,
        requests: 50, tokens: 500_000, cost_nanos: 12_340_000_000,
      },
    }]);
    const withoutForecast = quota('codex-refresh', [{
      ...quotaWindow('five_hour', 75, 3),
      usage: { from_ms: NOW_MS - HOUR_MS, to_ms: NOW_MS, requests: 0, priced_requests: 0, tokens: 0, cost_nanos: 0 },
      capacity_unavailable: 'no_traffic',
    }]);
    const actions: CredentialActions = {
      isBusy: () => false, isRefreshingQuota: () => false, siwcBadge: () => undefined,
      onSelect: vi.fn(), onPick: vi.fn(), onToggle: vi.fn(), onDownload: vi.fn(), onDelete: vi.fn(), onOpen: vi.fn(), onRename: vi.fn(async () => true),
      onRefreshQuota: vi.fn(), onClearCooldown: vi.fn(), onRedeemCredit: vi.fn(), onReauthenticate: vi.fn(), onOpenSIWC: vi.fn(),
    };
    let setItem!: (item: QuotaItem) => void;
    const Host = () => {
      const [item, _setItem] = React.useState(withForecast);
      setItem = _setItem;
      const { records } = buildOAuthWorkspaceProjection([file(item.auth_index)], [item], []);
      const [section] = buildCredentialSections(records, records);
      return <CredentialList groups={[{ ...section, title: 'Codex' }]} selectedKeys={new Set()} isSelecting={false} nowMS={NOW_MS} actions={actions} />;
    };

    const view = renderWithOmc(<Host />, { route: '/oauth-management' });
    try {
      fireEvent.click(screen.getByRole('button', { name: '≈ $12.34' }));
      expect(await screen.findByRole('dialog')).toBeTruthy();

      act(() => setItem(withoutForecast));
      await waitFor(() => expect(within(screen.getByRole('dialog')).getByText('No requests recorded yet')).toBeTruthy());
      expect(screen.queryByRole('button', { name: '≈ $12.34' })).toBeNull();
    } finally {
      view.unmount();
    }
  });

  it('triggers inline quota refresh, the fix a notice offers, and inline rename', async () => {
    const refresh = vi.fn();
    const onOpen = vi.fn();
    const onRename = vi.fn<CredentialActions['onRename']>(async () => true);
    renderCredentialRow(
      quota('codex-stale', [
        quotaWindow('five_hour', 40, 2),
        { id: 'ag_req', label: 'Gemini Models · Requests', kind: 'five_hour', scope: 'group', period_hours: 5, remaining_percent: 80 },
        { id: 'ag_tok', label: 'Gemini Models · Tokens', kind: 'five_hour', scope: 'group', period_hours: 5, remaining_percent: 60 },
      ], {
        status: 'stale',
        observed_at_ms: NOW_MS - 8 * HOUR_MS,
        last_refresh: { attempted_at_ms: NOW_MS - 5 * 60_000, outcome: 'failed', error: 'HTTP 401: unauthorized' },
      }),
      {
        onRefresh: refresh,
        onOpen,
        onRename,
        fileOverrides: {
          name: 'codex-1a2b-operator@example.com-plus.json',
          email: 'operator@example.com',
          note: 'two months at half price',
          renewal_state: 'retry_scheduled',
        },
      },
    );

    expect(screen.getByRole('group', { name: 'Gemini Models 5-hour limit (Requests)' })).toBeTruthy();
    expect(screen.getByRole('group', { name: 'Gemini Models 5-hour limit (Tokens)' })).toBeTruthy();
    expect(screen.getByRole('meter', { name: 'Gemini Models 5-hour limit (Requests)' })).toBeTruthy();
    expect(screen.getByRole('meter', { name: 'Gemini Models 5-hour limit (Tokens)' })).toBeTruthy();

    const refreshBtn = screen.getByTestId('oauth-credential-refresh');
    expect(refreshBtn.getAttribute('data-needs-refresh')).toBe('true');
    fireEvent.click(refreshBtn);
    expect(refresh).toHaveBeenCalledTimes(1);

    const note = screen.getByRole('button', { name: 'Note' });
    fireEvent.pointerDown(note, { pointerType: 'touch' });
    fireEvent.click(note);
    expect(onOpen).not.toHaveBeenCalled();
    expect(await screen.findByText('two months at half price')).toBeTruthy();

    // The most pressing notice speaks for the row; opened, every notice stands with its own fix.
    const notice = screen.getByTestId('oauth-credential-notice');
    expect(notice.getAttribute('data-credential-notice')).toBe('refresh-failed');
    expect(notice.textContent).toContain('+1');
    fireEvent.click(notice);
    const notices = await screen.findByTestId('oauth-credential-notices');
    expect(notices.textContent).toContain('HTTP 401: unauthorized');
    expect(onOpen).not.toHaveBeenCalled();
    fireEvent.click(within(notices).getByRole('button', { name: 'View auto-renewal' }));
    expect(onOpen).toHaveBeenCalledWith(expect.objectContaining({ authIndex: 'codex-stale' }), 'renewal');

    fireEvent.click(screen.getByTestId('oauth-credential-rename'));
    const input = screen.getByTestId('oauth-credential-name-input');
    fireEvent.change(input, { target: { value: 'Team seat' } });
    fireEvent.keyDown(input, { key: 'Enter', code: 'Enter', keyCode: 13 });
    await waitFor(() => expect(screen.queryByTestId('oauth-credential-name-input')).toBeNull());
    expect(onRename).toHaveBeenCalledTimes(1);
    expect(onRename.mock.calls[0][1]).toBe('Team seat');
  });

  it('opens the shared redemption dialog from the row menu and spends only after confirmation', async () => {
    const onRedeemCredit = vi.fn(async () => undefined);
    renderCredentialRow(
      quota('codex-menu-redeem', [quotaWindow('five_hour', 20, 3)], {
        capabilities: { refresh_supported: true, clear_cooldown_supported: true, reset_credit_supported: true, auto_pause_supported: true },
        reset_credits: {
          available_count: 2,
          applicable_available_count: 2,
          credits: [
            { id: 'c-late', status: 'available', expires_at_ms: Date.now() + 14 * 24 * HOUR_MS },
            { id: 'c-early', status: 'available', expires_at_ms: Date.now() + 3 * 24 * HOUR_MS },
          ],
        },
      }),
      { onRedeemCredit, fileOverrides: { display_name: 'Primary Codex' } },
    );
    const openFromMenu = async () => {
      fireEvent.click(screen.getByRole('button', { name: 'More actions: codex-menu-redeem' }));
      fireEvent.click(await screen.findByRole('menuitem', { name: 'Use a reset' }));
      return screen.findByRole('dialog');
    };

    let dialog = await openFromMenu();
    expect(onRedeemCredit).not.toHaveBeenCalled();
    expect(dialog.textContent).toContain('Primary Codex');
    const radios = within(dialog).getAllByRole('radio');
    expect(radios.map((radio) => radio.getAttribute('data-redeem-credit'))).toEqual(['c-early', 'c-late']);
    expect(radios[0].getAttribute('aria-checked')).toBe('true');
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    expect(onRedeemCredit).not.toHaveBeenCalled();

    dialog = await openFromMenu();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Redeem credit' }));
    await waitFor(() => expect(onRedeemCredit).toHaveBeenCalledWith(expect.objectContaining({ authIndex: 'codex-menu-redeem' }), 'c-early'));
    expect(onRedeemCredit).toHaveBeenCalledTimes(1);
  });

  it('rechecks credit expiry while the row-menu redemption dialog stays open and at confirmation', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] });
    const baseNow = Date.parse('2026-10-10T08:00:00Z');
    vi.setSystemTime(baseNow);
    const onRedeemCredit = vi.fn(async () => undefined);
    try {
      const renderMenuRow = () => renderCredentialRow(
        quota('codex-menu-expiry', [quotaWindow('five_hour', 20, 3)], {
          capabilities: { refresh_supported: true, clear_cooldown_supported: true, reset_credit_supported: true, auto_pause_supported: true },
          reset_credits: {
            available_count: 2,
            applicable_available_count: 2,
            credits: [
              { id: 'c-later', status: 'available', expires_at_ms: baseNow + HOUR_MS },
              { id: 'c-soon', status: 'available', expires_at_ms: baseNow + 5_000 },
            ],
          },
        }),
        { onRedeemCredit, fileOverrides: { display_name: 'Expiring Codex' } },
      );

      const firstView = renderMenuRow();
      // Closed row menus must not attach per-row timers.
      expect(vi.getTimerCount()).toBe(0);

      const openFromMenu = () => {
        fireEvent.click(screen.getByRole('button', { name: 'More actions: codex-menu-expiry' }));
        fireEvent.click(screen.getByRole('menuitem', { name: 'Use a reset' }));
        return screen.getByRole('dialog');
      };

      // 1. Opening preselects the soonest credit; advancing 30s expires it without substituting c-later.
      let dialog = openFromMenu();
      let radios = within(dialog).getAllByRole('radio');
      expect(radios.map((radio) => radio.getAttribute('data-redeem-credit'))).toEqual(['c-soon', 'c-later']);
      expect(radios[0].getAttribute('aria-checked')).toBe('true');

      act(() => {
        vi.advanceTimersByTime(30_000);
      });

      const confirmBtn = within(dialog).getByRole('button', { name: 'Redeem credit' }) as HTMLButtonElement;
      expect(confirmBtn.disabled).toBe(true);
      expect(dialog.textContent).toContain(makeT('en')('quota.reset_credit_selection_changed'));
      radios = within(dialog).getAllByRole('radio');
      expect(radios.map((radio) => radio.getAttribute('data-redeem-credit'))).toEqual(['c-later']);
      expect(radios[0].getAttribute('aria-checked')).toBe('false');
      expect(onRedeemCredit).not.toHaveBeenCalled();

      // Explicitly picking the remaining eligible credit enables confirmation and dispatches its ID.
      fireEvent.click(radios[0]);
      expect(radios[0].getAttribute('aria-checked')).toBe('true');
      expect(confirmBtn.disabled).toBe(false);
      await act(async () => {
        fireEvent.click(confirmBtn);
      });
      expect(onRedeemCredit).toHaveBeenCalledTimes(1);
      expect(onRedeemCredit).toHaveBeenLastCalledWith(expect.objectContaining({ authIndex: 'codex-menu-expiry' }), 'c-later');
      firstView.unmount();

      // 2. If wall time passes expiry before a timer fires, confirmation still blocks the expired ID.
      vi.setSystemTime(baseNow);
      const secondView = renderMenuRow();
      dialog = openFromMenu();
      const confirmBeforeTick = within(dialog).getByRole('button', { name: 'Redeem credit' }) as HTMLButtonElement;
      expect(confirmBeforeTick.disabled).toBe(false);

      vi.setSystemTime(baseNow + 30_000);
      await act(async () => {
        fireEvent.click(confirmBeforeTick);
      });
      expect(onRedeemCredit).toHaveBeenCalledTimes(1);
      expect(screen.getByRole('dialog')).toBeTruthy();
      expect(confirmBeforeTick.disabled).toBe(true);
      expect(dialog.textContent).toContain(makeT('en')('quota.reset_credit_selection_changed'));

      fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
      act(() => {
        vi.advanceTimersByTime(1_000);
      });
      // After exit animations settle, no dialog expiry timer should remain pending.
      expect(vi.getTimerCount()).toBe(0);

      // Reopening after c-soon expired starts fresh on c-later without a stale unavailable notice.
      dialog = openFromMenu();
      expect(dialog.textContent).not.toContain(makeT('en')('quota.reset_credit_selection_changed'));
      expect(dialog.querySelector('[data-redeem-credit="c-later"]')).toBeTruthy();
      expect((within(dialog).getByRole('button', { name: 'Redeem credit' }) as HTMLButtonElement).disabled).toBe(false);

      // Advancing past the last remaining credit's expiry blocks confirmation cleanly.
      act(() => {
        vi.advanceTimersByTime(HOUR_MS);
      });
      expect((within(dialog).getByRole('button', { name: 'Redeem credit' }) as HTMLButtonElement).disabled).toBe(true);
      expect(dialog.textContent).toContain(makeT('en')('quota.reset_credit_none_eligible'));
      secondView.unmount();

      // 3. An explicit eligible selection is preserved when another credit expires while open.
      vi.setSystemTime(baseNow);
      const thirdView = renderMenuRow();
      dialog = openFromMenu();
      radios = within(dialog).getAllByRole('radio');
      fireEvent.click(radios[1]);
      expect(radios[1].getAttribute('aria-checked')).toBe('true');

      act(() => {
        vi.advanceTimersByTime(30_000);
      });

      const confirmPreserved = within(dialog).getByRole('button', { name: 'Redeem credit' }) as HTMLButtonElement;
      expect(confirmPreserved.disabled).toBe(false);
      expect(dialog.textContent).not.toContain(makeT('en')('quota.reset_credit_selection_changed'));
      radios = within(dialog).getAllByRole('radio');
      expect(radios.map((radio) => radio.getAttribute('data-redeem-credit'))).toEqual(['c-later']);
      expect(radios[0].getAttribute('aria-checked')).toBe('true');
      await act(async () => {
        fireEvent.click(confirmPreserved);
      });
      expect(onRedeemCredit).toHaveBeenCalledTimes(2);
      expect(onRedeemCredit).toHaveBeenLastCalledWith(expect.objectContaining({ authIndex: 'codex-menu-expiry' }), 'c-later');
      thirdView.unmount();
    } finally {
      vi.useRealTimers();
    }
  });
});

describe('OAuth selection bar', () => {
  it('spins only the batch action it started, and only until that action settles', async () => {
    let settleRefresh = () => {};
    let settleAffinity = () => {};
    const onRefresh = vi.fn(() => new Promise<void>((resolve) => { settleRefresh = resolve; }));
    const onReleaseSessionAffinity = vi.fn(() => new Promise<void>((resolve) => { settleAffinity = resolve; }));
    const bar = (isMutating: boolean, canReleaseSessionAffinity = true) => (
      <BatchActionBar
        selectedCount={2}
        selectablePageCount={4}
        selectedPageCount={2}
        selectableFilteredCount={9}
        canSelectFiltered
        isSelectionReady
        onSelectFiltered={vi.fn()}
        isMutating={isMutating}
        onSelectPage={vi.fn()}
        onClearSelection={vi.fn()}
        onEnable={vi.fn()}
        onDisable={vi.fn()}
        onRefresh={onRefresh}
        canRefresh
        onReleaseSessionAffinity={onReleaseSessionAffinity}
        canReleaseSessionAffinity={canReleaseSessionAffinity}
        onDelete={vi.fn()}
      />
    );
    const view = render(bar(false), { wrapper: ({ children }) => <I18nProvider>{children}</I18nProvider> });
    const busyLabels = () => Array.from(document.querySelectorAll('.selection-bar [aria-busy="true"]'), (node) => node.textContent);

    fireEvent.click(screen.getByRole('button', { name: /refresh/i }));
    view.rerender(bar(true));
    expect(busyLabels()).toEqual([expect.stringMatching(/refresh/i)]);

    await act(async () => { settleRefresh(); });
    view.rerender(bar(false));

    fireEvent.click(screen.getByRole('button', { name: 'Release session affinity' }));
    view.rerender(bar(true));
    expect(busyLabels()).toEqual(['Release session affinity']);

    await act(async () => { settleAffinity(); });
    view.rerender(bar(false));
    // The workspace's busy flag is shared with uploads and row actions; a later one spins nothing here.
    view.rerender(bar(true));
    expect(busyLabels()).toEqual([]);

    view.rerender(bar(false, false));
    expect((screen.getByRole('button', { name: 'Release session affinity' }) as HTMLButtonElement).disabled).toBe(true);
  });

  it('offers the page scope as a release once the whole page is chosen', () => {
    const onSelectPage = vi.fn();
    const bar = (selectedPageCount: number) => (
      <BatchActionBar
        selectedCount={4}
        selectablePageCount={4}
        selectedPageCount={selectedPageCount}
        selectableFilteredCount={9}
        canSelectFiltered
        isSelectionReady
        onSelectFiltered={vi.fn()}
        isMutating={false}
        onSelectPage={onSelectPage}
        onClearSelection={vi.fn()}
        onEnable={vi.fn()}
        onDisable={vi.fn()}
        onRefresh={vi.fn()}
        canRefresh
        onReleaseSessionAffinity={vi.fn()}
        canReleaseSessionAffinity
        onDelete={vi.fn()}
      />
    );
    const view = render(bar(2), { wrapper: ({ children }) => <I18nProvider>{children}</I18nProvider> });
    fireEvent.click(screen.getByRole('button', { name: 'Select page' }));
    expect(onSelectPage).toHaveBeenLastCalledWith(true);

    // A choice spread over several pages keeps the ability to drop the page on screen.
    view.rerender(bar(4));
    fireEvent.click(screen.getByRole('button', { name: 'Deselect page' }));
    expect(onSelectPage).toHaveBeenLastCalledWith(false);
  });

  it('releases session affinity only for selected credentials, totals bindings, and preserves status and config', async () => {
    const files = [
      file('cred-a.json', { auth_index: 'idx-a', display_name: 'Seat A' }),
      file('cred-b.json', { auth_index: 'idx-b', display_name: 'Seat B' }),
      file('cred-c.json', { auth_index: 'idx-c', display_name: 'Seat C', disabled: true }),
    ];
    const api = installOmcApi({ authFiles: files.map((entry) => ({ file: entry, fields: {} })) });
    api.on('GET', '/management/quota', () => ({ quotas: [] }));
    api.on('DELETE', '/management/routing/session-affinity', (request) => {
      const authIndex = request.query.get('auth_index');
      return {
        status: 'ok',
        auth_index: authIndex,
        removed: authIndex === 'idx-a' ? 2 : 3,
        cache_removed: 1,
        lcp_removed: 0,
        active: true,
      };
    });
    const router = createMemoryRouter([{ path: '*', element: <OAuthManagementPage /> }], { initialEntries: ['/oauth-management'] });
    const view = renderWithOmc(<RouterProvider router={router} />);
    try {
      await screen.findByText('Seat A');
      fireEvent.click(screen.getByTestId('oauth-select-mode'));
      fireEvent.click(screen.getByRole('checkbox', { name: 'Select cred-a.json' }));
      fireEvent.click(screen.getByRole('checkbox', { name: 'Select cred-c.json' }));

      const selectionRegion = screen.getByRole('region', { name: '2 selected' });
      fireEvent.click(within(selectionRegion).getByRole('button', { name: 'Release session affinity' }));

      expect(await screen.findByText('Released 5 session-affinity bindings')).toBeTruthy();
      await waitFor(() => expect(screen.queryByRole('region', { name: /selected/i })).toBeNull());

      const deletes = api.requests.filter((request) => request.method === 'DELETE' && request.path === '/management/routing/session-affinity');
      expect(deletes.map((request) => [request.query.get('auth_index'), request.query.get('name')])).toEqual([
        ['idx-a', 'cred-a.json'],
        ['idx-c', 'cred-c.json'],
      ]);
      // Neither credential enabled/disabled states nor global routing config were mutated.
      expect(api.requests.filter((request) => request.method === 'PATCH' || request.method === 'PUT')).toEqual([]);
    } finally {
      view.unmount();
    }
  });

  it('lists failed credentials on partial and total batch affinity release failures and keeps only failed ones selected', async () => {
    const files = [
      file('cred-a.json', { auth_index: 'idx-a', display_name: 'Seat A' }),
      file('cred-b.json', { auth_index: 'idx-b', email: 'bob@example.com' }),
      file('cred-c.json', { auth_index: 'idx-c', display_name: 'Seat C' }),
    ];
    let failAll = false;
    const api = installOmcApi({ authFiles: files.map((entry) => ({ file: entry, fields: {} })) });
    api.on('GET', '/management/quota', () => ({ quotas: [] }));
    api.on('DELETE', '/management/routing/session-affinity', (request) => {
      const authIndex = request.query.get('auth_index');
      if (failAll || authIndex === 'idx-b') {
        return json({ error: 'credential not found', code: 'credential_not_found' }, 404);
      }
      return {
        status: 'ok',
        auth_index: authIndex,
        removed: 2,
        cache_removed: 1,
        lcp_removed: 0,
        active: true,
      };
    });
    const router = createMemoryRouter([{ path: '*', element: <OAuthManagementPage /> }], { initialEntries: ['/oauth-management'] });
    const view = renderWithOmc(<RouterProvider router={router} />);
    try {
      await screen.findByText('Seat A');
      fireEvent.click(screen.getByTestId('oauth-select-mode'));
      fireEvent.click(screen.getByRole('checkbox', { name: 'Select cred-a.json' }));
      fireEvent.click(screen.getByRole('checkbox', { name: 'Select cred-b.json' }));

      fireEvent.click(within(screen.getByRole('region', { name: '2 selected' })).getByRole('button', { name: 'Release session affinity' }));

      const partialTitle = await screen.findByText('Released 2 session-affinity bindings; 1 credential failed');
      const partialToast = partialTitle.closest('[data-slot="toast"]') as HTMLElement;
      expect(partialToast.classList.contains('omc-toast-warning')).toBe(true);
      expect(partialToast.textContent).toContain('b•••@example.com');
      expect(partialToast.textContent).not.toContain('bob@example.com');
      // Seat A succeeded and was deselected; Seat B remains selected for immediate retry.
      expect(screen.getByRole('region', { name: '1 selected' })).toBeTruthy();

      // Now simulate a total failure across Seat B and Seat C.
      failAll = true;
      fireEvent.click(screen.getByRole('checkbox', { name: 'Select cred-c.json' }));
      fireEvent.click(within(screen.getByRole('region', { name: '2 selected' })).getByRole('button', { name: 'Release session affinity' }));

      const failedTitle = await screen.findByText('Failed to release session affinity for 2 credentials');
      const failedToast = failedTitle.closest('[data-slot="toast"]') as HTMLElement;
      expect(failedToast.classList.contains('omc-toast-error')).toBe(true);
      expect(failedToast.textContent).toContain('b•••@example.com');
      expect(failedToast.textContent).toContain('Seat C');
      expect(screen.getByRole('region', { name: '2 selected' })).toBeTruthy();
    } finally {
      view.unmount();
    }
  });

  it('short-circuits batch affinity release on unsupported CPA and reports inactive state cleanly', async () => {
    const files = [
      file('cred-a.json', { auth_index: 'idx-a', display_name: 'Seat A' }),
      file('cred-b.json', { auth_index: 'idx-b', display_name: 'Seat B' }),
    ];
    let mode: 'unsupported' | 'inactive' = 'unsupported';
    const api = installOmcApi({ authFiles: files.map((entry) => ({ file: entry, fields: {} })) });
    api.on('GET', '/management/quota', () => ({ quotas: [] }));
    api.on('DELETE', '/management/routing/session-affinity', () => {
      if (mode === 'unsupported') {
        return json({ error: 'unsupported', code: 'session_affinity_release_unsupported' }, 501);
      }
      return { status: 'ok', removed: 0, cache_removed: 0, lcp_removed: 0, active: false };
    });
    const router = createMemoryRouter([{ path: '*', element: <OAuthManagementPage /> }], { initialEntries: ['/oauth-management'] });
    const view = renderWithOmc(<RouterProvider router={router} />);
    try {
      await screen.findByText('Seat A');
      fireEvent.click(screen.getByTestId('oauth-select-mode'));
      fireEvent.click(screen.getByRole('checkbox', { name: 'Select cred-a.json' }));
      fireEvent.click(screen.getByRole('checkbox', { name: 'Select cred-b.json' }));

      fireEvent.click(within(screen.getByRole('region', { name: '2 selected' })).getByRole('button', { name: 'Release session affinity' }));
      expect(await screen.findByText('This CPA version does not support releasing session-affinity bindings')).toBeTruthy();
      expect(api.requests.filter((request) => request.method === 'DELETE')).toHaveLength(1);
      expect(screen.getByRole('region', { name: '2 selected' })).toBeTruthy();

      mode = 'inactive';
      fireEvent.click(within(screen.getByRole('region', { name: '2 selected' })).getByRole('button', { name: 'Release session affinity' }));
      expect(await screen.findByText('Session affinity is currently inactive on CPA')).toBeTruthy();
      await waitFor(() => expect(screen.queryByRole('region', { name: /selected/i })).toBeNull());
    } finally {
      view.unmount();
    }
  });
});

describe('OAuth workspace sync diagnostics', () => {
  it('waits for post-delete quota refresh before reporting quota-only observations', async () => {
    const initialFiles = [
      file('cred-a.json', { auth_index: 'idx-a', display_name: 'Seat A' }),
      file('cred-b.json', { auth_index: 'idx-b', display_name: 'Seat B' }),
      file('cred-c.json', { auth_index: 'idx-c', display_name: 'Seat C' }),
    ];
    let currentQuotas: QuotaItem[] = [
      quota('idx-a', [quotaWindow('five_hour', 90, 3)], { name: 'cred-a.json' }),
      quota('idx-b', [quotaWindow('five_hour', 80, 3)], { name: 'cred-b.json' }),
      quota('idx-c', [quotaWindow('five_hour', 70, 3)], { name: 'cred-c.json' }),
    ];
    const api = installOmcApi({ authFiles: initialFiles.map((entry) => ({ file: entry, fields: {} })) });
    api.on('GET', '/management/quota', () => ({ quotas: currentQuotas }));
    api.on('DELETE', '/management/auth-files', (request, state) => {
      const names = (request.body as { names?: string[] })?.names ?? [];
      const removed = new Set(names);
      state.authFiles = state.authFiles.filter((entry) => !removed.has(entry.file.name));
      currentQuotas = [
        quota('idx-a', [quotaWindow('five_hour', 75, 3)], { name: 'cred-a.json' }),
      ];
      return { status: 'ok', deleted: names.length, files: names };
    });

    const router = createMemoryRouter([{ path: '*', element: <OAuthManagementPage /> }], { initialEntries: ['/oauth-management'] });
    const view = renderWithOmc(<RouterProvider router={router} />);
    try {
      await screen.findByText('Seat A');
      await waitFor(() => {
        const quotaState = view.client.getQueryState(['management-quota']);
        expect(quotaState?.status).toBe('success');
        expect(quotaState?.fetchStatus).toBe('idle');
      });
      const initialQuotaUpdatedAt = view.client.getQueryState(['management-quota'])?.dataUpdatedAt ?? 0;
      expect(screen.queryByText(/Duplicate auth indexes:/i)).toBeNull();

      // Hold the post-delete quota refetch so GET /management/auth-files returns first while
      // the page still holds the pre-delete quota snapshot containing idx-b and idx-c.
      const heldQuota = api.hold('GET', '/management/quota');

      fireEvent.click(screen.getByTestId('oauth-select-mode'));
      fireEvent.click(screen.getByRole('checkbox', { name: 'Select cred-b.json' }));
      fireEvent.click(screen.getByRole('checkbox', { name: 'Select cred-c.json' }));
      fireEvent.click(within(screen.getByRole('region', { name: '2 selected' })).getByRole('button', { name: 'Delete' }));
      fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Delete' }));

      expect(await screen.findByText('Deleted 2 auth files')).toBeTruthy();
      await waitFor(() => {
        expect(screen.queryByText('Seat B')).toBeNull();
        expect(screen.queryByText('Seat C')).toBeNull();
      });
      await heldQuota.arrived;

      expect(screen.getByText('Seat A')).toBeTruthy();
      expect(screen.queryByText(/Duplicate auth indexes:/i)).toBeNull();

      heldQuota.release();
      await waitFor(() => {
        const quotaState = view.client.getQueryState(['management-quota']);
        expect(quotaState?.status).toBe('success');
        expect(quotaState?.fetchStatus).toBe('idle');
        expect(quotaState?.dataUpdatedAt).toBeGreaterThan(initialQuotaUpdatedAt);
      });
      expect(await screen.findByText('75%')).toBeTruthy();
      expect(screen.queryByText(/Duplicate auth indexes:/i)).toBeNull();
    } finally {
      view.unmount();
    }
  });

  it('keeps independent file diagnostics visible during refresh and reports persistent quota-only anomalies once settled', async () => {
    const initialFiles = [
      file('dup.json', { auth_index: 'idx-d1', display_name: 'Dup One' }),
      file('dup.json', { auth_index: 'idx-d2', display_name: 'Dup Two' }),
      file('cred-b.json', { auth_index: 'idx-b', display_name: 'Seat B' }),
      file('cred-c.json', { auth_index: 'idx-c', display_name: 'Seat C' }),
    ];
    const initialQuotas: QuotaItem[] = [
      quota('idx-d1', [quotaWindow('five_hour', 90, 3)], { name: 'dup.json' }),
      quota('idx-d2', [quotaWindow('five_hour', 85, 3)], { name: 'dup.json' }),
      quota('idx-b', [quotaWindow('five_hour', 80, 3)], { name: 'cred-b.json' }),
      quota('idx-c', [quotaWindow('five_hour', 70, 3)], { name: 'cred-c.json' }),
    ];
    let currentQuotas = initialQuotas;
    const api = installOmcApi({ authFiles: initialFiles.map((entry) => ({ file: entry, fields: {} })) });
    api.on('GET', '/management/quota', () => ({ quotas: currentQuotas }));
    api.on('DELETE', '/management/auth-files', (request, state) => {
      const names = (request.body as { names?: string[] })?.names ?? [];
      const removed = new Set(names);
      state.authFiles = state.authFiles.filter((entry) => !removed.has(entry.file.name));
      currentQuotas = [
        quota('idx-d1', [quotaWindow('five_hour', 90, 3)], { name: 'dup.json' }),
        quota('idx-d2', [quotaWindow('five_hour', 85, 3)], { name: 'dup.json' }),
        quota('idx-orphan', [quotaWindow('five_hour', 60, 3)], { name: 'orphan.json' }),
      ];
      return { status: 'ok', deleted: names.length, files: names };
    });

    const router = createMemoryRouter([{ path: '*', element: <OAuthManagementPage /> }], { initialEntries: ['/oauth-management'] });
    const view = renderWithOmc(<RouterProvider router={router} />);
    try {
      expect(await screen.findByText('Duplicate auth indexes: 0; duplicate filenames: 1; missing auth indexes: 0; quota-only observations: 0.')).toBeTruthy();
      await waitFor(() => {
        const quotaState = view.client.getQueryState(['management-quota']);
        expect(quotaState?.status).toBe('success');
        expect(quotaState?.fetchStatus).toBe('idle');
      });

      const heldQuota = api.hold('GET', '/management/quota');

      fireEvent.click(screen.getByTestId('oauth-select-mode'));
      fireEvent.click(screen.getByRole('checkbox', { name: 'Select cred-b.json' }));
      fireEvent.click(screen.getByRole('checkbox', { name: 'Select cred-c.json' }));
      fireEvent.click(within(screen.getByRole('region', { name: '2 selected' })).getByRole('button', { name: 'Delete' }));
      fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Delete' }));

      await waitFor(() => {
        expect(screen.queryByText('Seat B')).toBeNull();
        expect(screen.queryByText('Seat C')).toBeNull();
      });
      await heldQuota.arrived;

      // Duplicate filename diagnostic remains visible without misreporting deleted credentials as quota-only.
      expect(screen.getByText('Duplicate auth indexes: 0; duplicate filenames: 1; missing auth indexes: 0; quota-only observations: 0.')).toBeTruthy();

      // Once the quota refresh completes, the genuine persistent orphan surfaces.
      heldQuota.release();
      expect(await screen.findByText('Duplicate auth indexes: 0; duplicate filenames: 1; missing auth indexes: 0; quota-only observations: 1.')).toBeTruthy();
    } finally {
      view.unmount();
    }
  });

  it('does not misreport stale quotas as quota-only anomalies when a post-delete quota refresh fails', async () => {
    const initialFiles = [
      file('cred-a.json', { auth_index: 'idx-a', display_name: 'Seat A' }),
      file('cred-b.json', { auth_index: 'idx-b', display_name: 'Seat B' }),
    ];
    const initialQuotas: QuotaItem[] = [
      quota('idx-a', [quotaWindow('five_hour', 90, 3)], { name: 'cred-a.json' }),
      quota('idx-b', [quotaWindow('five_hour', 80, 3)], { name: 'cred-b.json' }),
    ];
    const api = installOmcApi({ authFiles: initialFiles.map((entry) => ({ file: entry, fields: {} })) });
    api.on('GET', '/management/quota', () => ({ quotas: initialQuotas }));
    api.on('DELETE', '/management/auth-files', (request, state) => {
      const names = (request.body as { names?: string[] })?.names ?? [];
      const removed = new Set(names);
      state.authFiles = state.authFiles.filter((entry) => !removed.has(entry.file.name));
      return { status: 'ok', deleted: names.length, files: names };
    });

    const router = createMemoryRouter([{ path: '*', element: <OAuthManagementPage /> }], { initialEntries: ['/oauth-management'] });
    const view = renderWithOmc(<RouterProvider router={router} />);
    try {
      await screen.findByText('Seat A');
      await waitFor(() => {
        const quotaState = view.client.getQueryState(['management-quota']);
        expect(quotaState?.status).toBe('success');
        expect(quotaState?.fetchStatus).toBe('idle');
      });

      const heldQuota = api.hold('GET', '/management/quota');

      fireEvent.click(screen.getByTestId('oauth-select-mode'));
      fireEvent.click(screen.getByRole('checkbox', { name: 'Select cred-b.json' }));
      fireEvent.click(within(screen.getByRole('region', { name: '1 selected' })).getByRole('button', { name: 'Delete' }));
      fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Delete' }));

      await waitFor(() => expect(screen.queryByText('Seat B')).toBeNull());
      await heldQuota.arrived;
      heldQuota.release(json({ error: 'quota upstream unavailable' }, 502));

      expect(await screen.findByText('Quota read failed; credential management remains available')).toBeTruthy();
      expect(screen.queryByText(/Duplicate auth indexes:/i)).toBeNull();
    } finally {
      view.unmount();
    }
  });

  it('keeps an established quota-only warning mounted while a background refetch is in flight', async () => {
    const initialFiles = [
      file('cred-a.json', { auth_index: 'idx-a', display_name: 'Seat A' }),
    ];
    let currentQuotas: QuotaItem[] = [
      quota('idx-a', [quotaWindow('five_hour', 90, 3)], { name: 'cred-a.json' }),
      quota('idx-orphan', [quotaWindow('five_hour', 60, 3)], { name: 'orphan.json' }),
    ];
    const api = installOmcApi({ authFiles: initialFiles.map((entry) => ({ file: entry, fields: {} })) });
    api.on('GET', '/management/quota', () => ({ quotas: currentQuotas }));

    const router = createMemoryRouter([{ path: '*', element: <OAuthManagementPage /> }], { initialEntries: ['/oauth-management'] });
    const view = renderWithOmc(<RouterProvider router={router} />);
    try {
      expect(await screen.findByText('Duplicate auth indexes: 0; duplicate filenames: 0; missing auth indexes: 0; quota-only observations: 1.')).toBeTruthy();

      const heldFiles = api.hold('GET', '/management/auth-files');
      const heldQuota = api.hold('GET', '/management/quota');

      void view.client.refetchQueries({ queryKey: ['management-auth-files'] });
      void view.client.refetchQueries({ queryKey: ['management-quota'] });
      await Promise.all([heldFiles.arrived, heldQuota.arrived]);

      // Established warning stays mounted while background polling refetches both queries.
      expect(screen.getByText('Duplicate auth indexes: 0; duplicate filenames: 0; missing auth indexes: 0; quota-only observations: 1.')).toBeTruthy();

      currentQuotas = [
        quota('idx-a', [quotaWindow('five_hour', 85, 3)], { name: 'cred-a.json' }),
      ];
      heldFiles.release();
      heldQuota.release();

      expect(await screen.findByText('85%')).toBeTruthy();
      await waitFor(() => expect(screen.queryByText(/Duplicate auth indexes:/i)).toBeNull());
    } finally {
      view.unmount();
    }
  });
});

describe('provider navigation', () => {
  it('clears provider search when the provider list is closed and reopened', async () => {
    const summaries = Array.from({ length: 8 }, (_, index) => ({ provider: `provider-${index}`, total: 1, attention: 0, disabled: 0, warmupAttention: 0 }));
    renderWithOmc(<ProviderStrip summaries={summaries} total={8} attention={0} active="all" onChange={vi.fn()} onConnect={vi.fn()}
      reorder={{ isEnabled: true, onMove: vi.fn(), onStep: vi.fn() }} />);
    fireEvent.click(screen.getByTestId('oauth-provider-switcher'));
    const search = await screen.findByRole('textbox', { name: 'Find a provider' });
    fireEvent.change(search, { target: { value: 'provider-1' } });
    expect(within(screen.getByRole('dialog')).queryByText('All accounts')).toBeNull();
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Close' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    fireEvent.click(screen.getByTestId('oauth-provider-switcher'));
    expect((await screen.findByRole('textbox', { name: 'Find a provider' }) as HTMLInputElement).value).toBe('');
    expect(within(screen.getByRole('dialog')).getByText('All accounts')).toBeTruthy();
  });
});

describe('provider sections across pages', () => {
  it('moves a provider section above the one before it and saves the arrangement', async () => {
    const files = [
      file('codex-main', { type: 'codex', provider: 'codex' }),
      file('claude-main', { type: 'claude', provider: 'claude' }),
    ];
    const api = installOmcApi({ authFiles: files.map(entry => ({ file: entry, fields: {} })) });
    api.on('GET', '/management/quota', () => ({ quotas: [] }));
    const router = createMemoryRouter([{ path: '*', element: <OAuthManagementPage /> }], { initialEntries: ['/oauth-management'] });
    const view = renderWithOmc(<RouterProvider router={router} />);
    const drawnProviders = () => screen.getAllByTestId('oauth-credential-section').map(section => section.getAttribute('data-provider'));
    const sectionWrites = () => api.preferenceWrites().filter(write => write.key === 'omc_oauth_section_order');
    try {
      // The console's own order leads until the operator arranges the sections: Claude is pinned first.
      await waitFor(() => expect(drawnProviders()).toEqual(['claude', 'codex']));
      // The provider list behind the tabs is the arrangement: its grip steps a provider by keyboard.
      fireEvent.click(screen.getByTestId('oauth-provider-switcher'));
      const dialog = await screen.findByRole('dialog');
      fireEvent.keyDown(within(dialog).getByRole('button', { name: 'Drag to reorder: Codex' }), { key: 'ArrowUp', code: 'ArrowUp', keyCode: 38 });
      await waitFor(() => expect(sectionWrites()).toEqual([{ key: 'omc_oauth_section_order', value: { sections: ['codex', 'claude'] } }]));
      expect(drawnProviders()).toEqual(['codex', 'claude']);
      fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }));
      await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
      // The list's own groups carry the same arrangement: a group's band grip steps it past the next group.
      const codexSection = screen.getAllByTestId('oauth-credential-section')[0];
      // A pointer picks the group up by its band; the grip is its keyboard handle.
      expect(codexSection.querySelector('header')?.hasAttribute('data-draggable')).toBe(true);
      fireEvent.keyDown(within(codexSection).getByRole('button', { name: 'Drag to reorder: Codex' }), { key: 'ArrowDown', code: 'ArrowDown', keyCode: 40 });
      await waitFor(() => expect(sectionWrites().at(-1)).toEqual({ key: 'omc_oauth_section_order', value: { sections: ['claude', 'codex'] } }));
      expect(drawnProviders()).toEqual(['claude', 'codex']);
    } finally {
      view.unmount();
    }
  });

  it('restores the remembered provider tab, honors deep links, and falls back to all when unavailable', async () => {
    const files = [
      file('codex-main', { type: 'codex', provider: 'codex' }),
      file('claude-main', { type: 'claude', provider: 'claude' }),
    ];
    const api = installOmcApi({ authFiles: files.map(entry => ({ file: entry, fields: {} })) });
    api.on('GET', '/management/quota', () => ({ quotas: [] }));
    const drawnProviders = () => screen.getAllByTestId('oauth-credential-section').map(section => section.getAttribute('data-provider'));
    const readOAuthLocal = () => {
      const raw = window.localStorage.getItem('omc:pref:oauth_management_view_v1');
      return raw ? JSON.parse(raw) : undefined;
    };
    const viewWrites = () => api.preferenceWrites().filter(write => write.key === 'oauth_management_view_v1');

    // Selecting Codex saves locally and a fresh bare visit restores Codex without server writes.
    const first = renderWithOmc(
      <RouterProvider router={createMemoryRouter([{ path: '*', element: <OAuthManagementPage /> }], { initialEntries: ['/oauth-management'] })} />,
    );
    try {
      await waitFor(() => expect(drawnProviders()).toEqual(['claude', 'codex']));
      fireEvent.click(screen.getByTestId('oauth-provider-codex'));
      await waitFor(() => expect(drawnProviders()).toEqual(['codex']));
      expect(readOAuthLocal()).toMatchObject({ provider: 'codex' });
      expect(viewWrites()).toHaveLength(0);
    } finally {
      first.unmount();
    }

    const restored = renderWithOmc(
      <RouterProvider router={createMemoryRouter([{ path: '*', element: <OAuthManagementPage /> }], { initialEntries: ['/oauth-management'] })} />,
    );
    try {
      await waitFor(() => expect(drawnProviders()).toEqual(['codex']));
      expect(screen.getByTestId('oauth-provider-codex').getAttribute('aria-current')).toBe('true');
      expect(viewWrites()).toHaveLength(0);
    } finally {
      restored.unmount();
    }

    // A deep link overrides the restored provider without overwriting the saved preference.
    const deepLink = renderWithOmc(
      <RouterProvider router={createMemoryRouter([{ path: '*', element: <OAuthManagementPage /> }], { initialEntries: ['/oauth-management?provider=claude'] })} />,
    );
    try {
      await waitFor(() => expect(drawnProviders()).toEqual(['claude']));
      expect(screen.getByTestId('oauth-provider-claude').getAttribute('aria-current')).toBe('true');
      expect(readOAuthLocal()).toMatchObject({ provider: 'codex' });
    } finally {
      deepLink.unmount();
    }

    // An unavailable saved provider falls back to "All accounts" without overwriting local preferences.
    window.localStorage.setItem('omc:pref:oauth_management_view_v1', JSON.stringify({ provider: 'xai', pageSize: 12, layout: 'list', status: 'all', quota: 'all', sort: 'custom' }));
    const fallback = renderWithOmc(
      <RouterProvider router={createMemoryRouter([{ path: '*', element: <OAuthManagementPage /> }], { initialEntries: ['/oauth-management'] })} />,
    );
    try {
      await waitFor(() => expect(drawnProviders()).toEqual(['claude', 'codex']));
      expect(screen.getByTestId('oauth-provider-all').getAttribute('aria-current')).toBe('true');
      expect(readOAuthLocal()).toMatchObject({ provider: 'xai' });
      // Clicking "All accounts" explicitly persists "all" locally.
      fireEvent.click(screen.getByTestId('oauth-provider-all'));
      await waitFor(() => expect(readOAuthLocal()).toMatchObject({ provider: 'all' }));
      expect(viewWrites()).toHaveLength(0);
    } finally {
      fallback.unmount();
    }
  });

  it('keeps provider selection immediately usable even while server preferences are pending or unavailable', async () => {
    const files = [
      file('codex-main', { type: 'codex', provider: 'codex' }),
      file('claude-main', { type: 'claude', provider: 'claude' }),
    ];
    const api = installOmcApi({ authFiles: files.map(entry => ({ file: entry, fields: {} })) });
    api.on('GET', '/management/quota', () => ({ quotas: [] }));
    const prefsRead = api.hold('GET', '/preferences');
    const view = renderWithOmc(
      <RouterProvider router={createMemoryRouter([{ path: '*', element: <OAuthManagementPage /> }], { initialEntries: ['/oauth-management'] })} />,
    );
    const drawnProviders = () => screen.getAllByTestId('oauth-credential-section').map(section => section.getAttribute('data-provider'));
    try {
      await waitFor(() => expect(drawnProviders()).toEqual(['claude', 'codex']));
      const codexTab = screen.getByTestId('oauth-provider-codex') as HTMLButtonElement;
      expect(codexTab.disabled).toBe(false);
      expect((screen.getByTestId('oauth-provider-all') as HTMLButtonElement).disabled).toBe(false);
      // Switching works synchronously on frame 0 without waiting for `/preferences`.
      fireEvent.click(codexTab);
      await waitFor(() => expect(drawnProviders()).toEqual(['codex']));
      await act(async () => { prefsRead.release(json({ error: 'read_unavailable' }, 503)); });
      expect(api.preferenceWrites().filter(write => write.key === 'oauth_management_view_v1')).toHaveLength(0);
      expect(JSON.parse(window.localStorage.getItem('omc:pref:oauth_management_view_v1')!)).toMatchObject({ provider: 'codex' });
    } finally {
      view.unmount();
    }
  });

  it('sorts a provider by quota across pages and exposes SIWC and reset credit badges', async () => {
    const files = Array.from({ length: 13 }, (_, index) => file(`account-${String(index + 1).padStart(2, '0')}`,
      index === 12 ? { siwc_bound: true, siwc_status: 'valid', use_siwc: true } : {}));
    const quotas = files.map((entry, index) => quota(entry.auth_index!, [quotaWindow('weekly', index === 12 ? 1 : 80 - index, 100)],
      index === 12 ? { reset_credits: { available_count: 2, applicable_available_count: 2 } } : {}));
    const api = installOmcApi({ authFiles: files.map(entry => ({ file: entry, fields: {} })) });
    api.on('GET', '/management/quota', () => ({ quotas }));
    const router = createMemoryRouter([{ path: '*', element: <OAuthManagementPage /> }], { initialEntries: ['/oauth-management?page_size=12'] });
    const view = renderWithOmc(<RouterProvider router={router} />);
    const visibleIdentities = () => screen.getAllByTestId('oauth-credential-record').map(row => row.getAttribute('data-auth-index'));
    try {
      await waitFor(() => expect(visibleIdentities()).toHaveLength(12));
      fireEvent.click(await screen.findByRole('button', { name: /^Sort: / }));
      fireEvent.click(await screen.findByText('Least quota left'));
      await waitFor(() => expect(visibleIdentities()[0]).toBe('account-13'));
      const firstRow = screen.getAllByTestId('oauth-credential-record')[0];
      expect(within(firstRow).getByRole('button', { name: /^SIWC / }).getAttribute('data-siwc-badge')).toBe('active');
    } finally {
      view.unmount();
    }
  });

  it('keeps the target page and closes cleanly when opening a page-2 credential via ?credential= under DataRouter', async () => {
    const files = Array.from({ length: 13 }, (_, index) => file(`account-${String(index + 1).padStart(2, '0')}`));
    const api = installOmcApi({ authFiles: files.map(entry => ({ file: entry, fields: {} })) });
    api.on('GET', '/management/quota', () => ({ quotas: [] }));
    const router = createMemoryRouter([{ path: '*', element: <OAuthManagementPage /> }], {
      initialEntries: ['/oauth-management?page_size=12&credential=account-13'],
    });
    const view = renderWithOmc(<RouterProvider router={router} />);
    try {
      await waitFor(() => expect(screen.getAllByTestId('oauth-credential-record').length).toBeGreaterThan(0));
      const drawer = await screen.findByRole('dialog', {}, { timeout: 5000 });
      await waitFor(() => {
        const params = new URLSearchParams(router.state.location.search);
        expect(params.has('credential')).toBe(false);
        expect(params.get('page')).toBe('2');
      });
      fireEvent.click(within(drawer).getByRole('button', { name: 'Close' }));
      await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    } finally {
      view.unmount();
    }
  });

  it('dismisses and blocks row capacity dialogs while a page overlay is active', async () => {
    const api = installOmcApi();
    api.on('GET', '/management/quota/acct-1/capacity', () => ({ current: null, previous: null }));
    const windowItem: QuotaWindow = {
      ...quotaWindow('five_hour', 70, 2),
      capacity_unavailable: 'low_usage',
    };
    const owner = { authIndex: 'acct-1', credentialName: 'Primary' };
    let setBlocked!: (blocked: boolean) => void;
    const Host = () => {
      const [blocked, _setBlocked] = React.useState(false);
      setBlocked = _setBlocked;
      return (
        <QuotaCapacityScope isBlocked={blocked}>
          <QuotaCapacityButton owner={owner} window={windowItem}>Usage details</QuotaCapacityButton>
        </QuotaCapacityScope>
      );
    };
    const view = renderWithOmc(<Host />);
    try {
      fireEvent.click(screen.getByRole('button', { name: 'Usage details' }));
      expect(await screen.findByRole('dialog')).toBeTruthy();

      act(() => setBlocked(true));
      await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());

      // Clicking while blocked does not reopen the row dialog.
      fireEvent.click(screen.getByRole('button', { name: 'Usage details' }));
      expect(screen.queryByRole('dialog')).toBeNull();
    } finally {
      view.unmount();
    }
  });
});

describe('quota consumption and window capacity dialog', () => {
  it('switches periods and displays full-window capacity alongside previous-window fallback provenance', async () => {
    const api = installOmcApi();
    const cap = (basis: QuotaWindowCapacity['basis'], requests: number, costDollars: number): QuotaWindowCapacity => ({
      basis, sample_requests: 90, sample_priced_requests: 90,
      requests, tokens: requests * 20_000, cost_nanos: costDollars * 1_000_000_000, cache_rate: 80,
    });
    const fiveHour: QuotaWindow = {
      ...quotaWindow('five_hour', 80, 3), period_hours: 5,
      usage: { from_ms: NOW_MS - 2 * HOUR_MS, to_ms: NOW_MS, requests: 90, priced_requests: 90, tokens: 1_750_000, cache_rate: 78.5, cost_nanos: 10_000_000_000 },
      capacity: cap('current_window', 450, 50),
    };
    const weekly: QuotaWindow = {
      ...quotaWindow('weekly', 100, 100), id: 'seven_day', period_hours: 168,
      capacity: cap('previous_window', 1000, 200),
    };
    api.on('GET', '/management/quota/gemini-seat/capacity', (req) => {
      const active = req.query.get('window') === 'seven_day' ? weekly : fiveHour;
      return {
        window_id: active.id,
        current: active.usage ? { from_ms: active.usage.from_ms, reset_at_ms: active.reset_at_ms, used_percent: 100 - active.remaining_percent!, usage: active.usage } : null,
        previous: null,
        capacity: active.capacity,
      };
    });
    const view = renderWithOmc(<QuotaCapacityDialog open onClose={vi.fn()} owner={{ authIndex: 'gemini-seat', credentialName: 'Gemini Pro' }} window={fiveHour} windows={[fiveHour, weekly]} />);
    try {
      const dialog = await screen.findByRole('dialog');
      const capacityCard = within(dialog).getByRole('region', { name: 'Estimated quota' });
      await waitFor(() => expect(capacityCard.textContent).toContain('$50.00'));
      expect(capacityCard.textContent).toContain('450');
      expect(within(dialog).getByRole('region', { name: 'This window' }).textContent).toContain('$10.00');
      fireEvent.click(within(dialog).getByRole('radio', { name: 'Weekly limit' }));
      await waitFor(() => expect(capacityCard.textContent).toContain('$200.00'));
      expect(capacityCard.textContent).toContain('1,000');
      expect(capacityCard.textContent).toContain('From last window');
    } finally { view.unmount(); }
  });

  it('clears a stale inline capacity when the fresh details report no recorded traffic', async () => {
    const api = installOmcApi();
    api.on('GET', '/management/quota/mixed-seat/capacity', () => ({ window_id: 'five_hour', current: null, previous: null, capacity_unavailable: 'no_traffic' }));
    const windowItem: QuotaWindow = {
      ...quotaWindow('five_hour', 80, 3),
      capacity: { basis: 'current_window', sample_requests: 10, requests: 123, tokens: 12300 },
    };
    const view = renderWithOmc(<QuotaCapacityDialog open onClose={vi.fn()} owner={{ authIndex: 'mixed-seat', credentialName: 'Gemini Pro' }} window={windowItem} />);
    try {
      const dialog = await screen.findByRole('dialog');
      const capacityCard = within(dialog).getByRole('region', { name: 'Estimated quota' });
      await waitFor(() => {
        expect(within(capacityCard).getByText('No requests recorded yet')).toBeTruthy();
        expect(capacityCard.textContent).not.toContain('123');
      });
    } finally { view.unmount(); }
  });

  it('lazy-loads subscription-cycle totals when switching to Subscription cycle and omits the tab on group windows', async () => {
    const api = installOmcApi();
    let subscriptionCalls = 0;
    let failSubscription = false;
    const fiveHour: QuotaWindow = {
      ...quotaWindow('five_hour', 60, 3), period_hours: 5,
      usage: { from_ms: NOW_MS - 2 * HOUR_MS, to_ms: NOW_MS, requests: 40, priced_requests: 40, tokens: 500_000, cost_nanos: 5_000_000_000 },
    };
    const weekly: QuotaWindow = { ...quotaWindow('weekly', 40, 100), id: 'weekly', period_hours: 168 };
    api.on('GET', '/management/quota/codex-sub/capacity', () => ({
      window_id: 'five_hour',
      current: { from_ms: NOW_MS - 2 * HOUR_MS, reset_at_ms: NOW_MS + 3 * HOUR_MS, used_percent: 40, usage: fiveHour.usage },
      previous: null,
    }));
    api.on('GET', '/management/quota/codex-sub/subscription-cycle', () => {
      subscriptionCalls += 1;
      if (failSubscription) throw new Error('subscription cycle unavailable');
      return {
        source: 'live_subscription',
        plan_label: 'Pro 200',
        current: {
          from_ms: NOW_MS - 15 * 24 * HOUR_MS,
          to_ms: NOW_MS + 15 * 24 * HOUR_MS,
          measured_at_ms: NOW_MS,
          elapsed_percent: 50,
          usage: {
            from_ms: NOW_MS - 15 * 24 * HOUR_MS,
            to_ms: NOW_MS,
            requests: 2000,
            priced_requests: 1500,
            tokens: 200_000_000,
            cache_rate: 92.5,
            cost_nanos: 120_000_000_000,
          },
        },
        previous: {
          from_ms: NOW_MS - 45 * 24 * HOUR_MS,
          to_ms: NOW_MS - 15 * 24 * HOUR_MS,
          usage: {
            from_ms: NOW_MS - 45 * 24 * HOUR_MS,
            to_ms: NOW_MS - 15 * 24 * HOUR_MS,
            requests: 3500,
            priced_requests: 3500,
            tokens: 400_000_000,
            cache_rate: 94.0,
            cost_nanos: 260_000_000_000,
          },
        },
        projection: {
          basis: 'pace',
          sample_requests: 2000,
          sample_priced_requests: 1500,
          requests: 4000,
          tokens: 400_000_000,
          cost_nanos: 240_000_000_000,
          cache_rate: 92.5,
        },
      };
    });

    const view = renderWithOmc(
      <QuotaCapacityDialog
        open
        onClose={vi.fn()}
        owner={{ authIndex: 'codex-sub', credentialName: 'sa...6@gmail.com', subscriptionPeriodKey: `${NOW_MS - 15 * 24 * HOUR_MS}:${NOW_MS + 15 * 24 * HOUR_MS}:monthly` }}
        window={fiveHour}
        windows={[fiveHour, weekly]}
      />,
    );
    try {
      const dialog = await screen.findByRole('dialog');
      expect(subscriptionCalls).toBe(0);
      fireEvent.click(within(dialog).getByRole('radio', { name: 'Subscription cycle' }));
      await waitFor(() => expect(subscriptionCalls).toBe(1));
      const lastCard = within(dialog).getByRole('region', { name: 'Last cycle' });
      const thisCard = within(dialog).getByRole('region', { name: 'This cycle' });
      const projectedCard = within(dialog).getByRole('region', { name: 'Projected total' });
      await waitFor(() => expect(thisCard.textContent).toContain('≥ $120.00'));
      expect(thisCard.textContent).toContain('50% elapsed');
      expect(lastCard.textContent).toContain('$260.00');
      expect(lastCard.textContent).toContain('Completed');
      expect(projectedCard.textContent).toContain('≥ $240.00');
      expect(projectedCard.textContent).toContain('4,000');
      expect(dialog.textContent).toContain('Tracks actual subscription-cycle usage');

      // A failed background refresh keeps the cached totals intact and surfaces the error note.
      failSubscription = true;
      await view.client.invalidateQueries({ queryKey: ['quota-subscription-cycle', 'codex-sub'] });
      await waitFor(() => expect(subscriptionCalls).toBe(2));
      await waitFor(() => expect(dialog.textContent).toContain('Could not load usage'));
      expect(thisCard.textContent).toContain('≥ $120.00');
      expect(lastCard.textContent).toContain('$260.00');
      expect(projectedCard.textContent).toContain('≥ $240.00');
    } finally { view.unmount(); }

    // Without verified subscription boundaries (e.g. Claude / Antigravity), the Subscription cycle tab is absent.
    const noSubView = renderWithOmc(
      <QuotaCapacityDialog
        open
        onClose={vi.fn()}
        owner={{ authIndex: 'codex-sub', credentialName: 'Claude Max', subscriptionPeriodKey: null }}
        window={fiveHour}
        windows={[fiveHour, weekly]}
      />,
    );
    try {
      const dialog = await screen.findByRole('dialog');
      expect(within(dialog).queryByRole('radio', { name: 'Subscription cycle' })).toBeNull();
    } finally { noSubView.unmount(); }

    const groupWindow: QuotaWindow = {
      id: 'ag_Gemini_5h',
      label: 'Gemini Models \u00b7 Five Hour Limit',
      scope: 'group',
      kind: 'five_hour',
      remaining_percent: 80,
      reset_at_ms: NOW_MS + 3 * HOUR_MS,
    };
    api.on('GET', '/management/quota/ag-seat/capacity', () => ({ window_id: groupWindow.id, current: null, previous: null }));
    const groupView = renderWithOmc(
      <QuotaCapacityDialog open onClose={vi.fn()} owner={{ authIndex: 'ag-seat', credentialName: 'AG Ultra', subscriptionPeriodKey: null }} window={groupWindow} />,
    );
    try {
      const dialog = await screen.findByRole('dialog');
      expect(within(dialog).queryByRole('radio', { name: 'Subscription cycle' })).toBeNull();
    } finally { groupView.unmount(); }
  });

  it('shows the drawer subscription-cycle trigger only for credentials with verified active billing dates', async () => {
    const api = installOmcApi();
    api.on('GET', '/management/quota/codex-verified/subscription-cycle', () => ({
      source: 'live_subscription',
      plan_label: 'Pro 200',
      current: {
        from_ms: NOW_MS - 10 * 24 * HOUR_MS,
        to_ms: NOW_MS + 20 * 24 * HOUR_MS,
        measured_at_ms: NOW_MS,
        elapsed_percent: 33,
        widened: true,
        usage: { from_ms: NOW_MS - 10 * 24 * HOUR_MS, to_ms: NOW_MS, requests: 120, priced_requests: 120, tokens: 8_000_000, cost_nanos: 18_500_000_000 },
      },
      previous: null,
      projection_unavailable: 'insufficient_elapsed',
    }));
    const verifiedItem = quota('codex-verified', [quotaWindow('five_hour', 100, 5)], {
      plan: {
        plan_type: 'pro',
        plan_label: 'Pro 200',
        tier: 'elite',
        starts_at_ms: NOW_MS - 10 * 24 * HOUR_MS,
        expires_at_ms: NOW_MS + 20 * 24 * HOUR_MS,
        expires_source: 'live_subscription',
      },
    });
    const view = renderWithOmc(
      <CredentialQuotaBody item={verifiedItem} credentialLabel="codex...example" nowMS={NOW_MS} isDemo={false} />,
    );
    try {
      fireEvent.click(screen.getByRole('button', { name: 'Subscription cycle usage' }));
      const dialog = await screen.findByRole('dialog');
      await waitFor(() => expect(within(dialog).getByRole('region', { name: 'This cycle' }).textContent).toContain('$18.50'));
      expect(within(dialog).getByRole('region', { name: 'Last cycle' }).textContent).toContain('No record of the last cycle yet');
      expect(within(dialog).getByRole('region', { name: 'Projected total' }).textContent).toContain('Cycle just started');
      expect(dialog.textContent).toContain('widened to whole intervals');
    } finally { view.unmount(); }

    // Claude / Antigravity without verified subscription start+expiry must not show the trigger.
    const antigravityItem = quota('ag-1', [{
      id: 'ag_Gemini_5h',
      label: 'Gemini Models \u00b7 Five Hour Limit',
      scope: 'group',
      kind: 'five_hour',
      remaining_percent: 80,
      reset_at_ms: NOW_MS + 3 * HOUR_MS,
    }], {
      provider: 'antigravity',
      type: 'antigravity',
      plan: { plan_type: 'ultra', plan_label: 'Ultra', tier: 'elite' },
    });
    const agView = renderWithOmc(
      <CredentialQuotaBody item={antigravityItem} credentialLabel="ag...example" nowMS={NOW_MS} isDemo={false} />,
    );
    try {
      expect(screen.queryByRole('button', { name: 'Subscription cycle usage' })).toBeNull();
    } finally { agView.unmount(); }
  });

  it('refreshes an open subscription-cycle dialog when the verified billing period rolls over while preserving same-period cache reuse', async () => {
    const api = installOmcApi();
    const DAY_MS = 24 * HOUR_MS;
    const period1Start = NOW_MS - 30 * DAY_MS;
    const period1End = NOW_MS + 1_000;
    const period2Start = period1End;
    const period2End = period2Start + 30 * DAY_MS;
    const period3Start = period2End;
    const period3End = period3Start + 30 * DAY_MS;

    const fiveHour: QuotaWindow = { ...quotaWindow('five_hour', 100, 5), period_hours: 5, capacity_unavailable: 'low_usage' };
    const weekly: QuotaWindow = { ...quotaWindow('weekly', 80, 100), period_hours: 168, capacity_unavailable: 'low_usage' };
    const subscriptionReads = () => api.requests.filter((req) => req.path === '/management/quota/codex-rollover/subscription-cycle').length;

    const makeSubscriptionPayload = (fromMS: number, toMS: number, measuredAtMS: number, costNanos: number, previousCostNanos?: number) => ({
      source: 'live_subscription' as const,
      plan_label: 'Pro 200',
      current: {
        from_ms: fromMS,
        to_ms: toMS,
        measured_at_ms: measuredAtMS,
        elapsed_percent: 5,
        usage: { from_ms: fromMS, to_ms: measuredAtMS, requests: 20, priced_requests: 20, tokens: 1_000_000, cost_nanos: costNanos },
      },
      previous: previousCostNanos == null
        ? null
        : {
          from_ms: fromMS - 30 * DAY_MS,
          to_ms: fromMS,
          usage: { from_ms: fromMS - 30 * DAY_MS, to_ms: fromMS, requests: 120, priced_requests: 120, tokens: 8_000_000, cost_nanos: previousCostNanos },
        },
      projection_unavailable: 'insufficient_elapsed' as const,
    });

    const makeItem = (startsAtMS: number, expiresAtMS: number) => quota('codex-rollover', [fiveHour, weekly], {
      plan: {
        plan_type: 'pro',
        plan_label: 'Pro 200',
        tier: 'elite',
        starts_at_ms: startsAtMS,
        expires_at_ms: expiresAtMS,
        billing_period: 'monthly',
        expires_source: 'live_subscription',
      },
    });

    let activePayload = makeSubscriptionPayload(period1Start, period1End, NOW_MS, 18_500_000_000);
    api.on('GET', '/management/quota/codex-rollover/subscription-cycle', () => activePayload);
    api.on('GET', '/management/quota/codex-rollover/capacity', (req) => ({
      window_id: req.query.get('window') ?? 'five_hour',
      current: null,
      previous: null,
    }));

    let setState!: React.Dispatch<React.SetStateAction<{ item: QuotaItem; nowMS: number }>>;
    const Host = () => {
      const [state, _setState] = React.useState(() => ({
        item: makeItem(period1Start, period1End),
        nowMS: NOW_MS,
      }));
      setState = _setState;
      return <CredentialQuotaBody item={state.item} credentialLabel="codex...rollover" nowMS={state.nowMS} isDemo={false} />;
    };

    const view = renderWithOmc(<Host />);
    try {
      fireEvent.click(screen.getByRole('button', { name: 'Subscription cycle usage' }));
      const dialog = await screen.findByRole('dialog');
      const thisCard = () => within(dialog).getByRole('region', { name: 'This cycle' });
      const lastCard = () => within(dialog).getByRole('region', { name: 'Last cycle' });

      await waitFor(() => expect(thisCard().textContent).toContain('$18.50'));
      expect(subscriptionReads()).toBe(1);

      // Keep the dialog open across rollover and hold the second fetch to verify the loading state
      // clears old totals immediately instead of labeling them as the new current cycle.
      const heldRollover = api.hold('GET', '/management/quota/codex-rollover/subscription-cycle');
      activePayload = makeSubscriptionPayload(period2Start, period2End, period2Start + 1_000, 2_000_000_000, 18_500_000_000);
      act(() => setState({ item: makeItem(period2Start, period2End), nowMS: period2Start + 1_000 }));

      await waitFor(() => expect(subscriptionReads()).toBe(2));
      expect(thisCard().getAttribute('aria-busy')).toBe('true');
      expect(thisCard().textContent).toContain('…');
      expect(thisCard().textContent).not.toContain('$18.50');

      heldRollover.release();
      await waitFor(() => {
        expect(thisCard().getAttribute('aria-busy')).toBeNull();
        expect(thisCard().textContent).toContain('$2.00');
      });
      expect(lastCard().textContent).toContain('$18.50');

      // Clock ticks within the same billing period do not re-fetch.
      act(() => setState((prev) => ({ ...prev, nowMS: period2Start + 16_000 })));
      expect(subscriptionReads()).toBe(2);

      // Switching tabs within the same billing period reuses the cached response.
      fireEvent.click(within(dialog).getByRole('radio', { name: 'Weekly limit' }));
      await waitFor(() => expect(within(dialog).getByRole('region', { name: 'This window' })).toBeTruthy());
      fireEvent.click(within(dialog).getByRole('radio', { name: 'Subscription cycle' }));
      await waitFor(() => expect(thisCard().textContent).toContain('$2.00'));
      expect(subscriptionReads()).toBe(2);

      // Closing and reopening within the same billing period also reuses the cache.
      fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }));
      await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
      fireEvent.click(screen.getByRole('button', { name: 'Subscription cycle usage' }));
      const reopened = await screen.findByRole('dialog');
      await waitFor(() => expect(within(reopened).getByRole('region', { name: 'This cycle' }).textContent).toContain('$2.00'));
      expect(subscriptionReads()).toBe(2);

      // Crossing expiry before the refreshed snapshot arrives hides the stale subscription view
      // without issuing a request, then fetches Period 3 once verified dates land.
      act(() => setState((prev) => ({ ...prev, nowMS: period2End + 1_000 })));
      await waitFor(() => expect(within(reopened).queryByRole('radio', { name: 'Subscription cycle' })).toBeNull());
      expect(subscriptionReads()).toBe(2);

      activePayload = makeSubscriptionPayload(period3Start, period3End, period3Start + 1_000, 500_000_000, 2_000_000_000);
      act(() => setState({ item: makeItem(period3Start, period3End), nowMS: period3Start + 1_000 }));
      await waitFor(() => expect(subscriptionReads()).toBe(3));
      await waitFor(() => expect(within(reopened).getByRole('region', { name: 'This cycle' }).textContent).toContain('$0.50'));
    } finally { view.unmount(); }
  });

  const usage = { from_ms: NOW_MS - HOUR_MS, to_ms: NOW_MS, requests: 30, priced_requests: 30, tokens: 6000, cost_nanos: 3e9 };
  const windows = [
    { ...quotaWindow('five_hour', 70, 4), usage, period_hours: 5 },
    { ...quotaWindow('weekly', 70, 167), usage, period_hours: 168 },
  ];
  const intervals = [5, 10, 15].map((delta_percent, index) => ({
    ...usage, from_percent: [0, 5, 15][index], to_percent: [5, 15, 30][index], delta_percent,
    is_from_cycle_start: index === 0, is_coarse_jump: index === 2,
    per_percent: { requests: 1, tokens: 200 + index, cost_nanos: 100_000_000 },
  }));
  const active: QuotaCycleLedgerEntry = {
    from_ms: usage.from_ms, reset_at_ms: NOW_MS + 4 * HOUR_MS, period_hours: 5, is_current: true,
    used_percent: 30, unused_percent: 70, first_observed_at_ms: usage.from_ms, last_observed_at_ms: NOW_MS,
    sample_count: 4, usage, confidence: 'high', intervals,
    full_value: { requests: 100, tokens: 20_000, cost_nanos: 10e9 }, per_percent: intervals[0].per_percent,
  };
  const previous: QuotaCycleLedgerEntry = {
    ...active, from_ms: active.from_ms - 5 * HOUR_MS, reset_at_ms: active.from_ms, is_current: false,
    intervals: intervals.slice(0, 2), wasted: { requests: 70, tokens: 14_000, cost_nanos: 7e9 },
  };
  const owner = { authIndex: 'seat', credentialName: 'Primary seat' };

  it('closes the three-card capacity dialog before handing the selected window to the ledger', async () => {
    const api = installOmcApi();
    api.on('GET', '/management/quota/seat/capacity', (req) => ({ window_id: req.query.get('window'), current: null, previous: null, cycles: [active] }));
    const handoff = vi.fn();
    renderWithOmc(
      <QuotaCapacityScope isBlocked={false} onOpenLedger={handoff}>
        <QuotaCapacityButton owner={owner} window={windows[0]} windows={windows}>Read capacity</QuotaCapacityButton>
      </QuotaCapacityScope>,
    );
    fireEvent.click(screen.getByRole('button', { name: 'Read capacity' }));
    const dialog = await screen.findByRole('dialog');
    fireEvent.click(within(dialog).getByRole('radio', { name: 'Weekly limit' }));
    expect(within(dialog).getAllByRole('region')).toHaveLength(3);
    expect(within(dialog).queryByText('Cycle history')).toBeNull();
    fireEvent.click(within(dialog).getByRole('button', { name: 'View cycle ledger' }));
    await waitFor(() => expect(handoff).toHaveBeenCalledWith('seat', 'weekly'));
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(handoff).toHaveBeenCalledTimes(1);
  });

  it('selects cycles and windows, reads variable-width bars by keyboard and omits sparse charts without hiding intervals', async () => {
    const api = installOmcApi();
    api.on('GET', '/management/quota/seat/capacity', (req) => ({
      window_id: req.query.get('window'), current: null, previous: null,
      cycles: req.query.get('window') === 'weekly' ? [{ ...active, sample_count: 1, intervals: [] }] : [previous, active],
    }));
    const preferences = api.hold('GET', '/preferences');
    renderWithOmc(
      <TokenDisplayProvider>
        <QuotaLedgerDrawer open onClose={vi.fn()} owner={owner} provider="Codex" windows={windows} />
      </TokenDisplayProvider>,
    );
    const chart = await screen.findByTestId('quota-interval-chart');
    const compactTotal = screen.getByText('6K');
    expect(compactTotal.tabIndex).toBe(0);
    expect(compactTotal.getAttribute('data-tip')).toBe('6,000');
    await act(async () => { preferences.release(json({ preferences: { omc_token_style: 'full' } })); });
    expect((await screen.findByText('6,000')).tabIndex).toBe(-1);
    expect(chart.querySelectorAll('svg rect')).toHaveLength(3);
    const bars = chart.querySelectorAll('svg rect');
    expect(parseFloat(bars[1].getAttribute('width')!)).toBeCloseTo(2 * parseFloat(bars[0].getAttribute('width')!));
    fireEvent.click(within(chart).getByRole('radio', { name: 'Tokens per 1%' }));
    fireEvent.keyDown(within(chart).getByRole('group', { name: 'Tokens per 1%' }), { key: 'End' });
    expect(within(chart).getByText('202')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Percentage intervals (3)' }));
    expect(within(screen.getByRole('table')).getByText('From cycle start')).toBeTruthy();
    expect(within(screen.getByRole('table')).getByText('Large observation gap')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { pressed: false, name: /\$7.00/ }));
    expect(screen.getByText('Completed')).toBeTruthy();
    expect(screen.queryByTestId('quota-interval-chart')).toBeNull();
    expect(screen.queryByRole('table')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Percentage intervals (2)' }));
    expect(within(screen.getByRole('table')).getAllByRole('row')).toHaveLength(3);
    fireEvent.click(screen.getByRole('button', { name: 'Next cycle' }));
    expect(within(screen.getByTestId('quota-interval-chart')).getByRole('group', { name: 'Tokens per 1%' })).toBeTruthy();
    expect(screen.queryByRole('table')).toBeNull();
    expect(screen.getByRole('button', { name: 'Next cycle' }).hasAttribute('disabled')).toBe(true);
    fireEvent.click(screen.getByRole('button', { name: 'Previous cycle' }));
    expect(screen.getByText('Completed')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Back to current cycle' }));
    expect(screen.getByRole('button', { pressed: true, name: /Pending/ })).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Back to current cycle' })).toBeNull();
    fireEvent.click(screen.getByRole('radio', { name: 'Weekly limit' }));
    expect(await screen.findByText('1 observation')).toBeTruthy();
    expect(screen.queryByRole('table')).toBeNull();
  });

  it('keeps the period across model families and distinguishes an unattributed gap from a reset', async () => {
    const api = installOmcApi();
    const modelWindows = windows.map((w) => ({ ...w, scope: 'model' as const, model: 'Sonnet',
      label: `Sonnet ${w.kind === 'weekly' ? 'weekly' : '5-hour'} limit`, id: `sonnet-${w.id}` }));
    const separated = [intervals[0],
      { ...intervals[1], per_percent: undefined, is_unattributed: true, requests: 0, priced_requests: 0, tokens: 0, cost_nanos: 0 },
      { ...intervals[1], per_percent: undefined, is_mid_cycle_reset: true, from_percent: 15, to_percent: 5, delta_percent: 0 },
      intervals[1], intervals[2]];
    api.on('GET', '/management/quota/seat/capacity', (req) => ({
      window_id: req.query.get('window'), current: null, previous: null,
      cycles: [{ ...active, intervals: req.query.get('window') === 'sonnet-weekly' ? separated : [] }],
    }));
    renderWithOmc(<QuotaLedgerDrawer open onClose={vi.fn()} owner={owner} provider="Codex"
      initialWindowId="weekly" windows={[...windows, ...modelWindows]} />);
    await openSelect(screen.getByRole('combobox', { name: 'Quota group' }));
    fireEvent.click(await screen.findByRole('option', { name: 'Sonnet' }));
    const chart = await screen.findByTestId('quota-interval-chart');
    expect(chart.querySelectorAll('svg rect[fill^="url"]')).toHaveLength(1);
    expect(chart.querySelectorAll('svg rect:not([fill])')).toHaveLength(3);
    const plot = within(chart).getByRole('group', { name: 'Value per 1%' });
    fireEvent.keyDown(plot, { key: 'Home' });
    fireEvent.keyDown(plot, { key: 'ArrowRight' });
    expect(within(chart).getByText('No matching requests')).toBeTruthy();
    fireEvent.keyDown(plot, { key: 'ArrowRight' });
    expect(within(chart).getByText('Reset within cycle')).toBeTruthy();
  });

  it('opens from the credential menu and returns from the overview ledger with the unsaved configuration intact', async () => {
    const seat = file('seat.json', { auth_index: 'seat', display_name: 'Primary seat', note: 'Original note' });
    const api = installOmcApi({ authFiles: [{ file: seat, fields: { note: 'Original note' } }] });
    api.on('GET', '/management/quota', () => ({ quotas: [quota('seat', windows, { name: seat.name })] }));
    api.on('GET', '/management/quota/seat/capacity', () => ({ window_id: 'five_hour', current: null, previous: null, cycles: [active] }));
    const router = createMemoryRouter([{ path: '*', element: <OAuthManagementPage /> }], { initialEntries: ['/oauth-management'] });
    renderWithOmc(<RouterProvider router={router} />);
    const menu = async () => fireEvent.click(await screen.findByRole('button', { name: 'More actions: seat.json' }));
    await menu();
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Cycle ledger' }));
    const ledger = await screen.findByTestId('quota-ledger-drawer');
    fireEvent.click(within(ledger).getByRole('button', { name: 'Close' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    await menu();
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Details' }));
    fireEvent.click(await screen.findByRole('tab', { name: 'Configuration' }));
    const note = await screen.findByDisplayValue('Original note');
    fireEvent.change(note, { target: { value: 'Keep this draft' } });
    fireEvent.click(screen.getByRole('tab', { name: 'Overview' }));
    fireEvent.click(await screen.findByRole('button', { name: 'Cycle ledger' }));
    const fromDetails = await screen.findByTestId('quota-ledger-drawer');
    expect(screen.getAllByRole('dialog')).toHaveLength(1);
    fireEvent.click(within(fromDetails).getByRole('button', { name: 'Close' }));
    fireEvent.click(await screen.findByRole('tab', { name: /Configuration/ }));
    expect(await screen.findByDisplayValue('Keep this draft')).toBeTruthy();
    expect(api.writes('/management/auth-files/fields')).toHaveLength(0);
  });

  it('holds pending ledger handoff across callback updates until close and ignores handoffs after route departure', async () => {
    const api = installOmcApi();
    api.on('GET', '/management/quota/seat/capacity', (req) => ({ window_id: req.query.get('window'), current: null, previous: null, cycles: [active] }));

    // 1. Replacing onOpenLedger before close completion must not trigger the unmount fallback early.
    const firstHandoff = vi.fn();
    const nextHandoff = vi.fn();
    let swapHandoff!: (fn: typeof firstHandoff) => void;
    function DialogHarness() {
      const [fn, setFn] = React.useState(() => firstHandoff);
      swapHandoff = (next) => setFn(() => next);
      return <QuotaCapacityDialog open onClose={vi.fn()} onOpenLedger={fn} owner={owner} window={windows[0]} windows={windows} />;
    }
    const dialogView = renderWithOmc(<DialogHarness />);
    const dialog = await screen.findByRole('dialog');
    fireEvent.click(within(dialog).getByRole('button', { name: 'View cycle ledger' }));
    act(() => { swapHandoff(nextHandoff); });
    expect(firstHandoff).not.toHaveBeenCalled();
    expect(nextHandoff).not.toHaveBeenCalled();
    dialogView.unmount();
    expect(firstHandoff).not.toHaveBeenCalled();
    expect(nextHandoff).toHaveBeenCalledWith('seat', 'five_hour');

    // 2. Departing the OAuth route during a capacity->ledger handoff must not leave a stuck overlay on return.
    const seat = file('seat.json', { auth_index: 'seat', display_name: 'Primary seat' });
    const inspectableWindows: QuotaWindow[] = windows.map((w) => ({ ...w, capacity_unavailable: 'low_usage' as const }));
    const routeApi = installOmcApi({ authFiles: [{ file: seat, fields: {} }] });
    routeApi.on('GET', '/management/quota', () => ({ quotas: [quota('seat', inspectableWindows, { name: seat.name })] }));
    routeApi.on('GET', '/management/quota/seat/capacity', () => ({ window_id: 'five_hour', current: null, previous: null, cycles: [active] }));
    const router = createMemoryRouter([{ path: '*', element: <OAuthManagementPage /> }], { initialEntries: ['/oauth-management'] });
    let setRouteActive!: (active: boolean) => void;
    function RouteHarness() {
      const [isActive, setIsActive] = React.useState(true);
      setRouteActive = setIsActive;
      return (
        <RouteCommittedActiveContext.Provider value={isActive}>
          <RouteActivityContext.Provider value={isActive}>
            <RouterProvider router={router} />
          </RouteActivityContext.Provider>
        </RouteCommittedActiveContext.Provider>
      );
    }
    renderWithOmc(<RouteHarness />);
    fireEvent.click(await screen.findByRole('button', { name: 'More actions: seat.json' }));
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Details' }));
    fireEvent.click(await screen.findByRole('button', { name: /5-hour limit/i }));
    const capacityModal = await screen.findByRole('dialog', { name: /5-hour limit/i });
    fireEvent.click(within(capacityModal).getByRole('button', { name: 'View cycle ledger' }));
    act(() => { setRouteActive(false); });
    act(() => { setRouteActive(true); });
    fireEvent.click(await screen.findByRole('button', { name: 'More actions: seat.json' }));
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Details' }));
    expect(await screen.findByRole('tab', { name: 'Overview' })).toBeTruthy();
  });
});

describe('dashboard model panels and heatmap alignment states', () => {
  it('omits the trend legend when models are empty and mounts it once models exist', async () => {
    const api = installOmcApi();
    let modelsPayload = {
      window: { from: NOW_MS - HOUR_MS, to: NOW_MS, bucket_ms: 60_000, minutes: 60 },
      total_tokens: 0,
      models: [] as Array<{
        model: string;
        tokens: number;
        requests: number;
        priced_requests: number;
        cost_usd: number | null;
        series: Array<{ t: number; tokens: number }>;
      }>,
    };
    api.on('GET', '/management/dashboard/models', () => modelsPayload);

    const view = renderWithOmc(
      <MemoryRouter>
        <ThemeProvider>
          <TokenDisplayProvider>
            <CurrencyDisplayProvider>
              <ModelPanelsProvider>
                <ModelTrendPanel query="preset=1h" range={{ preset: '1h' }} enabled />
                <ModelUsagePanel query="preset=1h" range={{ preset: '1h' }} enabled />
              </ModelPanelsProvider>
            </CurrencyDisplayProvider>
          </TokenDisplayProvider>
        </ThemeProvider>
      </MemoryRouter>,
    );

    try {
      await waitFor(() => {
        expect(screen.getAllByText(makeT('en')('dash.models.empty'))).toHaveLength(2);
      });
      expect(screen.queryByTestId('model-trend-legend')).toBeNull();

      modelsPayload = {
        window: { from: NOW_MS - HOUR_MS, to: NOW_MS, bucket_ms: 60_000, minutes: 60 },
        total_tokens: 1200,
        models: [
          {
            model: 'gpt-5',
            tokens: 1200,
            requests: 4,
            priced_requests: 4,
            cost_usd: 0.12,
            series: [
              { t: NOW_MS - 120_000, tokens: 400 },
              { t: NOW_MS - 60_000, tokens: 800 },
            ],
          },
        ],
      };

      const nextView = renderWithOmc(
        <MemoryRouter>
          <ThemeProvider>
            <TokenDisplayProvider>
              <CurrencyDisplayProvider>
                <ModelPanelsProvider>
                  <ModelTrendPanel query="preset=24h" range={{ preset: '24h' }} enabled />
                  <ModelUsagePanel query="preset=24h" range={{ preset: '24h' }} enabled />
                </ModelPanelsProvider>
              </CurrencyDisplayProvider>
            </TokenDisplayProvider>
          </ThemeProvider>
        </MemoryRouter>,
      );

      try {
        const legend = await within(nextView.container).findByTestId('model-trend-legend');
        const toggle = within(legend).getByRole('button', { name: /gpt-5/ });
        expect(toggle.getAttribute('aria-pressed')).toBe('false');
        fireEvent.click(toggle);
        expect(toggle.getAttribute('aria-pressed')).toBe('true');
      } finally {
        nextView.unmount();
      }
    } finally {
      view.unmount();
    }
  });

  it('switches both cards to the client lens from the usage card title and back', async () => {
    const api = installOmcApi();
    const window = { from: NOW_MS - HOUR_MS, to: NOW_MS, bucket_ms: 60_000, minutes: 60 };
    const group = (model: string, extra: Record<string, unknown> = {}) => ({
      model, folded: false, tokens: 1200, requests: 4, priced_requests: 4, cost_usd: 0.12,
      series: [{ t: NOW_MS - 60_000, tokens: 1200 }], ...extra,
    });
    api.on('GET', '/management/dashboard/models', (request) => ({
      window,
      total_tokens: 1200,
      models: [
        request.query.get('group_by') === 'client' ? group('claude-code', { category: 'agent' }) : group('gpt-5'),
        group('', { folded: true }),
      ],
      partial_errors: [],
    }));
    const t = makeT('en');

    const view = renderWithOmc(
      <MemoryRouter>
        <ThemeProvider>
          <TokenDisplayProvider>
            <CurrencyDisplayProvider>
              <ModelPanelsProvider>
                <ModelTrendPanel query="preset=1h" range={{ preset: '1h' }} enabled />
                <ModelUsagePanel query="preset=1h" range={{ preset: '1h' }} enabled />
              </ModelPanelsProvider>
            </CurrencyDisplayProvider>
          </TokenDisplayProvider>
        </ThemeProvider>
      </MemoryRouter>,
    );
    try {
      const legend = await screen.findByTestId('model-trend-legend');
      fireEvent.click(within(legend).getByRole('button', { name: /gpt-5/ }));
      expect(screen.getByRole('radiogroup', { name: t('dash.models.view_toggle_label') })).toBeTruthy();
      expect(view.container.querySelector('.model-usage-card [data-slot="panel-head-extra"]')).toBeNull();

      fireEvent.click(screen.getByRole('tab', { name: t('dash.models.lens_clients') }));
      // The model ranking stays on screen, and clickable, until the client one lands. A choice made
      // in it belongs to the models, even where the client ranking has a group of the same key.
      fireEvent.click(within(screen.getByTestId('model-trend-legend')).getByRole('button', { name: t('dash.models.folded') }));
      const clientEntry = await waitFor(() => within(screen.getByTestId('model-trend-legend')).getByRole('button', { name: /Claude Code/ }));
      expect(clientEntry.getAttribute('aria-pressed')).toBe('false');
      expect(within(screen.getByTestId('model-trend-legend')).getByRole('button', { name: t('dash.clients.folded') }).getAttribute('aria-pressed')).toBe('false');
      expect(screen.queryByRole('radiogroup', { name: t('dash.models.view_toggle_label') })).toBeNull();
      expect(api.requests.some((request) => request.query.get('group_by') === 'client')).toBe(true);

      fireEvent.click(screen.getByRole('tab', { name: t('dash.models.lens_models') }));
      await waitFor(() => expect(screen.getAllByText('gpt-5').length).toBeGreaterThan(0));
      expect(screen.getByRole('radiogroup', { name: t('dash.models.view_toggle_label') })).toBeTruthy();
    } finally {
      view.unmount();
    }
  });

  it('speaks for the chosen lens when its read fails with no ranking held', async () => {
    const api = installOmcApi();
    api.on('GET', '/management/dashboard/models', () => {
      throw new Error('models unavailable');
    });
    const t = makeT('en');

    const view = renderWithOmc(
      <MemoryRouter>
        <ThemeProvider>
          <TokenDisplayProvider>
            <CurrencyDisplayProvider>
              <ModelPanelsProvider>
                <ModelUsagePanel query="preset=1h" range={{ preset: '1h' }} enabled />
              </ModelPanelsProvider>
            </CurrencyDisplayProvider>
          </TokenDisplayProvider>
        </ThemeProvider>
      </MemoryRouter>,
    );
    try {
      await within(view.container).findByText(t('dash.models.error'));
      fireEvent.click(screen.getByRole('tab', { name: t('dash.models.lens_clients') }));
      await within(view.container).findByText(t('dash.clients.error'));
    } finally {
      view.unmount();
    }
  });

  it('keeps the heatmap header wrapper mounted when the first heatmap read fails', async () => {
    const api = installOmcApi();
    api.on('GET', '/management/dashboard/token-heatmap', () => {
      throw new Error('heatmap unavailable');
    });

    const view = renderWithOmc(
      <MemoryRouter>
        <ThemeProvider>
          <TokenDisplayProvider>
            <TokenHeatmap />
          </TokenDisplayProvider>
        </ThemeProvider>
      </MemoryRouter>,
    );

    try {
      await within(view.container).findByText(makeT('en')('dash.heatmap.error'));
      expect(view.container.querySelector('.heatmap-inner > .heatmap-head')).not.toBeNull();
    } finally {
      view.unmount();
    }
  });

  it('switches TokenHeatmap between Grid and lazy 3D isometric views, persists omc_heatmap_view, and supports keyboard drill-down', async () => {
    const api = installOmcApi();
    const baseMs = Date.parse('2026-11-23T00:00:00Z');
    api.on('GET', '/management/dashboard/token-heatmap', () => ({
      timezone: 'UTC',
      first_stored_ms: baseMs,
      as_of_ms: baseMs + 2 * 86_400_000,
      days: [
        {
          day: '2026-11-23',
          from_ms: baseMs,
          to_ms: baseMs + 86_400_000 - 1,
          tokens: 0,
          requests: 0,
          failures: 0,
          input: 0,
          output: 0,
          reasoning: 0,
          cache_read: 0,
          cache_creation: 0,
        },
        {
          day: '2026-11-24',
          from_ms: baseMs + 86_400_000,
          to_ms: baseMs + 2 * 86_400_000 - 1,
          tokens: 150_000,
          requests: 12,
          failures: 0,
          input: 100_000,
          output: 50_000,
          reasoning: 0,
          cache_read: 0,
          cache_creation: 0,
        },
      ],
    }));

    const noop = () => undefined;
    const gradient = { addColorStop: noop };
    const fakeContext = new Proxy({}, {
      get: (_target, key) => {
        if (key === 'createLinearGradient') return () => gradient;
        if (key === 'measureText') return () => ({ width: 24 });
        return noop;
      },
      set: () => true,
    }) as unknown as CanvasRenderingContext2D;
    const originalPath2D = (globalThis as { Path2D?: unknown }).Path2D;
    (globalThis as { Path2D?: unknown }).Path2D = class { moveTo() {} lineTo() {} quadraticCurveTo() {} closePath() {} };
    const contextSpy = vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(fakeContext as never);
    const rectSpy = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      const isStage = this.dataset.testid === 'heatmap-3d-stage' || this.classList.contains('heatmap-3d-canvas');
      const isLegend = this.classList.contains('heatmap-legend-3d') || this.classList.contains('heatmap-legend-swatch');
      const width = isStage ? 580 : isLegend ? 12 : 0;
      const height = isStage ? 180 : isLegend ? 12 : 0;
      return { x: 0, y: 0, left: 0, top: 0, right: width, bottom: height, width, height, toJSON: () => ({}) } as DOMRect;
    });
    setReducedMotionPreference('on');

    const t = makeT('en');
    const view = renderWithOmc(
      <MemoryRouter>
        <ThemeProvider>
          <TokenDisplayProvider>
            <TokenHeatmap />
          </TokenDisplayProvider>
        </ThemeProvider>
      </MemoryRouter>,
    );

    try {
      // Defaults to 2D Grid with rounded-square legend swatches and zero 3D canvas mounted.
      await within(view.container).findByRole('grid');
      expect(view.container.querySelector('[data-testid="heatmap-3d-stage"]')).toBeNull();
      expect(view.container.querySelector('.heatmap-legend')).not.toBeNull();

      // Switch to 3D via the header Segmented control: persists preference, swaps DOM grid for canvas,
      // keeps rounded-square legend swatches matching the prisms, and surfaces the quiet drag hint.
      const radio3d = within(view.container).getByRole('radio', { name: t('dash.heatmap.view_3d') });
      fireEvent.click(radio3d);

      const stage = await within(view.container).findByTestId('heatmap-3d-stage');
      expect(within(view.container).queryByRole('grid')).toBeNull();
      expect(view.container.querySelector('.heatmap-legend')).not.toBeNull();
      expect(within(view.container).getByText(t('dash.heatmap.hint_3d', { key: 'Ctrl' }))).toBeTruthy();
      expect(within(view.container).getByRole('button', { name: t('dash.heatmap.zoom_in') })).toBeTruthy();
      expect(within(view.container).getByRole('button', { name: t('dash.heatmap.zoom_out') })).toBeTruthy();

      const canvas = within(stage).getByRole('img', { name: t('dash.heatmap.canvas_label') });
      // First Home press lands directly on the oldest day; End jumps to the newest measured day,
      // Enter pins it with the real Router drill-down link, and Escape dismisses cleanly.
      fireEvent.keyDown(canvas, { key: 'Home' });
      expect(await screen.findByText(t('dash.heatmap.tip_no_requests'))).toBeTruthy();

      fireEvent.keyDown(canvas, { key: 'End' });
      expect(await screen.findByText('150K')).toBeTruthy();
      expect(screen.queryByRole('link', { name: t('dash.heatmap.open_requests') })).toBeNull();

      fireEvent.keyDown(canvas, { key: 'Enter' });
      const drillLink = await screen.findByRole('link', { name: t('dash.heatmap.open_requests') });
      expect(drillLink.getAttribute('href')).toContain('/usage/events?');

      fireEvent.keyDown(canvas, { key: 'Escape' });
      expect(screen.queryByRole('link', { name: t('dash.heatmap.open_requests') })).toBeNull();

      // Shift + ArrowRight rotates the 3D angle and surfaces Reset; 0 resets the angle back.
      fireEvent.keyDown(canvas, { key: 'ArrowRight', shiftKey: true });
      expect(await within(stage).findByRole('button', { name: t('dash.heatmap.reset_view') })).toBeTruthy();
      fireEvent.keyDown(canvas, { key: '0' });
      await waitFor(() => expect(within(stage).queryByRole('button', { name: t('dash.heatmap.reset_view') })).toBeNull());

      // Heatmap view mode persists directly to browser localStorage without server PUT writes.
      expect(window.localStorage.getItem('omc:pref:omc_heatmap_view')).toBe('"3d"');
      expect(api.requests.some((req) => req.method === 'PUT' && req.path === '/preferences/omc_heatmap_view')).toBe(false);

      // Switching back to Grid unmounts the 3D canvas and restores the 2D grid.
      fireEvent.click(within(view.container).getByRole('radio', { name: t('dash.heatmap.view_grid') }));
      await within(view.container).findByRole('grid');
      expect(view.container.querySelector('[data-testid="heatmap-3d-stage"]')).toBeNull();

      // If the browser cannot allocate a 2D context, switching to 3D keeps Grid usable and explains why.
      contextSpy.mockReturnValue(null as never);
      fireEvent.click(within(view.container).getByRole('radio', { name: t('dash.heatmap.view_3d') }));
      expect(await within(view.container).findByText(t('dash.heatmap.context_3d_error'))).toBeTruthy();
      expect(within(view.container).getByRole('grid')).toBeTruthy();
      expect(view.container.querySelector('[data-testid="heatmap-3d-stage"]')).toBeNull();
    } finally {
      view.unmount();
      setReducedMotionPreference('system');
      rectSpy.mockRestore();
      contextSpy.mockRestore();
      (globalThis as { Path2D?: unknown }).Path2D = originalPath2D;
    }
  });

  it('3D TokenHeatmap leaves a plain wheel to the page, zooms on Ctrl + wheel or the tools, and walks the weeks on a sideways wheel', async () => {
    const api = installOmcApi();
    const baseMs = Date.parse('2025-11-24T00:00:00Z');
    const days = Array.from({ length: 371 }, (_, index) => {
      const from = baseMs + index * 86_400_000;
      const tokens = index % 3 === 0 ? 0 : 20_000 + (index % 11) * 15_000;
      return {
        day: new Date(from).toISOString().slice(0, 10),
        from_ms: from,
        to_ms: from + 86_400_000 - 1,
        tokens,
        requests: tokens > 0 ? 4 : 0,
        failures: 0,
        input: tokens,
        output: 0,
        reasoning: 0,
        cache_read: 0,
        cache_creation: 0,
      };
    });
    api.on('GET', '/management/dashboard/token-heatmap', () => ({
      timezone: 'UTC',
      first_stored_ms: baseMs,
      as_of_ms: baseMs + 370 * 86_400_000,
      days,
    }));

    // jsdom draws nothing: a no-op 2D context, Path2D and a half-width stage let the engine settle
    // and take input the way a browser would. Reduced motion settles every camera move at once.
    const noop = () => undefined;
    const gradient = { addColorStop: noop };
    const context = new Proxy({}, {
      get: (_target, key) => {
        if (key === 'createLinearGradient') return () => gradient;
        if (key === 'measureText') return () => ({ width: 24 });
        return noop;
      },
      set: () => true,
    }) as unknown as CanvasRenderingContext2D;
    const originalPath2D = (globalThis as { Path2D?: unknown }).Path2D;
    (globalThis as { Path2D?: unknown }).Path2D = class { moveTo() {} lineTo() {} quadraticCurveTo() {} closePath() {} };
    const contextSpy = vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(context as never);
    const rectSpy = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      const isStage = this.dataset.testid === 'heatmap-3d-stage' || this.classList.contains('heatmap-3d-canvas');
      const isLegend = this.classList.contains('heatmap-legend-3d') || this.classList.contains('heatmap-legend-swatch');
      const width = isStage ? 580 : isLegend ? 12 : 0;
      const height = isStage ? 180 : isLegend ? 12 : 0;
      return { x: 0, y: 0, left: 0, top: 0, right: width, bottom: height, width, height, toJSON: () => ({}) } as DOMRect;
    });
    setReducedMotionPreference('on');

    const t = makeT('en');
    const view = renderWithOmc(
      <MemoryRouter>
        <ThemeProvider>
          <TokenDisplayProvider>
            <TokenHeatmap />
          </TokenDisplayProvider>
        </ThemeProvider>
      </MemoryRouter>,
    );

    try {
      await within(view.container).findByRole('grid');
      fireEvent.click(within(view.container).getByRole('radio', { name: t('dash.heatmap.view_3d') }));
      const stage = await within(view.container).findByTestId('heatmap-3d-stage');
      const canvas = within(stage).getByRole('img', { name: t('dash.heatmap.canvas_label') });
      const hint = view.container.querySelector('.heatmap-hint')!;
      const wheel = (init: WheelEventInit) => {
        const event = new WheelEvent('wheel', { bubbles: true, cancelable: true, clientX: 290, clientY: 90, ...init });
        act(() => { canvas.dispatchEvent(event); });
        return event;
      };

      // A plain vertical wheel scrolls the page and lights the hint naming the zoom modifier.
      expect(wheel({ deltaY: 100 }).defaultPrevented).toBe(false);
      expect(hint.hasAttribute('data-cued')).toBe(true);

      // Ctrl + wheel (and a trackpad pinch) zooms in place, held even at a limit so the browser
      // never zooms the console; leaving the newest view offers Reset.
      expect(wheel({ deltaY: -100, ctrlKey: true }).defaultPrevented).toBe(true);
      const reset = await within(stage).findByRole('button', { name: t('dash.heatmap.reset_view') });

      // Zoomed in, a sideways wheel walks the weeks instead of navigating history.
      expect(wheel({ deltaX: 80 }).defaultPrevented).toBe(true);

      // Reset returns to the newest weeks; the tools zoom in steps from the keyboard or pointer.
      fireEvent.click(reset);
      await waitFor(() => expect(within(stage).queryByRole('button', { name: t('dash.heatmap.reset_view') })).toBeNull());
      fireEvent.click(within(stage).getByRole('button', { name: t('dash.heatmap.zoom_in') }));
      expect(await within(stage).findByRole('button', { name: t('dash.heatmap.reset_view') })).toBeTruthy();
      fireEvent.keyDown(canvas, { key: '0' });
      await waitFor(() => expect(within(stage).queryByRole('button', { name: t('dash.heatmap.reset_view') })).toBeNull());
      fireEvent.keyDown(canvas, { key: '+' });
      expect(await within(stage).findByRole('button', { name: t('dash.heatmap.reset_view') })).toBeTruthy();

      // Touch: a finger that sets off vertically is handed to the page (its touchmove is never
      // claimed), a sideways drag is the canvas's, and a second finger is claimed for the pinch.
      fireEvent.pointerDown(canvas, { pointerId: 7, pointerType: 'touch', clientX: 290, clientY: 90 });
      fireEvent.pointerMove(canvas, { pointerId: 7, pointerType: 'touch', clientX: 292, clientY: 40 });
      expect(fireEvent.touchMove(canvas, { touches: [{ clientX: 292, clientY: 30 }] })).toBe(true);
      fireEvent.pointerUp(canvas, { pointerId: 7, pointerType: 'touch', clientX: 292, clientY: 30 });

      fireEvent.pointerDown(canvas, { pointerId: 8, pointerType: 'touch', clientX: 290, clientY: 90 });
      fireEvent.pointerMove(canvas, { pointerId: 8, pointerType: 'touch', clientX: 230, clientY: 92 });
      expect(fireEvent.touchMove(canvas, { touches: [{ clientX: 220, clientY: 92 }] })).toBe(false);
      fireEvent.pointerUp(canvas, { pointerId: 8, pointerType: 'touch', clientX: 220, clientY: 92 });
      expect(fireEvent.touchStart(canvas, { touches: [{ clientX: 250 }, { clientX: 330 }] })).toBe(false);

      // The 3D legend overlays the swatch row only while the 3D view is mounted.
      const legendScale = view.container.querySelector('.heatmap-legend-scale')!;
      expect(legendScale.classList.contains('is-3d')).toBe(true);
      expect(legendScale.querySelector('.heatmap-legend-3d')).not.toBeNull();
      fireEvent.click(within(view.container).getByRole('radio', { name: t('dash.heatmap.view_grid') }));
      await within(view.container).findByRole('grid');
      expect(legendScale.classList.contains('is-3d')).toBe(false);
      expect(legendScale.querySelector('.heatmap-legend-3d')).toBeNull();
    } finally {
      view.unmount();
      setReducedMotionPreference('system');
      rectSpy.mockRestore();
      contextSpy.mockRestore();
      (globalThis as { Path2D?: unknown }).Path2D = originalPath2D;
    }
  });

  it('halts polling, invalidations, and reconnects while Dashboard is parked off-screen and revalidates fresh data on return while keeping visible tail cadence', async () => {
    const prevOnline = onlineManager.isOnline();
    let visibilitySpy: ReturnType<typeof vi.spyOn> | undefined;
    let view: ReturnType<typeof renderWithOmc> | undefined;
    try {
      vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'] });
      const baseNow = Date.parse('2026-11-29T10:00:00Z');
      vi.setSystemTime(baseNow);
      setReducedMotionPreference('on');
      onlineManager.setOnline(true);

      let generation = 1;
      const api = installOmcApi();
      api.on('GET', '/management/auth-files', () => ({ files: [file('ample', { email: 'ample@example.com' })] }));
      api.on('GET', '/management/quota', () => ({ quotas: [quota('ample', [quotaWindow('five_hour', generation === 1 ? 90 : 72, 3)])] }));
      api.on('GET', '/management/dashboard/token-heatmap', () => ({
        timezone: 'UTC',
        first_stored_ms: baseNow - 86_400_000,
        as_of_ms: Date.now(),
        days: [{
          day: '2026-11-29',
          from_ms: baseNow - 3_600_000,
          to_ms: Date.now(),
          tokens: generation === 1 ? 1000 : 5500,
          requests: generation === 1 ? 10 : 13,
          failures: 0,
          input: 0,
          output: 0,
          reasoning: 0,
          cache_read: 0,
          cache_creation: 0,
        }],
      }));
      api.on('GET', '/management/dashboard/providers', () => ({
        window: { preset: '1h', from: baseNow - 3_600_000, to: Date.now(), bucket_ms: 60_000, minutes: 60, complete: true, open_end: true },
        bucket_ms: 60_000,
        providers: [{ id: 'codex', total: generation === 1 ? 10 : 13, success: generation === 1 ? 10 : 13, failure: 0, success_rate: 100 }],
        partial_errors: [],
      }));
      api.on('GET', '/usage/routing', () => ({
        as_of_ms: Date.now(),
        window_ms: 60_000,
        has_more: false,
        records: generation === 1 ? [] : [{
          id: 101,
          timestamp_ms: Date.now() - 5_000,
          latency_ms: 300,
          model: 'gpt-live-return',
          provider: 'codex',
          auth_index: 'ample',
          status: 'success',
          tokens_total: 1500,
        }],
        cooldowns: [],
      }));
      api.on('GET', '/management/dashboard/tail', () => ({
        window: { preset: '1h', from: baseNow - 3_600_000, to: Date.now(), bucket_ms: 60_000, minutes: 60, complete: true, open_end: true },
        requests: { total: generation === 1 ? 10 : 13, success: generation === 1 ? 10 : 13, failed: 0, success_rate: 100, series: [] },
        tokens: { total: generation === 1 ? 1000 : 5500, input: 0, output: 0, reasoning: 0, cached: 0, cache_read: 0, cache_creation: 0, series: [] },
        metrics: { rpm: 1, tpm: 100, cache_rate: 0, cost: 0, cost_source: 'none', cost_note: '', avg_latency_ms: 300, avg_ttft_ms: 50 },
        partial_errors: [],
        live: { as_of_ms: Date.now(), bucket_ms: 60_000, series_start_ms: baseNow - 3_600_000, tail_from_ms: Date.now() - 120_000 },
      }));

      const TailProbe: React.FC<{ isPolling: boolean }> = ({ isPolling }) => {
        const tail = useSwrQuery(dashboardTailSwr, 'preset=1h', {
          enabled: isPolling,
          refetchInterval: livePollInterval(60_000),
          refetchOnWindowFocus: false,
        });
        return <span data-testid="tail-total">{tail.data?.requests.total ?? 0}</span>;
      };

      const overviewStub: Parameters<typeof DashboardProviders>[0]['overview'] = {
        status: 'connected',
        cpa_connected: true,
        counts: { management_keys: 0, provider_keys: 0, credentials: 1, models: 1 },
        traffic: { bucket_minutes: 1, window_minutes: 60, buckets: [], total_success: 10, total_failure: 0, total: 10, success_rate: 100 },
        providers: [],
        credentials: { total: 1, active: 1, disabled: 0, unavailable: 0, by_type: [] },
        partial_errors: [],
      };

      let setGate!: (next: { active: boolean; polling: boolean }) => void;
      const Harness: React.FC = () => {
        const [gate, _setGate] = React.useState({ active: true, polling: true });
        setGate = _setGate;
        return (
          <MemoryRouter>
            <ThemeProvider>
              <TokenDisplayProvider>
                <CurrencyDisplayProvider>
                  <RouteActivityContext.Provider value={gate.active}>
                    <RoutePollingContext.Provider value={gate.polling}>
                      <CredentialQuota />
                      <TokenHeatmap />
                      <DashboardProviders overview={overviewStub} query="preset=1h" range={{ preset: '1h' }} enabled />
                      <RoutingPanel />
                      <TailProbe isPolling={gate.polling} />
                    </RoutePollingContext.Provider>
                  </RouteActivityContext.Provider>
                </CurrencyDisplayProvider>
              </TokenDisplayProvider>
            </ThemeProvider>
          </MemoryRouter>
        );
      };

      const watchedPaths = [
        '/management/auth-files',
        '/management/quota',
        '/management/dashboard/token-heatmap',
        '/management/dashboard/providers',
        '/usage/routing',
        '/management/dashboard/tail',
        '/management/identity-directory',
      ] as const;

      const counts = () => Object.fromEntries(
        watchedPaths.map((p) => [p, api.requests.filter((r) => r.path === p).length]),
      );

      const flushMicrotasks = async () => {
        await vi.advanceTimersByTimeAsync(0);
        for (let i = 0; i < 6; i += 1) {
          await Promise.resolve();
        }
      };

      view = renderWithOmc(<Harness />);
      await act(async () => {
        await flushMicrotasks();
      });
      const initial = counts();
      for (const p of watchedPaths) {
        expect(initial[p], `${p} initial read`).toBeGreaterThanOrEqual(1);
      }
      expect(screen.getByTestId('tail-total').textContent).toBe('10');

      // 1. Visible sliding-window tail cadence follows livePollInterval(60_000) = 5_000ms.
      await act(async () => {
        await vi.advanceTimersByTimeAsync(5_000);
        await vi.advanceTimersByTimeAsync(5_000);
      });
      expect(counts()['/management/dashboard/tail'] - initial['/management/dashboard/tail']).toBe(2);

      // 2. Park Dashboard off-screen for 120s and fire invalidations, focus, and reconnects.
      const beforePark = counts();
      await act(async () => {
        setGate({ active: false, polling: false });
        await flushMicrotasks();
      });

      generation = 2;
      visibilitySpy = vi.spyOn(document, 'visibilityState', 'get');
      await act(async () => {
        await vi.advanceTimersByTimeAsync(75_000);
        await view!.client.invalidateQueries({ queryKey: ['management-auth-files'] });
        await view!.client.invalidateQueries({ queryKey: ['management-quota'] });
        await view!.client.invalidateQueries({ queryKey: ['management-identity-directory'] });
        await view!.client.invalidateQueries({ queryKey: ['dashboard-providers'] });
        await view!.client.invalidateQueries({ queryKey: ['dashboard-token-heatmap'] });
        await view!.client.invalidateQueries({ queryKey: ['usage-routing'] });
        await view!.client.invalidateQueries({ queryKey: ['dashboard-tail'] });
        visibilitySpy!.mockReturnValue('hidden');
        document.dispatchEvent(new Event('visibilitychange'));
        visibilitySpy!.mockReturnValue('visible');
        document.dispatchEvent(new Event('visibilitychange'));
        onlineManager.setOnline(false);
        onlineManager.setOnline(true);
        await vi.advanceTimersByTimeAsync(45_000);
        await flushMicrotasks();
      });

      const afterPark = counts();
      for (const p of watchedPaths) {
        expect(afterPark[p] - beforePark[p], `${p} off-screen leak over 120s`).toBe(0);
      }

      // 3. Return to Dashboard: every endpoint immediately revalidates fresh generation-2 data.
      await act(async () => {
        setGate({ active: true, polling: true });
      });
      await act(async () => {
        await flushMicrotasks();
      });
      const afterReturn = counts();
      for (const p of watchedPaths) {
        expect(afterReturn[p] - afterPark[p], `${p} return revalidation`).toBeGreaterThanOrEqual(1);
      }
      expect(screen.getByTestId('tail-total').textContent).toBe('13');

      // 4. Short 5s park without invalidation preserves 0ms cache (no redundant refetches).
      const beforeShortPark = counts();
      await act(async () => {
        setGate({ active: false, polling: false });
        await flushMicrotasks();
      });
      await act(async () => {
        await vi.advanceTimersByTimeAsync(5_000);
        await flushMicrotasks();
      });
      await act(async () => {
        setGate({ active: true, polling: true });
        await flushMicrotasks();
      });
      const afterShortReturn = counts();
      for (const p of [
        '/management/auth-files',
        '/management/quota',
        '/management/dashboard/token-heatmap',
        '/management/dashboard/providers',
        '/management/identity-directory',
      ] as const) {
        expect(afterShortReturn[p] - beforeShortPark[p], `${p} short-park cache hit`).toBe(0);
      }

      // 5. Visible tail polling cadence remains intact after return (5_000ms interval).
      const tailBeforeResume = counts()['/management/dashboard/tail'];
      await act(async () => {
        await vi.advanceTimersByTimeAsync(5_000);
        await vi.advanceTimersByTimeAsync(5_000);
      });
      expect(counts()['/management/dashboard/tail'] - tailBeforeResume).toBe(2);
    } finally {
      view?.unmount();
      visibilitySpy?.mockRestore();
      setReducedMotionPreference('system');
      onlineManager.setOnline(prevOnline);
      vi.useRealTimers();
    }
  });

  it('tells a spent model group as a notice under a serving state, not as exceeded', async () => {
    const partialItem = quota('ag-student', [
      { id: 'ag_gem_5h', label: 'Gemini Models · 5小时限制 (5-Hour)', kind: 'five_hour', scope: 'group', remaining_percent: 26, reset_at_ms: NOW_MS + 2 * HOUR_MS, reset_accuracy: 'exact' },
      { id: 'ag_claude_5h', label: 'Claude and GPT models · 5小时限制 (5-Hour)', kind: 'five_hour', scope: 'group', remaining_percent: 0, reset_at_ms: NOW_MS + 4 * HOUR_MS, reset_accuracy: 'exact' },
    ], {
      type: 'antigravity',
      provider: 'antigravity',
      status: 'warning',
      exhausted_pools: ['Claude and GPT models'],
      model_cooldowns: [{ is_active: true, model: 'claude-opus-5-5-high', recover_at_ms: NOW_MS + 4 * HOUR_MS }],
    });
    const allSpentItem = quota('ag-spent', [
      { id: 'ag_gem_5h', label: 'Gemini Models · 5小时限制 (5-Hour)', kind: 'five_hour', scope: 'group', remaining_percent: 0, reset_at_ms: NOW_MS + 2 * HOUR_MS, reset_accuracy: 'exact' },
      { id: 'ag_claude_5h', label: 'Claude and GPT models · 5小时限制 (5-Hour)', kind: 'five_hour', scope: 'group', remaining_percent: 0, reset_at_ms: NOW_MS + 4 * HOUR_MS, reset_accuracy: 'exact' },
    ], {
      type: 'antigravity',
      provider: 'antigravity',
      status: 'exhausted',
      quota_exceeded: true,
    });

    const agFiles = [
      file('student.json', { auth_index: 'ag-student', type: 'antigravity', provider: 'antigravity' }),
      file('spent.json', { auth_index: 'ag-spent', type: 'antigravity', provider: 'antigravity' }),
    ];
    const projection = buildOAuthWorkspaceProjection(agFiles, [partialItem, allSpentItem], []);
    const sections = buildCredentialSections(projection.records, projection.records);
    const noopActions: CredentialActions = {
      isBusy: () => false,
      isRefreshingQuota: () => false,
      siwcBadge: () => undefined,
      onSelect: () => {},
      onPick: () => {},
      onToggle: () => {},
      onDownload: () => {},
      onDelete: () => {},
      onOpen: () => {},
      onRename: async () => true,
      onRefreshQuota: () => {},
      onClearCooldown: () => {},
      onRedeemCredit: () => {},
      onReauthenticate: () => {},
      onOpenSIWC: () => {},
    };
    const listView = renderWithOmc(
      <MemoryRouter>
        <CredentialList
          groups={sections.map((section) => ({ ...section, title: 'Antigravity' }))}
          selectedKeys={new Set()}
          isSelecting={false}
          nowMS={NOW_MS}
          actions={noopActions}
        />
      </MemoryRouter>,
    );
    const rows = screen.getAllByTestId('oauth-credential-record');
    expect(within(rows[0]!).getByText('Normal')).toBeTruthy();
    expect(within(rows[0]!).queryByText('Exceeded')).toBeNull();
    const notice = within(rows[0]!).getByTestId('oauth-credential-notice');
    expect(notice.getAttribute('data-credential-notice')).toBe('pool-exhausted');
    expect(notice.textContent).toBe('Partially exhausted+1');
    expect(within(rows[1]!).getByText('Exceeded')).toBeTruthy();

    fireEvent.click(notice);
    const available = await screen.findByTestId('oauth-credential-notices');
    expect(available.textContent).toContain('other model groups remain available');
    listView.unmount();

    // When the surviving peer pool has incomplete/unknown capacity, the list explanation says unknown rather than available.
    const unknownPeerItem = quota('ag-unknown-peer', [
      { id: 'ag_gem_5h', label: 'Gemini Models · 5小时限制 (5-Hour)', kind: 'five_hour', scope: 'group', remaining_percent: 100, reset_at_ms: NOW_MS + 2 * HOUR_MS, reset_accuracy: 'exact' },
      { id: 'ag_gem_7d', label: 'Gemini Models · 每周限制 (Weekly)', kind: 'weekly', scope: 'group' },
      { id: 'ag_claude_5h', label: 'Claude and GPT models · 5小时限制 (5-Hour)', kind: 'five_hour', scope: 'group', remaining_percent: 0, reset_at_ms: NOW_MS + 4 * HOUR_MS, reset_accuracy: 'exact' },
    ], {
      type: 'antigravity',
      provider: 'antigravity',
      status: 'warning',
      exhausted_pools: ['Claude and GPT models'],
    });
    const unknownProjection = buildOAuthWorkspaceProjection(
      [file('unknown-peer.json', { auth_index: 'ag-unknown-peer', type: 'antigravity', provider: 'antigravity' })],
      [unknownPeerItem],
      [],
    );
    const unknownSections = buildCredentialSections(unknownProjection.records, unknownProjection.records);
    renderWithOmc(
      <MemoryRouter>
        <CredentialList
          groups={unknownSections.map((section) => ({ ...section, title: 'Antigravity' }))}
          selectedKeys={new Set()}
          isSelecting={false}
          nowMS={NOW_MS}
          actions={noopActions}
        />
      </MemoryRouter>,
    );
    expect(screen.queryByText('Normal')).toBeNull();
    expect(screen.getByText('Partially exhausted')).toBeTruthy();
    fireEvent.click(screen.getByTestId('oauth-credential-verdict'));
    const unknown = await screen.findByTestId('oauth-credential-verdict-detail');
    expect(unknown.textContent).toContain('remaining capacity for other model groups is unknown');
  });
});
