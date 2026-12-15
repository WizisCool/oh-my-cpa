import { useState } from 'react';
import { act, fireEvent, screen, waitFor } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { AuthFileDetailDrawer } from '../src/features/oauth/credentials/AuthFileDetailDrawer';
import { OAuthModelRulesDrawer } from '../src/features/oauth/credentials/OAuthModelRulesDrawer';
import { QuotaAutoPauseDrawer } from '../src/features/oauth/credentials/QuotaAutoPauseDrawer';
import { useOAuthWorkspaceActions, type OAuthWorkspaceActions } from '../src/features/oauth/useOAuthWorkspaceActions';
import type { ManagementAuthFile } from '../src/shared/types/managementAuthFile';
import { buildOAuthWorkspaceProjection } from '../src/features/oauth/oauthWorkspaceLogic';
import { installOmcApi, json, type OmcApi } from './support/omcApi';

// The configuration section lists the provider's model catalogue for its excluded-models picker.
function serveProviderCatalog(api: OmcApi) {
  api.on('GET', '/management/auth-files/provider-models', (request) => ({
    provider: request.query.get('provider') ?? '', available: true, models: [],
  }));
}
import { renderWithOmc } from './support/render';

const FILE: ManagementAuthFile = { recovery_supported: true, name: 'claude.json', auth_index: 'exact-claude', type: 'claude', provider: 'claude', disabled: false, unavailable: false, runtime_only: false, success: 0, failed: 0, note: 'Original note' };
const FIELDS = { proxy_url: 'socks5h://%5Bredacted%5D@proxy.example.test:1080', name: FILE.name, note: FILE.note, disable_cooling: false, websockets: false, using_api: false, excluded_models: [], model_aliases: [] };

it('saves credential field changes without sending redacted proxy URLs', async () => {
  const api = installOmcApi({ authFiles: [{ file: FILE, fields: FIELDS }] });
  serveProviderCatalog(api);
  const onClose = vi.fn();
  const onSaved = vi.fn();
  const view = renderWithOmc(<AuthFileDetailDrawer file={FILE} open canEdit initialSection="configuration" onClose={onClose} onSaved={onSaved} onDownload={vi.fn()} />, { isStrict: true });
  try {
    const note = await screen.findByLabelText('Note');
    await waitFor(() => expect((screen.getByLabelText('Prefix') as HTMLInputElement).disabled).toBe(false));
    fireEvent.change(note, { target: { value: 'Updated note' } });
    const saveButton = screen.getByRole('button', { name: 'Save fields' });
    await waitFor(() => expect((saveButton as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(saveButton);
    const writes = () => api.writes('/management/auth-files/fields').map(request => request.body);
    await waitFor(() => expect(writes()).toHaveLength(1));
    await waitFor(() => expect(onSaved).toHaveBeenCalledOnce());
    expect(writes()[0]).not.toHaveProperty('proxy_url');
  } finally {
    view.unmount();
  }
});

it('preserves credential status when only its display name is saved', async () => {
  const file = { ...FILE, status: 'error' };
  const api = installOmcApi({ authFiles: [{ file, fields: FIELDS }] });
  serveProviderCatalog(api);
  api.on('PUT', '/management/auth-files/display-name', () => ({ status: 'ok', display_name: 'Team seat', display_name_version: 1 }));
  const onSaved = vi.fn();
  const view = renderWithOmc(<AuthFileDetailDrawer file={file} open canEdit initialSection="configuration" onClose={vi.fn()} onSaved={onSaved} onDownload={vi.fn()} />);
  try {
    await waitFor(() => expect((screen.getByLabelText('Prefix') as HTMLInputElement).disabled).toBe(false));
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Team seat' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save fields' }));
    await waitFor(() => expect(onSaved).toHaveBeenCalledOnce());
    expect(onSaved.mock.calls[0][0]).toEqual({ ...file, display_name: 'Team seat', display_name_version: 1 });
    expect(api.writes('/management/auth-files/fields')).toHaveLength(0);
  } finally {
    view.unmount();
  }
});

