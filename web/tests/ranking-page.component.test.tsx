import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { Route, Routes } from 'react-router-dom';
import { installOmcApi, type OmcApi } from './support/omcApi';
import { renderWithOmc } from './support/render';
import { RankingPage } from '../src/pages/ranking/RankingPage';
import { RankingGitHubReturnPage } from '../src/pages/ranking/RankingGitHubReturnPage';
import { announceAuthorizationOutcome, subscribeAuthorizationOutcome } from '../src/pages/ranking/githubAuthorization';
import { ThemeProvider } from '../src/theme/ThemeContext';
import type {
  RankingLeaderboardResponse,
  RankingPreviewSnapshot,
  RankingStatus,
} from '../src/types/ranking';

const BASE_DAY = {
  utc_day: '2026-04-20',
  status: 'idle' as const,
  committed_revision: 0,
  committed_requests: 0,
  committed_tokens: 0,
  committed_models: 0,
  has_pending: false,
  local_requests: 120,
  local_tokens: 450_000,
  local_models: 2,
  local_source: 'usage_events',
  pending_inbox_count: 0,
  has_ingest_gap: false,
  consecutive_failures: 0,
};

const NOT_JOINED_STATUS: RankingStatus = {
  service_url: 'https://ranking.router-for.ai',
  is_default_service: true,
  participation_state: 'not_joined',
  reporting_enabled: false,
  has_credential: false,
  cpa_server_id: 'srv_test_1',
  cpa_server_id_checked: true,
  server_id_matched: true,
  usage_ingest_active: true,
  today: BASE_DAY,
  yesterday: { ...BASE_DAY, utc_day: '2026-04-19' },
  config_revision: 1,
};

const ACTIVE_STATUS: RankingStatus = {
  ...NOT_JOINED_STATUS,
  participation_state: 'active',
  reporting_enabled: true,
  has_credential: true,
  client_id: 'cli_self',
  display_name: 'SelfRunner',
  avatar_id: '02',
  bound_server_id: 'srv_test_1',
  config_revision: 3,
  today: {
    ...BASE_DAY,
    status: 'synced',
    committed_revision: 2,
    committed_requests: 120,
    committed_tokens: 450_000,
    committed_models: 2,
  },
};

const LEADERBOARD_OVERALL: RankingLeaderboardResponse = {
  board: 'overall',
  period: 'today',
  start: '2026-04-20',
  end: '2026-04-20',
  generated_at: '2026-04-20T12:00:00Z',
  my_client_id: 'cli_self',
  my_entry: {
    rank: 2,
    client_id: 'cli_self',
    display_name: 'SelfRunner',
    avatar_id: '02',
    metric: '91.40',
    details: {
      total_tokens: '450000',
      request_count: '120',
      success_rate: '99.17',
      cache_read_rate: '42.00',
      ttft_mean_ms: '340.00',
      latency_mean_ms: '1420.00',
    },
  },
  entries: [
    {
      rank: 1,
      client_id: 'cli_top',
      display_name: 'TopLeader',
      avatar_id: '01',
      avatar_url: 'https://avatars.githubusercontent.com/u/9919?v=4',
      metric: '96.25',
      details: {
        total_tokens: '12000000',
        request_count: '5400',
        success_rate: '99.80',
        cache_read_rate: '64.20',
        ttft_mean_ms: '280.00',
        latency_mean_ms: '1120.00',
      },
    },
    {
      rank: 2,
      client_id: 'cli_self',
      display_name: 'SelfRunner',
      avatar_id: '02',
      metric: '91.40',
      details: {
        total_tokens: '450000',
        request_count: '120',
        success_rate: '99.17',
        cache_read_rate: '42.00',
        ttft_mean_ms: '340.00',
        latency_mean_ms: '1420.00',
      },
    },
  ],
  total_entries: 2,
};

