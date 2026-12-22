import { prefixedKey } from '../../../shared/i18n/catalog';
import React from 'react';

import { DataTable } from '@/shared/components/common/DataTable';
import { Button } from '@/shared/components/ui/button';
import { NumberInput } from '../../../shared/components/common/NumberInput';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import dayjs from '../../../shared/utils/time';

import { api, apiErrorCode, describeError } from '../../../shared/api/client';
import { useT } from '../../../shared/i18n';
import { saveBlob } from '../../../shared/utils/download';
import { formatBytes } from '../../../shared/utils/format';
import type { ConfigBackup } from '../../../shared/types/configManagement';
import { DeleteOutlined, DownloadOutlined, HistoryOutlined, PlusOutlined, RollbackOutlined } from '../../../shared/components/icons';
import { useToast } from '../../../shared/components/feedback';
import { describeConfigSaveError } from './configSaveErrors';
import styles from './ConfigBackupsButton.module.css';
import { Tag } from '../../../shared/components/common/Tag';
import { ToolButton } from '../../../shared/components/common/ToolButton';
import { ConfirmAction } from '../../../shared/components/common/ConfirmAction';
import { Tooltip } from '../../../shared/components/common/Tooltip';
import { AppModal } from '../../../shared/components/common/AppModal';

const BACKUPS_QUERY_KEY = ['management-config-backups'];


interface ConfigBackupsButtonProps {
  /**
   * A restore replaces the whole document the editor is based on, so it is
   * withheld while the operator has unsaved edits instead of discarding them.
   */
  isDirty: boolean;
  /** The editor is reading the document a restore would replace. */
  isDisabled?: boolean;
  /** Reloads the editor onto the document CPA stores after a restore. */
  onRestored: () => Promise<void> | void;
}

/**
 * The configuration file as it was before each write. Oh My CPA keeps one
 * encrypted copy before every operation that rewrites CPA's file, so any of them
 * can be undone: a restore writes the chosen copy back on the server, after
 * keeping the file it replaces like any other write.
 */
