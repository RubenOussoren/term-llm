import { describe, expect, it } from 'vitest';
import type { InspectDefinition, InspectDefinitions, InspectRuntime } from './inspect';
import {
  basisLabel,
  definitionForCall,
  definitionsFor,
  deliveryLabel,
  filterDefinitions,
  stateLabel,
} from './inspect-tools';

function mcp(
  server: string,
  original_name: string,
  state: InspectDefinition['state'],
  extra: Partial<InspectDefinition> = {},
): InspectDefinition {
  const name = `${server}__${original_name}`;
  return { id: name, name, source: 'mcp', server, original_name, state, ...extra };
}

const githubSearch = mcp('github', 'search_issues', 'active');
const linearSearch = mcp('linear', 'search_issues', 'deferred', {
  name: 'linear__search_issues_2',
  namespace: 'linear_tools',
  child_name: 'find_tickets',
});
const rows: InspectDefinition[] = [
  githubSearch,
  mcp('github', 'get_issue', 'pinned'),
  mcp('github', 'create_issue', 'deferred'),
  mcp('linear', 'get_issue', 'active'),
  linearSearch,
  mcp('docs', 'lookup', 'deferred'),
  mcp('docs', 'full_search', 'deferred'),
  ...Array.from({ length: 7 }, (_, index): InspectDefinition => ({
    id: `local-${index}`,
    name: `builtin_${index}`,
    source: 'local',
  })),
  { id: 'helper', name: 'tool_search', source: 'helper' },
];

describe('filterDefinitions', () => {
  it('combines source, state and case-insensitive identity search without losing rows or changing order', () => {
    expect(filterDefinitions(rows, '', 'all', 'all')).toEqual(rows);
    expect(rows).toHaveLength(15);
    expect(filterDefinitions(rows, '', 'all', 'deferred')).toHaveLength(4);
    expect(filterDefinitions(rows, '', 'mcp', 'all')).toHaveLength(7);
    expect(filterDefinitions(rows, '', 'local', 'all')).toEqual(rows.slice(7));
    expect(filterDefinitions(rows, '', 'local', 'deferred')).toEqual([]);
    expect(filterDefinitions(rows, ' SEARCH_ISSUES ', 'mcp', 'all')).toEqual([
      githubSearch,
      linearSearch,
    ]);
    expect(
      filterDefinitions(rows, '  LINEAR   Search_ISSUES ', 'server:linear', 'deferred'),
    ).toEqual([linearSearch]);
    expect(filterDefinitions(rows, 'search_issues', 'server:linear', 'active')).toEqual([]);
  });

  it.each(['linear__search_issues_2', 'linear_tools/find_tickets', 'linear/search_issues'])(
    'finds the same definition by %s',
    (query) => expect(filterDefinitions(rows, query, 'all', 'all')).toEqual([linearSearch]),
  );
});

describe('definitionForCall', () => {
  it('resolves a unique exact flat name, including a collision suffix', () => {
    expect(definitionForCall(rows, githubSearch.name)).toBe(githubSearch);
    expect(definitionForCall(rows, linearSearch.name)).toBe(linearSearch);
    expect(definitionForCall(rows, 'tool_search')).toBe(rows.at(-1));
  });

  it('never guesses based on case, server, native child or original name', () => {
    for (const name of [
      '',
      'GITHUB__search_issues',
      'linear__search_issues',
      'search_issues',
      'linear_tools/find_tickets',
    ])
      expect(definitionForCall(rows, name)).toBeUndefined();
    expect(definitionForCall([linearSearch], 'search_issues')).toBeUndefined();
    expect(
      definitionForCall([githubSearch, { ...githubSearch, id: 'another' }], githubSearch.name),
    ).toBeUndefined();
  });
});

describe('definitionsFor', () => {
  const legacyTool = {
    name: 'github__search_issues',
    description: 'Find issues',
    block_id: 'runtime.tool.0',
    schema_bytes: 128,
  };
  const definitions: InspectDefinitions = { snapshot_id: 'current', basis: 'local', rows: [] };

  it('prefers the current projection, even when empty', () => {
    expect(definitionsFor({ loaded: true, definitions, tools: [legacyTool] })).toBe(definitions);
  });

  it('keeps legacy body references without inferring source or planner state from names', () => {
    const runtime: InspectRuntime = {
      loaded: true,
      tools: [legacyTool],
      tool_discovery: { mode: 'deferred' },
    };
    const legacy = definitionsFor(runtime);
    expect(legacy).toEqual({
      snapshot_id: 'legacy',
      basis: 'local',
      rows: [{ ...legacyTool, id: `legacy:${legacyTool.name}`, source: 'local' }],
    });
    expect(
      definitionsFor({ loaded: true, tools: [{ ...legacyTool, block_id: 'runtime.tool.1' }] })
        ?.rows[0]?.id,
    ).toBe(legacy?.rows[0]?.id);
  });

  it('keeps unavailable and confirmed-empty snapshots distinct', () => {
    expect(definitionsFor({ loaded: true, tools: [] })?.rows).toEqual([]);
    expect(definitionsFor({ loaded: true })).toBeUndefined();
    expect(definitionsFor({ loaded: false })).toBeUndefined();
    expect(
      definitionsFor({ loaded: true, unavailable_reason: 'runtime_busy', definitions }),
    ).toBeUndefined();
  });
});

it('labels planner state, delivery and basis independently', () => {
  expect(stateLabel()).toBe('Local');
  expect(stateLabel('client_deferred')).toBe('Client-deferred');
  expect(stateLabel('pending_reload')).toBe('Pending reload');
  expect(deliveryLabel()).toBe('Runtime definition');
  expect(deliveryLabel('catalogue')).toBe('Catalogue only');
  expect(deliveryLabel('client')).toContain('model visibility unknown');
  expect(basisLabel('stale')).toBe('Catalogue changed since the last plan.');
});
