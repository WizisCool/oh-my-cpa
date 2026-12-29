import React from 'react';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { parseDocument } from 'yaml';
import { useConfigDraft } from '../src/features/config/components/useConfigDraft';
import { ConfigGroupPanel } from '../src/features/config/components/ConfigGroupPanel';
import { ConfigChangesButton } from '../src/features/config/components/ConfigChangesButton';
import { ConfigFieldRow } from '../src/features/config/components/ConfigFieldRow';
import type { ConfigFieldActions } from '../src/features/config/components/ConfigFieldControl';
import { ConfigDirtyBar } from '../src/features/config/components/ConfigDirtyBar';
import { ConfigSaveDialog } from '../src/features/config/components/ConfigSaveDialog';
import { ConfigOutline } from '../src/features/config/components/ConfigOutline';
import { CONFIG_GROUPS, type ConfigFieldDefinition } from '../src/shared/types/configSchema';
import { getGoogleUltraPreset } from '../src/features/config/components/googleUltraPresets';
import { I18nProvider } from '../src/shared/i18n';
import { ApiError, api } from '../src/shared/api/client';
import type { ConfigScalarsResponse } from '../src/shared/types/configManagement';
import { createTestQueryClient, renderWithOmc } from './support/render';

const TEST_SCALARS_STUB: Pick<ConfigScalarsResponse, 'scalars' | 'supported_keys'> = {
  scalars: {
    proxy_url: '',
    ws_auth: false,
    force_model_prefix: false,
    debug: false,
    request_log: false,
    logging_to_file: false,
    logs_max_total_size_mb: 0,
    error_logs_max_files: 0,
    routing_strategy: 'round-robin',
    request_retry: 0,
    max_retry_interval: 0,
    max_retry_credentials: 0,
    usage_statistics_enabled: false,
  },
  supported_keys: [],
};

beforeEach(() => {
  window.localStorage.setItem('omc-lang', 'en');
});

it('inherits field direction by default and applies explicit direction to controls, not labels', () => {
  const actions = { update: vi.fn(), revert: vi.fn() } as unknown as ConfigFieldActions;
  const field: ConfigFieldDefinition = {
    id: 'direction-test', sectionId: 'network', labelKey: 'cfg.sec_network', yamlPath: ['test'], type: 'string',
  };
  const row = (field: ConfigFieldDefinition, dir: 'ltr' | 'rtl') => (
    <I18nProvider><div dir={dir}><ConfigFieldRow field={field} value="value" storedValue="value" isChanged={false} query="" actions={actions} /></div></I18nProvider>
  );
  const { container, rerender } = render(row(field, 'rtl'));
  let input = container.querySelector('input')!;
  expect(input.closest('[dir]')?.getAttribute('dir')).toBe('rtl');

  rerender(row({ ...field, dir: 'ltr' }, 'rtl'));
  input = container.querySelector('input')!;
  expect(input.getAttribute('dir')).toBe('ltr');
  expect(input.closest('[dir]')?.getAttribute('dir')).toBe('ltr');
  expect(container.querySelector('label')?.closest('[dir]')?.getAttribute('dir')).toBe('rtl');

  rerender(row({ ...field, dir: 'rtl' }, 'ltr'));
  expect(container.querySelector('input')?.getAttribute('dir')).toBe('rtl');
  expect(container.querySelector('input')?.closest('[dir]')?.getAttribute('dir')).toBe('rtl');
  rerender(row({ ...field, dir: null }, 'ltr'));
  expect(container.querySelector('input')?.getAttribute('dir')).toBeNull();
  expect(container.querySelector('input')?.closest('[dir]')?.getAttribute('dir')).toBe('ltr');
});

function ConfigPayloadDraft() {
  const draft = useConfigDraft();
  const group = CONFIG_GROUPS.find(group => group.variant === 'payload-builder')!;
  return <>
    <ConfigGroupPanel group={group} draft={draft} onManageApiKeys={() => undefined} />
    <output data-testid="payload-draft">{draft.rawYaml}</output>
    <ConfigSaveDialog review={draft.saveReview} onCancel={draft.cancelSaveReview} />
    <ConfigDirtyBar
      isDirty={draft.isDirty}
      isSaving={draft.saveMutation.isPending}
      payloadIssuesCount={draft.blockingPayloadIssuesCount}
      onSave={draft.requestSaveConfirmation}
      onDiscard={draft.handleDiscardChanges}
    />
  </>;
}

it('adding a raw rule updates the actual configuration draft and exposes its save action', async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(['management-config'], { scalars: {}, revision: 'fixture-r1', safe_yaml: 'requests: {}\n' });
  try {
    const { container } = render(<React.StrictMode><I18nProvider><QueryClientProvider client={client}><ConfigPayloadDraft /></QueryClientProvider></I18nProvider></React.StrictMode>);
    await waitFor(() => expect(screen.getByTestId('payload-draft').textContent).toBe('requests: {}\n'));
    const header = screen.getByRole('button', { name: /^Override raw rules/ });
    fireEvent.click(header);
    const panel = header.closest('[data-slot="accordion-item"]')!;
    fireEvent.click(panel.querySelector('[data-slot="accordion-panel"] button')!);
    await waitFor(() => expect(screen.getByTestId('payload-draft').textContent).toContain('override-raw'));
    expect(container.querySelectorAll('.payload-rule-card')).toHaveLength(1);
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Save changes' }).disabled).toBe(false);
  } finally { client.clear(); }
});

function typeComposing(input: HTMLInputElement | HTMLTextAreaElement, value: string, isComposingText: boolean) {
  const proto = input instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
  Object.getOwnPropertyDescriptor(proto, 'value')!.set!.call(input, value);
  const event = new Event('input', { bubbles: true });
  Object.defineProperty(event, 'isComposing', { value: isComposingText });
  fireEvent(input, event);
}

function ConfigProviderMapDraft({ saveRef }: { saveRef: React.MutableRefObject<(() => Promise<unknown>) | null> }) {
  const draft = useConfigDraft();
  saveRef.current = async () => draft.prepareSave()?.confirm();
  return <>
    {CONFIG_GROUPS.filter((group) => group.sectionId === 'antigravity').map((group) => (
      <ConfigGroupPanel key={group.id} group={group} draft={draft} onManageApiKeys={() => undefined} />
    ))}
    <output data-testid="provider-map-draft">{draft.rawYaml}</output>
    <output data-testid="provider-map-errors">{String(draft.hasConfigErrors)}</output>
    <button type="button" data-testid="provider-map-discard" onClick={draft.handleDiscardChanges}>discard</button>
  </>;
}

it('edits sensitive-word replacement rows with interior spaces, IME composition, invalid-save blocking, and discard resync', async () => {
  const patchSpy = vi.spyOn(api, 'patchConfig');
  const saveRef: React.MutableRefObject<(() => Promise<unknown>) | null> = { current: null };
  const client = createTestQueryClient();
  client.setQueryData(['management-config'], { scalars: {}, revision: 'fixture-r1', safe_yaml: 'server:\n  port: 8317\n' });
  const { container } = renderWithOmc(<ConfigProviderMapDraft saveRef={saveRef} />, { client, isStrict: true });
  try {
    await waitFor(() => expect(screen.getByTestId('provider-map-draft').textContent).toBe('server:\n  port: 8317\n'));

    fireEvent.click(screen.getByTestId('string-map-add-antigravitySensitiveWordsReplace'));
    expect(screen.getByTestId('provider-map-draft').textContent).toBe('server:\n  port: 8317\n');

    // Provisional IME composition text stays local across background refreshes until compositionEnd commits it.
    const valInput0 = screen.getByTestId('string-map-value-antigravitySensitiveWordsReplace-0') as HTMLInputElement;
    fireEvent.compositionStart(valInput0);
    typeComposing(valInput0, 'zhong', true);
    expect(screen.getByTestId('provider-map-errors').textContent).toBe('false');
    act(() => {
      client.setQueryData(['management-config'], { scalars: {}, revision: 'fixture-r1b', safe_yaml: 'server:\n  port: 8317\n' });
    });
    expect(valInput0.value).toBe('zhong');
    typeComposing(valInput0, 'First', true);
    fireEvent.compositionEnd(valInput0);

    // Entering a replacement without a target key marks config errors without writing a partial map.
    expect(screen.getByTestId('provider-map-errors').textContent).toBe('true');
    expect(screen.getByTestId('provider-map-draft').textContent).toBe('server:\n  port: 8317\n');
    await act(async () => {
      await saveRef.current?.();
    });
    expect(patchSpy).not.toHaveBeenCalled();

    const keyInput0 = screen.getByTestId('string-map-key-antigravitySensitiveWordsReplace-0') as HTMLInputElement;
    fireEvent.change(keyInput0, { target: { value: 'Claude ' } });
    expect(keyInput0.value).toBe('Claude ');
    expect(screen.getByTestId('provider-map-errors').textContent).toBe('false');
    fireEvent.change(keyInput0, { target: { value: 'Claude Code' } });
    expect(screen.getByTestId('provider-map-draft').textContent).toContain('Claude Code: First');

    // A duplicate target key blocks saving and leaves the previously valid replacement intact in the draft.
    fireEvent.click(screen.getByTestId('string-map-add-antigravitySensitiveWordsReplace'));
    fireEvent.change(screen.getByTestId('string-map-value-antigravitySensitiveWordsReplace-1'), { target: { value: 'Second' } });
    fireEvent.change(screen.getByTestId('string-map-key-antigravitySensitiveWordsReplace-1'), { target: { value: 'Claude Code' } });
    expect(container.querySelector('.string-map-error')?.textContent).toContain('Claude Code');
    expect(screen.getByTestId('provider-map-errors').textContent).toBe('true');
    expect(screen.getByTestId('provider-map-draft').textContent).toContain('Claude Code: First');
    expect(screen.getByTestId('provider-map-draft').textContent).not.toContain('Second');
    await act(async () => {
      await saveRef.current?.();
    });
    expect(patchSpy).not.toHaveBeenCalled();

    // If a refreshed baseline adds a concurrent phrase while an incomplete row is retained,
    // completing the row preserves both the draft entry and the concurrent baseline entry.
    fireEvent.click(screen.getByTestId('provider-map-discard'));
    await waitFor(() => expect(screen.queryByTestId('string-map-key-antigravitySensitiveWordsReplace-0')).toBeNull());
    expect(screen.getByTestId('provider-map-errors').textContent).toBe('false');
    expect(screen.getByTestId('provider-map-draft').textContent).toBe('server:\n  port: 8317\n');

    act(() => {
      client.setQueryData(['management-config'], {
        scalars: {},
        revision: 'fixture-r2',
        safe_yaml: 'server:\n  port: 8317\noauth:\n  providers:\n    antigravity:\n      sensitive-words-replace:\n        a: one\n',
      });
    });
    await waitFor(() => expect((screen.getByTestId('string-map-key-antigravitySensitiveWordsReplace-0') as HTMLInputElement).value).toBe('a'));

    fireEvent.click(screen.getByTestId('string-map-add-antigravitySensitiveWordsReplace'));
    fireEvent.change(screen.getByTestId('string-map-value-antigravitySensitiveWordsReplace-1'), { target: { value: 'two' } });
    expect(screen.getByTestId('provider-map-errors').textContent).toBe('true');

    act(() => {
      client.setQueryData(['management-config'], {
        scalars: {},
        revision: 'fixture-r3',
        safe_yaml: 'server:\n  port: 8317\noauth:\n  providers:\n    antigravity:\n      sensitive-words-replace:\n        a: one\n        concurrent: kept\n',
      });
    });
    await waitFor(() => expect((screen.getByTestId('string-map-key-antigravitySensitiveWordsReplace-2') as HTMLInputElement).value).toBe('concurrent'));

    fireEvent.change(screen.getByTestId('string-map-key-antigravitySensitiveWordsReplace-1'), { target: { value: 'b' } });
    expect(screen.getByTestId('provider-map-errors').textContent).toBe('false');
    expect(screen.getByTestId('provider-map-draft').textContent).toContain('a: one');
    expect(screen.getByTestId('provider-map-draft').textContent).toContain('b: two');
    expect(screen.getByTestId('provider-map-draft').textContent).toContain('concurrent: kept');

    // Also verify an active IME composition on an existing row survives a background value change on that row.
    const existingValInput0 = screen.getByTestId('string-map-value-antigravitySensitiveWordsReplace-0') as HTMLInputElement;
    fireEvent.compositionStart(existingValInput0);
    typeComposing(existingValInput0, 'xin', true);
    act(() => {
      client.setQueryData(['management-config'], {
        scalars: {},
        revision: 'fixture-r4',
        safe_yaml: 'server:\n  port: 8317\noauth:\n  providers:\n    antigravity:\n      sensitive-words-replace:\n        a: updated\n        b: two\n        concurrent: kept\n',
      });
    });
    expect(existingValInput0.value).toBe('xin');
    typeComposing(existingValInput0, 'final', true);
    fireEvent.compositionEnd(existingValInput0);
    expect(screen.getByTestId('provider-map-draft').textContent).toContain('a: final');
  } finally {
    patchSpy.mockRestore();
  }
});

