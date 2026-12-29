import type { MessageKey } from '../../../shared/i18n/catalog';
import type { ReleaseProduct, SystemProductVersion, SystemUpdaterResponse } from '../../../shared/types/system';

export function deriveVersionPresentation(version: SystemProductVersion, isChecking = false): VersionPresentation {
  const hasChangelog = version.merge_count > 0;
  const shouldShowNotesNotice = hasChangelog && !version.notes_available && !version.check_error && !isChecking && !version.checking;
  const common = { hasChangelog, shouldShowNotesNotice };
  if (isChecking || version.checking) {
    return { ...common, statusKey: 'sys.checking_updates', tone: 'neutral' as const, detailKey: '' };
  }
  if (version.check_error) {
    return { ...common, statusKey: 'sys.check_failed', tone: 'warn' as const, detailKey: '' };
  }
  switch (version.state) {
    case 'update_available':
      return { ...common, statusKey: 'sys.update_ready', tone: 'accent' as const, detailKey: '' };
    case 'up_to_date':
      return { ...common, statusKey: 'sys.is_latest', tone: 'success' as const, detailKey: '' };
    case 'update_ahead':
      return { ...common, statusKey: 'sys.update_ahead', tone: 'neutral' as const, detailKey: '' };
    default: {
      const reasons: Record<string, MessageKey> = {
        running_version_not_comparable: 'sys.reason_running_not_comparable',
        newest_release_not_comparable: 'sys.reason_latest_not_comparable',
        no_releases_published: 'sys.reason_no_releases',
        not_checked_yet: 'sys.reason_not_checked',
      };
      const reasonKey = (version.reason ? reasons[version.reason] : undefined) ?? '';
      const isComparisonDetail = version.reason === 'running_version_not_comparable' || version.reason === 'newest_release_not_comparable';
      return {
        ...common,
        statusKey: isComparisonDetail ? 'sys.indeterminate' : reasonKey || 'sys.indeterminate',
        tone: 'neutral' as const,
        detailKey: isComparisonDetail ? reasonKey : '',
      };
    }
  }
}

export function summarizeUpdateCheck(versions: SystemProductVersion[], isCached: boolean) {
  const failedProducts = versions.filter((version) => version.check_error).map((version) => version.product);
  if (failedProducts.length > 0) {
    return { kind: failedProducts.length === versions.length ? 'failed' as const : 'partial' as const, failedProducts };
  }
  if (versions.some((version) => version.checking)) {
    return { kind: 'checking' as const, failedProducts };
  }
  return { kind: isCached ? 'cached' as const : 'success' as const, failedProducts };
}

/** The stages a replacement passes through, in the order the updater reports them. */
export const UPDATE_STAGE_ORDER = ['pulling', 'stopping', 'starting', 'verifying'] as const;
export type UpdateStage = (typeof UPDATE_STAGE_ORDER)[number];

export type UpdateOffer =
  | { kind: 'none' }
  /** `isBusy` is another product's update in flight: the action exists but must wait. */
  | { kind: 'available'; isBusy: boolean }
  /** `stage` is the step reached, for the step bar; `stageKey` is that step in words. */
  | { kind: 'running'; stage: UpdateStage; stageKey: MessageKey }
  | { kind: 'blocked'; reasonKey: MessageKey; image: string };

/** The version line: what it says, how it reads, and whether it needs a second line. */
export interface VersionPresentation {
  hasChangelog: boolean;
  shouldShowNotesNotice: boolean;
  statusKey: MessageKey;
  tone: 'neutral' | 'success' | 'warn' | 'accent';
  /** The second line, or an empty string when the first line says it all. */
  detailKey: MessageKey | '';
}

const UPDATE_STAGE_KEYS: Record<UpdateStage, MessageKey> = {
  pulling: 'sys.update_stage.pulling',
  stopping: 'sys.update_stage.stopping',
  starting: 'sys.update_stage.starting',
  verifying: 'sys.update_stage.verifying',
};

const UPDATE_STAGE_NATIVE_KEYS: Record<UpdateStage, MessageKey> = {
  pulling: 'sys.update_stage_native.pulling',
  stopping: 'sys.update_stage_native.stopping',
  starting: 'sys.update_stage_native.starting',
  verifying: 'sys.update_stage_native.verifying',
};

const UPDATE_BLOCK_KEYS: Record<string, MessageKey> = {
  pinned: 'sys.update_blocked.pinned',
  not_a_local_container: 'sys.update_blocked.not_a_local_container',
  signature_unavailable: 'sys.update_blocked.signature_unavailable',
  binary_not_writable: 'sys.update_blocked.binary_not_writable',
  service_restart_not_configured: 'sys.update_blocked.service_restart_not_configured',
  cpa_not_local: 'sys.update_blocked.cpa_not_local',
  cpa_process_not_found: 'sys.update_blocked.cpa_process_not_found',
  cpa_permission_denied: 'sys.update_blocked.cpa_permission_denied',
  manifest_missing_native: 'sys.update_blocked.manifest_missing_native',
  cpa_updater_unreachable: 'sys.update_blocked.cpa_updater_unreachable',
  cpa_updater_rejected: 'sys.update_blocked.cpa_updater_rejected',
  dev_build: 'sys.update_blocked.dev_build',
};

/**
 * What the version card offers for one product.
 *
 * An update in flight is shown whatever the comparison says, because the comparison is about to
 * change under it. Otherwise nothing is offered unless a newer release is known: a block reason
 * on a product that is already current would be an explanation of an action nobody asked for.
 */
export function deriveUpdateOffer(
  version: SystemProductVersion,
  updater: SystemUpdaterResponse | undefined,
  product: ReleaseProduct,
): UpdateOffer {
  if (!updater || updater.state !== 'ready') return { kind: 'none' };
  const entry = updater.products.find((candidate) => candidate.product === product);
  const job = updater.job && !updater.job.finished ? updater.job : null;
  if (job?.product === product) {
    // A stage this build does not know is drawn as the first step rather than as no progress:
    // the job is running, and both the bar and the sentence beside it fall back to the opening
    // stage, since this build has no later stage to name or place.
    const stage: UpdateStage = (UPDATE_STAGE_ORDER as readonly string[]).includes(job.stage)
      ? (job.stage as UpdateStage)
      : 'pulling';
    const stageKeys = entry?.mode === 'native' ? UPDATE_STAGE_NATIVE_KEYS : UPDATE_STAGE_KEYS;
    return { kind: 'running', stage, stageKey: stageKeys[stage] };
  }
  if (version.state !== 'update_available') return { kind: 'none' };
  if (!entry) return { kind: 'none' };
  if (entry.action === 'available') return { kind: 'available', isBusy: job !== null };
  if (entry.reason === 'service_restart_not_configured' && product === 'cpa') {
    return { kind: 'blocked', reasonKey: 'sys.update_blocked.cpa_service_restart_not_configured', image: entry.image };
  }
  return { kind: 'blocked', reasonKey: UPDATE_BLOCK_KEYS[entry.reason] ?? 'sys.update_blocked.unidentified', image: entry.image };
}
