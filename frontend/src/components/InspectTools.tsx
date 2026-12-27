import { useLayoutEffect, useMemo, useRef, useState } from 'preact/hooks';
import type { InspectDefinition, InspectDefinitions, SessionInspect } from '../domain/inspect';
import {
  definitionForCall,
  definitionsFor,
  filterDefinitions,
  stateLabel,
} from '../domain/inspect-tools';
import { InspectToolDetail } from './InspectToolDetail';
import { InspectToolSummary } from './InspectToolSummary';
import { useMediaQuery } from './useMediaQuery';
import { inspectDetailText } from './InspectToolParameters';

type Target = { name: string; serial: number };
type Props = { data: SessionInspect; target?: Target; onBack: () => void; active?: boolean };
type Filters = { query: string; source: string; state: string };
type View = Filters & { selected?: string; detail: boolean };
type Group = { server?: string; status?: string; rows: InspectDefinition[] };

const all: Filters = { query: '', source: 'all', state: 'all' };
const states = ['pinned', 'active', 'deferred', 'client_deferred', 'pending_reload', 'unknown'];

function compare(a: string, b: string) {
  return a < b ? -1 : a > b ? 1 : 0;
}

function sortRows(rows: InspectDefinition[]) {
  return [...rows].sort(
    (a, b) =>
      Number(b.source === 'mcp') - Number(a.source === 'mcp') ||
      compare(a.server ?? '', b.server ?? '') ||
      compare(a.original_name || a.name, b.original_name || b.name) ||
      compare(a.name, b.name) ||
      compare(a.id, b.id),
  );
}

function serverGroups(
  definitions: InspectDefinitions,
  rows: InspectDefinition[],
  filters: Filters,
) {
  const servers = new Map<string, Group>();
  const local: Group = { rows: [] };
  for (const row of rows) {
    if (row.source !== 'mcp') {
      local.rows.push(row);
      continue;
    }
    const server = row.server ?? '';
    const group = servers.get(server) ?? { server, rows: [] };
    group.rows.push(row);
    servers.set(server, group);
  }
  const populated = new Set(
    definitions.rows.filter((row) => row.source === 'mcp').map((row) => row.server),
  );
  for (const server of definitions.servers ?? []) {
    const group = servers.get(server.name);
    if (group) group.status = server.status;
    else if (
      !populated.has(server.name) &&
      ['all', 'mcp', `server:${server.name}`].includes(filters.source) &&
      server.name.toLowerCase().includes(filters.query.trim().toLowerCase())
    )
      servers.set(server.name, { server: server.name, status: server.status, rows: [] });
  }
  const groups = [...servers.values()].sort((a, b) => compare(a.server ?? '', b.server ?? ''));
  if (local.rows.length) groups.push(local);
  return groups;
}

function ToolList({
  groups,
  selected,
  onSelect,
  list,
}: {
  groups: Group[];
  selected?: string;
  onSelect: (row: InspectDefinition) => void;
  list: { current: HTMLDivElement | null };
}) {
  function moveFocus(event: KeyboardEvent, current: HTMLButtonElement) {
    if (!['ArrowUp', 'ArrowDown', 'Home', 'End'].includes(event.key)) return;
    const buttons = Array.from(
      list.current?.querySelectorAll<HTMLButtonElement>('.inspect-tools-row') ?? [],
    );
    const index = buttons.indexOf(current);
    let next = index;
    if (event.key === 'Home') next = 0;
    if (event.key === 'End') next = buttons.length - 1;
    if (event.key === 'ArrowUp') next = Math.max(0, index - 1);
    if (event.key === 'ArrowDown') next = Math.min(buttons.length - 1, index + 1);
    event.preventDefault();
    buttons[next]?.focus();
  }

  return (
    <div
      class="inspect-tools-list"
      ref={list}
      role="region"
      aria-label="Definitions list"
      tabIndex={0}
    >
      {groups.map((group) => (
        <section
          class="inspect-tools-group"
          key={group.server === undefined ? 'local' : `mcp:${group.server}`}
        >
          <h3 class="inspect-tools-group-heading">
            {group.server === undefined
              ? `Local tools · ${group.rows.length}`
              : group.server
                ? `MCP / ${inspectDetailText(group.server)}`
                : 'MCP'}
          </h3>
          {group.status && (
            <p class="inspect-tools-server-status">{inspectDetailText(group.status)}</p>
          )}
          {group.rows.map((row) => (
            <button
              class="inspect-tools-row"
              type="button"
              key={row.id}
              title={inspectDetailText(row.name)}
              aria-current={selected === row.id ? 'true' : undefined}
              onClick={() => onSelect(row)}
              onKeyDown={(event) => moveFocus(event, event.currentTarget)}
            >
              <span class="inspect-tools-row-name">
                {inspectDetailText(row.original_name || row.name)}
              </span>
              {row.source === 'helper' || row.state ? (
                <span class="inspect-tools-row-state" data-state={row.state}>
                  {row.source === 'helper' ? 'Discovery helper' : stateLabel(row.state)}
                </span>
              ) : null}
            </button>
          ))}
        </section>
      ))}
    </div>
  );
}

