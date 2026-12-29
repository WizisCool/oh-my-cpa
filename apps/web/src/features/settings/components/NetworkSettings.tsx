import { SettingsGroup } from '../../../shared/components/common/SettingsGroup';
import { GitHubTokenRow } from './GitHubTokenRow';
import { OutboundProxyRow } from './OutboundProxyRow';

/** How the deployment reaches the outside: by which route, and as whom. */
export function NetworkSettings() {
  return (
    <SettingsGroup>
      <OutboundProxyRow />
      <GitHubTokenRow />
    </SettingsGroup>
  );
}
