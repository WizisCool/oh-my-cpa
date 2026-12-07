import {
  ApiConnectionOutlined,
  ApiOutlined,
  BarChartOutlined,
  GaugeOutlined,
  ListOutlined,
  NodeIndexOutlined,
  PuzzleOutlined,
  ShopOutlined,
  ToolOutlined,
  AuditOutlined,
  CodeSandboxOutlined,
  ControlOutlined,
  DashboardOutlined,
  DollarOutlined,
  HistoryOutlined,
  InfoCircleOutlined,
  InsightsOutlined,
  KeyOutlined,
  LineChartOutlined,
  LayersOutlined,
  LoginOutlined,
  ProfileOutlined,
  RobotOutlined,
  SettingOutlined,
  TrophyOutlined,
  BlockOutlined,
} from '../icons';
import { PLUGIN_PAGE_ROUTE_PREFIX, type PluginPageEntry } from '../../../features/plugins/components/pluginPages';
import { PluginIcon } from '../../../features/plugins/components/PluginIcon';
import {
  PLUGIN_STATIC_NAV_ITEMS,
  STATIC_NAV_GROUP_SPECS,
  type NavEntry,
  type NavEntrySpec,
  type NavGroup,
} from '../../types/sidebarNav';

export { PLUGIN_PAGE_ROUTE_PREFIX };

const NAV_ENTRY_ICONS: Readonly<Record<string, React.ReactNode>> = {
  '/dashboard': <DashboardOutlined trigger="parent" />,
  '/agent': <RobotOutlined trigger="parent" />,
  '/playground': <CodeSandboxOutlined trigger="parent" />,
  '/model-square': <BlockOutlined trigger="parent" />,
  '/api-connections': <ApiConnectionOutlined trigger="parent" />,
  '/oauth-management': <LoginOutlined trigger="parent" />,
  '/api-keys': <KeyOutlined trigger="parent" />,
  '/routing': <LayersOutlined trigger="parent" />,
  '/insights': <InsightsOutlined trigger="parent" />,
  '/trends': <LineChartOutlined trigger="parent" />,
  '/ranking': <TrophyOutlined trigger="parent" />,
  '/usage/events': <HistoryOutlined trigger="parent" />,
  '/pricing': <DollarOutlined trigger="parent" />,
  '/logs': <ProfileOutlined trigger="parent" />,
  '/audit': <AuditOutlined trigger="parent" />,
  '/plugins': <PuzzleOutlined trigger="parent" />,
  '/plugins/store': <ShopOutlined trigger="parent" />,
  '/config': <ControlOutlined trigger="parent" />,
  '/omc-settings': <SettingOutlined trigger="parent" />,
  '/system': <InfoCircleOutlined trigger="parent" />,
};

/**
 * Each foldable group's mark, drawn on the collapsed rail where a folded group has no page rows to
 * show. It names the kind of page inside, so it is never one of its own pages' icons: the mark
 * would then read as a shortcut to that page rather than as the group.
 */
export const NAV_GROUP_ICONS: Readonly<Record<string, React.ReactNode>> = {
  operate: <GaugeOutlined trigger="parent" />,
  gateway: <NodeIndexOutlined trigger="parent" />,
  observe: <BarChartOutlined trigger="parent" />,
  records: <ListOutlined trigger="parent" />,
  plugins: <ApiOutlined trigger="parent" />,
  control: <ToolOutlined trigger="parent" />,
};

function toNavEntry(spec: NavEntrySpec): NavEntry {
  return {
    key: spec.key,
    labelKey: spec.labelKey,
    icon: NAV_ENTRY_ICONS[spec.key] ?? <ProfileOutlined trigger="parent" />,
  };
}

/**
 * The rail's fixed destinations, derived from `STATIC_NAV_GROUP_SPECS` so the live sidebar and
 * the boot skeleton (`ShellLoading`) share one canonical source of destinations.
 */
export const STATIC_NAV_GROUPS: readonly NavGroup[] = STATIC_NAV_GROUP_SPECS.map((group) => ({
  key: group.key,
  labelKey: group.labelKey,
  items: group.items.map(toNavEntry),
}));

/**
 * The full rail model: the console's own groups plus the plugins group.
 *
 * Plugins are a group of their own: what is installed, the store, and then every page a
 * running plugin registered. A plugin's page is a destination in its own right, so it sits
 * in the navigation beside the console's pages rather than behind the plugin's row. The
 * plugins group sits before Control, so the console's own control surfaces stay last.
 */
export function buildNavGroups(pluginPages: readonly PluginPageEntry[]): NavGroup[] {
  const pluginGroup: NavGroup = {
    key: 'plugins',
    labelKey: 'nav.group.plugins',
    items: [
      ...PLUGIN_STATIC_NAV_ITEMS.map(toNavEntry),
      ...pluginPages.map((page): NavEntry => ({
        key: page.route,
        labelKey: page.navLabel,
        isLiteralLabel: true,
        icon: <PluginIcon className="app-menu-plugin-logo" logo={page.logo} />,
      })),
    ],
  };
  const controlIndex = STATIC_NAV_GROUPS.findIndex((group) => group.key === 'control');
  return [...STATIC_NAV_GROUPS.slice(0, controlIndex), pluginGroup, ...STATIC_NAV_GROUPS.slice(controlIndex)];
}
