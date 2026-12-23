import React from 'react';
import { formatErrorCode } from '../../../shared/utils/format';
import { Button } from '@/shared/components/ui/button';
import { defineToolkit, useAui, useAuiState } from '@assistant-ui/react';
import type { ToolCallMessagePartProps } from '@assistant-ui/react';
import { BuiltinActionType, Renderer } from '@openuidev/react-lang';
import type { ActionEvent, OpenUIError } from '@openuidev/react-lang';
import { z } from 'zod/v4';
import { Notice } from '../../../shared/components/feedback';
import { useI18n } from '../../../shared/i18n';
import styles from '../AgentPage.module.css';
import { omcGenUILibrary } from '../conversation/openui/library';
import { PARAMETER_DESCRIPTION, PRESENT_TOOL, PROMPT_TOOL, TOOL_DESCRIPTIONS } from '../conversation/openui/prompt';
import { OPENUI_TOOL_PROVIDER } from '../conversation/openui/toolProvider';

/**
 * OMC-native Generative UI tool renderers built directly on `@openuidev/react-lang` (42 KB).
 *
 * Replaces `@openuidev/assistant-ui` + `@openuidev/react-ui` (~1.8 MB JS + 349 KB CSS) while
 * keeping true incremental streaming rendering, height-ratchet stability, React `useDeferredValue`
 * prioritization, error boundary isolation, and one-click LLM repair.
 */

export function OpenUIFailure({ errors }: { errors: readonly OpenUIError[] }) {
  const { t } = useI18n();
  const aui = useAui();
  const isRunning = useAuiState(state => state.thread.isRunning);
  const report = errors.map(({ code, statementId, component, message, hint }) => ({ code, statementId, component, message, hint }));
  return (
    <Notice
      tone="warning"
      title={t('agent.openui.failed')}
      description={<code>{errors.slice(0, 3).map(error => formatErrorCode({ code: error.code, parameter: error.statementId })).join('\n')}</code>}
      action={(
        <Button size="sm" disabled={isRunning} onClick={() => aui.thread().append({ role: 'user', content: [{ type: 'text', text: `${t('agent.openui.repair')}\n\n${JSON.stringify(report)}` }] })}>
          {t('agent.openui.ask_repair')}
        </Button>
      )}
      data-testid="agent-openui-failure"
    />
  );
}

/**
 * Only open HTTP(S) URLs from generated UI actions so prompt-injected markup cannot trigger
 * `javascript:` or `data:` navigation.
 */
function isWebURL(value: unknown): value is string {
  if (typeof value !== 'string') return false;
  try {
    const { protocol } = new URL(value);
    return protocol === 'http:' || protocol === 'https:';
  } catch {
    return false;
  }
}

class OpenUIErrorBoundary extends React.Component<
  { children: React.ReactNode; fallback: React.ReactNode },
  { hasError: boolean }
> {
  state = { hasError: false };
  static getDerivedStateFromError(): { hasError: boolean } {
    return { hasError: true };
  }
  componentDidUpdate(prevProps: { children: React.ReactNode }) {
    if (this.state.hasError && prevProps.children !== this.props.children) {
      this.setState({ hasError: false });
    }
  }
  render() {
    return this.state.hasError ? this.props.fallback : this.props.children;
  }
}

/**
 * Streaming-aware container for generated UI surfaces.
 * Holds its tallest observed height while streaming so incremental AST updates never cause
 * downward layout jitter or scroll bounce, then releases once the surface settles.
 */
export function OpenUISurface({
  tool,
  isStreaming = false,
  children,
}: {
  tool: string;
  isStreaming?: boolean;
  children: React.ReactNode;
}) {
  const hostRef = React.useRef<HTMLDivElement>(null);
  const peakHeightRef = React.useRef(0);

  React.useLayoutEffect(() => {
    const node = hostRef.current;
    if (!node) return;
    if (!isStreaming) {
      peakHeightRef.current = 0;
      node.style.minHeight = '';
      return;
    }
    const measured = Math.ceil(node.getBoundingClientRect().height);
    if (measured > peakHeightRef.current) {
      peakHeightRef.current = measured;
      node.style.minHeight = `${measured}px`;
    }
  });

  return (
    <div
      ref={hostRef}
      className={styles['openui']}
      data-testid="agent-openui"
      data-tool={tool}
      data-streaming={isStreaming || undefined}
      data-aui-quote-selectable="false"
    >
      {children}
    </div>
  );
}

interface OpenUIContentProps {
  response: string;
  isStreaming: boolean;
  initialState?: Record<string, unknown>;
  onAction?: (event: ActionEvent) => void;
}

