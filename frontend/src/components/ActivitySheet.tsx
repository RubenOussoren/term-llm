import { useEffect, useLayoutEffect, useRef, useState } from 'preact/hooks';
import type { ActivitySnapshot, ScriptCell } from '../api/endpoints';
import { useStore } from '../app/context';
import {
  activityRows,
  activityUncertain,
  chatActivityTime,
  groupActivityRows,
  nextRelativeEnd,
  tokenTotal,
  type ActivityRow,
  type ActivityTime,
} from '../domain/session-activity';
import type { Session } from '../domain/types';
import { Icon } from './Icon';
import { Overlay } from './Overlay';
import { ActivityJobDetailView } from './ActivityJobDetailView';
import { activityCount, ActivitySectionTitle, ActivityStateIcon } from './ActivityRowParts';
import { ActivityScriptDetailView } from './ActivityScriptDetailView';
import { ActivitySwarmBoardDetailView } from './ActivitySwarmBoardDetailView';
import { ActivitySwarmBoards, nextSwarmBoardEndRefresh } from './ActivitySwarmBoards';
import { ScriptCells } from './ScriptCells';
import './activity.css';

function TimeColumn({ time }: { time: ActivityTime }) {
  return (
    <>
      <span class="activity-time" data-tone={time.tone} aria-hidden="true">
        {time.duration && <span class="activity-duration">{time.duration}</span>}
        {time.context && <span class="activity-time-context">{time.context}</span>}
      </span>
      <span class="visually-hidden">{time.spoken}</span>
    </>
  );
}

/** The conversation whose activity is shown: its agent heads the subagent list. */
function ActivityRoot({
  session,
  metrics,
  time,
}: {
  session: Session;
  metrics?: ActivitySnapshot['metrics'];
  time?: ActivityTime;
}) {
  const meta = [
    [session.activeProvider, session.activeModel].filter(Boolean).join(':'),
    tokenTotal(metrics),
  ]
    .filter(Boolean)
    .join(' · ');
  return (
    <div class="activity-root">
      <span class="activity-root-icon" aria-hidden="true">
        <Icon name="bot" />
      </span>
      <span class="activity-copy">
        <span class="activity-label">
          <span class="activity-agent">{session.agent || 'chat'}</span>{' '}
          <span class="activity-root-here">this chat</span>
        </span>
        {meta && <span class="activity-meta">{meta}</span>}
      </span>
      {time && (
        <>
          <TimeColumn time={time} />
          <span class="activity-chevron" aria-hidden="true" />
        </>
      )}
    </div>
  );
}

function RowContent({ row }: { row: ActivityRow }) {
  return (
    <>
      <ActivityStateIcon state={row.state} />
      <span class="activity-copy">
        <span class="activity-label">
          {row.agent && !row.title ? <span class="activity-agent">{row.agent}</span> : row.title}
        </span>
        {(row.subtitle || (row.agent && row.title)) && (
          <span class="activity-meta">
            {row.agent && row.title && <span class="activity-agent">{row.agent}</span>}
            {row.agent && row.title && row.subtitle && ' · '}
            {row.subtitle}
          </span>
        )}
        <span class="visually-hidden">{row.kind === 'job' ? 'Job run' : 'Agent'}</span>
      </span>
      {row.time && <TimeColumn time={row.time} />}
      {(row.runId || row.sessionId) && (
        <span class="activity-chevron" aria-hidden="true">
          <Icon name="chevron-right" />
        </span>
      )}
    </>
  );
}

function countRows(rows: ActivityRow[]): string {
  const active = rows.filter((row) => row.active).length;
  return activityCount(active, rows.length - active);
}

const earlierLimit = 3;

function visibleRows(rows: ActivityRow[], collapsed: boolean): ActivityRow[] {
  return collapsed ? rows.slice(0, earlierLimit) : rows;
}

function ActivityGroup({
  title,
  rows,
  renderRow,
  onReveal,
  jobSubgroup,
  showCount,
}: {
  title: string;
  rows: ActivityRow[];
  renderRow: (row: ActivityRow) => preact.ComponentChild;
  onReveal?: (first: ActivityRow) => void;
  jobSubgroup?: boolean;
  showCount?: boolean;
}) {
  if (!rows.length) return null;
  const remaining = onReveal ? Math.max(0, rows.length - earlierLimit) : 0;
  return (
    <section
      aria-label={jobSubgroup ? `Jobs, ${title}` : title}
      class={title === 'Earlier' ? 'activity-earlier' : undefined}
    >
      <ActivitySectionTitle
        title={title}
        count={showCount ? countRows(rows) : undefined}
        nested={jobSubgroup}
      />
      <div class="activity-rows">{visibleRows(rows, Boolean(onReveal)).map(renderRow)}</div>
      {remaining > 0 && (
        <button
          type="button"
          class="activity-more"
          aria-label={`Show ${remaining} more earlier ${jobSubgroup ? 'jobs' : 'subagents'}`}
          onClick={() => onReveal?.(rows[earlierLimit])}
        >
          <Icon name="chevron-down" />
          Show {remaining} more
        </button>
      )}
    </section>
  );
}

