import React from 'react';
import { useQuery } from '@tanstack/react-query';
import { useLocation } from 'react-router-dom';
import { api } from '../../shared/api/client';
import { DEFAULT_SWR_STALE_TIME_MS, QUERY_KEYS } from '../../shared/api/queryKeys';
import { MatchText } from '../../shared/components/common/MatchText';
import { PaletteDialog } from '../../shared/components/common/PaletteDialog';
import {
  CloudOutlined,
  ControlOutlined,
  DesktopOutlined,
  LinkOutlined,
  LoginOutlined,
  MenuFoldOutlined,
  MoonOutlined,
  ReloadOutlined,
  SearchOutlined,
  SunOutlined,
} from '../../shared/components/icons';
import { CredentialMark, ProviderMark } from '../../shared/components/LobeIcon';
import { ModelMark } from '../../shared/components/ModelMark';
import { useProviderBranding } from '../../shared/hooks/useProviderBranding';
import { loadTranslator, useI18n, useT, type TFunc } from '../../shared/i18n';
import type { MessageKey } from '../../shared/i18n/catalog';
import { useTheme } from '../../shared/theme/ThemeContext';
import type { ThemeModePreference } from '../../shared/theme/themePreference';
import { ALL_CONFIG_FIELDS, CONFIG_SECTIONS } from '../../shared/types/configSchema';
import { formatCredentialAccount } from '../../shared/types/credentialIdentity';
import { buildModelSquareEntries } from '../../shared/types/modelSquare';
import { providerDisplayName } from '../../shared/types/providerMetadata';
import { navEntryLabel, type NavGroup } from '../../shared/types/sidebarNav';
import { suppressChunkReload } from '../../shared/utils/chunkRecovery';
import { ACCOUNT_MASK, maskAccountIn } from '../../shared/utils/maskAccount';
import styles from './CommandPalette.module.css';
import { rankCommands, type Command, type CommandKind } from './commandRanking';

export interface CommandPaletteProps {
  isOpen: boolean;
  onClose: () => void;
  navGroups: readonly NavGroup[];
  /** False while CPA cannot be managed: its settings, credentials and connections then lead nowhere. */
  isGatewayReady: boolean;
  onNavigate: (path: string) => void;
  onRefresh: () => void;
  /** Absent where the console has no sidebar to fold. */
  onToggleSidebar?: () => void;
}

const KIND_LABELS: Readonly<Record<CommandKind, MessageKey>> = {
  page: 'command.pages',
  setting: 'nav.config',
  credential: 'nav.auth_files',
  connection: 'nav.api_connections',
  model: 'command.models',
  action: 'command.actions',
};

const THEME_MODES: readonly { mode: ThemeModePreference; labelKey: MessageKey; icon: React.ReactNode }[] = [
  { mode: 'light', labelKey: 'omc.theme_mode_light', icon: <SunOutlined /> },
  { mode: 'dark', labelKey: 'omc.theme_mode_dark', icon: <MoonOutlined /> },
  { mode: 'system', labelKey: 'omc.theme_mode_system', icon: <DesktopOutlined /> },
];

/** The English names, which every reader can search by. Without them the palette still finds the rest. */
function useEnglish(isWanted: boolean): TFunc | undefined {
  const { lang } = useI18n();
  const [english, setEnglish] = React.useState<TFunc>();
  const isNeeded = isWanted && lang !== 'en' && !english;
  React.useEffect(() => {
    if (!isNeeded) return;
    suppressChunkReload(() => loadTranslator('en')).then((translate) => setEnglish(() => translate), () => undefined);
  }, [isNeeded]);
  return english;
}

