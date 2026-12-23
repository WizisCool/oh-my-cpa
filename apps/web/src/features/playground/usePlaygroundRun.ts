import React from 'react';
import { cancelRun, discoverRun } from '../agent/conversation/reconnect';
import { isAbortError } from '../../shared/api/client';
import { createRunStore } from '../../shared/components/workspace/runStore';
import type { RunStore } from '../../shared/components/workspace/runStore';
import { failureCode, streamChat } from './api';
import { applyEvent, createID, editedTurn, retriedTurn } from './state';
import type { StreamEvent, Turn } from './state';
import { isDemoMode } from '../../shared/types/demoMode';

/** One received stream event and when the browser received it, which the event log records. */
export interface ReceivedEvent {
  event: StreamEvent;
  now: number;
}

/** The streaming turn, outside React: `undefined` before the first run of the page. */
export type PlaygroundLiveStore = RunStore<Turn | undefined, ReceivedEvent>;

function reduceLive(turn: Turn | undefined, received: ReceivedEvent): Turn | undefined {
  return turn ? applyEvent(turn, received.event, received.now) : turn;
}

export interface PlaygroundRun {
  /**
   * The conversation as of the last send or settle. The streaming turn appears here as it started;
   * its live state is in `live`, so a token re-renders only what reads the store.
   */
  turns: Turn[];
  live: PlaygroundLiveStore;
  lastRunID: string;
  isRunning: boolean;
  /** Starts a new turn at the end of the conversation. */
  send: (turn: Turn) => void;
  /** Replays the last turn's request snapshot in its place. */
  retry: (turn: Turn) => void;
  /** Replays the last turn with its message's text replaced. */
  edit: (turn: Turn, text: string) => void;
  stop: () => void;
  recover: (signal: AbortSignal, onRecover?: (turn: Turn) => void) => Promise<void>;
  /** Replaces the conversation; refused while a turn is streaming. */
  replaceTurns: (turns: Turn[], lastRunID?: string) => void;
}

/**
 * The conversation and the one stream that may be writing to it.
 *
 * The streaming turn lives in a run store (`createRunStore`) that commits on the frame clock, at
 * most about 30 times a second and never while the tab is hidden; React state changes only when a
 * turn starts and when it settles. The page and the composer therefore render a handful of times
 * per answer however fast the gateway streams, and the transcript reads the live turn itself.
 *
 * Exactly one request is in flight at a time. A second `send` while one is running is refused
 * here rather than trusted to the button state, because the button is not the only way in (Enter,
 * a retry, a suggestion) and a double submission is a second paid request.
 */
export function usePlaygroundRun(language?: string): PlaygroundRun {
  const languageRef = React.useRef(language);
  languageRef.current = language;
  const [turns, setTurns] = React.useState<Turn[]>([]);
  const [lastRunID, setLastRunID] = React.useState('');
  const lastRunIDRef = React.useRef('');
  const [isRunning, setIsRunning] = React.useState(false);
  const controllerRef = React.useRef<AbortController | undefined>(undefined);
  const [live] = React.useState<PlaygroundLiveStore>(() => createRunStore(reduceLive, undefined));
  const isMountedRef = React.useRef(true);

  React.useEffect(() => {
    isMountedRef.current = true;
    return () => {
      isMountedRef.current = false;
      controllerRef.current?.abort();
      controllerRef.current = undefined;
      live.dispose();
    };
  }, [live]);

  const run = React.useCallback(async (turn: Turn, shouldReplaceLast: boolean, isRecovery = false, replacesID?: string) => {
    if (controllerRef.current) return;
    const controller = new AbortController();
    controllerRef.current = controller;
    live.reset(turn);
    setIsRunning(true);
    lastRunIDRef.current = turn.id;
    setLastRunID(turn.id);
    setTurns(previous => isRecovery ? [...previous.filter(item => item.id !== turn.id && item.id !== replacesID), turn] : (shouldReplaceLast ? [...previous.slice(0, -1), turn] : [...previous, turn]));

    try {
      await streamChat(turn.request, controller.signal, event => {
        if (controllerRef.current !== controller || !live.getState()) return;
        live.dispatch({ event, now: Date.now() });
      }, { id: turn.id, turn: { keyLabel: turn.keyLabel, replaces_id: replacesID }, isRecovery, language: languageRef.current, replay: () => {
        if (controllerRef.current !== controller) return;
        live.reset({ ...turn, reply: '', thought: undefined, status: 'running', events: [], eventBytes: 0, isTruncated: false });
      } });
    } catch (error) {
      const current = live.getState();
      if (controllerRef.current === controller && current?.id === turn.id) {
        const now = Date.now();
        live.reset(isAbortError(error)
          ? { ...current, status: 'cancelled', endedAt: now, durationMS: now - turn.startedAt }
          : applyEvent(current, { type: 'error', code: failureCode(error) }, now));
      }
    } finally {
      if (controllerRef.current === controller) {
        controller.abort();
        // The trailing frame is committed before the turn joins the settled list, so whichever of
        // the two a reader sees first already holds the final answer.
        live.flush();
        const settled = live.getState();
        if (settled?.id === turn.id && isMountedRef.current) {
          setTurns(previous => previous.map(item => (item.id === settled.id ? settled : item)));
        }
        controllerRef.current = undefined;
        if (isMountedRef.current) setIsRunning(false);
      }
    }
  }, [live]);

  const send = React.useCallback((turn: Turn) => { void run(turn, false); }, [run]);
  const retry = React.useCallback((turn: Turn) => {
    void run(retriedTurn(turn, createID('turn'), Date.now()), true, false, turn.id);
  }, [run]);
  const edit = React.useCallback((turn: Turn, text: string) => {
    void run(editedTurn(turn, text, createID('turn'), Date.now()), true, false, turn.id);
  }, [run]);
  const stop = React.useCallback(() => {
    const controller = controllerRef.current;
    const current = live.getState();
    if (!controller || !current) return;
    // A replay runs in this page and has no server run to cancel: ending it is the whole stop.
    if (isDemoMode()) controller.abort();
    else void cancelRun('playground', current.id, controller.signal).catch(() => {});
  }, [live]);
  const recover = React.useCallback(async (signal: AbortSignal, onRecover?: (turn: Turn) => void) => {
    if (controllerRef.current) return;
    try {
      const active = await discoverRun<Turn & { replaces_id?: string }>('playground', signal);
      if (!active?.request || signal.aborted || controllerRef.current || !isMountedRef.current || !active.is_running && lastRunIDRef.current === active.id) return;
      const turn = { ...active.request, id: active.id, startedAt: active.started_at_ms, status: 'running' as const };
      onRecover?.(turn);
      await run(turn, false, true, active.request.replaces_id);
    } catch { /* A missing journal leaves the persisted session authoritative. */ }
  }, [run]);
  const replaceTurns = React.useCallback((next: Turn[], acknowledgedID?: string) => {
    if (controllerRef.current) return;
    setTurns(next);
    if (acknowledgedID !== undefined) { lastRunIDRef.current = acknowledgedID; setLastRunID(acknowledgedID); }
  }, []);

  return { turns, live, lastRunID, isRunning, send, retry, edit, stop, recover, replaceTurns };
}
