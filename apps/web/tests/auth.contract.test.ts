// @vitest-environment node
import { expect, it, vi } from 'vitest';
import { api } from '../src/shared/api/client';

function createStorage() {
  const entries = new Map<string, string>();
  return {
    getItem: (key: string) => entries.get(key) ?? null,
    setItem: (key: string, value: string) => { entries.set(key, value); },
    removeItem: (key: string) => { entries.delete(key); },
    clear: () => entries.clear(),
    values: () => [...entries.values()],
  };
}

it('keeps demo sign-in in the browser, without transmitting or storing the entered password', async () => {
  const sessionStorage = createStorage();
  const localStorage = createStorage();
  vi.stubGlobal('window', { __OMCPA_CONFIG__: { basePath: '/demo', demo: true }, sessionStorage, localStorage });
  const fetch = vi.fn(async () => new Response('{"authenticated":true}'));
  vi.stubGlobal('fetch', fetch);

  expect(await api.getSession()).toEqual({ authenticated: false });
  for (const password of ['', 'first example', '任意文字', '!@#$%^']) {
    expect(await api.login(password)).toEqual({ authenticated: true });
    expect(await api.getSession()).toEqual({ authenticated: true });
    expect([...sessionStorage.values(), ...localStorage.values()]).not.toContain(password);
    await api.logout();
    expect(await api.getSession()).toEqual({ authenticated: false });
  }
  expect(fetch).not.toHaveBeenCalled();
});

it('honors the demo keep-signed-in choice and clears it on sign-out', async () => {
  const sessionStorage = createStorage();
  const localStorage = createStorage();
  vi.stubGlobal('window', { __OMCPA_CONFIG__: { basePath: '/demo', demo: true }, sessionStorage, localStorage });
  vi.stubGlobal('fetch', vi.fn(async () => new Response('{"authenticated":true}')));

  await api.login('anything');
  sessionStorage.clear();
  expect(await api.getSession()).toEqual({ authenticated: false });

  await api.login('anything else', true);
  sessionStorage.clear();
  expect(await api.getSession()).toEqual({ authenticated: true });
  await api.logout();
  expect(await api.getSession()).toEqual({ authenticated: false });
});

it('keeps the demo session in memory if storage reads work but writes fail', async () => {
  const sessionStorage = createStorage();
  const localStorage = createStorage();
  vi.stubGlobal('window', { __OMCPA_CONFIG__: { basePath: '/demo', demo: true }, sessionStorage, localStorage });
  vi.spyOn(sessionStorage, 'setItem').mockImplementation(() => { throw new Error('storage full'); });

  await api.login('anything');
  expect(await api.getSession()).toEqual({ authenticated: true });
  await api.logout();
  expect(await api.getSession()).toEqual({ authenticated: false });
});

it('continues to use the server authentication endpoints outside demo mode', async () => {
  vi.stubGlobal('window', { __OMCPA_CONFIG__: { basePath: '/omc' } });
  const fetch = vi.fn(async (_url: string, _options: RequestInit) => new Response('{"authenticated":true}', { headers: { 'Content-Type': 'application/json' } }));
  vi.stubGlobal('fetch', fetch);

  await api.getSession();
  await api.login('real-management-key', true);
  await api.logout();
  expect(fetch.mock.calls.map(([url]) => url)).toEqual(['/omc/api/auth/session', '/omc/api/auth/login', '/omc/api/auth/logout']);
  expect(fetch.mock.calls[1][1]).toMatchObject({
    method: 'POST',
    credentials: 'same-origin',
    body: JSON.stringify({ password: 'real-management-key', remember: true }),
  });
});
