import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { createMemoryRouter, RouterProvider, useLocation } from 'react-router-dom';
import { expect, it, vi } from 'vitest';
import { useT } from '../src/shared/i18n';
import { useState } from 'react';
import { ApiConnectionsPage } from '../src/features/apiConnections/ApiConnectionsPage';
import { ApiConnectionEditorDrawer } from '../src/features/apiConnections/components/ApiConnectionEditorDrawer';
import { useApiConnectionManagement } from '../src/features/apiConnections/components/useApiConnectionManagement';
import { useApiConnectionIconOverrides } from '../src/features/apiConnections/components/useApiConnectionIconOverrides';
import type { Toast } from '../src/shared/components/feedback';
import type { ProviderItem } from '../src/shared/types/providers';
import { installOmcApi, json } from './support/omcApi';
import { createTestQueryClient, openSelect, renderWithOmc } from './support/render';

const PROVIDER: ProviderItem = {
  id: 'openai-compat-0', family: 'openai-compatibility', name: 'Relay', upstream_name: 'relay',
  protocol: 'OpenAI Compatible', base_url: 'https://relay.example.test/v1', website: 'https://relay.example.test',
  disabled: false, key_configured: true,
  key_entries: [{ index: 0, api_key: 'fixture-key-one', weight: 3 }, { index: 1, api_key: 'fixture-key-two', weight: 4 }],
  model_entries: [{ name: 'model-one', alias: 'one', image: true, options: { max_context_length: 32000, use_max_completion_tokens: true } }],
};
const toast: Toast = {
  success: vi.fn(), error: vi.fn(), warning: vi.fn(), info: vi.fn(), pending: () => () => {}, dismiss: vi.fn(),
};

function DraftProbes() {
  const t = useT();
  const [hasOpened, setHasOpened] = useState(false);
  const editor = useApiConnectionManagement({
    t, toast, providerIcons: {}, writeApiConnectionIcon: async () => ({ ok: true }),
    shiftCachedApiConnectionIcons: () => {}, settleApiConnectionRow: () => {},
  });
  return <>
    <button onClick={() => { editor.handleOpenEdit(PROVIDER); setHasOpened(true); }}>Load draft</button>
    {hasOpened && <>
      <button onClick={() => editor.setFormFamily('claude')}>Switch to Messages</button>
      <button onClick={() => { void editor.handleTestAllKeys(); }}>Probe draft</button>
      <button onClick={() => { void editor.handlePullModels(); }}>Pull draft models</button>
    </>}
  </>;
}

it('uses the selected draft protocol for probes and model pulls without resolving the old provider id', async () => {
  const api = installOmcApi();
  api.on('POST', '/management/providers/probe', () => ({ ok: true }));
  api.on('POST', '/management/providers/pull-models', () => ({ models: ['model-one'] }));
  const requests = () => api.writes().map(request => request.body as Record<string, unknown>);
  const view = renderWithOmc(<DraftProbes />);
  try {
    fireEvent.click(screen.getByRole('button', { name: 'Load draft' }));
    fireEvent.click(screen.getByRole('button', { name: 'Switch to Messages' }));
    fireEvent.click(screen.getByRole('button', { name: 'Probe draft' }));
    fireEvent.click(screen.getByRole('button', { name: 'Pull draft models' }));
    await waitFor(() => expect(requests()).toHaveLength(3));
    for (const request of requests()) {
      expect(request.family).toBe('claude');
      expect(request.provider_id).toBeUndefined();
      expect(request.base_url).toBe(PROVIDER.base_url);
    }
    expect(requests().slice(0, 2).map(request => request.api_key)).toEqual(['fixture-key-one', 'fixture-key-two']);
  } finally { view.unmount(); }
});

function TestModelDraft() {
  const t = useT();
  const editor = useApiConnectionManagement({ t, toast, providerIcons: {}, writeApiConnectionIcon: async () => ({ ok: true }), shiftCachedApiConnectionIcons: () => {}, settleApiConnectionRow: () => {} });
  const provider = { ...PROVIDER, test_model: 'model-two', model_entries: [{ name: 'model-one' }, { name: 'model-two' }, { name: 'auto' }] };
  return <>
    <button onClick={() => editor.handleOpenEdit(provider)}>Open test model</button>
    <button onClick={() => editor.setFormTestModel('model-one')}>Select first model</button>
    <button onClick={() => editor.setFormTestModel('auto')}>Select model named auto</button>
    <button onClick={() => editor.setFormTestModel('')}>Select automatic</button>
    <button onClick={editor.handleSaveApiConnection}>Save test model</button>
    <button onClick={() => { void editor.handleTestAllKeys(); }}>Test selected model</button>
    <button onClick={editor.handleCloseApiConnectionDrawer}>Close drawer</button>
    <output>{editor.formTestModel}</output>
  </>;
}

