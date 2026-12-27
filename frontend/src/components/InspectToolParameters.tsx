const unsafeDisplay = /[\p{Cc}\p{Bidi_Control}]/gu;

export function inspectDetailText(text: string): string {
  return text.replace(unsafeDisplay, (char) => (char === '\n' || char === '\t' ? char : ''));
}

// Escape raw control characters in JSON strings without changing the JSON
// value or double-escaping controls already encoded by the server.
export function inspectJSONText(text: string): string {
  return text.replace(unsafeDisplay, (char) =>
    char === '\n' || char === '\r' || char === '\t'
      ? char
      : `\\u${char.charCodeAt(0).toString(16).padStart(4, '0')}`,
  );
}

export function schemaRecord(value: unknown): Record<string, unknown> | undefined {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : undefined;
}

const constraints = [
  ['default', 'Default'],
  ['enum', 'Allowed values'],
  ['const', 'Constant'],
  ['format', 'Format'],
  ['minimum', 'Minimum'],
  ['maximum', 'Maximum'],
  ['exclusiveMinimum', 'Exclusive minimum'],
  ['exclusiveMaximum', 'Exclusive maximum'],
  ['multipleOf', 'Multiple of'],
  ['minLength', 'Minimum length'],
  ['maxLength', 'Maximum length'],
  ['pattern', 'Pattern'],
  ['minItems', 'Minimum items'],
  ['maxItems', 'Maximum items'],
  ['uniqueItems', 'Unique items'],
  ['minProperties', 'Minimum properties'],
  ['maxProperties', 'Maximum properties'],
] as const;

const simpleFieldKeys = new Set<string>([
  'title',
  'type',
  'description',
  ...constraints.map(([key]) => key),
]);
const objectKeys = new Set([
  '$schema',
  'title',
  'type',
  'description',
  'properties',
  'required',
  'additionalProperties',
]);

function jsonLiteral(value: unknown): string {
  try {
    return inspectJSONText(JSON.stringify(value));
  } catch {
    return 'See Definition JSON';
  }
}

function typeLabel(type: unknown): string | undefined {
  if (typeof type === 'string') return inspectDetailText(type);
  if (Array.isArray(type) && type.length > 0 && type.every((item) => typeof item === 'string'))
    return type.map(inspectDetailText).join(' | ');
  return undefined;
}

export function InspectToolParameters({
  schema,
  showDefinition,
}: {
  schema: unknown;
  showDefinition: () => void;
}) {
  const complete = (
    <button type="button" onClick={showDefinition}>
      View complete Definition JSON
    </button>
  );
  const root = schemaRecord(schema);
  if (!root) {
    return (
      <div class="inspect-tool-detail-parameters">
        <p class="inspect-tool-detail-status">
          {schema == null
            ? 'Parameter schema unavailable.'
            : 'This schema has no reliable parameter summary.'}
        </p>
        {complete}
      </div>
    );
  }

  const properties = schemaRecord(root.properties);
  const requiredNames = root.required;
  if (
    (root.type !== undefined && root.type !== 'object') ||
    (root.properties !== undefined && !properties) ||
    (requiredNames !== undefined &&
      (!Array.isArray(requiredNames) ||
        !requiredNames.every((name) => typeof name === 'string'))) ||
    (root.additionalProperties !== undefined && typeof root.additionalProperties !== 'boolean') ||
    Object.keys(root).some((key) => !objectKeys.has(key))
  ) {
    return (
      <div class="inspect-tool-detail-parameters">
        <p class="inspect-tool-detail-status">This schema has no reliable parameter summary.</p>
        {complete}
      </div>
    );
  }

  const required = new Set<string>(requiredNames as string[] | undefined);
  const names = new Set([...required, ...Object.keys(properties ?? {})]);
  const fields = [...names].map((name) => {
    const field = properties && Object.hasOwn(properties, name) ? properties[name] : undefined;
    const shape = schemaRecord(field);
    const type = typeLabel(shape?.type);
    const hasDetails =
      !shape ||
      (shape.type !== undefined && !type) ||
      Object.keys(shape).some((key) => !simpleFieldKeys.has(key));
    return { name, shape, type, hasDetails, required: required.has(name) };
  });
  return (
    <div>
      {typeof root.description === 'string' && <p>{inspectDetailText(root.description)}</p>}
      {fields.length ? (
        <ul class="inspect-tool-detail-parameters" role="list" aria-label="Declared parameters">
          {fields.map(({ name, shape, type, hasDetails, required }) => (
            <li key={name} class="inspect-tool-detail-parameter">
              <div class="inspect-tool-detail-parameter-meta">
                <code>{inspectDetailText(name) || '(empty name)'}</code>
                {type && (
                  <>
                    {' '}
                    · <span>{type}</span>
                  </>
                )}
                {' · '}
                <span>{required ? 'Required' : 'Optional'}</span>
              </div>
              {typeof shape?.description === 'string' && (
                <p>{inspectDetailText(shape.description)}</p>
              )}
              {shape && constraints.some(([key]) => Object.hasOwn(shape, key)) && (
                <dl>
                  {constraints
                    .filter(([key]) => Object.hasOwn(shape, key))
                    .map(([key, label]) => (
                      <div key={key}>
                        <dt>{label}</dt>
                        <dd>
                          <code>{jsonLiteral(shape[key])}</code>
                        </dd>
                      </div>
                    ))}
                </dl>
              )}
              {hasDetails && <p>See Definition JSON for the full field schema.</p>}
            </li>
          ))}
        </ul>
      ) : root.type === 'object' || properties ? (
        <p>No named parameters are declared.</p>
      ) : (
        <p>No parameter fields can be summarized.</p>
      )}
      {root.additionalProperties === false && <p>Additional properties are not allowed.</p>}
      {(!fields.length || fields.some(({ hasDetails }) => hasDetails)) && complete}
    </div>
  );
}
