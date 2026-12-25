import React from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link } from 'react-router-dom';
import { Input } from '@/shared/components/ui/input';
import { Segmented } from '@/shared/components/ui/segmented';
import { cn } from '@/shared/lib/utils';
import { CopyButton } from '../../shared/components/common/CopyButton';
import { FactList } from '../../shared/components/common/FactList';
import type { Fact } from '../../shared/components/common/FactList';
import { SettingRow } from '../../shared/components/common/SettingRow';
import { StatusLabel } from '../../shared/components/common/StatusLabel';
import type { StatusTone } from '../../shared/components/common/StatusLabel';
import { CodeSandboxOutlined } from '../../shared/components/icons';
import { LobeIcon } from '../../shared/components/LobeIcon';
import { CodeBlock } from '../../shared/components/workspace/ModelMarkdown';
import workspace from '../../shared/components/workspace/Workspace.module.css';
import { useVisibleNow } from '../../shared/hooks/useVisibleNow';
import { languageLocale, useI18n } from '../../shared/i18n';
import type { MessageKey } from '../../shared/i18n/catalog';
import { getAppConfig } from '../../shared/types/config';
import { toBrowserTime } from '../../shared/types/serverClock';
import { formatTimeAgo } from '../../shared/utils/format';
import { getMCPOverview } from './api';
import {
  CONNECT_CLIENTS, CONNECT_PROFILES, CONNECT_TRANSPORTS, connectSnippet, consoleUrl, DEFAULT_BINARY_PATH, isInsecureOrigin, profileEndpoint, schemaTokens,
} from './connect';
import type { ConnectClient, ConnectProfile, ConnectTransport } from './connect';
import styles from './AgentPage.module.css';

/**
 * Each client by its own name and mark. A client configured with plain JSON is any MCP client, so it
 * carries the protocol's; Paseo has no mark in the icon set.
 */
const CLIENTS: Record<ConnectClient, { label: string; icon: React.ReactNode }> = {
  claude: { label: 'Claude Code', icon: <LobeIcon iconId="ClaudeCode" size={18} /> },
  codex: { label: 'Codex', icon: <LobeIcon iconId="Codex" size={18} /> },
  gemini: { label: 'Gemini CLI', icon: <LobeIcon iconId="GeminiCLI" size={18} /> },
  cursor: { label: 'Cursor', icon: <LobeIcon iconId="Cursor" size={18} /> },
  paseo: { label: 'Paseo', icon: <CodeSandboxOutlined /> },
  json: { label: 'JSON', icon: <LobeIcon iconId="MCP" size={18} variant="mono" /> },
};

const TRANSPORT_LABELS: Record<ConnectTransport, string> = { http: 'Streamable HTTP', stdio: 'stdio' };

/** The path is about the operator's machine and this sitting, so it lasts as long as the tab. */
const BINARY_PATH_KEY = 'omc.agent.connect.binary';

function readBinaryPath(): string {
  try {
    return window.sessionStorage.getItem(BINARY_PATH_KEY) ?? '';
  } catch {
    return '';
  }
}

function writeBinaryPath(path: string) {
  try {
    window.sessionStorage.setItem(BINARY_PATH_KEY, path);
  } catch {
    // The field still works; it is only forgotten with the page.
  }
}

export interface ExternalAgentGuideProps {
  isDemo: boolean;
}

/**
 * How a program other than this page reaches the same capabilities, and what it last did here.
 *
 * Three choices make the snippet and none depends on another: which client reads it, how the client
 * reaches the console, and which tools it is given. The address and every snippet are built from
 * where the operator is reading this, so what is copied is the deployment's real endpoint behind its
 * real base path rather than an example to edit. The management key is never drawn: the console does
 * not hold it, and the snippets name the environment variable to read it from wherever the client
 * allows.
 */
