import React from 'react';
import { Button } from '@/shared/components/ui/button';
import { Textarea } from '@/shared/components/ui/textarea';
import { FormatPainterOutlined } from '../../../shared/components/icons';
import { useT } from '../../../shared/i18n';
import { parsePluginConfig, pluginConfigSummary } from './pluginConfig';
import styles from './PluginConfigEditor.module.css';
import { Notice } from '../../../shared/components/feedback';
import { StatusLabel } from '../../../shared/components/common/StatusLabel';


export interface PluginConfigEditorProps {
  value: string;
  onChange: (value: string) => void;
  pluginName: string;
  isReadOnly?: boolean;
}

export const PluginConfigEditor: React.FC<PluginConfigEditorProps> = ({ value, onChange, pluginName, isReadOnly = false }) => {
  const t = useT();
  const parsed = React.useMemo(() => parsePluginConfig(value), [value]);
  const summary = React.useMemo(
    () => (parsed.value ? pluginConfigSummary(parsed.value) : []),
    [parsed.value],
  );

  const formatValue = () => {
    if (!parsed.value) return;
    onChange(JSON.stringify(parsed.value, null, 2));
  };

  return (
    <div className={styles.editor}>
      <div className={styles.toolbar}>
        <div className={styles.validity}>
          {parsed.error === 'duplicate-key' ? (
            <StatusLabel tone="danger">{t('plugin.config_duplicate_key', { key: parsed.key ?? '' })}</StatusLabel>
          ) : parsed.error ? (
            <StatusLabel tone="danger">{t('plugin.config_invalid_json')}</StatusLabel>
          ) : (
            <StatusLabel tone="success">{t('plugin.config_valid')}</StatusLabel>
          )}
          <span className="text-muted-foreground">{t('plugin.config_top_level', { n: summary.length })}</span>
        </div>
        <Button size="sm" icon={<FormatPainterOutlined />} disabled={isReadOnly || !parsed.value} onClick={formatValue}>
          {t('plugin.config_format')}
        </Button>
      </div>

      {parsed.error && (
        <Notice
          tone="error"
          description={parsed.error === 'duplicate-key' ? t('plugin.config_duplicate_key_desc') : t('plugin.config_json_desc')}
        />
      )}

      <div className={styles.workspace}>
        <Textarea
          monospace
          data-plugin-config-source
          value={value}
          onChange={(event) => onChange(event.target.value)}
          readOnly={isReadOnly}
          rows={14}
          spellCheck={false}
          aria-label={t('plugin.config_title', { name: pluginName })}
          className={styles.source}
        />
        <div className={styles.summary} data-plugin-config-summary aria-label={t('plugin.config_preview')}>
          <div className={styles['summary-title']}>{t('plugin.config_preview')}</div>
          {summary.length === 0 ? (
            <span className="text-muted-foreground">{t('plugin.config_empty')}</span>
          ) : (
            <ul className={styles['summary-list']}>
              {summary.map((entry) => (
                <li key={entry.key}>
                  <span className={styles['summary-key']}>{entry.key}</span>
                  <span className={styles['summary-type']}>{entry.type}</span>
                </li>
              ))}
            </ul>
          )}
        </div>
      </div>
    </div>
  );
};
