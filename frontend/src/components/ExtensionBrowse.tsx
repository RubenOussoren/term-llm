import { useState } from 'preact/hooks';
import type { CatalogEntry, ExtensionInstallEndpoints } from '../api/extension-install';
import { errorMessage } from '../domain/text';
import type { ExtensionStatus } from '../stores/extension-runtime';

// As in Source.SameRepository, ignore refs but preserve subdirectory case.
function sourceKey(source: string) {
  const [owner, repo, ...path] = source.split('@')[0].split('/');
  return [owner.toLowerCase(), repo?.toLowerCase(), ...path].join('/');
}

// Only canonical catalog paths are used in links and copyable CLI commands.
const catalogSource = /^[a-zA-Z0-9][\w.-]*(?:\/[\w-][\w.-]*)+$/;

function githubURL(source: string) {
  const [owner, repo, ...path] = source.split('/');
  return `https://github.com/${owner}/${repo}${path.length ? `/tree/HEAD/${path.join('/')}` : ''}`;
}

function installHint(
  entry: CatalogEntry,
  installedID: string | undefined,
  inUse: boolean,
  currentSource?: string,
) {
  if (installedID)
    return (
      <small>
        Installed as <code>{installedID}</code>
      </small>
    );
  if (currentSource)
    return (
      <small>
        Installed from <code>{currentSource}</code>. To switch sources, remove the current extension
        first.
      </small>
    );
  if (inUse)
    return (
      <small>
        ID in use: <code>{entry.id}</code>
      </small>
    );
  if (entry.database)
    return (
      <small>
        Database requires CLI installation:
        <br />
        <code>term-llm extensions install {entry.source}</code>
      </small>
    );
  return null;
}

export function ExtensionBrowse({
  endpoints,
  status,
  disabled,
  hidden,
  onPreview,
}: {
  endpoints: ExtensionInstallEndpoints;
  status: ExtensionStatus;
  disabled: boolean;
  hidden: boolean;
  onPreview: (source: string) => void;
}) {
  const [query, setQuery] = useState('');
  const [entries, setEntries] = useState<CatalogEntry[] | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const load = async () => {
    setLoading(true);
    setError('');
    try {
      const catalog = await endpoints.catalog();
      if (
        catalog.version !== 1 ||
        !Array.isArray(catalog.extensions) ||
        !catalog.extensions.every((entry) => catalogSource.test(entry.source))
      ) {
        throw new Error('Unsupported extension catalog.');
      }
      setEntries(catalog.extensions);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setLoading(false);
    }
  };
  const term = query.trim().toLowerCase();
  const matches = entries?.filter(({ id, source, title, description }) =>
    [id, source, title, description].some((field) => field.toLowerCase().includes(term)),
  );
  const installed = new Map(
    Object.entries(status.installed ?? {}).map(([id, record]) => [sourceKey(record.source), id]),
  );
  const occupied = new Set([
    ...status.enabled,
    ...status.entries.map((entry) => entry.id),
    ...Object.keys(status.installed ?? {}),
  ]);
  return (
    <details
      class="extension-details extension-browse"
      hidden={hidden}
      onToggle={(event) => {
        if (event.currentTarget.open && !entries && !loading) void load();
      }}
    >
      <summary>Browse extensions</summary>
      {loading && <p role="status">Loading catalog…</p>}
      {error && (
        <p class="extension-error" role="alert">
          {error}{' '}
          <button class="btn" type="button" onClick={() => void load()}>
            Retry
          </button>
        </p>
      )}
      {matches && (
        <>
          <input
            type="search"
            aria-label="Search extensions"
            placeholder="Search by name, ID or source"
            value={query}
            onInput={(event) => setQuery(event.currentTarget.value)}
          />
          {!matches.length ? (
            <p role="status">No extensions found.</p>
          ) : (
            <ul class="extension-list extension-browse-list" aria-label="Extension catalog">
              {matches.map((entry) => {
                const { id, title, source, description } = entry;
                const key = sourceKey(source);
                const installedID = installed.get(key);
                const origin = key.startsWith('term-llm/term-llm-contrib/')
                  ? 'Bundled'
                  : 'External';
                const hint = installHint(
                  entry,
                  installedID,
                  occupied.has(id),
                  status.installed?.[id]?.source,
                );
                return (
                  <li key={source} class="extension-card">
                    <div>
                      <strong>
                        {title} <span>· {origin}</span>
                      </strong>
                      <small>
                        <a href={githubURL(source)} target="_blank" rel="noopener noreferrer">
                          <code>{source}</code>
                        </a>
                      </small>
                      {description && <small>{description}</small>}
                      {hint}
                    </div>
                    {!hint && (
                      <button
                        class="btn"
                        type="button"
                        disabled={disabled}
                        aria-label={`Preview ${title}`}
                        onClick={() => onPreview(source)}
                      >
                        Preview
                      </button>
                    )}
                  </li>
                );
              })}
            </ul>
          )}
        </>
      )}
    </details>
  );
}
