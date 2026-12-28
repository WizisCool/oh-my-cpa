import { CredentialRecoveryPanel } from '../src/features/oauth/credentials/CredentialRecoveryPanel';
import type { ManagementAuthFile } from '../src/shared/types/managementAuthFile';
import type { OAuthRecoveryTarget } from '../src/shared/types/oauth';
import React from 'react';
import { useLocation } from 'react-router-dom';
import { useT, makeT } from '../src/shared/i18n';
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { OAuthConnectPanel } from '../src/features/oauth/OAuthConnectPanel';
import { OAuthSessionStrip } from '../src/features/oauth/OAuthSessionStrip';
import { useOAuthSessions } from '../src/features/oauth/useOAuthSessions';
import { builtinOAuthProviderChoices, pluginOAuthProviderChoices, type OAuthProviderChoice } from '../src/features/oauth/oauthProviderLogic';
import { ThemeProvider } from '../src/shared/theme/ThemeContext';
import { installOmcApi, json } from './support/omcApi';
import { renderWithOmc } from './support/render';

const CHOICES: OAuthProviderChoice[] = ['codex', 'anthropic'].map(id => ({
  id, title: id, description: '', iconId: '', flow: 'manual-callback', group: 'builtin', loginLabel: id,
}));

function ConnectWorkspace({ choices = CHOICES, recovery, isRecoverySupported = true }: { choices?: OAuthProviderChoice[]; recovery?: OAuthRecoveryTarget; isRecoverySupported?: boolean } = {}) {
  const [isOpen, setIsOpen] = React.useState(true);
  const [providerId, setProviderId] = React.useState(choices[0].id);
  const location = useLocation();
  const sessions = useOAuthSessions(choices);
  return <>
    <button data-testid="minimize" onClick={() => setIsOpen(false)} />
    <button data-testid="reopen" onClick={() => setIsOpen(true)} />
    <button data-testid="other-provider" onClick={() => setProviderId(current => choices.find(choice => choice.id !== current)?.id ?? current)} />
    <output data-testid="sessions">{JSON.stringify(sessions.states)}</output>
    <output data-testid="location">{location.pathname}</output>
    <OAuthConnectPanel recoveryTarget={recovery} isRecoverySupported={isRecoverySupported} open={isOpen} choices={choices} selectedProviderId={providerId}
      onSelectProvider={setProviderId} onClose={() => setIsOpen(false)} onViewCredentials={() => {}} sessions={sessions} />
  </>;
}

function PluginConnectWorkspace() {
  const choices = pluginOAuthProviderChoices([{
    id: 'workbuddy', configured: true, registered: true, enabled: true, effective_enabled: true,
    supports_oauth: true, oauth_provider: 'workbuddy', config_fields: [],
    pages: [{ path: '/v0/resource/plugins/workbuddy/panel', label: 'Accounts' }],
  }], useT());
  return <ConnectWorkspace choices={choices} />;
}

it('logs in from a plugin with a management page, completes polling and keeps navigation separate', async () => {
  vi.useFakeTimers();
  const server = installOmcApi();
  let shouldFail = false;
  server.on('POST', '/management/oauth/start', () => shouldFail
    ? json({ code: 'cpa_rejected_request', error: 'Plugin login unavailable' }, 400)
    : { url: 'https://auth.example.test/workbuddy', state: 'workbuddy-login' });
  server.on('GET', '/management/oauth/status', () => ({ status: 'ok' }));
  const surface = renderWithOmc(<PluginConnectWorkspace />, { route: '/omc/oauth-management', isStrict: true });
  const start = () => surface.baseElement.querySelector<HTMLButtonElement>('[data-oauth-start="workbuddy"]');
  const pluginPage = () => surface.baseElement.querySelector<HTMLButtonElement>('[data-plugin-connect="workbuddy"]');
  const callback = () => surface.baseElement.querySelector('[data-oauth-callback-input]');
  const session = () => JSON.parse(screen.getByTestId('sessions').textContent!).workbuddy;
  try {
    expect(pluginPage()).toBeTruthy();
    expect(callback()).toBeNull();
    await act(async () => { fireEvent.click(pluginPage()!); });
    expect(screen.getByTestId('location').textContent).toBe('/plugin-pages/workbuddy/0');
    expect(server.writes('/management/oauth/start')).toEqual([]);
    await act(async () => { fireEvent.click(screen.getByTestId('reopen')); });
    await act(async () => { fireEvent.click(start()!); });
    expect(server.writes('/management/oauth/start').map(request => request.body)).toEqual([{ provider: 'workbuddy' }]);
    expect(session().status).toBe('waiting');
    await act(async () => { await vi.advanceTimersByTimeAsync(3000); });
    expect(session().status).toBe('success');

    const failureReason = 'no active GLM Coding Plan or ZCode gift plan';
    server.on('GET', '/management/oauth/status', () => ({ status: 'error', message: failureReason }));
    await act(async () => { fireEvent.click(start()!); });
    expect(session().status).toBe('waiting');
    await act(async () => { await vi.advanceTimersByTimeAsync(3000); });
    expect(session()).toMatchObject({ status: 'error', polling: false, error: failureReason });
    expect(surface.baseElement.textContent).toContain(failureReason);

    shouldFail = true;
    await act(async () => { fireEvent.click(start()!); });
    expect(session().status).toBe('error');
    expect(session().url).toBeUndefined();
    expect(callback()).toBeNull();
    expect(surface.baseElement.textContent).toContain('Plugin login unavailable');
  } finally {
    surface.unmount();
    vi.useRealTimers();
  }
});

