import { fireEvent, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { Route, Routes } from 'react-router-dom';
import { installOmcApi, type OmcApi } from './support/omcApi';
import { renderWithOmc } from './support/render';
import { RankingPage } from '../src/pages/ranking/RankingPage';
import { ThemeProvider } from '../src/theme/ThemeContext';
import type {
  RankingAvatarCatalog,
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

const AVATARS: RankingAvatarCatalog = {
  default_avatar_id: '01',
  avatars: [
    { avatar_id: '01', url: '/avatars/01.webp' },
    { avatar_id: '02', url: '/avatars/02.webp' },
  ],
};

const PREVIEW: RankingPreviewSnapshot = {
  utc_day: '2026-04-20',
  schema_version: 2,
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
  it('completes opt-in GitHub OAuth join with avatar selection and refreshes participation status', async () => {
    let currentStatus = NOT_JOINED_STATUS;
    api.on('GET', '/management/ranking/status', () => currentStatus);
    api.on('GET', '/management/ranking/leaderboard', () => ({
      ...LEADERBOARD_OVERALL,
      my_client_id: currentStatus.client_id,
      my_entry: currentStatus.client_id ? LEADERBOARD_OVERALL.my_entry : null,
    }));
    api.on('GET', '/management/ranking/avatars', () => AVATARS);
    api.on('GET', '/management/ranking/preview', () => PREVIEW);
    api.on('POST', '/management/ranking/register/start', ({ body }) => {
      const payload = (body ?? {}) as { avatar_id?: string };
      expect(payload.avatar_id).toBe('02');
      currentStatus = {
        ...NOT_JOINED_STATUS,
        participation_state: 'pending_oauth',
        has_credential: true,
        pending_oauth: {
          authorize_url: 'https://github.com/login/oauth/authorize?state=test',
          avatar_id: '02',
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

    expect(await screen.findByText('TopLeader')).toBeTruthy();
    fireEvent.click(await screen.findByTestId('ranking-join-btn'));
    expect(await screen.findByTestId('ranking-join-modal')).toBeTruthy();

    const avatarOpt = await screen.findByTestId('ranking-avatar-opt-02');
    fireEvent.click(avatarOpt);
    fireEvent.click(screen.getByTestId('ranking-start-oauth'));

    expect(await screen.findByTestId('ranking-oauth-waiting')).toBeTruthy();
    fireEvent.click(screen.getByTestId('ranking-check-oauth'));

    await waitFor(() => {
      const modal = screen.queryByTestId('ranking-join-modal');
      expect(modal === null || modal.hasAttribute('data-closed') || modal.hasAttribute('hidden')).toBe(true);
    });
    expect((await screen.findAllByText('SelfRunner')).length).toBeGreaterThan(0);
  });

  it('toggles reporting switch and runs manual sync from participation management drawer', async () => {
    let currentStatus = ACTIVE_STATUS;
    api.on('GET', '/management/ranking/status', () => currentStatus);
    api.on('GET', '/management/ranking/leaderboard', () => LEADERBOARD_OVERALL);
    api.on('GET', '/management/ranking/preview', () => PREVIEW);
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
    expect(await screen.findByText('claude-sonnet-4-6')).toBeTruthy();

    fireEvent.click(screen.getByTestId('ranking-drawer-sync-now'));
    await waitFor(() => {
      expect(api.requests.some((r) => r.method === 'POST' && r.path === '/management/ranking/sync')).toBe(true);
    });

    fireEvent.click(screen.getByTestId('ranking-reporting-switch'));
    await waitFor(() => {
      expect(api.requests.some((r) => r.method === 'PUT' && r.path === '/management/ranking/settings')).toBe(true);
    });
  });
});
