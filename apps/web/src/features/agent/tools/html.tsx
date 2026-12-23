import React from 'react';
import { Button } from '@/shared/components/ui/button';
import { Segmented } from '@/shared/components/ui/segmented';
import { AppModal } from '../../../shared/components/common/AppModal';
import { CodeBody } from '../../../shared/components/common/CodeBody';
import { CodeFrame } from '../../../shared/components/common/CodeFrame';
import { SandboxedDocument } from '../../../shared/components/common/SandboxedDocument';
import { Tooltip } from '../../../shared/components/common/Tooltip';
import { DownloadOutlined, FullscreenOutlined } from '../../../shared/components/icons';
import { useI18n } from '../../../shared/i18n';
import { formatBytes } from '../../../shared/utils/format';
import { htmlOf } from '../conversation/htmlDocument';
import styles from '../AgentPage.module.css';

const UTF8 = new TextEncoder();

type HTMLView = 'page' | 'code';

/** The document as a file the operator keeps, since the frame is a view rather than the artifact. */
function saveDocument(source: string) {
  const url = URL.createObjectURL(new Blob([source], { type: 'text/html;charset=utf-8' }));
  const link = window.document.createElement('a');
  link.href = url;
  link.download = 'page.html';
  link.click();
  window.setTimeout(() => URL.revokeObjectURL(url), 0);
}

export interface HTMLSurfaceProps {
  /** The call's argument text, as far as it has streamed. */
  argumentsText: string;
  isStreaming: boolean;
}

/**
 * A page the model drew: the document itself, with its source one click away.
 *
 * The document is model output and is drawn by `SandboxedDocument`, which fences what it may reach.
 * Until the call settles the frame stays closed: a half-written document would paint a broken page
 * and then repaint it on every token. The reader sees how much of it has arrived instead, and can
 * watch the source being written.
 */
export function HTMLSurface({ argumentsText, isStreaming }: HTMLSurfaceProps) {
  const { t } = useI18n();
  const [view, setView] = React.useState<HTMLView>('page');
  const [isExpanded, setIsExpanded] = React.useState(false);
  const source = htmlOf(argumentsText);
  const title = t('agent.html.frame_title');
  const actions = (
    <>
      <Segmented
        size="sm"
        value={view}
        onChange={value => setView(value as HTMLView)}
        options={[{ label: t('agent.html.page'), value: 'page' }, { label: t('agent.html.code'), value: 'code' }]}
      />
      {!isStreaming && view === 'page' && (
        <Tooltip title={t('agent.html.expand')}>
          <Button size="sm" variant="ghost" icon={<FullscreenOutlined />} onClick={() => setIsExpanded(true)} aria-label={t('agent.html.expand')} />
        </Tooltip>
      )}
      {!isStreaming && (
        <Tooltip title={t('agent.html.download')}>
          <Button size="sm" variant="ghost" icon={<DownloadOutlined />} onClick={() => saveDocument(source)} aria-label={t('agent.html.download')} />
        </Tooltip>
      )}
    </>
  );
  return (
    <div className={styles['html-surface']} data-testid="agent-html" data-streaming={isStreaming || undefined} data-aui-quote-selectable="false">
      <CodeFrame code={source} label="html" actions={actions}>
        {view === 'code' ? (
          <CodeBody code={source} lang="html" isStreaming={isStreaming} />
        ) : isStreaming ? (
          <div className={styles['html-pending']}>{t('agent.html.progress', { size: formatBytes(UTF8.encode(source).length) })}</div>
        ) : (
          <SandboxedDocument document={source} title={title} />
        )}
      </CodeFrame>
      <AppModal open={isExpanded} onCancel={() => setIsExpanded(false)} title={title} size="wide" footer={null} destroyOnHidden>
        <SandboxedDocument document={source} title={title} height="70vh" testID="agent-html-expanded" />
      </AppModal>
    </div>
  );
}
