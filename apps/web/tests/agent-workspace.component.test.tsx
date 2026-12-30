import { Profiler, type ReactNode } from 'react';
import { ThreadPrimitive, useAuiState } from '@assistant-ui/react';
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { expect, test, vi } from 'vitest';
import { ApprovalCard } from '../src/features/agent/interrupts/ApprovalCard';
import { AgentMessage } from '../src/features/agent/AgentMessage';
import type { AgentEvent } from '../src/features/agent/conversation/protocol';
import { applyAgentEvent, EMPTY_FRAME } from '../src/features/agent/conversation/runReducer';
import { AgentRuntimeProvider } from '../src/features/agent/runtime';
import type { Conversation, Operation, Trace } from '../src/features/agent/state';
import { AgentRunContext } from '../src/features/agent/tools/AgentViewContext';
import type { AgentRunControls } from '../src/features/agent/useAgentRun';
import { ThemeProvider } from '../src/shared/theme/ThemeContext';
import { createRunStore } from '../src/shared/components/workspace/runStore';
import { RECENT_MODELS_STORAGE_KEY } from '../src/shared/components/workspace/recentModels';
import { ReasoningEffortPicker } from '../src/shared/components/workspace/ReasoningEffortPicker';
import { TargetChip } from '../src/shared/components/workspace/TargetChip';
import { renderWithOmc } from './support/render';

const operation = (extra: Partial<Operation> = {}): Operation => ({
  id: 'op', capability: 'secret_provision', permission: 'write', status: 'pending',
  preview: { target: 'openai', changes: { before: 'a', after: 'b', key: 'name' } },
  result: { status: 'pending' } as Operation['result'],
  ...extra,
});

test('an approval is given from inside the card by key, and only once its secret is typed', async () => {
  const respond = vi.fn(async () => undefined);
  renderWithOmc(<><button type="button">outside</button><ApprovalCard operation={operation({ human_input: 'secret' })} respond={respond} /></>);
  const field = document.querySelector<HTMLInputElement>('#secret-op')!;
  const press = (target: Element) => fireEvent.keyDown(target, { key: 'Enter', ctrlKey: true });

  field.focus();
  press(field);
  expect(respond).not.toHaveBeenCalled();

  fireEvent.change(field, { target: { value: 'sk-1' } });
  screen.getByText('outside').focus();
  press(document.activeElement!);
  expect(respond).not.toHaveBeenCalled();

  field.focus();
  press(field);
  await waitFor(() => expect(respond).toHaveBeenCalledExactlyOnceWith({ approved: true, text: 'sk-1' }));
});

test('an approval counts its last minute down and refuses to be allowed once expired', () => {
  vi.useFakeTimers();
  try {
    renderWithOmc(<ApprovalCard operation={operation({ permission: 'destructive', expires_at_ms: Date.now() + 61_500 })} respond={async () => undefined} />);
    const expiry = () => screen.getByTestId('agent-authorization-expiry');
    const allow = () => screen.getByTestId('agent-authorization-actions').querySelector<HTMLButtonElement>('button:last-of-type')!;
    expect(expiry().hasAttribute('data-urgent')).toBe(false);
    act(() => { vi.advanceTimersByTime(10_000); });
    expect(expiry().hasAttribute('data-urgent')).toBe(true);
    expect(expiry().textContent).toMatch(/5\d/);
    act(() => { vi.advanceTimersByTime(60_000); });
    expect(allow().disabled).toBe(true);
  } finally {
    vi.useRealTimers();
  }
});

const trace: Trace = { id: 'old', name: 'usage_analyze', arguments: '{}', round: 1, started_at_ms: 1000, ended_at_ms: 2000, result: { status: 'success' } };
const conversation: Conversation = {
  id: 'c', revision: 1, model: 'm', client_key_fingerprint: 'fp', omitted: 0,
  turns: [{ id: 'settled', user: 'before', reply: 'done', status: 'success', traces: [trace], parts: [{ type: 'tool', trace_id: 'old' }, { type: 'text', content: 'done' }] }],
};