it('edits, reorders, validates, and rebases sensitive-patterns-replace rules', async () => {
  const patchSpy = vi.spyOn(api, 'patchConfig');
  const saveRef: React.MutableRefObject<(() => Promise<unknown>) | null> = { current: null };
  const client = createTestQueryClient();
  client.setQueryData(['management-config'], { scalars: {}, revision: 'fixture-r1', safe_yaml: 'server:\n  port: 8317\n' });
  const { container } = renderWithOmc(<ConfigProviderMapDraft saveRef={saveRef} />, { client, isStrict: true });
  try {
    await waitFor(() => expect(screen.getByTestId('provider-map-draft').textContent).toBe('server:\n  port: 8317\n'));

    fireEvent.click(screen.getByTestId('pattern-rules-add-antigravitySensitivePatternsReplace'));
    expect(screen.getByTestId('provider-map-draft').textContent).toBe('server:\n  port: 8317\n');

    // Entering a replacement without a pattern marks errors and blocks saving without writing partial YAML.
    const rep0 = screen.getByTestId('pattern-rule-replacement-antigravitySensitivePatternsReplace-0') as HTMLInputElement;
    fireEvent.compositionStart(rep0);
    typeComposing(rep0, 'First', true);
    fireEvent.compositionEnd(rep0);
    expect(screen.getByTestId('provider-map-errors').textContent).toBe('true');
    expect(screen.getByTestId('provider-map-draft').textContent).toBe('server:\n  port: 8317\n');
    await act(async () => {
      await saveRef.current?.();
    });
    expect(patchSpy).not.toHaveBeenCalled();

    // Unsupported Go RE2 lookaround also blocks saving.
    const pat0 = screen.getByTestId('pattern-rule-pattern-antigravitySensitivePatternsReplace-0') as HTMLInputElement;
    fireEvent.change(pat0, { target: { value: 'foo(?=bar)' } });
    expect(screen.getByTestId('provider-map-errors').textContent).toBe('true');
    expect(container.querySelector('.pattern-rules-error')?.textContent).toContain('foo(?=bar)');
    await act(async () => {
      await saveRef.current?.();
    });
    expect(patchSpy).not.toHaveBeenCalled();

    // Valid Go RE2 with trailing space and empty deletion replacement commits cleanly.
    fireEvent.change(pat0, { target: { value: '(?i)claude ' } });
    fireEvent.change(rep0, { target: { value: '' } });
    expect(screen.getByTestId('provider-map-errors').textContent).toBe('false');
    expect(screen.getByTestId('provider-map-draft').textContent).toContain('pattern: "(?i)claude "');
    expect(screen.getByTestId('provider-map-draft').textContent).toContain('replacement: ""');

    // Adding a second rule and moving it up swaps the YAML sequence order.
    fireEvent.click(screen.getByTestId('pattern-rules-add-antigravitySensitivePatternsReplace'));
    fireEvent.change(screen.getByTestId('pattern-rule-pattern-antigravitySensitivePatternsReplace-1'), { target: { value: 'second' } });
    fireEvent.change(screen.getByTestId('pattern-rule-replacement-antigravitySensitivePatternsReplace-1'), { target: { value: 'two' } });
    fireEvent.click(screen.getByTestId('pattern-rule-up-antigravitySensitivePatternsReplace-1'));
    const reorderedYaml = screen.getByTestId('provider-map-draft').textContent ?? '';
    expect(reorderedYaml.indexOf('pattern: second')).toBeLessThan(reorderedYaml.indexOf('pattern: "(?i)claude "'));

    // Discard clears draft state, then a concurrent baseline refresh preserves incomplete rows.
    fireEvent.click(screen.getByTestId('provider-map-discard'));
    await waitFor(() => expect(screen.queryByTestId('pattern-rule-pattern-antigravitySensitivePatternsReplace-0')).toBeNull());
    expect(screen.getByTestId('provider-map-errors').textContent).toBe('false');

    act(() => {
      client.setQueryData(['management-config'], {
        scalars: {},
        revision: 'fixture-r2',
        safe_yaml: 'server:\n  port: 8317\noauth:\n  providers:\n    antigravity:\n      sensitive-patterns-replace:\n        - pattern: a\n          replacement: one\n',
      });
    });
    await waitFor(() => expect((screen.getByTestId('pattern-rule-pattern-antigravitySensitivePatternsReplace-0') as HTMLInputElement).value).toBe('a'));

    fireEvent.click(screen.getByTestId('pattern-rules-add-antigravitySensitivePatternsReplace'));
    fireEvent.change(screen.getByTestId('pattern-rule-replacement-antigravitySensitivePatternsReplace-1'), { target: { value: 'two' } });
    expect(screen.getByTestId('provider-map-errors').textContent).toBe('true');

    act(() => {
      client.setQueryData(['management-config'], {
        scalars: {},
        revision: 'fixture-r3',
        safe_yaml: 'server:\n  port: 8317\noauth:\n  providers:\n    antigravity:\n      sensitive-patterns-replace:\n        - pattern: a\n          replacement: one\n        - pattern: concurrent\n          replacement: kept\n',
      });
    });
    await waitFor(() => expect((screen.getByTestId('pattern-rule-pattern-antigravitySensitivePatternsReplace-2') as HTMLInputElement).value).toBe(''));
    expect((screen.getByTestId('pattern-rule-pattern-antigravitySensitivePatternsReplace-1') as HTMLInputElement).value).toBe('concurrent');

    fireEvent.change(screen.getByTestId('pattern-rule-pattern-antigravitySensitivePatternsReplace-2'), { target: { value: 'b' } });
    expect(screen.getByTestId('provider-map-errors').textContent).toBe('false');
    const finalYaml = screen.getByTestId('provider-map-draft').textContent ?? '';
    expect(finalYaml).toContain('pattern: a');
    expect(finalYaml).toContain('pattern: concurrent');
    expect(finalYaml).toContain('pattern: b');

    // Starting IME composition on rule B keeps its target row even if a baseline refresh prepends rule C.
    fireEvent.click(screen.getByTestId('provider-map-discard'));
    await waitFor(() => expect(screen.queryByTestId('pattern-rule-pattern-antigravitySensitivePatternsReplace-2')).toBeNull());
    act(() => {
      client.setQueryData(['management-config'], {
        scalars: {},
        revision: 'fixture-r4',
        safe_yaml: 'server:\n  port: 8317\noauth:\n  providers:\n    antigravity:\n      sensitive-patterns-replace:\n        - pattern: A\n          replacement: repA\n        - pattern: B\n          replacement: repB\n',
      });
    });
    await waitFor(() => expect((screen.getByTestId('pattern-rule-replacement-antigravitySensitivePatternsReplace-1') as HTMLInputElement).value).toBe('repB'));

    const repBInput = screen.getByTestId('pattern-rule-replacement-antigravitySensitivePatternsReplace-1') as HTMLInputElement;
    fireEvent.compositionStart(repBInput);
    typeComposing(repBInput, 'b-comp', true);

    act(() => {
      client.setQueryData(['management-config'], {
        scalars: {},
        revision: 'fixture-r5',
        safe_yaml: 'server:\n  port: 8317\noauth:\n  providers:\n    antigravity:\n      sensitive-patterns-replace:\n        - pattern: C\n          replacement: repC\n        - pattern: A\n          replacement: repA\n        - pattern: B\n          replacement: repB\n',
      });
    });
    await waitFor(() => expect((screen.getByTestId('pattern-rule-pattern-antigravitySensitivePatternsReplace-0') as HTMLInputElement).value).toBe('C'));
    // repBInput moved to index 2 and stayed attached to rule B.
    expect(repBInput.value).toBe('b-comp');
    typeComposing(repBInput, 'repB-final', true);
    fireEvent.compositionEnd(repBInput);

    const afterCompositionYaml = screen.getByTestId('provider-map-draft').textContent ?? '';
    expect(afterCompositionYaml).toContain('pattern: A\n          replacement: repA');
    expect(afterCompositionYaml).toContain('pattern: B\n          replacement: repB-final');
  } finally {
    patchSpy.mockRestore();
  }
});

describe('ConfigOutline', () => {
  it('stays mounted for single-group sections so switching sections preserves the rail, and hides when empty', () => {
    const { container, rerender } = renderWithOmc(
      <ConfigOutline entries={[{ id: 'grp_streaming_transport', label: 'Streaming Transport', count: 4, isDirty: false }]} />,
    );
    expect(container.querySelector('.config-outline')).not.toBeNull();
    expect(screen.getByRole('button', { name: /Streaming Transport/ })).toBeTruthy();

    rerender(
      <ConfigOutline entries={[]} />,
    );
    expect(container.querySelector('.config-outline')).toBeNull();
  });
});

function ConfigServiceDraft({
  searchQuery = '',
  groupIds = ['grp_service', 'grp_kv_store'],
}: {
  searchQuery?: string;
  groupIds?: string[];
}) {
  const draft = useConfigDraft();
  return (
    <div>
      <output data-testid="service-draft">{draft.rawYaml}</output>
      <output data-testid="service-dirty">{String(draft.isDirty)}</output>
      <output data-testid="service-errors">{String(draft.hasConfigErrors)}</output>
      {CONFIG_GROUPS.filter((group) => groupIds.includes(group.id)).map((group) => (
        <ConfigGroupPanel key={group.id} group={group} draft={draft} query={searchQuery} onManageApiKeys={() => undefined} />
      ))}
      <ConfigSaveDialog review={draft.saveReview} onCancel={draft.cancelSaveReview} />
      <ConfigDirtyBar
        isDirty={draft.isDirty}
        isSaving={draft.saveMutation.isPending}
        yamlError={draft.hasYamlErrors}
        payloadIssuesCount={draft.blockingPayloadIssuesCount}
        validationError={draft.firstFieldErrorMessage}
        showErrorFeedback={draft.showErrorFeedback}
        onSave={draft.requestSaveConfirmation}
        onDiscard={draft.handleDiscardChanges}
      />
    </div>
  );
}

async function confirmConfigSave() {
  const review = await screen.findByRole('dialog');
  fireEvent.click(within(review).getByRole('button', { name: 'Save' }));
}

it('reports YAML alias expansion errors without saving or discarding the visual draft', async () => {
  const client = createTestQueryClient();
  const patch = vi.spyOn(api, 'patchConfig');
  client.setQueryData(['management-config'], {
    ...TEST_SCALARS_STUB,
    revision: 'rev-1',
    safe_yaml: 'server:\n  port: 8317\nregion: &region east\nregions:\n' + '  - *region\n'.repeat(101),
  });
  renderWithOmc(<ConfigServiceDraft />, { client });
  fireEvent.change(await screen.findByLabelText('Port'), { target: { value: '8318' } });
  fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));

  expect(await screen.findByText(/cannot resolve YAML aliases/i)).toBeTruthy();
  expect(screen.queryByRole('dialog')).toBeNull();
  expect(screen.getByTestId('service-draft').textContent).toContain('port: 8318');
  expect(patch).not.toHaveBeenCalled();
});

