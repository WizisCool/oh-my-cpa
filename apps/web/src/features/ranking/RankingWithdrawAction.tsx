import React from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Button } from '@/shared/components/ui/button';
import { api, describeError } from '../../shared/api/client';
import { QUERY_KEYS } from '../../shared/api/queryKeys';
import { ConfirmAction } from '../../shared/components/common/ConfirmAction';
import { useToast } from '../../shared/components/feedback';
import { StopOutlined } from '../../shared/components/icons';
import { useI18n } from '../../shared/i18n';
import type { RankingStatus } from '../../shared/types/ranking';

export function canWithdrawRanking(status: RankingStatus): boolean {
  return status.has_credential && status.participation_state !== 'withdrawn';
}

/**
 * The page owns one withdrawal for every surface that offers it, so the seat drawer and the
 * settings drawer share a single pending state and can never send a second request while the
 * first is on its way.
 */
export function useRankingWithdraw(onStatusUpdated: (next: RankingStatus) => void) {
  const { t } = useI18n();
  const toast = useToast();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => api.withdrawRanking(),
    onSuccess: (next) => {
      onStatusUpdated(next);
      void queryClient.invalidateQueries({ queryKey: QUERY_KEYS.rankingLeaderboardPrefix });
      toast.success(t('ranking.toast.withdrawn'));
    },
    onError: (err) => toast.error(describeError(err)),
  });
}

export type RankingWithdraw = ReturnType<typeof useRankingWithdraw>;

interface RankingWithdrawActionProps {
  withdraw: RankingWithdraw;
  onWithdrawn?: () => void;
  'data-testid'?: string;
}

export const RankingWithdrawAction: React.FC<RankingWithdrawActionProps> = ({
  withdraw,
  onWithdrawn,
  'data-testid': testId,
}) => {
  const { t } = useI18n();
  return (
    <ConfirmAction
      title={t('ranking.drawer.withdraw_confirm_title')}
      description={t('ranking.drawer.withdraw_confirm_desc')}
      confirmLabel={t('ranking.action.withdraw')}
      isDanger
      disabled={withdraw.isPending}
      onConfirm={async () => {
        await withdraw.mutateAsync();
        onWithdrawn?.();
      }}
    >
      <Button
        variant="destructive-secondary"
        icon={<StopOutlined />}
        loading={withdraw.isPending}
        data-testid={testId}
      >
        {t('ranking.action.withdraw')}
      </Button>
    </ConfirmAction>
  );
};
