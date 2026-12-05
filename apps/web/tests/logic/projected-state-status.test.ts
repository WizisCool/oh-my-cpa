import { describe, expect, it } from 'vitest';
import { QueryClient } from '@tanstack/react-query';
import { applyAuthoritativeSafeSnapshot } from '../../src/shared/hooks/useEventSource';
import type { ProviderItem } from '../../src/shared/types/providers';

/**
 * A grouped connection is drawn as one row, but the live snapshot reports status
 * per credential. The row may only read as off when every member is off, or a
 * single disabled key would hide the enabled ones behind a switched-off row.
 */
describe('authoritative provider status', () => {
  const row = (id: string, disabled: boolean, members?: string[]): ProviderItem =>
    ({ id, disabled, ...(members ? { connection_member_ids: members } : {}) }) as ProviderItem;

  const apply = (providers: ProviderItem[], statuses: { id: string; disabled: boolean }[]) => {
    const queryClient = new QueryClient();
    queryClient.setQueryData(['management-providers', false], { providers, version: 1 });
    applyAuthoritativeSafeSnapshot(queryClient, {
      version: 2,
      scalars: {},
      supported_keys: [],
      revision: '',
      auth_files: [],
      auth_file_statuses: [],
      provider_statuses: statuses,
    } as never, 2);
    return queryClient.getQueryData<{ providers: ProviderItem[] }>(['management-providers', false])?.providers ?? [];
  };

  it('reads a grouped row as off only when every member is off', () => {
    const [group, single] = apply(
      [row('codex-0', false, ['codex-0', 'codex-1']), row('claude-0', true)],
      [
        { id: 'codex-0', disabled: true },
        { id: 'codex-1', disabled: false },
        { id: 'claude-0', disabled: false },
      ],
    );
    expect(group.disabled).toBe(false);
    expect(single.disabled).toBe(false);
  });

  it('leaves a row alone when the snapshot does not describe all of it', () => {
    const [group] = apply(
      [row('codex-0', false, ['codex-0', 'codex-1'])],
      [{ id: 'codex-0', disabled: true }],
    );
    expect(group.disabled).toBe(false);
  });
});
