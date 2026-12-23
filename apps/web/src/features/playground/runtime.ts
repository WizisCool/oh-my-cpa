import React from 'react';
import { AssistantRuntimeProvider, useExternalStoreRuntime } from '@assistant-ui/react';
import type { AppendMessage, AssistantRuntime, AttachmentAdapter, ThreadMessageLike } from '@assistant-ui/react';
import { useRunSelector } from '../../shared/components/workspace/runStore';
import { extractThinking, withLiveTurn } from './state';
import type { Turn } from './state';
import type { PlaygroundLiveStore } from './usePlaygroundRun';

/** The stored Playground turn a message was made from, for its own views to read. */
export interface PlaygroundMessageCustom {
  turn: Turn;
  [key: string]: unknown;
}

function messageStatus(turn: Turn): NonNullable<ThreadMessageLike['status']> {
  switch (turn.status) {
    case 'running':
      return { type: 'running' };
    case 'success':
      return { type: 'complete', reason: 'stop' };
    case 'cancelled':
      return { type: 'incomplete', reason: 'cancelled' };
    default:
      return { type: 'incomplete', reason: 'error', error: turn.error?.code ?? 'gateway_unavailable' };
  }
}

/**
 * A turn's two messages, built once per turn object. A settled turn keeps its object for as long
 * as it is in the conversation, so its messages keep their identity too and the thread never
 * re-renders an answer that did not change; only the streaming turn is rebuilt per commit.
 */
const MESSAGES = new WeakMap<Turn, ThreadMessageLike[]>();

function turnMessages(turn: Turn): ThreadMessageLike[] {
  const cached = MESSAGES.get(turn);
  if (cached) return cached;
  const text = turn.user.content.flatMap(part => (part.type === 'text' ? [part.text] : [])).join('\n');
  const reply = turn.thought !== undefined ? turn.reply : extractThinking(turn.reply).reply;
  const messages: ThreadMessageLike[] = [
    { id: `${turn.id}:user`, role: 'user' as const, content: [{ type: 'text' as const, text }], metadata: { custom: { turn } satisfies PlaygroundMessageCustom } },
    {
      id: `${turn.id}:assistant`,
      role: 'assistant' as const,
      content: [{ type: 'text' as const, text: reply }],
      status: messageStatus(turn),
      metadata: { custom: { turn } satisfies PlaygroundMessageCustom },
    },
  ];
  MESSAGES.set(turn, messages);
  return messages;
}

/**
 * The Playground's turns as assistant-ui messages.
 *
 * The turn - request snapshot, stream events, timings - stays the Playground's own; the messages
 * carry it in their metadata for the views, plus the plain text the framework's copy action reads.
 * Ids are the turn's, so a streaming answer keeps its message while it grows.
 */
export function playgroundMessages(turns: readonly Turn[]): ThreadMessageLike[] {
  return turns.flatMap(turnMessages);
}

/** The text and images a composer submission carries. */
export function submissionContent(message: AppendMessage): { text: string; images: string[] } {
  const text = message.content.flatMap(part => (part.type === 'text' ? [part.text] : [])).join('\n');
  const images = (message.attachments ?? []).flatMap(attachment => (attachment.content ?? []).flatMap(part => (part.type === 'image' ? [part.image] : [])));
  return { text, images };
}

export interface PlaygroundRuntimeOptions {
  turns: Turn[];
  live: PlaygroundLiveStore;
  isRunning: boolean;
  isDisabled: boolean;
  isSendDisabled: boolean;
  attachments: AttachmentAdapter;
  onSend: (text: string, images: string[]) => void;
  onReload: () => void;
  onEdit: (text: string) => void;
  onCancel: () => void;
}

/**
 * The Playground's ExternalStore adapter. Sending, regenerating and editing the last message all
 * land in `usePlaygroundRun`, which keeps its one-request-at-a-time rule and its OpenAI-shaped
 * protocol; the framework only renders and routes the operator's actions.
 *
 * The live turn is read as a transition, so a burst of tokens never delays a keystroke in the
 * composer; the settled list wins over a live frame that has not caught up (`withLiveTurn`).
 */
export function usePlaygroundThreadRuntime(options: PlaygroundRuntimeOptions): AssistantRuntime {
  const optionsRef = React.useRef(options);
  optionsRef.current = options;
  const live = useRunSelector(options.live, turn => turn, Object.is, { isTransition: true });
  const messages = React.useMemo(() => playgroundMessages(withLiveTurn(options.turns, live)), [options.turns, live]);
  return useExternalStoreRuntime<ThreadMessageLike>({
    messages,
    convertMessage: message => message,
    isRunning: options.isRunning,
    isDisabled: options.isDisabled,
    isSendDisabled: options.isSendDisabled,
    adapters: { attachments: options.attachments },
    onNew: async message => {
      const { text, images } = submissionContent(message);
      optionsRef.current.onSend(text, images);
    },
    onReload: async () => {
      optionsRef.current.onReload();
    },
    onEdit: async message => {
      optionsRef.current.onEdit(submissionContent(message).text);
    },
    onCancel: async () => {
      optionsRef.current.onCancel();
    },
  });
}

export interface PlaygroundRuntimeProviderProps extends PlaygroundRuntimeOptions {
  /** Holds the runtime for the page's own imperative needs: resetting the composer, counting images. */
  runtimeRef: React.MutableRefObject<AssistantRuntime | undefined>;
  children: React.ReactNode;
}

/**
 * Owns the runtime, so the live turn re-renders this component and the thread's subscribers -
 * never the page. The page's children are created by the page and keep their identity while this
 * component re-renders, so React skips them; the transcript updates through the runtime's store.
 */
export function PlaygroundRuntimeProvider({ runtimeRef, children, ...options }: PlaygroundRuntimeProviderProps) {
  const runtime = usePlaygroundThreadRuntime(options);
  runtimeRef.current = runtime;
  return React.createElement(AssistantRuntimeProvider, { runtime }, children);
}