export const ConfigBackupsButton: React.FC<ConfigBackupsButtonProps> = ({ isDirty, isDisabled = false, onRestored }) => {
  const t = useT();
  const toast = useToast();
  const queryClient = useQueryClient();
  const [isOpen, setIsOpen] = React.useState(false);
  const [downloadingID, setDownloadingID] = React.useState<number | null>(null);
  const [retentionDraft, setRetentionDraft] = React.useState<number | null>(null);

  const backupsQuery = useQuery({
    queryKey: BACKUPS_QUERY_KEY,
    queryFn: () => api.listConfigBackups(),
    staleTime: 60000,
  });
  const backups = backupsQuery.data?.backups ?? [];
  const settings = backupsQuery.data?.settings;
  const refreshBackups = () => queryClient.invalidateQueries({ queryKey: BACKUPS_QUERY_KEY });

  const createMutation = useMutation({
    mutationFn: () => api.createConfigBackup(),
    onSuccess: ({ created }) => {
      toast.success(created ? t('cfg.backups_created_now') : t('cfg.backups_unchanged'));
      void refreshBackups();
    },
    onError: (err) => toast.error(t('cfg.backups_create_failed', { msg: describeError(err) })),
  });

  const settingsMutation = useMutation({
    mutationFn: (retention: number) => api.updateConfigBackupSettings(retention),
    onSuccess: ({ settings: saved }) => {
      setRetentionDraft(null);
      toast.success(t('cfg.backups_retention_saved', { n: saved.retention }));
      void refreshBackups();
    },
    onError: (err) => toast.error(t('cfg.backups_retention_failed', { msg: describeError(err) })),
  });

  const restoreMutation = useMutation({
    mutationFn: (backup: ConfigBackup) => api.restoreConfigBackup(backup.id),
    onSuccess: async () => {
      toast.success(t('cfg.backups_restored'));
      void refreshBackups();
      await onRestored();
    },
    onError: (err) => {
      const reason = apiErrorCode(err) === 'config_backup_legacy' ? t('cfg.backups_restore_legacy') : describeConfigSaveError(err, t);
      toast.error(t('cfg.backups_restore_failed', { msg: reason }));
      void refreshBackups();
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (backup: ConfigBackup) => api.deleteConfigBackup(backup.id),
    onSuccess: () => void refreshBackups(),
    onError: (err) => toast.error(t('cfg.backups_delete_failed', { msg: describeError(err) })),
  });

  const downloadBackup = async (backup: ConfigBackup) => {
    setDownloadingID(backup.id);
    try {
      const { yaml } = await api.getConfigBackup(backup.id);
      saveBlob(
        new Blob([yaml], { type: 'application/yaml' }),
        `cpa-config-${dayjs(backup.created_at_ms).format('YYYYMMDD-HHmmss')}.yaml`,
      );
    } catch (err) {
      toast.error(t('cfg.backups_download_failed', { msg: describeError(err) }));
    } finally {
      setDownloadingID(null);
    }
  };

  const describeReason = (reason: string) => t(prefixedKey('cfg.backups_reason_', reason) ?? 'cfg.backups_reason_other');

  const restoreBlockedReason = (backup: ConfigBackup): string | undefined => {
    if (backup.layout !== 'v8') return t('cfg.backups_restore_legacy');
    if (isDirty) return t('cfg.backups_restore_dirty');
    return undefined;
  };

  const retentionValue = retentionDraft ?? settings?.retention ?? null;
  const isRetentionChanged = retentionDraft !== null && retentionDraft !== settings?.retention;

  return (
    <>
      <ToolButton icon={<HistoryOutlined />} label={t('cfg.backups')} disabled={isDisabled} onClick={() => setIsOpen(true)} />
      <AppModal
        open={isOpen}
        title={t('cfg.backups_title')}
        footer={null}
        size="large"
        onCancel={() => setIsOpen(false)}
      >
        <p className={`m-0 text-fg-2 ${styles['backups-desc']}`}>
          {t('cfg.backups_desc', { legacy: settings?.legacy_retention ?? 10 })}
        </p>
        <div className={styles['backups-toolbar']}>
          <div className={styles['backups-retention']}>
            <span>{t('cfg.backups_retention')}</span>
            <NumberInput
              size="sm"
              min={settings?.retention_min ?? 5}
              max={settings?.retention_max ?? 100}
              precision={0}
              value={retentionValue}
              disabled={!settings}
              aria-label={t('cfg.backups_retention')}
              onChange={(value) => setRetentionDraft(typeof value === 'number' ? value : null)}
            />
            <span className="text-fg-2">{t('cfg.backups_retention_unit')}</span>
            {isRetentionChanged && (
              <Button
                size="sm"
                variant="primary"
                loading={settingsMutation.isPending}
                onClick={() => retentionDraft !== null && settingsMutation.mutate(retentionDraft)}
              >
                {t('common.save')}
              </Button>
            )}
          </div>
          <Button
            size="sm"
            icon={<PlusOutlined />}
            loading={createMutation.isPending}
            onClick={() => createMutation.mutate()}
          >
            {t('cfg.backups_create')}
          </Button>
        </div>
        <DataTable<ConfigBackup>
          className={styles['backups-table']}
          size="sm"
          rowKey="id"
          pagination={false}
          loading={backupsQuery.isPending}
          dataSource={backups}
          scroll={{ x: 'max-content', y: 420 }}
          locale={{ emptyText: backupsQuery.isError ? describeError(backupsQuery.error) : t('cfg.backups_empty') }}
          columns={[
            {
              key: 'created',
              title: t('cfg.backups_created'),
              render: (_, backup) => (
                <Tooltip title={dayjs(backup.created_at_ms).format('YYYY-MM-DD HH:mm:ss')}>
                  <span className={styles['backups-time']}>{dayjs(backup.created_at_ms).format('MM-DD HH:mm:ss')}</span>
                </Tooltip>
              ),
            },
            {
              key: 'reason',
              title: t('cfg.backups_reason'),
              render: (_, backup) => (
                <span className={styles['backups-reason']}>
                  {describeReason(backup.reason)}
                  {backup.layout !== 'v8' && <Tag>{t('cfg.backups_layout_legacy')}</Tag>}
                </span>
              ),
            },
            { key: 'size', title: t('cfg.backups_size'), render: (_, backup) => formatBytes(backup.size_bytes) },
            {
              key: 'actions',
              align: 'right',
              render: (_, backup) => {
                const blockedReason = restoreBlockedReason(backup);
                return (
                  <span className={styles['backups-actions']}>
                    <ConfirmAction
                      title={t('cfg.backups_restore_confirm')}
                      description={t('cfg.backups_restore_confirm_desc', { time: dayjs(backup.created_at_ms).format('YYYY-MM-DD HH:mm:ss') })}
                      confirmLabel={t('cfg.backups_restore')}
                      disabled={Boolean(blockedReason)}
                      onConfirm={() => restoreMutation.mutateAsync(backup).catch(() => undefined)}
                      tooltip={blockedReason}
                    >
                      <Button
                        size="sm"
                        icon={<RollbackOutlined />}
                        disabled={Boolean(blockedReason) || (restoreMutation.isPending && restoreMutation.variables?.id !== backup.id)}
                        loading={restoreMutation.isPending && restoreMutation.variables?.id === backup.id}
                      >
                        {t('cfg.backups_restore')}
                      </Button>
                    </ConfirmAction>
                    <Tooltip title={t('cfg.backups_download')}>
                      <Button
                        size="sm"
                        icon={<DownloadOutlined />}
                        loading={downloadingID === backup.id}
                        aria-label={t('cfg.backups_download')}
                        onClick={() => void downloadBackup(backup)}
                      />
                    </Tooltip>
                    <ConfirmAction
                      title={t('cfg.backups_delete_confirm')}
                      confirmLabel={t('common.delete')}
                      isDanger
                      tooltip={t('common.delete')}
                      onConfirm={() => deleteMutation.mutateAsync(backup).catch(() => undefined)}
                    >
                      <Button
                        size="sm"
                        danger
                        icon={<DeleteOutlined />}
                        loading={deleteMutation.isPending && deleteMutation.variables?.id === backup.id}
                        aria-label={t('common.delete')}
                      />
                    </ConfirmAction>
                  </span>
                );
              },
            },
          ]}
        />
      </AppModal>
    </>
  );
};
