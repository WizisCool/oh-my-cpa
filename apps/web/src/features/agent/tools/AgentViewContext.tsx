import React from 'react';
import { createRunStore, shallowEqual, useRunSelector } from '../../../shared/components/workspace/runStore';
import { ledgerSummary, runPhase } from '../conversation/ledger';
import type { LedgerSummary, RunPhase } from '../conversation/ledger';
import { applyAgentEvent, EMPTY_FRAME } from '../conversation/runReducer';
import type { Trace } from '../conversation/types';
import type { Capability, Operation } from '../state';
import { mergeTrace } from '../thread';
import type { AgentLiveStore } from '../useAgentRun';

/**
 * What the Agent's message views read beside the message itself, split by how often it changes.
 *
 * A context re-renders every reader when its value changes, so one value holding the run's frame
 * redrew the whole transcript for every token. Actions never change; the catalogue changes when the
 * registry, the pending decision or the newest turn does; and the run itself is not a context value
 * at all but a store, read by each view through a selector of just what it draws.
 */

export interface AgentActions {
  /** Asks the newest turn's question again in its place. */
  retryTurn: () => void;
  /** Puts the newest turn's message back in the composer; sending it replaces the turn. */
  editTurn: () => void;
  /** Puts text in the composer for the operator to finish, without sending it. */
  composeMessage: (message: string) => void;
}

export interface AgentCatalog {
  capabilities: readonly Capability[];
  /** The operation the conversation waits on, once read. */
  pendingOperation?: Operation;
  /** The newest turn's id when it may be retried or edited; empty otherwise. */
  replaceableTurnID: string;
}

/** The run in flight and the calls already stored; the value changes only at a run's edges. */
export interface AgentRunView {
  live: AgentLiveStore;
  isRunning: boolean;
  startedAtMS: number;
  /** The call point the run was sent to, named while the run waits for it. */
  model: string;
  /** Every stored call by id. */
  stored: ReadonlyMap<string, Trace>;
  /** The stored calls of each turn. */
  turns: ReadonlyMap<string, readonly Trace[]>;
}

const noop = () => {};
export const AgentActionsContext = React.createContext<AgentActions>({ retryTurn: noop, editTurn: noop, composeMessage: noop });
export const AgentCatalogContext = React.createContext<AgentCatalog>({ capabilities: [], replaceableTurnID: '' });
export const AgentRunContext = React.createContext<AgentRunView>({
  live: createRunStore(applyAgentEvent, EMPTY_FRAME),
  isRunning: false,
  startedAtMS: 0,
  model: '',
  stored: new Map(),
  turns: new Map(),
});

export const useAgentActions = () => React.useContext(AgentActionsContext);
export const useAgentCatalog = () => React.useContext(AgentCatalogContext);
export const useAgentRunView = () => React.useContext(AgentRunContext);

/** A call as the run in flight reports it. Re-renders only when that call changes. */
export function useLiveTrace(id: string): Trace | undefined {
  const { live } = useAgentRunView();
  return useRunSelector(live, frame => frame.traces.find(trace => trace.id === id));
}

/** A call wherever it stands: stored, in flight, or stored and being continued. */
export function useTrace(id: string): Trace | undefined {
  const { stored } = useAgentRunView();
  return mergeTrace(stored.get(id), useLiveTrace(id));
}

/** Several calls at once, for a ledger's own line and axis. Keeps its array while none of them changes. */
export function useTraces(ids: readonly string[]): readonly Trace[] {
  const { live, stored } = useAgentRunView();
  return useRunSelector(
    live,
    frame => ids.flatMap(id => mergeTrace(stored.get(id), frame.traces.find(trace => trace.id === id)) ?? []),
    shallowEqual,
  );
}

const NO_TRACES: readonly Trace[] = [];

/** What a stored turn's calls add up to. Settled, so a run in flight never re-renders its reader. */
export function useLedgerSummary(turnID: string): LedgerSummary {
  const traces = useAgentRunView().turns.get(turnID) ?? NO_TRACES;
  return React.useMemo(() => ledgerSummary(traces), [traces]);
}

/** What the run is doing. Re-renders on a change of phase, not on a token. */
export function useRunPhase(): RunPhase {
  return useRunSelector<ReturnType<AgentLiveStore['getSnapshot']>, RunPhase>(useAgentRunView().live, runPhase, shallowEqual);
}