it('keeps proxy drafts separate per sign-in and requires reentry or an explicit default route after failure', async () => {
  const proxyURL = 'http://operator:proxy-pass@proxy.example.test:8080';
  const server = installOmcApi();
  server.on('POST', '/management/oauth/start', request => {
    const { provider, proxy_url } = request.body as { provider: string; proxy_url?: string };
    if (provider === 'codex' && proxy_url) return json({ code: 'invalid_oauth_proxy' }, 400);
    return { url: 'https://auth.example.test/authorize', state: provider };
  });
  server.on('GET', '/management/oauth/status', () => ({ status: 'wait' }));
  const surface = renderWithOmc(<ConnectWorkspace />, { route: '/omc/oauth-management', isStrict: true });
  const proxyLabel = makeT('en')('oauth.session_proxy');
  const input = () => screen.getByLabelText<HTMLInputElement>(proxyLabel, { selector: 'input' });
  const start = () => surface.baseElement.querySelector<HTMLButtonElement>('[data-oauth-start]')!;
  try {
    fireEvent.change(input(), { target: { value: proxyURL } });
    fireEvent.click(screen.getByTestId('other-provider'));
    expect(input().value).toBe('');
    fireEvent.change(input(), { target: { value: proxyURL } });
    fireEvent.click(start());
    await waitFor(() => expect(server.writes('/management/oauth/start').map(request => request.body)).toEqual([{ provider: 'anthropic', proxy_url: proxyURL }]));
    await waitFor(() => expect(JSON.parse(screen.getByTestId('sessions').textContent!).anthropic.status).toBe('waiting'));
    fireEvent.click(screen.getByTestId('minimize'));
    fireEvent.click(screen.getByTestId('other-provider'));
    fireEvent.click(screen.getByTestId('reopen'));
    expect(input().value).toBe('');
    fireEvent.change(input(), { target: { value: proxyURL } });
    fireEvent.click(start());
    await waitFor(() => expect(JSON.parse(screen.getByTestId('sessions').textContent!).codex.status).toBe('error'));
    expect(input().value).toBe('');
    expect(start().disabled).toBe(true);
    fireEvent.click(screen.getByRole('button', { name: makeT('en')('oauth.use_default_route') }));
    await waitFor(() => expect(server.writes('/management/oauth/start').map(request => request.body)).toEqual([
      { provider: 'anthropic', proxy_url: proxyURL }, { provider: 'codex', proxy_url: proxyURL }, { provider: 'codex' },
    ]));
    expect(screen.getByTestId('sessions').textContent).not.toContain(proxyURL);
    expect(JSON.stringify(server.state.preferences)).not.toContain(proxyURL);
  } finally { surface.unmount(); }
});

it('keeps targeted recovery pinned across failure/minimizing and verifies credential only after confirmation', async () => {
  const server = installOmcApi();
  let shouldSucceed = false;
  server.on('POST', '/management/oauth/start', () => shouldSucceed
    ? { url: 'https://auth.example.test/authorize', state: 'targeted-state' }
    : json({ code: 'oauth_recovery_upgrade_required', error: 'upgrade required' }, 501));
  server.on('GET', '/management/oauth/status', () => ({ status: 'wait' }));
  server.on('POST', '/management/auth-files/verify', () => ({ status: 'ok', verified: true }));
  const recovery = { name: 'same-account.json', auth_index: 'account-index' };
  const changed = vi.fn();
  const file: ManagementAuthFile = {
    name: 'selected.json', auth_index: 'selected', provider: 'codex', disabled: false, unavailable: false, runtime_only: false,
    success: 0, failed: 0, recovery_supported: true, requires_sign_in: false, renewal_state: 'awaiting_first_renewal',
    recovery_stage: 'loaded', adopted: true, inference_verified: false, renewal_verified: false,
    last_refresh: '2026-11-01T08:30:00Z',
  };
  const surface = renderWithOmc(<>
    <ConnectWorkspace recovery={recovery} />
    <CredentialRecoveryPanel file={file} canEdit onChanged={changed} />
  </>, { route: '/omc/oauth-management' });
  const start = () => surface.baseElement.querySelector<HTMLButtonElement>('[data-oauth-start]')!;
  const verification = () => screen.getByRole('checkbox', { name: /Verify inference after sign-in/ });
  try {
    const recoveryPanel = screen.getByTestId('credential-recovery');
    expect(within(recoveryPanel).getByText('Last refreshed')).toBeTruthy();
    expect(within(recoveryPanel).getByText('2026-11-01 08:30:00')).toBeTruthy();
    expect(verification().getAttribute('aria-checked')).toBe('false');
    fireEvent.click(start());
    await waitFor(() => {
      expect(server.writes('/management/oauth/start').map(request => request.body)).toEqual([{ provider: 'codex', ...recovery, verify: false }]);
      expect(verification().getAttribute('aria-disabled')).not.toBe('true');
    });
    shouldSucceed = true;
    fireEvent.click(verification());
    fireEvent.click(start());
    await waitFor(() => expect(server.writes('/management/oauth/start').map(request => request.body)).toEqual([
      { provider: 'codex', ...recovery, verify: false }, { provider: 'codex', ...recovery, verify: true },
    ]));

    fireEvent.click(screen.getByTestId('minimize'));
    fireEvent.click(surface.baseElement.querySelector('[data-credential-verify]')!);
    const confirmation = await screen.findByRole('alertdialog');
    await act(async () => { fireEvent.click(within(confirmation).getByRole('button', { name: 'Verify inference (uses tokens)' })); });
    await waitFor(() => expect(server.writes('/management/auth-files/verify').map(request => request.body)).toEqual([{ name: 'selected.json', auth_index: 'selected' }]));
    await waitFor(() => expect(changed).toHaveBeenCalledOnce());
  } finally { surface.unmount(); }
});