// Browsing and call jumps have separate state: a jump can reveal a row hidden
// by filters without changing the user's usual list or selection.
function SessionTools({ data, target, onBack, active = true }: Props) {
  const narrow = useMediaQuery('(max-width: 640px)');
  const runtime = data.header.runtime;
  const definitions = useMemo(() => definitionsFor(runtime), [runtime]);
  const list = useRef<HTMLDivElement>(null);
  const narrowBack = useRef<HTMLButtonElement>(null);
  const jumpBack = useRef<HTMLButtonElement>(null);
  const detail = useRef<HTMLDivElement>(null);
  const focusAfter = useRef<'list' | 'detail' | undefined>(undefined);
  const [normal, setNormal] = useState<View>({ ...all, detail: false });
  const [jump, setJump] = useState<{ serial: number; view: View }>();
  const currentJump = target && jump?.serial === target.serial ? jump.view : undefined;
  const match =
    target && !currentJump ? definitionForCall(definitions?.rows ?? [], target.name) : undefined;
  const view: View = target
    ? (currentJump ?? { ...all, selected: match?.id, detail: true })
    : normal;
  const rows = sortRows(
    filterDefinitions(definitions?.rows ?? [], view.query, view.source, view.state),
  );
  const retained = view.selected
    ? definitions?.rows.find((row) => row.id === view.selected)
    : undefined;
  const selected = retained ?? (!target && !view.selected ? rows[0] : undefined);
  const missing = !!definitions && !!view.selected && !retained;
  const hiddenSelection = !!retained && !rows.some((row) => row.id === retained.id);
  const filtered = !!view.query || view.source !== 'all' || view.state !== 'all';

  const selectedId = selected?.id;
  useLayoutEffect(() => {
    if (detail.current) detail.current.scrollTop = 0;
  }, [selectedId, view.detail]);
  const matchedId = match?.id;
  const jumpSerial = target?.serial;
  useLayoutEffect(() => {
    if (jumpSerial !== undefined) {
      if (!currentJump && definitions)
        setJump({ serial: jumpSerial, view: { ...all, selected: matchedId, detail: true } });
    } else {
      if (jump) setJump(undefined);
      if (active && !normal.selected && selectedId) setNormal({ ...normal, selected: selectedId });
    }
  }, [active, jumpSerial, currentJump, definitions, jump, normal, selectedId, matchedId]);
  useLayoutEffect(() => {
    if (!active || jumpSerial === undefined) return;
    (detail.current ?? jumpBack.current)?.focus();
    list.current?.querySelector('[aria-current="true"]')?.scrollIntoView?.({ block: 'nearest' });
  }, [active, jumpSerial]);

  useLayoutEffect(() => {
    if (!active || !focusAfter.current) return;
    if (focusAfter.current === 'list') {
      (
        list.current?.querySelector<HTMLButtonElement>('[aria-current="true"]') ?? list.current
      )?.focus();
    } else if (narrowBack.current?.getClientRects().length) detail.current?.focus();
    focusAfter.current = undefined;
  }, [active, currentJump, normal]);

  function update(next: View) {
    if (target) setJump({ serial: target.serial, view: next });
    else setNormal(next);
  }

  function changeFilters(filters: Filters) {
    const hits = sortRows(
      filterDefinitions(definitions?.rows ?? [], filters.query, filters.source, filters.state),
    );
    update({
      ...filters,
      selected: hits.find((row) => row.id === view.selected)?.id ?? hits[0]?.id,
      detail: false,
    });
  }

  const sources = definitions
    ? [
        ...new Set([
          ...(definitions.servers ?? []).map((server) => server.name),
          ...definitions.rows.flatMap((row) =>
            row.source === 'mcp' && row.server ? [row.server] : [],
          ),
        ]),
      ]
        .sort(compare)
        .map((server) => ({ value: `server:${server}`, server }))
    : [];

  return (
    <section class="inspect-tools" aria-label="Tool definitions browser">
      {target && (
        <button class="inspect-tools-jump-back" type="button" ref={jumpBack} onClick={onBack}>
          Back to call
        </button>
      )}
      {target && !selected && !view.selected && !filtered && (
        <p class="inspect-tools-notice" role="status">
          No matching current definition.
        </p>
      )}
      {!definitions ? (
        <p class="inspect-tools-empty" role="status">
          {!runtime.loaded
            ? 'Tool definitions aren’t saved with the conversation. Send a message to load the current tools.'
            : runtime.unavailable_reason === 'runtime_busy'
              ? 'The runtime is busy. Refresh after this turn.'
              : 'Tool definitions are unavailable. Try Refresh.'}
        </p>
      ) : (
        <>
          <InspectToolSummary definitions={definitions} />
          <div class="inspect-tools-filters">
            <select
              aria-label="Source"
              value={view.source}
              onChange={(event) => changeFilters({ ...view, source: event.currentTarget.value })}
            >
              <option value="all">All sources</option>
              <option value="local">Local tools</option>
              <option value="mcp">MCP</option>
              {sources.map(({ value, server }) => (
                <option key={value} value={value}>
                  MCP / {inspectDetailText(server)}
                </option>
              ))}
              {view.source.startsWith('server:') &&
                !sources.some(({ value }) => value === view.source) && (
                  <option value={view.source}>Server no longer available</option>
                )}
            </select>
            <select
              aria-label="State"
              value={view.state}
              onChange={(event) => changeFilters({ ...view, state: event.currentTarget.value })}
            >
              <option value="all">All states</option>
              {states.map((state) => (
                <option key={state} value={state}>
                  {stateLabel(state)}
                </option>
              ))}
            </select>
            <input
              type="search"
              aria-label="Filter by server or tool"
              placeholder="Filter by server or tool…"
              value={view.query}
              onInput={(event) => changeFilters({ ...view, query: event.currentTarget.value })}
            />
            <span class="inspect-tools-count" role="status">
              {rows.length} of {definitions.rows.length}
            </span>
          </div>
          {missing && (
            <p class="inspect-tools-notice" role="status">
              The selected definition is no longer available.
            </p>
          )}
          {hiddenSelection && (
            <p class="inspect-tools-notice" role="status">
              The selected definition no longer matches your filters.
            </p>
          )}
          {!rows.length && filtered && (
            <div class="inspect-tools-empty">
              <p>No definitions match your filters.</p>
              <button type="button" onClick={() => changeFilters(all)}>
                Clear filters
              </button>
            </div>
          )}
          <div class="inspect-tools-layout" data-detail={!!(view.detail && selected)}>
            <ToolList
              groups={serverGroups(definitions, rows, view)}
              list={list}
              selected={selected?.id}
              onSelect={(row) => {
                focusAfter.current = 'detail';
                update({ ...view, selected: row.id, detail: true });
              }}
            />
            {selected && (
              <div
                class="inspect-tools-detail"
                role="region"
                aria-label="Selected tool definition"
                ref={detail}
                tabIndex={-1}
              >
                <button
                  type="button"
                  class="inspect-tools-detail-back"
                  ref={narrowBack}
                  onClick={() => {
                    focusAfter.current = 'list';
                    update({ ...view, detail: false });
                  }}
                >
                  Back to list
                </button>
                {active && (!narrow || view.detail) && (
                  <InspectToolDetail key={selected.id} data={data} row={selected} />
                )}
              </div>
            )}
          </div>
        </>
      )}
    </section>
  );
}

export function InspectTools(props: Props) {
  return <SessionTools key={props.data.session_id} {...props} />;
}
