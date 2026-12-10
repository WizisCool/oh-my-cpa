import type { OAuthRecoveryTarget } from '../../shared/types/oauth';
import { Notice } from '../../shared/components/feedback';
import type { MessageKey } from '../../shared/i18n/catalog';
import React from 'react';
import { useQuery } from '@tanstack/react-query';
import { useNavigate } from 'react-router-dom';
import { Spinner } from '@/shared/components/ui/spinner';
import { Button } from '@/shared/components/ui/button';
import { Textarea } from '@/shared/components/ui/textarea';
import { Checkbox } from '@/shared/components/ui/checkbox';
import {
  ArrowRightOutlined,
  CheckCircleOutlined,
  CloseCircleOutlined,
  CopyOutlined,
  LinkOutlined,
  ReloadOutlined,
  StopOutlined,
} from '../../shared/components/icons';
import { api, describeError } from '../../shared/api/client';
import { useT } from '../../shared/i18n';
import { isDemoMode } from '../../shared/types/demoMode';
import { copyText } from '../../shared/utils/clipboard';
import { ProviderBrandIcon } from '../../shared/components/LobeIcon';
import {
  oauthProviderGroups,
  resolveClaudeOAuthScope,
  resolveGoogleUltraOAuthConfig,
  type OAuthProviderChoice,
  type OAuthProviderGroup,
} from './oauthProviderLogic';
import type { OAuthSessionsController } from './useOAuthSessions';
import styles from './OAuthConnectPanel.module.css';
import { useToast } from '../../shared/components/feedback';
import { AppDrawer } from '../../shared/components/common/AppDrawer';
import { BrandTile } from '../../shared/components/common/BrandTile';
import { FactList } from '../../shared/components/common/FactList';
import { SearchSelect } from '../../shared/components/common/SearchSelect';
import { SectionHeading } from '../../shared/components/common/SectionHeading';
import { InfoHint } from '../../shared/components/common/InfoHint';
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
 * the selected provider header so keyboard and screen-reader users always have the name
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
}) => {
  const t = useT();
  const navigate = useNavigate();
  const toast = useToast();
  const isDemo = isDemoMode();
  const choice = choices.find((candidate) => candidate.id === selectedProviderId);
  const groups = React.useMemo(() => oauthProviderGroups(choices), [choices]);
  const session = selectedProviderId ? sessions.states[selectedProviderId] : undefined;
  const flow = session?.flow ?? choice?.flow;
  const isWaiting = session?.status === 'waiting';
  const isSuccess = session?.status === 'success';
  const isError = session?.status === 'error';
  const hasStarted = Boolean(session?.url || isWaiting || isSuccess || isError);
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

  const startAuthorization = () => {
    if (!choice || isStartBlocked || isGoogleUltraUnconfigured || (target && !isRecoverySupported)) return;
    const selectedProxy = proxyUrl.trim();
    setProxyUrl('');
    void sessions.start(choice.id, selectedProxy || undefined, target ? { ...target, verify: shouldVerify } : undefined);
  };

  const useDefaultRoute = () => {
    if (!choice || isGoogleUltraUnconfigured || (target && !isRecoverySupported)) return;
    setProxyUrl('');
    void sessions.startDefaultRoute(choice.id, target ? { ...target, verify: shouldVerify } : undefined);
  };

  const openPluginPage = () => {
    if (!choice?.pluginPageRoute) return;
    onClose();
    navigate(choice.pluginPageRoute);
  };

  const copyValue = async (value?: string, successKey: MessageKey = 'oauth.link_copied') => {
    if (!value) return;
    if (await copyText(value)) {
      toast.success(t(successKey));
    } else {
      toast.error(t('oauth.copy_failed'));
    }
  };

  const providerOptions = choices.map((candidate) => ({
    value: candidate.id,
    title: candidate.title,
    label: (
      <span className="inline-flex items-center gap-2">
        <ProviderBrandIcon mark={candidate} size={18} />
        <span>{candidate.title}</span>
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
        {!choice ? (
          <>
            <div className={styles['field']}>
              <label className={styles['field-label']} htmlFor="oauth-connect-provider">
                {t('omc.connect_provider')}
              </label>
              <SearchSelect
                label={t('omc.connect_provider')}
                id="oauth-connect-provider"
                disabled={Boolean(target)}
                value={selectedProviderId}
                placeholder={t('omc.connect_provider_placeholder')}
                showSearch={{ optionFilterProp: 'title' }}
                allowClear
                options={providerOptions}
                onChange={(value) => onSelectProvider((value ?? '').trim())}
                style={{ width: '100%' }}
              />
            </div>

            <div className={styles['provider-grid-section']}>
              <SectionHeading title={t('oauth.providers_title')} count={choices.length} />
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
          </>
        ) : (
          <>
            <div className={styles['field']}>
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                <label className={styles['field-label']} htmlFor="oauth-connect-provider">
                  {t('omc.connect_provider')}
                </label>
                {!target && <Button
                  size="sm"
                  variant="link"
                  onClick={() => onSelectProvider('')}
                  style={{ padding: 0 }}
                >
                  {t('omc.change_provider')}
                </Button>}
              </div>
              <SearchSelect
                label={t('omc.connect_provider')}
                id="oauth-connect-provider"
                disabled={Boolean(target)}
                value={selectedProviderId}
                placeholder={t('omc.connect_provider_placeholder')}
                showSearch={{ optionFilterProp: 'title' }}
                allowClear
                options={providerOptions}
                onChange={(value) => onSelectProvider((value ?? '').trim())}
                style={{ width: '100%' }}
              />
            </div>

            <div className={styles['connect-identity']}>
              <BrandTile size={44}>
                <ProviderBrandIcon mark={choice} size={28} />
              </BrandTile>
              <div className={styles['connect-copy']}>
                <div className={styles['connect-title-row']}>
                  <h3 className={styles['connect-title']}>{choice.title}</h3>
                  <ProviderKindTag choice={choice} />
                </div>
                <p className={styles['connect-desc']}>{choice.description}</p>
              </div>
            </div>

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

            {target && <>
              <Notice tone="info" title={t('recovery.target', { name: target.name })} description={t('recovery.target_hint')} />
              {!isRecoverySupported && <Notice tone="warning" title={t('recovery.upgrade_required')} />}
              <Checkbox checked={shouldVerify} disabled={isWaiting || session?.starting || !isRecoverySupported} onCheckedChange={(checked) => setShouldVerify(checked)}>
                {t('recovery.verify_opt_in')}
              </Checkbox>
            </>}
            {!isWaiting && !session?.starting && (
              <div className={styles['field']}>
                <div className={styles['field-heading']}>
                  <label className={`${styles['field-label']} glyph-label`} htmlFor="oauth-connect-proxy">
                    {t('oauth.session_proxy')}
                  </label>
                  <InfoHint content={t('oauth.session_proxy_hint')} target={t('oauth.session_proxy')} />
                </div>
                <SecretInput
                  key={choice.id}
                  id="oauth-connect-proxy"
                  maxLength={4096}
                  value={proxyUrl}
                  onChange={(event) => setProxyUrl(event.target.value)}
                />
              </div>
            )}
            <div className={styles['connect-actions']}>
              {isWaiting && (
                <Button
                  danger
                  icon={<StopOutlined />}
                  loading={session?.cancelling}
                  onClick={() => void sessions.cancel(choice.id)}
                >
                  {t('oauth.cancel_session')}
                </Button>
              )}
              <Button
                variant="primary"
                loading={session?.starting}
                disabled={isWaiting || isStartBlocked || isGoogleUltraUnconfigured || (Boolean(target) && !isRecoverySupported)}
                onClick={startAuthorization}
                data-oauth-start={choice.id}
              >
                {target ? t('recovery.recover') : isSuccess ? t('oauth.login_another') : choice.loginLabel}
              </Button>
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
                <Button variant="link" data-oauth-default-route onClick={useDefaultRoute}>
                  {t('oauth.use_default_route')}
                </Button>
              )}
            </div>

            {hasStarted && (
              <div className={styles['session-panel']}>
                {session?.url && (
                  <div className={styles['step-card']}>
                    <div className={styles['step-header']}>
                      <span className={styles['step-number']}>1</span>
                      <span className={styles['step-title']}>{t('oauth.open_auth_url')}</span>
                    </div>
                    <div className={styles['step-body']}>
                      <div className={styles['auth-url-actions']}>
                        {!isDemo && (
                          <Button
                            variant="primary"
                            icon={<LinkOutlined />}
                            onClick={() => window.open(session.url, '_blank', 'noopener,noreferrer')}
                          >
                            {t('oauth.open_link')}
                          </Button>
                        )}
                        {isDemo && (
                          <Button
                            variant="primary"
                            data-testid="oauth-sandbox-complete"
                            loading={completingSandbox}
                            disabled={completingSandbox || !isWaiting}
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
                        <Button icon={<CopyOutlined />} onClick={() => void copyValue(session.url)}>
                          {t('oauth.copy_link')}
                        </Button>
                      </div>
                      <div className={styles['auth-url-box']}>
                        <Textarea
                          value={session.url}
                          autoSize={{ minRows: 1, maxRows: 3 }}
                          readOnly
                          className={styles['url-textarea']}
                        />
                      </div>
                    </div>
                  </div>
                )}

                {flow === 'manual-callback' && choice.callback && (isWaiting || (isError && (!choice.requiresExplicitCancel || Boolean(session?.url)))) && (
                  <div className={styles['step-card']}>
                    <div className={styles['step-header']}>
                      <span className={styles['step-number']}>2</span>
                      <span className={styles['step-title']}>{t('oauth.callback_label')}</span>
                    </div>
                    <div className={styles['step-body']}>
                      <p className={styles['step-hint']}>
                        {choice.callback.errorKeys.hintKey ? t(choice.callback.errorKeys.hintKey) : t('oauth.callback_hint')}
                      </p>
                      <Textarea
                        id="oauth-callback-url"
                        data-oauth-callback-input
                        value={session?.callbackUrl ?? ''}
                        onChange={(event) => sessions.setCallbackUrl(choice.id, event.target.value)}
                        placeholder={choice.callback.errorKeys.placeholderKey
                          ? t(choice.callback.errorKeys.placeholderKey)
                          : t('oauth.callback_placeholder')}
                        autoSize={{ minRows: 2, maxRows: 4 }}
                      />
                      <div className={styles['callback-actions']}>
                        <Button
                          variant="primary"
                          data-oauth-callback-submit
                          loading={session?.callbackSubmitting}
                          onClick={() => void sessions.submitCallback(choice.id)}
                        >
                          {t('oauth.submit_callback_btn')}
                        </Button>
                        {session?.callbackStatus === 'success' && (
                          <StatusLabel tone="success">{t('oauth.callback_submitted')}</StatusLabel>
                        )}
                        {session?.callbackStatus === 'error' && (
                          <StatusLabel tone="danger">
                            {session.callbackError || t('oauth.callback_failed', { msg: '' })}
                          </StatusLabel>
                        )}
                      </div>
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
                      {session.userCode && (
                        <div className={styles['device-code-row']}>
                          <span className={styles['device-code']} data-oauth-user-code>{session.userCode}</span>
                          <Button icon={<CopyOutlined />} onClick={() => void copyValue(session.userCode, 'common.copied')}>
                            {t('oauth.copy_code')}
                          </Button>
                        </div>
                      )}
                      <div className={styles['device-actions']}>
                        <Button
                          loading={session.checkingDevice}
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
                        <span className={styles['waiting-title']}>{t('oauth.status_waiting_badge')}</span>
                        <span className={styles['waiting-desc']}>{t('oauth.status_waiting')}</span>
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
                    </div>
                  )}
                  {isSuccess && (
                    <div className={styles['status-success-box']}>
                      <CheckCircleOutlined className={styles['success-icon']} />
                      <div className={styles['success-copy']}>
                        <span className={styles['success-title']}>{t('oauth.status_success_badge')}</span>
                        <span className={styles['success-desc']}>{t(target ? 'recovery.complete' : 'oauth.status_success')}</span>
                      </div>
                      <div className={styles['success-actions']}>
                        <Button
                          variant="primary"
                          icon={<ArrowRightOutlined />}
                          onClick={() => onViewCredentials(choice.id)}
                        >
                          {t('oauth.view_auth_files')}
                        </Button>
                      </div>
                    </div>
                  )}
                  {isError && (
                    <div className={styles['status-error-box']}>
                      <div className={styles['error-title-row']}>
                        <CloseCircleOutlined className={styles['error-icon']} />
                        <div className={styles['error-copy']}>
                          <span className={styles['error-title']}>{t('oauth.status_failed')}</span>
                          <span className={styles['error-desc']}>
                            {t('oauth.status_error_badge', { msg: session?.error || '' })}
                          </span>
                        </div>
                      </div>
                      <div>
                        <Button icon={<ReloadOutlined />} disabled={isStartBlocked} data-oauth-retry onClick={startAuthorization}>
                          {t('common.retry')}
                        </Button>
                      </div>
                    </div>
                  )}
                </div>
              </div>
            )}
          </>
        )}
      </div>
    </AppDrawer>
  );
};