/** The transcript over a run driven by hand, with the commits each message took. */
function renderRun() {
  const live = createRunStore(applyAgentEvent, EMPTY_FRAME);
  const commits: Record<string, number> = {};
  const Counted = ({ children }: { children: ReactNode }) => {
    const index = useAuiState(state => state.message.index);
    return <Profiler id={String(index)} onRender={id => { commits[id] = (commits[id] ?? 0) + 1; }}>{children}</Profiler>;
  };
  const run: AgentRunControls = {
    live, isRunning: true, pendingMessage: 'now', pendingImages: [], isResuming: false, errorCode: '', startedAtMS: Date.now(), replacedTurnID: '',
    send: async () => undefined, resume: async () => undefined, stop: () => undefined, clearError: () => undefined,
  };
  const view = { live, isRunning: true, startedAtMS: run.startedAtMS, model: 'm', stored: new Map([['old', trace]]), turns: new Map([['settled', [trace]]]) };
  renderWithOmc(
    <ThemeProvider><AgentRunContext.Provider value={view}>
      <AgentRuntimeProvider
        runtimeRef={{ current: undefined }}
        conversation={conversation}
        run={run}
        isDisabled={false}
        isSendDisabled={false}
        attachments={{ accept: '', add: async () => { throw new Error('unused'); }, send: async () => { throw new Error('unused'); }, remove: async () => undefined }}
        takeSendOptions={() => ({ turnID: '', files: '' })}
        onRejected={() => undefined}
        onDecided={() => undefined}
      >
        <ThreadPrimitive.Root><ThreadPrimitive.Messages>{() => <Counted><AgentMessage /></Counted>}</ThreadPrimitive.Messages></ThreadPrimitive.Root>
      </AgentRuntimeProvider>
    </AgentRunContext.Provider></ThemeProvider>,
    { route: '/agent' },
  );
  const emit = (...events: object[]) => act(async () => {
    for (const event of events) live.dispatch(event as AgentEvent);
    live.flush();
  });
  return { emit, commits };
}

const head = () => within(within(screen.getByTestId('agent-running')).getByTestId('agent-ledger')).getAllByRole('button')[0];
const isOpen = () => head().getAttribute('aria-expanded') === 'true';
const startCall = (id: string) => ({ type: 'TOOL_CALL_START', toolCallId: id, toolCallName: 'quota_analyze', metadata: { round: 1, started_at_ms: Date.now() } });
const answer = [{ type: 'TEXT_MESSAGE_START', messageId: 'a', role: 'assistant' }, { type: 'TEXT_MESSAGE_CONTENT', messageId: 'a', delta: 'Quota is fine.' }];

test('a ledger folds once the answer moves past it, unless the reader has opened or closed it', async () => {
  const { emit } = renderRun();
  await emit({ type: 'RUN_STARTED', threadId: 'c', runId: 'r' }, startCall('k1'));
  await waitFor(() => expect(isOpen()).toBe(true));
  await emit(...answer);
  await waitFor(() => expect(isOpen()).toBe(false));

  fireEvent.click(head());
  expect(isOpen()).toBe(true);
  await emit({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'a', delta: ' More.' });
  expect(isOpen()).toBe(true);
});

test('a streaming run commits nothing in the turns already settled', async () => {
  const { emit, commits } = renderRun();
  await emit({ type: 'RUN_STARTED', threadId: 'c', runId: 'r' }, startCall('k1'), ...answer);
  await waitFor(() => expect(screen.getByTestId('agent-running').textContent).toContain('Quota is fine.'));
  const settled = commits['1'];
  const running = commits['3'];
  for (let index = 0; index < 5; index += 1) await emit({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'a', delta: ` ${index}` });
  await waitFor(() => expect(screen.getByTestId('agent-running').textContent).toContain('0 1 2 3 4'));
  expect(commits['3']).toBeGreaterThan(running);
  expect(commits['1']).toBe(settled);
});

test('reasoning whose summary comes at the end says so while it lasts, and for how long it did', async () => {
  const { emit } = renderRun();
  const now = vi.spyOn(Date, 'now').mockReturnValue(Date.now());
  try {
    await emit({ type: 'RUN_STARTED', threadId: 'c', runId: 'r' }, { type: 'REASONING_MESSAGE_START', messageId: 't', role: 'reasoning' });
    await waitFor(() => expect(screen.getByTestId('agent-running').textContent).toContain('Thinking'));
    now.mockReturnValue(Date.now() + 42_000);
    await emit({ type: 'REASONING_MESSAGE_CONTENT', messageId: 't', delta: 'Compare the windows.' });
    await waitFor(() => expect(screen.getByTestId('agent-running').textContent).toContain('Compare the windows.'));
    await emit(...answer);
    await waitFor(() => expect(head().textContent).toContain('42'));
  } finally {
    now.mockRestore();
  }
});

