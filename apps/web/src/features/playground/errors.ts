import { playgroundErrorKey } from '../../shared/components/workspace/conversationLabels';
import type { MessageKey } from '../../shared/i18n';
import type { StreamEvent } from './state';

export { playgroundErrorKey };

/**
 * What the operator can do about a failed turn, in one control beside the sentence that says what
 * happened. Each names a place the fix lives: the model picker, a fresh conversation, the key
 * page, the same request again, or the Setup panel.
 */
export type PlaygroundErrorAction = 'choose_model' | 'new_chat' | 'manage_keys' | 'retry' | 'open_setup';

const MODEL_CODES = new Set(['model_not_found', 'model_not_supported', 'model_or_endpoint_missing', 'client_key_missing', 'client_key_required']);
const CONTEXT_CODES = new Set(['context_length_exceeded']);
const KEY_CODES = new Set(['gateway_auth_failed', 'invalid_api_key']);
const SETUP_CODES = new Set(['invalid_json', 'invalid_parameters', 'unsupported_parameter']);
/** Failures nothing on this page can fix: the operator's own session, an image, a stop. */
const NO_ACTION_CODES = new Set(['invalid_image', 'image_omitted', 'cancelled', 'session_expired', 'authentication_required', 'demo_replay_only', 'demo_operation_refused', 'unsupported_output', 'request_too_large']);

export interface PlaygroundDiagnosis {
  /** The sentence for the failure; `model` is filled with the model that was asked for. */
  sentence: MessageKey;
  action?: PlaygroundErrorAction;
}

/**
 * The failure family a turn's error belongs to, read from its code first and the upstream status
 * second: a 401 is a key problem and a 429 a wait whatever code the gateway wrapped them in.
 * `Retry` is offered only for a turn that can be replayed.
 */
export function diagnoseError(error: Pick<StreamEvent, 'code' | 'upstream_status'>, isReplayable: boolean): PlaygroundDiagnosis {
  const code = error.code ?? '';
  if (MODEL_CODES.has(code)) {
    return { sentence: code.startsWith('client_key') ? playgroundErrorKey(code) : 'pg.diagnosis.model', action: 'choose_model' };
  }
  if (CONTEXT_CODES.has(code)) return { sentence: 'pg.diagnosis.context', action: 'new_chat' };
  if (KEY_CODES.has(code) || error.upstream_status === 401) return { sentence: 'pg.diagnosis.key', action: 'manage_keys' };
  if (code === 'upstream_rate_limited' || error.upstream_status === 429) {
    return { sentence: 'pg.diagnosis.rate', action: isReplayable ? 'retry' : undefined };
  }
  if (code === 'invalid_json') return { sentence: 'pg.diagnosis.custom_body', action: 'open_setup' };
  if (SETUP_CODES.has(code)) return { sentence: playgroundErrorKey(code), action: 'open_setup' };
  if (NO_ACTION_CODES.has(code)) return { sentence: playgroundErrorKey(code) };
  return { sentence: playgroundErrorKey(code), action: isReplayable ? 'retry' : undefined };
}
