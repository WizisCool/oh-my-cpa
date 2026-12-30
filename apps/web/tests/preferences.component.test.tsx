import React from 'react';
import { act, fireEvent, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useKeyedPreference, usePreference, type PreferenceWrite } from '../src/shared/hooks/usePreference';
import { useLocalPreference } from '../src/shared/hooks/useLocalPreference';
import { installOmcApi, json as jsonResponse, type OmcApi } from './support/omcApi';
import { renderWithOmc } from './support/render';
import { TokenDisplayProvider, useTokenDisplayStyle } from '../src/shared/types/tokenDisplayContext';
import { MotionPreferenceSync, MotionProvider, useReducedMotionPreference } from '../src/shared/hooks/useReducedMotionPreference';
import { usePrefersReducedMotion } from '../src/shared/hooks/usePrefersReducedMotion';
import { isMotionReduced, REDUCED_MOTION_QUERY } from '../src/shared/utils/motionPreference';
import { ContextReadout } from '../src/shared/components/workspace/ContextReadout';
import { OmcSettingsPage } from '../src/features/settings/OmcSettingsPage';
import { DataSettings } from '../src/features/settings/components/DataSettings';
import { GitHubTokenRow } from '../src/features/settings/components/GitHubTokenRow';
import { OutboundProxyRow } from '../src/features/settings/components/OutboundProxyRow';
import { ThemeProvider } from '../src/shared/theme/ThemeContext';
import { OMC_SETTINGS_SECTIONS, omcSettingRowId } from '../src/shared/types/omcSettings';
import { lightSettingRow } from '../src/shared/utils/settingArrival';

function deferred<Value>() {
  let resolve!: (value: Value) => void;
  const promise = new Promise<Value>(complete => { resolve = complete; });
  return { promise, resolve };
}

const parseString = (raw: unknown) => typeof raw === 'string' ? raw : undefined;
let writeResults: Promise<PreferenceWrite>[];
let api: OmcApi;
let isDraining: boolean;
let stored: Record<string, unknown>;
let writes: { key: string; value: unknown; options: RequestInit; response: ReturnType<typeof deferred<Response>> }[];

const reads = () => api.requests.filter(request => request.method === 'GET' && request.path === '/preferences').length;

function PreferenceControl({ name, preferenceKey = 'omc_tps_calculation_mode' }: { name: string; preferenceKey?: string }) {
  const preference = usePreference(preferenceKey, 'exclude_ttft', parseString);
  return <section aria-label={name}>
    <output aria-label={`${name} value`}>{preference.value}</output>
    <output aria-label={`${name} ready`}>{String(preference.ready)}</output>
    <output aria-label={`${name} loaded`}>{String(preference.loaded)}</output>
    <button onClick={() => { writeResults.push(preference.set('include_ttft')); }}>{name} include</button>
    <button onClick={() => { writeResults.push(preference.set('exclude_ttft')); }}>{name} exclude</button>
  </section>;
}

function DisplayControl() {
  const { setStyle } = useTokenDisplayStyle();
  return <>
    <button onClick={() => { setStyle('full'); }}>Full token reading</button>
    <ContextReadout usedTokens={10_000} windowTokens={100_000} />
  </>;
}

const mount = (children: React.ReactNode) => renderWithOmc(children, { isStrict: true });

async function completeWrite(index: number, status = 200, error = 'write_busy') {
  const write = writes[index];
  await act(async () => {
    if (status === 200) stored[write.key] = write.value;
    write.response.resolve(jsonResponse(status === 200 ? { key: write.key, value: write.value } : { error }, status));
    await writeResults[index];
  });
}

beforeEach(() => {
  writeResults = [];
  isDraining = false;
  writes = [];
  api = installOmcApi();
  // The store itself is what each test seeds and reads back; a write lands in it only
  // when the test completes that write, so an in-flight write is observable.
  stored = api.state.preferences;
  api.on('PUT', /^\/preferences\//, request => {
    const response = deferred<Response>();
    writes.push({ key: request.path.split('/').pop()!, value: request.body, options: request.init, response });
    if (isDraining) response.resolve(jsonResponse({ key: writes.at(-1)!.key, value: writes.at(-1)!.value }));
    return response.promise;
  });
});

afterEach(async () => {
  // Drain admitted and subsequently queued writes even when an assertion fails;
  // the production per-key queue must not become the next test's fixture.
  await act(async () => {
    isDraining = true;
    for (const write of writes) write.response.resolve(jsonResponse({ key: write.key, value: write.value }));
    await Promise.all(writeResults);
  });
});