it('restores, probes and saves the chosen test model', async () => {
  const api = installOmcApi({ providers: [PROVIDER] });
  api.on('POST', '/management/providers/probe', () => ({ ok: true }));
  const view = renderWithOmc(<TestModelDraft />);
  try {
    fireEvent.click(screen.getByRole('button', { name: 'Open test model' }));
    expect(screen.getByText('model-two')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Test selected model' }));
    await waitFor(() => expect(api.writes().filter(request => request.path.endsWith('/probe'))).toHaveLength(2));
    expect((api.writes()[0].body as Record<string, unknown>).model).toBe('model-two');
    fireEvent.click(screen.getByRole('button', { name: 'Select first model' }));
    fireEvent.click(screen.getByRole('button', { name: 'Save test model' }));
    await waitFor(() => expect(api.writes().some(request => request.method === 'PUT' && request.path.endsWith('/management/providers/openai-compat-0'))).toBe(true));
    const saved = api.writes().find(request => request.method === 'PUT' && request.path.endsWith('/management/providers/openai-compat-0'));
    expect((saved?.body as Record<string, unknown>).test_model).toBe('model-one');
  } finally { view.unmount(); }
});

it('distinguishes automatic from a configured model named auto', async () => {
  const api = installOmcApi({ providers: [PROVIDER] });
  api.on('POST', '/management/providers/probe', () => ({ ok: true }));
  const view = renderWithOmc(<TestModelDraft />);
  try {
    fireEvent.click(screen.getByRole('button', { name: 'Open test model' }));
    fireEvent.click(screen.getByRole('button', { name: 'Select model named auto' }));
    fireEvent.click(screen.getByRole('button', { name: 'Test selected model' }));
    await waitFor(() => expect(api.writes().filter(request => request.path.endsWith('/probe'))).toHaveLength(2));
    expect((api.writes()[0].body as Record<string, unknown>).model).toBe('auto');
    fireEvent.click(screen.getByRole('button', { name: 'Save test model' }));
    await waitFor(() => expect(api.writes().some(request => request.method === 'PUT' && request.path.endsWith('/management/providers/openai-compat-0'))).toBe(true));
    expect((api.writes().find(request => request.method === 'PUT' && request.path.endsWith('/management/providers/openai-compat-0'))?.body as Record<string, unknown>).test_model).toBe('auto');
    fireEvent.click(screen.getByRole('button', { name: 'Select automatic' }));
    fireEvent.click(screen.getByRole('button', { name: 'Test selected model' }));
    await waitFor(() => expect(api.writes().filter(request => request.path.endsWith('/probe'))).toHaveLength(4));
    expect((api.writes().filter(request => request.path.endsWith('/probe'))[2].body as Record<string, unknown>).model).toBe('model-one');
  } finally { view.unmount(); }
});

it('keeps probe failures readable until dismissed', async () => {
  const api = installOmcApi({ providers: [PROVIDER] });
  const reason = `upstream answered 401: ${'long error '.repeat(40)}end`;
  api.on('POST', '/management/providers/probe', () => ({ ok: false, error: reason }));
  vi.mocked(toast.error).mockClear();
  const view = renderWithOmc(<TestModelDraft />);
  try {
    fireEvent.click(screen.getByRole('button', { name: 'Open test model' }));
    fireEvent.click(screen.getByRole('button', { name: 'Test selected model' }));
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith('Connectivity test failed', { detail: reason, isPersistent: true }));
  } finally { view.unmount(); }
});

it('dismisses an in-flight pending probe toast immediately when the drawer closes', async () => {
  const api = installOmcApi({ providers: [PROVIDER] });
  const resolvers: Array<(value: Response) => void> = [];
  api.on('POST', '/management/providers/probe', () => new Promise<Response>((resolve) => { resolvers.push(resolve); }));
  const hide = vi.fn();
  const originalPending = toast.pending;
  toast.pending = vi.fn(() => hide);
  const view = renderWithOmc(<TestModelDraft />);
  try {
    fireEvent.click(screen.getByRole('button', { name: 'Open test model' }));
    fireEvent.click(screen.getByRole('button', { name: 'Test selected model' }));
    await waitFor(() => expect(resolvers).toHaveLength(2));
    expect(toast.pending).toHaveBeenCalledTimes(1);
    expect(hide).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole('button', { name: 'Close drawer' }));
    expect(hide).toHaveBeenCalledTimes(1);
  } finally {
    for (const resolve of resolvers) resolve(json({ ok: true }));
    toast.pending = originalPending;
    view.unmount();
  }
});

function Editor({ provider = PROVIDER }: { provider?: ProviderItem }) {
  const t = useT();
  const icons = useApiConnectionIconOverrides();
  const editor = useApiConnectionManagement({ ...icons, t, toast, settleApiConnectionRow: () => {} });
  return <>
    <button onClick={() => editor.handleOpenEdit(provider)}>Edit fixture</button>
    <ApiConnectionEditorDrawer {...editor} familyDisplayNames={{}} />
  </>;
}