it('surfaces 409 verification_not_applied as its own warning state on the recovery panel', async () => {
  const t = makeT('en');
  const server = installOmcApi();
  let mode: 'not_applied' | 'verified' | 'deferred_not_applied' | 'sandbox_reset' = 'not_applied';
  let releaseDeferred!: () => void;
  server.on('POST', '/management/auth-files/verify', async () => {
    if (mode === 'deferred_not_applied') {
      await new Promise<void>((resolve) => { releaseDeferred = resolve; });
      return json({ code: 'verification_not_applied', error: 'still cooling' }, 409);
    }
    if (mode === 'sandbox_reset') {
      return json({ code: 'sandbox_reset', error: 'Sandbox was reset during verification' }, 409);
    }
    return mode === 'not_applied'
      ? json({ code: 'verification_not_applied', error: 'verification inference completed, but CPA did not apply it' }, 409)
      : { status: 'ok', verified: true };
  });
  const changed = vi.fn();
  const file: ManagementAuthFile = {
    name: 'cooling.json', auth_index: 'cooling-idx', provider: 'claude', disabled: false, unavailable: true, runtime_only: false,
    success: 0, failed: 1, recovery_supported: true, requires_sign_in: false, renewal_state: 'awaiting_first_renewal',
    recovery_stage: 'quota_blocked', adopted: true, inference_verified: false, renewal_verified: false,
  };
  const siblingFile: ManagementAuthFile = { ...file, name: 'sibling.json', auth_index: 'sibling-idx' };
  let setActiveFile!: (next: ManagementAuthFile) => void;
  function RecoveryHarness() {
    const [activeFile, setFile] = React.useState<ManagementAuthFile>(file);
    setActiveFile = setFile;
    return <CredentialRecoveryPanel file={activeFile} canEdit onChanged={changed} />;
  }
  const surface = renderWithOmc(
    <RecoveryHarness />,
    { route: '/omc/oauth-management', isStrict: true },
  );
  try {
    fireEvent.click(surface.baseElement.querySelector('[data-credential-verify]')!);
    const confirmation = await screen.findByRole('alertdialog');
    await act(async () => {
      fireEvent.click(within(confirmation).getByRole('button', { name: t('recovery.verify') }));
    });
    const notice = await screen.findByTestId('credential-verify-not-applied');
    expect(notice.textContent).toContain(t('recovery.verify_not_applied'));
    expect(notice.textContent).toContain(t('recovery.verify_not_applied_hint'));
    expect(surface.baseElement.textContent).not.toContain('Inference verification failed');
    await waitFor(() => expect(changed).toHaveBeenCalledTimes(1));

    // A later successful verify clears the not-applied notice.
    mode = 'verified';
    fireEvent.click(surface.baseElement.querySelector('[data-credential-verify]')!);
    const secondConfirmation = await screen.findByRole('alertdialog');
    await act(async () => {
      fireEvent.click(within(secondConfirmation).getByRole('button', { name: t('recovery.verify') }));
    });
    await waitFor(() => expect(screen.queryByTestId('credential-verify-not-applied')).toBeNull());
    await waitFor(() => expect(changed).toHaveBeenCalledTimes(2));

    // Switching to another credential while verify is in flight must bind the outcome to
    // the verified credential's mutation target rather than showing it on the new credential.
    mode = 'deferred_not_applied';
    fireEvent.click(surface.baseElement.querySelector('[data-credential-verify]')!);
    const thirdConfirmation = await screen.findByRole('alertdialog');
    fireEvent.click(within(thirdConfirmation).getByRole('button', { name: t('recovery.verify') }));
    await waitFor(() => expect(releaseDeferred).toBeTypeOf('function'));
    await act(async () => { setActiveFile(siblingFile); });
    await act(async () => { releaseDeferred(); });
    await waitFor(() => expect(changed).toHaveBeenCalledTimes(3));
    expect(screen.queryByTestId('credential-verify-not-applied')).toBeNull();

    // sandbox_reset renders localized copy rather than raw English error text.
    mode = 'sandbox_reset';
    fireEvent.click(surface.baseElement.querySelector('[data-credential-verify]')!);
    const fourthConfirmation = await screen.findByRole('alertdialog');
    await act(async () => {
      fireEvent.click(within(fourthConfirmation).getByRole('button', { name: t('recovery.verify') }));
    });
    await waitFor(() => expect(surface.baseElement.textContent).toContain(t('recovery.verify_sandbox_reset')));
  } finally {
    surface.unmount();
  }
});

/**
 * The drawer is not the only place an attempt exists: a session outlives it, so the strip
 * beside the page is where a closed panel's sign-in is answered.
 */
function SessionWorkspace() {
  const sessions = useOAuthSessions(CHOICES);
  return <>
    <button data-testid="start" onClick={() => void sessions.start('codex')} />
    <output data-testid="sessions">{JSON.stringify(sessions.states)}</output>
    <OAuthSessionStrip sessions={sessions} choices={CHOICES} onOpen={() => {}} />
  </>;
}