export function OpenUIContent({ response, isStreaming, initialState, onAction }: OpenUIContentProps) {
  // Defer heavy OpenUI tree reconciliation during active streaming so composer typing stays responsive.
  const deferredResponse = React.useDeferredValue(response);
  const renderedResponse = isStreaming ? deferredResponse : response;
  const [errors, setErrors] = React.useState<readonly OpenUIError[]>([]);

  const handleError = React.useCallback((nextErrors: OpenUIError[]) => {
    setErrors(nextErrors);
  }, []);

  const failures = errors.filter(error => error.severity !== 'warning');
  const trimmed = renderedResponse.trim();

  if (!trimmed) {
    return isStreaming ? <div className="omc-genui-card" data-variant="sunk" aria-busy="true" /> : null;
  }

  return (
    <OpenUIErrorBoundary fallback={<OpenUIFailure errors={[{ code: 'render-error', message: 'Failed to render generated UI', source: 'runtime' }]} />}>
      <Renderer
        response={renderedResponse}
        library={omcGenUILibrary}
        isStreaming={isStreaming}
        toolProvider={OPENUI_TOOL_PROVIDER}
        onError={handleError}
        {...(initialState !== undefined ? { initialState } : {})}
        {...(onAction !== undefined ? { onAction } : {})}
      />
      {!isStreaming && failures.length > 0 ? <OpenUIFailure errors={failures} /> : null}
    </OpenUIErrorBoundary>
  );
}

function OpenUIPresentPart(part: ToolCallMessagePartProps<{ ui?: string }, unknown>) {
  const aui = useAui();
  const onAction = React.useCallback((event: ActionEvent) => {
    if (event.type === BuiltinActionType.ContinueConversation) {
      aui.thread().append({ role: 'user', content: [{ type: 'text', text: event.humanFriendlyMessage }] });
    } else if (event.type === BuiltinActionType.OpenUrl && isWebURL(event.params?.url)) {
      window.open(event.params.url, '_blank', 'noopener,noreferrer');
    }
  }, [aui]);

  return (
    <OpenUIContent
      key={part.toolCallId}
      response={part.args?.ui ?? ''}
      isStreaming={part.status.type === 'running'}
      onAction={onAction}
    />
  );
}

function OpenUIPromptPart(part: ToolCallMessagePartProps<{ ui?: string }, { formState?: Record<string, unknown> }>) {
  const completed = React.useRef(part.result !== undefined);
  const onAction = React.useCallback((event: ActionEvent) => {
    if (part.result !== undefined || completed.current || event.type !== BuiltinActionType.ContinueConversation) return;
    completed.current = true;
    try {
      part.addResult({
        type: BuiltinActionType.ContinueConversation,
        message: event.humanFriendlyMessage,
        params: event.params,
        ...(event.formState !== undefined ? { formState: event.formState } : {}),
        ...(event.formName !== undefined ? { formName: event.formName } : {}),
      } as unknown as { formState?: Record<string, unknown> });
    } catch (error) {
      completed.current = false;
      throw error;
    }
  }, [part]);

  return (
    <OpenUIContent
      key={part.toolCallId}
      response={part.args?.ui ?? ''}
      isStreaming={part.status.type === 'running'}
      onAction={onAction}
      initialState={part.result?.formState}
    />
  );
}

const OPENUI_PARAMETERS = z.object({
  ui: z.string().describe(PARAMETER_DESCRIPTION),
});

export const OPENUI_TOOLKIT = defineToolkit({
  [PRESENT_TOOL]: {
    type: 'frontend',
    display: 'standalone',
    description: TOOL_DESCRIPTIONS.present,
    parameters: OPENUI_PARAMETERS,
    execute: async () => ({ displayed: true }),
    render: OpenUIPresentPart,
  },
  [PROMPT_TOOL]: {
    type: 'human',
    display: 'standalone',
    description: TOOL_DESCRIPTIONS.prompt,
    parameters: OPENUI_PARAMETERS,
    render: OpenUIPromptPart,
  },
});

/**
 * Renders assistant text that is itself an OpenUI Lang program directly via OMC's native engine.
 */
export function OpenUIText({ program, isStreaming }: { program: string; isStreaming: boolean }) {
  const aui = useAui();
  const onAction = React.useCallback((event: ActionEvent) => {
    if (event.type === BuiltinActionType.ContinueConversation) {
      aui.thread().append({ role: 'user', content: [{ type: 'text', text: event.humanFriendlyMessage }] });
    } else if (event.type === BuiltinActionType.OpenUrl && isWebURL(event.params?.url)) {
      window.open(event.params.url, '_blank', 'noopener,noreferrer');
    }
  }, [aui]);

  return <OpenUIContent response={program} isStreaming={isStreaming} onAction={onAction} />;
}
