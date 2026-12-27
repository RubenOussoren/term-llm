import { beforeEach, describe, expect, it, vi } from 'vitest';
import { AppStore } from './app-store';
import { testConfig, testSession } from './store-test-fixtures';

const invocation = '/SwArM review "component"\n  using 3 workers  \n';
const attachment = {
  id: 'file-1',
  name: 'archive.zip',
  type: 'application/zip',
  dataURL: 'data:application/zip;base64,UEsA/w==',
  status: 'ready',
} as const;

function setup() {
  const store = new AppStore(testConfig);
  store.sessions.value = [testSession({ lastResponseId: 'previous-response' })];
  store.activeSessionId.value = 's1';
  store.draftActive.value = false;
  store.prompt.value = invocation;
  const post = vi.fn(async (_body: unknown) => new Response('capture', { status: 400 }));
  const interrupt = vi.fn(async () => ({}));
  store.endpoints.createResponse = post;
  store.endpoints.interrupt = interrupt;
  return { store, post, interrupt };
}

beforeEach(() => localStorage.clear());

describe('explicit swarm sends', () => {
  it('sends the complete invocation and attachments, without inferring opt-in from later text', async () => {
    const { store, post } = setup();
    store.attachments.value = [attachment];
    try {
      await store.send({ fromComposer: true, swarm: true });
      expect(post.mock.calls[0][0]).toMatchObject({
        swarm: true,
        previous_response_id: 'previous-response',
        input: [
          {
            role: 'user',
            content: [
              { type: 'input_file', filename: attachment.name, file_data: attachment.dataURL },
              { type: 'input_text', text: invocation },
            ],
          },
        ],
      });
      // The rejected draft is restored. Sending it without the explicit option
      // cannot opt in just because its text or attachments came from /swarm.
      expect(store.prompt.value).toBe(invocation);
      await store.send();
      expect(post.mock.calls[1][0]).not.toHaveProperty('swarm');
    } finally {
      store.dispose();
    }
  });

  it('shows the receipt on the live submission only after the confirmation frame', async () => {
    const { store, post } = setup();
    let stream!: ReadableStreamDefaultController<Uint8Array>;
    post.mockResolvedValueOnce(
      new Response(
        new ReadableStream<Uint8Array>({
          start(controller) {
            stream = controller;
          },
        }),
        { headers: { 'x-response-id': 'r1', 'x-session-id': 's1' } },
      ),
    );
    const send = store.send({ fromComposer: true, swarm: true });
    try {
      await vi.waitFor(() => expect(post).toHaveBeenCalled());
      const { client_message_id } = post.mock.calls[0][0] as { client_message_id: string };
      const frame = (type: string, sequence_number: number) => {
        const event = { type, sequence_number, response_id: 'r1', run_epoch: 1, client_message_id };
        stream.enqueue(
          new TextEncoder().encode(`event: ${type}\ndata: ${JSON.stringify(event)}\n\n`),
        );
      };
      frame('response.created', 1);
      expect(store.visibleMessages.value[0].swarmInstructions).toBeUndefined();
      frame('response.swarm_instructions', 2);
      await vi.waitFor(() =>
        expect(store.visibleMessages.value[0]).toMatchObject({
          clientMessageId: client_message_id,
          swarmInstructions: true,
        }),
      );
    } finally {
      stream.close();
      store.dispose();
      await send;
    }
  });

  it('clears the submitted draft on success even with trailing whitespace', async () => {
    const { store, post } = setup();
    try {
      const event = {
        type: 'response.completed',
        response_id: 'r1',
        run_epoch: 1,
        sequence_number: 1,
        response: { id: 'r1', status: 'completed' },
      };
      post.mockResolvedValueOnce(
        new Response(`event: ${event.type}\ndata: ${JSON.stringify(event)}\n\n`, {
          headers: { 'x-response-id': 'r1', 'x-session-id': 's1' },
        }),
      );
      await store.send({ fromComposer: true, swarm: true });
      expect(post.mock.calls[0][0]).toMatchObject({
        swarm: true,
        input: [{ content: invocation }],
      });
      expect(store.prompt.value).toBe('');
    } finally {
      store.dispose();
    }
  });

  it('retains opt-in on an admission retry of the same request only', async () => {
    const { store, post } = setup();
    try {
      store.runEngine.admissionInstance.value = 'old-process';
      store.endpoints.capabilities = vi.fn(async () => ({
        response_admission: { version: 1, instance_id: 'new-process' },
      }));
      post.mockResolvedValueOnce(
        new Response(JSON.stringify({ error: { type: 'server_instance_changed' } }), {
          status: 409,
        }),
      );
      await store.send({ fromComposer: true, swarm: true });
      const calls = vi.mocked(store.endpoints.createResponse).mock.calls;
      expect(calls).toHaveLength(2);
      expect(calls[0][0]).toHaveProperty('swarm', true);
      expect(calls[1][0]).toBe(calls[0][0]);
      expect(calls[1][2]).toBe(calls[0][2]);
      await store.send();
      expect(calls[2][0]).not.toHaveProperty('swarm');
      expect(calls[2][2]).not.toBe(calls[0][2]);
    } finally {
      store.dispose();
    }
  });

  it.each<[string, (store: AppStore) => void]>([
    [
      'an active response even while offline',
      (store) => {
        store.sessions.value = [testSession({ activeRun: true, activeResponseId: 'running' })];
        store.networkState.value = 'offline';
      },
    ],
    ['another send in progress', (store) => (store.sendPending.value = true)],
    ['branch work', (store) => (store.branchStore.busy.value = true)],
    ['live voice', (store) => (store.liveStore.phase.value = 'connecting')],
    ['workspace hydration', (store) => (store.workspaceShown.value = true)],
  ])('keeps the draft during %s without queuing it', async (_label, busy) => {
    const { store, post, interrupt } = setup();
    try {
      store.attachments.value = [attachment];
      busy(store);
      await store.send({ fromComposer: true, swarm: true });
      expect(post).not.toHaveBeenCalled();
      expect(interrupt).not.toHaveBeenCalled();
      expect(store.prompt.value).toBe(invocation);
      expect(store.attachments.value).toEqual([attachment]);
      expect(store.pendingIntents.value).toEqual({});
      expect(store.toasts.value).toEqual([
        expect.objectContaining({ message: expect.stringContaining('/swarm needs a new turn') }),
      ]);
    } finally {
      store.dispose();
    }
  });

  it('does not steer or recover steering with the opt-in', async () => {
    const { store, post, interrupt } = setup();
    try {
      await store.steer(invocation, { swarm: true });
      await store.send({ swarm: true, inputText: invocation, recoveredSteeringId: 'old' });
      expect(post).not.toHaveBeenCalled();
      expect(interrupt).not.toHaveBeenCalled();
      expect(store.pendingIntents.value).toEqual({});
      expect(store.prompt.value).toBe(invocation);
    } finally {
      store.dispose();
    }
  });
});