const PREVIEW: RankingPreviewSnapshot = {
  utc_day: '2026-04-20',
  schema_version: 2,
  reporting_client: 'oh-my-cpa',
  source: 'usage_events',
  is_detail_retained: true,
  pending_inbox_count: 0,
  has_ingest_gap: false,
  total_requests: 120,
  total_tokens: 450_000,
  model_count: 1,
  items: [
    {
      model: 'claude-sonnet-4-6',
      total_tokens: '450000',
      input_tokens: '350000',
      output_tokens: '100000',
      cache_read_tokens: '140000',
      cache_write_tokens: '10000',
      reasoning_tokens: '25000',
      request_count: '120',
      success_count: '119',
      ttft_avg_ms: 340,
      ttft_samples: '118',
      latency_avg_ms: 1420,
      latency_samples: '120',
    },
  ],
};

let api: OmcApi;

function mount(route = '/ranking') {
  return renderWithOmc(
    <Routes>
      <Route path="/ranking" element={<ThemeProvider><RankingPage /></ThemeProvider>} />
      <Route path="/ranking/github-return" element={<ThemeProvider><RankingGitHubReturnPage /></ThemeProvider>} />
    </Routes>,
    { route },
  );
}

beforeEach(() => {
  api = installOmcApi();
  vi.spyOn(window, 'open').mockImplementation(() => null);
});

