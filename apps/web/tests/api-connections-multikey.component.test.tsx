import React from 'react';
import apiConnectionCopy from '../src/shared/i18n/locales/en/apiConnections';
import { readConnectionPoolDraft } from '../src/features/apiConnections/components/connectionPool';
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { useT } from '../src/shared/i18n';
import { ApiConnectionBalanceBadge, DeepSeekPriceMarker } from '../src/features/apiConnections/components/ApiConnectionBalanceBadge';
import { summarizeApiConnectionBalanceBadge } from '../src/features/apiConnections/components/apiConnectionBalances';
import { ApiConnectionBalanceSection } from '../src/features/apiConnections/components/ApiConnectionBalanceSection';
import { ApiConnectionEditorDrawer } from '../src/features/apiConnections/components/ApiConnectionEditorDrawer';
import { ApiConnectionTable } from '../src/features/apiConnections/components/ApiConnectionTable';
import { ApiConnectionTagPresence } from '../src/features/apiConnections/components/ApiConnectionTagPresence';
import { MotionScope } from '../src/shared/motion';
import { OFFICIAL_PROVIDERS } from '../src/shared/types/knownProviders';
import { useApiConnectionManagement } from '../src/features/apiConnections/components/useApiConnectionManagement';
import { useApiConnectionIconOverrides } from '../src/features/apiConnections/components/useApiConnectionIconOverrides';
import type { ProviderBalanceItem, ProviderItem } from '../src/shared/types/providers';
import type { Toast } from '../src/shared/components/feedback';
import { installOmcApi } from './support/omcApi';
import { createTestQueryClient, renderWithOmc } from './support/render';

const toast: Toast = {
  success: vi.fn(), error: vi.fn(), warning: vi.fn(), info: vi.fn(), pending: () => () => {}, dismiss: vi.fn(),
};

const renderEditor = (isCreate: boolean, withPool = false, hasInvalidKeyPool = false) => {
  const client = createTestQueryClient();
  client.setQueryData(['management-plugins'], { plugins: [] });
  return renderWithOmc(<Editor isCreate={isCreate} withPool={withPool} hasInvalidKeyPool={hasInvalidKeyPool} />, { client });
};

function Editor({ isCreate, withPool, hasInvalidKeyPool }: { isCreate: boolean; withPool: boolean; hasInvalidKeyPool: boolean }) {
  const t = useT();
  const icons = useApiConnectionIconOverrides();
  const editor = useApiConnectionManagement({ ...icons, t, toast, settleApiConnectionRow: () => {} });
  return <>
    <button onClick={() => {
      if (isCreate) editor.handleOpenCreate();
      else editor.handleOpenEdit({ id: 'codex-0', family: 'codex', name: 'Relay', protocol: 'OpenAI Responses', base_url: 'https://relay.test', disabled: false, key_configured: true, auth_index: 'fixture-index', ...(withPool ? { connection_pool: { group_name: 'team', group_size: 3, defaults: { enabled: false, idle_conn_timeout: '300s', max_idle_conns_per_host: 2 } } } : {}) });
      editor.setFormFamily('codex');
      editor.setFormName('Relay');
      editor.setFormBaseURL('https://relay.test');
      editor.setFormIcon('DeepSeek');
      editor.setFormKeys([
        { connectionPool: withPool ? readConnectionPoolDraft(hasInvalidKeyPool ? { idle_conn_timeout: '1'.repeat(129) } : {}) : undefined, storedConnectionPool: withPool ? {} : undefined, id: 'first', apiKey: 'fixture-key-one', proxyUrl: 'http://proxy-one.test', weight: 3, isChanging: true },
        { id: 'second', apiKey: 'fixture-key-two', proxyUrl: 'http://proxy-two.test', weight: 7, isChanging: true },
      ]);
    }}>Load multi-key draft</button>
    <ApiConnectionEditorDrawer {...editor} familyDisplayNames={{}} />
  </>;
}

it('saves every Codex key as one grouped connection and assigns the selected icon to its anchor id', async () => {
  const ids = ['codex-2', 'codex-3'];
  const api = installOmcApi({ preferences: { provider_icons: { 'codex-1': 'Anthropic' } } });
  api.on('*', /^\/management\/providers(\/codex-0)?$/, request => request.method === 'GET' ? undefined : { status: 'ok', family: 'codex', id: ids[0], ids });
  const writes = () => api.writes() as { path: string; method: string; body: Record<string, unknown> }[];
  const view = renderEditor(true);
  try {
    fireEvent.click(screen.getByRole('button', { name: 'Load multi-key draft' }));
    expect(screen.queryByText(/separate connection/i)).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(writes()).toHaveLength(2));
    expect(writes()[0].method).toBe('POST');
    expect(writes()[0].body).toMatchObject({ family: 'codex', keys: [
      { api_key: 'fixture-key-one', proxy_url: 'http://proxy-one.test', weight: 3 },
      { api_key: 'fixture-key-two', proxy_url: 'http://proxy-two.test', weight: 7 },
    ] });
    expect(writes()[1].body).toEqual({ 'codex-1': 'Anthropic', [ids[0]]: 'DeepSeek' });
  } finally { view.unmount(); }
});

function RotationEditor() {
  const t = useT();
  const icons = useApiConnectionIconOverrides();
  const editor = useApiConnectionManagement({ ...icons, t, toast, settleApiConnectionRow: () => {} });
  return <>
    <button onClick={() => {
      editor.handleOpenEdit({
        id: 'codex-0', family: 'codex', name: 'Relay', protocol: 'OpenAI Responses',
        base_url: 'https://relay.test', disabled: false, key_configured: true, auth_index: 'fixture-index',
        connection_pool: { group_name: 'team', group_size: 2, defaults: { enabled: true } },
        key_entries: [
          { index: 0, api_key: 'fixture-key-one', connection_pool: { enabled: false, max_idle_conns_per_host: 0 }, proxy_url: '', weight: 1 },
          { index: 1, api_key: 'fixture-key-two', proxy_url: '', weight: 1 },
        ],
      });
      editor.setFormFamily('claude');
    }}>Load key rotation</button>
    <ApiConnectionEditorDrawer {...editor} familyDisplayNames={{}} />
  </>;
}