it('cancels a waiting sign-in from outside the collapsed drawer', async () => {
  const server = installOmcApi();
  server.on('POST', '/management/oauth/start', () => ({ url: 'https://auth.example.test/authorize', state: 'codex-login' }));
  server.on('GET', '/management/oauth/status', () => ({ status: 'wait' }));
  server.on('DELETE', '/management/oauth/session', () => ({ status: 'ok', cancelled: true }));
  const surface = renderWithOmc(<SessionWorkspace />, { route: '/omc/oauth-management' });
  const session = () => JSON.parse(screen.getByTestId('sessions').textContent!).codex;
  try {
    fireEvent.click(screen.getByTestId('start'));
    await waitFor(() => expect(session().status).toBe('waiting'));
    expect(screen.getByTestId('oauth-session-pill')).toBeTruthy();

    await act(async () => { fireEvent.click(surface.baseElement.querySelector('[data-oauth-cancel="codex"]')!); });
    await waitFor(() => expect(server.writes('/management/oauth/session').map(request => request.method)).toEqual(['DELETE']));
    await waitFor(() => expect(session().status).toBe('idle'));
    expect(screen.queryByTestId('oauth-session-pill')).toBeNull();
  } finally { surface.unmount(); }
});

it('keeps a refused cancellation waiting and says so', async () => {
  const server = installOmcApi();
  server.on('POST', '/management/oauth/start', () => ({ url: 'https://auth.example.test/authorize', state: 'codex-login' }));
  server.on('GET', '/management/oauth/status', () => ({ status: 'wait' }));
  // CPA answers that the session is already past cancelling, so a false "cancelled" would
  // hide a sign-in that may still save a credential.
  server.on('DELETE', '/management/oauth/session', () => ({ status: 'ok', cancelled: false }));
  const surface = renderWithOmc(<SessionWorkspace />, { route: '/omc/oauth-management' });
  const session = () => JSON.parse(screen.getByTestId('sessions').textContent!).codex;
  try {
    fireEvent.click(screen.getByTestId('start'));
    await waitFor(() => expect(session().status).toBe('waiting'));
    await act(async () => { fireEvent.click(surface.baseElement.querySelector('[data-oauth-cancel="codex"]')!); });
    await waitFor(() => expect(screen.getByText(makeT('en')('oauth.cancel_refused'))).toBeTruthy());
    expect(session().status).toBe('waiting');
    expect(screen.getByTestId('oauth-session-pill')).toBeTruthy();
  } finally { surface.unmount(); }
});

it('unlocks a pending callback after cancellation fails and the callback settles', async () => {
  const server = installOmcApi();
  server.on('POST', '/management/oauth/start', () => ({ url: 'https://auth.example.test/authorize', state: 'codex-login' }));
  server.on('GET', '/management/oauth/status', () => ({ status: 'wait' }));
  server.on('DELETE', '/management/oauth/session', () => json({ error: 'Cancel failed' }, 502));
  let finish!: (response: Response) => void;
  server.on('POST', '/management/oauth/callback', () => new Promise<Response>((resolve) => { finish = resolve; }));
  const surface = renderWithOmc(<BuiltinConnectWorkspace initialProviderId="codex" />, { route: '/omc/oauth-management' });
  try {
    await act(async () => { fireEvent.click(surface.baseElement.querySelector('[data-oauth-start="codex"]')!); });
    const callback = surface.baseElement.querySelector<HTMLTextAreaElement>('[data-oauth-callback-input]')!;
    fireEvent.change(callback, { target: { value: 'http://localhost:1455/auth/callback?code=first&state=codex-login' } });
    await act(async () => { fireEvent.click(surface.baseElement.querySelector('[data-oauth-callback-submit]')!); });
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: makeT('en')('oauth.cancel_session') })); });
    expect(callback.readOnly).toBe(true);
    await act(async () => { finish(json({ completed: true })); });
    expect(callback.readOnly).toBe(false);
    expect(JSON.parse(screen.getByTestId('sessions').textContent!).codex.status).toBe('waiting');
  } finally { surface.unmount(); }
});

it('shows the active Claude OAuth scope in the connect drawer without adding a toggle there', async () => {
  const t = makeT('en');
  const server = installOmcApi();
  server.on('GET', '/management/config', () => ({
    scalars: {},
    supported_keys: [],
    revision: 'rev-default',
    safe_yaml: 'server:\n  port: 8317\n',
    stored_layout: 'v8',
  }));
  const surface = renderWithOmc(<ConnectWorkspace choices={[CHOICES[1], CHOICES[0]]} />, {
    route: '/omc/oauth-management',
    isStrict: true,
  });
  try {
    const scopeBox = await screen.findByTestId('claude-oauth-scope');
    expect(scopeBox.textContent).toContain(t('oauth.anthropic_scope_with_create_key'));
    expect(scopeBox.textContent).toContain('org:create_api_key');
    expect(within(scopeBox).queryByRole('switch')).toBeNull();

    // Switching to another provider hides the Claude scope summary.
    fireEvent.click(screen.getByTestId('other-provider'));
    await waitFor(() => expect(screen.queryByTestId('claude-oauth-scope')).toBeNull());
  } finally { surface.unmount(); }

  // Explicit opt-out in configuration YAML displays only the five user:* scopes.
  server.on('GET', '/management/config', () => ({
    scalars: {},
    supported_keys: [],
    revision: 'rev-opt-out',
    safe_yaml: 'oauth:\n  providers:\n    claude:\n      oauth-include-create-api-key: false\n',
    stored_layout: 'v8',
  }));
  const optOutSurface = renderWithOmc(<ConnectWorkspace choices={[CHOICES[1]]} />, {
    route: '/omc/oauth-management',
    isStrict: true,
  });
  try {
    const scopeBox = await screen.findByTestId('claude-oauth-scope');
    expect(scopeBox.textContent).toContain(t('oauth.anthropic_scope_user_only'));
    expect(scopeBox.textContent).not.toContain('org:create_api_key');
    expect(scopeBox.textContent).toContain('user:profile');
  } finally { optOutSurface.unmount(); }
});