describe('RankingPage workflows', () => {
  it('goes from the agreed terms straight to GitHub and refreshes participation status', async () => {
    let currentStatus = NOT_JOINED_STATUS;
    api.on('GET', '/management/ranking/status', () => currentStatus);
    api.on('GET', '/management/ranking/leaderboard', () => ({
      ...LEADERBOARD_OVERALL,
      my_client_id: currentStatus.client_id,
      my_entry: currentStatus.client_id ? LEADERBOARD_OVERALL.my_entry : null,
    }));
    api.on('GET', '/management/ranking/preview', () => PREVIEW);
    api.on('POST', '/management/ranking/register/start', ({ body }) => {
      expect(body ?? {}).toEqual({});
      currentStatus = {
        ...NOT_JOINED_STATUS,
        participation_state: 'pending_oauth',
        has_credential: true,
        pending_oauth: {
          authorize_url: 'https://github.com/login/oauth/authorize?state=test',
          is_expired: false,
        },
        config_revision: 2,
      };
      return currentStatus;
    });
    api.on('POST', '/management/ranking/register/complete', () => {
      currentStatus = ACTIVE_STATUS;
      return { outcome: 'completed', created: true, status: ACTIVE_STATUS };
    });

    mount('/ranking');

    // The leader stands on the podium and keeps its row in the full standings below it.
    expect(await screen.findAllByText('TopLeader')).toHaveLength(2);
    // A seat shows its GitHub avatar through the console, and the service's own when that fails.
    const podiumAvatar = screen.getByTestId('ranking-podium').querySelector('img')!;
    expect(podiumAvatar.getAttribute('src')).toBe('/api/v1/management/ranking/avatars/github/9919?v=4');
    fireEvent.error(podiumAvatar);
    await waitFor(() => expect(screen.getByTestId('ranking-podium').querySelector('img')?.getAttribute('src'))
      .toBe('/api/v1/management/ranking/avatars/01'));
    fireEvent.click(await screen.findByTestId('ranking-join-btn'));
    const join = await screen.findByRole('dialog', { name: 'Join Community Ranking' });
    expect(within(join).queryByRole('textbox')).toBeNull();

    // The terms come first, and only an explicit agreement lets GitHub be asked.
    const start = await screen.findByTestId('ranking-start-oauth');
    expect(start.hasAttribute('disabled') || start.getAttribute('aria-disabled') === 'true').toBe(true);
    fireEvent.click(screen.getByTestId('ranking-terms-agree'));
    await waitFor(() => expect(screen.getByTestId('ranking-start-oauth').hasAttribute('disabled')).toBe(false));
    fireEvent.click(screen.getByTestId('ranking-start-oauth'));

    expect(await screen.findByTestId('ranking-oauth-waiting')).toBeTruthy();
    fireEvent.click(screen.getByTestId('ranking-check-oauth'));

    await waitFor(() => {
      const modal = screen.queryByTestId('ranking-join-modal');
      expect(modal === null || modal.hasAttribute('data-closed') || modal.hasAttribute('hidden')).toBe(true);
    });
    expect((await screen.findAllByText('SelfRunner')).length).toBeGreaterThan(0);
  });

  it('opens GitHub in its own window on the click and finishes when the return page hands back the outcome', async () => {
    let currentStatus = NOT_JOINED_STATUS;
    const pending: RankingStatus = {
      ...NOT_JOINED_STATUS,
      participation_state: 'pending_oauth',
      has_credential: true,
      pending_oauth: {
        authorize_url: 'https://ranking.example/auth/github/start?request_id=r1',
        is_expired: false,
        has_return_redirect: true,
      },
      config_revision: 2,
    };
    const authWindow = { closed: false, opener: {} as unknown, location: { replace: vi.fn() }, close: vi.fn() };
    const openSpy = vi.spyOn(window, 'open').mockImplementation(() => authWindow as unknown as Window);
    const complete = vi.fn(() => ({ outcome: 'completed', created: true, status: ACTIVE_STATUS }));
    api.on('GET', '/management/ranking/status', () => currentStatus);
    api.on('GET', '/management/ranking/leaderboard', () => LEADERBOARD_OVERALL);
    api.on('POST', '/management/ranking/register/start', () => {
      // The window is already open while the service is still being asked for the address.
      expect(openSpy).toHaveBeenCalledWith('', 'omc-ranking-github', expect.stringContaining('popup'));
      currentStatus = pending;
      return pending;
    });
    api.on('POST', '/management/ranking/register/complete', complete);

    mount('/ranking');
    fireEvent.click(await screen.findByTestId('ranking-join-btn'));
    fireEvent.click(await screen.findByTestId('ranking-terms-agree'));
    fireEvent.click(await screen.findByTestId('ranking-start-oauth'));

    expect(await screen.findByTestId('ranking-oauth-waiting')).toBeTruthy();
    await waitFor(() => expect(authWindow.location.replace).toHaveBeenCalledWith(pending.pending_oauth!.authorize_url));
    expect(authWindow.opener).toBeNull();

    currentStatus = ACTIVE_STATUS;
    await expect(announceAuthorizationOutcome({ outcome: 'completed', created: true, status: ACTIVE_STATUS })).resolves.toBe(true);
    await waitFor(() => {
      const modal = screen.queryByTestId('ranking-join-modal');
      expect(modal === null || modal.hasAttribute('data-closed') || modal.hasAttribute('hidden')).toBe(true);
    });
    // Holding its own window, the tab waited for the outcome instead of asking on a timer.
    expect(complete).not.toHaveBeenCalled();
  });

  it('polls and closes the authorization popup when the ranking service renders its static completion page', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      let currentStatus = NOT_JOINED_STATUS;
      let pollStep = 0;
      const pending: RankingStatus = {
        ...NOT_JOINED_STATUS,
        participation_state: 'pending_oauth',
        has_credential: true,
        pending_oauth: {
          authorize_url: 'https://ranking.example/auth/github/start?request_id=r2',
          is_expired: false,
          has_return_redirect: false,
        },
        config_revision: 2,
      };
      const authWindow = { closed: false, opener: {} as unknown, location: { replace: vi.fn() }, close: vi.fn() };
      vi.spyOn(window, 'open').mockImplementation(() => authWindow as unknown as Window);
      const complete = vi.fn(() => {
        pollStep += 1;
        if (pollStep === 1) return { outcome: 'pending', retry_after_seconds: 2, status: pending };
        if (pollStep === 2) {
          // Transient error with Retry-After leaves pending_oauth and popup intact, and holds off
          // automatic interval/focus retries until the delay expires.
          return {
            outcome: 'error',
            error_code: 'rate_limited',
            error_message: 'slow down',
            retry_after_seconds: 10,
            status: pending,
          };
        }
        currentStatus = ACTIVE_STATUS;
        return { outcome: 'completed', created: true, status: ACTIVE_STATUS };
      });
      api.on('GET', '/management/ranking/status', () => currentStatus);
      api.on('GET', '/management/ranking/leaderboard', () => LEADERBOARD_OVERALL);
      api.on('POST', '/management/ranking/register/start', () => {
        currentStatus = pending;
        return pending;
      });
      api.on('POST', '/management/ranking/register/complete', complete);

      mount('/ranking');
      fireEvent.click(await screen.findByTestId('ranking-join-btn'));
      fireEvent.click(await screen.findByTestId('ranking-terms-agree'));
      fireEvent.click(await screen.findByTestId('ranking-start-oauth'));

      expect(await screen.findByTestId('ranking-oauth-waiting')).toBeTruthy();
      await waitFor(() => expect(authWindow.location.replace).toHaveBeenCalledWith(pending.pending_oauth!.authorize_url));

      // First tick returns pending (retry_after_seconds: 2 < 2.5s poll interval); second returns a
      // rate-limited error with a 10s retry delay while keeping the popup handle.
      await vi.advanceTimersByTimeAsync(2600);
      expect(complete).toHaveBeenCalledTimes(1);
      expect(authWindow.close).not.toHaveBeenCalled();

      await vi.advanceTimersByTimeAsync(2600);
      expect(complete).toHaveBeenCalledTimes(2);
      expect(authWindow.close).not.toHaveBeenCalled();

      // Within the 10s retry delay, neither interval ticks nor window focus re-poll automatically.
      await vi.advanceTimersByTimeAsync(5000);
      window.dispatchEvent(new Event('focus'));
      expect(complete).toHaveBeenCalledTimes(2);

      // Once the retry delay has elapsed, automatic polling resumes, settles registration, and
      // closes the preserved popup handle best-effort.
      await vi.advanceTimersByTimeAsync(6000);
      await waitFor(() => {
        const modal = screen.queryByTestId('ranking-join-modal');
        expect(modal === null || modal.hasAttribute('data-closed') || modal.hasAttribute('hidden')).toBe(true);
      });
      expect(complete).toHaveBeenCalledTimes(3);
      expect(authWindow.close).toHaveBeenCalledTimes(1);
    } finally {
      vi.useRealTimers();
    }
  });

  it('finishes the registration on the return page, hands the outcome over and closes the window', async () => {
    const closeSpy = vi.spyOn(window, 'close').mockImplementation(() => undefined);
    api.on('POST', '/management/ranking/register/complete', () => ({ outcome: 'completed', created: true, status: ACTIVE_STATUS }));
    const received = vi.fn();
    const unsubscribe = subscribeAuthorizationOutcome(received);

    mount('/ranking/github-return');

    await waitFor(() => expect(received).toHaveBeenCalledWith(expect.objectContaining({ outcome: 'completed' })));
    await waitFor(() => expect(closeSpy).toHaveBeenCalled());
    expect(await screen.findByText('SelfRunner')).toBeTruthy();
    unsubscribe();
  });

  it('offers the way back and a retry when GitHub has still not answered once polling stops', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      let pending = true;
      api.on('POST', '/management/ranking/register/complete', () => (pending
        ? { outcome: 'pending', retry_after_seconds: 1, status: ACTIVE_STATUS }
        : { outcome: 'completed', created: true, status: ACTIVE_STATUS }));

      mount('/ranking/github-return');

      const retry = await (async () => {
        for (let step = 0; step < 20; step += 1) {
          const button = screen.queryByTestId('ranking-github-return-retry');
          if (button) return button;
          await vi.advanceTimersByTimeAsync(1000);
        }
        throw new Error('retry never offered');
      })();
      expect(screen.getByTestId('ranking-github-return-back').closest('[data-hidden]')).toBeNull();

      pending = false;
      fireEvent.click(retry);
      expect(await screen.findByText('SelfRunner')).toBeTruthy();
      expect(screen.queryByTestId('ranking-github-return-retry')).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it('loads snapshots on demand in a dialog and returns to the drawer on close', async () => {
    api.on('GET', '/management/ranking/status', () => NOT_JOINED_STATUS);
    api.on('GET', '/management/ranking/leaderboard', () => LEADERBOARD_OVERALL);
    api.on('GET', '/management/ranking/preview', ({ query }) => query.get('day') === 'yesterday' ? {
      ...PREVIEW,
      utc_day: '2026-04-19',
      items: [{ ...PREVIEW.items[0], model: 'yesterday-model' }],
    } : PREVIEW);

    mount('/ranking');
    fireEvent.click(await screen.findByRole('button', { name: 'Manage' }));
    const drawer = await screen.findByRole('dialog', { name: 'Participation & Sync' });
    expect(within(drawer).queryByRole('textbox')).toBeNull();
    expect(within(drawer).queryByText('claude-sonnet-4-6')).toBeNull();
    expect(api.requests.some((r) => r.path === '/management/ranking/preview')).toBe(false);

    fireEvent.click(within(drawer).getByRole('button', { name: 'View Preview' }));
    const preview = within(await screen.findByRole('dialog', { name: 'Snapshot Preview' }));
    expect(await preview.findByText('claude-sonnet-4-6')).toBeTruthy();

    fireEvent.click(preview.getByRole('radio', { name: 'Yesterday' }));
    expect(await preview.findByText('yesterday-model')).toBeTruthy();
    expect(preview.queryByText('claude-sonnet-4-6')).toBeNull();

    fireEvent.click(preview.getByRole('button', { name: 'Close' }));
    await waitFor(() => {
      expect(screen.queryByRole('dialog', { name: 'Snapshot Preview' })).toBeNull();
      expect(screen.getByRole('dialog', { name: 'Participation & Sync' })).toBe(drawer);
    });
  });

  it('toggles reporting switch and runs manual sync from participation management drawer', async () => {
    let currentStatus = ACTIVE_STATUS;
    api.on('GET', '/management/ranking/status', () => currentStatus);
    api.on('GET', '/management/ranking/leaderboard', () => LEADERBOARD_OVERALL);
    api.on('PUT', '/management/ranking/settings', ({ body }) => {
      const payload = body as { reporting_enabled?: boolean };
      currentStatus = {
        ...currentStatus,
        reporting_enabled: Boolean(payload.reporting_enabled),
        participation_state: payload.reporting_enabled ? 'active' : 'paused',
        config_revision: currentStatus.config_revision + 1,
      };
      return currentStatus;
    });
    api.on('POST', '/management/ranking/sync', () => ({
      synced_days: ['2026-04-20'],
      skipped_days: ['2026-04-19'],
      failed_days: [],
      status: currentStatus,
    }));

    mount('/ranking');
    expect((await screen.findAllByText('SelfRunner')).length).toBeGreaterThan(0);

    fireEvent.click(screen.getByTestId('ranking-manage-btn'));
    expect(await screen.findByTestId('ranking-manage-drawer')).toBeTruthy();

    fireEvent.click(screen.getByTestId('ranking-drawer-sync-now'));
    await waitFor(() => {
      expect(api.requests.some((r) => r.method === 'POST' && r.path === '/management/ranking/sync')).toBe(true);
    });

    const reportingSwitch = screen.getByTestId('ranking-reporting-switch');
    expect(reportingSwitch.getAttribute('aria-checked')).toBe('true');
    fireEvent.click(reportingSwitch);
    await waitFor(() => {
      const put = api.requests.find((r) => r.method === 'PUT' && r.path === '/management/ranking/settings');
      expect((put?.body as { reporting_enabled?: boolean } | undefined)?.reporting_enabled).toBe(false);
      expect(screen.getByTestId('ranking-reporting-switch').getAttribute('aria-checked')).toBe('false');
    });
  });
});