it('sends the stored row identity when a key is rotated to another family', async () => {
  const api = installOmcApi();
  api.on('PUT', '/management/providers/codex-0', () => ({ status: 'ok', family: 'claude', id: 'claude-0', ids: ['claude-0'] }));
  const client = createTestQueryClient();
  client.setQueryData(['management-plugins'], { plugins: [] });
  const view = renderWithOmc(<RotationEditor />, { client });
  try {
    fireEvent.click(screen.getByRole('button', { name: 'Load key rotation' }));
    fireEvent.click(await screen.findByRole('button', { name: /^Key #1/ }));
    fireEvent.change(screen.getByDisplayValue('fixture-key-one'), { target: { value: 'fixture-key-rotated' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(api.writes('/providers/codex-0')).toHaveLength(1));
    const write = api.writes('/providers/codex-0')[0];
    expect(write.query.get('connection')).toBe('true');
    const body = write.body as Record<string, unknown>;
    expect(body.family).toBe('claude');
    expect(body.expected_auth_indexes).toEqual(['fixture-index']);
    expect((body.keys as Record<string, unknown>[])[0]).toMatchObject({
      api_key: 'fixture-key-rotated',
      source_index: 0,
    });
  } finally { view.unmount(); }
});

it('saves only the edited connection pool layer', async () => {
  const api = installOmcApi();
  api.on('PUT', '/management/providers/codex-0', () => ({ status: 'ok', family: 'codex', id: 'codex-0' }));
  const view = renderEditor(false, true, false);
  try {
    fireEvent.click(screen.getByRole('button', { name: 'Load multi-key draft' }));
    fireEvent.click(screen.getByRole('button', { name: /^Key #1/ }));
    const pool = screen.getAllByRole('group', { name: apiConnectionCopy['pool.key_title'] })[0];
    fireEvent.click(within(pool).getByRole('radio', { name: 'On' }));
    fireEvent.change(within(pool).getByRole('spinbutton'), { target: { value: '0' } });
    fireEvent.blur(within(pool).getByRole('spinbutton'));
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(api.writes().some(write => write.path === '/management/providers/codex-0')).toBe(true));
    const request = api.writes().find(write => write.path === '/management/providers/codex-0')!.body as Record<string, unknown>;
    const keys = request.keys as Record<string, unknown>[];
    expect(request.connection_pool).toBeUndefined();
    expect(keys[0].connection_pool).toEqual({ enabled: true, max_idle_conns_per_host: 0 });
    expect(keys[1].connection_pool).toBeUndefined();
  } finally { view.unmount(); }
});

it('edits Codex group and per-key disable_image_generation independently without rewriting untouched siblings', async () => {
  const api = installOmcApi();
  api.on('PUT', '/management/providers/codex-0', () => ({ status: 'ok', family: 'codex', id: 'codex-0' }));

  function CodexImageGenEditor() {
    const t = useT();
    const icons = useApiConnectionIconOverrides();
    const editor = useApiConnectionManagement({ ...icons, t, toast, settleApiConnectionRow: () => {} });
    return <>
      <button onClick={() => {
        editor.handleOpenEdit({
          id: 'codex-0',
          family: 'codex',
          name: 'Azure Codex',
          protocol: 'OpenAI Responses',
          base_url: 'https://azure.test/v1',
          disabled: false,
          key_configured: true,
          auth_index: 'cx-1',
          auth_indexes: ['cx-1', 'cx-2'],
          membership_tokens: ['cx-1', 'cx-2'],
          behavior: {
            websockets: false,
            alpha_search: false,
            codex_cloaking: 'inherit',
            disable_image_generation: 'chat',
          },
          key_entries: [
            { index: 0, api_key: 'fixture-key-one', disable_image_generation: 'false', proxy_url: '', weight: 1 },
            { index: 1, api_key: 'fixture-key-two', disable_image_generation: 'passthrough', proxy_url: '', weight: 1 },
          ],
        });
      }}>Open Codex</button>
      <ApiConnectionEditorDrawer {...editor} familyDisplayNames={{}} />
    </>;
  }

  const client = createTestQueryClient();
  client.setQueryData(['management-plugins'], { plugins: [] });
  const view = renderWithOmc(<CodexImageGenEditor />, { client });
  try {
    fireEvent.click(screen.getByRole('button', { name: 'Open Codex' }));
    // Expand Runtime policy section and change the group default Select from "chat" to "true".
    fireEvent.click(screen.getByRole('button', { name: /Runtime policy/i }));
    const groupSelect = document.getElementById('api-connection-policy-image-generation') as HTMLElement;
    expect(groupSelect).toBeTruthy();
    fireEvent.click(groupSelect);
    fireEvent.click(await screen.findByRole('option', { name: /Disabled everywhere/i }));

    // Expand Key #1 and reset its per-key override Select from "false" back to "Inherit".
    fireEvent.click(screen.getByRole('button', { name: /^Key #1/ }));
    const imageGenSelects = screen.getAllByRole('combobox', { name: 'Image generation' });
    const keyOneSelect = imageGenSelects.find((el) => el.id !== 'api-connection-policy-image-generation')!;
    expect(keyOneSelect).toBeTruthy();
    fireEvent.click(keyOneSelect);
    fireEvent.click(await screen.findByRole('option', { name: 'Inherit' }));

    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(api.writes('/providers/codex-0')).toHaveLength(1));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    const firstWrite = api.writes('/providers/codex-0')[0].body as Record<string, unknown>;
    expect(firstWrite.behavior).toEqual({ disable_image_generation: 'true' });
    const firstKeys = firstWrite.keys as Record<string, unknown>[];
    expect(firstKeys[0].disable_image_generation).toBe('inherit');
    expect(firstKeys[1].disable_image_generation).toBeUndefined();

    // Switching away from codex via the protocol selector hides the controls and omits both overrides.
    fireEvent.click(screen.getByRole('button', { name: 'Open Codex' }));
    fireEvent.click(await screen.findByRole('combobox', { name: 'Protocol' }));
    fireEvent.click(await screen.findByRole('option', { name: /Anthropic Messages/i }));
    expect(document.getElementById('api-connection-policy-image-generation')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(api.writes('/providers/codex-0')).toHaveLength(2));
    const moveWrite = api.writes('/providers/codex-0')[1].body as Record<string, unknown>;
    expect((moveWrite.behavior as Record<string, unknown> | undefined)?.disable_image_generation).toBeUndefined();
    const moveKeys = moveWrite.keys as Record<string, unknown>[];
    expect(moveKeys[0].disable_image_generation).toBeUndefined();
    expect(moveKeys[1].disable_image_generation).toBeUndefined();
  } finally { view.unmount(); }
});

it('reads official DeepSeek and OpenRouter balances from a collapsed editor group', async () => {
  const api = installOmcApi();
  const balanceBodies: Record<string, unknown>[] = [];
  api.on('*', '/management/providers', (request) => request.method === 'GET'
    ? undefined
    : { status: 'ok', family: 'openai-compatibility', id: 'openai-compat-0' });
  api.on('POST', '/management/providers/balances/refresh', (request) => {
    const body = request.body as { base_url?: string };
    balanceBodies.push(request.body as Record<string, unknown>);
    if (body.base_url?.includes('openrouter.ai')) {
      return {
        providers: [{
          provider_id: '',
          official_provider: 'openrouter',
          display_name: 'OpenRouter',
          base_url: 'https://openrouter.ai/api/v1',
          keys: [{
            key_index: 0,
            key_mask: 'sk-or-v1••••••••9999',
            status: 'ok',
            observed_at_ms: Date.now(),
            openrouter: { total_credits: 100.5, total_usage: 25.75, remaining_credits: 74.75 },
          }],
        }],
      };
    }
    return {
      providers: [{
        provider_id: '',
        official_provider: 'deepseek',
        display_name: 'DeepSeek',
        base_url: 'https://api.deepseek.com/v1',
        keys: [{
          key_index: 0,
          key_mask: 'sk-ds••••••••1234',
          status: 'ok',
          observed_at_ms: Date.now(),
          deepseek: {
            is_available: true,
            balances: [{ currency: 'CNY', total_balance: '110.00', granted_balance: '10.00', topped_up_balance: '100.00' }],
          },
        }],
      }],
    };
  });

  function OfficialDraftHarness() {
    const t = useT();
    const icons = useApiConnectionIconOverrides();
    const editor = useApiConnectionManagement({ ...icons, t, toast, settleApiConnectionRow: () => {} });
    return <>
      <button onClick={() => editor.handleOpenCreate()}>Open Create</button>
      <ApiConnectionEditorDrawer {...editor} familyDisplayNames={{}} />
    </>;
  }

  const client = createTestQueryClient();
  client.setQueryData(['management-plugins'], { plugins: [] });
  const view = renderWithOmc(<OfficialDraftHarness />, { client });
  try {
    fireEvent.click(screen.getByRole('button', { name: 'Open Create' }));
    const baseUrlInput = await screen.findByRole('textbox', { name: 'Endpoint Base URL' });
    expect(screen.queryByRole('button', { name: /DeepSeek balance/ })).toBeNull();

    // DeepSeek official endpoint adds a collapsed balance group that reads the draft key.
    fireEvent.change(baseUrlInput, { target: { value: 'https://api.deepseek.com/v1' } });
    const deepseekHead = await screen.findByRole('button', { name: /DeepSeek balance/ });
    expect(deepseekHead.getAttribute('aria-expanded')).toBe('false');
    fireEvent.click(deepseekHead);
    const checkButton = await screen.findByRole('button', { name: 'Check balance' });
    expect(checkButton.hasAttribute('disabled')).toBe(true);
    fireEvent.change(screen.getByPlaceholderText('Enter upstream provider API key'), { target: { value: 'sk-ds-draft-key-1234' } });
    fireEvent.click(screen.getByRole('button', { name: 'Check balance' }));
    expect(await screen.findByText('¥110.00')).toBeTruthy();
    expect(screen.getByText('¥100.00')).toBeTruthy();
    expect(screen.getByText('¥10.00')).toBeTruthy();

    // Closed, the head carries the reading; open, only the body says it.
    fireEvent.click(deepseekHead);
    expect(within(deepseekHead).getByText('¥110.00')).toBeTruthy();
    fireEvent.click(deepseekHead);
    expect(within(deepseekHead).queryByText('¥110.00')).toBeNull();

    // OpenRouter's balance needs a management key: until one is entered the group reads nothing,
    // and it points to where OpenRouter issues one.
    fireEvent.change(baseUrlInput, { target: { value: 'https://openrouter.ai/api/v1' } });
    expect(screen.queryByText('¥110.00')).toBeNull();
    const openRouterHead = await screen.findByRole('button', { name: /OpenRouter credits/ });
    expect(screen.getByRole('button', { name: 'Check balance' }).hasAttribute('disabled')).toBe(true);
    expect(screen.getByText('Enter a management key to check the balance')).toBeTruthy();
    const createLink = screen.getByRole('link', { name: /Create a management key/ });
    expect(createLink.getAttribute('href')).toBe('https://openrouter.ai/settings/management-keys');
    expect(createLink.getAttribute('target')).toBe('_blank');
    fireEvent.click(openRouterHead);
    expect(within(openRouterHead).getByText('Off')).toBeTruthy();
    fireEvent.click(openRouterHead);

    fireEvent.change(screen.getByLabelText('Management key'), { target: { value: 'sk-or-v1-management-9999' } });
    fireEvent.click(screen.getByRole('button', { name: 'Check balance' }));
    expect(await screen.findByText('$74.75')).toBeTruthy();
    expect(screen.getByText('$100.50')).toBeTruthy();
    expect(screen.getByText('$25.75')).toBeTruthy();
    expect(balanceBodies.at(-1)).toEqual({ base_url: 'https://openrouter.ai/api/v1', balance_key: 'sk-or-v1-management-9999' });

    // The key travels with the provider save, never as a CPA credential.
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    const writes = () => api.writes() as { path: string; method: string; body: Record<string, unknown> }[];
    await waitFor(() => expect(writes().some((write) => write.path === '/management/providers' && write.method === 'POST')).toBe(true));
    const saved = writes().find((write) => write.path === '/management/providers' && write.method === 'POST')!;
    expect(saved.body.balance_key).toBe('sk-or-v1-management-9999');
    expect(JSON.stringify(saved.body.keys)).not.toContain('sk-or-v1-management-9999');
  } finally { view.unmount(); }
});

it('updates the focused DeepSeek balance tooltip when Beijing enters the lunch window', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
  const now = vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2027-01-04T03:59:59Z'));
  const item: ProviderBalanceItem = {
    provider_id: 'openai-compat-0',
    official_provider: 'deepseek',
    display_name: 'DeepSeek',
    base_url: 'https://api.deepseek.com/v1',
    keys: [{ key_index: 0, key_mask: 'sk-ds••••1234', status: 'unfetched' }],
  };
  const view = renderWithOmc(
    <MotionScope>
      <ApiConnectionBalanceBadge
        item={item}
        summary={{ status: 'unfetched', text: '—', staticText: '—', label: 'Balance not checked', keyIndex: 0 }}
        calendars={[{ year: 2027, off_days: ['2027-01-01'] }]}
        isRefreshing={false}
        onRefresh={vi.fn()}
      />
      <DeepSeekPriceMarker calendars={[{ year: 2027, off_days: ['2027-01-01'] }]} isVisible revision={0} />
    </MotionScope>,
  );
  try {
    const badge = screen.getByRole('button', { name: /\(Peak price\)$/ });
    fireEvent.keyDown(document, { key: 'Tab' });
    act(() => badge.focus());
    const tooltip = await screen.findByRole('dialog');
    expect(tooltip.textContent).toContain('Current price (Beijing time)Peak price');
    expect(tooltip.querySelector('svg.lucide-flame')).not.toBeNull();
    const peakMarker = screen.getByTestId('deepseek-price-marker');
    expect(peakMarker.querySelector('svg.lucide-flame')).not.toBeNull();
    act(() => peakMarker.focus());
    expect((await screen.findByRole('tooltip')).textContent).toBe('DeepSeek peak-price period');
    now.mockReturnValue(Date.parse('2027-01-04T04:00:00Z'));
    act(() => vi.advanceTimersByTime(15_000));
    expect(screen.getByRole('button', { name: /\(Off-peak price\)$/ })).toBe(badge);
    const offPeakMarker = screen.getByTestId('deepseek-price-marker');
    expect(offPeakMarker.querySelector('svg.lucide-leaf')).not.toBeNull();
    act(() => offPeakMarker.focus());
    expect((await screen.findByRole('tooltip')).textContent).toBe('DeepSeek off-peak-price period');
    act(() => badge.focus());
    await waitFor(() => expect(screen.getByRole('dialog').textContent).toContain('Current price (Beijing time)Off-peak price'));
    expect(screen.getByRole('dialog').querySelector('svg.lucide-leaf')).not.toBeNull();
  } finally {
    view.unmount();
    now.mockRestore();
    vi.useRealTimers();
  }
});

it('keeps a price marker inside a phone action out of the focus order and reads its hint on tap', async () => {
  const now = vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2027-01-04T03:59:59Z'));
  const onOpen = vi.fn();
  const view = renderWithOmc(
    <MotionScope>
      <button type="button" onClick={onOpen} aria-describedby="deepseek-price-test">
        <DeepSeekPriceMarker
          calendars={[{ year: 2027, off_days: ['2027-01-01'] }]}
          isVisible
          revision={0}
          isInsideAction
          descriptionId="deepseek-price-test"
        />
      </button>
    </MotionScope>,
  );
  try {
    const marker = screen.getByTestId('deepseek-price-marker');
    expect(marker.hasAttribute('tabindex')).toBe(false);
    expect(marker.hasAttribute('aria-hidden')).toBe(true);
    expect(document.getElementById('deepseek-price-test')?.textContent).toBe('DeepSeek peak-price period');
    fireEvent.pointerDown(marker, { pointerType: 'touch' });
    fireEvent.click(marker);
    expect(onOpen).not.toHaveBeenCalled();
    expect((await screen.findByRole('tooltip')).textContent).toBe('DeepSeek peak-price period');
  } finally {
    view.unmount();
    now.mockRestore();
  }
});

it('keeps the counter and the pin on the shown credential when a refresh drops the browsed one', async () => {
  const now = vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2027-01-04T03:59:59Z'));
  const onPinKey = vi.fn();
  const onUnpinKey = vi.fn();
  const deepseekKey = (key_index: number, key_mask: string, amount: string) => ({
    key_index,
    key_mask,
    status: 'ok' as const,
    observed_at_ms: Date.now(),
    deepseek: { is_available: true, balances: [{ currency: 'CNY', total_balance: amount, granted_balance: '0.00', topped_up_balance: amount }] },
  });
  const base = {
    provider_id: 'openai-compat-0',
    official_provider: 'deepseek' as const,
    display_name: 'DeepSeek',
    base_url: 'https://api.deepseek.com/v1',
  };
  const summarize = (value: ProviderBalanceItem) => summarizeApiConnectionBalanceBadge(value, (key, params) => {
    const table = apiConnectionCopy as Record<string, string>;
    let text = table[key] ?? key;
    for (const [name, param] of Object.entries(params ?? {})) text = text.split(`{${name}}`).join(String(param));
    return text;
  });
  const before: ProviderBalanceItem = {
    ...base,
    keys: [deepseekKey(0, 'sk-ds••••1111', '110.00'), deepseekKey(1, 'sk-ds••••2222', '8.00')],
  };
  const after: ProviderBalanceItem = {
    ...base,
    keys: [deepseekKey(0, 'sk-ds••••1111', '110.00'), deepseekKey(2, 'sk-ds••••3333', '5.00')],
  };
  const beforeSummary = summarize(before);
  const afterSummary = summarize(after);
  if (!beforeSummary || !afterSummary) throw new Error('both readings must summarize');
  let advance: () => void = () => undefined;
  function Harness() {
    const [refreshed, setRefreshed] = React.useState(false);
    advance = () => setRefreshed(true);
    const value = refreshed ? after : before;
    return (
      <MotionScope>
        <ApiConnectionBalanceBadge
          item={value}
          summary={refreshed ? afterSummary! : beforeSummary!}
          calendars={[{ year: 2027, off_days: [] }]}
          isRefreshing={false}
          onPinKey={onPinKey}
          onUnpinKey={onUnpinKey}
        />
      </MotionScope>
    );
  }
  const view = renderWithOmc(<Harness />);
  try {
    const badge = screen.getByTestId('api-connection-balance-badge');
    fireEvent.keyDown(document, { key: 'Tab' });
    act(() => badge.focus());
    const card = await screen.findByTestId('balance-key-card');
    fireEvent.click(within(card).getByRole('button', { name: 'Next key' }));
    expect(card.textContent).toContain('Key 2 of 2');

    // The key in view disappears in the next reading: the card shows the primary credential, and
    // its counter and pin follow what is shown rather than the gone index.
    act(() => advance());
    const shown = await screen.findByTestId('balance-key-card');
    expect(shown.textContent).toContain('sk-ds••••1111');
    expect(shown.textContent).toContain('Key 1 of 2');
    fireEvent.click(within(shown).getByRole('button', { name: 'Pin this key to the tag' }));
    expect(onPinKey).toHaveBeenCalledWith(0);
    expect(onUnpinKey).not.toHaveBeenCalled();
  } finally {
    view.unmount();
    now.mockRestore();
  }
});

it('returns focus to the tag on Shift+Tab and leaves the card on Tab past its last control', async () => {
  const now = vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2027-01-04T03:59:59Z'));
  const item: ProviderBalanceItem = {
    provider_id: 'openai-compat-0',
    official_provider: 'deepseek',
    display_name: 'DeepSeek',
    base_url: 'https://api.deepseek.com/v1',
    keys: [
      {
        key_index: 0, key_mask: 'sk-ds••••1111', status: 'ok', observed_at_ms: Date.now(),
        deepseek: { is_available: true, balances: [{ currency: 'CNY', total_balance: '110.00', granted_balance: '0.00', topped_up_balance: '110.00' }] },
      },
      {
        key_index: 1, key_mask: 'sk-ds••••2222', status: 'ok', observed_at_ms: Date.now(),
        deepseek: { is_available: true, balances: [{ currency: 'CNY', total_balance: '8.00', granted_balance: '0.00', topped_up_balance: '8.00' }] },
      },
    ],
  };
  const summary = summarizeApiConnectionBalanceBadge(item, (key, params) => {
    const table = apiConnectionCopy as Record<string, string>;
    let text = table[key] ?? key;
    for (const [name, param] of Object.entries(params ?? {})) text = text.split(`{${name}}`).join(String(param));
    return text;
  });
  if (!summary) throw new Error('the reading must summarize');
  const view = renderWithOmc(
    <MotionScope>
      <ApiConnectionBalanceBadge item={item} summary={summary} calendars={[{ year: 2027, off_days: [] }]} isRefreshing={false} onPinKey={vi.fn()} onUnpinKey={vi.fn()} onRefresh={vi.fn()} />
    </MotionScope>,
  );
  try {
    const badge = screen.getByTestId('api-connection-balance-badge');
    fireEvent.keyDown(document, { key: 'Tab' });
    act(() => badge.focus());
    const card = await screen.findByTestId('balance-key-card');
    const pin = within(card).getByRole('button', { name: 'Pin this key to the tag' });

    // Tab steps into the card at its pin; Shift+Tab there goes back to the tag, card still open.
    fireEvent.keyDown(badge, { key: 'Tab' });
    expect(document.activeElement).toBe(pin);
    fireEvent.keyDown(pin, { key: 'Tab', shiftKey: true });
    expect(document.activeElement).toBe(badge);
    expect(screen.queryByTestId('balance-key-card')).not.toBeNull();

    // Tab from the last control in the card leaves it and closes it.
    const refresh = within(card).getByRole('button', { name: 'Check balance' });
    act(() => refresh.focus());
    fireEvent.keyDown(refresh, { key: 'Tab' });
    expect(card.contains(document.activeElement)).toBe(false);
    await vi.waitFor(() => expect(screen.queryByTestId('balance-key-card')).toBeNull());
  } finally {
    view.unmount();
    now.mockRestore();
  }
});

it('browses a provider\'s several credentials in the balance tooltip and fixes one to the tag', async () => {
  const now = vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2027-01-04T03:59:59Z'));
  const onPinKey = vi.fn();
  const onUnpinKey = vi.fn();
  const onRefresh = vi.fn();
  const item: ProviderBalanceItem = {
    provider_id: 'openai-compat-0',
    official_provider: 'deepseek',
    display_name: 'DeepSeek',
    base_url: 'https://api.deepseek.com/v1',
    keys: [
      {
        key_index: 0,
        key_mask: 'sk-ds••••1111',
        status: 'ok',
        observed_at_ms: Date.now(),
        deepseek: {
          is_available: true,
          balances: [{ currency: 'CNY', total_balance: '110.00', granted_balance: '10.00', topped_up_balance: '100.00' }],
        },
      },
      {
        key_index: 1,
        key_mask: 'sk-ds••••2222',
        status: 'ok',
        observed_at_ms: Date.now(),
        deepseek: {
          is_available: true,
          balances: [{ currency: 'CNY', total_balance: '8.00', granted_balance: '0.00', topped_up_balance: '8.00' }],
        },
      },
    ],
  };
  const summary = summarizeApiConnectionBalanceBadge(item, (key, params) => {
    const table = apiConnectionCopy as Record<string, string>;
    let text = table[key] ?? key;
    for (const [name, value] of Object.entries(params ?? {})) text = text.split(`{${name}}`).join(String(value));
    return text;
  });
  if (!summary) throw new Error('the reading must summarize');
  const view = renderWithOmc(
    <MotionScope>
      <ApiConnectionBalanceBadge
        item={item}
        summary={summary}
        calendars={[{ year: 2027, off_days: [] }]}
        isRefreshing={false}
        onRefresh={onRefresh}
        onPinKey={onPinKey}
        onUnpinKey={onUnpinKey}
      />
    </MotionScope>,
  );
  try {
    const badge = screen.getByTestId('api-connection-balance-badge');
    expect(badge.textContent).toBe('¥110.00');
    fireEvent.keyDown(document, { key: 'Tab' });
    act(() => badge.focus());
    const card = await screen.findByTestId('balance-key-card');
    // The card opens on the credential the tag reports, not on the whole provider's list.
    expect(card.textContent).toContain('sk-ds••••1111');
    expect(card.textContent).toContain('¥110.00');
    expect(card.textContent).not.toContain('¥8.00');
    expect(card.textContent).toContain('Key 1 of 2');

    // The arrow turns to the next credential without closing the card.
    fireEvent.click(within(card).getByRole('button', { name: 'Next key' }));
    expect(card.textContent).toContain('sk-ds••••2222');
    expect(card.textContent).toContain('¥8.00');
    expect(card.textContent).toContain('Key 2 of 2');
    // The end arrow reports itself as disabled yet keeps the keyboard inside the card.
    const next = within(card).getByRole('button', { name: 'Next key' });
    expect(next.getAttribute('aria-disabled')).toBe('true');
    expect((next as HTMLButtonElement).disabled).toBe(false);

    // The wheel browses the same way, and a scroll over the card never reaches the page.
    fireEvent.wheel(card, { deltaY: -100 });
    expect(card.textContent).toContain('sk-ds••••1111');

    // The pin holds its place in the head for the whole browse, so it never trades places with the
    // refresh beside it and never leaves the reader guessing where the reading can be fixed.
    const pin = within(card).getByRole('button', { name: 'Pin this key to the tag' });
    fireEvent.click(within(card).getByRole('button', { name: 'Next key' }));
    expect(within(card).getByRole('button', { name: 'Pin this key to the tag' })).toBe(pin);
    fireEvent.click(pin);
    expect(onPinKey).toHaveBeenCalledWith(1);
    expect(onUnpinKey).not.toHaveBeenCalled();

    // The reading's own controls: take it again from the card, rather than going back to the tag.
    fireEvent.click(within(card).getByRole('button', { name: 'Check balance' }));
    expect(onRefresh).toHaveBeenCalledTimes(1);

    // A keyboard reaches the same controls: Tab steps off the tag into the card rather than
    // closing it, and the arrows in the card turn the credential.
    act(() => badge.focus());
    fireEvent.keyDown(badge, { key: 'Tab' });
    expect(document.activeElement).toBe(within(card).getByRole('button', { name: 'Pin this key to the tag' }));
    expect(screen.queryByTestId('balance-key-card')).not.toBeNull();
    fireEvent.keyDown(within(card).getByRole('button', { name: 'Pin this key to the tag' }), { key: 'ArrowLeft' });
    expect(card.textContent).toContain('sk-ds••••1111');
    expect(card.textContent).toContain('Key 1 of 2');

    // The same control reads as pressed when the credential in view is the one the tag reports,
    // and pressing it there lets the tag go rather than pinning it again.
    view.unmount();
    const pinnedView = renderWithOmc(
      <MotionScope>
        <ApiConnectionBalanceBadge
          item={item}
          summary={summary}
          calendars={[{ year: 2027, off_days: [] }]}
          isRefreshing={false}
          pinnedKeyIndex={0}
          onRefresh={onRefresh}
          onPinKey={onPinKey}
          onUnpinKey={onUnpinKey}
        />
      </MotionScope>,
    );
    try {
      const pinnedBadge = screen.getByTestId('api-connection-balance-badge');
      fireEvent.keyDown(document, { key: 'Tab' });
      act(() => pinnedBadge.focus());
      const pinned = within(await screen.findByTestId('balance-key-card'))
        .getByRole('button', { name: 'Unpin this key from the tag' });
      expect(pinned.getAttribute('aria-pressed')).toBe('true');
      fireEvent.click(pinned);
      expect(onUnpinKey).toHaveBeenCalledTimes(1);
    } finally {
      pinnedView.unmount();
    }
  } finally {
    view.unmount();
    now.mockRestore();
  }
});

it('fixes and unfixes a credential to the tag from the editor reading', async () => {
  const now = vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2027-01-04T03:59:59Z'));
  const onPinKey = vi.fn();
  const onUnpinKey = vi.fn();
  const deepseek = OFFICIAL_PROVIDERS.find((p) => p.id === 'deepseek')!;
  const stored: ProviderBalanceItem = {
    provider_id: 'openai-compat-0',
    official_provider: 'deepseek',
    display_name: 'DeepSeek',
    base_url: 'https://api.deepseek.com/v1',
    keys: [
      {
        key_index: 0, key_mask: 'sk-ds••••1111', status: 'ok', observed_at_ms: Date.now(),
        deepseek: { is_available: true, balances: [{ currency: 'CNY', total_balance: '110.00', granted_balance: '0.00', topped_up_balance: '110.00' }] },
      },
      {
        key_index: 1, key_mask: 'sk-ds••••2222', status: 'ok', observed_at_ms: Date.now(),
        deepseek: { is_available: true, balances: [{ currency: 'CNY', total_balance: '8.00', granted_balance: '0.00', topped_up_balance: '8.00' }] },
      },
    ],
  };
  const section = (pinnedKeyIndex?: number) => (
    <ApiConnectionBalanceSection
      official={deepseek}
      isOpen
      onToggle={() => {}}
      balanceKey={{ draft: '', onDraftChange: () => {}, isStored: false, isRemoved: false, onRemovedChange: () => {} }}
      baseURL="https://api.deepseek.com/v1"
      apiConnectionId="openai-compat-0"
      keys={[{ id: 'k1', apiKey: 'sk-ds-1', proxyUrl: '' }, { id: 'k2', apiKey: 'sk-ds-2', proxyUrl: '' }]}
      storedBalance={stored}
      pinnedKeyIndex={pinnedKeyIndex}
      onPinKey={onPinKey}
      onUnpinKey={onUnpinKey}
      isStoredDirty={false}
    />
  );
  let view = renderWithOmc(section());
  try {
    view.unmount();

    // A draft key list names no saved credential, so it offers no pin to write.
    const draftView = renderWithOmc(
      <ApiConnectionBalanceSection
        official={deepseek}
        isOpen
        onToggle={() => {}}
        balanceKey={{ draft: '', onDraftChange: () => {}, isStored: false, isRemoved: false, onRemovedChange: () => {} }}
        baseURL="https://api.deepseek.com/v1"
        apiConnectionId="openai-compat-0"
        keys={[{ id: 'k1', apiKey: 'sk-ds-1', proxyUrl: '' }, { id: 'k2', apiKey: 'sk-ds-2', proxyUrl: '' }]}
        storedBalance={stored}
        isStoredDirty
        onPinKey={onPinKey}
        onUnpinKey={onUnpinKey}
      />,
    );
    try {
      expect(screen.queryAllByRole('button', { name: 'Pin this key to the tag' })).toHaveLength(0);
    } finally {
      draftView.unmount();
    }

    const savedView = renderWithOmc(section());
    view = savedView;
    const pins = screen.getAllByRole('button', { name: 'Pin this key to the tag' });
    expect(pins).toHaveLength(2);
    expect(pins[0]!.getAttribute('aria-pressed')).toBe('false');
    fireEvent.click(pins[1]!);
    expect(onPinKey).toHaveBeenCalledWith(1);
    expect(onUnpinKey).not.toHaveBeenCalled();
    view.unmount();

    view = renderWithOmc(section(1));
    const pinned = screen.getByRole('button', { name: 'Unpin this key from the tag' });
    expect(pinned.getAttribute('aria-pressed')).toBe('true');
    fireEvent.click(pinned);
    expect(onUnpinKey).toHaveBeenCalledTimes(1);
  } finally {
    view.unmount();
    now.mockRestore();
  }
});

it('keeps the card and its keyboard at either end, and hands the tag back on Escape', async () => {
  const now = vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2027-01-04T03:59:59Z'));
  const key = (key_index: number, key_mask: string) => ({
    key_index,
    key_mask,
    status: 'ok' as const,
    observed_at_ms: Date.now(),
    deepseek: { is_available: true, balances: [{ currency: 'CNY', total_balance: '10.00', granted_balance: '0.00', topped_up_balance: '10.00' }] },
  });
  const item: ProviderBalanceItem = {
    provider_id: 'openai-compat-0',
    official_provider: 'deepseek',
    display_name: 'DeepSeek',
    base_url: 'https://api.deepseek.com/v1',
    keys: [key(0, 'sk-ds••••1111'), key(1, 'sk-ds••••2222')],
  };
  const summary = summarizeApiConnectionBalanceBadge(item, (name, params) => {
    const table = apiConnectionCopy as Record<string, string>;
    let text = table[name] ?? name;
    for (const [param, value] of Object.entries(params ?? {})) text = text.split(`{${param}}`).join(String(value));
    return text;
  });
  if (!summary) throw new Error('the reading must summarize');
  const view = renderWithOmc(
    <MotionScope>
      <ApiConnectionBalanceBadge item={item} summary={summary} calendars={[{ year: 2027, off_days: [] }]} isRefreshing={false} onPinKey={vi.fn()} onUnpinKey={vi.fn()} />
    </MotionScope>,
  );
  try {
    const badge = screen.getByTestId('api-connection-balance-badge');
    fireEvent.keyDown(document, { key: 'Tab' });
    act(() => badge.focus());
    const card = await screen.findByTestId('balance-key-card');

    // At the first credential the arrow back is disabled but keeps the keyboard, so the card's
    // own arrow keys still turn the reading the other way.
    const previous = within(card).getByRole('button', { name: 'Previous key' }) as HTMLButtonElement;
    expect(previous.getAttribute('aria-disabled')).toBe('true');
    expect(previous.disabled).toBe(false);
    act(() => previous.focus());
    expect(document.activeElement).toBe(previous);
    fireEvent.keyDown(previous, { key: 'ArrowRight' });
    expect(card.textContent).toContain('Key 2 of 2');
    expect(card.textContent).toContain('sk-ds••••2222');
    expect(within(card).getByRole('button', { name: 'Next key' }).getAttribute('aria-disabled')).toBe('true');

    // Escape hands the tag back rather than dropping the focus at the top of the page.
    fireEvent.keyDown(document, { key: 'Escape' });
    await vi.waitFor(() => expect(screen.queryByTestId('balance-key-card')).toBeNull());
    expect(document.activeElement).toBe(badge);
  } finally {
    view.unmount();
    now.mockRestore();
  }
});

it('renders balance badges in ApiConnectionTable only for recognized official providers', async () => {
  const api = installOmcApi();
  void api;
  const rows: ProviderItem[] = [
    {
      id: 'openai-compat-0',
      family: 'openai-compatibility',
      name: 'DeepSeek Main',
      protocol: 'OpenAI Chat Completions',
      base_url: 'https://api.deepseek.com/v1',
      disabled: false,
      priority: 1,
      key_configured: true,
    },
    {
      id: 'openai-compat-1',
      family: 'openai-compatibility',
      name: 'OpenRouter Main',
      protocol: 'OpenAI Chat Completions',
      base_url: 'https://openrouter.ai/api/v1',
      disabled: false,
      key_configured: true,
    },
    {
      id: 'openai-compat-2',
      family: 'openai-compatibility',
      name: 'Custom Relay',
      protocol: 'OpenAI Chat Completions',
      base_url: 'https://relay.example.test/v1',
      disabled: false,
      key_configured: true,
    },
    {
      id: 'openai-compat-3',
      family: 'openai-compatibility',
      name: 'OpenCode Go',
      protocol: 'OpenAI Chat Completions',
      base_url: 'https://opencode.ai/zen/go/v1',
      disabled: false,
      key_configured: true,
    },
    {
      id: 'openai-compat-4',
      family: 'openai-compatibility',
      name: 'OpenCode Zen',
      protocol: 'OpenAI Chat Completions',
      base_url: 'https://opencode.ai/zen/v1',
      disabled: false,
      key_configured: true,
    },
  ];
  const openCodeReading = (id: string, baseURL: string): ProviderBalanceItem => ({
    provider_id: id,
    official_provider: 'opencode',
    display_name: 'OpenCode',
    base_url: baseURL,
    keys: [{
      key_index: 0,
      key_mask: 'sk-oc••••••••4321',
      status: 'ok',
      observed_at_ms: Date.now(),
      opencode_go: {
        rolling: { used_percent: 30, is_limited: false, resets_at_ms: Date.now() + 3_600_000 },
        weekly: { used_percent: 40, is_limited: false, resets_at_ms: Date.now() + 86_400_000 },
        monthly: { used_percent: 50, is_limited: false, resets_at_ms: Date.now() + 864_000_000 },
      },
    }],
  });
  const balances = new Map<string, ProviderBalanceItem>([
    ['openai-compat-0', {
      provider_id: 'openai-compat-0',
      official_provider: 'deepseek',
      display_name: 'DeepSeek Main',
      base_url: 'https://api.deepseek.com/v1',
      keys: [{
        key_index: 0,
        key_mask: 'sk-ds••••••••1234',
        status: 'ok',
        observed_at_ms: Date.now(),
        deepseek: {
          is_available: true,
          balances: [{ currency: 'CNY', total_balance: '110.00', granted_balance: '10.00', topped_up_balance: '100.00' }],
        },
      }],
    }],
    ['openai-compat-1', {
      provider_id: 'openai-compat-1',
      official_provider: 'openrouter',
      display_name: 'OpenRouter Main',
      base_url: 'https://openrouter.ai/api/v1',
      keys: [{
        key_index: 0,
        key_mask: 'sk-or••••••••5678',
        status: 'ok',
        observed_at_ms: Date.now(),
        openrouter: { total_credits: 100, total_usage: 40, remaining_credits: 60 },
      }],
    }],
    ['openai-compat-3', openCodeReading('openai-compat-3', 'https://opencode.ai/zen/go/v1')],
    // A reading left from when the row pointed at Go: the Zen lane has no usage, so no badge.
    ['openai-compat-4', openCodeReading('openai-compat-4', 'https://opencode.ai/zen/v1')],
  ]);

  const onRefreshBalance = vi.fn();
  const now = vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2027-01-04T03:59:59Z'));
  const deepSeekHolidays = [{ year: 2027, off_days: [] }];
  const client = createTestQueryClient();
  const view = renderWithOmc(
    <ApiConnectionTable
      apiConnections={rows}
      isApiConnectionsLoading={false}
      emptyText="Empty"
      traffic={undefined}
      balancesByConnectionId={balances}
      deepSeekHolidays={deepSeekHolidays}
      refreshingBalanceIds={new Set(['openai-compat-1'])}
      onRefreshBalance={onRefreshBalance}
      providerIcons={{}}
      toggleApiConnectionStatus={vi.fn()}
      busyApiConnectionIds={new Set()}
      deleteApiConnectionMutation={{ mutate: vi.fn(), isPending: false } as never}
      handleOpenEdit={vi.fn()}
      setIconPickerOpen={vi.fn()}
      setTargetApiConnectionForIcon={vi.fn()}
      onRename={async () => true}
    />,
    { client },
  );
  try {
    const badges = await screen.findAllByTestId('api-connection-balance-badge');
    expect(badges).toHaveLength(3);
    expect(badges[0].tagName).toBe('BUTTON');
    expect(badges[0].textContent).toBe('¥110.00');
    const deepSeekFacts = screen.getAllByTestId('api-connection-facts')[0];
    expect(within(deepSeekFacts).getByTestId('api-connection-balance-badge')).toBe(badges[0]);
    expect(within(deepSeekFacts).getByText('1')).toBeTruthy();
    expect(badges[1].textContent).toBe('$60.00');
    // OpenCode Go: the 5-hour and monthly shares left, as two figures in one badge.
    expect(badges[2].textContent).toBe('5h70%Mo50%');
    expect(badges[2].getAttribute('aria-label')).toBe('Usage left: 5h 70%, Mo 50% (click to refresh)');
    expect(badges[1].getAttribute('aria-busy')).toBe('true');
    fireEvent.click(badges[0]);
    expect(onRefreshBalance).toHaveBeenCalledTimes(1);
    expect(onRefreshBalance).toHaveBeenCalledWith(rows[0]);

    // A disabled connection hides its balance badge even if a reading is present in cache.
    view.rerender(
      <ApiConnectionTable
        apiConnections={[{ ...rows[0], disabled: true }, rows[1], rows[2]]}
        isApiConnectionsLoading={false}
        emptyText="Empty"
        traffic={undefined}
        balancesByConnectionId={balances}
        deepSeekHolidays={deepSeekHolidays}
        refreshingBalanceIds={new Set()}
        onRefreshBalance={onRefreshBalance}
        providerIcons={{}}
        toggleApiConnectionStatus={vi.fn()}
        busyApiConnectionIds={new Set()}
        deleteApiConnectionMutation={{ mutate: vi.fn(), isPending: false } as never}
        handleOpenEdit={vi.fn()}
        setIconPickerOpen={vi.fn()}
        setTargetApiConnectionForIcon={vi.fn()}
        onRename={async () => true}
      />,
    );
    const enabledOnlyBadges = await screen.findAllByTestId('api-connection-balance-badge');
    expect(enabledOnlyBadges).toHaveLength(1);
    expect(enabledOnlyBadges[0].textContent).toBe('$60.00');
    // The price period describes DeepSeek's billing clock, not the connection's switch.
    expect(screen.getAllByTestId('deepseek-price-marker')).toHaveLength(1);
  } finally {
    view.unmount();
    now.mockRestore();
  }
});

it('animates a connection tag only when a switch revision changes', async () => {
  const view = renderWithOmc(
    <MotionScope>
      <ApiConnectionTagPresence isVisible={false} revision={0}>
        <span>Balance</span>
      </ApiConnectionTagPresence>
    </MotionScope>,
  );
  try {
    // A refresh or poll may add the tag without advancing the switch revision: it lands as it is.
    view.rerender(
      <MotionScope>
        <ApiConnectionTagPresence isVisible revision={0}>
          <span>Balance</span>
        </ApiConnectionTagPresence>
      </MotionScope>,
    );
    expect(screen.getByText('Balance').parentElement?.style.opacity).not.toBe('0');

    view.rerender(
      <MotionScope>
        <ApiConnectionTagPresence isVisible={false} revision={0}>
          <span>Balance</span>
        </ApiConnectionTagPresence>
      </MotionScope>,
    );
    await waitFor(() => expect(screen.queryByText('Balance')).toBeNull());

    // The same arrival under a switch operation starts hidden and unfolds.
    view.rerender(
      <MotionScope>
        <ApiConnectionTagPresence isVisible revision={1}>
          <span>Balance</span>
        </ApiConnectionTagPresence>
      </MotionScope>,
    );
    expect(screen.getByText('Balance').parentElement?.style.opacity).toBe('0');

    // The refresh starts at once, but its spinner and new figure wait for the entrance to settle
    // instead of retargeting the width animation while it is still running.
    view.rerender(
      <MotionScope>
        <ApiConnectionTagPresence isVisible revision={1}>
          <span>Refreshed</span>
        </ApiConnectionTagPresence>
      </MotionScope>,
    );
    expect(screen.getByText('Balance')).toBeTruthy();
    expect(screen.queryByText('Refreshed')).toBeNull();
    await waitFor(() => expect(screen.getByText('Refreshed')).toBeTruthy());

    // A refresh that withholds the reading cannot remove the tag mid-entrance either.
    view.rerender(
      <MotionScope>
        <ApiConnectionTagPresence isVisible={false} revision={1}>
          <span>Refreshed</span>
        </ApiConnectionTagPresence>
      </MotionScope>,
    );
    await waitFor(() => expect(screen.queryByText('Refreshed')).toBeNull());
    view.rerender(
      <MotionScope>
        <ApiConnectionTagPresence isVisible revision={2}>
          <span>Arriving</span>
        </ApiConnectionTagPresence>
      </MotionScope>,
    );
    expect(screen.getByText('Arriving').parentElement?.style.opacity).toBe('0');
    view.rerender(
      <MotionScope>
        <ApiConnectionTagPresence isVisible={false} revision={2}>
          <span>Withheld</span>
        </ApiConnectionTagPresence>
      </MotionScope>,
    );
    expect(screen.getByText('Arriving')).toBeTruthy();
    expect(screen.queryByText('Withheld')).toBeNull();
    await waitFor(() => expect(screen.queryByText('Arriving')).toBeNull());

    // A switch removal receives the leave variant through AnimatePresence's custom value.
    view.rerender(
      <MotionScope>
        <ApiConnectionTagPresence isVisible revision={3}>
          <span>Leaving</span>
        </ApiConnectionTagPresence>
      </MotionScope>,
    );
    await waitFor(() => expect(screen.getByText('Leaving').parentElement?.style.opacity).toBe('1'));
    view.rerender(
      <MotionScope>
        <ApiConnectionTagPresence isVisible={false} revision={4}>
          <span>Leaving</span>
        </ApiConnectionTagPresence>
      </MotionScope>,
    );
    expect(screen.getByText('Leaving')).toBeTruthy();
    await waitFor(() => expect(screen.queryByText('Leaving')).toBeNull());
  } finally { view.unmount(); }
});

it.each([
  'same commit', 'separate commits', 'late reading', 'refresh without a reading',
])('coordinates the balance reveal with switching and refreshing (%s)', async (timing) => {
  const row = {
    id: 'openai-compat-0', family: 'openai-compatibility', name: 'OpenRouter',
    protocol: 'OpenAI Chat Completions', base_url: 'https://openrouter.ai/api/v1',
    disabled: true, key_configured: true, balance_key_configured: true,
  } satisfies ProviderItem;
  const item: ProviderBalanceItem = {
    provider_id: row.id, official_provider: 'openrouter', display_name: row.name, base_url: row.base_url,
    keys: [{ key_index: 0, key_mask: 'masked', status: 'ok', openrouter: { total_credits: 100, total_usage: 40, remaining_credits: 60 } }],
  };
  const balances = new Map([[row.id, item]]);
  const toggleApiConnectionStatus = vi.fn().mockResolvedValue(true);
  const onToggleBalance = vi.fn().mockResolvedValue(timing !== 'refresh without a reading');
  const props = {
    isApiConnectionsLoading: false, emptyText: 'Empty', traffic: undefined, providerIcons: {},
    toggleApiConnectionStatus, onToggleBalance, onRefreshBalance: vi.fn(), busyApiConnectionIds: new Set<string>(),
    deleteApiConnectionMutation: { mutate: vi.fn(), isPending: false } as never,
    handleOpenEdit: vi.fn(), setIconPickerOpen: vi.fn(), setTargetApiConnectionForIcon: vi.fn(), onRename: async () => true,
  };
  const initial = { disabled: true, isRefreshing: false, hasReading: true };
  const state = React.createRef<(next: typeof initial) => void>();
  function TableHarness() {
    const [{ disabled, isRefreshing, hasReading }, setState] = React.useState(initial);
    React.useImperativeHandle(state, () => setState, []);
    return (
      <MotionScope>
        <ApiConnectionTable {...props} apiConnections={[{ ...row, disabled }]}
          balancesByConnectionId={hasReading ? balances : undefined}
          refreshingBalanceIds={new Set(isRefreshing ? [row.id] : [])} />
      </MotionScope>
    );
  }
  const view = renderWithOmc(<TableHarness />);
  const enable = () => state.current!({ disabled: false, isRefreshing: true, hasReading: true });
  try {
    const clickSwitch = () => fireEvent.click(screen.getByRole('switch', { name: 'Switch: OpenRouter' }));
    const identity = screen.getByTestId('api-connection-facts').parentElement!;
    if (timing === 'same commit') {
      toggleApiConnectionStatus.mockImplementationOnce(async () => {
        enable();
        return true;
      });
      clickSwitch();
    } else {
      const hasLateReading = timing !== 'separate commits';
      await act(async () => {
        clickSwitch();
        if (hasLateReading) {
          state.current!({ disabled: false, isRefreshing: true, hasReading: false });
        }
      });
      expect(onToggleBalance).toHaveBeenCalledOnce();
      if (hasLateReading) {
        expect(screen.queryByTestId('api-connection-balance-badge')).toBeNull();
        expect(identity.style.transform).toBe('translateY(11px)');
      }
      act(() => state.current!({ disabled: false, isRefreshing: timing === 'separate commits', hasReading: true }));
    }
    const badge = screen.getByTestId('api-connection-balance-badge');
    if (timing === 'refresh without a reading') {
      // A later poll is unrelated to the completed switch refresh.
      expect(badge.parentElement?.style.opacity).not.toBe('0');
      return;
    }
    expect(identity.style.transform).toBe('translateY(11px)');
    expect(badge.parentElement?.style.opacity).toBe('0');
    expect(badge.getAttribute('aria-busy')).toBeNull();
    await waitFor(() => expect(badge.parentElement?.style.opacity).toBe('1'));
    if (timing === 'late reading') {
      expect(badge.getAttribute('aria-busy')).toBeNull();
    } else {
      await waitFor(() => expect(badge.getAttribute('aria-busy')).toBe('true'));
    }
    await waitFor(() => expect(identity.style.transform).toBe('none'));
    expect(onToggleBalance).toHaveBeenCalledOnce();

    act(() => state.current!({ disabled: false, isRefreshing: false, hasReading: false }));
    await waitFor(() => expect(screen.queryByTestId('api-connection-balance-badge')).toBeNull());
    // The reappearing cached reading is not a second switch arrival.
    act(() => state.current!({ disabled: false, isRefreshing: false, hasReading: true }));
    expect(screen.getByTestId('api-connection-balance-badge').parentElement?.style.opacity).not.toBe('0');
  } finally { view.unmount(); }
});

it('refreshes a balance-capable connection when it is switched on, never when it is switched off', async () => {
  const rows: ProviderItem[] = [
    {
      id: 'openai-compat-0',
      family: 'openai-compatibility',
      name: 'DeepSeek Main',
      protocol: 'OpenAI Chat Completions',
      base_url: 'https://api.deepseek.com/v1',
      disabled: true,
      key_configured: true,
    },
    {
      id: 'openai-compat-1',
      family: 'openai-compatibility',
      name: 'Custom Relay',
      protocol: 'OpenAI Chat Completions',
      base_url: 'https://relay.example.test/v1',
      disabled: true,
      key_configured: true,
    },
    {
      id: 'openai-compat-2',
      family: 'openai-compatibility',
      name: 'OpenRouter Missing Key',
      protocol: 'OpenAI Chat Completions',
      base_url: 'https://openrouter.ai/api/v1',
      disabled: true,
      key_configured: true,
      balance_key_configured: false,
    },
    {
      id: 'openai-compat-3',
      family: 'openai-compatibility',
      name: 'OpenRouter Configured',
      protocol: 'OpenAI Chat Completions',
      base_url: 'https://openrouter.ai/api/v1',
      disabled: true,
      key_configured: true,
      balance_key_configured: true,
    },
    {
      id: 'openai-compat-4',
      family: 'openai-compatibility',
      name: 'DeepSeek Already On',
      protocol: 'OpenAI Chat Completions',
      base_url: 'https://api.deepseek.com/v1',
      disabled: false,
      key_configured: true,
    },
    {
      id: 'openai-compat-5',
      family: 'openai-compatibility',
      name: 'OpenRouter Already On',
      protocol: 'OpenAI Chat Completions',
      base_url: 'https://openrouter.ai/api/v1',
      disabled: false,
      key_configured: true,
      balance_key_configured: true,
    },
  ];
  const toggleApiConnectionStatus = vi.fn().mockResolvedValue(true);
  const onToggleBalance = vi.fn().mockResolvedValue(true);
  const view = renderWithOmc(
    <ApiConnectionTable
      apiConnections={rows}
      isApiConnectionsLoading={false}
      emptyText="Empty"
      traffic={undefined}
      onToggleBalance={onToggleBalance}
      providerIcons={{}}
      toggleApiConnectionStatus={toggleApiConnectionStatus}
      busyApiConnectionIds={new Set()}
      deleteApiConnectionMutation={{ mutate: vi.fn(), isPending: false } as never}
      handleOpenEdit={vi.fn()}
      setIconPickerOpen={vi.fn()}
      setTargetApiConnectionForIcon={vi.fn()}
      onRename={async () => true}
    />,
  );
  try {
    fireEvent.click(screen.getByRole('switch', { name: 'Switch: DeepSeek Main' }));
    fireEvent.click(screen.getByRole('switch', { name: 'Switch: Custom Relay' }));
    fireEvent.click(screen.getByRole('switch', { name: 'Switch: OpenRouter Missing Key' }));
    fireEvent.click(screen.getByRole('switch', { name: 'Switch: OpenRouter Configured' }));
    fireEvent.click(screen.getByRole('switch', { name: 'Switch: DeepSeek Already On' }));
    fireEvent.click(screen.getByRole('switch', { name: 'Switch: OpenRouter Already On' }));

    await waitFor(() => expect(onToggleBalance).toHaveBeenCalledTimes(2));
    expect(onToggleBalance).toHaveBeenNthCalledWith(1, rows[0]);
    expect(onToggleBalance).toHaveBeenNthCalledWith(2, rows[3]);
    expect(toggleApiConnectionStatus).toHaveBeenCalledTimes(6);
  } finally { view.unmount(); }
});

it('allows manual balance checks inside the drawer for a disabled connection without updating page balances', async () => {
  const openRouterSpec = OFFICIAL_PROVIDERS.find((p) => p.id === 'openrouter')!;
  const api = installOmcApi();
  const refreshBodies: Record<string, unknown>[] = [];
  let getCalls = 0;

  let seenProviderQuery: string | null = null;

  api.on('GET', '/management/providers/balances', (request) => {
    getCalls += 1;
    seenProviderQuery = request.query.get('provider_id');
    return {
      providers: [{
        provider_id: 'openai-compat-disabled',
        official_provider: 'openrouter',
        display_name: 'Disabled OR',
        base_url: 'https://openrouter.ai/api/v1',
        disabled: true,
        keys: [{ key_index: 0, key_mask: 'sk-or••••••••9999', status: 'unfetched' }],
      }],
    };
  });
  api.on('POST', '/management/providers/balances/refresh', (request) => {
    refreshBodies.push(request.body as Record<string, unknown>);
    return {
      providers: [{
        provider_id: 'openai-compat-disabled',
        official_provider: 'openrouter',
        display_name: 'Disabled OR',
        base_url: 'https://openrouter.ai/api/v1',
        disabled: true,
        keys: [{
          key_index: 0,
          key_mask: 'sk-or••••••••9999',
          status: 'ok',
          observed_at_ms: Date.now(),
          openrouter: { total_credits: 50, total_usage: 12.5, remaining_credits: 37.5 },
        }],
      }],
    };
  });

  const onStoredBalanceUpdated = vi.fn();
  const client = createTestQueryClient();
  const view = renderWithOmc(
    <ApiConnectionBalanceSection
      official={openRouterSpec}
      isOpen
      onToggle={() => {}}
      balanceKey={{ draft: '', onDraftChange: () => {}, isStored: true, storedMask: 'sk-or••••••••9999', isRemoved: false, onRemovedChange: () => {} }}
      baseURL="https://openrouter.ai/api/v1"
      apiConnectionId="openai-compat-disabled"
      isConnectionDisabled
      keys={[]}
      isStoredDirty={false}
      onStoredBalanceUpdated={onStoredBalanceUpdated}
    />,
    { client },
  );
  try {
    expect(await screen.findByText('Not yet queried for the current key')).toBeTruthy();
    expect(getCalls).toBe(1);
    expect(seenProviderQuery).toBe('openai-compat-disabled');
    expect(refreshBodies).toHaveLength(0);

    fireEvent.click(screen.getByRole('button', { name: 'Check balance' }));
    expect(await screen.findByText('$37.50')).toBeTruthy();
    expect(screen.getByText('$50.00')).toBeTruthy();
    expect(screen.getByText('$12.50')).toBeTruthy();
    expect(refreshBodies).toEqual([{ provider_id: 'openai-compat-disabled', include_disabled: true }]);
    expect(onStoredBalanceUpdated).not.toHaveBeenCalled();
  } finally { view.unmount(); }
});

it('keeps a manual disabled balance check when an earlier drawer GET resolves late', async () => {
  const openRouterSpec = OFFICIAL_PROVIDERS.find((p) => p.id === 'openrouter')!;
  const api = installOmcApi();
  const heldGet = api.hold('GET', '/management/providers/balances');

  api.on('POST', '/management/providers/balances/refresh', () => ({
    providers: [{
      provider_id: 'openai-compat-disabled',
      official_provider: 'openrouter',
      display_name: 'Disabled OR',
      base_url: 'https://openrouter.ai/api/v1',
      disabled: true,
      keys: [{
        key_index: 0,
        key_mask: 'sk-or••••••••9999',
        status: 'ok',
        observed_at_ms: Date.now(),
        openrouter: { total_credits: 50, total_usage: 12.5, remaining_credits: 37.5 },
      }],
    }],
  }));

  const client = createTestQueryClient();
  const view = renderWithOmc(
    <ApiConnectionBalanceSection
      official={openRouterSpec}
      isOpen
      onToggle={() => {}}
      balanceKey={{ draft: '', onDraftChange: () => {}, isStored: true, storedMask: 'sk-or••••••••9999', isRemoved: false, onRemovedChange: () => {} }}
      baseURL="https://openrouter.ai/api/v1"
      apiConnectionId="openai-compat-disabled"
      isConnectionDisabled
      keys={[]}
      isStoredDirty={false}
    />,
    { client },
  );
  try {
    await heldGet.arrived;

    fireEvent.click(screen.getByRole('button', { name: 'Check balance' }));
    expect(await screen.findByText('$37.50')).toBeTruthy();

    heldGet.release({
      providers: [{
        provider_id: 'openai-compat-disabled',
        official_provider: 'openrouter',
        display_name: 'Disabled OR',
        base_url: 'https://openrouter.ai/api/v1',
        disabled: true,
        keys: [{ key_index: 0, key_mask: 'sk-or••••••••9999', status: 'unfetched' }],
      }],
    });

    await waitFor(() => expect(client.isFetching()).toBe(0));
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(screen.getByText('$37.50')).toBeTruthy();
    expect(screen.queryByText('Not yet queried for the current key')).toBeNull();
  } finally { view.unmount(); }
});

it('keeps OpenCode Go reset countdowns counting while the drawer sits open, without reading again', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] });
  const baseNow = Date.parse('2026-12-04T10:00:00Z');
  vi.setSystemTime(baseNow);
  const api = installOmcApi();
  let reads = 0;
  api.on('POST', '/management/providers/balances/refresh', () => {
    reads += 1;
    return { providers: [] };
  });
  const openCode = OFFICIAL_PROVIDERS.find((p) => p.id === 'opencode')!;
  const stored: ProviderBalanceItem = {
    provider_id: 'openai-compat-3',
    official_provider: 'opencode',
    display_name: 'OpenCode Go',
    base_url: 'https://opencode.ai/zen/go/v1',
    keys: [{
      key_index: 0,
      key_mask: 'sk-oc••••••••4321',
      status: 'ok',
      observed_at_ms: baseNow,
      opencode_go: {
        rolling: { used_percent: 30, is_limited: false, resets_at_ms: baseNow + 30 * 60_000 },
        weekly: { used_percent: 40, is_limited: false, resets_at_ms: baseNow + 3 * 86_400_000 },
        monthly: { used_percent: 50, is_limited: false, resets_at_ms: baseNow + 20 * 86_400_000 },
      },
    }],
  };
  const view = renderWithOmc(
    <ApiConnectionBalanceSection
      official={openCode}
      isOpen
      onToggle={() => {}}
      balanceKey={{ draft: '', onDraftChange: () => {}, isStored: false, isRemoved: false, onRemovedChange: () => {} }}
      baseURL="https://opencode.ai/zen/go/v1"
      apiConnectionId="openai-compat-3"
      keys={[{ id: 'k1', apiKey: 'sk-oc-stored', proxyUrl: '' }]}
      storedBalance={stored}
      isStoredDirty={false}
    />,
  );
  try {
    expect(screen.getByText('Reset: 30m left')).toBeTruthy();
    // Ten idle minutes later the countdown has moved on its own.
    act(() => { vi.advanceTimersByTime(10 * 60_000); });
    expect(screen.getByText('Reset: 20m left')).toBeTruthy();
    expect(reads).toBe(0);
  } finally {
    view.unmount();
    vi.useRealTimers();
  }
});

it('reads OpenCode Go usage limits for a draft key into quota window cards', async () => {
  const api = installOmcApi();
  const bodies: unknown[] = [];
  api.on('POST', '/management/providers/balances/refresh', (request) => {
    bodies.push(request.body);
    return {
      providers: [{
        provider_id: '',
        official_provider: 'opencode',
        display_name: 'OpenCode',
        base_url: 'https://opencode.ai/inference/go/openai/v1',
        keys: [{
          key_index: 0,
          key_mask: 'sk-oc••••••••4321',
          status: 'ok',
          observed_at_ms: Date.now(),
          opencode_go: {
            rolling: { used_percent: 30, is_limited: false, resets_at_ms: Date.now() + 3_600_000 },
            weekly: { used_percent: 100, is_limited: true, resets_at_ms: Date.now() + 86_400_000 },
            monthly: { used_percent: 50, is_limited: false, resets_at_ms: Date.now() + 864_000_000 },
          },
        }],
      }],
    };
  });
  const openCode = OFFICIAL_PROVIDERS.find((p) => p.id === 'opencode')!;
  const view = renderWithOmc(
    <ApiConnectionBalanceSection
      official={openCode}
      isOpen
      onToggle={() => {}}
      balanceKey={{ draft: '', onDraftChange: () => {}, isStored: false, isRemoved: false, onRemovedChange: () => {} }}
      baseURL="https://opencode.ai/inference/go/openai/v1"
      keys={[{ id: 'k1', apiKey: 'sk-oc-draft', proxyUrl: '' }]}
      isStoredDirty
    />,
  );
  try {
    expect(screen.getByText('OpenCode Go usage')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Check usage' }));
    expect(await screen.findByText('5-hour limit')).toBeTruthy();
    expect(screen.getByText('Weekly limit')).toBeTruthy();
    expect(screen.getByText('Monthly limit')).toBeTruthy();
    expect(screen.getByText('70%')).toBeTruthy();
    expect(screen.getByText('0%')).toBeTruthy();
    expect(bodies).toEqual([{ base_url: 'https://opencode.ai/inference/go/openai/v1', keys: [{ key_index: 0, api_key: 'sk-oc-draft', proxy_url: '' }] }]);
  } finally { view.unmount(); }
});

it('applies a stored balance reading only while the row credentials are unchanged', async () => {
  const deepseekSpec = OFFICIAL_PROVIDERS.find((p) => p.id === 'deepseek')!;
  const reading = {
    providers: [{
      provider_id: 'openai-compat-0',
      official_provider: 'deepseek',
      display_name: 'DeepSeek',
      base_url: 'https://api.deepseek.com/v1',
      keys: [{
        key_index: 0,
        key_mask: 'sk-d••••••••ey-a',
        status: 'ok',
        observed_at_ms: Date.now(),
        deepseek: { is_available: true, balances: [{ currency: 'CNY', total_balance: '10.00', granted_balance: '0.00', topped_up_balance: '10.00' }] },
      }],
    }],
  };

  function CardHarness({ onStoredBalanceUpdated }: { onStoredBalanceUpdated: (item: ProviderBalanceItem) => void }) {
    const [keyValue, setKeyValue] = React.useState('sk-ds-key-a');
    return (
      <>
        <button type="button" onClick={() => setKeyValue('sk-ds-key-b')}>Rotate Key</button>
        <ApiConnectionBalanceSection
          official={deepseekSpec}
          isOpen
          onToggle={() => {}}
          balanceKey={{ draft: '', onDraftChange: () => {}, isStored: false, isRemoved: false, onRemovedChange: () => {} }}
          baseURL="https://api.deepseek.com/v1"
          apiConnectionId="openai-compat-0"
          keys={[{ id: 'k1', apiKey: keyValue, proxyUrl: '' }]}
          isStoredDirty={false}
          onStoredBalanceUpdated={onStoredBalanceUpdated}
        />
      </>
    );
  }

  // Control: with the credentials unchanged, the stored reading reaches the page's cache.
  {
    const api = installOmcApi();
    const held = api.hold('POST', '/management/providers/balances/refresh');
    const onStoredBalanceUpdated = vi.fn();
    const view = renderWithOmc(<CardHarness onStoredBalanceUpdated={onStoredBalanceUpdated} />);
    try {
      fireEvent.click(screen.getByRole('button', { name: 'Check balance' }));
      await held.arrived;
      held.release(reading);
      await waitFor(() => expect(onStoredBalanceUpdated).toHaveBeenCalledTimes(1));
    } finally { view.unmount(); }
  }

  // Rotated before the reading lands: the old key's figure is dropped, and the page re-reads the
  // server's cache instead. The re-read is the barrier that proves the response was handled.
  {
    const api = installOmcApi();
    const held = api.hold('POST', '/management/providers/balances/refresh');
    const onStoredBalanceUpdated = vi.fn();
    const client = createTestQueryClient();
    const invalidate = vi.spyOn(client, 'invalidateQueries');
    const view = renderWithOmc(<CardHarness onStoredBalanceUpdated={onStoredBalanceUpdated} />, { client });
    try {
      fireEvent.click(screen.getByRole('button', { name: 'Check balance' }));
      await held.arrived;
      fireEvent.click(screen.getByRole('button', { name: 'Rotate Key' }));
      held.release(reading);
      await waitFor(() => expect(invalidate).toHaveBeenCalledWith({ queryKey: ['management-providers-balances'] }));
      expect(onStoredBalanceUpdated).not.toHaveBeenCalled();
    } finally { view.unmount(); }
  }
});

it('routes manual drawer balance updates via live saved status even when editing snapshot stays stale', async () => {
  const api = installOmcApi();
  const initialStoredBalance: ProviderBalanceItem = {
    provider_id: 'openai-compat-0',
    official_provider: 'deepseek',
    display_name: 'DeepSeek',
    base_url: 'https://api.deepseek.com/v1',
    keys: [{
      key_index: 0,
      key_mask: 'sk-ds••••••••1234',
      status: 'ok',
      observed_at_ms: 1_000,
      deepseek: { is_available: true, balances: [{ currency: 'CNY', total_balance: '10.00', granted_balance: '2.00', topped_up_balance: '8.00' }] },
    }],
  };
  const freshReading: ProviderBalanceItem = {
    ...initialStoredBalance,
    keys: [{
      key_index: 0,
      key_mask: 'sk-ds••••••••1234',
      status: 'ok',
      observed_at_ms: 2_000,
      deepseek: { is_available: true, balances: [{ currency: 'CNY', total_balance: '110.00', granted_balance: '10.00', topped_up_balance: '100.00' }] },
    }],
  };

  api.on('GET', '/management/providers/balances', () => ({ providers: [{ ...initialStoredBalance, disabled: true }] }));
  api.on('POST', '/management/providers/balances/refresh', () => ({ providers: [freshReading] }));

  function DrawerLiveStatusHarness() {
    const t = useT();
    const icons = useApiConnectionIconOverrides();
    const editor = useApiConnectionManagement({ ...icons, t, toast, settleApiConnectionRow: () => {} });
    const [liveDisabled, setLiveDisabled] = React.useState(true);
    const [storedBalance, setStoredBalance] = React.useState<ProviderBalanceItem | undefined>(undefined);

    return (
      <>
        <button
          type="button"
          onClick={() => editor.handleOpenEdit({
            id: 'openai-compat-0',
            family: 'openai-compatibility',
            name: 'DeepSeek',
            protocol: 'OpenAI Chat Completions',
            base_url: 'https://api.deepseek.com/v1',
            disabled: true,
            key_configured: true,
            key_entries: [{ index: 0, api_key: 'sk-ds-key-1234' }],
          })}
        >
          Open Disabled Drawer
        </button>
        <button
          type="button"
          data-testid="remote-enable"
          onClick={() => {
            setLiveDisabled(false);
            setStoredBalance(initialStoredBalance);
          }}
        >
          Remote Enable
        </button>
        <ApiConnectionEditorDrawer
          {...editor}
          familyDisplayNames={{}}
          storedBalance={storedBalance}
          isStoredConnectionDisabled={liveDisabled}
          onStoredBalanceUpdated={setStoredBalance}
        />
      </>
    );
  }

  const client = createTestQueryClient();
  client.setQueryData(['management-plugins'], { plugins: [] });
  const view = renderWithOmc(<DrawerLiveStatusHarness />, { client });
  try {
    fireEvent.click(screen.getByRole('button', { name: 'Open Disabled Drawer' }));
    const balanceHead = await screen.findByRole('button', { name: /DeepSeek balance/ });
    fireEvent.click(balanceHead);
    expect(await screen.findByText('¥10.00')).toBeTruthy();

    // Another session enables the connection and supplies an enabled storedBalance while the
    // drawer's editingApiConnection snapshot still has disabled: true.
    fireEvent.click(screen.getByTestId('remote-enable'));
    fireEvent.click(screen.getByRole('button', { name: 'Check balance' }));
    expect(await screen.findByText('¥110.00')).toBeTruthy();
  } finally { view.unmount(); }
});

it('updates phone card transport description across state changes and opens edit from the card button', () => {
  const originalMatchMedia = window.matchMedia;
  vi.spyOn(window, 'matchMedia').mockImplementation((query: string) => ({
    matches: query.includes('max-width: 640px'),
    media: query,
    onchange: null,
    addListener: vi.fn(),
    removeListener: vi.fn(),
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    dispatchEvent: vi.fn(),
  }) as unknown as MediaQueryList);

  const handleOpenEdit = vi.fn();
  const baseRow: ProviderItem = {
    id: 'codex-0',
    family: 'codex',
    name: 'Codex Relay',
    protocol: 'OpenAI Responses',
    base_url: 'https://relay.example.test/v1',
    disabled: false,
    key_configured: true,
    behavior: { websockets: true, http_to_websockets: true },
  };
  function Harness() {
    const [row, setRow] = React.useState(baseRow);
    return (
      <>
        <button
          type="button"
          onClick={() => setRow((prev) => ({ ...prev, behavior: { websockets: false, http_to_websockets: false } }))}
        >
          Clear transport
        </button>
        <ApiConnectionTable
          apiConnections={[row]}
          isApiConnectionsLoading={false}
          emptyText="Empty"
          traffic={undefined}
          providerIcons={{}}
          toggleApiConnectionStatus={vi.fn().mockResolvedValue(true)}
          busyApiConnectionIds={new Set()}
          deleteApiConnectionMutation={{ mutate: vi.fn(), isPending: false } as never}
          handleOpenEdit={handleOpenEdit}
          setIconPickerOpen={vi.fn()}
          setTargetApiConnectionForIcon={vi.fn()}
          onRename={async () => true}
        />
      </>
    );
  }
  const view = renderWithOmc(<Harness />);
  try {
    const editButton = screen.getByRole('button', { name: 'Edit: Codex Relay' });
    const describedBy = editButton.getAttribute('aria-describedby');
    expect(describedBy).toBeTruthy();
    const descriptionText = (describedBy ?? '')
      .split(/\s+/)
      .map((id) => document.getElementById(id)?.textContent ?? '')
      .join(' ');
    expect(descriptionText).toContain('downstream WebSocket requests');
    expect(descriptionText).toContain('Converts plain HTTP /v1/responses requests onto the upstream Codex WebSocket transport');

    fireEvent.click(editButton);
    expect(handleOpenEdit).toHaveBeenCalledWith(baseRow);

    // Clearing both transport flags removes the accessible transport description cleanly.
    fireEvent.click(screen.getByRole('button', { name: 'Clear transport' }));
    expect(screen.getByRole('button', { name: 'Edit: Codex Relay' }).getAttribute('aria-describedby')).toBeNull();
  } finally {
    view.unmount();
    window.matchMedia = originalMatchMedia;
  }
});

it('keeps the DeepSeek balance dialog open when the pointer crosses price-marker, rename, and icon triggers on its way into the card', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
  const now = vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2027-01-04T04:15:00Z'));
  const mockRect = (el: HTMLElement, left: number, top: number, width: number, height: number) => {
    vi.spyOn(el, 'getBoundingClientRect').mockReturnValue({
      left,
      top,
      width,
      height,
      right: left + width,
      bottom: top + height,
      x: left,
      y: top,
      toJSON: () => ({}),
    } as DOMRect);
  };
  const onRefreshBalance = vi.fn();
  const row: ProviderItem = {
    id: 'openai-compat-0',
    family: 'openai-compatibility',
    name: 'DeepSeek',
    protocol: 'OpenAI Chat Completions',
    base_url: 'https://api.deepseek.com/v1',
    website: 'https://platform.deepseek.com',
    disabled: false,
    key_configured: true,
  };
  const balances = new Map<string, ProviderBalanceItem>([
    ['openai-compat-0', {
      provider_id: 'openai-compat-0',
      official_provider: 'deepseek',
      display_name: 'DeepSeek',
      base_url: 'https://api.deepseek.com/v1',
      keys: [{
        key_index: 0,
        key_mask: 'sk-ds••••1234',
        status: 'ok',
        observed_at_ms: Date.now(),
        deepseek: {
          is_available: true,
          balances: [{ currency: 'CNY', total_balance: '13.04', granted_balance: '0.00', topped_up_balance: '13.04' }],
        },
      }],
    }],
  ]);
  const client = createTestQueryClient();
  const view = renderWithOmc(
    <ApiConnectionTable
      apiConnections={[row]}
      isApiConnectionsLoading={false}
      emptyText="Empty"
      traffic={undefined}
      balancesByConnectionId={balances}
      deepSeekHolidays={[{ year: 2027, off_days: [] }]}
      onRefreshBalance={onRefreshBalance}
      providerIcons={{}}
      toggleApiConnectionStatus={vi.fn()}
      busyApiConnectionIds={new Set()}
      deleteApiConnectionMutation={{ mutate: vi.fn(), isPending: false } as never}
      handleOpenEdit={vi.fn()}
      setIconPickerOpen={vi.fn()}
      setTargetApiConnectionForIcon={vi.fn()}
      onRename={async () => true}
    />,
    { client },
  );
  try {
    const badge = screen.getByTestId('api-connection-balance-badge');
    const priceMarker = screen.getByTestId('deepseek-price-marker');
    const renameButton = screen.getByTestId('api-connection-rename');
    const iconTile = screen.getByRole('button', { name: 'Change icon: DeepSeek' });
    mockRect(iconTile, 72, 237, 36, 36);
    mockRect(badge, 120, 255, 66, 20);
    mockRect(priceMarker, 182, 233, 16, 20);
    mockRect(renameButton, 206, 233, 20, 20);

    fireEvent.pointerMove(badge, { pointerType: 'mouse', clientX: 160, clientY: 262 });
    await act(async () => { await vi.advanceTimersByTimeAsync(350); });
    const dialog = screen.getByRole('dialog');
    expect(within(dialog).getByTestId('balance-key-card')).toBeTruthy();
    mockRect(dialog, 40, 42, 288, 207); // bottom = 249, sideOffset = 6 above badge
    dialog.dataset.side = 'top';
    if (dialog.parentElement) dialog.parentElement.style.opacity = '';

    // Cross diagonally from the balance badge toward the bottom-right refresh button over 260ms,
    // brushing the delegated icon tile, DeepSeek price marker, and rename button in the corridor.
    fireEvent.pointerLeave(badge, { pointerType: 'mouse', clientX: 186, clientY: 254 });
    fireEvent.pointerMove(priceMarker, { pointerType: 'mouse', clientX: 190, clientY: 253 });
    await act(async () => { await vi.advanceTimersByTimeAsync(90); });
    expect(screen.getByRole('dialog')).toBe(dialog);
    expect(screen.queryByRole('tooltip')).toBeNull();

    fireEvent.pointerLeave(priceMarker, { pointerType: 'mouse', clientX: 98, clientY: 252 });
    fireEvent.pointerMove(iconTile, { pointerType: 'mouse', clientX: 98, clientY: 252 });
    await act(async () => { await vi.advanceTimersByTimeAsync(85); });
    expect(screen.getByRole('dialog')).toBe(dialog);
    expect(screen.queryByRole('tooltip')).toBeNull();

    fireEvent.pointerMove(renameButton, { pointerType: 'mouse', clientX: 214, clientY: 251 });
    await act(async () => { await vi.advanceTimersByTimeAsync(85); });
    expect(screen.getByRole('dialog')).toBe(dialog);
    expect(screen.queryByRole('tooltip')).toBeNull();

    // Arrive in the dialog and click its footer refresh button.
    fireEvent.pointerLeave(renameButton, { pointerType: 'mouse', clientX: 240, clientY: 240 });
    fireEvent.pointerEnter(dialog, { pointerType: 'mouse', clientX: 240, clientY: 240 });
    await act(async () => { await vi.advanceTimersByTimeAsync(500); });
    expect(screen.getByRole('dialog')).toBe(dialog);
    fireEvent.click(within(dialog).getByRole('button', { name: 'Check balance' }));
    expect(onRefreshBalance).toHaveBeenCalledTimes(1);
  } finally {
    view.unmount();
    now.mockRestore();
    vi.useRealTimers();
  }
});

it('edits provider default and per-key account-id with trimming and surfaces account-ids on the connection row', async () => {
  const api = installOmcApi();
  api.on('PUT', '/management/providers/openai-compat-0', () => ({ status: 'ok', family: 'openai-compatibility', id: 'openai-compat-0' }));

  const compatConnection: ProviderItem = {
    id: 'openai-compat-0',
    family: 'openai-compatibility',
    name: 'Org Relay',
    upstream_name: 'org-relay',
    protocol: 'OpenAI Chat Completions',
    base_url: 'https://relay.test/v1',
    account_id: 'org-default',
    key_account_ids: ['org-default', 'org-special'],
    disabled: false,
    key_configured: true,
    auth_indexes: ['oa-1', 'oa-2'],
    membership_tokens: ['oa-1', 'oa-2'],
    key_entries: [
      { index: 0, api_key: 'sk-key-one', proxy_url: '', weight: 1 },
      { index: 1, api_key: 'sk-key-two', account_id: 'org-special', proxy_url: '', weight: 1 },
    ],
  };

  function AccountIDHarness() {
    const t = useT();
    const icons = useApiConnectionIconOverrides();
    const editor = useApiConnectionManagement({ ...icons, t, toast, settleApiConnectionRow: () => {} });
    return <>
      <ApiConnectionTable
        apiConnections={[compatConnection]}
        isApiConnectionsLoading={false}
        emptyText="empty"
        traffic={undefined}
        providerIcons={{}}
        toggleApiConnectionStatus={editor.toggleApiConnectionStatus}
        busyApiConnectionIds={editor.busyApiConnectionIds}
        deleteApiConnectionMutation={editor.deleteApiConnectionMutation}
        handleOpenEdit={editor.handleOpenEdit}
        setIconPickerOpen={editor.setIconPickerOpen}
        setTargetApiConnectionForIcon={editor.setTargetApiConnectionForIcon}
        onRename={editor.renameApiConnection}
      />
      <ApiConnectionEditorDrawer {...editor} familyDisplayNames={{}} />
    </>;
  }

  const client = createTestQueryClient();
  client.setQueryData(['management-plugins'], { plugins: [] });
  const view = renderWithOmc(<AccountIDHarness />, { client });
  try {
    // Provider table row shows the primary account-id and +1 count for multiple accounts.
    const rowChip = screen.getByTestId('api-connection-account-id');
    expect(rowChip.textContent).toBe('org-default+1');

    // Open editor via the row Edit action.
    fireEvent.click(screen.getByRole('button', { name: 'Edit: Org Relay' }));
    // Collapsed key headers show inherited default for key #1 and explicit override for key #2.
    expect(await screen.findByTestId('key-account-id-badge-0')).toHaveProperty('textContent', 'org-default');
    expect(screen.getByTestId('key-account-id-badge-1').textContent).toBe('org-special');

    // Edit provider default with surrounding whitespace.
    const providerDefaultInput = screen.getByDisplayValue('org-default');
    fireEvent.change(providerDefaultInput, { target: { value: '  org-next  ' } });

    // Expand Key #1 and verify placeholder reflects inherited default, then set a per-key override.
    fireEvent.click(screen.getByRole('button', { name: /^Key #1/ }));
    const key1AccountInput = screen.getByPlaceholderText('Inherits org-next');
    fireEvent.change(key1AccountInput, { target: { value: '  acct-k1  ' } });

    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(api.writes('/providers/openai-compat-0')).toHaveLength(1));
    const body = api.writes('/providers/openai-compat-0')[0].body as Record<string, unknown>;
    expect(body.account_id).toBe('org-next');
    expect((body.keys as Record<string, unknown>[])[0].account_id).toBe('acct-k1');
    // Untouched key #2 omits account_id so unrelated saves cannot overwrite concurrent updates.
    expect((body.keys as Record<string, unknown>[])[1].account_id).toBeUndefined();
  } finally {
    view.unmount();
  }
});

it('omits untouched account IDs on unrelated compatibility edits and preserves inherited account IDs on protocol moves', async () => {
  const api = installOmcApi();
  api.on('PUT', '/management/providers/openai-compat-0', () => ({ status: 'ok', family: 'openai-compatibility', id: 'openai-compat-0' }));

  const compatConnection: ProviderItem = {
    id: 'openai-compat-0',
    family: 'openai-compatibility',
    name: 'Org Relay',
    upstream_name: 'org-relay',
    protocol: 'OpenAI Chat Completions',
    base_url: 'https://relay.test/v1',
    account_id: 'org-default',
    key_account_ids: ['org-default', 'org-special'],
    disabled: false,
    key_configured: true,
    auth_indexes: ['oa-1', 'oa-2'],
    membership_tokens: ['oa-1', 'oa-2'],
    key_entries: [
      { index: 0, api_key: 'sk-key-one', proxy_url: '', weight: 1 },
      { index: 1, api_key: 'sk-key-two', account_id: 'org-special', proxy_url: '', weight: 1 },
    ],
  };

  function Harness() {
    const t = useT();
    const icons = useApiConnectionIconOverrides();
    const editor = useApiConnectionManagement({ ...icons, t, toast, settleApiConnectionRow: () => {} });
    return <>
      <button type="button" onClick={() => editor.handleOpenEdit(compatConnection)}>Open Edit</button>
      <ApiConnectionEditorDrawer {...editor} familyDisplayNames={{}} />
    </>;
  }

  const client = createTestQueryClient();
  client.setQueryData(['management-plugins'], { plugins: [] });
  const view = renderWithOmc(<Harness />, { client });
  try {
    // 1. Unrelated edit (name only) omits both provider and per-key account_id.
    fireEvent.click(screen.getByRole('button', { name: 'Open Edit' }));
    const nameInput = await screen.findByDisplayValue('Org Relay');
    fireEvent.change(nameInput, { target: { value: 'Org Relay Renamed' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(api.writes('/providers/openai-compat-0')).toHaveLength(1));
    const unrelatedBody = api.writes('/providers/openai-compat-0')[0].body as Record<string, unknown>;
    expect('account_id' in unrelatedBody).toBe(false);
    for (const keyItem of unrelatedBody.keys as Record<string, unknown>[]) {
      expect('account_id' in keyItem).toBe(false);
    }

    // 2. Switching protocol compat -> claude materializes inherited default on key #1 and omits
    // untouched account_id on save so the backend inherits the live provider default.
    fireEvent.click(screen.getByRole('button', { name: 'Open Edit' }));
    expect(await screen.findByDisplayValue('Org Relay')).toBeTruthy();
    const protocolTrigger = document.querySelector<HTMLElement>('[id$="-family"]')!;
    fireEvent.click(protocolTrigger);
    fireEvent.click(await screen.findByRole('option', { name: /Anthropic Messages/i }));
    // Key #1 keeps showing org-default after switching to native.
    expect(screen.getByTestId('key-account-id-badge-0').textContent).toBe('org-default');
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(api.writes('/providers/openai-compat-0')).toHaveLength(2));
    const moveBody = api.writes('/providers/openai-compat-0')[1].body as Record<string, unknown>;
    expect(moveBody.family).toBe('claude');
    expect('account_id' in moveBody).toBe(false);
    expect('account_id' in (moveBody.keys as Record<string, unknown>[])[0]).toBe(false);
    expect('account_id' in (moveBody.keys as Record<string, unknown>[])[1]).toBe(false);
  } finally {
    view.unmount();
  }
});
