import React from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Button } from '@/shared/components/ui/button';
import { Field } from '@/shared/components/ui/field';
import { Input } from '@/shared/components/ui/input';
import { api, describeError } from '../../../shared/api/client';
import { AppModal } from '../../../shared/components/common/AppModal';
import { Fold } from '../../../shared/components/common/Fold';
import { ResponsiveSegmented } from '../../../shared/components/common/ResponsiveSegmented';
import { SecretInput } from '../../../shared/components/common/SecretInput';
import { LoadFailure, Notice, useToast } from '../../../shared/components/feedback';
import { useT } from '../../../shared/i18n';
import type { MessageKey } from '../../../shared/i18n/catalog';
import type { OutboundProxyInput, OutboundProxyMode, OutboundProxySettings } from '../../../shared/types/outboundProxy';
import { DialogSettingRow } from './DialogSettingRow';

const QUERY_KEY = ['outbound-proxy'];

const MODE_LABEL_KEYS: Record<OutboundProxyMode, MessageKey> = {
  environment: 'omc.proxy_environment',
  direct: 'omc.proxy_direct',
  proxy: 'omc.proxy_custom',
};
const MODES = ['environment', 'direct', 'proxy'] as const satisfies readonly OutboundProxyMode[];

type ProxyDraft = Pick<OutboundProxyInput, 'mode' | 'url' | 'no_proxy'>;

/** The route OMC's own requests and the gateway's take out of the deployment, kept in both at once. */
export function OutboundProxyRow() {
  const t = useT();
  const toast = useToast();
  const queryClient = useQueryClient();
  const query = useQuery({ queryKey: QUERY_KEY, queryFn: api.getOutboundProxy });
  const settings = query.data;
  const [isEditing, setIsEditing] = React.useState(false);
  const save = useMutation({
    mutationFn: ({ draft, stored }: { draft: ProxyDraft; stored: OutboundProxySettings }) => api.setOutboundProxy({
      ...draft,
      revision: stored.revision,
      cpa_revision: stored.cpa_revision,
    }),
    onSuccess: (saved) => {
      queryClient.setQueryData(QUERY_KEY, saved);
      setIsEditing(false);
      toast.success(t('omc.proxy_saved'));
      if (!saved.cpa_revision) void queryClient.invalidateQueries({ queryKey: QUERY_KEY });
    },
    onError: (error) => {
      toast.error(t('omc.proxy_save_failed', { msg: describeError(error) }));
      void queryClient.invalidateQueries({ queryKey: QUERY_KEY });
    },
  });
  const isWritable = Boolean(settings?.cpa_revision);

  return (
    <>
      <DialogSettingRow
        id="network-proxy"
        label={t('omc.section_proxy')}
        hint={t('omc.proxy_apply_desc')}
        value={settings && (settings.mode === 'proxy' && settings.address
          ? <code>{settings.address}</code>
          : t(MODE_LABEL_KEYS[settings.mode]))}
        isDisabled={!settings}
        onEdit={() => setIsEditing(true)}
      />
      {settings?.cpa_in_sync === false && (
        <div className="settings-inline-notice">
          <Notice
            tone="warning"
            description={t('omc.proxy_cpa_out_of_sync')}
            action={(
              <Button
                size="sm"
                loading={save.isPending && !isEditing}
                disabled={!isWritable || save.isPending}
                onClick={() => save.mutate({ draft: { mode: settings.mode, no_proxy: settings.no_proxy }, stored: settings })}
              >
                {t('omc.proxy_apply')}
              </Button>
            )}
          />
        </div>
      )}
      {query.isError && !settings && (
        <div className="settings-inline-notice">
          <LoadFailure title={t('omc.proxy_load_failed')} error={query.error} onRetry={() => { void query.refetch(); }} />
        </div>
      )}
      {settings && (
        <ProxyDialog
          open={isEditing}
          settings={settings}
          isSaving={save.isPending}
          isWritable={isWritable}
          onSave={(draft) => save.mutate({ draft, stored: settings })}
          onClose={() => setIsEditing(false)}
        />
      )}
    </>
  );
}

function ProxyDialog({ open, settings, isSaving, isWritable, onSave, onClose }: {
  open: boolean;
  settings: OutboundProxySettings;
  isSaving: boolean;
  isWritable: boolean;
  onSave: (draft: ProxyDraft) => void;
  onClose: () => void;
}) {
  const t = useT();
  const formId = React.useId();
  const [mode, setMode] = React.useState<OutboundProxyMode>(settings.mode);
  const [url, setUrl] = React.useState('');
  const [noProxy, setNoProxy] = React.useState(settings.no_proxy);
  const reset = () => {
    setMode(settings.mode);
    setUrl('');
    setNoProxy(settings.no_proxy);
  };
  // A save, or a conflict that re-read the stored route, starts the form over from what is stored.
  const [revision, setRevision] = React.useState(settings.revision);
  if (revision !== settings.revision) {
    setRevision(settings.revision);
    reset();
  }
  const isProxied = mode === 'proxy';
  // The stored address comes back masked, so the field starts empty and an empty one keeps it.
  const draft: ProxyDraft = {
    mode,
    ...(isProxied && url.trim() ? { url: url.trim() } : {}),
    no_proxy: isProxied ? noProxy.trim() : '',
  };
  const isChanged = draft.mode !== settings.mode || draft.no_proxy !== settings.no_proxy || Boolean(draft.url);
  const needsAddress = isProxied && !draft.url && !settings.address;
  const canSave = isWritable && !isSaving && isChanged && !needsAddress;
  const isDisabled = isSaving || !isWritable;

  return (
    <AppModal
      open={open}
      title={t('omc.section_proxy')}
      okText={t('common.save')}
      okButtonProps={{ type: 'submit', form: formId, disabled: !canSave }}
      confirmLoading={isSaving}
      onCancel={onClose}
      afterOpenChange={(isOpen) => { if (!isOpen) reset(); }}
      destroyOnHidden
    >
      <form
        id={formId}
        onSubmit={(event) => {
          event.preventDefault();
          if (canSave) onSave(draft);
        }}
      >
        <Field label={t('omc.proxy_mode')}>
          <ResponsiveSegmented<OutboundProxyMode>
            block
            value={mode}
            options={MODES.map((value) => ({ value, label: t(MODE_LABEL_KEYS[value]) }))}
            onChange={setMode}
            disabled={isDisabled}
            aria-label={t('omc.proxy_mode')}
          />
        </Field>
        <Fold isOpen={isProxied}>
          <Field label={t('omc.proxy_address')} hint={t('omc.proxy_address_desc')}>
            <SecretInput
              value={url}
              onChange={(event) => setUrl(event.target.value)}
              placeholder={settings.address || 'http://proxy:7890'}
              disabled={isDisabled}
              aria-label={t('omc.proxy_address')}
            />
          </Field>
          <Field label={t('omc.proxy_exclusions')} hint={t('omc.proxy_exclusions_desc')}>
            <Input
              value={noProxy}
              onChange={(event) => setNoProxy(event.target.value)}
              placeholder="localhost,.internal"
              disabled={isDisabled}
              aria-label={t('omc.proxy_exclusions')}
            />
          </Field>
        </Fold>
        {mode !== 'environment' && <Notice tone="warning" description={t('omc.proxy_backup_warning')} />}
      </form>
    </AppModal>
  );
}