function BuiltinConnectWorkspace({
  initialProviderId = '',
  recovery,
}: {
  initialProviderId?: string;
  recovery?: OAuthRecoveryTarget;
} = {}) {
  const choices = builtinOAuthProviderChoices(useT());
  const [isOpen, setIsOpen] = React.useState(true);
  const [providerId, setProviderId] = React.useState(initialProviderId);
  const sessions = useOAuthSessions(choices);
  const [completionWarning, setCompletionWarning] = React.useState<string>();
  return <>
    <button data-testid="refresh-failed" onClick={() => setCompletionWarning(makeT('en')('omc.oauth_success_refresh_failed'))} />
    <output data-testid="sessions">{JSON.stringify(sessions.states)}</output>
    <OAuthConnectPanel
      completionWarning={completionWarning}
      recoveryTarget={recovery}
      isRecoverySupported={Boolean(recovery)}
      open={isOpen}
      choices={choices}
      selectedProviderId={providerId || undefined}
      onSelectProvider={setProviderId}
      onClose={() => setIsOpen(false)}
      onViewCredentials={() => {}}
      sessions={sessions}
    />
  </>;
}

it('keeps a late credential refresh warning visible after the completed session resets', async () => {
  vi.useFakeTimers();
  const server = installOmcApi();
  server.on('POST', '/management/oauth/start', () => ({ url: 'https://auth.example.test/authorize', state: 'codex-login' }));
  server.on('GET', '/management/oauth/status', () => ({ status: 'ok' }));
  const surface = renderWithOmc(<BuiltinConnectWorkspace initialProviderId="codex" />, { route: '/omc/oauth-management' });
  try {
    await act(async () => { fireEvent.click(surface.baseElement.querySelector('[data-oauth-start="codex"]')!); });
    await act(async () => { await vi.advanceTimersByTimeAsync(3000 + 9900); });
    expect(JSON.parse(screen.getByTestId('sessions').textContent!).codex.status).toBe('success');
    fireEvent.click(screen.getByTestId('refresh-failed'));
    await act(async () => { await vi.advanceTimersByTimeAsync(100); });
    expect(JSON.parse(screen.getByTestId('sessions').textContent!).codex.status).toBe('idle');
    expect(screen.getByText(makeT('en')('omc.oauth_success_refresh_failed'))).toBeTruthy();
  } finally {
    surface.unmount();
    vi.useRealTimers();
  }
});

it('runs GitHub Copilot device sign-in from the picker and supports targeted device recovery', async () => {
  vi.useFakeTimers();
  const server = installOmcApi();
  let statusResult: { status: string } = { status: 'wait' };
  server.on('POST', '/management/oauth/start', () => ({
    url: 'https://github.com/login/device',
    state: 'copilot-device-state',
    session_id: 'copilot-device-state',
    provider: 'copilot',
    flow: 'device',
    user_code: 'WDJB-MJHT',
    expires_in: 900,
  }));
  server.on('GET', '/management/oauth/status', () => statusResult);
  server.on('DELETE', '/management/oauth/session', () => ({ status: 'ok', cancelled: true }));

  const surface = renderWithOmc(<BuiltinConnectWorkspace />, { route: '/omc/oauth-management', isStrict: true });
  const session = () => JSON.parse(screen.getByTestId('sessions').textContent!).copilot;
  try {
    const tile = surface.baseElement.querySelector<HTMLButtonElement>('[data-oauth-card="copilot"]');
    expect(tile).toBeTruthy();
    expect(tile?.textContent).toContain('GitHub Copilot OAuth');
    await act(async () => { fireEvent.click(tile!); });

    const start = surface.baseElement.querySelector<HTMLButtonElement>('[data-oauth-start="copilot"]');
    expect(start).toBeTruthy();
    expect(start?.textContent).toContain('Start GitHub Copilot sign-in');
    await act(async () => { fireEvent.click(start!); });

    expect(server.writes('/management/oauth/start').map(request => request.body)).toEqual([{ provider: 'copilot' }]);
    expect(session()).toMatchObject({ status: 'waiting', flow: 'device', userCode: 'WDJB-MJHT' });
    expect(surface.baseElement.querySelector('[data-oauth-user-code]')?.textContent).toBe('WDJB-MJHT');
    expect(surface.baseElement.querySelector('[data-oauth-callback-input]')).toBeNull();

    statusResult = { status: 'ok' };
    await act(async () => { await vi.advanceTimersByTimeAsync(3000); });
    expect(session().status).toBe('success');
  } finally {
    surface.unmount();
  }

  // Targeted recovery for an expired Copilot credential reuses the same device-code panel and cancel path.
  statusResult = { status: 'wait' };
  const recovery = { name: 'copilot-42.json', auth_index: 'idx-copilot' };
  const recoverySurface = renderWithOmc(
    <BuiltinConnectWorkspace initialProviderId="copilot" recovery={recovery} />,
    { route: '/omc/oauth-management', isStrict: true },
  );
  const recoverySession = () => JSON.parse(screen.getByTestId('sessions').textContent!).copilot;
  try {
    const start = recoverySurface.baseElement.querySelector<HTMLButtonElement>('[data-oauth-start="copilot"]')!;
    await act(async () => { fireEvent.click(start); });
    expect(server.writes('/management/oauth/start').at(-1)?.body).toEqual({
      provider: 'copilot',
      name: 'copilot-42.json',
      auth_index: 'idx-copilot',
      verify: false,
    });
    expect(recoverySurface.baseElement.querySelector('[data-oauth-user-code]')?.textContent).toBe('WDJB-MJHT');
    expect(recoverySurface.baseElement.querySelector('[data-oauth-callback-input]')).toBeNull();

    const cancel = within(recoverySurface.baseElement).getByRole('button', { name: makeT('en')('oauth.cancel_session') });
    await act(async () => { fireEvent.click(cancel); });
    expect(server.writes('/management/oauth/session').map(request => request.method)).toEqual(['DELETE']);
    expect(recoverySession().status).toBe('idle');
  } finally {
    recoverySurface.unmount();
    vi.useRealTimers();
  }
});