describe('real preference hook and cache integration', () => {
  it('says when CPA takes another route than the stored one, and applies the stored one from there', async () => {
    const settings = { mode: 'proxy', address: 'http://proxy.test:8080', has_credentials: true, no_proxy: '.internal', revision: 1, cpa_revision: 'cpa-1', cpa_in_sync: false };
    api.on('GET', '/management/outbound-proxy', () => jsonResponse(settings));
    api.on('PUT', '/management/outbound-proxy', () => jsonResponse({ ...settings, revision: 2, cpa_revision: 'cpa-2', cpa_in_sync: true }));
    mount(<OutboundProxyRow />);
    const drift = "CPA's network route differs from this setting. Apply the setting to synchronize it.";
    expect(await screen.findByText(drift)).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Apply network settings' }));
    await waitFor(() => expect(screen.queryByText(drift)).toBeNull());
    expect(api.requests.find(entry => entry.method === 'PUT')?.body)
      .toEqual({ mode: 'proxy', no_proxy: '.internal', revision: 1, cpa_revision: 'cpa-1' });
  });

  it('saves proxy exclusions without resending unchanged credentials', async () => {
    const settings = { mode: 'proxy', address: 'http://proxy.test:8080', has_credentials: true, no_proxy: '', revision: 1, cpa_revision: 'cpa-1', cpa_in_sync: true };
    api.on('GET', '/management/outbound-proxy', () => jsonResponse(settings));
    api.on('PUT', '/management/outbound-proxy', () => jsonResponse({ ...settings, no_proxy: '.internal', revision: 2, cpa_revision: 'cpa-2' }));
    mount(<OutboundProxyRow />);
    expect(await screen.findByText('http://proxy.test:8080')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Edit: Network proxy' }));
    const exclusions = await screen.findByLabelText('OMC proxy exclusions');
    const save = screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement;
    expect(save.disabled).toBe(true);
    fireEvent.change(exclusions, { target: { value: '.internal' } });
    expect(save.disabled).toBe(false);
    fireEvent.submit(exclusions.closest('form')!);
    await waitFor(() => expect(api.requests.some(request => request.method === 'PUT' && request.path === '/management/outbound-proxy')).toBe(true));
    const request = api.requests.find(entry => entry.method === 'PUT' && entry.path === '/management/outbound-proxy');
    expect(request?.body).toEqual({ mode: 'proxy', no_proxy: '.internal', revision: 1, cpa_revision: 'cpa-1' });
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  });

  it('waits for a held read, shares one StrictMode query and publishes optimistic updates to both readers', async () => {
    const read = api.hold('GET', '/preferences');
    mount(<><PreferenceControl name="first" /><PreferenceControl name="second" /></>);
    expect(screen.getByLabelText('first ready').textContent).toBe('false');
    expect(screen.getByLabelText('first loaded').textContent).toBe('false');
    expect(screen.getByLabelText('first value').textContent).toBe('exclude_ttft');
    await act(async () => { read.release(jsonResponse({ preferences: { omc_tps_calculation_mode: 'include_ttft' } })); });
    await waitFor(() => expect(screen.getByLabelText('second value').textContent).toBe('include_ttft'));
    expect(reads()).toBe(1);
    expect(screen.getByLabelText('first ready').textContent).toBe('true');
    expect(screen.getByLabelText('first loaded').textContent).toBe('true');
    fireEvent.click(screen.getByRole('button', { name: 'first exclude' }));
    await waitFor(() => expect(writes).toHaveLength(1));
    await waitFor(() => expect(screen.getByLabelText('second value').textContent).toBe('exclude_ttft'));
    expect(stored.omc_tps_calculation_mode).toBeUndefined();
    expect(writes[0].options.keepalive).toBe(true);
    await completeWrite(0);
    expect(await writeResults[0]).toEqual({ ok: true });
    expect(reads()).toBe(1);
  });

  it('rolls back a refused optimistic write, presents the real feedback and permits a subsequent save', async () => {
    stored.omc_tps_calculation_mode = 'include_ttft';
    mount(<PreferenceControl name="setting" />);
    await waitFor(() => expect(screen.getByLabelText('setting value').textContent).toBe('include_ttft'));
    fireEvent.click(screen.getByRole('button', { name: 'setting exclude' }));
    await waitFor(() => expect(writes).toHaveLength(1));
    await waitFor(() => expect(screen.getByLabelText('setting value').textContent).toBe('exclude_ttft'));
    await completeWrite(0, 503);
    expect(await writeResults[0]).toEqual({ ok: false });
    await waitFor(() => expect(screen.getByLabelText('setting value').textContent).toBe('include_ttft'));
    await screen.findByText('write_busy');
    expect(stored.omc_tps_calculation_mode).toBe('include_ttft');
    fireEvent.click(screen.getByRole('button', { name: 'setting exclude' }));
    await waitFor(() => expect(writes).toHaveLength(2));
    await completeWrite(1);
    expect(await writeResults[1]).toEqual({ ok: true });
    expect(stored.omc_tps_calculation_mode).toBe('exclude_ttft');
    expect(reads()).toBe(1);
  });

  it('serializes a key and never lets an older failure erase a newer optimistic intent', async () => {
    mount(<PreferenceControl name="setting" />);
    await waitFor(() => expect(screen.getByLabelText('setting ready').textContent).toBe('true'));
    fireEvent.click(screen.getByRole('button', { name: 'setting include' }));
    await waitFor(() => expect(writes).toHaveLength(1));
    fireEvent.click(screen.getByRole('button', { name: 'setting exclude' }));
    fireEvent.click(screen.getByRole('button', { name: 'setting include' }));
    await act(async () => { await Promise.resolve(); });
    expect(writes).toHaveLength(1);
    await completeWrite(0, 503);
    await waitFor(() => expect(writes).toHaveLength(2));
    await waitFor(() => expect(screen.getByLabelText('setting value').textContent).toBe('include_ttft'));
    await completeWrite(1);
    await waitFor(() => expect(writes).toHaveLength(3));
    await completeWrite(2);
    expect(await Promise.all(writeResults)).toEqual([{ ok: false }, { ok: true }, { ok: true }]);
    expect(stored.omc_tps_calculation_mode).toBe('include_ttft');
  });

  it('does not serialize unrelated keys behind a held write', async () => {
    mount(<><PreferenceControl name="tps" /><PreferenceControl name="tokens" preferenceKey="omc_token_style" /></>);
    await waitFor(() => expect(screen.getByLabelText('tps ready').textContent).toBe('true'));
    fireEvent.click(screen.getByRole('button', { name: 'tps include' }));
    await waitFor(() => expect(writes).toHaveLength(1));
    fireEvent.click(screen.getByRole('button', { name: 'tokens include' }));
    await waitFor(() => expect(writes).toHaveLength(2));
    expect(writes.map(write => write.key)).toEqual(['omc_tps_calculation_mode', 'omc_token_style']);
    await completeWrite(1);
    expect(stored.omc_token_style).toBe('include_ttft');
    expect(stored.omc_tps_calculation_mode).toBeUndefined();
    await completeWrite(0);
  });

  it('completes an already admitted keepalive write after unmount and reads it on a fresh mount', async () => {
    const view = mount(<PreferenceControl name="setting" />);
    await waitFor(() => expect(screen.getByLabelText('setting ready').textContent).toBe('true'));
    fireEvent.click(screen.getByRole('button', { name: 'setting include' }));
    await waitFor(() => expect(writes).toHaveLength(1));
    view.unmount();
    await completeWrite(0);
    mount(<PreferenceControl name="reopened" />);
    await waitFor(() => expect(screen.getByLabelText('reopened value').textContent).toBe('include_ttft'));
    expect(reads()).toBe(2);
  });

  it('exposes a usable fallback after a failed initial read rather than remaining unready', async () => {
    api.on('GET', '/preferences', () => jsonResponse({ error: 'database is unavailable' }, 503));
    mount(<PreferenceControl name="setting" />);
    await waitFor(() => expect(screen.getByLabelText('setting ready').textContent).toBe('true'));
    expect(screen.getByLabelText('setting value').textContent).toBe('exclude_ttft');
    // Usable is not the same as known: a write derived from the stored document must wait.
    expect(screen.getByLabelText('setting loaded').textContent).toBe('false');
    expect(reads()).toBe(1);
  });

  it('isolates each preference while publishing its own updates with stable parsed values', async () => {
    stored.usage_events_columns = { provider: 200 };
    const parse = vi.fn((raw: unknown) => typeof raw === 'object' && raw !== null ? { ...(raw as object) } : undefined);
    const fallback = {};
    const values: object[] = [];
    function Columns() {
      const preference = usePreference('usage_events_columns', fallback, parse);
      values.push(preference.value);
      return <output aria-label="columns ready">{String(preference.ready)}</output>;
    }
    const { client } = mount(<><Columns /><PreferenceControl name="theme" preferenceKey="omc_theme" /></>);
    await waitFor(() => expect(screen.getByLabelText('columns ready').textContent).toBe('true'));
    const value = values.at(-1);
    const renderCount = values.length;
    await act(async () => { client.setQueryData(['preferences'], { ...stored, omc_theme: 'dark' }); });
    await waitFor(() => expect(screen.getByLabelText('theme value').textContent).toBe('dark'));
    expect(values).toHaveLength(renderCount);
    expect(values.at(-1)).toBe(value);
    await act(async () => { client.setQueryData(['preferences'], { ...stored, usage_events_columns: { provider: 240 } }); });
    await waitFor(() => expect(values.at(-1)).toEqual({ provider: 240 }));
    expect(values.at(-1)).not.toBe(value);
  });
});

describe('shared provider and real rendered consumer', () => {
  it('updates the context meter accessible reading through the real provider, hook and API client', async () => {
    stored.omc_token_style = 'short';
    mount(<TokenDisplayProvider><DisplayControl /></TokenDisplayProvider>);
    const meter = await screen.findByRole('meter');
    await waitFor(() => expect(meter.getAttribute('aria-valuetext')).toContain('10K'));
    fireEvent.click(screen.getByRole('button', { name: 'Full token reading' }));
    await waitFor(() => expect(writes).toHaveLength(1));
    expect(writes[0].key).toBe('omc_token_style');
    expect(writes[0].value).toBe('full');
    await waitFor(() => expect(meter.getAttribute('aria-valuetext')).toContain('10,000'));
    await act(async () => { stored.omc_token_style = 'full'; writes[0].response.resolve(jsonResponse({ key: 'omc_token_style', value: 'full' })); });
    expect(reads()).toBe(1);
  });
});


const dataRetention = {
  request_record_days: 90, payload_days: 0, source: 'environment', environment_request_record_days: 90, environment_payload_days: 0,
  max_days: 3650, scheduled: true, last_pass_at_ms: null, next_pass_at_ms: null, policies: [],
};

describe('console motion preference', () => {
  it('resolves live system changes, explicit overrides, persistence and failed-write rollback for every consumer', async () => {
    let hasSystemReducedMotion = false;
    const listeners = new Set<() => void>();
    const query = {
      get matches() { return hasSystemReducedMotion; },
      addEventListener: (_event: string, listener: () => void) => listeners.add(listener),
      removeEventListener: (_event: string, listener: () => void) => listeners.delete(listener),
    };
    const originalMatchMedia = window.matchMedia;
    vi.spyOn(window, 'matchMedia').mockImplementation(value => value === REDUCED_MOTION_QUERY
      ? query as unknown as MediaQueryList : originalMatchMedia(value));
    function Control() {
      const preference = useReducedMotionPreference();
      const isReduced = usePrefersReducedMotion();
      return <>
        <output aria-label="motion">{String(isReduced)}</output>
        <output aria-label="motion preference">{preference.value}</output>
        {(['on', 'system', 'off'] as const).map(value =>
          <button key={value} onClick={() => { writeResults.push(preference.set(value)); }}>{value}</button>)}
      </>;
    }
    const { unmount } = mount(<MotionProvider><MotionPreferenceSync /><Control /></MotionProvider>);
    await waitFor(() => expect(reads()).toBe(1));
    const expectReduced = (isReduced: boolean) => {
      expect(screen.getByLabelText('motion').textContent).toBe(String(isReduced));
      expect(document.documentElement.dataset.reducedMotion).toBe(String(isReduced));
      expect(isMotionReduced()).toBe(isReduced);
    };
    expectReduced(false);
    expect(screen.getByLabelText('motion preference').textContent).toBe('system');
    const changeSystem = async (isReduced: boolean) => {
      await act(async () => { hasSystemReducedMotion = isReduced; for (const listener of listeners) listener(); });
    };
    await changeSystem(true);
    expectReduced(true);
    fireEvent.click(screen.getByRole('button', { name: 'off' }));
    await waitFor(() => expect(writes).toHaveLength(1));
    expectReduced(false);
    expect(writes[0]).toMatchObject({ key: 'omc_reduced_motion', value: 'off' });
    await completeWrite(0, 500);
    await waitFor(() => expectReduced(true));
    await changeSystem(false);
    fireEvent.click(screen.getByRole('button', { name: 'on' }));
    await waitFor(() => expect(writes).toHaveLength(2));
    expectReduced(true);
    await completeWrite(1);
    expect(stored.omc_reduced_motion).toBe('on');
    await changeSystem(true);
    await changeSystem(false);
    expectReduced(true);
    fireEvent.click(screen.getByRole('button', { name: 'off' }));
    await waitFor(() => expect(writes).toHaveLength(3));
    await completeWrite(2);
    await changeSystem(true);
    expectReduced(false);
    unmount();
    expect(listeners.size).toBe(0);
    mount(<MotionProvider><MotionPreferenceSync /><Control /></MotionProvider>);
    await waitFor(() => expect(screen.getByLabelText('motion preference').textContent).toBe('off'));
    expectReduced(false);
  });

  it('manages GitHub token status, saves a new token, tests quota, and clears it', async () => {
    let status = { configured: false, masked_token: '', cpa_revision: 'rev-1' };
    api.on('GET', '/management/github-token', () => jsonResponse(status));
    api.on('PUT', '/management/github-token', (req) => {
      const body = req.body as { token: string; cpa_revision: string };
      status = body.token
        ? { configured: true, masked_token: 'ghp_1234••••••••abcd', cpa_revision: 'rev-2' }
        : { configured: false, masked_token: '', cpa_revision: 'rev-3' };
      return jsonResponse(status);
    });
    api.on('POST', '/management/github-token/test', (req) => {
      const body = req.body as { token?: string };
      return jsonResponse(body?.token || status.configured
        ? { status: 'valid', authenticated: true, limit: 5000, remaining: 4991, used: 9, reset_at_ms: Date.now() + 600_000 }
        : { status: 'anonymous', authenticated: false, limit: 60, remaining: 57, used: 3, reset_at_ms: Date.now() + 600_000 });
    });

    mount(<GitHubTokenRow />);
    const openEditor = async () => {
      fireEvent.click(await screen.findByRole('button', { name: 'Edit: GitHub token' }));
      return screen.findByTestId('omc-github-token-settings');
    };
    expect(await screen.findByText('Not configured')).toBeTruthy();
    let editor = await openEditor();

    // The creation guide is open for a reader who has no token yet, with direct GitHub links.
    const guideName = 'How to create a minimal-permission token';
    expect(screen.getByRole('button', { name: guideName }).getAttribute('aria-expanded')).toBe('true');
    expect(screen.getByRole('link', { name: 'Create Fine-grained token' }).getAttribute('href'))
      .toBe('https://github.com/settings/personal-access-tokens/new');
    expect(screen.getByRole('link', { name: 'Create Classic token' }).getAttribute('href'))
      .toBe('https://github.com/settings/tokens/new?description=Oh+My+CPA');

    // Test anonymous quota before setting a token; outcome surfaces in a toast rather than an inline notice.
    fireEvent.click(screen.getByRole('button', { name: 'Test quota' }));
    const anonToastTitle = await screen.findByText('Using anonymous access');
    expect(anonToastTitle.closest('.omc-toast-info')).not.toBeNull();
    expect(editor.querySelector('.omc-notice')).toBeNull();

    // Type and save a token: the editor closes and the row reads what is stored.
    let input = screen.getByLabelText('Personal access token');
    fireEvent.change(input, { target: { value: 'ghp_1234567890abcdef1234567890abcd' } });
    fireEvent.submit(input.closest('form')!);
    expect(await screen.findByText('ghp_1234••••••••abcd')).toBeTruthy();
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());

    editor = await openEditor();
    input = screen.getByLabelText('Personal access token');
    expect((input as HTMLInputElement).value).toBe('');
    expect(screen.getByRole('button', { name: guideName }).getAttribute('aria-expanded')).toBe('false');

    // Test saved token quota and verify the quota readout renders inside the success toast.
    fireEvent.click(screen.getByRole('button', { name: 'Test quota' }));
    const validToastTitle = await screen.findByText('Token is valid');
    const validToast = validToastTitle.closest('.omc-toast-success');
    expect(validToast).not.toBeNull();
    expect(validToast?.textContent).toContain('4,991 / 5,000');
    expect(editor.querySelector('.omc-notice')).toBeNull();

    // Typing a new draft immediately dismisses the previous quota-test toast.
    fireEvent.change(input, { target: { value: 'ghp_replacement_draft_1234567890' } });
    await waitFor(() => expect(screen.queryByText('Token is valid')).toBeNull());

    // A pending test for an older draft must not reappear once the draft moves on.
    const slowTest = deferred<Response>();
    api.on('POST', '/management/github-token/test', () => slowTest.promise);
    fireEvent.click(screen.getByRole('button', { name: 'Test quota' }));
    fireEvent.change(input, { target: { value: 'ghp_newer_draft_1234567890' } });
    await act(async () => {
      slowTest.resolve(jsonResponse({ status: 'valid', authenticated: true, limit: 5000, remaining: 4990, used: 10 }));
      await slowTest.promise;
    });
    const testButton = screen.getByRole('button', { name: 'Test quota' }) as HTMLButtonElement;
    await waitFor(() => expect(testButton.disabled).toBe(false));
    expect(screen.queryByText('Token is valid')).toBeNull();

    // An invalid candidate token surfaces an error toast without rendering an inline notice.
    api.on('POST', '/management/github-token/test', () => jsonResponse({ status: 'invalid', authenticated: false }));
    fireEvent.click(testButton);
    const invalidToastTitle = await screen.findByText('Token is invalid or revoked');
    expect(invalidToastTitle.closest('.omc-toast-error')).not.toBeNull();
    expect(editor.querySelector('.omc-notice')).toBeNull();

    // Upstream probe errors surface a warning toast carrying the diagnostic message.
    api.on('POST', '/management/github-token/test', () => jsonResponse({ status: 'error', authenticated: false, message: 'HTTP 502' }));
    await waitFor(() => expect(testButton.disabled).toBe(false));
    fireEvent.click(testButton);
    const warnToastTitle = await screen.findByText('Could not complete GitHub API check');
    const warnToast = warnToastTitle.closest('.omc-toast-warning');
    expect(warnToast).not.toBeNull();
    expect(warnToast?.textContent).toContain('HTTP 502');

    // Clear token through confirmation popover.
    fireEvent.click(screen.getByRole('button', { name: 'Clear' }));
    const confirmButtons = await screen.findAllByRole('button', { name: 'Clear' });
    fireEvent.click(confirmButtons[confirmButtons.length - 1]);
    expect(await screen.findByText('Not configured')).toBeTruthy();
  });

  it('offers a retry on the pricing schedule alone when only that fails to load', async () => {
    let attempts = 0;
    api.on('GET', '/pricing/sync-schedule', () => {
      attempts += 1;
      if (attempts === 1) return jsonResponse({ error: 'pricing unavailable' }, 503);
      return jsonResponse({
        interval_hours: 12,
        known: true,
        state: { source: 'openrouter', last_matched: 0, last_unmatched: 0, auto_sync_interval_hours: 12, updated_at_ms: 1000 },
      });
    });
    api.on('GET', '/management/system/data-retention', () => jsonResponse(dataRetention));
    mount(<DataSettings />);
    const schedule = await screen.findByRole('combobox', { name: 'Model Pricing auto-sync' });
    const quota = screen.getByRole('combobox', { name: 'Scheduled quota refresh' });
    await waitFor(() => expect(quota.hasAttribute('disabled') || quota.getAttribute('aria-disabled') === 'true').toBe(false));

    // Recovery notice appears when the schedule query fails and clears on retry.
    const retry = await screen.findByRole('button', { name: 'Retry' });
    fireEvent.click(retry);
    await waitFor(() => expect(attempts).toBe(2));
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull());
    await waitFor(() => expect(schedule.textContent).toContain('12'));
  });

  it('opens a setting from its address, and every address the search knows leads to a row', async () => {
    api.on('GET', '/exchange-rates', () => jsonResponse({ base_currency: 'USD', source: 'frankfurter_v2', refresh_interval_hours: 24, rates: [], updated_at_ms: 0, attempted_at_ms: 0, next_refresh_at_ms: 0, last_error: '' }));
    api.on('GET', '/fonts', () => jsonResponse({ fonts: [] }));
    api.on('GET', '/pricing/sync-schedule', () => jsonResponse({ interval_hours: 24 }));
    api.on('GET', '/management/system/data-retention', () => jsonResponse(dataRetention));
    api.on('GET', '/management/outbound-proxy', () => jsonResponse({ mode: 'environment', address: '', has_credentials: false, no_proxy: '', revision: 1, cpa_revision: 'cpa-1', cpa_in_sync: true }));
    api.on('GET', '/management/github-token', () => jsonResponse({ configured: false, cpa_revision: 'cpa-1' }));
    renderWithOmc(<ThemeProvider><OmcSettingsPage /></ThemeProvider>, { route: '/omc-settings#tps-calculation' });
    const rail = await screen.findByRole('navigation', { name: 'Console Settings sections' });
    const current = () => rail.querySelector('[aria-current]')?.textContent;
    expect(current()).toBe('Language & formats');
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('switch', { name: 'TPS includes first-token latency' })));

    for (const section of OMC_SETTINGS_SECTIONS) {
      const entry = rail.querySelectorAll('button')[OMC_SETTINGS_SECTIONS.indexOf(section)];
      fireEvent.click(entry);
      await waitFor(() => expect(current()).toBe(entry.textContent));
      const rows = [...document.querySelectorAll('.setting-row')].map((row) => row.id);
      expect(rows).toEqual(section.settings.map((setting) => omcSettingRowId(setting.id)));
    }
  });

  it('closes the custom palette preview when switching away from Appearance', async () => {
    api.on('GET', '/fonts', () => jsonResponse({ fonts: [] }));
    api.on('GET', '/exchange-rates', () => jsonResponse({ base_currency: 'USD', source: 'frankfurter_v2', refresh_interval_hours: 24, rates: [], updated_at_ms: 0, attempted_at_ms: 0, next_refresh_at_ms: 0, last_error: '' }));
    window.localStorage.setItem('omc-theme', JSON.stringify({
      mode: 'dark',
      palettes: { dark: 'omc-dark', light: 'omc-light' },
      custom: {},
      riseHue: 'danger',
      dirty: false,
    }));
    renderWithOmc(<ThemeProvider><OmcSettingsPage /></ThemeProvider>, { route: '/omc-settings#appearance', isStrict: true });
    expect(document.documentElement.dataset.themeMode).toBe('dark');

    const lightGroup = await screen.findByRole('group', { name: 'Light-mode palette' });
    fireEvent.click(lightGroup.querySelector('button:last-of-type')!);
    await waitFor(() => {
      expect(document.documentElement.dataset.themePreview).toBe('light');
      expect(document.documentElement.dataset.themeMode).toBe('light');
    });

    const rail = screen.getByRole('navigation', { name: 'Console Settings sections' });
    fireEvent.click(rail.querySelectorAll('button')[1]);
    await waitFor(() => {
      expect(document.documentElement.dataset.themePreview).toBeUndefined();
      expect(document.documentElement.dataset.themeMode).toBe('dark');
    });
  });

  it('keeps arrival focus on the row while a setting loads and advances to its control once enabled', async () => {
    const schedule = api.hold('GET', '/pricing/sync-schedule');
    api.on('GET', '/management/system/data-retention', () => jsonResponse(dataRetention));
    renderWithOmc(<ThemeProvider><OmcSettingsPage /></ThemeProvider>, { route: '/omc-settings#pricing-sync', isStrict: true });

    const row = document.getElementById(omcSettingRowId('pricing-sync'))!;
    expect(row).not.toBeNull();
    await waitFor(() => expect(document.activeElement).toBe(row));

    await act(async () => {
      schedule.release(jsonResponse({ interval_hours: 24 }));
    });
    const control = screen.getByRole('combobox', { name: 'Model Pricing auto-sync' });
    await waitFor(() => expect(document.activeElement).toBe(control));

    // Repeated arrival restarts the highlight without letting a bubbled child animationend clear it.
    const child = document.createElement('span');
    row.appendChild(child);
    lightSettingRow(row);
    lightSettingRow(row);
    expect(row.hasAttribute('data-arrived')).toBe(true);
    child.dispatchEvent(new Event('animationend', { bubbles: true }));
    expect(row.hasAttribute('data-arrived')).toBe(true);
    row.dispatchEvent(new Event('animationend', { bubbles: true }));
    expect(row.hasAttribute('data-arrived')).toBe(false);
  });

  it('syncs useLocalPreference across sibling components, adopts legacy server values once, and never sends PUT writes', async () => {
    api.state.preferences.dashboard_range = '7d';
    function LocalPair() {
      // Mount one server preference reader alongside two local preference readers to simulate upgrade hydration.
      usePreference('omc_tps_calculation_mode', 'exclude_ttft', parseString);
      const a = useLocalPreference('dashboard_range', '24h', parseString);
      const b = useLocalPreference('dashboard_range', '24h', parseString);
      return (
        <div>
          <output aria-label="local-a">{a.value}</output>
          <output aria-label="local-b">{b.value}</output>
          <button onClick={() => void a.set('30d')}>Set 30d</button>
        </div>
      );
    }
    mount(<LocalPair />);
    // Legacy SQLite value is adopted once into localStorage.
    await waitFor(() => expect(screen.getByLabelText('local-a').textContent).toBe('7d'));
    expect(window.localStorage.getItem('omc:pref:dashboard_range')).toBe('"7d"');

    // Local writes update all readers synchronously with zero server PUTs.
    fireEvent.click(screen.getByRole('button', { name: 'Set 30d' }));
    expect(screen.getByLabelText('local-a').textContent).toBe('30d');
    expect(screen.getByLabelText('local-b').textContent).toBe('30d');
    expect(window.localStorage.getItem('omc:pref:dashboard_range')).toBe('"30d"');
    expect(writes.filter((w) => w.key === 'dashboard_range')).toHaveLength(0);
  });

  it('prefers pending in-memory values when localStorage.setItem throws over an existing stored value', () => {
    window.localStorage.setItem('omc:pref:dashboard_range', '"7d"');
    const setItemSpy = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new DOMException('QuotaExceededError', 'QuotaExceededError');
    });
    function LocalWriter() {
      const pref = useLocalPreference('dashboard_range', '24h', parseString);
      return (
        <div>
          <output aria-label="local-fallback">{pref.value}</output>
          <button onClick={() => void pref.set('30d')}>Update range</button>
        </div>
      );
    }
    try {
      mount(<LocalWriter />);
      expect(screen.getByLabelText('local-fallback').textContent).toBe('7d');
      fireEvent.click(screen.getByRole('button', { name: 'Update range' }));
      expect(screen.getByLabelText('local-fallback').textContent).toBe('30d');
    } finally {
      setItemSpy.mockRestore();
    }
  });

  it('loads heavy preferences on demand via useKeyedPreference without fetching the full preference bag', async () => {
    api.state.preferences.playground_session = 'saved-session';
    function KeyedReader() {
      const pref = useKeyedPreference('playground_session', 'empty', parseString);
      return (
        <div>
          <output aria-label="keyed-val">{pref.value}</output>
          <output aria-label="keyed-ready">{String(pref.ready)}</output>
          <output aria-label="keyed-loaded">{String(pref.loaded)}</output>
        </div>
      );
    }
    mount(<KeyedReader />);
    await waitFor(() => expect(screen.getByLabelText('keyed-val').textContent).toBe('saved-session'));
    expect(screen.getByLabelText('keyed-loaded').textContent).toBe('true');
    expect(api.requests.some((req) => req.method === 'GET' && req.path === '/preferences/playground_session')).toBe(true);
    expect(reads()).toBe(0);
  });

  it('keeps loaded false when useKeyedPreference fails so callers never overwrite saved documents with defaults', async () => {
    let shouldFail = true;
    api.on('GET', '/preferences/playground_presets', () => (
      shouldFail
        ? jsonResponse({ error: 'database_unavailable' }, 503)
        : jsonResponse({ key: 'playground_presets', found: true, value: 'saved-presets' })
    ));
    function KeyedFailureReader() {
      const pref = useKeyedPreference('playground_presets', 'fallback-empty', parseString);
      return (
        <div>
          <output aria-label="keyed-fail-val">{pref.value}</output>
          <output aria-label="keyed-fail-loaded">{String(pref.loaded)}</output>
          <output aria-label="keyed-fail-err">{pref.error ? 'errored' : 'ok'}</output>
          <button onClick={pref.retry}>Retry keyed</button>
        </div>
      );
    }
    mount(<KeyedFailureReader />);
    await waitFor(() => expect(screen.getByLabelText('keyed-fail-err').textContent).toBe('errored'));
    expect(screen.getByLabelText('keyed-fail-loaded').textContent).toBe('false');
    expect(screen.getByLabelText('keyed-fail-val').textContent).toBe('fallback-empty');

    shouldFail = false;
    fireEvent.click(screen.getByRole('button', { name: 'Retry keyed' }));
    await waitFor(() => expect(screen.getByLabelText('keyed-fail-loaded').textContent).toBe('true'));
    expect(screen.getByLabelText('keyed-fail-val').textContent).toBe('saved-presets');
  });
});