describe('ServerIdField configuration workflow', () => {
  it('validates nonzero hyphenated UUIDs before sending, supports regenerate and cancel, and renders CPA readback after save', async () => {
    const initialUUID = '11111111-1111-4111-8111-111111111111';
    const submittedUpper = '20FB88E4-73AB-44DB-B5B5-4E7120BA3368';
    const savedLower = '20fb88e4-73ab-44db-b5b5-4e7120ba3368';
    const initialYaml = `server:\n  server-id: ${initialUUID}\n  port: 8317\n`;

    const patchSpy = vi.spyOn(api, 'patchConfig').mockResolvedValue({
      status: 'ok',
      revision: 'rev-2',
      safe_yaml: `server:\n  server-id: ${savedLower}\n  port: 8317\n`,
    });
    const client = createTestQueryClient();
    client.setQueryData(['management-config'], {
      ...TEST_SCALARS_STUB,
      revision: 'rev-1',
      safe_yaml: initialYaml,
      stored_layout: 'v8',
    });

    try {
      renderWithOmc(<ConfigServiceDraft />, { client, isStrict: true });
      await waitFor(() => expect(screen.getByTestId('cfg-server-id-value').textContent).toBe(initialUUID));
      expect(screen.getByTestId('service-dirty').textContent).toBe('false');

      // Enter edit mode; invalid UUID and nil UUID show inline errors and block save.
      fireEvent.click(screen.getByTestId('cfg-server-id-edit'));
      const input = screen.getByTestId('cfg-server-id-input') as HTMLInputElement;
      expect(input.value).toBe(initialUUID);

      fireEvent.change(input, { target: { value: '00000000-0000-0000-0000-000000000000' } });
      expect(screen.getByRole('alert').textContent).toContain('36-character non-zero hyphenated UUID');
      expect(input.getAttribute('aria-invalid')).toBe('true');
      expect(screen.getByTestId('service-errors').textContent).toBe('true');
      fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
      expect(patchSpy).not.toHaveBeenCalled();

      // Clearing an existing server-id is also rejected so an empty/deleted write cannot reach CPA.
      fireEvent.change(input, { target: { value: '' } });
      expect(screen.getByRole('alert').textContent).toContain('Enter a non-zero hyphenated UUID');
      fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
      expect(patchSpy).not.toHaveBeenCalled();

      // Cancel via Escape restores the baseline, clears dirty/error state, and returns focus to the Edit button.
      fireEvent.keyDown(input, { key: 'Escape' });
      await waitFor(() => expect(screen.getByTestId('cfg-server-id-value').textContent).toBe(initialUUID));
      expect(document.activeElement).toBe(screen.getByTestId('cfg-server-id-edit'));
      expect(screen.getByTestId('service-dirty').textContent).toBe('false');
      expect(screen.getByTestId('service-errors').textContent).toBe('false');

      // Regenerate stages a new valid UUIDv4 without sending until saved, and Discard reverts cleanly.
      fireEvent.click(screen.getByTestId('cfg-server-id-regenerate'));
      const regenerated = screen.getByTestId('cfg-server-id-value').textContent ?? '';
      expect(regenerated).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
      expect(regenerated).not.toBe(initialUUID);
      expect(patchSpy).not.toHaveBeenCalled();
      expect(screen.getByTestId('service-dirty').textContent).toBe('true');

      fireEvent.click(screen.getByRole('button', { name: 'Discard changes' }));
      await waitFor(() => expect(screen.getByTestId('cfg-server-id-value').textContent).toBe(initialUUID));

      // Saving an uppercase UUID displays CPA's lowercased readback rather than echoing the submitted input.
      fireEvent.click(screen.getByTestId('cfg-server-id-edit'));
      fireEvent.change(screen.getByTestId('cfg-server-id-input'), { target: { value: submittedUpper } });
      expect(screen.getByTestId('service-errors').textContent).toBe('false');

      fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
      await confirmConfigSave();

      await waitFor(() => expect(patchSpy).toHaveBeenCalledTimes(1));
      expect(patchSpy).toHaveBeenCalledWith(
        [{ path: ['server', 'server-id'], value: submittedUpper }],
        'rev-1',
      );
      await waitFor(() => expect(screen.getByTestId('cfg-server-id-value').textContent).toBe(savedLower));
      expect(screen.getByTestId('service-dirty').textContent).toBe('false');
    } finally {
      patchSpy.mockRestore();
    }
  });

  it('reconciles Cancel rollback when baseline changes during invalid input while preserving pre-edit unsaved changes', async () => {
    const idA = '11111111-1111-4111-8111-111111111111';
    const idB = '22222222-2222-4222-8222-222222222222';
    const idD = '44444444-4444-4444-8444-444444444444';

    const client = createTestQueryClient();
    client.setQueryData(['management-config'], {
      ...TEST_SCALARS_STUB,
      revision: 'rev-1',
      safe_yaml: `server:\n  server-id: ${idA}\n  port: 8317\n`,
      stored_layout: 'v8',
    });

    renderWithOmc(<ConfigServiceDraft />, { client, isStrict: true });
    await waitFor(() => expect(screen.getByTestId('cfg-server-id-value').textContent).toBe(idA));

    // Scenario 1: invalid input -> baseline advances A -> B -> Cancel must retain B and clear dirty state.
    fireEvent.click(screen.getByTestId('cfg-server-id-edit'));
    fireEvent.change(screen.getByTestId('cfg-server-id-input'), { target: { value: 'not-a-uuid' } });
    expect(screen.getByTestId('service-errors').textContent).toBe('true');

    act(() => {
      client.setQueryData(['management-config'], {
        ...TEST_SCALARS_STUB,
        revision: 'rev-2',
        safe_yaml: `server:\n  server-id: ${idB}\n  port: 8317\n`,
        stored_layout: 'v8',
      });
    });

    fireEvent.click(screen.getByTestId('cfg-server-id-cancel'));
    await waitFor(() => expect(screen.getByTestId('cfg-server-id-value').textContent).toBe(idB));
    expect(screen.getByTestId('service-dirty').textContent).toBe('false');
    expect(screen.getByTestId('service-errors').textContent).toBe('false');
    expect(screen.getByTestId('service-draft').textContent).toContain(`server-id: ${idB}`);

    // Scenario 2: pre-edit unsaved local edit (via Regenerate) -> enter edit & type invalid -> baseline advances B -> D -> Cancel preserves staged local value.
    fireEvent.click(screen.getByTestId('cfg-server-id-regenerate'));
    const stagedLocal = screen.getByTestId('cfg-server-id-value').textContent ?? '';
    expect(stagedLocal).not.toBe(idB);
    expect(screen.getByTestId('service-dirty').textContent).toBe('true');

    fireEvent.click(screen.getByTestId('cfg-server-id-edit'));
    fireEvent.change(screen.getByTestId('cfg-server-id-input'), { target: { value: 'still-bad' } });

    act(() => {
      client.setQueryData(['management-config'], {
        ...TEST_SCALARS_STUB,
        revision: 'rev-3',
        safe_yaml: `server:\n  server-id: ${idD}\n  port: 8317\n`,
        stored_layout: 'v8',
      });
    });

    fireEvent.click(screen.getByTestId('cfg-server-id-cancel'));
    await waitFor(() => expect(screen.getByTestId('cfg-server-id-value').textContent).toBe(stagedLocal));
    expect(screen.getByTestId('service-dirty').textContent).toBe('true');
    expect(screen.getByTestId('service-errors').textContent).toBe('false');
  });

  it('reconciles Cancel rollback to the newly committed ID when the user keeps editing during an in-flight save', async () => {
    const idA = '11111111-1111-4111-8111-111111111111';
    const idB = '22222222-2222-4222-8222-222222222222';
    const idC = '33333333-3333-4333-8333-333333333333';

    let resolveSave!: (value: { status: string; revision: string; safe_yaml: string }) => void;
    const patchSpy = vi.spyOn(api, 'patchConfig').mockImplementation(
      () => new Promise((resolve) => {
        resolveSave = resolve;
      }),
    );
    const client = createTestQueryClient();
    client.setQueryData(['management-config'], {
      ...TEST_SCALARS_STUB,
      revision: 'rev-1',
      safe_yaml: `server:\n  server-id: ${idA}\n  port: 8317\n`,
      stored_layout: 'v8',
    });

    try {
      renderWithOmc(<ConfigServiceDraft />, { client, isStrict: true });
      await waitFor(() => expect(screen.getByTestId('cfg-server-id-value').textContent).toBe(idA));

      // Edit A -> B and start saving while keeping edit mode open.
      fireEvent.click(screen.getByTestId('cfg-server-id-edit'));
      fireEvent.change(screen.getByTestId('cfg-server-id-input'), { target: { value: idB } });
      fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
      await confirmConfigSave();
      await waitFor(() => expect(patchSpy).toHaveBeenCalledTimes(1));

      // While the save of B is in flight, continue editing to C.
      fireEvent.change(screen.getByTestId('cfg-server-id-input'), { target: { value: idC } });

      // Save of B completes; draft keeps C, while rollback advances from pre-save A to committed B.
      await act(async () => {
        resolveSave({
          status: 'ok',
          revision: 'rev-2',
          safe_yaml: `server:\n  server-id: ${idB}\n  port: 8317\n`,
        });
      });

      // Cancelling must revert to committed B (clean) rather than stale pre-save A.
      fireEvent.click(screen.getByTestId('cfg-server-id-cancel'));
      await waitFor(() => expect(screen.getByTestId('cfg-server-id-value').textContent).toBe(idB));
      expect(screen.getByTestId('service-dirty').textContent).toBe('false');
      expect(screen.getByTestId('service-draft').textContent).toContain(`server-id: ${idB}`);
    } finally {
      patchSpy.mockRestore();
    }
  });
});

describe('thoughtSignatureTTL configuration workflow', () => {
  it('validates whole-second Go durations before saving, trims on blur, saves cleanly, and clears back to default', async () => {
    const initialYaml = 'server:\n  port: 8317\n';
    const savedWithTtlYaml = 'server:\n  port: 8317\n  kv-store:\n    thought-signature-ttl: 48h\n';
    const getScalarsSpy = vi.spyOn(api, 'getConfigScalars')
      .mockResolvedValueOnce({
        ...TEST_SCALARS_STUB,
        revision: 'rev-2',
        safe_yaml: savedWithTtlYaml,
        stored_layout: 'v8',
      })
      .mockResolvedValue({
        ...TEST_SCALARS_STUB,
        revision: 'rev-3',
        safe_yaml: initialYaml,
        stored_layout: 'v8',
      });
    const patchSpy = vi.spyOn(api, 'patchConfig')
      .mockResolvedValueOnce({
        status: 'ok',
        revision: 'rev-2',
        safe_yaml: savedWithTtlYaml,
      })
      .mockResolvedValueOnce({
        status: 'ok',
        revision: 'rev-3',
        safe_yaml: initialYaml,
      });

    const client = createTestQueryClient();
    client.setQueryData(['management-config'], {
      ...TEST_SCALARS_STUB,
      revision: 'rev-1',
      safe_yaml: initialYaml,
      stored_layout: 'v8',
    });

    try {
      renderWithOmc(<ConfigServiceDraft />, { client, isStrict: true });
      const ttlInput = await screen.findByLabelText('Thought signature TTL') as HTMLInputElement;
      expect(ttlInput.placeholder).toBe('168h');
      expect(ttlInput.value).toBe('');
      expect(screen.getByTestId('service-dirty').textContent).toBe('false');
      expect(screen.getByTestId('service-errors').textContent).toBe('false');

      // Sub-1s, zero, and sub-second durations show inline alerts and block save without hitting CPA.
      fireEvent.change(ttlInput, { target: { value: '0s' } });
      expect(screen.getByRole('alert').textContent).toBe('Thought signature TTL must be at least 1s');
      expect(ttlInput.getAttribute('aria-invalid')).toBe('true');
      expect(screen.getByTestId('service-dirty').textContent).toBe('true');
      expect(screen.getByTestId('service-errors').textContent).toBe('true');
      fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
      expect(patchSpy).not.toHaveBeenCalled();

      fireEvent.change(ttlInput, { target: { value: '1500ms' } });
      expect(screen.getByRole('alert').textContent).toBe('Thought signature TTL must use whole-second precision');
      fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
      expect(patchSpy).not.toHaveBeenCalled();

      fireEvent.change(ttlInput, { target: { value: '7d' } });
      expect(screen.getByRole('alert').textContent).toContain('valid Go duration');
      fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
      expect(patchSpy).not.toHaveBeenCalled();

      // Discarding reverts to clean baseline and clears error feedback.
      fireEvent.click(screen.getByRole('button', { name: 'Discard changes' }));
      await waitFor(() => expect(ttlInput.value).toBe(''));
      expect(screen.getByTestId('service-dirty').textContent).toBe('false');
      expect(screen.getByTestId('service-errors').textContent).toBe('false');
      expect(screen.queryByRole('alert')).toBeNull();

      // Valid duration with surrounding whitespace trims on blur and saves cleanly.
      fireEvent.change(ttlInput, { target: { value: ' 48h ' } });
      fireEvent.blur(ttlInput);
      expect(ttlInput.value).toBe('48h');
      expect(screen.getByTestId('service-errors').textContent).toBe('false');

      fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
      await confirmConfigSave();

      await waitFor(() => expect(patchSpy).toHaveBeenCalledTimes(1));
      expect(patchSpy).toHaveBeenNthCalledWith(
        1,
        [{ path: ['server', 'kv-store'], value: { 'thought-signature-ttl': '48h' } }],
        'rev-1',
      );
      await waitFor(() => expect(screen.getByTestId('service-dirty').textContent).toBe('false'));
      expect(ttlInput.value).toBe('48h');

      // Clearing a configured TTL emits a removal patch so CPA falls back to its 168h default.
      fireEvent.change(ttlInput, { target: { value: '' } });
      fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
      await confirmConfigSave();

      await waitFor(() => expect(patchSpy).toHaveBeenCalledTimes(2));
      expect(patchSpy).toHaveBeenNthCalledWith(
        2,
        [{ path: ['server', 'kv-store', 'thought-signature-ttl'], remove: true }],
        'rev-2',
      );
      await waitFor(() => expect(screen.getByTestId('service-dirty').textContent).toBe('false'));
      expect(ttlInput.value).toBe('');
    } finally {
      getScalarsSpy.mockRestore();
      patchSpy.mockRestore();
      client.clear();
    }
  });
});