it('saves a changed protocol with the original identity and refreshes migrated icons before writing them', async () => {
  const client = createTestQueryClient();
  client.setQueryData(['management-plugins'], { plugins: [] });
  client.setQueryData(['preferences'], { provider_icons: { 'openai-compat-0': 'DeepSeek', 'openai-compat-1': 'Anthropic' } });
  const api = installOmcApi({
    providers: [PROVIDER],
    preferences: { provider_icons: { 'openai-compat-0': 'Anthropic', 'codex-1': 'DeepSeek' } },
  });
  api.on('PUT', '/management/providers/openai-compat-0', () => ({ status: 'ok', id: 'codex-1', ids: ['codex-1', 'codex-2'] }));
  const writes = () => api.writes() as { path: string; query: URLSearchParams; body: Record<string, unknown> }[];
  const view = renderWithOmc(<Editor />, { client });
  try {
    fireEvent.click(screen.getByRole('button', { name: 'Edit fixture' }));
    const protocol = await screen.findByRole('combobox', { name: 'Protocol' });
    expect((protocol as HTMLInputElement).disabled).toBe(false);
    await openSelect(protocol);
    fireEvent.click(await screen.findByText('OpenAI Responses'));
    expect(screen.queryByText(/Saving creates a separate connection for each key/)).toBeNull();
    expect(await screen.findByText(/Applies the selected protocol on save/)).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(writes()).toHaveLength(2));
    expect(writes()[0].path).toMatch(/\/management\/providers\/openai-compat-0$/);
    expect(writes()[0].query.get('connection')).toBe('true');
    expect(writes()[0].body).toMatchObject({
      family: 'codex', expected_name: 'relay', name: 'Relay', base_url: PROVIDER.base_url, website: PROVIDER.website,
      keys: [{ api_key: 'fixture-key-one', weight: 3 }, { api_key: 'fixture-key-two', weight: 4 }],
      model_entries: [{ name: 'model-one', alias: 'one', image: false, options: { max_context_length: 32000 } }],
    });
    expect(writes()[1].body).toEqual({ 'openai-compat-0': 'Anthropic', 'codex-1': 'DeepSeek' });
  } finally { view.unmount(); }
});

it('warns without overwriting stale icons when preference refresh fails after a position-shifting save, and guards drawer close by session', async () => {
  const client = createTestQueryClient();
  client.setQueryData(['management-plugins'], { plugins: [] });
  client.setQueryData(['preferences'], { provider_icons: { 'openai-compat-0': 'DeepSeek', 'openai-compat-1': 'Anthropic' } });
  const api = installOmcApi({ providers: [PROVIDER] });
  let releasePut!: (value: Response) => void;
  api.on('PUT', '/management/providers/openai-compat-0', () => new Promise<Response>((resolve) => { releasePut = resolve; }));
  api.on('GET', '/preferences', () => json({ error: 'temporary preference outage' }, 500));
  vi.mocked(toast.warning).mockClear();

  const secondProvider: ProviderItem = {
    ...PROVIDER,
    id: 'codex-0',
    family: 'codex',
    name: 'Other Connection',
    auth_index: 'cx-other',
    auth_indexes: ['cx-other'],
  };

  function SessionHarness() {
    const t = useT();
    const icons = useApiConnectionIconOverrides();
    const editor = useApiConnectionManagement({ ...icons, t, toast, settleApiConnectionRow: () => {} });
    return <>
      <button onClick={() => editor.handleOpenEdit(PROVIDER)}>Open First</button>
      <button onClick={() => editor.handleOpenEdit(secondProvider)}>Open Second</button>
      <button onClick={() => editor.setFormFamily('codex')}>Switch Codex</button>
      <button onClick={editor.handleSaveApiConnection}>Save Now</button>
      <output data-testid="drawer-open">{String(editor.isApiConnectionDrawerOpen)}</output>
    </>;
  }

  const view = renderWithOmc(<SessionHarness />, { client });
  try {
    fireEvent.click(screen.getByRole('button', { name: 'Open First' }));
    fireEvent.click(screen.getByRole('button', { name: 'Switch Codex' }));
    fireEvent.click(screen.getByRole('button', { name: 'Save Now' }));
    await waitFor(() => expect(releasePut).toBeDefined());

    // Open a different connection before the first save resolves: the old save must not close it.
    fireEvent.click(screen.getByRole('button', { name: 'Open Second' }));
    releasePut(json({ status: 'ok', id: 'codex-1', ids: ['codex-1', 'codex-2'] }));

    await waitFor(() => expect(toast.warning).toHaveBeenCalledWith(
      'API connection saved, but its icon could not be updated; reload and try again',
    ));
    expect(api.writes('/preferences')).toHaveLength(0);
    expect(screen.getByTestId('drawer-open').textContent).toBe('true');
  } finally { view.unmount(); }
});

