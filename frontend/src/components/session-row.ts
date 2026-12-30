import { computed } from '@preact/signals';
import { useMemo } from 'preact/hooks';
import { useStore } from '../app/context';
import type { Session } from '../domain/types';

export function sessionMessageCount(session: Session): number {
  if (Number.isFinite(session.messageCount)) return Math.max(0, session.messageCount || 0);
  return session.messages.filter(
    (message) => message.role === 'user' || message.role === 'assistant',
  ).length;
}

export function sessionRelativeTime(value: number): string {
  const difference = Math.max(0, Date.now() - value);
  if (difference < 45_000) return 'just now';
  if (difference < 3_600_000) return `${Math.max(1, Math.floor(difference / 60_000))}m ago`;
  if (difference < 86_400_000) return `${Math.max(1, Math.floor(difference / 3_600_000))}h ago`;
  if (difference < 604_800_000) return `${Math.max(1, Math.floor(difference / 86_400_000))}d ago`;
  const date = new Date(value);
  const month = date.toLocaleString(undefined, { month: 'short' });
  return date.getFullYear() === new Date().getFullYear()
    ? `${date.getDate()} ${month}`
    : `${month} ${date.getFullYear()}`;
}

export function useSessionRowStatus(session: Session) {
  const store = useStore();
  const localPendingInteractionCount = useMemo(
    () =>
      computed(
        () =>
          store.interactionOrder.value
            .map((key) => store.interactions.value[key])
            .filter(
              (entry) =>
                entry?.sessionId === session.id &&
                ['waiting', 'dismissed', 'submitting', 'failed'].includes(entry.state),
            ).length,
      ),
    [store, session.id],
  ).value;
  const needsInput = Boolean(session.interactionRequired || localPendingInteractionCount > 0);
  const running = useMemo(
    () =>
      computed(() => {
        const projection = store.runs.value[session.id];
        return (
          // A parked background run has no transport; the server's activeRun
          // flag keeps it lit while the event feed reconnects.
          Boolean(
            projection &&
            ['connecting', 'checking', 'streaming', 'cancelling'].includes(projection.run.status) &&
            (session.activeRun ||
              store.runEngine.hasActiveResponseTransport(session.id, projection.run.responseId)),
          ) ||
          Boolean(
            store.services.eventFeedHealthy.value && (session.activeRun || session.activeChildren),
          )
        );
      }),
    [store, session],
  ).value;
  const unseen = !needsInput && !running && Boolean(session.attentionUnseen);
  const attentionLabel = needsInput
    ? localPendingInteractionCount > 1 || (session.pendingInteractionCount || 0) > 1
      ? `${Math.max(localPendingInteractionCount, session.pendingInteractionCount || 0)} decisions waiting`
      : 'Waiting for your input'
    : running
      ? 'Running'
      : unseen
        ? session.attentionOutcome === 'failed'
          ? 'Failed, not yet visited'
          : session.attentionOutcome === 'orphaned'
            ? 'Recovery required, not yet visited'
            : session.attentionOutcome === 'cancelled'
              ? 'Cancelled with output, not yet visited'
              : 'Completed, not yet visited'
        : '';
  const messageCount = sessionMessageCount(session);
  const fork = session.branchParentSessionId
    ? session.branchParentNumber
      ? `Fork of #${session.branchParentNumber}`
      : 'Fork of an earlier path'
    : '';
  return { needsInput, running, unseen, attentionLabel, fork, messageCount };
}