it('reorders excluded models via the row handle and saves the new order', async () => {
  const fields = { ...FIELDS, excluded_models: ['claude-3-5-sonnet-20240620', 'claude-opus-*'] };
  const api = installOmcApi({ authFiles: [{ file: FILE, fields }] });
  api.on('GET', '/management/auth-files/provider-models', (request) => ({
    provider: request.query.get('provider') ?? '',
    available: true,
    models: [{ id: 'claude-3-5-sonnet-20240620', display_name: 'Claude 3.5 Sonnet' }],
  }));
  const onSaved = vi.fn();
  const view = renderWithOmc(
    <AuthFileDetailDrawer file={FILE} open canEdit initialSection="configuration" onClose={vi.fn()} onSaved={onSaved} onDownload={vi.fn()} />,
  );
  try {
    const list = await screen.findByTestId('oauth-excluded-models-typed-rules');
    await waitFor(() => expect(list.querySelectorAll('li[data-rule]')).toHaveLength(2));
    const handles = list.querySelectorAll<HTMLButtonElement>('[data-reorder-handle]');
    expect(handles).toHaveLength(2);
    fireEvent.keyDown(handles[0], { key: 'ArrowDown' });
    await waitFor(() => {
      const order = Array.from(list.querySelectorAll('li[data-rule]')).map(el => el.getAttribute('data-rule'));
      expect(order).toEqual(['claude-opus-*', 'claude-3-5-sonnet-20240620']);
    });
    const saveButton = screen.getByRole('button', { name: 'Save fields' });
    await waitFor(() => expect((saveButton as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(saveButton);
    const writes = () => api.writes('/management/auth-files/fields').map(request => request.body);
    await waitFor(() => expect(writes()).toHaveLength(1));
    expect(writes()[0]).toMatchObject({ excluded_models: ['claude-opus-*', 'claude-3-5-sonnet-20240620'] });
  } finally {
    view.unmount();
  }
});

it('reorders credential model aliases via the row handle and saves the new order', async () => {
  const fields = {
    ...FIELDS,
    model_aliases: [
      { name: 'claude-3-5-sonnet-20240620', alias: 'sonnet', fork: true },
      { name: 'claude-opus-4-1', alias: 'opus', fork: true },
    ],
  };
  const api = installOmcApi({ authFiles: [{ file: FILE, fields }] });
  serveProviderCatalog(api);
  const view = renderWithOmc(
    <AuthFileDetailDrawer file={FILE} open canEdit initialSection="configuration" onClose={vi.fn()} onSaved={vi.fn()} onDownload={vi.fn()} />,
  );
  try {
    const list = await screen.findByTestId('credential-model-aliases-list');
    await waitFor(() => expect(list.querySelectorAll('li[data-alias-row]')).toHaveLength(2));
    const handles = list.querySelectorAll<HTMLButtonElement>('[data-reorder-handle]');
    expect(handles).toHaveLength(2);
    fireEvent.keyDown(handles[0], { key: 'ArrowDown' });
    await waitFor(() => {
      const inputs = Array.from(list.querySelectorAll<HTMLInputElement>('input[placeholder="Client alias"]')).map(el => el.value);
      expect(inputs).toEqual(['opus', 'sonnet']);
    });
    const saveButton = screen.getByRole('button', { name: 'Save fields' });
    await waitFor(() => expect((saveButton as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(saveButton);
    const writes = () => api.writes('/management/auth-files/fields').map(request => request.body);
    await waitFor(() => expect(writes()).toHaveLength(1));
    expect(writes()[0]).toMatchObject({
      model_aliases: [
        { name: 'claude-opus-4-1', alias: 'opus', fork: true },
        { name: 'claude-3-5-sonnet-20240620', alias: 'sonnet', fork: true },
      ],
    });
  } finally {
    view.unmount();
  }
});

it('disables credential model alias reordering when read-only or while saving', async () => {
  const fields = {
    ...FIELDS,
    model_aliases: [
      { name: 'claude-3-5-sonnet-20240620', alias: 'sonnet', fork: true },
      { name: 'claude-opus-4-1', alias: 'opus', fork: true },
    ],
  };
  const api = installOmcApi({ authFiles: [{ file: FILE, fields }] });
  serveProviderCatalog(api);

  // 1. Read-only (canEdit = false)
  const readOnlyView = renderWithOmc(
    <AuthFileDetailDrawer file={FILE} open canEdit={false} initialSection="configuration" onClose={vi.fn()} onSaved={vi.fn()} onDownload={vi.fn()} />,
  );
  try {
    const list = await screen.findByTestId('credential-model-aliases-list');
    await waitFor(() => expect(list.querySelectorAll('li[data-alias-row]')).toHaveLength(2));
    expect(list.querySelectorAll('[data-reorder-handle]')).toHaveLength(0);
    expect((screen.getByRole('button', { name: 'Add mapping' }) as HTMLButtonElement).disabled).toBe(true);
  } finally {
    readOnlyView.unmount();
  }

  // 2. Saving in progress
  let releaseSave!: () => void;
  api.on('PATCH', '/management/auth-files/fields', () => new Promise((resolve) => {
    releaseSave = () => resolve(json({ status: 'ok', file: FILE, fields }));
  }));
  const savingView = renderWithOmc(
    <AuthFileDetailDrawer file={FILE} open canEdit initialSection="configuration" onClose={vi.fn()} onSaved={vi.fn()} onDownload={vi.fn()} />,
  );
  try {
    const list = await screen.findByTestId('credential-model-aliases-list');
    await waitFor(() => expect(list.querySelectorAll('[data-reorder-handle]')).toHaveLength(2));
    const note = await screen.findByLabelText('Note');
    fireEvent.change(note, { target: { value: 'Saving note' } });
    const saveButton = screen.getByRole('button', { name: 'Save fields' });
    await waitFor(() => expect((saveButton as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(saveButton);
    await waitFor(() => expect(list.querySelectorAll('[data-reorder-handle]')).toHaveLength(0));
    expect((screen.getByRole('button', { name: 'Add mapping' }) as HTMLButtonElement).disabled).toBe(true);
    releaseSave();
    await waitFor(() => expect(list.querySelectorAll('[data-reorder-handle]')).toHaveLength(2));
  } finally {
    savingView.unmount();
  }
});

it('edits and saves global OAuth request-scoped error rules for Copilot in OAuthModelRulesDrawer', async () => {
  const api = installOmcApi({});
  serveProviderCatalog(api);
  let storedErrorRules: Record<string, unknown[]> = {
    copilot: [{ status: 400, match: ['context_length'], action: 'stop' }],
  };
  api.on('GET', '/management/auth-files/model-aliases', () => ({ aliases: {} }));
  api.on('GET', '/management/auth-files/excluded-models', () => ({ excluded_models: {} }));
  api.on('GET', '/management/auth-files/request-scoped-errors', () => ({
    request_scoped_errors: storedErrorRules,
  }));
  api.on('PATCH', '/management/auth-files/request-scoped-errors', (request) => {
    const body = request.body as { provider: string; rules: unknown[] };
    storedErrorRules = { ...storedErrorRules, [body.provider]: body.rules };
    return { status: 'ok', provider: body.provider, rules: body.rules };
  });
  const pendingSave = api.hold('PATCH', '/management/auth-files/request-scoped-errors');

  const onSaved = vi.fn();
  const view = renderWithOmc(
    <OAuthModelRulesDrawer
      open
      onClose={vi.fn()}
      onSaved={onSaved}
      providerOptions={['claude', 'codex', 'copilot']}
      initialProvider="copilot"
    />,
  );
  try {
    const errorsTab = await screen.findByTestId('oauth-model-rules-tab-errors');
    expect(errorsTab.textContent).toContain('1');
    fireEvent.click(errorsTab);

    const summary = await screen.findByTestId('oauth-error-rules-summary');
    expect(summary.textContent).toContain('1');

    fireEvent.click(screen.getByRole('button', { name: 'Add rule' }));
    const statusInput = await screen.findByLabelText('Rule 2: Status code') as HTMLInputElement;
    const matchInput = screen.getByLabelText('Rule 2: Pattern') as HTMLInputElement;
    fireEvent.change(statusInput, { target: { value: '429' } });
    // Whitespace-only pattern must surface inline OAuth validation without sending a request.
    fireEvent.change(matchInput, { target: { value: '   ' } });
    const saveButton = screen.getByTestId('oauth-model-rules-save') as HTMLButtonElement;
    await waitFor(() => expect(saveButton.disabled).toBe(false));
    fireEvent.click(saveButton);
    expect(await screen.findByText('A pattern cannot be empty')).toBeTruthy();
    expect(api.writes('/management/auth-files/request-scoped-errors')).toHaveLength(0);

    // Fix the pattern, submit, wait for the request to arrive, verify editor disables while saving, then release.
    fireEvent.change(matchInput, { target: { value: '  rate_limit_exceeded  ' } });
    fireEvent.click(saveButton);
    await pendingSave.arrived;
    await waitFor(() => expect(statusInput.disabled).toBe(true));
    expect(matchInput.disabled).toBe(true);
    expect((screen.getByRole('button', { name: 'Add rule' }) as HTMLButtonElement).disabled).toBe(true);
    pendingSave.release();

    await waitFor(() => expect(api.writes('/management/auth-files/request-scoped-errors')).toHaveLength(1));
    await waitFor(() => expect(onSaved).toHaveBeenCalledOnce());
    expect(api.writes('/management/auth-files/request-scoped-errors')[0].body).toEqual({
      provider: 'copilot',
      rules: [
        { status: 400, match: ['context_length'], action: 'stop' },
        { status: 429, match: ['rate_limit_exceeded'], action: 'continue' },
      ],
    });
    await waitFor(() => expect(saveButton.disabled).toBe(true));
    await waitFor(() => expect((screen.getByLabelText('Rule 2: Status code') as HTMLInputElement).disabled).toBe(false));
  } finally {
    view.unmount();
  }
});

it('saves per-credential auto-pause override from AuthFileDetailDrawer without touching CPA fields', async () => {
  const api = installOmcApi({ authFiles: [{ file: FILE, fields: FIELDS }] });
  serveProviderCatalog(api);
  api.on('PUT', '/preferences/omc_quota_auto_pause', (req) => ({ key: 'omc_quota_auto_pause', value: req.body }));
  const onSaved = vi.fn();
  const view = renderWithOmc(
    <AuthFileDetailDrawer file={FILE} open canEdit initialSection="configuration" autoPauseSupported onClose={vi.fn()} onSaved={onSaved} onDownload={vi.fn()} />,
  );
  try {
    await waitFor(() => expect((screen.getByLabelText('Prefix') as HTMLInputElement).disabled).toBe(false));
    const section = await screen.findByTestId('credential-auto-pause-section');
    fireEvent.click(section.querySelector('button[aria-checked], [role="radio"]') ? screen.getByRole('radio', { name: 'Custom' }) : screen.getByText('Custom'));
    // Custom starts from the global rules; the 5-hour window is off globally here.
    fireEvent.click(await screen.findByRole('switch', { name: '5-hour window' }));
    const fiveHourInput = await screen.findByLabelText(/^5-hour window Stop scheduling/) as HTMLInputElement;
    fireEvent.change(fiveHourInput, { target: { value: '15' } });
    fireEvent.blur(fiveHourInput);

    const saveButton = screen.getByRole('button', { name: 'Save fields' }) as HTMLButtonElement;
    await waitFor(() => expect(saveButton.disabled).toBe(false));
    fireEvent.click(saveButton);

    await waitFor(() => expect(api.writes('/preferences/omc_quota_auto_pause')).toHaveLength(1));
    expect(api.writes('/preferences/omc_quota_auto_pause')[0].body).toEqual({
      five_hour_max_used_percent: null,
      weekly_max_used_percent: null,
      monthly_max_used_percent: null,
      overrides: {
        [FILE.auth_index!]: {
          mode: 'custom',
          five_hour_max_used_percent: 85,
          weekly_max_used_percent: null,
          monthly_max_used_percent: null,
        },
      },
    });
    expect(api.writes('/management/auth-files/fields')).toHaveLength(0);
    await waitFor(() => expect(onSaved).toHaveBeenCalledOnce());
  } finally {
    view.unmount();
  }
});

it('hides the auto-pause rule editor on a credential without whole-schedule windows', async () => {
  const api = installOmcApi({ authFiles: [{ file: FILE, fields: FIELDS }] });
  serveProviderCatalog(api);
  const view = renderWithOmc(
    <AuthFileDetailDrawer file={FILE} open canEdit initialSection="configuration" autoPauseSupported={false} onClose={vi.fn()} onSaved={vi.fn()} onDownload={vi.fn()} />,
  );
  try {
    await waitFor(() => expect((screen.getByLabelText('Prefix') as HTMLInputElement).disabled).toBe(false));
    expect(screen.queryByTestId('credential-auto-pause-section')).toBeNull();
  } finally {
    view.unmount();
  }
});

it('holds the auto-pause rule inert until the credential confirms support', async () => {
  const api = installOmcApi({ authFiles: [{ file: FILE, fields: FIELDS }] });
  serveProviderCatalog(api);
  api.on('PUT', '/preferences/omc_quota_auto_pause', (req) => ({ key: 'omc_quota_auto_pause', value: req.body }));
  // The capability arrives with the quota reading, so it can change after the drawer opens.
  const control: { setSupported?: (value: boolean | undefined) => void } = {};
  const Harness = () => {
    const [supported, setSupported] = useState<boolean | undefined>(undefined);
    control.setSupported = setSupported;
    return (
      <AuthFileDetailDrawer file={FILE} open canEdit initialSection="configuration" autoPauseSupported={supported} onClose={vi.fn()} onSaved={vi.fn()} onDownload={vi.fn()} />
    );
  };
  const view = renderWithOmc(<Harness />);
  try {
    await waitFor(() => expect((screen.getByLabelText('Prefix') as HTMLInputElement).disabled).toBe(false));

    // Unknown: the section is visible so the layout does not jump, and it accepts no input.
    await screen.findByTestId('credential-auto-pause-section');
    fireEvent.click(screen.getByRole('radio', { name: 'Custom' }));
    expect(screen.queryByRole('switch', { name: '5-hour window' })).toBeNull();

    // Confirmed: the operator drafts a rule.
    act(() => control.setSupported?.(true));
    fireEvent.click(screen.getByRole('radio', { name: 'Custom' }));
    fireEvent.click(await screen.findByRole('switch', { name: '5-hour window' }));

    // Withdrawn: the draft neither enables Save nor reaches the preference.
    act(() => control.setSupported?.(false));
    await waitFor(() => expect(screen.queryByTestId('credential-auto-pause-section')).toBeNull());
    const saveButton = screen.getByRole('button', { name: 'Save fields' }) as HTMLButtonElement;
    expect(saveButton.disabled).toBe(true);
    fireEvent.click(saveButton);
    await waitFor(() => expect(api.writes('/preferences/omc_quota_auto_pause')).toHaveLength(0));
  } finally {
    view.unmount();
  }
});

it('renders global auto-pause thresholds and resumes an actively paused credential in QuotaAutoPauseDrawer', async () => {
  const nowMS = Date.parse('2026-10-10T10:00:00Z');
  const api = installOmcApi({
    preferences: {
      omc_quota_auto_pause: { five_hour_max_used_percent: 90, weekly_max_used_percent: 95 },
    },
  });
  api.on('PUT', '/preferences/omc_quota_auto_pause', (req) => ({ key: 'omc_quota_auto_pause', value: req.body }));

  const pausedFile: ManagementAuthFile = { ...FILE, disabled: true };
  const projection = buildOAuthWorkspaceProjection(
    [pausedFile],
    [{
      auth_index: FILE.auth_index!,
      name: FILE.name,
      type: 'claude',
      provider: 'claude',
      disabled: true,
      status: 'healthy',
      observed_at_ms: nowMS,
      windows: [],
      recommendation: { status: 'healthy', priority: 'none', action: 'none', reason: '' },
      capabilities: { refresh_supported: true, clear_cooldown_supported: true, reset_credit_supported: false, auto_pause_supported: true },
      quota_exceeded: false,
      auto_pause: {
        is_active: true,
        reason_window: 'five_hour',
        used_percent: 92,
        threshold_percent: 90,
        paused_at_ms: nowMS - 60_000,
        reset_at_ms: nowMS + 3_540_000,
        recover_at_ms: nowMS + 3_600_000,
      },
    }],
    [],
  );
  const onResumeCredential = vi.fn().mockResolvedValue(true);
  const view = renderWithOmc(
    <QuotaAutoPauseDrawer
      open
      onClose={vi.fn()}
      records={projection.records}
      nowMS={nowMS}
      onResumeCredential={onResumeCredential}
    />,
  );
  try {
    const fiveHourInput = await screen.findByTestId('auto-pause-five-hour-input') as HTMLInputElement;
    expect(fiveHourInput.value).toBe('10');
    fireEvent.change(fiveHourInput, { target: { value: '12' } });
    // Switching a window back on restores its last threshold; switching it off stores none.
    fireEvent.click(screen.getByTestId('auto-pause-weekly-switch'));
    expect(screen.queryByTestId('auto-pause-weekly-input')).toBeNull();
    fireEvent.click(screen.getByTestId('auto-pause-weekly-switch'));
    expect((await screen.findByTestId('auto-pause-weekly-input') as HTMLInputElement).value).toBe('5');
    fireEvent.click(screen.getByTestId('auto-pause-weekly-switch'));
    fireEvent.click(screen.getByTestId('auto-pause-monthly-switch'));
    const monthlyInput = await screen.findByTestId('auto-pause-monthly-input') as HTMLInputElement;
    fireEvent.change(monthlyInput, { target: { value: '1' } });
    fireEvent.blur(monthlyInput);
    fireEvent.blur(fiveHourInput);

    const saveBtn = screen.getByTestId('quota-auto-pause-save') as HTMLButtonElement;
    await waitFor(() => expect(saveBtn.disabled).toBe(false));
    fireEvent.click(saveBtn);
    await waitFor(() => expect(api.writes('/preferences/omc_quota_auto_pause')).toHaveLength(1));
    expect(api.writes('/preferences/omc_quota_auto_pause')[0].body).toEqual({
      five_hour_max_used_percent: 88,
      weekly_max_used_percent: null,
      monthly_max_used_percent: 99,
    });

    const resumeBtn = screen.getByTestId(`auto-pause-resume-${FILE.auth_index}`);
    fireEvent.click(resumeBtn);
    await waitFor(() => expect(onResumeCredential).toHaveBeenCalledTimes(1));
  } finally {
    view.unmount();
  }
});

it('restores a switched-off threshold after QuotaAutoPauseDrawer closes and reopens', async () => {
  installOmcApi({
    preferences: { omc_quota_auto_pause: { five_hour_max_used_percent: null, weekly_max_used_percent: null } },
  });
  const nowMS = Date.parse('2026-10-10T10:00:00Z');
  let setDrawerOpen: (open: boolean) => void = () => {};
  const Host = () => {
    const [open, setOpen] = useState(true);
    setDrawerOpen = setOpen;
    return <QuotaAutoPauseDrawer open={open} onClose={() => setOpen(false)} records={[]} nowMS={nowMS} onResumeCredential={vi.fn().mockResolvedValue(true)} />;
  };
  const view = renderWithOmc(<Host />);
  try {
    fireEvent.click(await screen.findByTestId('auto-pause-five-hour-switch'));
    const input = await screen.findByTestId('auto-pause-five-hour-input') as HTMLInputElement;
    fireEvent.change(input, { target: { value: '30' } });
    fireEvent.blur(input);
    fireEvent.click(screen.getByTestId('auto-pause-five-hour-switch'));

    // The drawer body unmounts while closed; the parent drawer component stays mounted.
    act(() => setDrawerOpen(false));
    await waitFor(() => expect(screen.queryByTestId('auto-pause-five-hour-switch')).toBeNull());
    act(() => setDrawerOpen(true));

    fireEvent.click(await screen.findByTestId('auto-pause-five-hour-switch'));
    expect((await screen.findByTestId('auto-pause-five-hour-input') as HTMLInputElement).value).toBe('30');
  } finally {
    view.unmount();
  }
});

it('disables clearing an override while a global threshold save is in flight', async () => {
  const api = installOmcApi({
    preferences: {
      omc_quota_auto_pause: {
        five_hour_max_used_percent: 80,
        weekly_max_used_percent: null,
        overrides: {
          [FILE.auth_index!]: { mode: 'off' },
        },
      },
    },
  });
  const held = api.hold('PUT', '/preferences/omc_quota_auto_pause');

  const view = renderWithOmc(
    <QuotaAutoPauseDrawer
      open
      onClose={vi.fn()}
      records={[]}
      nowMS={Date.parse('2026-10-10T10:00:00Z')}
      onResumeCredential={vi.fn().mockResolvedValue(true)}
    />,
  );
  try {
    const fiveHourInput = await screen.findByTestId('auto-pause-five-hour-input') as HTMLInputElement;
    fireEvent.change(fiveHourInput, { target: { value: '10' } });
    fireEvent.blur(fiveHourInput);

    const saveBtn = screen.getByTestId('quota-auto-pause-save') as HTMLButtonElement;
    const clearBtn = screen.getByRole('button', { name: 'Use global default' }) as HTMLButtonElement;
    expect(clearBtn.disabled).toBe(false);

    fireEvent.click(saveBtn);
    await held.arrived;
    await waitFor(() => expect(clearBtn.disabled).toBe(true));
    fireEvent.click(clearBtn);
    expect(api.writes('/preferences/omc_quota_auto_pause')).toHaveLength(1);

    held.release(json({ error: 'failed' }, 500));
    await waitFor(() => expect(clearBtn.disabled).toBe(false));
    expect(api.state.preferences['omc_quota_auto_pause']).toEqual({
      five_hour_max_used_percent: 80,
      weekly_max_used_percent: null,
      overrides: {
        [FILE.auth_index!]: { mode: 'off' },
      },
    });
  } finally {
    view.unmount();
  }
});

it('shows retry state in QuotaAutoPauseDrawer when preferences fail to load and recovers on retry', async () => {
  const api = installOmcApi({
    preferences: {
      omc_quota_auto_pause: {
        five_hour_max_used_percent: 85,
        weekly_max_used_percent: 100,
        overrides: {
          [FILE.auth_index!]: { mode: 'custom', five_hour_max_used_percent: 100, weekly_max_used_percent: 90 },
        },
      },
    },
  });
  let shouldFail = true;
  api.on('GET', '/preferences', () => (
    shouldFail
      ? json({ error: 'database unavailable' }, 503)
      : { preferences: api.state.preferences, time_zone: { timezone: '', server_timezone: 'UTC', effective_timezone: 'UTC' } }
  ));

  const view = renderWithOmc(
    <QuotaAutoPauseDrawer
      open
      onClose={vi.fn()}
      records={[]}
      nowMS={Date.parse('2026-10-10T10:00:00Z')}
      onResumeCredential={vi.fn().mockResolvedValue(true)}
    />,
  );
  try {
    const failure = await screen.findByTestId('quota-auto-pause-load-failure');
    expect(failure.textContent).toContain('database unavailable');
    shouldFail = false;
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    const fiveHourInput = await screen.findByTestId('auto-pause-five-hour-input') as HTMLInputElement;
    expect(fiveHourInput.value).toBe('15');
    expect(screen.queryByTestId('auto-pause-weekly-input')).toBeNull();
    // A stored threshold of 100 reads as off; 90% used reads as 10% remaining.
    expect(screen.getByTestId('quota-auto-pause-overrides-list').textContent).toContain('5-hour off, weekly pauses at 10% remaining, monthly off');
  } finally {
    view.unmount();
  }
});

it('initializes safe fields when auto-pause is edited first and preserves partial auto-pause save baseline on retry', async () => {
  const fieldsWithPrefix = { ...FIELDS, prefix: 'team-', note: 'Saved note' };
  const api = installOmcApi({
    authFiles: [{ file: FILE, fields: fieldsWithPrefix }],
    preferences: { omc_quota_auto_pause: { five_hour_max_used_percent: 90, weekly_max_used_percent: null } },
  });
  serveProviderCatalog(api);
  const heldSafeFields = api.hold('GET', '/management/auth-files/safe-fields');
  api.on('PUT', '/preferences/omc_quota_auto_pause', (req) => ({ key: 'omc_quota_auto_pause', value: req.body }));
  let rejectFields = true;
  api.on('PATCH', '/management/auth-files/fields', () => (
    rejectFields ? json({ error: 'cpa rejected' }, 502) : { status: 'ok', file: FILE, fields: { ...fieldsWithPrefix, prefix: 'next-' } }
  ));

  const onSaved = vi.fn();
  const view = renderWithOmc(
    <AuthFileDetailDrawer file={FILE} open canEdit initialSection="configuration" autoPauseSupported onClose={vi.fn()} onSaved={onSaved} onDownload={vi.fn()} />,
  );
  try {
    await heldSafeFields.arrived;
    // Edit auto-pause before safe-fields load completes.
    const section = await screen.findByTestId('credential-auto-pause-section');
    fireEvent.click(section.querySelector('button[aria-checked], [role="radio"]') ? screen.getByRole('radio', { name: 'Off' }) : screen.getByText('Off'));

    heldSafeFields.release();
    const prefixInput = await screen.findByLabelText('Prefix') as HTMLInputElement;
    await waitFor(() => expect(prefixInput.disabled).toBe(false));
    expect(prefixInput.value).toBe('team-');

    // Edit prefix too, then fail CPA fields write after auto-pause preference succeeds.
    fireEvent.change(prefixInput, { target: { value: 'next-' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save fields' }));
    await waitFor(() => expect(api.writes('/preferences/omc_quota_auto_pause')).toHaveLength(1));
    await waitFor(() => expect(api.writes('/management/auth-files/fields')).toHaveLength(1));

    // Reselecting 'Default' (inherit) after partial save must remain dirty and persist on retry.
    fireEvent.click(screen.getByRole('radio', { name: 'Default' }));
    rejectFields = false;
    fireEvent.click(screen.getByRole('button', { name: 'Save fields' }));
    await waitFor(() => expect(api.writes('/preferences/omc_quota_auto_pause')).toHaveLength(2));
    expect(api.writes('/preferences/omc_quota_auto_pause')[1].body).toEqual({
      five_hour_max_used_percent: 90,
      weekly_max_used_percent: null,
      monthly_max_used_percent: null,
    });
    await waitFor(() => expect(onSaved).toHaveBeenCalledOnce());
  } finally {
    view.unmount();
  }
});

it('explicitly sets disabled=false on resume and returns the real mutation outcome when another toggle is pending', async () => {
  const pausedFile: ManagementAuthFile = { ...FILE, disabled: true };
  const secondFile: ManagementAuthFile = { ...FILE, name: 'second.json', auth_index: 'second-idx', disabled: false };
  const api = installOmcApi({
    authFiles: [{ file: pausedFile, fields: FIELDS }, { file: secondFile, fields: { ...FIELDS, name: secondFile.name } }],
  });
  const projection = buildOAuthWorkspaceProjection([pausedFile, secondFile], [], []);
  const heldSecond = api.hold('PATCH', '/management/auth-files/status');
  api.on('PATCH', '/management/auth-files/status', (req) => {
    const body = req.body as { name: string; disabled: boolean };
    if (body.name === FILE.name) {
      return json({ error: 'cpa error' }, 500);
    }
    return { status: 'ok', disabled: body.disabled };
  });

  let latestActions!: OAuthWorkspaceActions;
  function Harness() {
    const [selected, setSelected] = useState<string[]>([]);
    const actions = useOAuthWorkspaceActions(projection.records, selected, setSelected, vi.fn());
    latestActions = actions;
    return null;
  }

  const view = renderWithOmc(<Harness />);
  try {
    // Hold second credential's status mutation so optimistic cache rollback is deferred while first fails.
    const secondPromise = latestActions.toggleOne(projection.records[1]);
    await heldSecond.arrived;

    expect(await latestActions.resumeOne(projection.records[0])).toBe(false);
    heldSecond.release();
    await secondPromise;

    api.on('PATCH', '/management/auth-files/status', (req) => ({ status: 'ok', disabled: (req.body as { disabled: boolean }).disabled }));
    // The first record has no active hold. Seed it as enabled while retaining the stale row.
    view.client.setQueryData(['management-auth-files'], { files: [{ ...pausedFile, disabled: false }] });
    expect(await latestActions.resumeOne(projection.records[0])).toBe(true);
    const write = api.writes('/management/auth-files/status').at(-1)!;
    expect(write.body).toEqual({ name: FILE.name, auth_index: FILE.auth_index, disabled: false });
    expect(new Headers(write.init.headers).get('X-OMC-Sync')).toBe('1');
  } finally {
    view.unmount();
  }
});

it('shows and patches HTTP to WebSockets only for Codex credentials', async () => {
  const codexFile: ManagementAuthFile = {
    ...FILE,
    name: 'codex.json',
    auth_index: 'exact-codex',
    type: 'codex',
    provider: 'codex',
  };
  const codexFields = { ...FIELDS, name: codexFile.name, http_to_websockets: false };
  const api = installOmcApi({
    authFiles: [
      { file: codexFile, fields: codexFields },
      { file: FILE, fields: FIELDS },
    ],
  });
  serveProviderCatalog(api);

  // Non-Codex (Claude) drawer hides the Codex-only HTTP to WebSockets switch.
  const claudeView = renderWithOmc(
    <AuthFileDetailDrawer file={FILE} open canEdit initialSection="configuration" onClose={vi.fn()} onSaved={vi.fn()} onDownload={vi.fn()} />,
  );
  try {
    await waitFor(() => expect((screen.getByLabelText('Prefix') as HTMLInputElement).disabled).toBe(false));
    expect(screen.getByRole('switch', { name: 'WebSockets' })).toBeTruthy();
    expect(screen.queryByRole('switch', { name: 'HTTP to WebSockets' })).toBeNull();
  } finally {
    claudeView.unmount();
  }

  // Codex drawer shows the switch, enables it, and patches only http_to_websockets.
  const onSaved = vi.fn();
  const codexView = renderWithOmc(
    <AuthFileDetailDrawer file={codexFile} open canEdit initialSection="configuration" onClose={vi.fn()} onSaved={onSaved} onDownload={vi.fn()} />,
  );
  try {
    const toggle = await screen.findByRole('switch', { name: 'HTTP to WebSockets' });
    await waitFor(() => expect((toggle as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(toggle);
    const saveButton = screen.getByRole('button', { name: 'Save fields' });
    await waitFor(() => expect((saveButton as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(saveButton);
    const writes = () => api.writes('/management/auth-files/fields').map((request) => request.body);
    await waitFor(() => expect(writes()).toHaveLength(1));
    await waitFor(() => expect(onSaved).toHaveBeenCalledOnce());
    expect(writes()[0]).toEqual({ name: 'codex.json', auth_index: 'exact-codex', http_to_websockets: true });
  } finally {
    codexView.unmount();
  }
});

it('hydrates stored HTTP to WebSockets once safe-fields resolves even after Note was edited while pending', async () => {
  const codexFile: ManagementAuthFile = {
    ...FILE,
    name: 'codex-delayed.json',
    auth_index: 'exact-codex-delayed',
    type: 'codex',
    provider: 'codex',
    note: 'Initial note',
  };
  const codexFields = { ...FIELDS, name: codexFile.name, note: codexFile.note, http_to_websockets: true };
  const api = installOmcApi({
    authFiles: [{ file: codexFile, fields: codexFields }],
  });
  serveProviderCatalog(api);
  const safeFieldsHold = api.hold('GET', '/management/auth-files/safe-fields');

  const onSaved = vi.fn();
  const view = renderWithOmc(
    <AuthFileDetailDrawer file={codexFile} open canEdit initialSection="configuration" onClose={vi.fn()} onSaved={onSaved} onDownload={vi.fn()} />,
  );
  try {
    await safeFieldsHold.arrived;
    const note = await screen.findByLabelText('Note');
    const toggle = screen.getByRole('switch', { name: 'HTTP to WebSockets' }) as HTMLButtonElement;
    expect(toggle.disabled).toBe(true);

    // Edit Note while safe-fields is still in flight.
    fireEvent.change(note, { target: { value: 'Edited while loading' } });

    // Resolve safe-fields with http_to_websockets: true.
    safeFieldsHold.release();
    await waitFor(() => expect(toggle.disabled).toBe(false));
    await waitFor(() => expect(toggle.getAttribute('aria-checked')).toBe('true'));
    expect((note as HTMLTextAreaElement).value).toBe('Edited while loading');

    // Turning the switch off must send both the Note edit and http_to_websockets: false.
    fireEvent.click(toggle);
    await waitFor(() => expect(toggle.getAttribute('aria-checked')).toBe('false'));
    fireEvent.click(screen.getByRole('button', { name: 'Save fields' }));

    const writes = () => api.writes('/management/auth-files/fields').map((request) => request.body);
    await waitFor(() => expect(writes()).toHaveLength(1));
    await waitFor(() => expect(onSaved).toHaveBeenCalledOnce());
    expect(writes()[0]).toEqual({
      name: 'codex-delayed.json',
      auth_index: 'exact-codex-delayed',
      note: 'Edited while loading',
      http_to_websockets: false,
    });
  } finally {
    view.unmount();
  }
});
