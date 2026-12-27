import { useEffect, useId, useRef, useState } from 'preact/hooks';
import { useStore } from '../app/context';
import type { InspectDefinition, SessionInspect } from '../domain/inspect';
import { deliveryLabel, stateLabel } from '../domain/inspect-tools';
import { copyText } from '../platform/clipboard';
import {
  InspectToolParameters,
  inspectDetailText,
  inspectJSONText,
  schemaRecord,
} from './InspectToolParameters';

const formats = [
  { id: 'parameters', label: 'Parameters' },
  { id: 'definition', label: 'Definition JSON' },
  { id: 'catalogue', label: 'MCP catalogue' },
] as const;
type Format = (typeof formats)[number]['id'];

type BodyState = { text: string; schema: unknown } | { notice: string };

const unavailable = 'Body unavailable. It may have changed; refresh the inspector.';

export function InspectToolDetail({ data, row }: { data: SessionInspect; row: InspectDefinition }) {
  // Remount on identity or snapshot changes, including when navigating between
  // sessions that happen to expose the same tool. Legacy refreshes are handled
  // separately because their positional references do not identify a snapshot.
  const key = JSON.stringify([
    data.session_id,
    data.header.runtime.definitions?.snapshot_id,
    row.id,
    row.block_id,
    row.catalogue_id,
  ]);
  return <Detail key={key} data={data} row={row} />;
}

function Detail({ data, row }: { data: SessionInspect; row: InspectDefinition }) {
  const [format, setFormat] = useState<Format>('parameters');
  const headingId = useId();
  const bodyId = useId();
  const definitionButton = useRef<HTMLButtonElement>(null);
  const bodyRef = format === 'catalogue' ? row.catalogue_id : row.block_id;
  const legacyData = bodyRef?.startsWith('runtime.tool.') ? data : undefined;
  const serverIdentity = [row.server, row.original_name].filter(Boolean).join(' / ');
  const nativeIdentity = [row.namespace, row.child_name].filter(Boolean).join(' / ');

  return (
    <article class="inspect-tool-detail-view" aria-labelledby={headingId}>
      <header class="inspect-tool-detail-header">
        <h3 id={headingId}>{inspectDetailText(row.name)}</h3>
        <div class="inspect-tool-detail-identity">
          {row.source !== 'mcp' && (
            <span>{row.source === 'helper' ? 'Discovery helper' : 'Local tool'}</span>
          )}
          {!!row.schema_bytes && <span>{row.schema_bytes} schema bytes</span>}
          {!!row.estimated_tokens && <span>~{row.estimated_tokens} schema tokens</span>}
          {serverIdentity && <span>MCP: {inspectDetailText(serverIdentity)}</span>}
          {nativeIdentity && nativeIdentity !== serverIdentity && (
            <span>Native: {inspectDetailText(nativeIdentity)}</span>
          )}
        </div>
        {(row.state || row.delivery) && (
          <div class="inspect-tool-detail-badges">
            {row.state && <span data-state={row.state}>{stateLabel(row.state)}</span>}
            {row.delivery && <span>{deliveryLabel(row.delivery)}</span>}
          </div>
        )}
        {row.reason && <p class="inspect-tool-detail-reason">{inspectDetailText(row.reason)}</p>}
        {row.state === 'deferred' && (
          <p class="inspect-tool-detail-reason">
            Catalogue only. Inspecting this tool won't activate it.
          </p>
        )}
        {row.description && (
          <p class="inspect-tool-detail-description">{inspectDetailText(row.description)}</p>
        )}
      </header>
      <div class="inspect-tool-detail-formats" role="group" aria-label="Definition format">
        {formats
          .filter(({ id }) => id !== 'catalogue' || row.catalogue_id)
          .map(({ id, label }) => (
            <button
              key={id}
              ref={id === 'definition' ? definitionButton : undefined}
              type="button"
              aria-pressed={format === id}
              aria-controls={bodyId}
              onClick={() => setFormat(id)}
            >
              {label}
            </button>
          ))}
      </div>
      <div class="inspect-tool-detail-body" id={bodyId}>
        {bodyRef ? (
          <DetailBody
            key={bodyRef}
            bodyRef={bodyRef}
            sessionId={data.session_id}
            name={row.name}
            description={row.description}
            legacyData={legacyData}
            format={format}
            showDefinition={() => {
              definitionButton.current?.focus();
              setFormat('definition');
            }}
          />
        ) : (
          <p class="inspect-tool-detail-status" role="status">
            Definition body unavailable.
          </p>
        )}
      </div>
    </article>
  );
}

