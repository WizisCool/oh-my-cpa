import type { ConnectionPoolDraft } from './connectionPool';
import type {
  DisableImageGenerationOverride,
  ProviderConnectionPoolSettings,
  ProviderItem,
} from '../../../shared/types/providers';
import type { ModelOptionsDraft } from './modelOptions';

/**
 * The view models the connection console builds on top of `ProviderItem`.
 *
 * They live here rather than in the page because the drawer, the table and the
 * write paths all speak them: a form row is what the drawer edits, and the list's
 * cached shape is what a confirmed toggle writes back into.
 */

/** The cached shape of the connections list, named because a toggle writes into it. */
export interface ApiConnectionListData {
  providers: ProviderItem[];
  total: number;
}

/** One credential row in the editor's key list. */
export interface FormKeyItem {
  connectionPool?: ConnectionPoolDraft;
  storedConnectionPool?: ProviderConnectionPoolSettings | null;
  disableImageGeneration?: DisableImageGenerationOverride;
  storedDisableImageGeneration?: DisableImageGenerationOverride;
  /** The key's index in the connection row this draft was opened from. */
  storedIndex?: number;
  id: string;
  apiKey?: string;
  accountId?: string;
  /** The trimmed `account-id` stored on this key when the editor opened; undefined for newly added keys. */
  storedAccountId?: string;
  /** Provider default materialized into `accountId` when switching off `openai-compatibility`. */
  inheritedAccountId?: string;
  /** True when the operator explicitly cleared a materialized default before switching back to compatibility. */
  clearedInheritedAccountId?: boolean;
  proxyUrl?: string;
  weight?: number;
  isChanging?: boolean;
}

/** One request header in the editor's header list. */
export interface FormHeaderItem {
  id: string;
  key: string;
  value: string;
}

/** One model entry in the editor's model list. */
export interface FormModelItem {
  id: string;
  name: string;
  alias: string;
  image?: boolean;
  thinking?: {
    levels?: string[];
  };
  options: ModelOptionsDraft;
}