describe('Local KV sync mode, sync interval, and TTL refresh threshold workflows', () => {
  it('validates CPA rules, flags periodic crash risk, saves explicit zero/fractional values, and removes cleared keys cleanly', async () => {
    const initialYaml = 'server:\n  port: 8317\n  kv-store:\n    thought-signature-ttl: 48h\n';
    const savedPeriodicYaml =
      'server:\n  port: 8317\n  kv-store:\n    thought-signature-ttl: 48h\n    sync-mode: periodic\n    sync-interval: 100ms\n    ttl-refresh-threshold: 0.5\n';
    const savedZeroThresholdYaml =
      'server:\n  port: 8317\n  kv-store:\n    thought-signature-ttl: 48h\n    sync-mode: batch\n    sync-interval: 100ms\n    ttl-refresh-threshold: 0\n';

    const getScalarsSpy = vi.spyOn(api, 'getConfigScalars')
      .mockResolvedValueOnce({
        ...TEST_SCALARS_STUB,
        revision: 'rev-2',
        safe_yaml: savedPeriodicYaml,
        stored_layout: 'v8',
      })
      .mockResolvedValueOnce({
        ...TEST_SCALARS_STUB,
        revision: 'rev-3',
        safe_yaml: savedZeroThresholdYaml,
        stored_layout: 'v8',
      })
      .mockResolvedValue({
        ...TEST_SCALARS_STUB,
        revision: 'rev-4',
        safe_yaml: initialYaml,
        stored_layout: 'v8',
      });
    const patchSpy = vi.spyOn(api, 'patchConfig')
      .mockResolvedValueOnce({
        status: 'ok',
        revision: 'rev-2',
        safe_yaml: savedPeriodicYaml,
      })
      .mockResolvedValueOnce({
        status: 'ok',
        revision: 'rev-3',
        safe_yaml: savedZeroThresholdYaml,
      })
      .mockResolvedValueOnce({
        status: 'ok',
        revision: 'rev-4',
        safe_yaml: initialYaml,
      });

    const client = createTestQueryClient();
    client.setQueryData(['management-config'], {
      ...TEST_SCALARS_STUB,
      revision: 'rev-1',
      safe_yaml: initialYaml,
      stored_layout: 'v8',
    });

    try {
      renderWithOmc(<ConfigServiceDraft />, { client, isStrict: true });
      const syncModeTrigger = await screen.findByRole('combobox', { name: 'Local KV sync mode' });
      const syncIntervalInput = screen.getByLabelText('Local KV sync interval') as HTMLInputElement;
      const thresholdInput = screen.getByLabelText('TTL refresh threshold') as HTMLInputElement;

      // Unset options reflect CPA defaults cleanly without marking the form dirty or injecting defaults.
      expect(syncModeTrigger.textContent).toContain('CPA default (sync)');
      expect(syncIntervalInput.placeholder).toBe('5s');
      expect(syncIntervalInput.value).toBe('');
      expect(thresholdInput.placeholder).toBe('0');
      expect(thresholdInput.value).toBe('');
      expect(screen.getByTestId('service-dirty').textContent).toBe('false');

      // Field explanation lives inside InfoHint while safe modes are active (no inline wall of text).
      expect(document.getElementById('desc-kvStoreSyncMode')).toBeNull();
      const syncModeHint = screen.getByRole('button', { name: 'More info: Local KV sync mode' });
      fireEvent.pointerDown(syncModeHint, { pointerType: 'touch' });
      fireEvent.click(syncModeHint);
      const syncModeTip = await screen.findByText(/unused in Home mode/);
      expect(syncModeTip.textContent).toContain('losing unsynced writes or corrupting KV files');
      fireEvent.pointerDown(syncModeHint, { pointerType: 'touch' });
      fireEvent.click(syncModeHint);
      await waitFor(() => expect(screen.queryByText(/unused in Home mode/)).toBeNull());

      // Selecting periodic surfaces the crash/corruption risk warning visibly inline.
      fireEvent.click(syncModeTrigger);
      fireEvent.click(await screen.findByRole('option', { name: 'periodic (timed background fsync)' }));
      const syncModeWarn = document.getElementById('desc-kvStoreSyncMode');
      expect(syncModeWarn?.classList.contains('is-warn')).toBe(true);
      expect(syncModeWarn?.textContent).toContain('losing unsynced writes or corrupting KV files');

      // Intervals below 100ms and thresholds outside [0, 1) show alerts and block saving.
      fireEvent.change(syncIntervalInput, { target: { value: '99ms' } });
      expect(screen.getByRole('alert').textContent).toBe('Sync interval must be at least 100ms');
      expect(syncIntervalInput.getAttribute('aria-invalid')).toBe('true');
      expect(screen.getByTestId('service-errors').textContent).toBe('true');
      fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
      expect(patchSpy).not.toHaveBeenCalled();

      // Sub-second intervals >= 100ms are valid and trim whitespace on blur.
      fireEvent.change(syncIntervalInput, { target: { value: ' 100ms ' } });
      fireEvent.blur(syncIntervalInput);
      expect(syncIntervalInput.value).toBe('100ms');
      expect(syncIntervalInput.hasAttribute('aria-invalid')).toBe(false);

      fireEvent.change(thresholdInput, { target: { value: '1' } });
      expect(screen.getByRole('alert').textContent).toBe('TTL refresh threshold must be a number in [0, 1)');
      expect(thresholdInput.getAttribute('aria-invalid')).toBe('true');
      fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
      expect(patchSpy).not.toHaveBeenCalled();

      fireEvent.change(thresholdInput, { target: { value: '0.5' } });
      expect(thresholdInput.hasAttribute('aria-invalid')).toBe(false);
      expect(screen.getByTestId('service-errors').textContent).toBe('false');

      // Save writes only the modified kv-store leaves while preserving thought-signature-ttl.
      fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
      await confirmConfigSave();

      await waitFor(() => expect(patchSpy).toHaveBeenCalledTimes(1));
      expect(patchSpy).toHaveBeenNthCalledWith(
        1,
        [
          { path: ['server', 'kv-store', 'sync-mode'], value: 'periodic' },
          { path: ['server', 'kv-store', 'sync-interval'], value: '100ms' },
          { path: ['server', 'kv-store', 'ttl-refresh-threshold'], value: 0.5 },
        ],
        'rev-1',
      );
      await waitFor(() => expect(screen.getByTestId('service-dirty').textContent).toBe('false'));
      expect(document.getElementById('desc-kvStoreSyncMode')?.classList.contains('is-warn')).toBe(true);

      // Switching away from periodic clears the inline warning; explicit 0 is written as numeric 0.
      fireEvent.click(syncModeTrigger);
      fireEvent.click(await screen.findByRole('option', { name: 'batch (coalesce concurrent fsyncs)' }));
      expect(document.getElementById('desc-kvStoreSyncMode')).toBeNull();
      fireEvent.change(thresholdInput, { target: { value: '0' } });

      fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
      await confirmConfigSave();

      await waitFor(() => expect(patchSpy).toHaveBeenCalledTimes(2));
      expect(patchSpy).toHaveBeenNthCalledWith(
        2,
        [
          { path: ['server', 'kv-store', 'sync-mode'], value: 'batch' },
          { path: ['server', 'kv-store', 'ttl-refresh-threshold'], value: 0 },
        ],
        'rev-2',
      );
      await waitFor(() => expect(screen.getByTestId('service-dirty').textContent).toBe('false'));
      expect(thresholdInput.value).toBe('0');

      // Clearing all three restores CPA defaults via removal patches while preserving sibling thought-signature-ttl.
      fireEvent.click(syncModeTrigger);
      fireEvent.click(await screen.findByRole('option', { name: 'CPA default (sync)' }));
      fireEvent.change(syncIntervalInput, { target: { value: '' } });
      fireEvent.change(thresholdInput, { target: { value: '' } });

      fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
      await confirmConfigSave();

      await waitFor(() => expect(patchSpy).toHaveBeenCalledTimes(3));
      expect(patchSpy).toHaveBeenNthCalledWith(
        3,
        [
          { path: ['server', 'kv-store', 'sync-mode'], remove: true },
          { path: ['server', 'kv-store', 'sync-interval'], remove: true },
          { path: ['server', 'kv-store', 'ttl-refresh-threshold'], remove: true },
        ],
        'rev-3',
      );
      await waitFor(() => expect(screen.getByTestId('service-dirty').textContent).toBe('false'));
      expect(thresholdInput.value).toBe('');
      expect(syncIntervalInput.value).toBe('');
      expect(syncModeTrigger.textContent).toContain('CPA default (sync)');
    } finally {
      getScalarsSpy.mockRestore();
      patchSpy.mockRestore();
      client.clear();
    }
  });

  it('rejects unrecognized sync-mode values loaded from YAML without allowing save until corrected', async () => {
    const patchSpy = vi.spyOn(api, 'patchConfig');
    const client = createTestQueryClient();
    client.setQueryData(['management-config'], {
      ...TEST_SCALARS_STUB,
      revision: 'rev-1',
      safe_yaml: 'server:\n  port: 8317\n  kv-store:\n    sync-mode: invalid-mode\n',
      stored_layout: 'v8',
    });

    try {
      renderWithOmc(<ConfigServiceDraft />, { client, isStrict: true });
      const syncModeTrigger = await screen.findByRole('combobox', { name: 'Local KV sync mode' });
      expect(syncModeTrigger.getAttribute('aria-invalid')).toBe('true');
      expect(screen.getByRole('alert').textContent).toBe('Local KV sync mode must be sync, batch, or periodic');
      expect(screen.getByTestId('service-errors').textContent).toBe('true');

      // Making another edit keeps save blocked until the invalid sync-mode is corrected.
      fireEvent.change(screen.getByLabelText('Local KV sync interval'), { target: { value: '5s' } });
      fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
      expect(patchSpy).not.toHaveBeenCalled();

      fireEvent.click(syncModeTrigger);
      fireEvent.click(await screen.findByRole('option', { name: 'sync (fsync per write)' }));
      expect(syncModeTrigger.hasAttribute('aria-invalid')).toBe(false);
      expect(screen.queryByRole('alert')).toBeNull();
      expect(screen.getByTestId('service-errors').textContent).toBe('false');
    } finally {
      patchSpy.mockRestore();
      client.clear();
    }
  });

  it('keeps older CPA configs free of default KV fields on unrelated edits and surfaces unsupported-field rejections cleanly', async () => {
    const initialYaml = 'server:\n  port: 8317\n';
    const updatedPortYaml = 'server:\n  port: 8318\n';
    const getScalarsSpy = vi.spyOn(api, 'getConfigScalars').mockResolvedValue({
      ...TEST_SCALARS_STUB,
      revision: 'rev-2',
      safe_yaml: updatedPortYaml,
      stored_layout: 'v8',
    });
    const patchSpy = vi.spyOn(api, 'patchConfig')
      .mockResolvedValueOnce({
        status: 'ok',
        revision: 'rev-2',
        safe_yaml: updatedPortYaml,
      })
      .mockRejectedValueOnce(new ApiError('CPA rejected the configuration', 422, {
        code: 'config_rejected',
        reason: 'yaml: unmarshal errors:\n  line 4: field sync-mode not found in type config.KVStoreConfig',
      }));

    const client = createTestQueryClient();
    client.setQueryData(['management-config'], {
      ...TEST_SCALARS_STUB,
      revision: 'rev-1',
      safe_yaml: initialYaml,
      stored_layout: 'v8',
    });

    try {
      renderWithOmc(<ConfigServiceDraft />, { client, isStrict: true });
      const portInput = await screen.findByLabelText('Port') as HTMLInputElement;
      expect(portInput.value).toBe('8317');

      fireEvent.change(portInput, { target: { value: '8318' } });
      fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
      await confirmConfigSave();

      await waitFor(() => expect(patchSpy).toHaveBeenCalledTimes(1));
      expect(patchSpy).toHaveBeenNthCalledWith(
        1,
        [{ path: ['server', 'port'], value: 8318 }],
        'rev-1',
      );
      await waitFor(() => expect(screen.getByTestId('service-dirty').textContent).toBe('false'));

      // Attempting to write a newer KV field against an older CPA keeps the draft editable and names the reason.
      fireEvent.click(screen.getByRole('combobox', { name: 'Local KV sync mode' }));
      fireEvent.click(await screen.findByRole('option', { name: 'batch (coalesce concurrent fsyncs)' }));
      fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
      await confirmConfigSave();

      await waitFor(() => expect(patchSpy).toHaveBeenCalledTimes(2));
      expect(await screen.findByText(/check whether CPA is updated to the latest version/)).toBeTruthy();
      expect(screen.getByTestId('service-dirty').textContent).toBe('true');
    } finally {
      getScalarsSpy.mockRestore();
      patchSpy.mockRestore();
      client.clear();
    }
  });

  it('rejects partial or non-numeric threshold drafts on Ctrl+S and blur instead of saving a prior deletion', async () => {
    const initialYaml = 'server:\n  port: 8317\n  kv-store:\n    thought-signature-ttl: 48h\n    ttl-refresh-threshold: 0.5\n';
    const savedScientificYaml = initialYaml.replace('ttl-refresh-threshold: 0.5', 'ttl-refresh-threshold: 0.1');
    const getScalarsSpy = vi.spyOn(api, 'getConfigScalars').mockResolvedValue({
      ...TEST_SCALARS_STUB,
      revision: 'rev-2',
      safe_yaml: savedScientificYaml,
      stored_layout: 'v8',
    });
    const patchSpy = vi.spyOn(api, 'patchConfig').mockResolvedValue({
      status: 'ok',
      revision: 'rev-2',
      safe_yaml: savedScientificYaml,
    });

    const client = createTestQueryClient();
    client.setQueryData(['management-config'], {
      ...TEST_SCALARS_STUB,
      revision: 'rev-1',
      safe_yaml: initialYaml,
      stored_layout: 'v8',
    });

    try {
      renderWithOmc(<ConfigServiceDraft />, { client, isStrict: true });
      const thresholdInput = await screen.findByLabelText('TTL refresh threshold') as HTMLInputElement;
      expect(thresholdInput.value).toBe('0.5');

      // Clearing 0.5 then typing an incomplete "." must surface an error, keep "." on blur, and block Ctrl+S.
      fireEvent.focus(thresholdInput);
      fireEvent.change(thresholdInput, { target: { value: '' } });
      fireEvent.change(thresholdInput, { target: { value: '.' } });
      expect(thresholdInput.value).toBe('.');
      expect(thresholdInput.getAttribute('aria-invalid')).toBe('true');
      expect(screen.getByRole('alert').textContent).toBe('TTL refresh threshold must be a number in [0, 1)');
      expect(screen.getByTestId('service-errors').textContent).toBe('true');

      fireEvent.keyDown(window, { key: 's', ctrlKey: true });
      expect(screen.queryByRole('dialog')).toBeNull();
      expect(patchSpy).not.toHaveBeenCalled();

      fireEvent.blur(thresholdInput);
      expect(thresholdInput.value).toBe('.');
      expect(thresholdInput.getAttribute('aria-invalid')).toBe('true');
      expect(screen.getByRole('alert').textContent).toBe('TTL refresh threshold must be a number in [0, 1)');
      fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
      expect(patchSpy).not.toHaveBeenCalled();

      // Completing the empty clear removes the invalid draft and allows Ctrl+S confirmation to proceed.
      fireEvent.focus(thresholdInput);
      fireEvent.change(thresholdInput, { target: { value: '' } });
      expect(screen.queryByRole('alert')).toBeNull();
      expect(screen.getByTestId('service-errors').textContent).toBe('false');
      expect(screen.getByTestId('service-dirty').textContent).toBe('true');

      fireEvent.keyDown(window, { key: 's', ctrlKey: true });
      const confirmDelete = await screen.findByRole('dialog');
      expect(confirmDelete.textContent).toContain('kv-store:');
      expect(confirmDelete.querySelector('del code')?.textContent).toContain('ttl-refresh-threshold: 0.5');
      expect(confirmDelete.querySelector('ins')).toBeNull();
      fireEvent.click(within(confirmDelete).getByRole('button', { name: 'Cancel' }));
      expect(patchSpy).not.toHaveBeenCalled();

      // Discarding restores 0.5; replacing 0.5 directly with "." marks dirty+invalid and blocks Ctrl+S.
      fireEvent.blur(thresholdInput);
      fireEvent.click(screen.getByRole('button', { name: 'Discard changes' }));
      await waitFor(() => expect(thresholdInput.value).toBe('0.5'));
      expect(screen.getByTestId('service-dirty').textContent).toBe('false');

      fireEvent.focus(thresholdInput);
      fireEvent.change(thresholdInput, { target: { value: '.' } });
      expect(screen.getByTestId('service-dirty').textContent).toBe('true');
      expect(screen.getByTestId('service-errors').textContent).toBe('true');
      fireEvent.keyDown(window, { key: 's', ctrlKey: true });
      expect(screen.queryByRole('dialog')).toBeNull();

      // Typing a valid decimal/scientific literal clears the draft error and saves as a YAML number.
      fireEvent.change(thresholdInput, { target: { value: '.5' } });
      fireEvent.blur(thresholdInput);
      expect(thresholdInput.value).toBe('0.5');
      expect(screen.getByTestId('service-dirty').textContent).toBe('false');
      expect(screen.getByTestId('service-errors').textContent).toBe('false');

      fireEvent.focus(thresholdInput);
      fireEvent.change(thresholdInput, { target: { value: '1e-1' } });
      fireEvent.blur(thresholdInput);
      expect(screen.getByTestId('service-dirty').textContent).toBe('true');
      expect(screen.getByTestId('service-errors').textContent).toBe('false');

      fireEvent.keyDown(window, { key: 's', ctrlKey: true });
      const confirmScientific = await screen.findByRole('dialog');
      expect(confirmScientific.querySelector('ins code')?.textContent).toContain('ttl-refresh-threshold: 0.1');
      fireEvent.click(within(confirmScientific).getByRole('button', { name: 'Save' }));

      await waitFor(() => expect(patchSpy).toHaveBeenCalledTimes(1));
      expect(patchSpy).toHaveBeenCalledWith(
        [{ path: ['server', 'kv-store', 'ttl-refresh-threshold'], value: 0.1 }],
        'rev-1',
      );
      await waitFor(() => expect(screen.getByTestId('service-dirty').textContent).toBe('false'));
      expect(thresholdInput.value).toBe('0.1');
    } finally {
      getScalarsSpy.mockRestore();
      patchSpy.mockRestore();
      client.clear();
    }
  });

  it('reveals a field explanation inline only when the active search query matches the description rather than the label', async () => {
    const initialYaml = 'server:\n  port: 8317\n';
    const client = createTestQueryClient();
    client.setQueryData(['management-config'], {
      ...TEST_SCALARS_STUB,
      revision: 'rev-1',
      safe_yaml: initialYaml,
      stored_layout: 'v8',
    });

    function SearchableServiceDraft() {
      const [query, setQuery] = React.useState('bbolt');
      return (
        <>
          <input
            aria-label="Filter config fields"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
          />
          <ConfigServiceDraft searchQuery={query} />
        </>
      );
    }

    try {
      renderWithOmc(<SearchableServiceDraft />, { client, isStrict: true });
      await screen.findByRole('combobox', { name: 'Local KV sync mode' });

      // Query matches description ("bbolt") but not label: shown inline without repeating InfoHint.
      const matchedDesc = document.getElementById('match-kvStoreSyncMode');
      expect(matchedDesc?.textContent).toContain('bbolt');
      expect(matchedDesc?.classList.contains('is-warn')).toBe(false);
      expect(screen.queryByRole('button', { name: 'More info: Local KV sync mode' })).toBeNull();

      // Query matches description ("bbolt") while periodic is active: both the matched hint and crash warning render inline.
      fireEvent.click(screen.getByRole('combobox', { name: 'Local KV sync mode' }));
      fireEvent.click(await screen.findByRole('option', { name: 'periodic (timed background fsync)' }));
      expect(document.getElementById('match-kvStoreSyncMode')?.textContent).toContain('bbolt');
      expect(document.getElementById('desc-kvStoreSyncMode')?.classList.contains('is-warn')).toBe(true);
      expect(screen.queryByRole('button', { name: 'More info: Local KV sync mode' })).toBeNull();

      // Query matches the label ("Local KV"): matched hint collapses back to InfoHint while active periodic warning stays visible.
      fireEvent.change(screen.getByLabelText('Filter config fields'), { target: { value: 'Local KV' } });
      expect(document.getElementById('match-kvStoreSyncMode')).toBeNull();
      expect(document.getElementById('desc-kvStoreSyncMode')?.classList.contains('is-warn')).toBe(true);
      expect(screen.getByRole('button', { name: 'More info: Local KV sync mode' })).toBeTruthy();
      expect(screen.queryByRole('button', { name: 'More info: Port' })).toBeNull();
    } finally {
      client.clear();
    }
  });

  it('keeps Codex video reads caveats in InfoHint while off and surfaces an inline warning when enabled', async () => {
    const initialYaml = 'server:\n  port: 8317\n';
    const client = createTestQueryClient();
    client.setQueryData(['management-config'], {
      ...TEST_SCALARS_STUB,
      revision: 'rev-1',
      safe_yaml: initialYaml,
      stored_layout: 'v8',
    });

    function SearchableNetworkFlagsDraft() {
      const [query, setQuery] = React.useState('');
      return (
        <>
          <input
            aria-label="Filter config fields"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
          />
          <ConfigServiceDraft groupIds={['grp_network_flags']} searchQuery={query} />
        </>
      );
    }

    try {
      renderWithOmc(<SearchableNetworkFlagsDraft />, { client, isStrict: true });
      const toggle = await screen.findByRole('switch', { name: 'Codex video reads' });

      // While off, protocol caveats live in InfoHint with no inline warning.
      expect(toggle.getAttribute('aria-checked')).toBe('false');
      expect(document.getElementById('desc-codexVideo')).toBeNull();
      expect(screen.getByRole('button', { name: 'More info: Codex video reads' })).toBeTruthy();

      // Enabling the toggle reveals the recording-transfer warning visibly inline and binds aria-describedby.
      fireEvent.click(toggle);
      expect(toggle.getAttribute('aria-checked')).toBe('true');
      const warn = document.getElementById('desc-codexVideo');
      expect(warn?.classList.contains('is-warn')).toBe(true);
      expect(warn?.getAttribute('role')).toBe('status');
      expect(warn?.textContent).toContain('selected direct Codex OAuth account');
      expect(toggle.getAttribute('aria-describedby')).toBe('desc-codexVideo');

      // Searching a description-only term ("MP4") while enabled shows both the matched hint and active warning.
      fireEvent.change(screen.getByLabelText('Filter config fields'), { target: { value: 'MP4' } });
      expect(document.getElementById('match-codexVideo')?.textContent).toContain('MP4');
      expect(document.getElementById('desc-codexVideo')?.classList.contains('is-warn')).toBe(true);
      expect(toggle.getAttribute('aria-describedby')).toBe('match-codexVideo desc-codexVideo');
      expect(screen.queryByRole('button', { name: 'More info: Codex video reads' })).toBeNull();
    } finally {
      client.clear();
    }
  });
});