it('uses an icon-only OMC mark tag on OAuth picker tiles and keeps the full label once selected', async () => {
  const t = makeT('en');
  installOmcApi();
  const pluginChoices: OAuthProviderChoice[] = [
    {
      id: 'omc-portal', title: 'Doubao Work', description: 'Plugin portal', iconId: '',
      flow: 'plugin', group: 'plugin', isOmcPlugin: true, pluginId: 'doubao', loginLabel: 'Sign in',
    },
    {
      id: 'community-portal', title: 'Community Portal', description: 'Third-party portal', iconId: '',
      flow: 'plugin', group: 'plugin', isOmcPlugin: false, pluginId: 'other', loginLabel: 'Sign in',
    },
  ];
  function PickerHarness() {
    const [providerId, setProviderId] = React.useState('');
    const sessions = useOAuthSessions(pluginChoices);
    return (
      <ThemeProvider>
        <OAuthConnectPanel
          open
          choices={pluginChoices}
          selectedProviderId={providerId || undefined}
          onSelectProvider={setProviderId}
          onClose={() => {}}
          onViewCredentials={() => {}}
          sessions={sessions}
        />
      </ThemeProvider>
    );
  }
  const surface = renderWithOmc(<PickerHarness />, { route: '/omc/oauth-management', isStrict: true });
  try {
    const omcTile = surface.baseElement.querySelector<HTMLButtonElement>('[data-oauth-card="omc-portal"]')!;
    const compactBadge = omcTile.querySelector<HTMLElement>('[data-plugin-origin="omc"]')!;
    expect(compactBadge).toBeTruthy();
    expect(compactBadge.classList.contains('is-icon-only')).toBe(true);
    expect(compactBadge.textContent?.trim()).toBe('');
    expect(compactBadge.getAttribute('role')).toBe('img');
    expect(compactBadge.getAttribute('aria-label')).toBe(t('plugin.badge_omc'));
    expect(compactBadge.getAttribute('data-tip')).toBe(t('plugin.badge_omc'));

    fireEvent.pointerMove(compactBadge, { pointerType: 'mouse' });
    await waitFor(() => {
      const tip = surface.baseElement.querySelector<HTMLElement>('[data-slot="tooltip"]');
      expect(tip?.textContent).toBe(t('plugin.badge_omc'));
    });

    // Keyboard focus on the OMC tile surfaces the publisher hint for sighted keyboard users.
    const origMatches = omcTile.matches.bind(omcTile);
    omcTile.matches = (selector: string) => (selector === ':focus-visible' ? true : origMatches(selector));
    fireEvent.focus(omcTile);
    await waitFor(() => expect(screen.getByRole('tooltip').textContent).toBe(t('plugin.badge_omc')));
    fireEvent.blur(omcTile);
    omcTile.matches = origMatches;

    const communityTile = surface.baseElement.querySelector<HTMLButtonElement>('[data-oauth-card="community-portal"]')!;
    expect(communityTile.querySelector('[data-plugin-origin]')).toBeNull();
    expect(communityTile.textContent).toContain(t('oauth.plugin_tag'));

    // The selected provider keeps the full origin label.
    await act(async () => { fireEvent.click(omcTile); });
    const badges = [...surface.baseElement.querySelectorAll<HTMLElement>('[data-plugin-origin="omc"]')];
    expect(badges.length).toBeGreaterThan(0);
    expect(badges.every((badge) => !badge.classList.contains('is-icon-only') && badge.textContent?.trim() === t('plugin.badge_omc'))).toBe(true);
  } finally {
    surface.unmount();
  }
});