test('TargetChip groups models by maker with clean icon+name rows and filters by maker or name', async () => {
  const onModelChange = vi.fn();
  const models = [
    'custom-alias',
    'aistudio/gemini-3.5-flash-lite',
    'gemini-4-neon',
    'gemini-2.5-pro',
    'claude-sonnet-4-6',
    'claude-opus-4-6',
    'gpt-5.4',
    'gpt-5-codex',
    'deepseek-v4.1-flash',
  ].map(id => ({ id, call_point: id, vision: 'unknown' }));
  const keys = [{
    index: 0,
    key: 'sk-***main',
    fingerprint: 'legacy-main',
    usage_fingerprint: 'fp-main',
    length: 24,
    alias: 'Main',
    alias_version: 1,
  }];
  window.localStorage.setItem(RECENT_MODELS_STORAGE_KEY, JSON.stringify(['deepseek-v4.1-flash']));
  try {
    renderWithOmc(
      <TargetChip
        keys={keys}
        models={models}
        fingerprint="fp-main"
        model="gemini-4-neon"
        isKeysLoading={false}
        isModelsLoading={false}
        isDisabled={false}
        onFingerprintChange={() => undefined}
        onModelChange={onModelChange}
        onRefresh={() => undefined}
      />,
    );
    fireEvent.click(screen.getByTestId('target-chip'));
    const popover = await screen.findByTestId('target-popover');
    const groups = () => within(popover).getAllByRole('group');
    const groupNames = () => groups().map(group => {
      const labelledBy = group.getAttribute('aria-labelledby');
      return labelledBy ? document.getElementById(labelledBy)?.textContent ?? '' : '';
    });
    expect(groups()).toHaveLength(6);
    expect(groupNames().slice(1, 5)).toEqual(['Google', 'Anthropic', 'OpenAI', 'DeepSeek']);
    expect(within(groups()[0]).getAllByRole('option').map(option => option.textContent)).toEqual(['deepseek-v4.1-flash']);
    expect(within(groups()[5]).getAllByRole('option').map(option => option.textContent)).toEqual(['custom-alias']);

    const googleGroup = groups()[1];
    expect(within(googleGroup).getAllByRole('option').map(option => option.textContent)).toEqual([
      'gemini-4-neon',
      'aistudio/gemini-3.5-flash-lite',
      'gemini-2.5-pro',
    ]);

    const search = within(popover).getByRole('textbox');
    fireEvent.change(search, { target: { value: 'anthropic' } });
    expect(groupNames()).toEqual(['Anthropic']);
    const opus = within(popover).getByRole('option', { name: 'claude-opus-4-6' });
    fireEvent.click(opus);
    expect(onModelChange).toHaveBeenCalledExactlyOnceWith('claude-opus-4-6');
  } finally {
    window.localStorage.removeItem(RECENT_MODELS_STORAGE_KEY);
  }
});

test('ReasoningEffortPicker lists minimal without ultra and edits custom strings in a second view', async () => {
  const onChange = vi.fn();
  const { rerender } = renderWithOmc(<ReasoningEffortPicker value="" onChange={onChange} />);
  fireEvent.click(screen.getByTestId('effort-chip'));
  const popover = await screen.findByTestId('effort-popover');

  const values = within(popover).getAllByRole('option').map(option => option.getAttribute('data-value'));
  expect(values).toEqual(['', 'none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max']);

  const customTrigger = within(popover).getByTestId('effort-custom-trigger');
  expect(customTrigger.hasAttribute('data-active')).toBe(false);
  fireEvent.click(customTrigger);

  const input = within(popover).getByTestId('effort-custom-input');
  const apply = within(popover).getByTestId('effort-custom-apply') as HTMLButtonElement;
  expect(apply.disabled).toBe(true);

  fireEvent.change(input, { target: { value: '自定义' } });
  expect(apply.disabled).toBe(true);
  expect(within(popover).getByRole('alert')).toBeTruthy();

  fireEvent.change(input, { target: { value: ` ${'a'.repeat(65)} ` } });
  expect(apply.disabled).toBe(true);
  expect(within(popover).getByRole('alert')).toBeTruthy();

  fireEvent.change(input, { target: { value: '  auto  ' } });
  expect(apply.disabled).toBe(false);
  expect(within(popover).queryByRole('alert')).toBeNull();
  // Enter in the custom input must not be intercepted by ComposerPicker's search-box shortcut.
  expect(fireEvent.keyDown(input, { key: 'Enter' })).toBe(true);
  fireEvent.submit(within(popover).getByTestId('effort-custom-form'));
  expect(onChange).toHaveBeenCalledExactlyOnceWith('auto');

  rerender(<ReasoningEffortPicker value="auto" onChange={onChange} />);
  expect(screen.getByTestId('effort-chip').textContent).toContain('auto');
  fireEvent.click(screen.getByTestId('effort-chip'));
  const reopened = await screen.findByTestId('effort-popover');
  const activeCustom = within(reopened).getByTestId('effort-custom-trigger');
  expect(activeCustom.getAttribute('data-active')).toBe('true');
  expect(activeCustom.textContent).toContain('auto');

  fireEvent.click(activeCustom);
  expect((within(reopened).getByTestId('effort-custom-input') as HTMLInputElement).value).toBe('auto');
  fireEvent.click(within(reopened).getByTestId('effort-custom-back'));
  fireEvent.click(within(reopened).getByRole('option', { name: /minimal/i }));
  expect(onChange).toHaveBeenLastCalledWith('minimal');
});
