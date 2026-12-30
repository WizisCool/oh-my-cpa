import type { OAuthRecoveryTarget } from '../../shared/types/oauth';
import { Notice, useToast } from '../../shared/components/feedback';
import type { MessageKey } from '../../shared/i18n/catalog';
import React from 'react';
import { useQuery } from '@tanstack/react-query';
import { useNavigate } from 'react-router-dom';
import { Spinner } from '@/shared/components/ui/spinner';
import { Button } from '@/shared/components/ui/button';
import { Field } from '@/shared/components/ui/field';
import { Textarea } from '@/shared/components/ui/textarea';
import { Checkbox } from '@/shared/components/ui/checkbox';
import {
  ArrowRightOutlined,
  CheckCircleOutlined,
  CloseCircleOutlined,
  ExternalLinkOutlined,
  ReloadOutlined,
  StopOutlined,
  WarningOutlined,
} from '../../shared/components/icons';
import { api, describeError } from '../../shared/api/client';
import { useT } from '../../shared/i18n';
import { useIsPhoneViewport } from '../../shared/hooks/useIsPhoneViewport';
import { isDemoMode } from '../../shared/types/demoMode';
import { ProviderBrandIcon } from '../../shared/components/LobeIcon';
import {
  describeOAuthStatusOutcome,
  oauthProviderGroups,
  resolveClaudeOAuthScope,
  resolveGoogleUltraOAuthConfig,
  type OAuthCompletionFeedback,
  type OAuthProviderChoice,
  type OAuthProviderGroup,
} from './oauthProviderLogic';
import type { OAuthSessionsController } from './useOAuthSessions';
import styles from './OAuthConnectPanel.module.css';
import { AppDrawer } from '../../shared/components/common/AppDrawer';
import { BrandTile } from '../../shared/components/common/BrandTile';
import { CopyButton } from '../../shared/components/common/CopyButton';
import { FactList } from '../../shared/components/common/FactList';
import { SearchSelect } from '../../shared/components/common/SearchSelect';
import { SectionHeading } from '../../shared/components/common/SectionHeading';
import { SecretInput } from '../../shared/components/common/SecretInput';
import { StatusLabel } from '../../shared/components/common/StatusLabel';
import { Tag } from '../../shared/components/common/Tag';
import { Tooltip } from '../../shared/components/common/Tooltip';
import { PluginOriginBadge } from '../plugins/components/PluginParts';

const GROUP_TITLES: Record<OAuthProviderGroup, MessageKey> = {
  builtin: 'oauth.group_builtin',
  plugin: 'oauth.group_plugin',
};

/**
 * What kind of publisher a sign-in belongs to, on the card itself.
 *
 * A portal an OMC plugin declares carries the OMC origin badge: compact (logo mark only,
 * with tooltip and accessible label) inside the dense picker tile grid so repeated
 * publisher text does not compete with provider names, and labelled in select options and
 * the recovery header so keyboard and screen-reader users always have the name
 * without hover. Another plugin's portal is plainly a plugin portal. The console's own
 * sign-ins carry no tag: they are the section they sit in.
 */
function ProviderKindTag({ choice, isCompact = false }: { choice: OAuthProviderChoice; isCompact?: boolean }) {
  const t = useT();
  if (choice.isOmcPlugin) return <PluginOriginBadge origin="omc" isCompact={isCompact} />;
  if (choice.group === 'plugin') return <Tag size="small">{t('oauth.plugin_tag')}</Tag>;
  return null;
}

interface OAuthConnectPanelProps {
  recoveryTarget?: OAuthRecoveryTarget;
  isRecoverySupported?: boolean;
  completionWarning?: string;
  completionFeedback?: OAuthCompletionFeedback;
  open: boolean;
  choices: OAuthProviderChoice[];
  selectedProviderId?: string;
  onSelectProvider: (providerId: string) => void;
  onClose: () => void;
  onViewCredentials: (providerId: string) => void;
  sessions: OAuthSessionsController;
}

