import type { ManagementOAuthModelAlias } from './managementOAuthModelAlias';
import type { ProviderErrorRule } from './providers';

export interface ManagementAuthFileRequestBucket {
  time?: string;
  success: number;
  failed: number;
}

export interface ManagementQuotaObservation {
  observed_at?: string;
  signals?: Record<string, string>;
}

export const MANAGEMENT_RENEWAL_STATES = [
  'sign_in_required',
  'expired_sign_in_required',
  'retry_scheduled',
  'awaiting_first_renewal',
  'renewal_verified',
  'disabled',
] as const;

export type ManagementRenewalState = (typeof MANAGEMENT_RENEWAL_STATES)[number];

export const MANAGEMENT_RECOVERY_STAGES = [
  'sign_in_required',
  'credential_saved',
  'quota_blocked',
  'loaded',
  'inference_verified',
  'renewal_verified',
] as const;

export type ManagementRecoveryStage = (typeof MANAGEMENT_RECOVERY_STAGES)[number];

export interface ManagementAuthFileModel {
  id: string;
  display_name?: string;
}

export interface ManagementAuthFile {
  recovery_supported?: boolean;
  requires_sign_in?: boolean;
  renewal_state?: ManagementRenewalState;
  recovery_stage?: ManagementRecoveryStage;
  access_token_expires_at?: string;
  next_refresh_after?: string;
  last_refresh?: string;
  adopted?: boolean;
  inference_verified?: boolean;
  renewal_verified?: boolean;
  refresh_error?: { code?: string; http_status?: number };
  next_action?: 'sign_in';
 siwc_status?: 'off' | 'valid' | 'invalid';
  siwc_bind_supported?: boolean;
  use_siwc?: boolean;
  siwc_bound?: boolean;
  siwc_expires_at?: string;
  name: string;
  auth_index?: string;
  type?: string;
  provider?: string;
  /** The login entry that issued the credential, when its plugin declares several and the gateway reports it. */
  oauth_provider?: string;
  status?: string;
  status_message?: string;
  tos_appeal_url?: string;
  tos_appeal_url_text?: string;
  disabled: boolean;
  unavailable: boolean;
  runtime_only: boolean;
  email?: string;
  project_id?: string;
  success: number;
  failed: number;
  recent_requests?: ManagementAuthFileRequestBucket[];
  quota?: ManagementQuotaObservation;
  model_quotas?: Record<string, ManagementQuotaObservation>;
  models?: ManagementAuthFileModel[];
  priority?: number;
  weight?: number;
  note?: string;
  /** The operator's own name for the credential, kept by Oh My CPA rather than CPA. */
  display_name?: string;
  /** The stored name's version; a rename quotes it back, and 0 means unnamed. */
  display_name_version?: number;
}

export interface ManagementAuthFilesResponse {
  files: ManagementAuthFile[];
  total: number;
}

export interface ManagementAuthFileMutationFailure {
  name: string;
  error?: string;
}

export interface ManagementAuthFileMutationResponse {
  status: string;
  disabled?: boolean;
  uploaded?: number;
  deleted?: number;
  files?: string[];
  failed?: ManagementAuthFileMutationFailure[];
  file?: ManagementAuthFile;
  fields?: ManagementAuthFileSafeFields;
}

export interface ManagementAuthFileSafeFields {
  /** Codex-only configured switch, not binding material or local validity. */
  use_siwc?: boolean;
  name: string;
  priority?: number;
  weight?: number;
  prefix?: string;
  proxy_url?: string;
  /** Existing request headers can be replaced or removed without reading their values. */
  header_names?: string[];
  expired?: string;
  disable_cooling: boolean;
  websockets: boolean;
  /** Codex-only: convert plain HTTP /v1/responses calls onto the upstream WebSocket transport. */
  http_to_websockets?: boolean;
  using_api: boolean;
  note?: string;
  excluded_models?: string[];
  /** Absent when the credential inherits the retry count. */
  request_retry?: number;
  /** The credential's own error rules, which replace its channel's while the list is not empty. */
  request_scoped_errors?: ProviderErrorRule[];
  /** The credential's own model aliases, resolved before its provider's. */
  model_aliases?: ManagementOAuthModelAlias[];
  /** Vertex service accounts only. Absent while CPA detects partner models by name. */
  openapi?: boolean;
  /** Vertex service accounts only: the location for OpenAPI requests, when not the credential's own. */
  openapi_location?: string;
  /** Vertex service accounts only: model IDs registered from the credential. */
  openapi_models?: string[];
  /** Names CPA also registers from the credential's `models` key; reported, never written. */
  openapi_legacy_models?: string[];
}

/** What the gateway stored for an imported Vertex service account; never the key. */
export interface VertexImportResult {
  status: string;
  name: string;
  project_id: string;
  email?: string;
  location: string;
}
