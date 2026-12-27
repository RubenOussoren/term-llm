import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { StoreContext } from '../app/context';
import type {
  InspectBlock,
  InspectDefinition,
  InspectRuntime,
  SessionInspect,
  SessionInspectBodies,
} from '../domain/inspect';
import * as clipboard from '../platform/clipboard';
import { AppStore } from '../stores/app-store';
import { testConfig, testSession } from '../stores/store-test-fixtures';
import { InspectModal } from './InspectModal';

const markup = '<img src=x onerror=alert(1)>';
const ref = (index: number) => `runtime.definition.${index.toString(16).padStart(64, '0')}`;

function mcp(
  index: number,
  server: string,
  original: string,
  state: InspectDefinition['state'],
  extra: Partial<InspectDefinition> = {},
): InspectDefinition {
  return {
    id: `mcp-${index}`,
    name: `${server}__${original}`,
    source: 'mcp',
    server,
    original_name: original,
    state,
    delivery: state === 'deferred' ? 'catalogue' : 'direct',
    block_id: ref(index),
    catalogue_id: ref(index + 100),
    ...extra,
  };
}

const github = mcp(1, 'github', 'search_issues', 'active', {
  namespace: 'github_tools',
  child_name: 'search_issues',
  description: `GitHub issue search ${markup}`,
  reason: 'Loaded by tool search',
});
const linear = mcp(2, 'linear', 'search_issues', 'deferred', {
  name: 'linear__search_issues_2',
  namespace: 'linear_tools',
  child_name: 'search_issues',
  description: 'Linear issue search',
});
const rows: InspectDefinition[] = [
  ...['shell', 'read_file', 'write_file', 'edit_file', 'grep', 'glob', 'plan', 'skills'].map(
    (name): InspectDefinition => ({ id: `local-${name}`, name, source: 'local' }),
  ),
  github,
  linear,
  mcp(3, 'github', 'get_issue', 'pinned'),
  mcp(4, 'linear', 'get_issue', 'active'),
  mcp(5, 'github', 'create_issue', 'deferred'),
  mcp(6, 'docs', 'search_pages', 'deferred'),
  mcp(7, 'docs', 'read_page', 'deferred'),
];

const inspectedRuntime = (entries = rows): InspectRuntime => ({
  loaded: true,
  definitions: {
    snapshot_id: 'tool-snapshot',
    basis: 'last_plan',
    servers: ['github', 'linear', 'docs'].map((name) => ({ name, status: 'Ready' })),
    rows: entries,
  },
});

function toolCall(title: string, name: string, sequence: number): InspectBlock {
  return {
    id: `m${sequence}.p0.tool_call`,
    kind: 'tool_call',
    sequence,
    title,
    tool: { name },
    preview: `Arguments for ${title}`,
    has_body: true,
  };
}

const snapshot = (runtime = inspectedRuntime(), blocks: InspectBlock[] = []): SessionInspect => ({
  schema_version: 1,
  session_id: 's1',
  transcript_rev: 42,
  scope: 'runtime_history',
  header: { runtime },
  blocks,
});

const bodyReply = (id: string, data: unknown): SessionInspectBodies => {
  const text = JSON.stringify(data);
  return {
    transcript_rev: 42,
    bodies: [{ id, format: 'json', text, total_bytes: text.length }],
  };
};

const definition = (row: Pick<InspectDefinition, 'name' | 'description'>, parameter: string) => ({
  name: row.name,
  description: row.description,
  schema: {
    type: 'object',
    required: ['query'],
    properties: { query: { type: 'string', description: parameter } },
  },
});

const stores: AppStore[] = [];
afterEach(() => {
  for (const store of stores.splice(0)) store.dispose();
  vi.restoreAllMocks();
});

function fixture(
  data: SessionInspect,
  readBodies: (id: string, ids: string[]) => Promise<SessionInspectBodies> = async (_id, ids) => ({
    transcript_rev: data.transcript_rev,
    bodies: [],
    missing: ids,
  }),
) {
  const store = new AppStore(testConfig);
  stores.push(store);
  store.sessions.value = [testSession()];
  store.activeSessionId.value = data.session_id;
  store.draftActive.value = false;
  store.modal.value = 'inspect';
  store.endpoints.sessionInspect = vi.fn(async () => data);
  const read = vi.fn(readBodies);
  store.endpoints.sessionInspectBodies = read;
  const view = render(
    <StoreContext.Provider value={store}>
      <InspectModal />
    </StoreContext.Provider>,
  );
  return { read, ...view };
}

