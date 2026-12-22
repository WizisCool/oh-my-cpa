import React from 'react';
import { createPortal } from 'react-dom';
import { Button } from '@/shared/components/ui/button';
import { CheckOutlined, CloseOutlined } from '../../../shared/components/icons';
import { useIsPhoneViewport } from '../../../shared/hooks/useIsPhoneViewport';
import { useT } from '../../../shared/i18n';
import { ToolButton } from '../../../shared/components/common/ToolButton';
import { ConfirmAction } from '../../../shared/components/common/ConfirmAction';
import './config.css';

export interface ConfigDirtyBarProps {
  isDirty: boolean;
  isSaving: boolean;
  yamlError?: boolean;
  payloadIssuesCount?: number;
  validationError?: string;
  showErrorFeedback?: boolean;
  onSave: () => void;
  onDiscard: () => void;
  /** True when the deployment refuses configuration writes, as the demo does. */
  disabled?: boolean;
  /** Explains a write restriction outside demo mode. */
  disabledReason?: string;
  /** A completed write is awaiting readback, so even discard must wait. */
  isDiscardDisabled?: boolean;
  container?: HTMLElement | null;
  viewportBottom?: number;
  onHeightChange?: (height: number) => void;
  /** Replaces the default "unsaved changes" label, e.g. with a count. */
  label?: React.ReactNode;
  /** Only callers without a dedicated review dialog need a popover. */
  confirmTitle?: React.ReactNode;
  confirmDescription?: React.ReactNode;
  /** A control beside the label, such as a review of what will be written. */
  extra?: React.ReactNode;
}

export const ConfigDirtyBar: React.FC<ConfigDirtyBarProps> = ({
  isDirty,
  isSaving,
  yamlError = false,
  payloadIssuesCount = 0,
  validationError,
  showErrorFeedback = false,
  onSave,
  onDiscard,
  disabled = false,
  disabledReason,
  isDiscardDisabled = false,
  container,
  viewportBottom = 0,
  onHeightChange,
  label,
  confirmTitle,
  confirmDescription,
  extra,
}) => {
  const t = useT();
  const isPhone = useIsPhoneViewport();
  const barRef = React.useRef<HTMLDivElement>(null);
  const [isConfirmOpen, setIsConfirmOpen] = React.useState(false);
  const saveRef = React.useRef<HTMLButtonElement>(null);
  const closeConfirmation = () => {
    setIsConfirmOpen(false);
    saveRef.current?.focus({ preventScroll: true });
  };
  React.useEffect(() => {
    if (!isDirty) setIsConfirmOpen(false);
  }, [isDirty]);
  React.useLayoutEffect(() => {
    const bar = barRef.current;
    if (!isDirty || !bar) {
      onHeightChange?.(0);
      return;
    }
    const measureBar = () => onHeightChange?.(bar.getBoundingClientRect().height);
    const observer = new ResizeObserver(measureBar);
    observer.observe(bar);
    measureBar();
    return () => observer.disconnect();
  }, [isDirty, container, onHeightChange]);

  if (!isDirty) return null;

  const errorReason = yamlError
    ? t('cfg.dirty_bar_yaml_error')
    : showErrorFeedback && payloadIssuesCount > 0
    ? t('cfg.dirty_bar_payload_issues', { n: payloadIssuesCount })
    : showErrorFeedback && validationError
    ? validationError
    : undefined;

  const saveButton = (
    <Button
      ref={saveRef}
      variant="primary"
      icon={<CheckOutlined />}
      loading={isSaving}
      disabled={isSaving || disabled}
      data-tip={disabled ? disabledReason ?? t('demo.blocked') : undefined}
      onClick={confirmTitle ? undefined : onSave}
    >
      {t('cfg.dirty_bar_save')}
    </Button>
  );

  const content = (
    <div
      className={`config-dirty-bar-portal${container ? ' is-contained' : ''}`}
      style={!container && viewportBottom > 0 ? { bottom: viewportBottom + 12 } : undefined}
      role="region"
      aria-label={t('cfg.dirty_bar_unsaved')}
      aria-live="polite"
    >
      <div ref={barRef} className="config-dirty-bar">
        <div className="config-dirty-bar-left">
          <span className="config-dirty-dot" />
          <span className="config-dirty-text">{label ?? t('cfg.dirty_bar_unsaved')}</span>
          {errorReason && (
            <span className="config-dirty-error">
              ({errorReason})
            </span>
          )}
          {extra}
        </div>

        <div className="config-dirty-bar-actions inline-flex items-center gap-1.5">
          {/* Discard needs no confirmation, invoking the rollback directly. */}
          {isPhone ? (
            // One line on a phone: the way out is its glyph, and the save keeps its words.
            <ToolButton
              variant="ghost"
              icon={<CloseOutlined />}
              label={t('cfg.dirty_bar_discard')}
              disabled={isSaving || isDiscardDisabled}
              onClick={onDiscard}
            />
          ) : (
            <Button variant="ghost" icon={<CloseOutlined />} disabled={isSaving || isDiscardDisabled} onClick={onDiscard}>
              {t('cfg.dirty_bar_discard')}
            </Button>
          )}

          {confirmTitle ? (
            <ConfirmAction
              title={confirmTitle}
              description={confirmDescription}
              open={isConfirmOpen}
              onOpenChange={setIsConfirmOpen}
              onCancel={closeConfirmation}
              onConfirm={() => {
                // Close before saving so a conflict dialog does not layer under the confirmation.
                setIsConfirmOpen(false);
                onSave();
              }}
              confirmButtonProps={{ 'aria-label': t('common.confirm') }}
              disabled={isSaving || disabled}
              placement="topRight"
            >
              {saveButton}
            </ConfirmAction>
          ) : saveButton}
        </div>
      </div>
    </div>
  );

  if (typeof document === 'undefined') return null;
  return createPortal(content, container ?? document.body);
};

export default ConfigDirtyBar;