it('guides operators to Config when Google AI Ultra settings are missing and runs loopback sign-in once configured', async () => {
  const server = installOmcApi();
  server.on('GET', '/management/config', () => ({
    scalars: {},
    supported_keys: [],
    revision: 'rev-missing',
    safe_yaml: 'oauth:\n  providers:\n    google-ultra:\n      client-id: my-client-id\n',
    stored_layout: 'v8',
  }));

  const unconfiguredSurface = renderWithOmc(<BuiltinConnectWorkspace initialProviderId="google-ultra" />, {
    route: '/omc/oauth-management',
    isStrict: true,
  });
  try {
    const notice = await screen.findByTestId('google-ultra-config-notice');
    expect(notice.textContent).toContain('client-secret, client-version');
    const start = unconfiguredSurface.baseElement.querySelector<HTMLButtonElement>('[data-oauth-start="google-ultra"]')!;
    expect(start.disabled).toBe(true);
    expect(screen.getByTestId('google-ultra-open-config')).toBeTruthy();
  } finally {
    unconfiguredSurface.unmount();
  }

  server.on('GET', '/management/config', () => ({
    scalars: {},
    supported_keys: [],
    revision: 'rev-ready',
    safe_yaml: [
      'oauth:',
      '  providers:',
      '    google-ultra:',
      '      client-id: my-client-id',
      '      client-secret: __OMCPA_UNCHANGED__',
      '      client-version: 1.2.3',
      '',
    ].join('\n'),
    stored_layout: 'v8',
  }));
  server.on('POST', '/management/oauth/start', () => ({
    url: 'https://accounts.google.com/o/oauth2/v2/auth?state=ultra-st-1',
    state: 'ultra-st-1',
    session_id: 'ultra-st-1',
    provider: 'google-ultra',
    flow: 'redirect',
  }));
  server.on('GET', '/management/oauth/status', () => ({ status: 'wait' }));
  server.on('POST', '/management/oauth/callback', ({ body }) =>
    (body as { redirect_url: string }).redirect_url.includes('code=expired')
      ? json({ error: 'Authorization code expired' }, 400)
      : { status: 'ok', completed: true });

  const configuredSurface = renderWithOmc(<BuiltinConnectWorkspace initialProviderId="google-ultra" />, {
    route: '/omc/oauth-management',
    isStrict: true,
  });
  const session = () => JSON.parse(screen.getByTestId('sessions').textContent!)['google-ultra'];
  try {
    const start = configuredSurface.baseElement.querySelector<HTMLButtonElement>('[data-oauth-start="google-ultra"]')!;
    await waitFor(() => expect(start.disabled).toBe(false));
    expect(screen.queryByTestId('google-ultra-config-notice')).toBeNull();

    await act(async () => { fireEvent.click(start); });
    expect(server.writes('/management/oauth/start').at(-1)?.body).toEqual({ provider: 'google-ultra' });
    expect(session()).toMatchObject({ status: 'waiting', flow: 'manual-callback', state: 'ultra-st-1' });

    // A stale callback with a mismatched state is refused locally before reaching CPA.
    const callbackInput = configuredSurface.baseElement.querySelector<HTMLTextAreaElement>('[data-oauth-callback-input]')!;
    const submitBtn = configuredSurface.baseElement.querySelector<HTMLButtonElement>('[data-oauth-callback-submit]')!;
    fireEvent.change(callbackInput, { target: { value: 'http://127.0.0.1:8787/oauth2callback?code=c1&state=wrong' } });
    await act(async () => { fireEvent.click(submitBtn); });
    expect(server.writes('/management/oauth/callback')).toHaveLength(0);

    // A rejection belongs to the submitted URL, not the replacement being edited.
    const validCallback = 'http://127.0.0.1:8787/oauth2callback?code=c1&state=ultra-st-1';
    fireEvent.change(callbackInput, { target: { value: validCallback.replace('code=c1', 'code=expired') } });
    await act(async () => { fireEvent.click(submitBtn); });
    expect(session().callbackStatus).toBe('error');
    fireEvent.change(callbackInput, { target: { value: validCallback } });
    expect(session().callbackStatus).toBeUndefined();
    expect(session().callbackError).toBeUndefined();
    await act(async () => { fireEvent.click(submitBtn); });
    expect(server.writes('/management/oauth/callback').at(-1)?.body).toEqual({
      provider: 'google-ultra',
      redirect_url: validCallback,
    });
    expect(session().status).toBe('success');
  } finally {
    configuredSurface.unmount();
  }
});

