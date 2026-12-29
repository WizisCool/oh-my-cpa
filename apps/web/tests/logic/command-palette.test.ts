import assert from 'node:assert/strict';
import { test } from 'vitest';
import { commandScore, rankCommands, type Command, type CommandKind } from '../../src/features/command/commandRanking.ts';
import { matchesShortcut, shortcutCaps } from '../../src/shared/keyboard/shortcuts.ts';

const command = (kind: CommandKind, label: string, rest: Partial<Command> = {}): Command => ({
  id: `${kind}:${label}`, kind, label, run: () => undefined, ...rest,
});
const labels = (groups: ReturnType<typeof rankCommands>) => groups.map((group) => [group.kind, ...group.commands.map((entry) => entry.label)]);

test('an empty query lists the pages and actions, a query lists what answers every word', () => {
  const commands = [
    command('page', '配置面板', { keywords: ' config' }),
    command('setting', '请求重试次数', { detail: '网络配置', code: 'routing.retry.request-retry' }),
    command('setting', '最长冷却等待', { detail: '网络配置', code: 'routing.retry.max-retry-interval' }),
    command('credential', 'Claude Pro main', { detail: 'Claude' }),
    command('action', '刷新全部', { keywords: 'refresh reload' }),
  ];
  assert.deepEqual(labels(rankCommands(commands, '  ')), [['page', '配置面板'], ['action', '刷新全部']]);
  // A page answers to its address in English while the console is read in Chinese.
  assert.deepEqual(labels(rankCommands(commands, 'config')), [['page', '配置面板']]);
  assert.deepEqual(labels(rankCommands(commands, 'retry max')), [['setting', '最长冷却等待']]);
  assert.deepEqual(labels(rankCommands(commands, '重试 routing')), [['setting', '请求重试次数']]);
  assert.deepEqual(rankCommands(commands, 'claude zzz'), []);
});

test('the best match leads, and the many settings give way to a record that matches as well', () => {
  const commands = [
    command('setting', 'Claude OS'),
    command('setting', 'Disable Claude cloaking'),
    command('preference', 'Claude theme'),
    command('credential', 'Claude Pro main'),
    command('connection', 'Anthropic Claude'),
  ];
  assert.deepEqual(labels(rankCommands(commands, 'claude')), [
    ['credential', 'Claude Pro main'],
    ['preference', 'Claude theme'],
    ['setting', 'Claude OS', 'Disable Claude cloaking'],
    ['connection', 'Anthropic Claude'],
  ]);
  assert.ok(commandScore({ label: 'Port' }, ['port']) > commandScore({ label: 'Port range' }, ['port']));
});

test('a model is found as people say it, and behind the records an operator manages', () => {
  const commands = [
    command('model', 'claude-opus-5-6', { keywords: 'Anthropic: Claude Opus 5.6' }),
    command('model', 'coding-best', { keywords: 'Anthropic: Claude Opus 5.6 claude-opus-5-6' }),
    command('credential', 'Claude Pro main'),
  ];
  assert.deepEqual(labels(rankCommands(commands, 'opus 5.6')), [['model', 'claude-opus-5-6', 'coding-best']]);
  assert.deepEqual(labels(rankCommands(commands, 'claude')), [['credential', 'Claude Pro main'], ['model', 'claude-opus-5-6', 'coding-best']]);
  assert.deepEqual(rankCommands(commands, ''), []);
});

test('a shortcut matches its own modifiers and prints the platform keys', () => {
  const press = (key: string, held: Partial<Record<'metaKey' | 'ctrlKey' | 'altKey' | 'shiftKey', boolean>> = {}) => (
    { key, metaKey: false, ctrlKey: false, altKey: false, shiftKey: false, ...held } as KeyboardEvent
  );
  assert.equal(matchesShortcut(press('k', { ctrlKey: true }), 'mod+k', false), true);
  assert.equal(matchesShortcut(press('K', { metaKey: true }), 'mod+k', true), true);
  // On a Mac, Control K is the text field's own way to delete to the end of the line.
  assert.equal(matchesShortcut(press('k', { ctrlKey: true }), 'mod+k', true), false);
  assert.equal(matchesShortcut(press('k', { metaKey: true }), 'mod+k', false), false);
  assert.equal(matchesShortcut(press('k'), 'mod+k'), false);
  // Ctrl+J is the browser's own; the bare key must not answer to it.
  assert.equal(matchesShortcut(press('j', { ctrlKey: true }), 'j'), false);
  assert.equal(matchesShortcut(press('/', { shiftKey: true }), '/'), true);
  assert.equal(matchesShortcut(press('ArrowDown', { altKey: true }), 'alt+arrowdown'), true);
  assert.deepEqual(shortcutCaps('mod+k', true), ['⌘', 'K']);
  assert.deepEqual(shortcutCaps('mod+k', false), ['Ctrl', 'K']);
});