function useCommands({ isOpen, navGroups, isGatewayReady, onNavigate, onRefresh, onToggleSidebar }: Omit<CommandPaletteProps, 'onClose'>): Command[] {
  const t = useT();
  const { setModePreference } = useTheme();
  const branding = useProviderBranding();
  const { pathname, search } = useLocation();
  const english = useEnglish(isOpen);
  const { data: directory } = useQuery({
    queryKey: QUERY_KEYS.identityDirectory,
    queryFn: ({ signal }) => api.getIdentityDirectory({ signal }),
    staleTime: DEFAULT_SWR_STALE_TIME_MS,
    enabled: isGatewayReady && isOpen,
  });
  const { data: models } = useQuery({
    queryKey: QUERY_KEYS.modelSquare,
    queryFn: ({ signal }) => api.getModelSquare(signal),
    staleTime: DEFAULT_SWR_STALE_TIME_MS,
    enabled: isGatewayReady && isOpen,
    // The palette finds everything else without it.
    meta: { silent: true },
    retry: false,
  });
  const modelEntries = React.useMemo(() => (models ? buildModelSquareEntries(models) : []), [models]);

  return React.useMemo(() => {
    const commands: Command[] = navGroups.flatMap((group) => group.items.map((entry): Command => ({
      id: `page:${entry.key}`,
      kind: 'page',
      label: navEntryLabel(entry, t),
      detail: t(group.labelKey),
      icon: entry.icon,
      keywords: `${entry.key.replace(/[/-]/g, ' ')} ${english ? navEntryLabel(entry, english) : ''}`,
      isInPlace: entry.key === `${pathname}${search}`,
      run: () => onNavigate(entry.key),
    })));
    if (isGatewayReady) {
      const sections = new Map(CONFIG_SECTIONS.map((section) => [section.id, t(section.labelKey)]));
      for (const field of ALL_CONFIG_FIELDS) {
        commands.push({
          id: `setting:${field.id}`,
          kind: 'setting',
          label: t(field.labelKey),
          detail: sections.get(field.sectionId),
          code: field.yamlPath.join('.'),
          icon: <ControlOutlined />,
          keywords: [...(field.keywords ?? []), english?.(field.labelKey)].join(' '),
          run: () => onNavigate(`/config?field=${encodeURIComponent(field.id)}`),
        });
      }
      for (const file of directory?.credentials ?? []) {
        const account = file.email?.trim() || file.project_id?.trim() || '';
        // Named as the OAuth list names it, down to the file name for an account that masks to nothing.
        const masked = account ? formatCredentialAccount(account, file) : file.name;
        const label = file.display_name?.trim() || (masked === ACCOUNT_MASK ? maskAccountIn(file.name, account) : masked);
        const provider = file.oauth_provider || file.provider || file.type || '';
        if (!file.auth_index) continue;
        const target = file.auth_index;
        commands.push({
          id: `credential:${target}`,
          kind: 'credential',
          label,
          detail: providerDisplayName(provider, branding.pluginTitles),
          icon: <CredentialMark credential={{ provider, hint: file.name }} pluginLogos={branding.pluginLogos} size={16} />,
          // The account is searchable by whoever knows it, and stays masked in the list.
          keywords: `${account} ${file.name}`,
          run: () => onNavigate(`/oauth-management?credential=${encodeURIComponent(target)}`),
        });
      }
      for (const provider of directory?.providers ?? []) {
        // An id is a place in CPA's list, which another connection takes when the list changes. One
        // without an auth index cannot be told from its successor, so the palette leads to the list.
        const target = provider.auth_index || provider.auth_indexes?.[0];
        const address = target ? `/api-connections?provider=${encodeURIComponent(target)}` : '/api-connections';
        commands.push({
          id: `connection:${provider.id}`,
          kind: 'connection',
          label: provider.name || provider.upstream_name || provider.id,
          code: provider.prefix,
          icon: <ProviderMark provider={provider} sources={{ providerIcons: directory?.provider_icons, pluginLogos: branding.pluginLogos }} size={16} />,
          keywords: `${provider.family} ${provider.base_url ?? ''}`,
          isInPlace: address === `${pathname}${search}`,
          run: () => onNavigate(address),
        });
      }
      for (const { identity, manufacturer, profiles, routes } of modelEntries) {
        // Only a name that stands for one model can wear that model's mark.
        const sole = profiles.length === 1 ? profiles[0] : undefined;
        commands.push({
          id: `model:${identity}`,
          kind: 'model',
          label: identity,
          detail: manufacturer.name,
          icon: <ModelMark model={identity} fallbackModel={sole?.identity} metadata={sole?.metadata} size={16} />,
          // Found by the name people say and by the models behind an alias, not only as it is called.
          keywords: [...profiles.flatMap(({ metadata }) => [metadata?.name, metadata?.id]), ...routes.map(route => route.upstream_model)].filter(Boolean).join(' '),
          run: () => onNavigate(`/model-square?model=${encodeURIComponent(identity)}`),
        });
      }
      commands.push(
        { id: 'action:sign-in', kind: 'action', label: t('command.sign_in'), icon: <LoginOutlined />, keywords: 'oauth login sign in connect', run: () => onNavigate('/oauth-management?action=connect') },
        { id: 'action:connections', kind: 'action', label: t('command.add_connection'), icon: <CloudOutlined />, keywords: 'add api connection provider key', run: () => onNavigate('/api-connections?action=add') },
        { id: 'action:connect-mcp', kind: 'action', label: t('agent.connect.title'), icon: <LinkOutlined />, keywords: 'mcp connect external agent claude codex gemini cursor', run: () => onNavigate('/agent?panel=connect') },
      );
    }
    commands.push({ id: 'action:refresh', kind: 'action', label: t('header.refresh_all'), icon: <ReloadOutlined />, keywords: 'refresh reload', isInPlace: true, run: onRefresh });
    for (const { mode, labelKey, icon } of THEME_MODES) {
      commands.push({
        id: `action:theme-${mode}`,
        kind: 'action',
        label: t('common.action_on', { action: t('header.theme'), target: t(labelKey) }),
        icon,
        keywords: `theme appearance ${mode}`,
        isInPlace: true,
        run: () => setModePreference(mode),
      });
    }
    if (onToggleSidebar) {
      commands.push({ id: 'action:sidebar', kind: 'action', label: t('command.toggle_sidebar'), icon: <MenuFoldOutlined />, keywords: 'sidebar navigation collapse', isInPlace: true, run: onToggleSidebar });
    }
    return commands;
  }, [branding, directory, english, isGatewayReady, modelEntries, navGroups, onNavigate, onRefresh, onToggleSidebar, pathname, search, setModePreference, t]);
}