it('surfaces CPA v8 saved/adopted, saved-not-adopted and adoption-failed outcomes from OAuth status', async () => {
  vi.useFakeTimers();
  const t = makeT('en');
  const server = installOmcApi();
  let statusPayload: Record<string, unknown> = {
    status: 'ok',
    outcome: {
      credential: { name: 'claude-team.json', auth_index: 'idx-claude-1' },
      saved: true,
      adopted: true,
      recovery_stage: 'loaded',
    },
  };
  server.on('POST', '/management/oauth/start', () => ({
    url: 'https://auth.example.test/claude',
    state: 'claude-state-1',
    session_id: 'claude-state-1',
    provider: 'anthropic',
  }));
  server.on('GET', '/management/oauth/status', () => statusPayload);

  const completedOutcomes: unknown[] = [];
  function OutcomeHarness() {
    const choices = builtinOAuthProviderChoices(useT());
    const [feedback, setFeedback] = React.useState<{ tone: 'success' | 'warning' | 'error'; title: string; detail?: string }>();
    const sessions = useOAuthSessions(choices, (_providerId, _recovery, outcome) => {
      completedOutcomes.push(outcome);
      if (outcome?.adopted === false) {
        setFeedback({
          tone: outcome.saved ? 'warning' : 'error',
          title: t(outcome.saved ? 'omc.oauth_success_saved_not_adopted' : 'omc.oauth_success_adoption_failed'),
          detail: outcome.adoption_error,
        });
      }
    }, { shouldNotifyCompletion: false });
    return (
      <OAuthConnectPanel
        open
        choices={choices}
        selectedProviderId="anthropic"
        completionFeedback={feedback}
        onSelectProvider={() => {}}
        onClose={() => {}}
        onViewCredentials={() => {}}
        sessions={sessions}
      />
    );
  }

  const surface = renderWithOmc(<OutcomeHarness />, { route: '/omc/oauth-management', isStrict: true });
  try {
    await act(async () => {
      fireEvent.click(surface.baseElement.querySelector('[data-oauth-start="anthropic"]')!);
    });
    await act(async () => { await vi.advanceTimersByTimeAsync(3000); });
    expect(completedOutcomes).toHaveLength(1);
    expect(completedOutcomes[0]).toMatchObject({
      credential: { name: 'claude-team.json', auth_index: 'idx-claude-1' },
      saved: true,
      adopted: true,
    });
    const adoptedBox = surface.baseElement.querySelector('[data-oauth-completion-tone="success"]');
    expect(adoptedBox?.textContent).toContain(t('omc.oauth_success_adopted'));

    // Saved to storage but not adopted into active runtime surfaces the adoption error and survives idle reset.
    statusPayload = {
      status: 'ok',
      outcome: {
        saved: true,
        adopted: false,
        recovery_stage: 'credential_saved',
        adoption_error: 'Credential saved to storage, but runtime adoption failed',
      },
    };
    await act(async () => {
      fireEvent.click(surface.baseElement.querySelector('[data-oauth-start="anthropic"]')!);
    });
    await act(async () => { await vi.advanceTimersByTimeAsync(3000); });
    const warnBox = surface.baseElement.querySelector('[data-oauth-completion-tone="warning"]');
    expect(warnBox?.textContent).toContain(t('omc.oauth_success_saved_not_adopted'));
    expect(warnBox?.textContent).toContain('Credential saved to storage, but runtime adoption failed');
    await act(async () => { await vi.advanceTimersByTimeAsync(10_500); });
    expect(surface.baseElement.querySelector('[data-oauth-completion-tone="warning"]')?.textContent).toContain(
      'Credential saved to storage, but runtime adoption failed',
    );

    // Adoption failed without saved confirmation renders the error tone and error detail.
    statusPayload = {
      status: 'ok',
      outcome: {
        saved: false,
        adopted: false,
        adoption_error: 'Runtime rejected credential',
      },
    };
    await act(async () => {
      fireEvent.click(surface.baseElement.querySelector('[data-oauth-start="anthropic"]')!);
    });
    await act(async () => { await vi.advanceTimersByTimeAsync(3000); });
    const errBox = surface.baseElement.querySelector('[data-oauth-completion-tone="error"]');
    expect(errBox?.textContent).toContain(t('omc.oauth_success_adoption_failed'));
    expect(errBox?.textContent).toContain('Runtime rejected credential');
  } finally {
    surface.unmount();
  }

  // Targeted recovery with saved:true, adopted:false keeps the retry button and proxy input available after idle reset,
  // while adopted recovery marks recovery complete and hides those controls.
  const recoveryTarget = { name: 'claude-team.json', auth_index: 'idx-claude-1' };
  statusPayload = {
    status: 'ok',
    outcome: {
      saved: true,
      adopted: false,
      recovery_stage: 'credential_saved',
      adoption_error: 'Credential saved to storage, but runtime adoption failed',
    },
  };
  function RecoveryOutcomeHarness() {
    const choices = builtinOAuthProviderChoices(useT());
    const [feedback, setFeedback] = React.useState<{ tone: 'success' | 'warning' | 'error'; title: string; detail?: string }>();
    const sessions = useOAuthSessions(choices, (_providerId, _recovery, outcome) => {
      if (outcome?.adopted === false) {
        setFeedback({
          tone: 'warning',
          title: t('omc.oauth_success_saved_not_adopted'),
          detail: outcome.adoption_error,
        });
      } else {
        setFeedback(undefined);
      }
    }, { shouldNotifyCompletion: false });
    return (
      <OAuthConnectPanel
        open
        choices={choices}
        selectedProviderId="anthropic"
        recoveryTarget={recoveryTarget}
        isRecoverySupported
        completionFeedback={feedback}
        onSelectProvider={() => {}}
        onClose={() => {}}
        onViewCredentials={() => {}}
        sessions={sessions}
      />
    );
  }
  const recoverySurface = renderWithOmc(<RecoveryOutcomeHarness />, { route: '/omc/oauth-management', isStrict: true });
  try {
    await act(async () => {
      fireEvent.click(recoverySurface.baseElement.querySelector('[data-oauth-start="anthropic"]')!);
    });
    await act(async () => { await vi.advanceTimersByTimeAsync(3000); });
    expect(recoverySurface.baseElement.querySelector('[data-oauth-completion-tone="warning"]')?.textContent).toContain(
      t('omc.oauth_success_saved_not_adopted'),
    );
    expect(recoverySurface.baseElement.querySelector('[data-oauth-start="anthropic"]')).toBeTruthy();
    expect(recoverySurface.baseElement.querySelector('#oauth-connect-proxy')).toBeTruthy();

    // After the session resets to idle, warning stays visible and recovery remains retryable.
    await act(async () => { await vi.advanceTimersByTimeAsync(10_500); });
    expect(recoverySurface.baseElement.querySelector('[data-oauth-completion-tone="warning"]')).toBeTruthy();
    expect(recoverySurface.baseElement.querySelector('[data-oauth-start="anthropic"]')).toBeTruthy();
    expect(recoverySurface.baseElement.querySelector('#oauth-connect-proxy')).toBeTruthy();

    // Retrying recovery and succeeding with adopted:true hides retry controls as completed recovery.
    statusPayload = {
      status: 'ok',
      outcome: {
        credential: recoveryTarget,
        saved: true,
        adopted: true,
        recovery_stage: 'loaded',
      },
    };
    await act(async () => {
      fireEvent.click(recoverySurface.baseElement.querySelector('[data-oauth-start="anthropic"]')!);
    });
    await act(async () => { await vi.advanceTimersByTimeAsync(3000); });
    expect(recoverySurface.baseElement.querySelector('[data-oauth-completion-tone="success"]')).toBeTruthy();
    expect(recoverySurface.baseElement.querySelector('[data-oauth-start="anthropic"]')).toBeNull();
    expect(recoverySurface.baseElement.querySelector('#oauth-connect-proxy')).toBeNull();
  } finally {
    recoverySurface.unmount();
    vi.useRealTimers();
  }
});
