import type { InspectDefinition, InspectDefinitions } from '../domain/inspect';
import { basisLabel, stateLabel } from '../domain/inspect-tools';

const states = [
  'pinned',
  'active',
  'deferred',
  'client_deferred',
  'pending_reload',
  'unknown',
] as const;

function discoveryCounts(definitions: InspectDefinitions): string[] {
  const servers = new Set(definitions.servers?.map(({ name }) => name));
  const counts = new Map<InspectDefinition['state'], number>();
  for (const row of definitions.rows) {
    if (row.source !== 'mcp') continue;
    if (row.server) servers.add(row.server);
    if (row.state) counts.set(row.state, (counts.get(row.state) ?? 0) + 1);
  }
  return [
    ...(servers.size ? [`${servers.size} ${servers.size === 1 ? 'server' : 'servers'}`] : []),
    ...states.flatMap((state) => {
      const count = counts.get(state);
      return count ? [`${count} ${stateLabel(state).toLowerCase()}`] : [];
    }),
  ];
}

export function InspectToolSummary({ definitions }: { definitions: InspectDefinitions }) {
  const counts = discoveryCounts(definitions);
  const statuses = definitions.servers?.filter(({ status }) => status);
  const details = definitions.details?.flatMap(({ label, value, time }) => {
    const at = time ? Date.parse(time) : NaN;
    const timestamp = Number.isFinite(at) ? new Date(at).toLocaleString() : '';
    return value || timestamp ? [{ label, value, time, timestamp }] : [];
  });

  return (
    <section class="inspect-tool-summary" aria-label="Tool definitions summary" tabIndex={0}>
      <p class="inspect-tool-summary-basis">
        Current runtime
        {definitions.basis === 'last_plan' && ` · ${basisLabel(definitions.basis)}`}
        {definitions.native_search && ' · Native tool search available'}
      </p>
      {counts.length > 0 && <p class="inspect-tool-summary-counts">MCP: {counts.join(' · ')}</p>}
      {definitions.basis === 'no_plan' && (
        <p class="inspect-tool-summary-status">{basisLabel(definitions.basis)}</p>
      )}
      {definitions.basis === 'stale' && (
        <p class="inspect-tool-summary-status">
          {basisLabel(definitions.basis)} Previous selection evidence is stale.
        </p>
      )}
      {definitions.rows.length === 0 && (
        <p class="inspect-tool-summary-status">No tool definitions in this snapshot.</p>
      )}
      {statuses && statuses.length > 0 && (
        <ul class="inspect-tool-summary-servers" aria-label="MCP server status">
          {statuses.map(({ name, status }) => (
            <li key={name}>
              {name} · {status}
            </li>
          ))}
        </ul>
      )}
      {details && details.length > 0 && (
        <details class="inspect-tool-summary-details">
          <summary>Details</summary>
          <dl>
            {details.map(({ label, value, time, timestamp }, index) => (
              <div key={index}>
                <dt>{label}</dt>
                <dd>
                  {value}
                  {value && timestamp && ' · '}
                  {timestamp && <time dateTime={time}>{timestamp}</time>}
                </dd>
              </div>
            ))}
          </dl>
        </details>
      )}
    </section>
  );
}