it('blocks an invalid Antigravity refresh lead and saves only the accepted lead and gzip threshold', async () => {
  const initialYaml = 'oauth:\n  providers:\n    antigravity:\n      refresh-mode: lazy\n';
  const savedYaml = `${initialYaml}      refresh-lead: 500ms\n      gzip-request-min-bytes: 0\n`;
  const getScalarsSpy = vi.spyOn(api, 'getConfigScalars').mockResolvedValue({
    ...TEST_SCALARS_STUB,
    revision: 'fixture-r2',
    safe_yaml: savedYaml,
    stored_layout: 'v8',
  });
  const patchSpy = vi.spyOn(api, 'patchConfig').mockResolvedValue({
    status: 'ok',
    revision: 'fixture-r2',
    safe_yaml: savedYaml,
  });
  const saveRef: React.MutableRefObject<(() => Promise<unknown>) | null> = { current: null };
  const client = createTestQueryClient();
  client.setQueryData(['management-config'], {
    ...TEST_SCALARS_STUB,
    revision: 'fixture-r1',
    safe_yaml: initialYaml,
    stored_layout: 'v8',
  });

  try {
    renderWithOmc(<ConfigProviderMapDraft saveRef={saveRef} />, { client, isStrict: true });
    await waitFor(() => expect(screen.getByTestId('provider-map-draft').textContent).toBe(initialYaml));
    const lead = screen.getByLabelText('Token refresh lead time');
    const gzip = screen.getByLabelText<HTMLInputElement>('Request compression threshold');
    expect(gzip.value).toBe('-1');

    fireEvent.change(lead, { target: { value: ' 500ms ' } });
    fireEvent.blur(lead);
    expect(lead.getAttribute('aria-invalid')).toBe('true');
    expect(screen.getByRole('alert').textContent).toContain('positive Go duration');
    await act(async () => { await saveRef.current?.(); });
    expect(patchSpy).not.toHaveBeenCalled();

    fireEvent.change(lead, { target: { value: '500ms' } });
    expect(lead.hasAttribute('aria-invalid')).toBe(false);
    fireEvent.change(gzip, { target: { value: '-2' } });
    fireEvent.blur(gzip);
    expect(gzip.value).toBe('-1');
    fireEvent.change(gzip, { target: { value: '0' } });
    fireEvent.blur(gzip);
    await act(async () => { await saveRef.current?.(); });
    expect(patchSpy).toHaveBeenCalledExactlyOnceWith([
      { path: ['oauth', 'providers', 'antigravity', 'refresh-lead'], value: '500ms' },
      { path: ['oauth', 'providers', 'antigravity', 'gzip-request-min-bytes'], value: 0 },
    ], 'fixture-r1');
    expect(screen.getByTestId('provider-map-draft').textContent).toBe(savedYaml);
  } finally {
    getScalarsSpy.mockRestore();
    patchSpy.mockRestore();
    client.clear();
  }
});

