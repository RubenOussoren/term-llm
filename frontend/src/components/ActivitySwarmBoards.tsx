import type { SwarmBoardSummary } from '../api/generated/types';
import { formatDuration, nextRelativeEnd, plural, relativeEnd } from '../domain/session-activity';
import { ActivitySectionTitle } from './ActivityRowParts';
import { Icon } from './Icon';

export function nextSwarmBoardEndRefresh(boards: SwarmBoardSummary[], now: number): number {
  return boards.reduce(
    (next, { ended_at }) =>
      ended_at === undefined ? next : Math.min(next, nextRelativeEnd(ended_at, now)),
    Infinity,
  );
}

export function ActivitySwarmBoards({
  boards,
  now,
  onOpen,
  openerRef,
}: {
  boards: SwarmBoardSummary[];
  now: number;
  onOpen: (id: string) => void;
  openerRef: (id: string, element: HTMLButtonElement | null) => void;
}) {
  if (!boards.length) return null;
  return (
    <section class="activity-swarm-boards" aria-label="Swarm boards">
      <ActivitySectionTitle title="Swarm boards" />
      <div class="activity-rows">
        {boards.map(({ id, label, workers, post_count, started_at, ended_at }) => (
          <button
            type="button"
            class="activity-row"
            key={id}
            ref={(element) => openerRef(id, element)}
            onClick={() => onOpen(id)}
          >
            <span class="activity-state activity-swarm-board-icon" aria-hidden="true">
              <Icon name="message-square-text" />
            </span>
            <span class="activity-copy">
              <bdi class="activity-label">{label.trim() || 'Swarm board'}</bdi>
              <span class="activity-meta">
                {plural(workers, 'worker')} · {plural(post_count, 'post')}
              </span>
            </span>
            <span class="activity-time">
              <span class="activity-duration">
                {ended_at === undefined ? 'Running' : 'Finished'}
              </span>
              <span class="activity-time-context">
                {ended_at === undefined
                  ? formatDuration(Math.max(0, now - started_at))
                  : relativeEnd(ended_at, now)}
              </span>
            </span>
            <span class="activity-chevron" aria-hidden="true">
              <Icon name="chevron-right" />
            </span>
          </button>
        ))}
      </div>
    </section>
  );
}