/**
 * Finds anything in the console by name and goes there: a page, one CPA setting, a credential, a
 * connection, a model, or something that can be done from anywhere. It adds no destination of its own - each
 * result is an address the console already has - so it is a shorter way to what is known, not one
 * more place to learn.
 */
export function CommandPalette({ isOpen, onClose, ...sources }: CommandPaletteProps) {
  const t = useT();
  const commands = useCommands({ isOpen, ...sources });
  const [query, setQuery] = React.useState('');
  // What an input method is still composing, shown in the box but not searched: half a syllable
  // matches nothing, and the list would empty and fill again under every character.
  const [composing, setComposing] = React.useState<string>();
  const [activeId, setActiveId] = React.useState<string>();
  const listRef = React.useRef<HTMLDivElement>(null);
  const inputRef = React.useRef<HTMLInputElement>(null);
  const listId = React.useId();
  // A command that moves the reader on hands focus to where it led; one that acts in place, and
  // leaving empty-handed, return it to where they were.
  const hasMovedOn = React.useRef(false);

  const [wasOpen, setWasOpen] = React.useState(isOpen);
  if (wasOpen !== isOpen) {
    setWasOpen(isOpen);
    if (isOpen) {
      setQuery('');
      setComposing(undefined);
      setActiveId(undefined);
    }
  }
  React.useEffect(() => {
    if (isOpen) hasMovedOn.current = false;
  }, [isOpen]);

  const groups = React.useMemo(() => rankCommands(commands, query), [commands, query]);
  const flat = React.useMemo(() => groups.flatMap((group) => group.commands), [groups]);
  const activeIndex = Math.max(0, flat.findIndex((command) => command.id === activeId));
  const active = flat[activeIndex];
  const optionId = (command: Command) => `${listId}-${command.id}`;

  const scrollToTop = () => { if (listRef.current) listRef.current.scrollTop = 0; };
  const moveTo = (index: number) => {
    const next = flat[(index + flat.length) % flat.length];
    if (!next) return;
    setActiveId(next.id);
    const element = document.getElementById(optionId(next));
    // The first row brings its group's caption with it.
    if (flat[0] === next) scrollToTop();
    else element?.scrollIntoView({ block: 'nearest' });
  };
  const search = (text: string) => {
    setComposing(undefined);
    if (text === query) return;
    setQuery(text);
    setActiveId(undefined);
    scrollToTop();
  };
  const run = (command: Command | undefined) => {
    if (!command) return;
    hasMovedOn.current = !command.isInPlace;
    onClose();
    command.run();
  };

  return (
    <PaletteDialog
      open={isOpen}
      onClose={onClose}
      title={t('command.title')}
      initialFocus={inputRef}
      shouldReturnFocus={() => !hasMovedOn.current}
      data-testid="command-palette"
    >
      <div className={styles.field}>
        <SearchOutlined aria-hidden="true" className={styles['field-icon']} />
        <input
          ref={inputRef}
          className={styles.input}
          role="combobox"
          aria-expanded
          aria-controls={listId}
          aria-activedescendant={active ? optionId(active) : undefined}
          aria-label={t('command.title')}
          autoComplete="off"
          autoCorrect="off"
          spellCheck={false}
          placeholder={t('command.placeholder')}
          value={composing ?? query}
          onChange={(event) => {
            if ((event.nativeEvent as InputEvent).isComposing) setComposing(event.target.value);
            else search(event.target.value);
          }}
          onCompositionEnd={(event) => search(event.currentTarget.value)}
          onKeyDown={(event) => {
            // While an input method composes, the arrows and Enter are its own.
            if (event.nativeEvent.isComposing) return;
            if (event.key === 'ArrowDown') moveTo(activeIndex + 1);
            else if (event.key === 'ArrowUp') moveTo(activeIndex - 1);
            else if (event.key === 'Enter') run(active);
            else return;
            event.preventDefault();
          }}
        />
      </div>
      <div ref={listRef} id={listId} role="listbox" aria-label={t('command.title')} className={styles.list}>
        {groups.map((group) => (
          <div key={group.kind} role="group" aria-labelledby={`${listId}-${group.kind}`}>
            <div id={`${listId}-${group.kind}`} className={styles.caption}>{t(KIND_LABELS[group.kind])}</div>
            {group.commands.map((command) => (
              <div
                key={command.id}
                id={optionId(command)}
                role="option"
                aria-selected={command === active}
                className={styles.option}
                data-active={command === active || undefined}
                // Moving the pointer chooses; rows scrolling under a resting pointer do not.
                onPointerMove={() => { if (command !== active) setActiveId(command.id); }}
                onClick={() => run(command)}
              >
                <span className={styles.icon} aria-hidden="true">{command.icon}</span>
                <span className={styles.label}><MatchText text={command.label} query={query} /></span>
                {query && command.detail && <span className={styles.detail}>{command.detail}</span>}
                {command.code && <code className={styles.code}><MatchText text={command.code} query={query} /></code>}
              </div>
            ))}
          </div>
        ))}
        {groups.length === 0 && <p className={styles.empty}>{t('command.empty')}</p>}
      </div>
    </PaletteDialog>
  );
}