export const OAuthConnectPanel: React.FC<OAuthConnectPanelProps> = ({
  open,
  choices,
  selectedProviderId,
  onSelectProvider,
  onClose,
  onViewCredentials,
  sessions,
  recoveryTarget,
  isRecoverySupported = false,
  completionWarning,
  completionFeedback,
}) => {
  const t = useT();
  const navigate = useNavigate();
  const toast = useToast();
  const isDemo = isDemoMode();
  const isPhone = useIsPhoneViewport();
  const choice = choices.find((candidate) => candidate.id === selectedProviderId);
  const groups = React.useMemo(() => oauthProviderGroups(choices), [choices]);
  const session = selectedProviderId ? sessions.states[selectedProviderId] : undefined;
  const flow = session?.flow ?? choice?.flow;
  const isWaiting = session?.status === 'waiting';
  const sessionFeedback = React.useMemo(
    () => (session?.status === 'success' ? describeOAuthStatusOutcome(session.outcome, t) : undefined),
    [session?.outcome, session?.status, t],
  );
  const effectiveCompletion: OAuthCompletionFeedback | undefined = completionFeedback
    ?? (completionWarning ? { tone: 'warning', title: completionWarning } : undefined)
    ?? sessionFeedback;
  const hasStickyCompletionIssue = Boolean(
    (completionFeedback && completionFeedback.tone !== 'success') || completionWarning,
  );
  const isCompletionIssue = Boolean(
    (effectiveCompletion && effectiveCompletion.tone !== 'success') || completionWarning,
  );
  // A completion warning or adoption error survives the post-success idle reset.
  const isSuccess = session?.status === 'success' || (session?.status === 'idle' && hasStickyCompletionIssue);
  const isError = session?.status === 'error';
  const isClaude = choice?.id === 'anthropic';
  const isGoogleUltra = choice?.id === 'google-ultra';
  const managementConfigQuery = useQuery({
    queryKey: ['management-config'],
    queryFn: () => api.getConfigScalars(),
    enabled: open && (isClaude || isGoogleUltra),
    staleTime: 60000,
  });
  const claudeScope = React.useMemo(
    () => (isClaude ? resolveClaudeOAuthScope(managementConfigQuery.data?.safe_yaml, session?.url) : undefined),
    [isClaude, managementConfigQuery.data?.safe_yaml, session?.url],
  );
  const googleUltraConfig = React.useMemo(
    () => (isGoogleUltra ? resolveGoogleUltraOAuthConfig(managementConfigQuery.data?.safe_yaml) : undefined),
    [isGoogleUltra, managementConfigQuery.data?.safe_yaml],
  );
  const isGoogleUltraUnconfigured = Boolean(
    isGoogleUltra && !isDemo && googleUltraConfig && !googleUltraConfig.isConfigured,
  );

  const target = session?.recoveryTarget ?? recoveryTarget;
  const isRecoveryComplete = Boolean(target && isSuccess && !isCompletionIssue);
  const [shouldVerify, setShouldVerify] = React.useState(false);
  React.useEffect(() => {
    setShouldVerify((session?.status === 'starting' || session?.status === 'waiting') && target?.verify === true);
  }, [open, selectedProviderId, target?.name, target?.auth_index, target?.verify, session?.status]);
  const [proxyUrl, setProxyUrl] = React.useState('');
  const [completingSandbox, setCompletingSandbox] = React.useState(false);
  React.useEffect(() => {
    setProxyUrl('');
    setCompletingSandbox(false);
  }, [open, selectedProviderId, session?.state]);

  // This boolean records route intent across drawer remounts, never the secret itself.
  const requiresProxyReentry = Boolean(session?.requiresProxyReentry);
  const isStartBlocked = requiresProxyReentry
    && !proxyUrl.trim()
    && !session?.starting
    && !session?.polling
    && !isWaiting;
  const isAuthorizationUnavailable = isGoogleUltraUnconfigured || Boolean(target && !isRecoverySupported);
  let startLabel = choice?.loginLabel;
  if (isError) startLabel = t('common.retry');
  else if (target) startLabel = t('recovery.recover');
  else if (isSuccess) startLabel = t('oauth.login_another');

  const startAuthorization = () => {
    if (!choice || isStartBlocked || isAuthorizationUnavailable) return;
    const selectedProxy = proxyUrl.trim();
    setProxyUrl('');
    void sessions.start(choice.id, selectedProxy || undefined, target ? { ...target, verify: shouldVerify } : undefined);
  };

  const useDefaultRoute = () => {
    if (!choice || isAuthorizationUnavailable) return;
    setProxyUrl('');
    void sessions.startDefaultRoute(choice.id, target ? { ...target, verify: shouldVerify } : undefined);
  };

  const openPluginPage = () => {
    if (!choice?.pluginPageRoute) return;
    onClose();
    navigate(choice.pluginPageRoute);
  };

  const providerOptions = choices.map((candidate) => ({
    value: candidate.id,
    title: candidate.title,
    label: (
      <span className="inline-flex min-w-0 items-center gap-2">
        <ProviderBrandIcon mark={candidate} size={18} />
        <span className="truncate">{candidate.title}</span>
        <ProviderKindTag choice={candidate} />
      </span>
    ),
  }));

  return (
    <AppDrawer
      widthKey="oauth_connect"
      title={t(target ? 'recovery.recover' : 'omc.connect_account')}
      width="wide"
      open={open}
      onClose={onClose}
      className={styles['connect-drawer']}
    >
      <div
        className={styles['connect-panel']}
        data-testid="oauth-connect-panel"
        data-oauth-card={selectedProviderId}
      >
        {!target && (
          <Field
            className="mb-0"
            label={choice ? t('omc.connect_provider') : undefined}
            htmlFor="oauth-connect-provider"
          >
            {!choice && (
              <SectionHeading title={t('oauth.providers_title')} count={choices.length} />
            )}
            <SearchSelect
              label={t('omc.connect_provider')}
              id="oauth-connect-provider"
              aria-describedby={choice?.description ? 'oauth-provider-description' : undefined}
              value={selectedProviderId}
              placeholder={t('omc.connect_provider_placeholder')}
              showSearch={{ optionFilterProp: 'title' }}
              allowClear
              clearLabel={t('af.clear_selection')}
              options={providerOptions}
              onChange={(value) => onSelectProvider((value ?? '').trim())}
              style={{ width: '100%' }}
            />
            {choice?.description && (
              <p id="oauth-provider-description" className={styles['connect-desc']}>{choice.description}</p>
            )}
          </Field>
        )}

        {!choice ? (
          <div className={styles['provider-grid-section']}>
            {groups.map((section) => (
              <section key={section.group} className={styles['provider-group']} aria-labelledby={`oauth-group-${section.group}`}>
                <SectionHeading
                  as="h4"
                  level="label"
                  id={`oauth-group-${section.group}`}
                  title={t(GROUP_TITLES[section.group])}
                  count={section.choices.length}
                />
                <div className={styles['provider-grid']}>
                  {section.choices.map((candidate) => (
                    <Tooltip
                      key={candidate.id}
                      title={candidate.isOmcPlugin ? t('plugin.badge_omc') : undefined}
                      isFocusOnly
                    >
                      <button
                        type="button"
                        className={styles['provider-tile']}
                        data-oauth-card={candidate.id}
                        onClick={() => onSelectProvider(candidate.id)}
                      >
                        <BrandTile size={36}>
                          <ProviderBrandIcon mark={candidate} size={22} />
                        </BrandTile>
                        <div className={styles['tile-copy']}>
                          <div className={styles['tile-title-row']}>
                            <span className={styles['tile-title']}>{candidate.title}</span>
                            <ProviderKindTag choice={candidate} isCompact />
                          </div>
                          <span className={styles['tile-desc']} data-tip={candidate.description} data-tip-overflow="">
                            {candidate.description}
                          </span>
                        </div>
                      </button>
                    </Tooltip>
                  ))}
                </div>
              </section>
            ))}
          </div>
        ) : (
          <>
            {target && (
              <div className={styles['connect-identity']}>
                <BrandTile size={44}>
                  <ProviderBrandIcon mark={choice} size={28} />
                </BrandTile>
                <div className={styles['connect-copy']}>
                  <div className={styles['connect-title-row']}>
                    <h3 className={styles['connect-title']}>{choice.title}</h3>
                    <ProviderKindTag choice={choice} />
                  </div>
                  <p className={styles['connect-desc']}>{isRecoveryComplete ? t('recovery.target', { name: target.name }) : choice.description}</p>
                </div>
              </div>
            )}

            {claudeScope && (
              <div className={styles['scope-summary']} data-testid="claude-oauth-scope">
                <FactList
                  emphasis="quiet"
                  facts={[
                    {
                      key: 'scope',
                      label: t('oauth.anthropic_scope_label'),
                      value: claudeScope.includesCreateApiKey
                        ? t('oauth.anthropic_scope_with_create_key')
                        : t('oauth.anthropic_scope_user_only'),
                    },
                  ]}
                />
                <code className={styles['scope-list']}>{claudeScope.scopeText}</code>
              </div>
            )}

            {isGoogleUltraUnconfigured && googleUltraConfig && (
              <Notice
                tone="warning"
                data-testid="google-ultra-config-notice"
                title={t('oauth.google_ultra_config_required_title')}
                description={t('oauth.google_ultra_config_required_desc', {
                  fields: googleUltraConfig.missingFields.join(', '),
                })}
                action={(
                  <Button
                    size="sm"
                    data-testid="google-ultra-open-config"
                    onClick={() => {
                      onClose();
                      navigate('/config?section=providers&group=grp_google_ultra');
                    }}
                  >
                    {t('oauth.google_ultra_open_config')}
                  </Button>
                )}
              />
            )}

            {target && !isRecoveryComplete && <>
              <Notice tone="info" title={t('recovery.target', { name: target.name })} description={t('recovery.target_hint')} />
              {!isRecoverySupported && <Notice tone="warning" title={t('recovery.upgrade_required')} />}
              <Checkbox checked={shouldVerify} disabled={isWaiting || session?.starting || !isRecoverySupported} onCheckedChange={(checked) => setShouldVerify(checked)}>
                {t('recovery.verify_opt_in')}
              </Checkbox>
            </>}
            {(isWaiting || isError || isSuccess) && (
              <div className={styles['session-panel']}>
                {session?.url && (
                  <div className={styles['step-card']}>
                    <div className={styles['step-header']}>
                      <span className={styles['step-number']}>1</span>
                      <span className={styles['step-title']}>{t('oauth.auth_link')}</span>
                    </div>
                    <div className={styles['step-row']}>
                      <div className={styles['copy-value']}>
                        <code className={styles['auth-url']}>{session.url}</code>
                        <CopyButton text={session.url} label={t('oauth.copy_link')} />
                      </div>
                      {!isDemo ? (
                        <Button
                          variant={isWaiting ? 'primary' : 'secondary'}
                          icon={<ExternalLinkOutlined />}
                          iconPlacement="end"
                          onClick={() => window.open(session.url, '_blank', 'noopener,noreferrer')}
                        >
                          {t('oauth.open_auth_url')}
                        </Button>
                      ) : (
                        <Button
                          variant="primary"
                          data-testid="oauth-sandbox-complete"
                          loading={completingSandbox}
                          disabled={!isWaiting}
                          onClick={() => {
                            if (completingSandbox || !isWaiting) return;
                            setCompletingSandbox(true);
                            const stateToken = session.state ?? '';
                            const callbackBase = choice.id === 'google-ultra'
                              ? 'http://127.0.0.1:8787/oauth2callback'
                              : 'http://localhost:1455/auth/callback';
                            const callbackUrl = `${callbackBase}?code=sandbox-code&state=${encodeURIComponent(stateToken)}`;
                            sessions.setCallbackUrl(choice.id, callbackUrl);
                            void api.handleOAuthCallback({ provider: choice.id, redirect_url: callbackUrl })
                              .then(() => sessions.check(choice.id))
                              .catch((err: unknown) => toast.error(describeError(err)))
                              .finally(() => setCompletingSandbox(false));
                          }}
                        >
                          {t('oauth.sandbox_complete')}
                        </Button>
                      )}
                    </div>
                  </div>
                )}

                {flow === 'manual-callback' && choice.callback && (isWaiting || (isError && session?.url)) && (
                  <div className={styles['step-card']}>
                    <div className={styles['step-header']}>
                      <span className={styles['step-number']}>2</span>
                      <label className={styles['step-title']} htmlFor="oauth-callback-url">{t('oauth.callback_label')}</label>
                    </div>
                    <div className={styles['step-body']}>
                      <p className={styles['step-hint']} id="oauth-callback-hint">
                        {t(choice.callback.errorKeys.hintKey ?? 'oauth.callback_hint')}
                      </p>
                      <div className={styles['step-row']}>
                        <Textarea
                          id="oauth-callback-url"
                          aria-describedby="oauth-callback-hint"
                          data-oauth-callback-input
                          readOnly={session?.callbackSubmitting}
                          value={session?.callbackUrl ?? ''}
                          onChange={(event) => sessions.setCallbackUrl(choice.id, event.target.value)}
                          placeholder={t(choice.callback.errorKeys.placeholderKey ?? 'oauth.callback_placeholder')}
                          autoSize={{ minRows: 1, maxRows: 4 }}
                          autoComplete="off"
                          autoCapitalize="off"
                          spellCheck={false}
                          monospace
                        />
                        <Button
                          data-oauth-callback-submit
                          loading={session?.callbackSubmitting}
                          disabled={session?.cancelling || !session?.callbackUrl.trim()}
                          onClick={() => void sessions.submitCallback(choice.id)}
                        >
                          {t('oauth.submit_callback_btn')}
                        </Button>
                      </div>
                      {session?.callbackStatus === 'success' && (
                        <StatusLabel tone="success">{t('oauth.callback_submitted')}</StatusLabel>
                      )}
                      {session?.callbackStatus === 'error' && (
                        <p className="m-0 wrap-anywhere text-caption text-danger" role="alert">{session.callbackError}</p>
                      )}
                    </div>
                  </div>
                )}

                {flow === 'device' && session?.url && (
                  <div className={styles['step-card']}>
                    <div className={styles['step-header']}>
                      <span className={styles['step-number']}>2</span>
                      <span className={styles['step-title']}>{t('oauth.device_flow_label')}</span>
                    </div>
                    <div className={styles['step-body']}>
                      <p className={styles['step-hint']}>{t('oauth.device_flow_hint')}</p>
                      <div className={styles['step-row']}>
                        {session.userCode && (
                          <div className={styles['copy-value']}>
                            <code className={styles['device-code']} data-oauth-user-code>{session.userCode}</code>
                            <CopyButton text={session.userCode} label={t('oauth.copy_code')} />
                          </div>
                        )}
                        <Button
                          loading={session.checkingDevice}
                          disabled={session.cancelling}
                          onClick={() => void sessions.check(choice.id)}
                        >
                          {t('oauth.check_auth_status')}
                        </Button>
                      </div>
                    </div>
                  </div>
                )}

                <div className={styles['session-status-card']} aria-live="polite">
                  {isWaiting && (
                    <div className={styles['status-waiting-box']}>
                      <Spinner size="sm" />
                      <div className={styles['waiting-copy']}>
                        <span className={styles['waiting-title']}>
                          {t(session.polling ? 'oauth.status_waiting_badge' : 'oauth.status_waiting')}
                        </span>
                        {session?.error && (
                          <span className={styles['waiting-note']} data-oauth-status-read-failure>
                            {session.url ? t('oauth.status_unread', { msg: session.error }) : session.error}
                          </span>
                        )}
                        {/* A cancelled attempt stays waiting, so this is the only state that can
                            show why the cancellation did not take effect. */}
                        {session?.cancelError && (
                          <span className={styles['waiting-note']} data-oauth-cancel-failure>
                            {t('oauth.cancel_failed', { msg: session.cancelError })}
                          </span>
                        )}
                      </div>
                      <Button
                        danger
                        size={isPhone ? 'default' : 'sm'}
                        icon={<StopOutlined />}
                        loading={session.cancelling}
                        onClick={() => void sessions.cancel(choice.id)}
                      >
                        {t('oauth.cancel_session')}
                      </Button>
                    </div>
                  )}
                  {isSuccess && effectiveCompletion?.tone === 'error' && (
                    <div className={styles['status-error-box']} data-oauth-completion-tone="error">
                      <span className="glyph-lead" aria-hidden="true"><CloseCircleOutlined /></span>
                      <div className={styles['status-copy']}>
                        <span className={`${styles['status-title']} glyph-label`}>{effectiveCompletion.title}</span>
                        {effectiveCompletion.detail && (
                          <span className={styles['status-detail']}>{effectiveCompletion.detail}</span>
                        )}
                      </div>
                    </div>
                  )}
                  {isSuccess && effectiveCompletion?.tone === 'warning' && (
                    <div className={styles['status-warning-box']} data-oauth-completion-tone="warning">
                      <span className="glyph-lead" aria-hidden="true"><WarningOutlined /></span>
                      <div className={styles['status-copy']}>
                        <span className={`${styles['status-title']} glyph-label`}>{effectiveCompletion.title}</span>
                        {effectiveCompletion.detail && (
                          <span className={styles['status-detail']}>{effectiveCompletion.detail}</span>
                        )}
                      </div>
                    </div>
                  )}
                  {isSuccess && (!effectiveCompletion || effectiveCompletion.tone === 'success') && (
                    <div className={styles['status-success-box']} data-oauth-completion-tone="success">
                      <CheckCircleOutlined className={styles['success-icon']} />
                      <div className={styles['success-copy']}>
                        <span className={styles['success-title']}>
                          {effectiveCompletion?.title ?? t('oauth.status_success_badge')}
                        </span>
                        {(effectiveCompletion?.detail || target) && (
                          <span className={styles['success-desc']}>
                            {effectiveCompletion?.detail ?? t('recovery.complete')}
                          </span>
                        )}
                      </div>
                    </div>
                  )}
                  {isError && (
                    <div className={styles['status-error-box']}>
                      <span className="glyph-lead" aria-hidden="true"><CloseCircleOutlined /></span>
                      <span className="glyph-label">{session.error || t('oauth.status_failed')}</span>
                    </div>
                  )}
                </div>
              </div>
            )}
            {!isWaiting && (
              <>
                {!isRecoveryComplete && (
                  <Field
                    className="mb-0"
                    label={t('oauth.session_proxy')}
                    htmlFor="oauth-connect-proxy"
                    hint={t('oauth.session_proxy_hint')}
                  >
                    <SecretInput
                      key={choice.id}
                      id="oauth-connect-proxy"
                      placeholder={t('cfg.proxy_url_placeholder')}
                      inputMode="url"
                      maxLength={4096}
                      disabled={session?.starting}
                      value={proxyUrl}
                      onChange={(event) => setProxyUrl(event.target.value)}
                    />
                  </Field>
                )}
                <div className={styles['connect-actions']}>
                  {choice.pluginPageRoute && (
                    <Button
                      disabled={sessions.activeProviders.length > 0}
                      onClick={openPluginPage}
                      data-plugin-connect={choice.id}
                    >
                      {t('oauth.plugin_open_page')}
                    </Button>
                  )}
                  {isStartBlocked && (
                    <Button data-oauth-default-route disabled={isAuthorizationUnavailable} onClick={useDefaultRoute}>
                      {t('oauth.use_default_route')}
                    </Button>
                  )}
                  {!isRecoveryComplete && (
                    <Button
                      variant={isSuccess ? 'secondary' : 'primary'}
                      icon={isError ? <ReloadOutlined /> : undefined}
                      loading={session?.starting}
                      disabled={isStartBlocked || isAuthorizationUnavailable}
                      onClick={startAuthorization}
                      data-oauth-start={choice.id}
                    >
                      {startLabel}
                    </Button>
                  )}
                  {isSuccess && (
                    <Button
                      variant="primary"
                      icon={<ArrowRightOutlined className="rtl-mirror" />}
                      iconPlacement="end"
                      onClick={() => onViewCredentials(choice.id)}
                    >
                      {t('omc.view_credentials')}
                    </Button>
                  )}
                </div>
              </>
            )}
          </>
        )}
      </div>
    </AppDrawer>
  );
};