const button = (name: string | RegExp) => screen.getByRole('button', { name });
const filter = () => screen.getByRole('searchbox', { name: 'Filter by server or tool' });
const source = () => screen.getByRole('combobox', { name: 'Source' });
const state = () => screen.getByRole('combobox', { name: 'State' });
const choose = (select: HTMLElement, value: string) =>
  fireEvent.change(select, { target: { value } });
const search = (value: string) => fireEvent.input(filter(), { target: { value } });

async function openDefinitions(count: number | string) {
  fireEvent.click(await screen.findByRole('button', { name: `Tool definitions · ${count}` }));
}

describe('Inspect tool definitions', () => {
  it('explains why refreshing saved history cannot load tools', async () => {
    fixture({
      ...snapshot({ loaded: false, unavailable_reason: 'runtime_not_loaded' }),
      scope: 'persisted_history',
    });
    await openDefinitions('—');
    expect(await screen.findByText(/aren’t saved with the conversation/)).toBeVisible();
  });
  it('combines search, source and state filters without changing the catalogue count', async () => {
    fixture(snapshot());
    expect(await screen.findByRole('region', { name: 'Transcript blocks' })).toBeVisible();
    await openDefinitions(15);
    expect(screen.getByText(/15 of 15/)).toBeVisible();

    choose(state(), 'deferred');
    expect(screen.getByText(/4 of 15/)).toBeVisible();
    expect(button('Tool definitions · 15')).toBeVisible();
    choose(source(), 'server:linear');
    expect(screen.getByText(/1 of 15/)).toBeVisible();
    search('linear_tools');
    expect(screen.getByText(/1 of 15/)).toBeVisible();
    search('github');
    expect(screen.getByText(/0 of 15/)).toBeVisible();

    fireEvent.click(button('Clear filters'));
    expect(screen.getByText(/15 of 15/)).toBeVisible();
    choose(source(), 'local');
    expect(screen.getByText(/8 of 15/)).toBeVisible();
  });

  it('jumps to the exact flat name behind filters and returns to the original historical call', async () => {
    fixture(
      snapshot(inspectedRuntime(), [
        toolCall('Retained linear call', linear.name, 1),
        toolCall('Unresolved child name', 'search_issues', 2),
      ]),
      async (_session, [id]) =>
        id === linear.block_id
          ? bodyReply(id, definition(linear, 'Linear query expression'))
          : { transcript_rev: 42, bodies: [], missing: [id] },
    );
    await openDefinitions(15);
    choose(source(), 'server:github');
    search('search_issues');
    expect(screen.getByText(/1 of 15/)).toBeVisible();
    fireEvent.click(button(/search_issues/));
    expect(screen.getByText(github.description!)).toBeVisible();
    fireEvent.click(button('Conversation'));

    const transcript = screen.getByRole('region', { name: 'Transcript blocks' });
    const retained = within(transcript).getByRole('button', { name: /Retained linear call/ });
    fireEvent.click(retained);
    expect(retained).toHaveAttribute('aria-expanded', 'true');
    const jump = within(transcript).getByRole('button', { name: 'View current definition' });
    jump.focus();
    fireEvent.click(jump);
    expect(screen.getByText(linear.description!)).toBeVisible();
    expect(screen.getByText('MCP: linear / search_issues')).toBeVisible();
    expect(await screen.findByText('Linear query expression')).toBeVisible();
    expect(screen.queryByText(github.description!)).toBeNull();

    fireEvent.click(button('Back to call'));
    expect(retained).toBeVisible();
    expect(retained).toHaveAttribute('aria-expanded', 'true');
    await waitFor(() => expect(jump).toHaveFocus());
    expect(within(transcript).getByText('No matching current definition.')).toBeVisible();
    expect(within(transcript).getAllByRole('button', { name: 'View current definition' })).toEqual([
      jump,
    ]);

    await openDefinitions(15);
    expect(source()).toHaveValue('server:github');
    expect(filter()).toHaveValue('search_issues');
    expect(screen.getByText(/1 of 15/)).toBeVisible();
  });

  it('does not request a definition body on the Conversation tab', async () => {
    const { read } = fixture(snapshot(inspectedRuntime([github])));
    expect(await screen.findByRole('region', { name: 'Transcript blocks' })).toBeVisible();
    expect(button('Tool definitions · 1')).toBeVisible();
    expect(read).not.toHaveBeenCalled();
  });

  it('renders text safely, requests the selected format only, and copies a complete body', async () => {
    const parameterText = `Search expression ${markup}`;
    const catalogue = { server: 'github', original_name: 'search_issues', annotations: markup };
    const copy = vi.spyOn(clipboard, 'copyText').mockResolvedValue(undefined);
    const { read, container } = fixture(
      snapshot(inspectedRuntime([github])),
      async (_session, [id]) =>
        bodyReply(id, id === github.catalogue_id ? catalogue : definition(github, parameterText)),
    );
    await openDefinitions(1);
    fireEvent.click(button(/search_issues/));
    expect(await screen.findByText(parameterText)).toBeVisible();
    expect(screen.getByText(github.description!)).toBeVisible();
    expect(container.querySelector('img')).toBeNull();
    expect(read.mock.calls.map(([, ids]) => ids)).toEqual([[github.block_id]]);

    fireEvent.click(button('Definition JSON'));
    expect(await screen.findByText(/"schema":\s*\{/)).toBeVisible();
    expect(screen.queryByText(parameterText)).toBeNull();
    expect(container.querySelector('img')).toBeNull();
    expect(read.mock.calls.every(([, ids]) => ids.length === 1 && ids[0] === github.block_id)).toBe(
      true,
    );

    fireEvent.click(button('MCP catalogue'));
    expect(await screen.findByText(/"annotations":/)).toHaveTextContent(markup);
    expect(container.querySelector('img')).toBeNull();
    expect(read.mock.calls.at(-1)?.[1]).toEqual([github.catalogue_id]);
    fireEvent.click(button(/Copy MCP catalogue/i));
    await waitFor(() => expect(copy).toHaveBeenCalledTimes(1));
    expect(JSON.parse(copy.mock.calls[0][0])).toEqual(catalogue);
  });

  it('shows an unavailable body and does not install a late body for another selection', async () => {
    let finishLate!: (body: SessionInspectBodies) => void;
    const late = new Promise<SessionInspectBodies>((resolve) => {
      finishLate = resolve;
    });
    const { read } = fixture(
      snapshot(inspectedRuntime([github, linear])),
      async (_session, [id]) => {
        if (id === github.catalogue_id) return late; // Simulate a transport that ignores abort.
        if (id === linear.block_id)
          return bodyReply(id, definition(linear, 'Only Linear accepts this'));
        return { transcript_rev: 42, bodies: [], missing: [id] };
      },
    );
    await openDefinitions(2);
    choose(source(), 'server:github');
    fireEvent.click(button(/search_issues/));
    expect(await screen.findByText(/unavailable.*refresh/i)).toBeVisible();
    fireEvent.click(button('Definition JSON'));
    expect(screen.getByText(/unavailable.*refresh/i)).toBeVisible();
    expect(screen.queryByRole('button', { name: /Copy.*Definition JSON/i })).toBeNull();
    fireEvent.click(button('MCP catalogue'));
    await waitFor(() => expect(read.mock.calls.at(-1)?.[1]).toEqual([github.catalogue_id]));

    choose(source(), 'server:linear');
    search('linear__search_issues_2');
    fireEvent.click(button(/search_issues/));
    expect(await screen.findByText('Only Linear accepts this')).toBeVisible();
    await act(async () => {
      finishLate(bodyReply(github.catalogue_id!, { annotation: 'Late GitHub catalogue' }));
      await late;
    });
    expect(screen.getByText('Only Linear accepts this')).toBeVisible();
    expect(screen.queryByText(/Late GitHub catalogue/)).toBeNull();
  });

  it('browses legacy runtime definitions without inventing a planner state or MCP identity', async () => {
    const tool = { name: 'legacy__shell', block_id: 'runtime.tool.0', description: 'Legacy shell' };
    const { read } = fixture(snapshot({ loaded: true, tools: [tool] }), async (_session, [id]) =>
      bodyReply(id, definition(tool, 'Legacy query expression')),
    );
    await openDefinitions(1);
    choose(source(), 'local');
    expect(screen.getByText(/1 of 1/)).toBeVisible();
    fireEvent.click(button(/legacy__shell/));
    const detail = within(screen.getByRole('region', { name: 'Selected tool definition' }));
    expect(await detail.findByText('Legacy query expression')).toBeVisible();
    expect(detail.getByText('Legacy shell')).toBeVisible();
    expect(detail.queryByRole('button', { name: 'MCP catalogue' })).toBeNull();
    expect(detail.queryByText(/^(Active|Deferred|Unknown|Pinned)$/)).toBeNull();
    expect(read.mock.calls.at(-1)?.[1]).toEqual([tool.block_id]);
  });
});