it('shows, validates, and saves request-scoped error rules for Vertex connections', async () => {
  const vertexProvider: ProviderItem = {
    id: 'vertex-0',
    family: 'vertex',
    name: 'Vertex AI',
    protocol: 'Vertex Generate Content',
    base_url: 'https://vertex.example.test/v1',
    disabled: false,
    key_configured: true,
    auth_index: 'vx-1',
    key_entries: [{ index: 0, api_key: 'fixture-vertex-key' }],
    runtime_policy: {
      cooling: 'inherit',
      supports_error_rules: true,
      error_rules: [{ status: 429, match: ['RESOURCE_EXHAUSTED'], action: 'stop-and-cooldown' }],
    },
  };
  const client = createTestQueryClient();
  client.setQueryData(['management-plugins'], { plugins: [] });
  const api = installOmcApi({ providers: [vertexProvider] });
  api.on('PUT', '/management/providers/vertex-0', () => ({ status: 'ok', id: 'vertex-0' }));
  vi.mocked(toast.warning).mockClear();
  const view = renderWithOmc(<Editor provider={vertexProvider} />, { client });
  try {
    fireEvent.click(screen.getByRole('button', { name: 'Edit fixture' }));
    fireEvent.click(await screen.findByRole('button', { name: /Runtime policy/ }));
    expect(await screen.findByTestId('error-rules-editor')).toBeTruthy();
    expect(screen.getByLabelText('Rule 1: Status code')).toHaveProperty('value', '429');
    expect(screen.getByLabelText('Rule 1: Pattern')).toHaveProperty('value', 'RESOURCE_EXHAUSTED');

    // Adding an incomplete rule blocks saving until fixed.
    fireEvent.click(screen.getByRole('button', { name: 'Add rule' }));
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    expect(toast.warning).toHaveBeenCalledWith('Error rule 2 is incomplete. Fix it before saving.');
    expect(api.writes('/management/providers/vertex-0')).toHaveLength(0);

    fireEvent.change(screen.getByLabelText('Rule 2: Status code'), { target: { value: '400' } });
    fireEvent.change(screen.getByLabelText('Rule 2: Pattern'), { target: { value: 'INVALID_ARGUMENT' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));

    await waitFor(() => expect(api.writes('/management/providers/vertex-0')).toHaveLength(1));
    expect((api.writes('/management/providers/vertex-0')[0].body as Record<string, unknown>).runtime_policy).toEqual({
      cooling: 'inherit',
      error_rules: [
        { status: 429, match: ['RESOURCE_EXHAUSTED'], action: 'stop-and-cooldown' },
        { status: 400, match: ['INVALID_ARGUMENT'], action: 'continue' },
      ],
    });
  } finally { view.unmount(); }
});

it('associates every single-control Field label with its focusable control in ApiConnectionEditorDrawer', async () => {
  const client = createTestQueryClient();
  client.setQueryData(['management-plugins'], { plugins: [] });
  installOmcApi({ providers: [PROVIDER] });
  const view = renderWithOmc(<Editor />, { client });
  try {
    fireEvent.click(screen.getByRole('button', { name: 'Edit fixture' }));

    const family = await screen.findByRole('combobox', { name: 'Protocol' });
    const name = screen.getByRole('textbox', { name: 'Display name' }) as HTMLInputElement;
    const baseUrl = screen.getByRole('textbox', { name: 'Endpoint Base URL' }) as HTMLInputElement;
    const website = screen.getByRole('textbox', { name: 'Website' }) as HTMLInputElement;
    const prefix = screen.getByRole('textbox', { name: 'Prefix' }) as HTMLInputElement;
    const priority = screen.getByRole('spinbutton', { name: 'Priority' }) as HTMLInputElement;
    const testModel = screen.getByRole('combobox', { name: 'Test model' });

    // Confirm DOM <label htmlFor> lookup matches the exact same focusable controls.
    expect(screen.getByLabelText(/Protocol/)).toBe(family);
    expect(screen.getByLabelText(/Display name/)).toBe(name);
    expect(screen.getByLabelText(/Endpoint Base URL/, { selector: 'input' })).toBe(baseUrl);
    expect(screen.getByLabelText('Website')).toBe(website);
    expect(screen.getByLabelText('Prefix')).toBe(prefix);
    expect(screen.getByLabelText('Priority')).toBe(priority);
    expect(screen.getByLabelText('Test model', { selector: 'input' })).toBe(testModel);

    expect(name.value).toBe('Relay');
    expect(baseUrl.value).toBe(PROVIDER.base_url);
    expect(website.value).toBe(PROVIDER.website);

    const controls = [family, name, baseUrl, website, prefix, priority, testModel];
    const ids = controls.map((control) => control.id);
    expect(ids.every((id) => id.length > 0)).toBe(true);
    expect(new Set(ids).size).toBe(controls.length);

    for (const control of controls) {
      const fieldRoot = control.closest('[data-slot="field"]');
      const label = fieldRoot?.querySelector('label');
      expect(label?.getAttribute('for')).toBe(control.id);
    }

    // Invalid website marks the enclosing Field with data-invalid without leaking DOM disabled.
    const websiteField = website.closest('[data-slot="field"]')!;
    const familyField = family.closest('[data-slot="field"]')!;
    expect(familyField.hasAttribute('disabled')).toBe(false);
    expect(websiteField.hasAttribute('data-invalid')).toBe(false);
    fireEvent.change(website, { target: { value: 'invalid-url' } });
    expect(websiteField.getAttribute('data-invalid')).toBe('');
    expect(screen.getByRole('alert').textContent).toBeTruthy();
    fireEvent.change(website, { target: { value: 'https://relay.example.test' } });
    expect(websiteField.hasAttribute('data-invalid')).toBe(false);
  } finally { view.unmount(); }
});

it('shows five primary protocols by default, reveals secondary drivers via Show more, renders color icons, and updates name & Base URL guidance per protocol', async () => {
  const client = createTestQueryClient();
  client.setQueryData(['management-plugins'], { plugins: [] });
  installOmcApi({ providers: [PROVIDER] });
  const view = renderWithOmc(<Editor />, { client });
  try {
    fireEvent.click(screen.getByRole('button', { name: 'Edit fixture' }));
    const protocol = await screen.findByRole('combobox', { name: 'Protocol' });
    const displayName = screen.getByRole('textbox', { name: 'Display name' }) as HTMLInputElement;
    const baseUrl = screen.getByRole('textbox', { name: 'Endpoint Base URL' }) as HTMLInputElement;
    const readBaseUrlHint = async () => {
      const hintBtn = screen.getByRole('button', { name: /Endpoint Base URL/i });
      fireEvent.pointerDown(hintBtn, { pointerType: 'touch' });
      fireEvent.click(hintBtn);
      const text = (await screen.findByRole('tooltip')).textContent ?? '';
      fireEvent.pointerDown(hintBtn, { pointerType: 'touch' });
      fireEvent.click(hintBtn);
      return text;
    };

    // Default openai-compatibility (OpenAI Chat Completions) requires /v1 and carries its own name placeholder.
    expect(displayName.placeholder).toBe('e.g. DeepSeek / OpenRouter');
    expect(baseUrl.placeholder).toBe('https://example.com/v1');
    expect(await readBaseUrlHint()).toMatch(/including the \/v1 path/i);

    const listbox = await openSelect(protocol);
    const defaultOptions = Array.from(listbox.querySelectorAll('[role="option"]')).map((node) => node.textContent?.trim());
    expect(defaultOptions).toEqual([
      'OpenAI Chat Completions',
      'OpenAI Responses',
      'Anthropic Messages',
      'Gemini GenerateContent',
      'Gemini Interactions',
    ]);
    // Every visible option renders its brand mark, using color artwork where available.
    expect(listbox.querySelectorAll('[role="option"] [data-remote-image]').length).toBe(5);
    expect(listbox.querySelector('[role="option"] img[src*="codex-color.svg"]')).toBeTruthy();
    expect(listbox.querySelectorAll('[role="option"] img[src*="gemini-color.svg"]').length).toBe(2);
    expect(screen.queryByRole('option', { name: 'Vertex AI' })).toBeNull();

    // Expanding "Show more" keeps the dropdown open and reveals xAI, Meta Muse, and Vertex AI with color icons where available.
    const showMore = screen.getByRole('button', { name: 'Show more' });
    fireEvent.click(showMore);
    const expandedOptions = Array.from(listbox.querySelectorAll('[role="option"]')).map((node) => node.textContent?.trim());
    expect(expandedOptions).toEqual([
      'OpenAI Chat Completions',
      'OpenAI Responses',
      'Anthropic Messages',
      'Gemini GenerateContent',
      'Gemini Interactions',
      'xAI (Grok)',
      'Meta Muse',
      'Vertex AI',
    ]);
    expect(listbox.querySelectorAll('[role="option"] [data-remote-image]').length).toBe(8);
    expect(listbox.querySelector('[role="option"] img[src*="vertexai-color.svg"]')).toBeTruthy();
    expect(listbox.querySelector('[role="option"] img[src*="meta-color.svg"]')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Show more' })).toBeNull();

    // Switching to Vertex AI switches name placeholder, Base URL placeholder, and concise no-/v1 hint.
    fireEvent.click(screen.getByRole('option', { name: 'Vertex AI' }));
    expect(protocol.textContent?.trim()).toBe('Vertex AI');
    expect(displayName.placeholder).toBe('e.g. Vertex AI / ZenMux');
    expect(baseUrl.placeholder).toBe('https://example.com');
    const baseUrlDesc = await readBaseUrlHint();
    expect(baseUrlDesc).toMatch(/without \/v1/i);
    expect(baseUrlDesc).not.toMatch(/appends the version path/i);

    // Reopening while a secondary protocol is selected keeps secondary options visible.
    const reopened = await openSelect(protocol);
    expect(Array.from(reopened.querySelectorAll('[role="option"]')).map((node) => node.textContent?.trim())).toContain('Vertex AI');
    expect(screen.queryByRole('button', { name: 'Show more' })).toBeNull();

    // Switching to Anthropic Messages updates name placeholder, keeps no-/v1 guidance, and collapses secondary protocols on next open.
    fireEvent.click(screen.getByRole('option', { name: 'Anthropic Messages' }));
    expect(protocol.textContent?.trim()).toBe('Anthropic Messages');
    expect(displayName.placeholder).toBe('e.g. Anthropic / Kimi');
    expect(baseUrl.placeholder).toBe('https://example.com');
    expect(await readBaseUrlHint()).toMatch(/without \/v1/i);

    const reopenedPrimary = await openSelect(protocol);
    expect(reopenedPrimary.querySelectorAll('[role="option"]').length).toBe(5);
    expect(screen.getByRole('button', { name: 'Show more' })).toBeTruthy();
  } finally { view.unmount(); }
});

function LocationProbe() {
  const location = useLocation();
  return <output data-testid="location-probe">{`${location.pathname}${location.search}${location.hash}`}</output>;
}

it('preserves unrelated query parameters and URL hash when consuming one-shot deep-link params', async () => {
  const api = installOmcApi({ providers: [PROVIDER] });
  api.on('GET', '/management/providers/balances', () => ({ providers: [] }));
  api.on('GET', '/management/dashboard/providers', () => ({ providers: [] }));
  const client = createTestQueryClient();
  client.setQueryData(['management-plugins'], { plugins: [] });
  const view = renderWithOmc(
    <>
      <LocationProbe />
      <ApiConnectionsPage />
    </>,
    {
      client,
      route: '/api-connections?provider=openai-compat-0&source=acceptance%20route#details',
    },
  );
  try {
    await waitFor(() => {
      const current = new URL(screen.getByTestId('location-probe').textContent ?? '', 'http://localhost');
      expect(current.pathname).toBe('/api-connections');
      expect(current.searchParams.has('provider')).toBe(false);
    });
    const finalUrl = new URL(screen.getByTestId('location-probe').textContent ?? '', 'http://localhost');
    expect(finalUrl.searchParams.get('source')).toBe('acceptance route');
    expect(finalUrl.hash).toBe('#details');
  } finally { view.unmount(); }
});

it('consumes ?action=add once under DataRouter so cancel, close, and save all dismiss the drawer cleanly', async () => {
  const api = installOmcApi({ providers: [PROVIDER] });
  api.on('GET', '/management/providers/balances', () => ({ providers: [] }));
  api.on('GET', '/management/dashboard/providers', () => ({ providers: [] }));
  api.on('POST', '/management/providers', () => ({ id: 'openai-compat-1' }));
  const client = createTestQueryClient();
  client.setQueryData(['management-plugins'], { plugins: [] });

  const router = createMemoryRouter(
    [
      {
        path: '/api-connections',
        element: (
          <>
            <LocationProbe />
            <ApiConnectionsPage />
          </>
        ),
      },
    ],
    { initialEntries: ['/api-connections?action=add&source=palette#new'] },
  );

  const navigateSpy = vi.spyOn(router, 'navigate');
  const view = renderWithOmc(<RouterProvider router={router} />, { client, isStrict: true });
  try {
    const dialog = await screen.findByRole('dialog', {}, { timeout: 5000 });
    expect(dialog).toBeTruthy();
    await waitFor(() => {
      const current = new URL(screen.getByTestId('location-probe').textContent ?? '', 'http://localhost');
      expect(current.searchParams.has('action')).toBe(false);
      expect(current.searchParams.get('source')).toBe('palette');
      expect(current.hash).toBe('#new');
    });
    expect(navigateSpy).toHaveBeenCalledTimes(1);

    // Cancel closes the drawer and keeps it closed.
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());

    // Re-entering ?action=add opens the drawer again, and the header close (X) button dismisses it.
    navigateSpy.mockClear();
    await act(async () => {
      await router.navigate('/api-connections?action=add');
    });
    const reopened = await screen.findByRole('dialog');
    await waitFor(() => {
      const current = new URL(screen.getByTestId('location-probe').textContent ?? '', 'http://localhost');
      expect(current.searchParams.has('action')).toBe(false);
    });
    // 1 explicit navigation + 1 consumption replacement.
    expect(navigateSpy).toHaveBeenCalledTimes(2);
    fireEvent.click(within(reopened).getByRole('button', { name: 'Close' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());

    // Simultaneous ?action=add&provider=... consumes both in one replace, and Save closes the drawer.
    navigateSpy.mockClear();
    await act(async () => {
      await router.navigate('/api-connections?action=add&provider=openai-compat-0');
    });
    const saveDialog = await screen.findByRole('dialog');
    await waitFor(() => {
      const current = new URL(screen.getByTestId('location-probe').textContent ?? '', 'http://localhost');
      expect(current.searchParams.has('action')).toBe(false);
      expect(current.searchParams.has('provider')).toBe(false);
    });
    expect(navigateSpy).toHaveBeenCalledTimes(2);
    fireEvent.change(within(saveDialog).getByRole('textbox', { name: 'Display name' }), { target: { value: 'Quick Relay' } });
    fireEvent.change(within(saveDialog).getByRole('textbox', { name: 'Endpoint Base URL' }), { target: { value: 'https://quick.example.test/v1' } });
    fireEvent.click(within(saveDialog).getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect(api.writes('/management/providers')).toHaveLength(1);
  } finally { view.unmount(); }
});

it('allows typing any test model without custom models, forwards use_max_completion_tokens, shows inline per-key probe results, and clears stale verdicts on edit', async () => {
  const client = createTestQueryClient();
  client.setQueryData(['management-plugins'], { plugins: [] });
  const api = installOmcApi({ providers: [PROVIDER] });
  api.on('POST', '/management/providers/probe', (req) => {
    const body = req.body as Record<string, unknown>;
    if (body.api_key === 'fixture-key-two') {
      return {
        ok: false,
        status_code: 200,
        model: String(body.model ?? ''),
        latency_ms: 85,
        error: 'upstream answered 200: Insufficient balance',
      };
    }
    return {
      ok: true,
      status_code: 200,
      model: String(body.model ?? ''),
      latency_ms: 42,
    };
  });
  api.on('PUT', '/management/providers/openai-compat-0', () => ({ status: 'ok', id: 'openai-compat-0' }));
  vi.mocked(toast.error).mockClear();

  const view = renderWithOmc(<Editor />, { client });
  try {
    fireEvent.click(screen.getByRole('button', { name: 'Edit fixture' }));
    const testModel = await screen.findByRole('combobox', { name: 'Test model' }) as HTMLInputElement;

    // Default test uses first configured model (model-one, which has use_max_completion_tokens: true).
    fireEvent.click(screen.getByRole('button', { name: 'Test all' }));
    await waitFor(() => expect(screen.getByTestId('key-probe-result-0')).toBeTruthy());
    await waitFor(() => expect(screen.getByTestId('key-probe-result-1')).toBeTruthy());

    const probeRequests = api.writes('/management/providers/probe').map((entry) => entry.body as Record<string, unknown>);
    expect(probeRequests).toHaveLength(2);
    expect(probeRequests[0].model).toBe('model-one');
    expect(probeRequests[0].use_max_completion_tokens).toBe(true);

    expect(screen.getByTestId('key-probe-result-0').getAttribute('data-status')).toBe('ok');
    expect(screen.getByTestId('key-probe-result-0').textContent).toContain('Passed');
    expect(screen.getByTestId('key-probe-result-0').textContent).toContain('model-one');
    expect(screen.getByTestId('key-probe-result-0').textContent).toContain('42 ms');

    expect(screen.getByTestId('key-probe-result-1').getAttribute('data-status')).toBe('error');
    expect(screen.getByTestId('key-probe-result-1').textContent).toContain('Failed');
    expect(screen.getByTestId('key-probe-result-1').textContent).toContain('HTTP 200');
    expect(screen.getByTestId('key-probe-result-1').textContent).toContain('Insufficient balance');

    expect(toast.error).toHaveBeenCalledWith('1 passed, 1 failed', {
      detail: 'upstream answered 200: Insufficient balance',
      isPersistent: true,
    });

    // Editing the test model clears stale inline probe verdicts and lets an arbitrary model ID be probed and saved.
    fireEvent.change(testModel, { target: { value: 'custom-probe-only-model' } });
    expect(screen.getByRole('button', { name: 'Clear test model' })).toBeTruthy();
    await waitFor(() => expect(screen.queryByTestId('key-probe-result-0')).toBeNull());
    expect(screen.queryByTestId('key-probe-result-1')).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(api.writes('/management/providers/openai-compat-0')).toHaveLength(1));
    expect((api.writes('/management/providers/openai-compat-0')[0].body as Record<string, unknown>).test_model).toBe('custom-probe-only-model');
  } finally { view.unmount(); }
});

it('skips queued keys edited while a multi-key probe batch is in flight', async () => {
  const fiveKeyProvider: ProviderItem = {
    ...PROVIDER,
    key_entries: [
      { index: 0, api_key: 'sk-batch-1', weight: 1 },
      { index: 1, api_key: 'sk-batch-2', weight: 1 },
      { index: 2, api_key: 'sk-batch-3', weight: 1 },
      { index: 3, api_key: 'sk-batch-4', weight: 1 },
      { index: 4, api_key: 'sk-batch-5-old', weight: 1 },
    ],
  };
  const client = createTestQueryClient();
  client.setQueryData(['management-plugins'], { plugins: [] });
  const api = installOmcApi({ providers: [fiveKeyProvider] });
  const releases: Array<() => void> = [];
  api.on('POST', '/management/providers/probe', (req) => new Promise<Response>((resolve) => {
    const body = req.body as Record<string, unknown>;
    releases.push(() => resolve(json({ ok: true, status_code: 200, model: String(body.model ?? ''), latency_ms: 15 })));
  }));

  function BatchHarness() {
    const t = useT();
    const icons = useApiConnectionIconOverrides();
    const editor = useApiConnectionManagement({ ...icons, t, toast, settleApiConnectionRow: () => {} });
    return <>
      <button onClick={() => editor.handleOpenEdit(fiveKeyProvider)}>Open 5 keys</button>
      <button onClick={() => { void editor.handleTestAllKeys(); }}>Run batch</button>
      <button onClick={() => {
        editor.setFormKeys((prev) => prev.map((item, idx) => (idx === 4 ? { ...item, apiKey: 'sk-batch-5-new' } : item)));
      }}>Edit key 5</button>
      <output data-testid="probe-result-keys">{Object.keys(editor.keyProbeResults).sort().join(',')}</output>
    </>;
  }

  const view = renderWithOmc(<BatchHarness />, { client });
  try {
    vi.mocked(toast.success).mockClear();
    fireEvent.click(screen.getByRole('button', { name: 'Open 5 keys' }));
    fireEvent.click(screen.getByRole('button', { name: 'Run batch' }));
    // Concurrency is capped at 4, so key 5 is still queued.
    await waitFor(() => expect(releases).toHaveLength(4));

    fireEvent.click(screen.getByRole('button', { name: 'Edit key 5' }));
    for (const release of releases) release();

    await waitFor(() => expect(screen.getByTestId('probe-result-keys').textContent).toBe('key-edit-0,key-edit-1,key-edit-2,key-edit-3'));
    const probedKeys = api.writes('/management/providers/probe').map((entry) => (entry.body as Record<string, unknown>).api_key);
    expect(probedKeys).toEqual(['sk-batch-1', 'sk-batch-2', 'sk-batch-3', 'sk-batch-4']);
    expect(toast.success).toHaveBeenCalledWith('4 keys passed');
  } finally { view.unmount(); }
});

it('probes a typed test model on a native connection with no custom models configured', async () => {
  const nativeClaude: ProviderItem = {
    id: 'claude-0',
    family: 'claude',
    name: 'Anthropic',
    protocol: 'Anthropic Messages',
    base_url: 'https://api.anthropic.com',
    disabled: false,
    key_configured: true,
    key_entries: [{ index: 0, api_key: 'sk-ant-fixture-1' }],
    model_entries: [],
  };
  const client = createTestQueryClient();
  client.setQueryData(['management-plugins'], { plugins: [] });
  const api = installOmcApi({ providers: [nativeClaude] });
  api.on('POST', '/management/providers/probe', (req) => ({
    ok: true,
    status_code: 200,
    model: String((req.body as Record<string, unknown>).model ?? ''),
    latency_ms: 31,
  }));

  const view = renderWithOmc(<Editor provider={nativeClaude} />, { client });
  try {
    fireEvent.click(screen.getByRole('button', { name: 'Edit fixture' }));
    const testModel = await screen.findByRole('combobox', { name: 'Test model' });
    fireEvent.change(testModel, { target: { value: 'claude-sonnet-4-5' } });
    fireEvent.click(screen.getByRole('button', { name: 'Test' }));
    await waitFor(() => expect(screen.getByTestId('key-probe-result-0')).toBeTruthy());
    expect((api.writes('/management/providers/probe')[0].body as Record<string, unknown>).model).toBe('claude-sonnet-4-5');
    expect(screen.getByTestId('key-probe-result-0').textContent).toContain('claude-sonnet-4-5');
  } finally { view.unmount(); }
});

it('sends explicit false when disabling stored use_max_completion_tokens, guards overlapping probes, and drops delayed responses after model edits', async () => {
  const client = createTestQueryClient();
  client.setQueryData(['management-plugins'], { plugins: [] });
  const api = installOmcApi({ providers: [PROVIDER] });
  const pending: Array<(payload: Record<string, unknown>) => void> = [];
  api.on('POST', '/management/providers/probe', () => new Promise<Response>((resolve) => {
    pending.push((payload) => resolve(json(payload)));
  }));

  function ProbeGuardHarness() {
    const t = useT();
    const icons = useApiConnectionIconOverrides();
    const editor = useApiConnectionManagement({ ...icons, t, toast, settleApiConnectionRow: () => {} });
    return <>
      <button onClick={() => editor.handleOpenEdit(PROVIDER)}>Open</button>
      <button onClick={() => {
        editor.setFormModels((prev) => prev.map((m) => ({
          ...m,
          options: { ...m.options, useMaxCompletionTokens: false },
        })));
      }}>Disable max_completion_tokens</button>
      <button onClick={() => { if (editor.formKeys[0]) void editor.handleTestKey(editor.formKeys[0], 0); }}>Test key 1</button>
      <button onClick={() => { void editor.handleTestAllKeys(); }}>Test all</button>
      <button onClick={() => editor.setFormTestModel('edited-model')}>Change model</button>
      <output data-testid="probe-k0-status">{editor.keyProbeResults['key-edit-0']?.status ?? 'none'}</output>
      <output data-testid="probe-k0-error">{editor.keyProbeResults['key-edit-0']?.error ?? ''}</output>
    </>;
  }

  const view = renderWithOmc(<ProbeGuardHarness />, { client });
  try {
    fireEvent.click(screen.getByRole('button', { name: 'Open' }));
    // Disabling stored use_max_completion_tokens=true must send explicit false so the server
    // does not silently restore the saved true value.
    fireEvent.click(screen.getByRole('button', { name: 'Disable max_completion_tokens' }));
    vi.mocked(toast.success).mockClear();
    vi.mocked(toast.error).mockClear();

    fireEvent.click(screen.getByRole('button', { name: 'Test key 1' }));
    await waitFor(() => expect(pending).toHaveLength(1));
    expect((api.writes('/management/providers/probe')[0].body as Record<string, unknown>).use_max_completion_tokens).toBe(false);

    // Start Test all before the older single-key probe settles.
    fireEvent.click(screen.getByRole('button', { name: 'Test all' }));
    await waitFor(() => expect(pending).toHaveLength(3));

    // Newer batch probe fails for key 1 and succeeds for key 2.
    pending[1]({ ok: false, status_code: 200, model: 'model-one', latency_ms: 20, error: 'Insufficient balance' });
    pending[2]({ ok: true, status_code: 200, model: 'model-one', latency_ms: 18 });
    await waitFor(() => expect(screen.getByTestId('probe-k0-status').textContent).toBe('error'));

    // Older single probe resolves ok afterwards — must NOT overwrite the newer failure or fire a success toast.
    pending[0]({ ok: true, status_code: 200, model: 'model-one', latency_ms: 15 });
    await act(async () => { await Promise.resolve(); });
    expect(screen.getByTestId('probe-k0-status').textContent).toBe('error');
    expect(screen.getByTestId('probe-k0-error').textContent).toContain('Insufficient balance');
    expect(toast.success).not.toHaveBeenCalled();

    // Delayed response invalidated by editing the test model must produce neither result nor toast.
    vi.mocked(toast.success).mockClear();
    vi.mocked(toast.error).mockClear();
    fireEvent.click(screen.getByRole('button', { name: 'Test key 1' }));
    await waitFor(() => expect(pending).toHaveLength(4));
    fireEvent.click(screen.getByRole('button', { name: 'Change model' }));
    pending[3]({ ok: true, status_code: 200, model: 'model-one', latency_ms: 12 });
    await act(async () => { await Promise.resolve(); });
    expect(screen.getByTestId('probe-k0-status').textContent).toBe('none');
    expect(toast.success).not.toHaveBeenCalled();
    expect(toast.error).not.toHaveBeenCalled();
  } finally { view.unmount(); }
});