describe('Config setting rows', () => {
  it('draws every setting of a group as one row in schema order, whatever its type', async () => {
    const client = createTestQueryClient();
    client.setQueryData(['management-config'], { ...TEST_SCALARS_STUB, revision: 'fixture-r1', safe_yaml: 'server:\n  port: 8317\noauth:\n  providers:\n    codex:\n      live-media-relay:\n        enabled: true\n' });
    const groups = ['grp_service', 'grp_routing_affinity', 'grp_codex_live_relay'].map((id) => CONFIG_GROUPS.find((item) => item.id === id)!);
    function Harness() {
      const draft = useConfigDraft();
      return <>{groups.map((group) => <ConfigGroupPanel key={group.id} group={group} draft={draft} onManageApiKeys={() => undefined} />)}</>;
    }
    try {
      const { container } = renderWithOmc(<Harness />, { client, isStrict: true });
      await screen.findByLabelText('Host');
      for (const group of groups) {
        const rows = [...container.querySelectorAll(`#cfg-group-${group.id} .setting-row`)];
        expect(rows.map((row) => row.id)).toEqual(group.fieldIds.map((id) => `cfg-row-${id}`));
      }

      // An editor with entries of its own takes the row's width once it holds one.
      const relayCard = container.querySelector<HTMLElement>('#cfg-group-grp_codex_live_relay')!;
      expect(relayCard.querySelector('.ice-servers-editor')?.classList.contains('has-rows')).toBe(false);
      fireEvent.click(within(relayCard).getByRole('button', { name: /Add server/i }));
      expect(relayCard.querySelector('.ice-servers-editor')?.classList.contains('has-rows')).toBe(true);
    } finally {
      client.clear();
    }
  });

  it('folds what a switch turns on while it is off, except an edit that is still unsaved', async () => {
    const client = createTestQueryClient();
    client.setQueryData(['management-config'], { ...TEST_SCALARS_STUB, revision: 'fixture-r1', safe_yaml: 'server:\n  port: 8317\n' });
    try {
      const { container } = renderWithOmc(<ConfigServiceDraft groupIds={['grp_pprof']} />, { client, isStrict: true });
      const enable = await screen.findByRole('switch', { name: 'Enable pprof' });
      const shownRows = () => [...container.querySelectorAll('.setting-row')].map((row) => row.id);
      expect(shownRows()).toEqual(['cfg-row-pprofEnable']);
      fireEvent.click(enable);
      expect(shownRows()).toEqual(['cfg-row-pprofEnable', 'cfg-row-pprofAddr']);
      expect(container.querySelector('#desc-pprofEnable')?.textContent).toContain('localhost');
      fireEvent.change(container.querySelector('#cfg-pprofAddr')!, { target: { value: '127.0.0.1:9999' } });
      fireEvent.click(enable);
      expect(shownRows()).toContain('cfg-row-pprofAddr');

      // The undo that lets the fold close leaves the keyboard on the group, not on the page's body.
      fireEvent.click(screen.getByTestId('cfg-revert-pprofAddr'));
      expect(document.activeElement).toBe(container.querySelector('#cfg-group-grp_pprof'));
    } finally {
      client.clear();
    }
  });

  it('undoes one setting from its row or from the list of changes and leaves the other edits alone', async () => {
    const client = createTestQueryClient();
    const stored = 'server:\n  port: 8317 # keep me\nrequests:\n  retry:\n    attempts: 2\n';
    client.setQueryData(['management-config'], { ...TEST_SCALARS_STUB, revision: 'fixture-r1', safe_yaml: stored });
    const opened = vi.fn();
    const emptied = vi.fn();
    function Harness() {
      const draft = useConfigDraft();
      return (
        <>
          <ConfigGroupPanel group={CONFIG_GROUPS.find((item) => item.id === 'grp_service')!} draft={draft} onManageApiKeys={() => undefined} />
          {draft.changes.length > 0 && <ConfigChangesButton changes={draft.changes} onOpen={(field) => opened(field.id)} onRevert={draft.revertField} onEmptied={(field) => emptied(field.id)} />}
          <output data-testid="draft">{draft.rawYaml}</output>
        </>
      );
    }
    try {
      renderWithOmc(<Harness />, { client, isStrict: true });
      const port = await screen.findByLabelText<HTMLInputElement>('Port');
      const host = screen.getByLabelText<HTMLInputElement>('Host');
      expect(screen.queryByTestId('cfg-revert-port')).toBeNull();
      fireEvent.focus(port);
      fireEvent.change(port, { target: { value: '9000' } });
      fireEvent.blur(port);
      fireEvent.change(host, { target: { value: '127.0.0.1' } });
      expect(screen.getByTestId('cfg-changes').textContent).toContain('2 unsaved changes');

      fireEvent.click(screen.getByTestId('cfg-revert-port'));
      expect(screen.getByTestId('draft').textContent).toContain('port: 8317 # keep me');
      expect(screen.getByTestId('draft').textContent).toContain('host: 127.0.0.1');
      expect(screen.queryByTestId('cfg-revert-port')).toBeNull();
      expect(document.activeElement).toBe(port);
      // Leaving the box it returned to must not write the undone value back.
      fireEvent.blur(port);
      expect(screen.getByTestId('draft').textContent).toContain('port: 8317 # keep me');

      fireEvent.click(screen.getByTestId('cfg-changes'));
      const entry = await screen.findByRole('button', { name: /^Host.*Not set.*127\.0\.0\.1/ });
      fireEvent.click(entry);
      expect(opened).toHaveBeenCalledWith('host');
      // Undone from the list, the last edit takes the list with it, so the page says where focus goes.
      fireEvent.click(screen.getByTestId('cfg-changes'));
      await screen.findByRole('button', { name: /^Host.*Not set/ });
      fireEvent.click(document.querySelector<HTMLElement>('[data-undo]')!);
      expect(emptied).toHaveBeenCalledExactlyOnceWith('host');
      expect(screen.getByTestId('draft').textContent).toBe(stored);
      expect(screen.queryByTestId('cfg-changes')).toBeNull();
    } finally {
      client.clear();
    }
  });

  it('hands focus to something usable after an undo, and undoes nothing a save already carries', async () => {
    const client = createTestQueryClient();
    client.setQueryData(['management-config'], {
      ...TEST_SCALARS_STUB,
      revision: 'fixture-r1',
      safe_yaml: 'oauth:\n  providers:\n    google-ultra:\n      client-id: stored-id\n      client-secret: __OMCPA_UNCHANGED__\n    codex:\n      live-media-relay:\n        enabled: true\n',
    });
    let finishSave: (value: Awaited<ReturnType<typeof api.patchConfig>>) => void = () => undefined;
    const patchSpy = vi.spyOn(api, 'patchConfig').mockImplementation(() => new Promise((resolve) => { finishSave = resolve; }));
    const saveRef: { current?: () => Promise<void>; switchView?: ReturnType<typeof useConfigDraft>['handleViewModeChange'] } = {};
    function Harness() {
      const draft = useConfigDraft();
      saveRef.current = async () => { await draft.prepareSave()?.confirm(); };
      saveRef.switchView = draft.handleViewModeChange;
      return (
        <>
          {['grp_google_ultra', 'grp_codex_live_relay'].map((id) => (
            <ConfigGroupPanel key={id} group={CONFIG_GROUPS.find((item) => item.id === id)!} draft={draft} onManageApiKeys={() => undefined} />
          ))}
          {draft.changes.length > 0 && <ConfigChangesButton changes={draft.changes} onOpen={() => undefined} onRevert={draft.revertField} isSaving={draft.saveMutation.isPending} />}
          <output data-testid="draft">{draft.rawYaml}</output>
        </>
      );
    }
    try {
      renderWithOmc(<Harness />, { client, isStrict: true });
      // An emptied list has no box to return to, only the button that starts one.
      fireEvent.click(await screen.findByRole('button', { name: /Add server/i }));
      fireEvent.click(screen.getByTestId('cfg-revert-codexLiveIceServers'));
      expect(document.activeElement).toBe(screen.getByRole('button', { name: /Add server/i }));

      // A stored secret shows a masked box that takes no caret, so its Replace button does.
      fireEvent.click(screen.getByTestId('cfg-secret-replace-googleUltraClientSecret'));
      fireEvent.change(screen.getByTestId('cfg-secret-input-googleUltraClientSecret'), { target: { value: 'typed-secret' } });
      fireEvent.click(screen.getByTestId('cfg-revert-googleUltraClientSecret'));
      expect(document.activeElement).toBe(screen.getByTestId('cfg-secret-replace-googleUltraClientSecret'));

      // In the list, focus goes on to the undo that takes the undone entry's place.
      fireEvent.change(screen.getByLabelText('Client ID'), { target: { value: 'other-id' } });
      fireEvent.change(screen.getByLabelText('Client version'), { target: { value: '9.9.9' } });
      fireEvent.click(screen.getByTestId('cfg-changes'));
      const undos = await screen.findAllByRole('button', { name: /^Undo change: Client/ });
      fireEvent.click(undos.find((button) => button.hasAttribute('data-undo'))!);
      expect(document.activeElement?.hasAttribute('data-undo')).toBe(true);

      // The write cannot be recalled, and a replaced secret would read back as if it never happened.
      act(() => { void saveRef.current?.(); });
      await waitFor(() => expect(patchSpy).toHaveBeenCalled());
      await waitFor(() => expect(screen.getByTestId<HTMLButtonElement>('cfg-revert-googleUltraClientVersion').disabled).toBe(true));
      const sent = screen.getByTestId('draft').textContent;
      fireEvent.click(screen.getByTestId('cfg-revert-googleUltraClientVersion'));
      expect(screen.getByTestId('draft').textContent).toBe(sent);
      // Nor does the view change, which would put the old draft back under the finished save.
      await act(async () => { expect(await saveRef.switchView!('source')).toBe(false); });
      await act(async () => finishSave({ safe_yaml: sent, revision: 'fixture-r2' } as Awaited<ReturnType<typeof api.patchConfig>>));
    } finally {
      patchSpy.mockRestore();
      client.clear();
    }
  });

  it('lets go of a source draft the operator agreed to discard on the way back to the settings', async () => {
    const client = createTestQueryClient();
    const stored = { ...TEST_SCALARS_STUB, revision: 'fixture-r1', safe_yaml: 'server:\n  port: 8317\n' };
    client.setQueryData(['management-config'], stored);
    const scalarsSpy = vi.spyOn(api, 'getConfigScalars').mockResolvedValue(stored as ConfigScalarsResponse);
    const sourceSpy = vi.spyOn(api, 'getConfigSource').mockResolvedValue({ yaml: '# by hand\nserver:\n  port: 8317\n', revision: 'fixture-r1' } as Awaited<ReturnType<typeof api.getConfigSource>>);
    const draftRef: { current?: ReturnType<typeof useConfigDraft> } = {};
    function Harness() {
      const draft = useConfigDraft();
      draftRef.current = draft;
      return <output data-testid="draft">{`${draft.viewMode} ${draft.isDirty} ${draft.changes.length}`}</output>;
    }
    try {
      renderWithOmc(<Harness />, { client, isStrict: true });
      await act(async () => { await draftRef.current!.handleViewModeChange('source'); });
      // The editor writes the text and the document it parses to, as the page wires it.
      const typed = '# by hand\nserver:\n  port: 9000\n';
      act(() => {
        draftRef.current!.docRef.current = parseDocument(typed);
        draftRef.current!.setRawYaml(typed);
      });
      expect(screen.getByTestId('draft').textContent).toBe('source true 0');

      let switched: Promise<boolean> | undefined;
      act(() => { switched = draftRef.current!.handleViewModeChange('visual'); });
      fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Confirm' }));
      await act(async () => { expect(await switched).toBe(true); });
      await waitFor(() => expect(screen.getByTestId('draft').textContent).toBe('visual false 0'));
    } finally {
      scalarsSpy.mockRestore();
      sourceSpy.mockRestore();
      client.clear();
    }
  });

  it('never runs a save and a read that replaces the draft at the same time', async () => {
    const client = createTestQueryClient();
    const stored = 'server:\n  port: 8317\n';
    const typed = 'server:\n  port: 9000\n';
    const scalars = { ...TEST_SCALARS_STUB, revision: 'fixture-r1', safe_yaml: stored } as ConfigScalarsResponse;
    client.setQueryData(['management-config'], scalars);
    type Source = Awaited<ReturnType<typeof api.getConfigSource>>;
    type Saved = Awaited<ReturnType<typeof api.updateConfigSource>>;
    const reads: ((value: Source) => void)[] = [];
    const scalarsSpy = vi.spyOn(api, 'getConfigScalars').mockResolvedValue(scalars);
    const sourceSpy = vi.spyOn(api, 'getConfigSource').mockImplementation(() => new Promise((resolve) => { reads.push(resolve); }));
    // A write that lands while CPA cannot be read back: the answer has neither document nor revision.
    const saveSpy = vi.spyOn(api, 'updateConfigSource').mockResolvedValue({ status: 'ok' } as Saved);
    const draftRef: { current?: ReturnType<typeof useConfigDraft> } = {};
    function Harness() {
      const draft = useConfigDraft();
      draftRef.current = draft;
      return <output data-testid="draft">{`${draft.viewMode} ${draft.isDirty} ${draft.rawYaml}`}</output>;
    }
    const type = (yaml: string) => act(() => {
      draftRef.current!.docRef.current = parseDocument(yaml);
      draftRef.current!.setRawYaml(yaml);
    });
    const text = () => screen.getByTestId('draft').textContent;
    try {
      renderWithOmc(<Harness />, { client, isStrict: true });
      // The page takes no edits while the draft is about to be replaced; no save starts either.
      let switched: Promise<boolean> | undefined;
      act(() => { switched = draftRef.current!.handleViewModeChange('source'); });
      await waitFor(() => expect(reads).toHaveLength(1));
      expect(draftRef.current!.isReadingSource).toBe(true);
      type(typed);
      act(() => { expect(draftRef.current!.prepareSave()).toBeNull(); });
      await act(async () => { reads[0]({ yaml: stored, revision: 'fixture-r1' } as Source); expect(await switched).toBe(true); });
      expect(draftRef.current!.isReadingSource).toBe(false);
      expect(text()).toBe(`source false ${stored}`);

      // The save holds the document until another read has brought the revision the next one needs.
      // What is typed meanwhile is kept, as during any save.
      type(typed);
      let saved: Promise<void> | undefined;
      act(() => { saved = draftRef.current!.prepareSave()!.confirm(); });
      await waitFor(() => expect(reads).toHaveLength(2));
      expect(draftRef.current!.isReadingSource).toBe(false);
      await act(async () => { expect(await draftRef.current!.handleViewModeChange('visual')).toBe(false); });
      const newer = `${typed}  host: 127.0.0.1\n`;
      type(newer);
      await act(async () => { reads[1]({ yaml: typed, revision: 'fixture-r2' } as Source); await saved; });
      await waitFor(() => expect(draftRef.current!.saveMutation.isPending).toBe(false));
      expect(text()).toBe(`source true ${newer}`);
      act(() => { saved = draftRef.current!.prepareSave()!.confirm(); });
      await waitFor(() => expect(saveSpy.mock.lastCall).toEqual([newer, 'fixture-r2']));
      await waitFor(() => expect(reads).toHaveLength(3));
      await act(async () => { reads[2]({ yaml: newer, revision: 'fixture-r3' } as Source); await saved; });
      await waitFor(() => expect(draftRef.current!.saveMutation.isPending).toBe(false));

      // A reload after a conflict replaces the draft as well.
      type(typed);
      let reloaded: Promise<void> | undefined;
      act(() => { reloaded = draftRef.current!.reloadAfterConflict(); });
      await waitFor(() => expect(reads).toHaveLength(4));
      expect(draftRef.current!.isReadingSource).toBe(true);
      act(() => { expect(draftRef.current!.prepareSave()).toBeNull(); });
      await act(async () => { reads[3]({ yaml: stored, revision: 'fixture-r4' } as Source); await reloaded; });
      expect(text()).toBe(`source false ${stored}`);
    } finally {
      scalarsSpy.mockRestore();
      sourceSpy.mockRestore();
      saveSpy.mockRestore();
      client.clear();
    }
  });

  it('manages Google AI Ultra client-secret keep/replace/clear transitions and rejects HTTP control chars in client-version', async () => {
    const patchSpy = vi.spyOn(api, 'patchConfig');
    const getScalarsSpy = vi.spyOn(api, 'getConfigScalars');
    const initialYaml = [
      'oauth:',
      '  providers:',
      '    google-ultra:',
      '      client-id: initial-client-id',
      '      client-secret: __OMCPA_UNCHANGED__',
      '      client-version: 1.2.3',
      '',
    ].join('\n');
    const client = createTestQueryClient();
    client.setQueryData(['management-config'], {
      ...TEST_SCALARS_STUB,
      revision: 'fixture-r1',
      safe_yaml: initialYaml,
      stored_layout: 'v8',
    });

    function GoogleUltraHarness() {
      const draft = useConfigDraft();
      const group = CONFIG_GROUPS.find((item) => item.id === 'grp_google_ultra')!;
      return (
        <>
          <ConfigSaveDialog review={draft.saveReview} onCancel={draft.cancelSaveReview} />
          <ConfigGroupPanel group={group} draft={draft} onManageApiKeys={() => undefined} />
          <output data-testid="ultra-dirty">{String(draft.isDirty)}</output>
          <output data-testid="ultra-errors">{String(draft.hasConfigErrors)}</output>
        </>
      );
    }

    try {
      renderWithOmc(<GoogleUltraHarness />, { client, isStrict: true });
      const masked = (await screen.findByTestId('cfg-secret-masked-googleUltraClientSecret')) as HTMLInputElement;
      expect(masked.value).toBe('••••••••');
      expect(masked.disabled).toBe(true);
      expect(screen.getByTestId('ultra-dirty').textContent).toBe('false');

      // Entering replace mode without typing retains the sentinel and keeps the draft clean.
      fireEvent.click(screen.getByTestId('cfg-secret-replace-googleUltraClientSecret'));
      const secretInput = screen.getByTestId('cfg-secret-input-googleUltraClientSecret') as HTMLInputElement;
      expect(secretInput.value).toBe('');
      expect(screen.getByTestId('ultra-dirty').textContent).toBe('false');

      // Pressing Escape cancels replacement and restores keyboard focus to the Replace button.
      fireEvent.keyDown(secretInput, { key: 'Escape' });
      const replaceBtnAfterCancel = await screen.findByTestId('cfg-secret-replace-googleUltraClientSecret');
      expect(document.activeElement).toBe(replaceBtnAfterCancel);

      // Re-entering replace mode and typing shows a translated clear button and marks the draft dirty.
      fireEvent.click(replaceBtnAfterCancel);
      const nextSecretInput = screen.getByTestId('cfg-secret-input-googleUltraClientSecret') as HTMLInputElement;
      fireEvent.change(nextSecretInput, { target: { value: 'GOCSPX-new-secret' } });
      expect(screen.getByTestId('ultra-dirty').textContent).toBe('true');
      const clearBtn = nextSecretInput.parentElement?.querySelector<HTMLButtonElement>('[data-slot="input-clear"]');
      expect(clearBtn?.getAttribute('aria-label')).toBe('Clear');

      // Entering an HTTP control character in client-version surfaces an error and blocks saving.
      const versionInput = screen.getByLabelText('Client version') as HTMLInputElement;
      fireEvent.change(versionInput, { target: { value: '1.2.3\x7f' } });
      expect(screen.getByTestId('ultra-errors').textContent).toBe('true');
      expect(screen.getByRole('alert').textContent).toContain('HTTP control characters');
      fireEvent.keyDown(window, { key: 's', ctrlKey: true });
      expect(screen.queryByRole('dialog')).toBeNull();
      expect(patchSpy).not.toHaveBeenCalled();

      // Restoring a valid client-version lets the secret replacement save cleanly.
      fireEvent.change(versionInput, { target: { value: '1.2.3' } });
      expect(screen.getByTestId('ultra-errors').textContent).toBe('false');
      patchSpy.mockResolvedValueOnce({ status: 'ok', revision: 'fixture-r2', safe_yaml: initialYaml });
      getScalarsSpy.mockResolvedValueOnce({
        ...TEST_SCALARS_STUB,
        revision: 'fixture-r2',
        safe_yaml: initialYaml,
        stored_layout: 'v8',
      });
      fireEvent.keyDown(window, { key: 's', ctrlKey: true });
      const review = await screen.findByRole('dialog');
      expect(review.querySelector('ins code')?.textContent).toContain('client-secret: ••••••••');
      expect(review.textContent).not.toContain('GOCSPX-new-secret');
      await act(async () => { fireEvent.click(within(review).getByRole('button', { name: 'Save' })); });
      expect(patchSpy).toHaveBeenCalledWith(
        [{ path: ['oauth', 'providers', 'google-ultra', 'client-secret'], value: 'GOCSPX-new-secret' }],
        'fixture-r1',
      );
      await waitFor(() => expect(screen.getByTestId('cfg-secret-masked-googleUltraClientSecret')).toBeTruthy());

      // Clearing schedules explicit removal and can be cancelled back to the kept state.
      fireEvent.click(screen.getByTestId('cfg-secret-clear-googleUltraClientSecret'));
      expect(screen.getByTestId('cfg-secret-cleared-googleUltraClientSecret')).toBeTruthy();
      expect(screen.getByTestId('ultra-dirty').textContent).toBe('true');
      fireEvent.click(screen.getByTestId('cfg-secret-keep-googleUltraClientSecret'));
      expect(screen.getByTestId('cfg-secret-masked-googleUltraClientSecret')).toBeTruthy();
      expect(screen.getByTestId('ultra-dirty').textContent).toBe('false');
    } finally {
      patchSpy.mockRestore();
      getScalarsSpy.mockRestore();
      client.clear();
    }
  });

  it('applies built-in Google AI Ultra client presets across unconfigured and stored-secret states', async () => {
    const patchSpy = vi.spyOn(api, 'patchConfig');
    const getScalarsSpy = vi.spyOn(api, 'getConfigScalars');
    const openCode = getGoogleUltraPreset('opencode')!;
    const openClaw = getGoogleUltraPreset('openclaw')!;
    const saveRef: React.MutableRefObject<(() => Promise<unknown>) | null> = { current: null };
    const discardRef: React.MutableRefObject<(() => void) | null> = { current: null };
    const client = createTestQueryClient();
    client.setQueryData(['management-config'], {
      ...TEST_SCALARS_STUB,
      revision: 'preset-r1',
      safe_yaml: 'server:\n  port: 8317\n',
      stored_layout: 'v8',
    });

    function PresetHarness() {
      const draft = useConfigDraft();
      const [partialFilter, setPartialFilter] = React.useState(false);
      const group = CONFIG_GROUPS.find((item) => item.id === 'grp_google_ultra')!;
      saveRef.current = async () => draft.prepareSave()?.confirm();
      discardRef.current = draft.handleDiscardChanges;
      return (
        <>
          <button type="button" onClick={() => setPartialFilter((prev) => !prev)}>
            Toggle partial search
          </button>
          <ConfigGroupPanel group={group} draft={draft} visibleFieldIds={partialFilter ? ['googleUltraClientVersion'] : undefined} onManageApiKeys={() => undefined} />
          <output data-testid="preset-dirty">{String(draft.isDirty)}</output>
        </>
      );
    }

    try {
      renderWithOmc(<PresetHarness />, { client, isStrict: true });
      const trigger = await screen.findByTestId('cfg-google-ultra-preset');
      expect(trigger.textContent).toContain('Apply client preset');

      // Pick OpenCode from an unconfigured block -> fills all 3 fields and marks draft dirty.
      fireEvent.click(trigger);
      const openCodeOption = await screen.findByRole('option', { name: /OpenCode/ });
      expect(openCodeOption.querySelector('.google-ultra-preset-mark [data-remote-image]')).toBeTruthy();
      const ohMyPiOption = screen.getByRole('option', { name: /Oh-My-Pi/ });
      const ohMyPiMark = ohMyPiOption.querySelector('.google-ultra-preset-mark svg[data-mark="oh-my-pi"]');
      expect(ohMyPiMark).toBeTruthy();
      expect(ohMyPiMark?.querySelector('linearGradient')?.id).toBeTruthy();
      fireEvent.click(openCodeOption);

      expect((screen.getByLabelText('Client ID') as HTMLInputElement).value).toBe(openCode.clientId);
      expect((screen.getByLabelText('Client version') as HTMLInputElement).value).toBe(openCode.clientVersion);
      expect((screen.getByTestId('cfg-secret-input-googleUltraClientSecret') as HTMLInputElement).value).toBe(openCode.clientSecret);
      expect(screen.getByTestId('preset-dirty').textContent).toBe('true');
      const selectedTrigger = screen.getByTestId('cfg-google-ultra-preset');
      expect(selectedTrigger.textContent).toContain('OpenCode');
      expect(selectedTrigger.querySelector('.google-ultra-preset-mark [data-remote-image]')).toBeTruthy();

      // Save sends all 3 fields and retains OpenCode match when server returns redacted sentinel.
      const savedOpenCodeYaml = [
        'server:',
        '  port: 8317',
        'oauth:',
        '  providers:',
        '    google-ultra:',
        `      client-id: ${openCode.clientId}`,
        '      client-secret: __OMCPA_UNCHANGED__',
        `      client-version: ${openCode.clientVersion}`,
        '',
      ].join('\n');
      patchSpy.mockResolvedValueOnce({ status: 'ok', revision: 'preset-r2', safe_yaml: savedOpenCodeYaml });
      getScalarsSpy.mockResolvedValueOnce({
        ...TEST_SCALARS_STUB,
        revision: 'preset-r2',
        safe_yaml: savedOpenCodeYaml,
        stored_layout: 'v8',
      });
      await act(async () => { await saveRef.current?.(); });

      expect(patchSpy).toHaveBeenCalledWith(
        [
          {
            path: ['oauth'],
            value: {
              providers: {
                'google-ultra': {
                  'client-id': openCode.clientId,
                  'client-version': openCode.clientVersion,
                  'client-secret': openCode.clientSecret,
                },
              },
            },
          },
        ],
        'preset-r1',
      );
      await waitFor(() => expect(screen.getByTestId('cfg-secret-masked-googleUltraClientSecret')).toBeTruthy());
      expect(screen.getByTestId('preset-dirty').textContent).toBe('false');
      expect(screen.getByTestId('cfg-google-ultra-preset').textContent).toContain('OpenCode');

      // Switching to OpenClaw over a stored secret switches SecretConfigField into replacement mode with OpenClaw's secret.
      const triggerAfterSave = screen.getByTestId('cfg-google-ultra-preset');
      fireEvent.click(triggerAfterSave);
      fireEvent.click(await screen.findByRole('option', { name: /OpenClaw/ }));

      expect((screen.getByLabelText('Client ID') as HTMLInputElement).value).toBe(openClaw.clientId);
      expect((screen.getByLabelText('Client version') as HTMLInputElement).value).toBe(openClaw.clientVersion);
      const replacedSecret = screen.getByTestId('cfg-secret-input-googleUltraClientSecret') as HTMLInputElement;
      expect(replacedSecret.value).toBe(openClaw.clientSecret);
      expect(document.activeElement).not.toBe(replacedSecret);
      expect(screen.getByTestId('preset-dirty').textContent).toBe('true');

      // Discarding restores the masked stored secret and previous OpenCode preset match.
      act(() => { discardRef.current?.(); });
      await waitFor(() => expect(screen.getByTestId('cfg-secret-masked-googleUltraClientSecret')).toBeTruthy());
      expect(screen.getByTestId('cfg-google-ultra-preset').textContent).toContain('OpenCode');
      expect(screen.getByTestId('preset-dirty').textContent).toBe('false');

      // Narrowing the group via search hides the preset selector so hidden fields cannot be mutated silently.
      fireEvent.click(screen.getByRole('button', { name: 'Toggle partial search' }));
      expect(screen.queryByTestId('cfg-google-ultra-preset')).toBeNull();
    } finally {
      patchSpy.mockRestore();
      getScalarsSpy.mockRestore();
      client.clear();
    }
  });

  it('preserves pre-existing negative or >100 Meta max-idle values on focus/blur without dirtying the draft', async () => {
    function MetaPoolHarness() {
      const draft = useConfigDraft();
      const group = CONFIG_GROUPS.find((item) => item.id === 'grp_meta_behavior')!;
      return (
        <>
          <ConfigGroupPanel group={group} draft={draft} onManageApiKeys={() => undefined} />
          <output data-testid="meta-dirty">{String(draft.isDirty)}</output>
          <output data-testid="meta-errors">{String(draft.hasConfigErrors)}</output>
        </>
      );
    }

    for (const initialCount of [-1, 200]) {
      const initialYaml = [
        'upstream:',
        '  meta:',
        '    connection-pool:',
        '      enabled: true',
        `      max-idle-conns-per-host: ${initialCount}`,
        '',
      ].join('\n');
      const client = createTestQueryClient();
      client.setQueryData(['management-config'], {
        ...TEST_SCALARS_STUB,
        revision: `meta-${initialCount}`,
        safe_yaml: initialYaml,
        stored_layout: 'v8',
      });

      const view = renderWithOmc(<MetaPoolHarness />, { client, isStrict: true });
      try {
        const maxIdleInput = (await screen.findByLabelText('Max idle connections per host')) as HTMLInputElement;
        expect(maxIdleInput.value).toBe(String(initialCount));
        expect(screen.getByTestId('meta-dirty').textContent).toBe('false');

        // Tabbing through without editing must not rewrite -1 or 200 or dirty the draft.
        fireEvent.focus(maxIdleInput);
        fireEvent.blur(maxIdleInput);
        expect(maxIdleInput.value).toBe(String(initialCount));
        expect(screen.getByTestId('meta-dirty').textContent).toBe('false');
        expect(screen.getByTestId('meta-errors').textContent).toBe('false');

        // Editing still enforces integer precision (precision: 0) and marks the draft dirty.
        fireEvent.focus(maxIdleInput);
        fireEvent.change(maxIdleInput, { target: { value: '4.6' } });
        fireEvent.blur(maxIdleInput);
        expect(maxIdleInput.value).toBe('5');
        expect(screen.getByTestId('meta-dirty').textContent).toBe('true');
      } finally {
        view.unmount();
        client.clear();
      }
    }
  });

  it('validates and patches routing.cooldown.status-code with 429 placeholder, explicit 0, and clear removal', async () => {
    const initialYaml = 'routing:\n  cooldown:\n    transient-error-cooldown-seconds: 30\n';
    const saved529Yaml = 'routing:\n  cooldown:\n    transient-error-cooldown-seconds: 30\n    status-code: 529\n';
    const savedZeroYaml = 'routing:\n  cooldown:\n    transient-error-cooldown-seconds: 30\n    status-code: 0\n';

    const getScalarsSpy = vi.spyOn(api, 'getConfigScalars')
      .mockResolvedValueOnce({ ...TEST_SCALARS_STUB, revision: 'cd-r2', safe_yaml: saved529Yaml, stored_layout: 'v8' })
      .mockResolvedValueOnce({ ...TEST_SCALARS_STUB, revision: 'cd-r3', safe_yaml: savedZeroYaml, stored_layout: 'v8' })
      .mockResolvedValue({ ...TEST_SCALARS_STUB, revision: 'cd-r4', safe_yaml: initialYaml, stored_layout: 'v8' });
    const patchSpy = vi.spyOn(api, 'patchConfig')
      .mockResolvedValueOnce({ status: 'ok', revision: 'cd-r2', safe_yaml: saved529Yaml })
      .mockResolvedValueOnce({ status: 'ok', revision: 'cd-r3', safe_yaml: savedZeroYaml })
      .mockResolvedValueOnce({ status: 'ok', revision: 'cd-r4', safe_yaml: initialYaml });

    const client = createTestQueryClient();
    client.setQueryData(['management-config'], {
      ...TEST_SCALARS_STUB,
      revision: 'cd-r1',
      safe_yaml: initialYaml,
      stored_layout: 'v8',
    });

    try {
      renderWithOmc(<ConfigServiceDraft groupIds={['grp_proxy_retry']} />, { client, isStrict: true });

      const statusInput = (await screen.findByLabelText('Cooldown status code')) as HTMLInputElement;
      expect(statusInput.value).toBe('');
      expect(statusInput.placeholder).toBe('429');
      expect(screen.getByTestId('service-dirty').textContent).toBe('false');

      // Invalid values (out-of-range, decimal, non-numeric) show an alert and block save.
      for (const bad of ['200', '600', '529.5', 'abc']) {
        fireEvent.change(statusInput, { target: { value: bad } });
        expect(statusInput.getAttribute('aria-invalid')).toBe('true');
        expect(screen.getByRole('alert').textContent).toBe(
          'Cooldown status code must be 0 (default 429) or an integer from 400 to 599',
        );
        expect(screen.getByTestId('service-errors').textContent).toBe('true');
        fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
        expect(patchSpy).not.toHaveBeenCalled();
      }

      // Valid 529 saves routing.cooldown.status-code: 529 while preserving siblings.
      fireEvent.change(statusInput, { target: { value: '529' } });
      expect(statusInput.hasAttribute('aria-invalid')).toBe(false);
      expect(screen.getByTestId('service-errors').textContent).toBe('false');
      fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
      await confirmConfigSave();
      await waitFor(() => expect(patchSpy).toHaveBeenCalledTimes(1));
      expect(patchSpy).toHaveBeenNthCalledWith(
        1,
        [{ path: ['routing', 'cooldown', 'status-code'], value: 529 }],
        'cd-r1',
      );
      await waitFor(() => expect(screen.getByTestId('service-dirty').textContent).toBe('false'));
      expect(statusInput.value).toBe('529');

      // Explicit 0 writes numeric 0.
      fireEvent.change(statusInput, { target: { value: '0' } });
      fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
      await confirmConfigSave();
      await waitFor(() => expect(patchSpy).toHaveBeenCalledTimes(2));
      expect(patchSpy).toHaveBeenNthCalledWith(
        2,
        [{ path: ['routing', 'cooldown', 'status-code'], value: 0 }],
        'cd-r2',
      );
      await waitFor(() => expect(screen.getByTestId('service-dirty').textContent).toBe('false'));
      expect(statusInput.value).toBe('0');

      // Clearing removes routing.cooldown.status-code and restores the 429 placeholder.
      fireEvent.change(statusInput, { target: { value: '' } });
      fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
      await confirmConfigSave();
      await waitFor(() => expect(patchSpy).toHaveBeenCalledTimes(3));
      expect(patchSpy).toHaveBeenNthCalledWith(
        3,
        [{ path: ['routing', 'cooldown', 'status-code'], remove: true }],
        'cd-r3',
      );
      await waitFor(() => expect(screen.getByTestId('service-dirty').textContent).toBe('false'));
      expect(statusInput.value).toBe('');
      expect(statusInput.placeholder).toBe('429');
    } finally {
      getScalarsSpy.mockRestore();
      patchSpy.mockRestore();
      client.clear();
    }
  });
});
