import { screen } from '@testing-library/react';
import { expect, it } from 'vitest';
import { RequestRow, type RequestRowProps } from '../src/features/usage/components/RequestRow';
import { TokenDisplayProvider } from '../src/shared/types/tokenDisplayContext';
import { indexCredentialFiles } from '../src/shared/types/usageEventIdentity';
import type { UsageEvent } from '../src/shared/types/usageEvents';
import { installOmcApi } from './support/omcApi';
import { renderWithOmc } from './support/render';

/** A canonical 20-glyph mask, which the row's own re-masking leaves unchanged. */
const KEY_MASK = 'sk-relay••••••••4321';

const pluginLogos = { zai: 'https://cdn.example.test/zai.svg' };
const pluginTitles = new Map([['zai', 'Z.ai']]);

function renderRow(event: UsageEvent, props: Partial<RequestRowProps> = {}) {
  installOmcApi({ preferences: { omc_models_view: 'model', omc_request_model_icons: false } });
  return renderWithOmc(
    <TokenDisplayProvider>
      <RequestRow event={event} credentials={new Map()} onOpen={() => undefined} onToggleSelect={() => undefined} {...props} />
    </TokenDisplayProvider>,
  );
}

it('names a file-backed API-key credential by its file, without an OAuth badge', () => {
  const { container } = renderRow(
    {
      id: 1,
      timestamp_ms: 1_800_000_000_000,
      provider: 'zai',
      auth_type: 'apikey',
      auth_index: 'auth-zai',
      model: 'example-model',
      tokens: { total: 2, input: 1, output: 1 },
    } as UsageEvent,
    {
      credentials: indexCredentialFiles([{ name: 'zai-operator.json', auth_index: 'auth-zai', provider: 'zai', type: 'apikey' }]),
      pluginLogos,
      pluginTitles,
    },
  );

  expect(screen.getByText('Z.ai')).toBeTruthy();
  expect(container.querySelector('.req-provider-credential')?.textContent).toBe('zai-operator.json');
  expect(container.querySelector('.req-badge-oauth')).toBeNull();
  expect(container.querySelector('.req-badge-unresolved')).toBeNull();
});

it('draws an archived API-key record its mask once', () => {
  const archived = {
    auth_index: 'key-archived',
    kind: 'apikey' as const,
    provider_key: 'openai-compatible-relay',
    provider_name: 'Relay',
    key_mask: KEY_MASK,
  };
  const { container } = renderRow(
    {
      id: 2,
      timestamp_ms: 1_800_000_000_000,
      provider: 'openai-compatible-relay',
      auth_type: 'apikey',
      auth_index: 'key-archived',
      provider_key_mask: KEY_MASK,
      model: 'example-model',
      tokens: { total: 2, input: 1, output: 1 },
    } as UsageEvent,
    {
      archive: { archivedCredentials: new Map([[archived.auth_index, archived]]) },
    },
  );

  expect(screen.getByText('Relay')).toBeTruthy();
  const lines = [...container.querySelectorAll('.req-provider-credential')].map((line) => line.textContent);
  expect(lines).toEqual([KEY_MASK]);
});
