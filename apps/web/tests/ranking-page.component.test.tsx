import React from 'react';
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { Route, Routes } from 'react-router-dom';
import { installOmcApi, json, type OmcApi } from './support/omcApi';
import { renderWithOmc } from './support/render';
import { QUERY_KEYS } from '../src/shared/api/queryKeys';
import { RankingPage } from '../src/features/ranking/RankingPage';
import { ThemeProvider } from '../src/shared/theme/ThemeContext';
import type {
  RankingLeaderboardResponse,
  RankingPreviewSnapshot,
  RankingStatus,
} from '../src/shared/types/ranking';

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

const LEADERBOARD_COST: RankingLeaderboardResponse = {
  board: 'cost',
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
    metric: '18.40',
  },
  entries: [
    {
      rank: 1,
      client_id: 'cli_top',
      display_name: 'TopLeader',
      avatar_id: '01',
      avatar_url: 'https://avatars.githubusercontent.com/u/9919?v=4',
      reporting_clients: ['oh-my-cpa', 'keeper', 'easy-cliproxyapi', 'ecpa'],
      metric: '1234.50',
    },
    {
      rank: 2,
      client_id: 'cli_self',
      display_name: 'SelfRunner',
      avatar_id: '02',
      metric: '18.40',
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
      ...LEADERBOARD_COST,
      my_client_id: currentStatus.client_id,
      my_entry: currentStatus.client_id ? LEADERBOARD_COST.my_entry : null,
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

    // The leader stands on the podium, leads the three specialty cards (this service answers every
    // board alike) and keeps its row in the full standings below them.
    expect(await screen.findAllByText('TopLeader')).toHaveLength(5);
    const clientList = screen.getByTestId('ranking-row-clients');
    const clientMarks = within(clientList).getAllByRole('img');
    expect(clientMarks.map((mark) => mark.getAttribute('data-tip'))).toEqual([
      'This user reports via the Oh-My-CPA panel',
      'This user reports via the Keeper panel',
      'This user reports via the EasyCLIProxyAPI panel',
    ]);
    expect(clientMarks.map((mark) => mark.getAttribute('aria-label'))).toEqual([
      'This user reports via the Oh-My-CPA panel',
      'This user reports via the Keeper panel',
      'This user reports via the EasyCLIProxyAPI panel',
    ]);
    const ecpaImg = clientList.querySelector('img[aria-hidden="true"]');
    expect(ecpaImg).not.toBeNull();
    expect(ecpaImg?.getAttribute('width')).toBe('12');
    expect(ecpaImg?.getAttribute('height')).toBe('12');
    expect(ecpaImg?.getAttribute('src')).toBeTruthy();
    // A seat shows its GitHub avatar through the console, and the service's own when that fails.
    const podiumAvatar = screen.getByTestId('ranking-podium').querySelector('img')!;
    expect(podiumAvatar.getAttribute('src')).toBe('/api/v1/management/ranking/avatars/github/9919?v=4');
    fireEvent.error(podiumAvatar);
    await waitFor(() => expect(screen.getByTestId('ranking-podium').querySelector('img')?.getAttribute('src'))
      .toBe('/api/v1/management/ranking/avatars/01'));
    fireEvent.click(await screen.findByTestId('ranking-join-btn'));
    const join = await screen.findByRole('dialog', { name: 'Join community ranking' });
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

  it('opens GitHub in a popup on click, polls while open, and closes the popup automatically on completion', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      let currentStatus = NOT_JOINED_STATUS;
      const pending: RankingStatus = {
        ...NOT_JOINED_STATUS,
        participation_state: 'pending_oauth',
        has_credential: true,
        pending_oauth: { authorize_url: 'https://ranking.example/auth/github/authorize?request_id=r2', is_expired: false },
        config_revision: 2,
      };
      const initialOpener = {} as unknown;
      const authWindow = { closed: false, opener: initialOpener, location: { replace: vi.fn() }, close: vi.fn() };
      const openSpy = vi.spyOn(window, 'open').mockImplementation(() => authWindow as unknown as Window);

      let pollCount = 0;
      api.on('GET', '/management/ranking/status', () => currentStatus);
      api.on('GET', '/management/ranking/leaderboard', () => LEADERBOARD_COST);
      api.on('POST', '/management/ranking/register/start', () => {
        // The popup opens synchronously on the click before the backend issues authorize_url.
        expect(openSpy).toHaveBeenCalledWith('', 'omc-ranking-github', expect.stringContaining('popup'));
        currentStatus = pending;
        return pending;
      });
      api.on('POST', '/management/ranking/register/complete', () => {
        pollCount += 1;
        if (pollCount === 1) {
          return { outcome: 'pending', retry_after_seconds: 2, status: pending };
        }
        currentStatus = ACTIVE_STATUS;
        return { outcome: 'completed', created: true, status: ACTIVE_STATUS };
      });

      mount('/ranking');
      fireEvent.click(await screen.findByTestId('ranking-join-btn'));
      fireEvent.click(await screen.findByTestId('ranking-terms-agree'));
      fireEvent.click(await screen.findByTestId('ranking-start-oauth'));
      expect(await screen.findByTestId('ranking-oauth-waiting')).toBeTruthy();
      await waitFor(() => expect(authWindow.location.replace).toHaveBeenCalledWith(pending.pending_oauth!.authorize_url));
      // Keep opener intact so browsers permit window.close() after cross-origin GitHub navigation.
      expect(authWindow.opener).toBe(initialOpener);

      await vi.advanceTimersByTimeAsync(2500);
      await waitFor(() => expect(pollCount).toBe(1));
      expect(authWindow.close).not.toHaveBeenCalled();

      await vi.advanceTimersByTimeAsync(2500);
      await waitFor(() => {
        const modal = screen.queryByTestId('ranking-join-modal');
        expect(modal === null || modal.hasAttribute('data-closed') || modal.hasAttribute('hidden')).toBe(true);
      });
      expect(pollCount).toBe(2);
      expect(authWindow.close).toHaveBeenCalledTimes(1);
    } finally {
      vi.useRealTimers();
    }
  });

  it('ignores a late pending poll response after cancelling and allows starting a fresh authorization', async () => {
    let currentStatus = NOT_JOINED_STATUS;
    const pending: RankingStatus = {
      ...NOT_JOINED_STATUS,
      participation_state: 'pending_oauth',
      has_credential: true,
      pending_oauth: { authorize_url: 'https://ranking.example/auth/github/authorize?request_id=r4', is_expired: false },
      config_revision: 2,
    };
    const authWindow = { closed: false, opener: {} as unknown, location: { replace: vi.fn() }, close: vi.fn() };
    vi.spyOn(window, 'open').mockImplementation(() => authWindow as unknown as Window);

    api.on('GET', '/management/ranking/status', () => currentStatus);
    api.on('GET', '/management/ranking/leaderboard', () => LEADERBOARD_COST);
    api.on('POST', '/management/ranking/register/start', () => {
      currentStatus = pending;
      return pending;
    });
    api.on('DELETE', '/management/ranking/register/pending', () => {
      currentStatus = { ...NOT_JOINED_STATUS, has_credential: true, config_revision: 3 };
      return currentStatus;
    });
    api.on('POST', '/management/ranking/register/complete', () => {
      currentStatus = ACTIVE_STATUS;
      return { outcome: 'completed', created: true, status: ACTIVE_STATUS };
    });

    const stalePoll = api.hold('POST', '/management/ranking/register/complete');

    mount('/ranking');
    fireEvent.click(await screen.findByTestId('ranking-join-btn'));
    fireEvent.click(await screen.findByTestId('ranking-terms-agree'));
    fireEvent.click(await screen.findByTestId('ranking-start-oauth'));
    expect(await screen.findByTestId('ranking-oauth-waiting')).toBeTruthy();

    // Start a check that stays in flight while the operator cancels pending authorization.
    fireEvent.click(screen.getByTestId('ranking-check-oauth'));
    await stalePoll.arrived;
    fireEvent.click(screen.getByTestId('ranking-cancel-oauth'));
    await waitFor(() => expect(screen.queryByTestId('ranking-oauth-waiting')).toBeNull());
    expect(authWindow.close).toHaveBeenCalledTimes(1);

    // Late pending response from the invalidated check must not restore the waiting UI.
    stalePoll.release({ outcome: 'pending', retry_after_seconds: 2, status: pending });
    await Promise.resolve();
    await waitFor(() => expect(screen.queryByTestId('ranking-oauth-waiting')).toBeNull());

    // Starting a new authorization resets the attempt guard and can complete cleanly.
    authWindow.close.mockClear();
    fireEvent.click(await screen.findByTestId('ranking-start-oauth'));
    expect(await screen.findByTestId('ranking-oauth-waiting')).toBeTruthy();
    fireEvent.click(screen.getByTestId('ranking-check-oauth'));
    await waitFor(() => {
      const modal = screen.queryByTestId('ranking-join-modal');
      expect(modal === null || modal.hasAttribute('data-closed') || modal.hasAttribute('hidden')).toBe(true);
    });
    expect(authWindow.close).toHaveBeenCalledTimes(1);
  });

  it('closes the popup and leaves pending state when the GitHub account hits the seat limit', async () => {
    let currentStatus = NOT_JOINED_STATUS;
    const pending: RankingStatus = {
      ...NOT_JOINED_STATUS,
      participation_state: 'pending_oauth',
      has_credential: true,
      pending_oauth: { authorize_url: 'https://ranking.example/auth/github/authorize?request_id=r3', is_expired: false },
      config_revision: 2,
    };
    const authWindow = { closed: false, opener: {} as unknown, location: { replace: vi.fn() }, close: vi.fn() };
    vi.spyOn(window, 'open').mockImplementation(() => authWindow as unknown as Window);

    api.on('GET', '/management/ranking/status', () => currentStatus);
    api.on('GET', '/management/ranking/leaderboard', () => LEADERBOARD_COST);
    api.on('POST', '/management/ranking/register/start', () => {
      currentStatus = pending;
      return pending;
    });
    api.on('POST', '/management/ranking/register/complete', () => {
      currentStatus = { ...NOT_JOINED_STATUS, has_credential: true, config_revision: 3 };
      return {
        outcome: 'seat_limit',
        error_code: 'github_account_seat_limit',
        error_message: 'GitHub account seat limit reached',
        status: currentStatus,
      };
    });

    mount('/ranking');
    fireEvent.click(await screen.findByTestId('ranking-join-btn'));
    fireEvent.click(await screen.findByTestId('ranking-terms-agree'));
    fireEvent.click(await screen.findByTestId('ranking-start-oauth'));
    expect(await screen.findByTestId('ranking-oauth-waiting')).toBeTruthy();

    fireEvent.click(screen.getByTestId('ranking-check-oauth'));
    await waitFor(() => expect(screen.queryByTestId('ranking-oauth-waiting')).toBeNull());
    expect(authWindow.close).toHaveBeenCalledTimes(1);
    expect(await screen.findByText('This GitHub account has reached the ranking seat limit')).toBeTruthy();
  });

  it('schedules the next poll after settlement using retry_after_seconds for pending and retryable errors', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      let currentStatus = NOT_JOINED_STATUS;
      const pending: RankingStatus = {
        ...NOT_JOINED_STATUS,
        participation_state: 'pending_oauth',
        has_credential: true,
        pending_oauth: { authorize_url: 'https://ranking.example/auth/github/authorize?request_id=r4', is_expired: false },
        config_revision: 2,
      };
      const authWindow = { closed: false, opener: {} as unknown, location: { replace: vi.fn() }, close: vi.fn() };
      vi.spyOn(window, 'open').mockImplementation(() => authWindow as unknown as Window);

      let pollCount = 0;
      api.on('GET', '/management/ranking/status', () => currentStatus);
      api.on('GET', '/management/ranking/leaderboard', () => LEADERBOARD_COST);
      api.on('POST', '/management/ranking/register/start', () => {
        currentStatus = pending;
        return pending;
      });
      api.on('POST', '/management/ranking/register/complete', () => {
        pollCount += 1;
        if (pollCount === 1) {
          return { outcome: 'pending', retry_after_seconds: 20, status: pending };
        }
        if (pollCount === 2) {
          return {
            outcome: 'error',
            retry_after_seconds: 60,
            error_code: 'registration_rate_limited',
            error_message: 'Registration temporarily limited',
            status: pending,
          };
        }
        currentStatus = ACTIVE_STATUS;
        return { outcome: 'completed', created: true, status: ACTIVE_STATUS };
      });

      mount('/ranking');
      fireEvent.click(await screen.findByTestId('ranking-join-btn'));
      fireEvent.click(await screen.findByTestId('ranking-terms-agree'));
      fireEvent.click(await screen.findByTestId('ranking-start-oauth'));
      expect(await screen.findByTestId('ranking-oauth-waiting')).toBeTruthy();

      await vi.advanceTimersByTimeAsync(2500);
      await waitFor(() => expect(pollCount).toBe(1));

      // Must honor the full server retry_after_seconds=20 instead of capping at 15s.
      await vi.advanceTimersByTimeAsync(19000);
      expect(pollCount).toBe(1);

      await vi.advanceTimersByTimeAsync(1500);
      await waitFor(() => expect(pollCount).toBe(2));
      expect(authWindow.close).not.toHaveBeenCalled();

      // Must honor the full server retry_after_seconds=60 instead of capping at 30s.
      await vi.advanceTimersByTimeAsync(59000);
      expect(pollCount).toBe(2);

      await vi.advanceTimersByTimeAsync(1500);
      await waitFor(() => expect(pollCount).toBe(3));
      await waitFor(() => {
        const modal = screen.queryByTestId('ranking-join-modal');
        expect(modal === null || modal.hasAttribute('data-closed') || modal.hasAttribute('hidden')).toBe(true);
      });
      expect(authWindow.close).toHaveBeenCalledTimes(1);
    } finally {
      vi.useRealTimers();
    }
  });

  it('keeps cross-tab status reconciliation retryable when the status refresh fails transiently', async () => {
    let currentStatus = NOT_JOINED_STATUS;
    const pending: RankingStatus = {
      ...NOT_JOINED_STATUS,
      participation_state: 'pending_oauth',
      has_credential: true,
      pending_oauth: { authorize_url: 'https://ranking.example/auth/github/authorize?request_id=r5', is_expired: false },
      config_revision: 2,
    };
    const authWindow = { closed: false, opener: {} as unknown, location: { replace: vi.fn() }, close: vi.fn() };
    vi.spyOn(window, 'open').mockImplementation(() => authWindow as unknown as Window);

    let failNextStatusRefresh = false;
    api.on('GET', '/management/ranking/status', () => {
      if (failNextStatusRefresh) {
        failNextStatusRefresh = false;
        return json({ code: 'upstream_unavailable', error: 'Status refresh failed' }, 503);
      }
      return currentStatus;
    });
    api.on('GET', '/management/ranking/leaderboard', () => LEADERBOARD_COST);
    api.on('POST', '/management/ranking/register/start', () => {
      currentStatus = pending;
      return pending;
    });
    api.on('POST', '/management/ranking/register/complete', () => {
      currentStatus = ACTIVE_STATUS;
      return json({ code: 'no_pending_registration', error: 'no pending ranking registration' }, 404);
    });

    mount('/ranking');
    fireEvent.click(await screen.findByTestId('ranking-join-btn'));
    fireEvent.click(await screen.findByTestId('ranking-terms-agree'));
    fireEvent.click(await screen.findByTestId('ranking-start-oauth'));
    expect(await screen.findByTestId('ranking-oauth-waiting')).toBeTruthy();

    failNextStatusRefresh = true;
    fireEvent.click(screen.getByTestId('ranking-check-oauth'));
    expect(await screen.findByText('Status refresh failed')).toBeTruthy();
    expect(authWindow.close).toHaveBeenCalledTimes(1);
    // Reconciliation failure must leave the pending check retryable rather than wedging the modal.
    expect(screen.getByTestId('ranking-oauth-waiting')).toBeTruthy();

    fireEvent.click(screen.getByTestId('ranking-check-oauth'));
    await waitFor(() => {
      const modal = screen.queryByTestId('ranking-join-modal');
      expect(modal === null || modal.hasAttribute('data-closed') || modal.hasAttribute('hidden')).toBe(true);
    });
    expect((await screen.findAllByText('SelfRunner')).length).toBeGreaterThan(0);
  });

  it('pauses automatic polling when hidden without an open popup and resumes on visibility return', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const visibilityDescriptor = Object.getOwnPropertyDescriptor(document, 'visibilityState');
    let visibility: DocumentVisibilityState = 'visible';
    Object.defineProperty(document, 'visibilityState', {
      configurable: true,
      get: () => visibility,
    });
    try {
      let currentStatus = NOT_JOINED_STATUS;
      const pending: RankingStatus = {
        ...NOT_JOINED_STATUS,
        participation_state: 'pending_oauth',
        has_credential: true,
        pending_oauth: { authorize_url: 'https://ranking.example/auth/github/authorize?request_id=r6', is_expired: false },
        config_revision: 2,
      };
      // Simulate popup blocked so this tab holds no open popup reference to auto-close.
      vi.spyOn(window, 'open').mockImplementation(() => null);

      let pollCount = 0;
      api.on('GET', '/management/ranking/status', () => currentStatus);
      api.on('GET', '/management/ranking/leaderboard', () => LEADERBOARD_COST);
      api.on('POST', '/management/ranking/register/start', () => {
        currentStatus = pending;
        return pending;
      });
      api.on('POST', '/management/ranking/register/complete', () => {
        pollCount += 1;
        currentStatus = ACTIVE_STATUS;
        return { outcome: 'completed', created: true, status: ACTIVE_STATUS };
      });

      mount('/ranking');
      fireEvent.click(await screen.findByTestId('ranking-join-btn'));
      fireEvent.click(await screen.findByTestId('ranking-terms-agree'));
      fireEvent.click(await screen.findByTestId('ranking-start-oauth'));
      expect(await screen.findByTestId('ranking-oauth-waiting')).toBeTruthy();

      visibility = 'hidden';
      document.dispatchEvent(new Event('visibilitychange'));
      await vi.advanceTimersByTimeAsync(10000);
      expect(pollCount).toBe(0);

      visibility = 'visible';
      document.dispatchEvent(new Event('visibilitychange'));
      await waitFor(() => expect(pollCount).toBe(1));
      await waitFor(() => {
        const modal = screen.queryByTestId('ranking-join-modal');
        expect(modal === null || modal.hasAttribute('data-closed') || modal.hasAttribute('hidden')).toBe(true);
      });
    } finally {
      if (visibilityDescriptor) Object.defineProperty(document, 'visibilityState', visibilityDescriptor);
      else Reflect.deleteProperty(document, 'visibilityState');
      vi.useRealTimers();
    }
  });

  it('leads with usage, opens a seat across every board, and opens a specialty over either headline board', async () => {
    const metrics: Record<RankingLeaderboardResponse['board'], Record<string, string>> = {
      cost: { cli_top: '1234.50', cli_self: '18.40' },
      usage: { cli_top: '12000000', cli_self: '450000' },
      // The seat stands outside the cache board's published standings.
      cache: { cli_top: '64.20' },
      success: { cli_top: '99.10', cli_self: '97.30' },
      ttft: { cli_self: '340.00', cli_top: '512.00' },
    };
    api.on('GET', '/management/ranking/status', () => ACTIVE_STATUS);
    api.on('GET', '/management/ranking/leaderboard', ({ query }) => {
      const board = query.get('board') as RankingLeaderboardResponse['board'];
      const entries = Object.entries(metrics[board]).map(([clientId, metric], index) => ({
        ...LEADERBOARD_COST.entries.find((entry) => entry.client_id === clientId)!,
        rank: index + 1,
        metric,
      }));
      return { ...LEADERBOARD_COST, board, my_entry: null, entries, total_entries: entries.length };
    });

    // A link to the retired overall board lands on the default usage board.
    mount('/ranking?board=overall');
    const tabs = await screen.findByTestId('ranking-board-tabs');
    expect(within(tabs).getAllByRole('tab').map((tab) => tab.textContent)).toEqual(['Usage', 'Total cost']);
    expect(within(tabs).getByRole('tab', { name: 'Usage' }).getAttribute('aria-selected')).toBe('true');
    const row = (clientId: string) => document.querySelector<HTMLElement>(`[role="row"][data-ranking-client="${clientId}"]`);
    await waitFor(() => expect(row('cli_self')?.textContent).toContain('450.00 K'));
    // The podium's three keep their rows in the list.
    expect(row('cli_top')).not.toBeNull();

    // The reader's own seat opens their standing on every board of the period.
    fireEvent.click(screen.getByTestId('ranking-seat-btn'));
    const seat = await screen.findByTestId('ranking-seat-drawer');
    await waitFor(() => expect(within(seat).getByTestId('ranking-seat-board-cost').textContent).toContain('$18.40'));
    expect(within(seat).getByTestId('ranking-seat-rank').textContent).toBe('Usage No. 2');
    expect(within(seat).getByTestId('ranking-seat-board-cache').textContent).toContain('Not ranked');
    expect(within(seat).getByTestId('ranking-seat-board-ttft').textContent).toContain('340 ms');
    // Another board's card takes the page to that board.
    fireEvent.click(within(seat).getByTestId('ranking-seat-board-cost'));
    await waitFor(() => expect(within(tabs).getByRole('tab', { name: 'Total cost' }).getAttribute('aria-selected')).toBe('true'));
    await waitFor(() => expect(row('cli_top')?.textContent).toContain('$1,234.50'));

    // The specialty boards stand under the cost board too, and close back onto it.
    fireEvent.click(screen.getByTestId('ranking-specialty-ttft'));
    const modal = await screen.findByRole('dialog', { name: 'First-token latency' });
    expect(await within(modal).findByText('340 ms')).toBeTruthy();
    fireEvent.keyDown(modal, { key: 'Escape' });
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'First-token latency' })).toBeNull());
    expect(within(tabs).getByRole('tab', { name: 'Total cost' }).getAttribute('aria-selected')).toBe('true');
  });

  it('keeps an open seat on the displayed UTC window while other boards refresh at midnight', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.UTC(2026, 11, 4, 23, 59, 0) });
    try {
      const oldWindow = { start: '2026-12-04', end: '2026-12-05', generated_at: '2026-12-04T23:59:00Z' };
      const newWindow = { start: '2026-12-05', end: '2026-12-06', generated_at: '2026-12-05T00:00:15Z' };
      const self = LEADERBOARD_COST.my_entry!;
      let isAfterMidnight = false;
      let releaseCost!: (response: Response) => void;
      const nextCost = new Promise<Response>((resolve) => { releaseCost = resolve; });
      api.on('GET', '/management/ranking/status', () => ACTIVE_STATUS);
      api.on('GET', '/management/ranking/leaderboard', ({ query }) => {
        const board = query.get('board') as RankingLeaderboardResponse['board'];
        if (isAfterMidnight && board === 'cost') return nextCost;
        if (isAfterMidnight && board === 'cache') return json({ error: 'Unavailable' }, 503);
        const metric = board === 'cost' ? '12.30' : board === 'cache' ? '64.20' : '450000';
        const entry = { ...self, rank: board === 'cost' ? 4 : 2, metric };
        return {
          ...LEADERBOARD_COST,
          ...(isAfterMidnight ? newWindow : oldWindow),
          board,
          entries: [entry],
          my_entry: entry,
        };
      });

      mount();
      fireEvent.click(await screen.findByTestId('ranking-seat-btn'));
      const drawer = within(await screen.findByTestId('ranking-seat-drawer'));
      const cost = within(drawer.getByTestId('ranking-seat-board-cost'));
      const cache = within(drawer.getByTestId('ranking-seat-board-cache'));
      expect(await drawer.findByText('Today (UTC 12-04)')).toBeTruthy();
      expect(await cost.findByText('$12.30')).toBeTruthy();
      expect(cost.getByText('No. 4')).toBeTruthy();
      expect(await cache.findByText('64.20%')).toBeTruthy();

      isAfterMidnight = true;
      vi.setSystemTime(Date.UTC(2026, 11, 5, 0, 0, 15));
      document.dispatchEvent(new Event('visibilitychange'));

      expect(await drawer.findByText('Today (UTC 12-05)')).toBeTruthy();
      expect(cost.queryByText('$12.30')).toBeNull();
      expect(cost.queryByText('No. 4')).toBeNull();
      expect(cost.queryByText('Not ranked')).toBeNull();
      expect(cost.queryByText('Could not load')).toBeNull();
      expect(await cache.findByText('Could not load')).toBeTruthy();
      expect(cache.queryByText('64.20%')).toBeNull();
      expect(cache.queryByText('No. 2')).toBeNull();

      releaseCost(json({
        ...LEADERBOARD_COST,
        ...newWindow,
        entries: [LEADERBOARD_COST.entries[0]!],
        my_entry: { ...self, rank: 140, metric: '7.50' },
        total_entries: 140,
      }));
      expect(await cost.findByText('$7.50')).toBeTruthy();
      expect(cost.getByText('No. 140')).toBeTruthy();
    } finally {
      vi.useRealTimers();
    }
  });

  it('withdraws from the own seat drawer once, leaves a seat opened meanwhile open, and a refresh sent before it never brings the seat back', async () => {
    let currentStatus = ACTIVE_STATUS;
    let isWithdrawn = false;
    const lateRefreshes: Array<() => void> = [];
    const board = (board: string, withSelf: boolean): RankingLeaderboardResponse => ({
      ...LEADERBOARD_COST,
      board: board as RankingLeaderboardResponse['board'],
      my_entry: withSelf ? LEADERBOARD_COST.my_entry : null,
      entries: withSelf ? LEADERBOARD_COST.entries : [LEADERBOARD_COST.entries[0]!],
      total_entries: withSelf ? 2 : 1,
    });
    api.on('GET', '/management/ranking/status', () => currentStatus);
    api.on('GET', '/management/ranking/leaderboard', ({ query }) => {
      const name = query.get('board')!;
      if (query.get('refresh') === 'true') {
        // The refresh read the standings before the withdrawal and answers after it.
        return new Promise<Response>((resolve) => lateRefreshes.push(() => resolve(json(board(name, true)))));
      }
      return board(name, !isWithdrawn);
    });
    const withdrawal = api.hold('POST', '/management/ranking/withdraw');
    api.on('POST', '/management/ranking/withdraw', () => {
      isWithdrawn = true;
      currentStatus = { ...ACTIVE_STATUS, participation_state: 'withdrawn', reporting_enabled: false, config_revision: 4 };
      return currentStatus;
    });
    const row = (clientId: string) => document.querySelector(`[role="row"][data-ranking-client="${clientId}"]`);

    mount('/ranking');
    await waitFor(() => expect(row('cli_self')).not.toBeNull());
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }));
    await waitFor(() => expect(lateRefreshes.length).toBe(5));
    // A second press while the first refresh is out sends nothing more.
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }));

    // Another participant's seat offers no seat lifecycle.
    fireEvent.click(row('cli_top')!);
    const other = await screen.findByTestId('ranking-seat-drawer');
    expect(within(other).queryByTestId('ranking-seat-withdraw-btn')).toBeNull();

    fireEvent.click(screen.getByTestId('ranking-seat-btn'));
    const seat = await screen.findByTestId('ranking-seat-drawer');
    await waitFor(() => expect(within(seat).getByText('SelfRunner')).toBeTruthy());
    fireEvent.click(within(seat).getByTestId('ranking-seat-withdraw-btn'));
    // The popover's confirm button joins the trigger of the same name.
    await waitFor(() => expect(screen.getAllByRole('button', { name: 'Withdraw seat' })).toHaveLength(2));
    const confirm = screen.getAllByRole('button', { name: 'Withdraw seat' }).at(-1)!;
    fireEvent.click(confirm);
    fireEvent.click(confirm);
    await withdrawal.arrived;

    // Another seat opened while the withdrawal is out stays open when it lands.
    fireEvent.click(row('cli_top')!);
    await waitFor(() => expect(within(screen.getByTestId('ranking-seat-drawer')).getByText('TopLeader')).toBeTruthy());
    await act(async () => withdrawal.release());
    await waitFor(() => expect(screen.queryByTestId('ranking-seat-btn')).toBeNull());
    const drawer = screen.getByTestId('ranking-seat-drawer');
    expect(drawer.hasAttribute('data-closed')).toBe(false);
    expect(within(drawer).getByText('TopLeader')).toBeTruthy();
    expect(lateRefreshes).toHaveLength(5);
    expect(api.requests.filter((r) => r.method === 'POST' && r.path === '/management/ranking/withdraw')).toHaveLength(1);
    await waitFor(() => expect(row('cli_self')).toBeNull());

    await act(async () => {
      for (const release of lateRefreshes) release();
    });
    await waitFor(() => expect(screen.getByRole('button', { name: 'Refresh', hidden: true }).getAttribute('aria-busy')).toBe('false'));
    expect(row('cli_self')).toBeNull();
    expect(screen.queryByTestId('ranking-seat-btn')).toBeNull();
  });

  it('keeps the boards a refresh did read when another board fails', async () => {
    let isRefreshed = false;
    api.on('GET', '/management/ranking/status', () => ACTIVE_STATUS);
    api.on('GET', '/management/ranking/leaderboard', ({ query }) => {
      const board = query.get('board') as RankingLeaderboardResponse['board'];
      if (query.get('refresh') === 'true' && board === 'ttft') {
        return json({ error: 'cache warming up', code: 'ranking_unavailable' }, 503);
      }
      if (query.get('refresh') === 'true') isRefreshed = true;
      const leader = { ...LEADERBOARD_COST.entries[0]!, display_name: isRefreshed ? 'FreshLeader' : 'TopLeader' };
      return { ...LEADERBOARD_COST, board, entries: [leader, LEADERBOARD_COST.entries[1]!] };
    });

    mount('/ranking');
    expect((await screen.findAllByText('TopLeader')).length).toBeGreaterThan(0);
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }));
    expect((await screen.findAllByText('FreshLeader')).length).toBeGreaterThan(0);
  });

  it('loads snapshots on demand in a dialog and returns to the drawer on close', async () => {
    api.on('GET', '/management/ranking/status', () => NOT_JOINED_STATUS);
    api.on('GET', '/management/ranking/leaderboard', () => LEADERBOARD_COST);
    api.on('GET', '/management/ranking/preview', ({ query }) => query.get('day') === 'yesterday' ? {
      ...PREVIEW,
      utc_day: '2026-04-19',
      items: [{ ...PREVIEW.items[0], model: 'yesterday-model' }],
    } : PREVIEW);

    mount('/ranking');
    fireEvent.click(await screen.findByRole('button', { name: 'Settings' }));
    const drawer = await screen.findByRole('dialog', { name: 'Ranking settings' });
    expect(within(drawer).queryByRole('textbox')).toBeNull();
    expect(within(drawer).queryByText('claude-sonnet-4-6')).toBeNull();
    expect(api.requests.some((r) => r.path === '/management/ranking/preview')).toBe(false);

    fireEvent.click(within(drawer).getByRole('button', { name: 'View preview' }));
    const preview = within(await screen.findByRole('dialog', { name: 'Snapshot preview' }));
    expect(await preview.findByText('claude-sonnet-4-6')).toBeTruthy();

    fireEvent.click(preview.getByRole('radio', { name: 'Yesterday' }));
    expect(await preview.findByText('yesterday-model')).toBeTruthy();
    expect(preview.queryByText('claude-sonnet-4-6')).toBeNull();

    fireEvent.click(preview.getByRole('button', { name: 'Close' }));
    await waitFor(() => {
      expect(screen.queryByRole('dialog', { name: 'Snapshot preview' })).toBeNull();
      expect(screen.getByRole('dialog', { name: 'Ranking settings' })).toBe(drawer);
    });
  });

  it('toggles reporting switch and runs manual sync from participation management drawer', async () => {
    let currentStatus = ACTIVE_STATUS;
    api.on('GET', '/management/ranking/status', () => currentStatus);
    api.on('GET', '/management/ranking/leaderboard', () => LEADERBOARD_COST);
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

  it('refreshes local Today totals, drawer days, and open preview across UTC midnight without clicking Refresh', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.UTC(2026, 11, 1, 23, 59, 55) });
    try {
      const dec1Day = { ...ACTIVE_STATUS.today, utc_day: '2026-12-01', local_tokens: 450_000, committed_tokens: 450_000 };
      const dec2Day = { ...ACTIVE_STATUS.today, utc_day: '2026-12-02', local_tokens: 7_000, committed_tokens: 7_000 };
      let isNextDay = false;

      api.on('GET', '/management/ranking/status', () => (isNextDay
        ? { ...ACTIVE_STATUS, today: dec2Day, yesterday: dec1Day }
        : { ...ACTIVE_STATUS, today: dec1Day, yesterday: { ...BASE_DAY, utc_day: '2026-11-30' } }));
      api.on('GET', '/management/ranking/leaderboard', ({ query }) => ({
        ...LEADERBOARD_COST,
        board: (query.get('board') ?? 'cost') as RankingLeaderboardResponse['board'],
        period: (query.get('period') ?? 'today') as RankingLeaderboardResponse['period'],
        start: isNextDay ? '2026-12-02' : '2026-12-01',
        end: isNextDay ? '2026-12-02' : '2026-12-01',
        generated_at: isNextDay ? '2026-12-02T00:00:15Z' : '2026-12-01T23:59:55Z',
        entries: [
          {
            ...LEADERBOARD_COST.entries[0]!,
            display_name: isNextDay ? 'MidnightLeader' : 'TopLeader',
          },
          LEADERBOARD_COST.entries[1]!,
        ],
      }));
      api.on('GET', '/management/ranking/preview', () => (isNextDay
        ? {
            ...PREVIEW,
            utc_day: '2026-12-02',
            total_tokens: 7_000,
            items: [{ ...PREVIEW.items[0]!, model: 'dec2-model', total_tokens: '7000' }],
          }
        : {
            ...PREVIEW,
            utc_day: '2026-12-01',
            total_tokens: 450_000,
            items: [{ ...PREVIEW.items[0]!, model: 'dec1-model', total_tokens: '450000' }],
          }));

      mount('/ranking');
      expect(await screen.findByText('Today 450.00 K')).toBeTruthy();
      expect((await screen.findAllByText('TopLeader')).length).toBeGreaterThan(0);

      // Open the participation drawer and snapshot preview before midnight so both stay mounted across the cut.
      fireEvent.click(screen.getByTestId('ranking-manage-btn'));
      const drawer = await screen.findByTestId('ranking-manage-drawer');
      expect(within(drawer).getByTestId('ranking-day-2026-12-01')).toBeTruthy();
      expect(within(drawer).getByTestId('ranking-day-2026-11-30')).toBeTruthy();

      fireEvent.click(within(drawer).getByTestId('ranking-open-preview-btn'));
      const preview = within(await screen.findByRole('dialog', { name: 'Snapshot preview' }));
      expect(await preview.findByText('dec1-model')).toBeTruthy();

      isNextDay = true;
      vi.setSystemTime(Date.UTC(2026, 11, 2, 0, 0, 15));
      document.dispatchEvent(new Event('visibilitychange'));

      expect((await screen.findAllByText('MidnightLeader')).length).toBeGreaterThan(0);
      expect(await screen.findByText('Today 7.00 K')).toBeTruthy();
      expect(screen.queryByText('Today 450.00 K')).toBeNull();
      expect(within(drawer).getByTestId('ranking-day-2026-12-02')).toBeTruthy();
      expect(within(drawer).getByTestId('ranking-day-2026-12-01')).toBeTruthy();
      expect(within(drawer).queryByTestId('ranking-day-2026-11-30')).toBeNull();
      expect(await preview.findByText('dec2-model')).toBeTruthy();
      expect(preview.queryByText('dec1-model')).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it('revalidates local status at UTC midnight on the week board without extra same-day reads', async () => {
    // Tuesday 2026-12-01 23:59:30 UTC: the week board rolls on Monday, while local status cuts at midnight.
    vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.UTC(2026, 11, 1, 23, 59, 30) });
    try {
      const dec1Day = { ...ACTIVE_STATUS.today, utc_day: '2026-12-01', local_tokens: 450_000 };
      const dec2Day = { ...ACTIVE_STATUS.today, utc_day: '2026-12-02', local_tokens: 7_000 };
      let isNextDay = false;

      api.on('GET', '/management/ranking/status', () => (isNextDay
        ? { ...ACTIVE_STATUS, today: dec2Day, yesterday: dec1Day }
        : { ...ACTIVE_STATUS, today: dec1Day, yesterday: { ...BASE_DAY, utc_day: '2026-11-30' } }));
      api.on('GET', '/management/ranking/leaderboard', ({ query }) => ({
        ...LEADERBOARD_COST,
        board: (query.get('board') ?? 'cost') as RankingLeaderboardResponse['board'],
        period: (query.get('period') ?? 'week') as RankingLeaderboardResponse['period'],
        start: '2026-11-30',
        end: '2026-12-07',
      }));
      api.on('GET', '/management/ranking/preview', () => PREVIEW);

      mount('/ranking?period=week');
      expect(await screen.findByText('Today 450.00 K')).toBeTruthy();
      expect((await screen.findAllByText('TopLeader')).length).toBeGreaterThan(0);

      const statusReads = () => api.requests.filter((r) => r.path === '/management/ranking/status').length;
      const weekBoardReads = () => api.requests.filter(
        (r) => r.path === '/management/ranking/leaderboard' && r.query.get('board') === 'usage' && r.query.get('period') === 'week',
      ).length;
      const previewReads = () => api.requests.filter((r) => r.path === '/management/ranking/preview').length;

      expect(statusReads()).toBe(1);
      expect(weekBoardReads()).toBe(1);
      expect(previewReads()).toBe(0);

      // Ordinary visible-clock ticks within the same UTC day must not re-read status.
      await vi.advanceTimersByTimeAsync(20_000);
      expect(statusReads()).toBe(1);
      expect(weekBoardReads()).toBe(1);
      expect(previewReads()).toBe(0);

      // Crossing UTC midnight on the visible clock's 15s tick revalidates status even on the week
      // board, and the next tick on the new day (00:00:15) does not trigger another read.
      isNextDay = true;
      await vi.advanceTimersByTimeAsync(25_000);

      expect(await screen.findByText('Today 7.00 K')).toBeTruthy();
      expect(screen.queryByText('Today 450.00 K')).toBeNull();
      expect(statusReads()).toBe(2);
      expect(weekBoardReads()).toBe(1);
      expect(previewReads()).toBe(0);
    } finally {
      vi.useRealTimers();
    }
  });

  it('keeps a completed participation change when an in-flight UTC midnight status read finishes late', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.UTC(2026, 11, 1, 23, 59, 55) });
    try {
      const dec1Day = { ...ACTIVE_STATUS.today, utc_day: '2026-12-01', local_tokens: 450_000 };
      const dec2Day = { ...ACTIVE_STATUS.today, utc_day: '2026-12-02', local_tokens: 7_000 };
      const preMutationDay2: RankingStatus = {
        ...ACTIVE_STATUS,
        reporting_enabled: true,
        participation_state: 'active',
        today: dec2Day,
        yesterday: dec1Day,
      };
      const pausedDay2: RankingStatus = {
        ...preMutationDay2,
        reporting_enabled: false,
        participation_state: 'paused',
        config_revision: ACTIVE_STATUS.config_revision + 1,
      };
      let currentStatus: RankingStatus = { ...ACTIVE_STATUS, today: dec1Day, yesterday: { ...BASE_DAY, utc_day: '2026-11-30' } };

      api.on('GET', '/management/ranking/status', () => currentStatus);
      api.on('GET', '/management/ranking/leaderboard', () => LEADERBOARD_COST);
      api.on('PUT', '/management/ranking/settings', () => {
        currentStatus = pausedDay2;
        return pausedDay2;
      });

      const { client } = mount('/ranking');
      expect(await screen.findByText('Today 450.00 K')).toBeTruthy();

      fireEvent.click(screen.getByTestId('ranking-manage-btn'));
      expect(await screen.findByTestId('ranking-manage-drawer')).toBeTruthy();

      // Hold the midnight status revalidation in flight while the operator pauses reporting.
      const heldRolloverRead = api.hold('GET', '/management/ranking/status');
      vi.setSystemTime(Date.UTC(2026, 11, 2, 0, 0, 15));
      document.dispatchEvent(new Event('visibilitychange'));
      await heldRolloverRead.arrived;

      fireEvent.click(screen.getByTestId('ranking-reporting-switch'));
      await waitFor(() => {
        expect(screen.getByTestId('ranking-reporting-switch').getAttribute('aria-checked')).toBe('false');
        expect(screen.getByTestId('ranking-participation-state').textContent).toBe('Paused');
        expect(screen.getByText('Today 7.00 K')).toBeTruthy();
      });

      // Wait for the released pre-mutation response body to finish decoding and flush all resulting
      // query and React updates before checking that the paused state was preserved.
      const staleResponse = json(preMutationDay2);
      const readJson = staleResponse.json.bind(staleResponse);
      let resolveJsonDone!: () => void;
      const jsonDone = new Promise<void>((resolve) => { resolveJsonDone = resolve; });
      staleResponse.json = () => readJson().finally(resolveJsonDone);

      await act(async () => {
        heldRolloverRead.release(staleResponse);
        await jsonDone;
        await vi.advanceTimersByTimeAsync(0);
      });
      expect(client.getQueryData<RankingStatus>(QUERY_KEYS.rankingStatus)?.participation_state).toBe('paused');
      expect(screen.getByTestId('ranking-reporting-switch').getAttribute('aria-checked')).toBe('false');
      expect(screen.getByTestId('ranking-participation-state').textContent).toBe('Paused');
    } finally {
      vi.useRealTimers();
    }
  });

  it('cancels a pending initial pre-midnight status fetch so UTC midnight does not keep the previous day totals', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.UTC(2026, 11, 1, 23, 59, 55) });
    try {
      const dec1Status: RankingStatus = {
        ...ACTIVE_STATUS,
        today: { ...ACTIVE_STATUS.today, utc_day: '2026-12-01', local_tokens: 450_000 },
        yesterday: { ...BASE_DAY, utc_day: '2026-11-30' },
      };
      const dec2Status: RankingStatus = {
        ...ACTIVE_STATUS,
        today: { ...ACTIVE_STATUS.today, utc_day: '2026-12-02', local_tokens: 7_000 },
        yesterday: dec1Status.today,
      };

      const heldInitialRead = api.hold('GET', '/management/ranking/status');
      api.on('GET', '/management/ranking/status', () => dec2Status);
      api.on('GET', '/management/ranking/leaderboard', () => LEADERBOARD_COST);

      const { client } = mount('/ranking');
      await heldInitialRead.arrived;
      expect(client.getQueryData(QUERY_KEYS.rankingStatus)).toBeUndefined();

      // Midnight lands while the initial status fetch is still in flight (no cached data yet).
      vi.setSystemTime(Date.UTC(2026, 11, 2, 0, 0, 15));
      document.dispatchEvent(new Event('visibilitychange'));

      expect(await screen.findByText('Today 7.00 K')).toBeTruthy();

      // Releasing the cancelled pre-midnight initial response must not overwrite the new day's totals.
      const staleResponse = json(dec1Status);
      const readJson = staleResponse.json.bind(staleResponse);
      let resolveJsonDone!: () => void;
      const jsonDone = new Promise<void>((resolve) => { resolveJsonDone = resolve; });
      staleResponse.json = () => readJson().finally(resolveJsonDone);

      await act(async () => {
        heldInitialRead.release(staleResponse);
        await jsonDone;
        await vi.advanceTimersByTimeAsync(0);
      });
      expect(client.getQueryData<RankingStatus>(QUERY_KEYS.rankingStatus)?.today.utc_day).toBe('2026-12-02');
      expect(screen.getByText('Today 7.00 K')).toBeTruthy();
      expect(screen.queryByText('Today 450.00 K')).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it('shows top 50 standings by default, lazy-loads pages via infinite scroll with retry, searches full board, and keeps detached self row reachable', async () => {
    const total = 120;
    const allEntries = Array.from({ length: total }, (_, idx) => ({
      rank: idx + 1,
      client_id: idx === 74 ? 'cli_self' : `cli_${idx + 1}`,
      display_name: idx === 74 ? 'SelfRunner' : `Runner-${String(idx + 1).padStart(3, '0')}`,
      avatar_id: '01',
      metric: String((total - idx) * 10000),
    }));
    const selfEntry = allEntries[74]!;
    const neighborEntry = allEntries[73]!;

    // Capture IntersectionObserver instances so the test can deterministically trigger infinite scroll.
    type ObserverRecord = { target: Element; callback: IntersectionObserverCallback };
    const observers: ObserverRecord[] = [];
    const OriginalIO = globalThis.IntersectionObserver;
    class MockIntersectionObserver implements IntersectionObserver {
      readonly root = null;
      readonly rootMargin = '0px';
      readonly thresholds = [0];
      private readonly cb: IntersectionObserverCallback;
      constructor(cb: IntersectionObserverCallback) {
        this.cb = cb;
      }
      observe(target: Element) {
        observers.push({ target, callback: this.cb });
      }
      unobserve(target: Element) {
        const idx = observers.findIndex((o) => o.target === target && o.callback === this.cb);
        if (idx >= 0) observers.splice(idx, 1);
      }
      disconnect() {
        for (let i = observers.length - 1; i >= 0; i -= 1) {
          if (observers[i]!.callback === this.cb) observers.splice(i, 1);
        }
      }
      takeRecords(): IntersectionObserverEntry[] {
        return [];
      }
    }
    const triggerSentinel = (sentinel: Element) => {
      for (const rec of [...observers]) {
        if (rec.target === sentinel) {
          rec.callback(
            [{ isIntersecting: true, target: sentinel } as IntersectionObserverEntry],
            {} as IntersectionObserver,
          );
        }
      }
    };
    globalThis.IntersectionObserver = MockIntersectionObserver as unknown as typeof IntersectionObserver;

    try {
      let failUsageOffset100Once = true;
      api.on('GET', '/management/ranking/status', () => ACTIVE_STATUS);
      api.on('GET', '/management/ranking/leaderboard', ({ query }) => {
        const board = (query.get('board') ?? 'usage') as RankingLeaderboardResponse['board'];
        const limitRaw = query.get('limit');
        const offsetRaw = query.get('offset');
        const offset = offsetRaw ? Number(offsetRaw) : 0;
        const limit = limitRaw ? Number(limitRaw) : total;
        if (board === 'usage' && offset === 100 && failUsageOffset100Once) {
          failUsageOffset100Once = false;
          return json({ error: 'transient page failure', code: 'ranking_unavailable' }, 503);
        }
        const sliced = Number.isFinite(limit) && limit > 0
          ? allEntries.slice(offset, offset + limit)
          : allEntries.slice(offset);
        return {
          board,
          period: 'today',
          start: '2026-04-20',
          end: '2026-04-21',
          generated_at: '2026-04-20T12:00:00Z',
          my_client_id: 'cli_self',
          my_entry: selfEntry,
          my_neighbor: neighborEntry,
          entries: sliced,
          total_entries: total,
        };
      });

      renderWithOmc(
        <div
          data-scroll-root=""
          data-testid="ranking-test-scroll-root"
          ref={(node) => {
            if (!node) return;
            Object.defineProperties(node, {
              clientHeight: { value: 800, configurable: true },
              offsetHeight: { value: 800, configurable: true },
              clientWidth: { value: 960, configurable: true },
              offsetWidth: { value: 960, configurable: true },
            });
            node.getBoundingClientRect = () => ({
              top: 0,
              left: 0,
              right: 960,
              bottom: 800,
              width: 960,
              height: 800,
              x: 0,
              y: 0,
              toJSON: () => ({}),
            });
          }}
        >
          <Routes>
            <Route path="/ranking" element={<ThemeProvider><RankingPage /></ThemeProvider>} />
          </Routes>
        </div>,
        { route: '/ranking' },
      );
      const scrollRoot = screen.getByTestId('ranking-test-scroll-root');
      const page = await screen.findByTestId('ranking-page');
      await waitFor(() => {
        expect(page.querySelector('[role="row"][data-ranking-client="cli_1"]')).not.toBeNull();
      });

      // Default view loads top 50 (virtualized rowgroup sized to 50 rows) + detached self row (rank 75) and infinite-scroll sentinel.
      const rowgroup = page.querySelector<HTMLElement>('[role="rowgroup"]');
      expect(rowgroup?.style.height).toBe(`${50 * 44}px`);
      expect(page.querySelector('[role="row"][data-ranking-client="cli_51"]')).toBeNull();
      expect(page.querySelector('[role="row"][data-ranking-client="cli_self"]')).not.toBeNull();
      expect(screen.getByTestId('ranking-visible-status').textContent).toBe('Showing top 50 of 120');
      expect(screen.getByTestId('ranking-my-gap').textContent).toContain('No. 74');

      // Initial load fetched only top-50 for usage and top-3 summaries for specialty cards.
      const lbCalls = () => api.requests.filter((r) => r.path === '/management/ranking/leaderboard');
      expect(lbCalls().some((r) => r.query.get('board') === 'usage' && r.query.get('limit') === '50' && !r.query.get('offset'))).toBe(true);
      expect(lbCalls().some((r) => r.query.get('board') === 'ttft' && r.query.get('limit') === '3')).toBe(true);
      expect(lbCalls().some((r) => r.query.get('board') === 'usage' && !r.query.get('limit'))).toBe(false);

      // Verify virtualization never resets scrollTop back to 0 on the app's scroll root during pagination,
      // keeps `.is-scrolling` active across page appends without listener teardown, recycles row DOM
      // nodes in place while scrolling across stride boundaries, and restores visual DOM order after settling.
      const originalScrollTop = scrollRoot.scrollTop;
      scrollRoot.scrollTop = 1800;
      fireEvent.scroll(scrollRoot);
      expect(rowgroup?.className).toContain('is-scrolling');
      try {
        // Infinite scroll lazily fetches page 2 (offset=50, limit=50) without requesting the full board.
        triggerSentinel(screen.getByTestId('ranking-scroll-sentinel'));
        await waitFor(() => expect(screen.getByTestId('ranking-visible-status').textContent).toBe('Showing top 100 of 120'));
        expect(scrollRoot.scrollTop).toBe(1800);
        expect(rowgroup?.className).toContain('is-scrolling');
        expect(lbCalls().some((r) => r.query.get('board') === 'usage' && r.query.get('offset') === '50' && r.query.get('limit') === '50')).toBe(true);
        expect(lbCalls().some((r) => r.query.get('board') === 'usage' && !r.query.get('limit'))).toBe(false);

        // Wait for rAF-coalesced window advance to mount the scrolled range around rank 33..75.
        await waitFor(() => {
          expect(page.querySelector('[role="row"][data-ranking-client="cli_60"]')).not.toBeNull();
        });
        expect(page.querySelector('[role="row"][data-ranking-client="cli_1"]')).toBeNull();

        // Advance one stride while steady-state window count holds (43 rows -> 43 rows): the departed
        // top row's DOM element must stay connected in rowgroup and be recycled to a newly entering seat.
        const departedRowNode = page.querySelector<HTMLElement>('[role="row"][data-ranking-client="cli_33"]');
        expect(departedRowNode).not.toBeNull();
        scrollRoot.scrollTop = 2200;
        fireEvent.scroll(scrollRoot);
        await waitFor(() => {
          expect(page.querySelector('[role="row"][data-ranking-client="cli_80"]')).not.toBeNull();
        });
        expect(page.querySelector('[role="row"][data-ranking-client="cli_33"]')).toBeNull();
        expect(rowgroup?.contains(departedRowNode)).toBe(true);
        expect(departedRowNode?.getAttribute('data-ranking-client')).not.toBe('cli_33');

        // Once scroll goes idle (>250ms), `.is-scrolling` clears synchronously and the deferred
        // `React.startTransition` reorder commits visual rank order to the DOM.
        const readDomRanks = () => Array.from(rowgroup?.querySelectorAll<HTMLElement>('[role="row"][data-ranking-client]') ?? [])
          .map((row) => Number(row.querySelector('[role="cell"]')?.textContent));
        const isMonotonicRanks = (ranks: number[]) => ranks.length > 10 && ranks.every((r, idx) => idx === 0 || r > ranks[idx - 1]!);
        await waitFor(() => {
          expect(rowgroup?.className).not.toContain('is-scrolling');
          expect(isMonotonicRanks(readDomRanks())).toBe(true);
        }, { timeout: 1500 });

        // Scrolling another stride recycles slots in place, and pressing Tab before the idle timer
        // synchronously restores visual DOM order so sequential keyboard focus never jumps ranks.
        scrollRoot.scrollTop = 2600;
        fireEvent.scroll(scrollRoot);
        expect(rowgroup?.className).toContain('is-scrolling');
        await waitFor(() => {
          expect(page.querySelector('[role="row"][data-ranking-client="cli_90"]')).not.toBeNull();
        });
        expect(rowgroup?.className).toContain('is-scrolling');
        expect(isMonotonicRanks(readDomRanks())).toBe(false);
        fireEvent.keyDown(document, { key: 'Tab' });
        expect(isMonotonicRanks(readDomRanks())).toBe(true);

        // Even after scroll goes idle and schedules a deferred reorder transition, Tab must stay
        // armed and synchronously restore visual DOM order if pressed before that transition commits.
        await waitFor(() => {
          expect(rowgroup?.className).not.toContain('is-scrolling');
        }, { timeout: 1000 });
        scrollRoot.scrollTop = 2200;
        fireEvent.scroll(scrollRoot);
        await waitFor(() => {
          expect(page.querySelector('[role="row"][data-ranking-client="cli_42"]')).not.toBeNull();
        });
        expect(isMonotonicRanks(readDomRanks())).toBe(false);
        let deferredReorder: (() => void) | null = null;
        const transitionSpy = vi.spyOn(React, 'startTransition').mockImplementation((cb) => {
          deferredReorder = cb;
        });
        try {
          await waitFor(() => {
            expect(rowgroup?.className).not.toContain('is-scrolling');
            expect(deferredReorder).not.toBeNull();
          }, { timeout: 1000 });
          expect(isMonotonicRanks(readDomRanks())).toBe(false);
          fireEvent.keyDown(document, { key: 'Tab' });
          expect(isMonotonicRanks(readDomRanks())).toBe(true);
        } finally {
          transitionSpy.mockRestore();
        }
      } finally {
        scrollRoot.scrollTop = originalScrollTop;
      }

      // Next page failure surfaces an inline Retry button instead of spinning in a loop; clicking Retry completes the list.
      triggerSentinel(screen.getByTestId('ranking-scroll-sentinel'));
      const retryBtn = await screen.findByTestId('ranking-load-more-retry');
      expect(screen.getByTestId('ranking-visible-status').textContent).toBe('Unable to load more standings');
      fireEvent.click(retryBtn);
      await waitFor(() => expect(screen.queryByTestId('ranking-scroll-sentinel')).toBeNull());
      expect(lbCalls().some((r) => r.query.get('board') === 'usage' && r.query.get('offset') === '100' && r.query.get('limit') === '50')).toBe(true);

      // Search lazily fetches the full board and matches a participant beyond rank 100.
      fireEvent.change(screen.getByTestId('ranking-search-input'), { target: { value: 'Runner-115' } });
      await waitFor(() => {
        expect(page.querySelector('[role="row"][data-ranking-client="cli_115"]')).not.toBeNull();
        expect(page.querySelectorAll('[role="row"][data-ranking-client]')).toHaveLength(1);
      });
      fireEvent.change(screen.getByTestId('ranking-search-input'), { target: { value: '' } });

      // Switching boards resets back to the initial top-50 lazy slice.
      fireEvent.click(screen.getByRole('tab', { name: 'Total cost' }));
      await waitFor(() => expect(screen.getByTestId('ranking-visible-status').textContent).toBe('Showing top 50 of 120'));

      // Specialty modal also starts at top 50 and lazy-loads offset=50 on infinite scroll.
      fireEvent.click(screen.getByTestId('ranking-specialty-ttft'));
      const modal = await screen.findByTestId('ranking-specialty-modal');
      await waitFor(() => expect(within(modal).getByTestId('ranking-visible-status').textContent).toBe('Showing top 50 of 120'));
      triggerSentinel(within(modal).getByTestId('ranking-scroll-sentinel'));
      await waitFor(() => expect(within(modal).getByTestId('ranking-visible-status').textContent).toBe('Showing top 100 of 120'));
      expect(lbCalls().some((r) => r.query.get('board') === 'ttft' && r.query.get('offset') === '50' && r.query.get('limit') === '50')).toBe(true);
    } finally {
      globalThis.IntersectionObserver = OriginalIO;
    }
  });
});
