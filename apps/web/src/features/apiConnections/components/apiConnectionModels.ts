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

/**
 * Explicit operator intent for one key's `account-id` across protocol switches and saves:
 * - `unchanged`: still matches the value loaded from CPA (or blank on a new native key)
 * - `inherit`: inherits the `openai-compatibility` provider default (omitted on save)
 * - `set`: operator explicitly entered a non-empty value
 * - `clear`: operator explicitly cleared the key's account ID (preserved across family switches)
 */
export type FormKeyAccountIdAction = 'unchanged' | 'inherit' | 'set' | 'clear';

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
  /** Explicit operator intent for `accountId` across edits and protocol switches. */
  accountIdAction?: FormKeyAccountIdAction;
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

/** Settled model-inference probe outcome displayed inline on one key card. */
export interface KeyProbeResult {
  status: 'ok' | 'error';
  model?: string;
  statusCode?: number;
  latencyMs?: number;
  error?: string;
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