function nextEndRefresh(rows: ActivityRow[], now: number): number {
  let next = Infinity;
  for (const row of rows) {
    if (!row.active && row.endedAt !== undefined) {
      next = Math.min(next, nextRelativeEnd(row.endedAt, now));
    }
  }
  return next;
}

export function ActivitySheet({ onClose }: { onClose: () => void }) {
  const store = useStore();
  const childStore = store.childSessionStore;
  const scope = childStore.activitySessionId.value;
  const snapshot = childStore.activity.value;
  const scopedSnapshot = snapshot?.session_id === scope ? snapshot : null;
  const chat = scopedSnapshot?.active;
  const scriptRoster = scopedSnapshot?.cells;
  const boards = scopedSnapshot?.swarm_boards ?? [];
  const session = store.activeSession.value;
  const showRoot = session?.id === scope && !store.draftActive.value;
  const anchor = chat?.turn_started_at;
  const turnLabel = chat?.live && !chat.live.before_turn ? 'This turn' : 'Last turn';
  // A detail belongs to the scope that opened it; a script keeps the state it was
  // opened with until a newer roster snapshot arrives.
  const [selected, setSelected] = useState<{
    scope: string;
    key: string;
    runId?: string;
    boardId?: string;
    script?: { cell: ScriptCell; roster?: ScriptCell[] };
  } | null>(null);
  const detail = selected?.scope === scope ? selected : null;
  const [expanded, setExpanded] = useState<Partial<Record<ActivityRow['kind'], string>>>({});
  const expansionKey = `${scope}:${anchor}`;
  const focusRows = useRef(new Map<string, HTMLElement>());
  const listRef = useRef<HTMLDivElement>(null);
  const pendingFocus = useRef('');
  useLayoutEffect(() => {
    if (!detail && pendingFocus.current) {
      const opener = focusRows.current.get(pendingFocus.current);
      if (opener) opener.focus();
      else if (pendingFocus.current.startsWith('board:')) listRef.current?.focus();
      pendingFocus.current = '';
    }
  });
  // The tick requests a render; polls and visibility changes also sample the
  // current time, rather than reusing a timestamp from when the sheet opened.
  const [, setNow] = useState(Date.now);
  const now = Date.now();
  const chatTime = showRoot && chat ? chatActivityTime(chat, now) : undefined;
  const rows = activityRows(scopedSnapshot, now);
  const agents = groupActivityRows(
    rows.filter((row) => row.kind === 'agent'),
    anchor,
  );
  const jobs = groupActivityRows(
    rows.filter((row) => row.kind === 'job'),
    anchor,
  );
  const agentsExpanded = expanded.agent === expansionKey;
  const jobsExpanded = expanded.job === expansionKey;
  const displayedAgents = [...agents.turn, ...visibleRows(agents.earlier, !agentsExpanded)];
  const displayedJobs = [...jobs.turn, ...visibleRows(jobs.earlier, !jobsExpanded)];
  const activityStale = childStore.activityStale.value;
  const uncertain = activityUncertain(scopedSnapshot, activityStale);
  const ticking =
    !detail &&
    (chatTime?.advancing === true ||
      displayedAgents.some((row) => row.time?.advancing) ||
      displayedJobs.some((row) => row.time?.advancing) ||
      boards.some((board) => board.ended_at === undefined));
  const refreshAt =
    detail || ticking
      ? Infinity
      : Math.min(
          nextEndRefresh(displayedAgents, now),
          nextEndRefresh(displayedJobs, now),
          nextSwarmBoardEndRefresh(boards, now),
        );
  useEffect(() => {
    if (!ticking && refreshAt === Infinity) return;
    let cancelTimer: (() => void) | undefined;
    const tick = () => {
      if (document.visibilityState === 'visible') setNow(Date.now());
    };
    const schedule = () => {
      cancelTimer?.();
      if (document.visibilityState !== 'visible') return;
      if (ticking) {
        const timer = window.setInterval(tick, 1000);
        cancelTimer = () => window.clearInterval(timer);
      } else {
        // Timers are monotonic; a coarse or adjusted wall clock can still be
        // short of the boundary, and an unchanged render would not re-arm.
        const timer = window.setTimeout(
          () => (Date.now() < refreshAt ? schedule() : tick()),
          Math.max(0, refreshAt - Date.now()),
        );
        cancelTimer = () => window.clearTimeout(timer);
      }
    };
    const onVisibility = () => {
      tick();
      schedule();
    };
    schedule();
    document.addEventListener('visibilitychange', onVisibility);
    return () => {
      cancelTimer?.();
      document.removeEventListener('visibilitychange', onVisibility);
    };
  }, [ticking, refreshAt]);
  const reveal = (row: ActivityRow) => {
    pendingFocus.current = row.key;
    setExpanded((previous) => ({ ...previous, [row.kind]: expansionKey }));
  };
  const openSession = (id: string) => {
    onClose();
    const session = store.sessions.peek().find((entry) => entry.id === id);
    if (session) void store.selectSession(session);
    else void store.resolveAndSelectSession(id, false, { newChatOnMiss: false });
  };
  const bindFocus = (key: string, element: HTMLElement | null) => {
    if (element) focusRows.current.set(key, element);
    else focusRows.current.delete(key);
  };
  const renderRow = (row: ActivityRow) => {
    const bind = (element: HTMLElement | null) => bindFocus(row.key, element);
    return row.runId || row.sessionId ? (
      <button
        type="button"
        class="activity-row"
        key={row.key}
        ref={bind}
        onClick={() =>
          row.runId
            ? setSelected({ scope, runId: row.runId, key: row.key })
            : openSession(row.sessionId!)
        }
      >
        <RowContent row={row} />
      </button>
    ) : (
      <div class="activity-row" key={row.key} ref={bind} tabIndex={-1}>
        <RowContent row={row} />
      </div>
    );
  };
  const back = () => {
    pendingFocus.current = detail?.key || '';
    setSelected(null);
  };
  const script = detail?.script;
  const boardId = detail?.boardId;
  return (
    <Overlay title="Activity" className="activity-panel" onClose={onClose} focusContent={false}>
      {detail?.runId ? (
        <ActivityJobDetailView
          key={`${scope}:${detail.runId}`}
          scope={scope}
          runId={detail.runId}
          onBack={back}
          openSession={openSession}
        />
      ) : boardId !== undefined ? (
        <ActivitySwarmBoardDetailView
          key={`${scope}:board:${boardId}`}
          scope={scope}
          board={boards.find((board) => board.id === boardId)}
          onBack={back}
        />
      ) : script ? (
        <ActivityScriptDetailView
          key={`${scope}:${script.cell.cell_id}`}
          scope={scope}
          cell={
            (scriptRoster !== script.roster &&
              scriptRoster?.find((cell) => cell.cell_id === script.cell.cell_id)) ||
            script.cell
          }
          onBack={back}
        />
      ) : (
        <>
          {showRoot && (
            <ActivityRoot session={session} metrics={scopedSnapshot?.metrics} time={chatTime} />
          )}
          <div class="activity-list" ref={listRef} tabIndex={-1}>
            <ActivitySwarmBoards
              boards={boards}
              now={now}
              onOpen={(id) => setSelected({ scope, key: `board:${id}`, boardId: id })}
              openerRef={(id, element) => bindFocus(`board:${id}`, element)}
            />
            <ActivityGroup
              title={anchor === undefined ? 'Subagents' : turnLabel}
              rows={agents.turn}
              renderRow={renderRow}
              showCount={!uncertain}
            />
            <ActivityGroup
              title="Earlier"
              rows={agents.earlier}
              renderRow={renderRow}
              showCount={!uncertain}
              onReveal={agentsExpanded ? undefined : reveal}
            />
            {anchor === undefined ? (
              <ActivityGroup
                title="Jobs"
                rows={jobs.turn}
                renderRow={renderRow}
                showCount={!uncertain}
              />
            ) : (
              (jobs.turn.length > 0 || jobs.earlier.length > 0) && (
                <section aria-label="Jobs">
                  <ActivitySectionTitle
                    title="Jobs"
                    count={uncertain ? undefined : countRows([...jobs.turn, ...jobs.earlier])}
                  />
                  <ActivityGroup
                    title={turnLabel}
                    rows={jobs.turn}
                    renderRow={renderRow}
                    jobSubgroup
                  />
                  <ActivityGroup
                    title="Earlier"
                    rows={jobs.earlier}
                    renderRow={renderRow}
                    jobSubgroup
                    onReveal={jobsExpanded ? undefined : reveal}
                  />
                </section>
              )
            )}
            {!!scriptRoster?.length && (
              <ScriptCells
                key={scope}
                sessionId={scope}
                roster={scriptRoster}
                onOpen={(cell) =>
                  setSelected({
                    scope,
                    key: `script:${cell.cell_id}`,
                    script: { cell, roster: scriptRoster },
                  })
                }
                openerRef={(id, element) => bindFocus(`script:${id}`, element)}
              />
            )}
          </div>
          {!rows.length && !scriptRoster?.length && !boards.length && (
            <p class="activity-notice">
              {uncertain
                ? 'Related activity could not be fully determined.'
                : 'No related activity in this snapshot.'}
            </p>
          )}
          {activityStale && (
            <p class="activity-notice" role="status">
              Activity could not be refreshed.{scopedSnapshot && ' Showing the last snapshot.'}
            </p>
          )}
          {scopedSnapshot?.agents_availability === 'unavailable' && (
            <p class="activity-notice">Agent activity is unavailable.</p>
          )}
        </>
      )}
    </Overlay>
  );
}
