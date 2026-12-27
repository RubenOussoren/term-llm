import { describe, expect, it } from 'vitest';
import { readInjectedConfig } from '../app/config';
import { initialProjection } from '../domain/response';
import type { Message } from '../domain/types';
import { projectSnapshot } from './response-recovery';

const initiating: Message = {
  id: 'pending_m1',
  role: 'user',
  clientMessageId: 'm1',
  content: '/swarm',
  created: 1,
};
const other: Message = { ...initiating, id: 'pending_m2', clientMessageId: 'm2' };
const reply = { id: 'a1', role: 'assistant', content: 'Working', created: 2 };

function recover(marker: Record<string, unknown>, message = initiating) {
  const current = initialProjection({
    responseId: 'r1',
    sessionId: 's1',
    epoch: 1,
    status: 'streaming',
    lastSequence: 1,
    startedRev: 0,
    reconnects: 0,
  });
  current.messages = [message, other];
  return projectSnapshot(
    { ...marker, recovery: { messages: [reply] } },
    's1',
    'r1',
    current,
    readInjectedConfig(),
  ).next.messages;
}

describe('swarm instructions snapshot recovery', () => {
  it('annotates just the matching retained initiating user row', () => {
    expect(recover({ swarm_instructions: true, client_message_id: 'm1' })).toEqual([
      { ...initiating, swarmInstructions: true },
      other,
      expect.objectContaining(reply),
    ]);
  });

  it.each([
    { client_message_id: 'm1' },
    { swarm_instructions: 'true', client_message_id: 'm1' },
    { swarm_instructions: true, client_message_id: 'missing' },
    { swarm_instructions: true },
  ])('does not infer or misattribute the marker from %o', (marker) => {
    expect(recover(marker)).toEqual([initiating, other, expect.objectContaining(reply)]);
  });

  it('retains a server-confirmed marker when an older snapshot omits it', () => {
    const confirmed = { ...initiating, swarmInstructions: true };
    expect(recover({}, confirmed)).toEqual([confirmed, other, expect.objectContaining(reply)]);
  });
});
