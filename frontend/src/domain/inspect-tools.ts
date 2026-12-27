import type { InspectDefinition, InspectDefinitions, InspectRuntime } from './inspect';

export function definitionsFor(runtime: InspectRuntime): InspectDefinitions | undefined {
  if (!runtime.loaded || runtime.unavailable_reason) return undefined;
  if (runtime.definitions) return runtime.definitions;
  if (!runtime.tools) return undefined;

  // Legacy entries have no provenance or planner evidence. Keep their own
  // body IDs, but use the unique runtime name for stable selection on refresh.
  return {
    snapshot_id: 'legacy',
    basis: 'local',
    rows: runtime.tools.map((tool) => ({ ...tool, id: `legacy:${tool.name}`, source: 'local' })),
  };
}

export function filterDefinitions(
  rows: InspectDefinition[],
  query: string,
  source: string,
  state: string,
): InspectDefinition[] {
  const terms = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
  return rows.filter((row) => {
    if (state !== 'all' && row.state !== state) return false;
    if (source !== 'all') {
      const group = row.source === 'helper' ? 'local' : row.source;
      const server = row.source === 'mcp' && row.server ? `server:${row.server}` : undefined;
      if (source !== group && source !== server) return false;
    }
    if (!terms.length) return true;
    const fields = [
      row.name,
      row.server,
      row.original_name,
      row.namespace,
      row.child_name,
      row.server && row.original_name ? `${row.server}/${row.original_name}` : undefined,
      row.namespace && row.child_name ? `${row.namespace}/${row.child_name}` : undefined,
    ].map((field) => field?.toLowerCase());
    return terms.every((term) => fields.some((field) => field?.includes(term)));
  });
}

export function definitionForCall(
  rows: InspectDefinition[],
  name: string,
): InspectDefinition | undefined {
  if (!name) return undefined;
  // Historic calls carry the runtime name, not the server or original name.
  // Never guess by splitting it or looking for aliases on a different server.
  let match: InspectDefinition | undefined;
  for (const row of rows) {
    if (row.name !== name) continue;
    if (match) return undefined;
    match = row;
  }
  return match;
}

// Keep these labels in sync with the inspector's shared Go projection.
export function stateLabel(state?: string): string {
  switch (state) {
    case 'pinned':
      return 'Pinned';
    case 'active':
      return 'Active';
    case 'deferred':
      return 'Deferred';
    case 'client_deferred':
      return 'Client-deferred';
    case 'pending_reload':
      return 'Pending reload';
    case undefined:
    case '':
      return 'Local';
    default:
      return 'Unknown';
  }
}

export function deliveryLabel(delivery?: string): string {
  switch (delivery) {
    case 'direct':
      return 'Direct schema';
    case 'discovery':
      return 'Via discovery';
    case 'catalogue':
      return 'Catalogue only';
    case 'client':
      return 'Client decides what is loaded; model visibility unknown';
    case undefined:
    case '':
      return 'Runtime definition';
    default:
      return 'Unknown';
  }
}

export function basisLabel(basis: string): string {
  switch (basis) {
    case 'last_plan':
      return 'MCP discovery: last plan';
    case 'no_plan':
      return 'Discovery resolves on the first request.';
    case 'stale':
      return 'Catalogue changed since the last plan.';
    default:
      return 'Current runtime';
  }
}