export const ExternalAgentGuide = React.memo(function ExternalAgentGuide({ isDemo }: ExternalAgentGuideProps) {
  const { t, lang } = useI18n();
  const nowMS = useVisibleNow();
  const [client, setClient] = React.useState<ConnectClient>('claude');
  const [transport, setTransport] = React.useState<ConnectTransport>('http');
  const [profile, setProfile] = React.useState<ConnectProfile>('standard');
  const [binaryPath, setBinaryPath] = React.useState(readBinaryPath);
  const overview = useQuery({
    queryKey: ['agent-mcp'],
    queryFn: ({ signal }) => getMCPOverview(signal),
    enabled: !isDemo,
    refetchInterval: 15_000,
    retry: false,
  });
  const { basePath } = getAppConfig();
  const origin = window.location.origin;
  const endpoint = profileEndpoint(origin, basePath, profile);
  const snippet = connectSnippet({ client, transport, profile, origin, basePath, binaryPath, keyPlaceholder: t('agent.connect.key_placeholder') });

  const status: { tone: StatusTone; label: MessageKey } = isDemo
    ? { tone: 'neutral', label: 'agent.connect.status.demo' }
    : overview.isError
      ? { tone: 'danger', label: 'agent.connect.status.failed' }
      : isInsecureOrigin(origin)
        ? { tone: 'warn', label: 'agent.connect.status.insecure' }
        : overview.data
          ? { tone: 'success', label: 'agent.connect.status.ready' }
          : { tone: 'neutral', label: 'agent.connect.status.checking' };
  const compact = React.useMemo(() => new Intl.NumberFormat(languageLocale(lang), { maximumFractionDigits: 1, numberingSystem: lang === 'fa' ? 'latn' : undefined }), [lang]);
  const profileCost = (name: ConnectProfile) => {
    const summary = overview.data?.profiles.find(item => item.name === name);
    if (!summary) return '—';
    return t('agent.connect.profile.cost', { count: summary.tool_count, tokens: compact.format(schemaTokens(summary.approx_schema_bytes) / 1000) });
  };

  const data = overview.data;
  const activity: Fact[] = data ? [
    {
      key: 'activity',
      label: t('agent.connect.activity'),
      value: data.last_mcp_activity_at_ms
        ? (
          <span className={styles['connect-activity']}>
            {data.last_mcp_action && <code>{data.last_mcp_action}</code>}
            <span>{formatTimeAgo(toBrowserTime(data.last_mcp_activity_at_ms), nowMS, t)}</span>
          </span>
        )
        : t('agent.connect.activity.none'),
    },
    {
      key: 'pending',
      label: t('agent.connect.pending'),
      value: data.pending_approvals > 0
        ? <Link to="/audit?category=agent">{t('agent.connect.pending.review', { count: data.pending_approvals })}</Link>
        : '0',
    },
    { key: 'resources', label: t('agent.connect.resources'), value: data.resource_count },
    { key: 'templates', label: t('agent.connect.templates'), value: data.resource_templates },
    { key: 'prompts', label: t('agent.connect.prompts'), value: data.prompt_count },
  ] : [];

  return (
    <div className={workspace['panel']} data-testid="agent-connect">
      <div className={styles['connect']}>
        <div className={styles['connect-head']}>
          <StatusLabel tone={status.tone} data-testid="agent-connect-status">{t(status.label)}</StatusLabel>
          <p className={workspace['field-hint']}>{t(isDemo ? 'agent.connect.demo' : isInsecureOrigin(origin) ? 'agent.connect.insecure' : 'agent.connect.hint')}</p>
        </div>

        <div className={styles['connect-endpoint']}>
          <code data-testid="agent-connect-endpoint">{endpoint}</code>
          <CopyButton text={endpoint} label={t('agent.connect.copy_endpoint')} />
        </div>

        <section className={styles['connect-section']}>
          <h3 className={styles['connect-label']}>{t('agent.connect.client')}</h3>
          <div className={styles['connect-clients']} role="radiogroup" aria-label={t('agent.connect.client')}>
            {CONNECT_CLIENTS.map(value => (
              <button
                key={value}
                type="button"
                role="radio"
                aria-checked={client === value}
                className={cn(styles['connect-client'], client === value && styles['is-selected'])}
                onClick={() => setClient(value)}
              >
                <span className={styles['connect-client-icon']} aria-hidden="true">{CLIENTS[value].icon}</span>
                <span className={cn(styles['connect-client-label'], 'glyph-label is-clipped')}>{CLIENTS[value].label}</span>
              </button>
            ))}
          </div>
        </section>

        <section className={styles['connect-section']}>
          <h3 className={styles['connect-label']}>{t('agent.connect.profile')}</h3>
          <div className={styles['connect-clients']} role="radiogroup" aria-label={t('agent.connect.profile')}>
            {CONNECT_PROFILES.map(value => (
              <button
                key={value}
                type="button"
                role="radio"
                aria-checked={profile === value}
                className={cn(styles['connect-client'], styles['connect-profile'], profile === value && styles['is-selected'])}
                onClick={() => setProfile(value)}
              >
                <span>{t(`agent.connect.profile.${value}`)}</span>
                <span className={styles['connect-profile-cost']}>{profileCost(value)}</span>
              </button>
            ))}
          </div>
        </section>

        <section className={styles['connect-section']}>
          <SettingRow
            label={t('agent.connect.transport')}
            hint={t('agent.connect.transport.hint')}
            control={(
              <Segmented
                size="sm"
                aria-label={t('agent.connect.transport')}
                value={transport}
                onChange={setTransport}
                options={CONNECT_TRANSPORTS.map(value => ({ value, label: TRANSPORT_LABELS[value] }))}
              />
            )}
          />
          {transport === 'stdio' && (
            <>
              <SettingRow
                label={t('agent.connect.binary')}
                controlId="agent-connect-binary"
                controlWidth="long"
                control={(
                  <Input
                    id="agent-connect-binary"
                    className={styles['connect-path']}
                    spellCheck={false}
                    placeholder={DEFAULT_BINARY_PATH}
                    value={binaryPath}
                    onChange={event => { setBinaryPath(event.target.value); writeBinaryPath(event.target.value); }}
                  />
                )}
              />
              <SettingRow
                label={<code>OMCPA_SERVER_URL</code>}
                control={<code className={styles['connect-value']}>{consoleUrl(origin, basePath)}</code>}
              />
            </>
          )}
        </section>

        <section className={styles['connect-section']}>
          <h3 className={styles['connect-label']}>
            {snippet.location
              ? t('agent.connect.where.file', { path: snippet.location })
              : t(client === 'claude' ? 'agent.connect.where.terminal' : client === 'paseo' ? 'agent.connect.where.paseo' : 'agent.connect.where.json')}
          </h3>
          <div data-testid="agent-connect-snippet">
            <CodeBlock lang={snippet.lang} block>{snippet.code}</CodeBlock>
          </div>
          <p className={workspace['field-hint']}>{t(snippet.isKeyFromEnvironment ? 'agent.connect.key.environment' : 'agent.connect.key.literal')}</p>
        </section>

        {activity.length > 0 && (
          <section className={styles['connect-section']}>
            <h3 className={styles['connect-label']}>{t('agent.connect.live')}</h3>
            <FactList facts={activity} emphasis="quiet" testId="agent-connect-live" />
          </section>
        )}

        <section className={styles['connect-section']}>
          <h3 className={styles['connect-label']}>{t('agent.connect.notes')}</h3>
          <ul className={styles['connect-notes']}>
            <li>{t('agent.connect.notes.key')}</li>
            <li>{t('agent.connect.notes.approval')}</li>
            <li>{t('agent.connect.notes.scope')}</li>
          </ul>
        </section>
      </div>
    </div>
  );
});