function DetailBody({
  bodyRef,
  sessionId,
  name,
  description,
  legacyData,
  format,
  showDefinition,
}: {
  bodyRef: string;
  sessionId: string;
  name: string;
  description?: string;
  legacyData?: SessionInspect;
  format: Format;
  showDefinition: () => void;
}) {
  const store = useStore();
  const [result, setResult] = useState<{ legacyData?: SessionInspect; state: BodyState }>();
  useEffect(() => {
    const controller = new AbortController();
    const save = (state: BodyState) => {
      if (!controller.signal.aborted) setResult({ legacyData, state });
    };
    void store.endpoints.sessionInspectBodies(sessionId, [bodyRef], controller.signal).then(
      (response) => {
        if (controller.signal.aborted) return;
        const body = response.bodies.find(({ id }) => id === bodyRef);
        if (!body || (legacyData && legacyData.transcript_rev !== response.transcript_rev)) {
          save({ notice: unavailable });
          return;
        }
        if (body.truncated) {
          save({
            notice: `Body exceeds the preview limit (${body.total_bytes} bytes). A complete body is unavailable to copy.`,
          });
          return;
        }
        let content: Record<string, unknown> | undefined;
        try {
          if (body.format === 'json') content = schemaRecord(JSON.parse(body.text));
        } catch {
          // Invalid JSON must not be displayed or copied as a complete body.
        }
        if (!content) {
          save({ notice: 'Body is not valid definition JSON.' });
          return;
        }
        if (
          legacyData &&
          (content.name !== name || (content.description ?? '') !== (description ?? ''))
        ) {
          // Older servers use positional refs. At minimum, never show a
          // different tool if the runtime list was reordered before this read.
          save({ notice: unavailable });
          return;
        }
        save({ text: inspectJSONText(body.text), schema: content.schema });
      },
      () => save({ notice: unavailable }),
    );
    return () => controller.abort();
  }, [bodyRef, description, legacyData, name, sessionId, store]);

  // Effects run after render. A refresh against a legacy server must hide
  // earlier bodies immediately, even if its positional ref did not change.
  const state = result?.legacyData === legacyData ? result?.state : undefined;
  if (!state)
    return (
      <p class="inspect-tool-detail-status" role="status">
        Loading body…
      </p>
    );
  if ('notice' in state)
    return (
      <p class="inspect-tool-detail-status" role="status">
        {state.notice}
      </p>
    );
  if (format === 'parameters')
    return <InspectToolParameters schema={state.schema} showDefinition={showDefinition} />;

  const label = formats.find(({ id }) => id === format)?.label;
  return (
    <>
      <div class="inspect-tool-detail-actions">
        <button
          type="button"
          class="inspect-copy"
          onClick={() => {
            void copyText(state.text).then(
              () => store.toast(`Copied ${label}`, 'success'),
              () => store.toast(`Could not copy ${label}`, 'error'),
            );
          }}
        >
          Copy {label}
        </button>
        <span>
          {format === 'catalogue' ? 'Cached catalogue metadata' : 'Normalized term-llm definition'};
          not a wire capture.
        </span>
      </div>
      <pre class="inspect-tool-detail-json" aria-label={label} tabIndex={0}>
        {state.text}
      </pre>
    </>
  );
}
