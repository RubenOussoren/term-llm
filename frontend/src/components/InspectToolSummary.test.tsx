import { fireEvent, render, screen, within } from '@testing-library/preact';
import { describe, expect, it } from 'vitest';
import type { InspectDefinition, InspectDefinitions } from '../domain/inspect';
import { InspectToolSummary } from './InspectToolSummary';

function definitions(overrides: Partial<InspectDefinitions> = {}): InspectDefinitions {
  return { snapshot_id: 'snapshot', basis: 'local', rows: [], ...overrides };
}

function mcpRow(
  server: string,
  name: string,
  state?: InspectDefinition['state'],
): InspectDefinition {
  const flat = `${server}__${name}`;
  return { id: flat, name: flat, source: 'mcp', server, original_name: name, state };
}

function localRow(name: string): InspectDefinition {
  return { id: name, name, source: 'local' };
}

describe('InspectToolSummary', () => {
  it('reports unfiltered MCP state counts without counting local definitions', () => {
    render(
      <InspectToolSummary
        definitions={definitions({
          basis: 'last_plan',
          rows: [
            ...Array.from({ length: 8 }, (_, i) => localRow(`local_${i}`)),
            mcpRow('github', 'get_issue', 'pinned'),
            mcpRow('github', 'search_issues', 'active'),
            mcpRow('linear', 'get_issue', 'active'),
            mcpRow('github', 'create_issue', 'deferred'),
            mcpRow('linear', 'search_issues', 'deferred'),
            mcpRow('docs', 'get_page', 'deferred'),
            mcpRow('docs', 'search', 'deferred'),
          ],
          servers: [{ name: 'github', status: 'Ready' }],
        })}
      />,
    );

    expect(screen.getByText(/MCP discovery: last plan/i)).toBeVisible();
    expect(screen.getByText('MCP: 3 servers · 1 pinned · 2 active · 4 deferred')).toBeVisible();
    expect(screen.queryByText(/Native tool search/)).toBeNull();
  });

  it('separates client-deferred, pending reload and unknown from deferred', () => {
    render(
      <InspectToolSummary
        definitions={definitions({
          basis: 'last_plan',
          native_search: true,
          rows: [
            mcpRow('docs', 'client', 'client_deferred'),
            mcpRow('docs', 'pending', 'pending_reload'),
            mcpRow('docs', 'catalogue', 'deferred'),
            mcpRow('docs', 'ambiguous', 'unknown'),
            mcpRow('docs', 'unreported'),
          ],
        })}
      />,
    );

    expect(screen.getByText(/Native tool search available/)).toBeVisible();
    expect(
      screen.getByText(
        'MCP: 1 server · 1 deferred · 1 client-deferred · 1 pending reload · 1 unknown',
      ),
    ).toBeVisible();
  });

  it('expands shared diagnostics without treating recent activity as current membership', () => {
    const time = '2026-12-27T07:00:00Z';
    render(
      <InspectToolSummary
        definitions={definitions({
          basis: 'last_plan',
          details: [
            { label: 'Mode', value: 'auto → deferred' },
            { label: 'Strategy', value: 'portable' },
            { label: 'Estimated schema tokens (deferred)', value: '240' },
            { label: 'Recent activation', value: '<img src=x>', time },
            { label: 'Unknown diagnostic' },
          ],
        })}
      />,
    );

    const toggle = screen.getByText('Details', { selector: 'summary' });
    const disclosure = toggle.closest('details');
    expect(disclosure).not.toHaveAttribute('open');
    fireEvent.click(toggle);
    expect(disclosure).toHaveAttribute('open');
    expect(screen.getByText('auto → deferred')).toBeVisible();
    expect(screen.getByText('Estimated schema tokens (deferred)')).toBeVisible();
    expect(disclosure).toHaveTextContent('<img src=x>');
    expect(disclosure?.querySelector('img')).toBeNull();
    expect(disclosure?.querySelector('time')).toHaveAttribute('datetime', time);
    expect(screen.queryByText('Unknown diagnostic')).toBeNull();
    expect(screen.queryByText(/^MCP:/)).toBeNull();
  });

  it('keeps starting, auth-required, failed, empty and cached servers visible before a plan', () => {
    render(
      <InspectToolSummary
        definitions={definitions({
          basis: 'no_plan',
          servers: [
            { name: 'booting', status: 'Starting' },
            { name: 'private', status: 'Needs authentication' },
            { name: 'failed', status: 'Failed' },
            { name: 'empty', status: 'Ready (empty)' },
            { name: 'cached', status: 'Refresh failed; using cached data' },
          ],
        })}
      />,
    );

    expect(screen.getByText('Discovery resolves on the first request.')).toBeVisible();
    expect(screen.getByText('No tool definitions in this snapshot.')).toBeVisible();
    expect(screen.getByText('MCP: 5 servers')).toBeVisible();
    const statuses = screen.getByRole('list', { name: 'MCP server status' });
    expect(
      within(statuses)
        .getAllByRole('listitem')
        .map((item) => item.textContent),
    ).toEqual([
      'booting · Starting',
      'private · Needs authentication',
      'failed · Failed',
      'empty · Ready (empty)',
      'cached · Refresh failed; using cached data',
    ]);
  });

  it('omits discovery badges for local-only definitions and explains stale planner evidence', () => {
    const { rerender } = render(
      <InspectToolSummary definitions={definitions({ rows: [localRow('shell')] })} />,
    );
    expect(screen.getByText('Current runtime')).toBeVisible();
    expect(screen.queryByText(/MCP|Details|No tool definitions/)).toBeNull();

    rerender(
      <InspectToolSummary
        definitions={definitions({ basis: 'stale', rows: [mcpRow('docs', 'search', 'unknown')] })}
      />,
    );
    expect(screen.getByText(/Previous selection evidence is stale/)).toBeVisible();
    expect(screen.getByText('MCP: 1 server · 1 unknown')).toBeVisible();
  });
});
