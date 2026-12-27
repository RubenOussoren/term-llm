import { fireEvent, render, screen } from '@testing-library/preact';
import { afterEach, expect, it, vi } from 'vitest';
import { StoreContext } from '../app/context';
import { AppStore } from '../stores/app-store';
import { testConfig, testSession } from '../stores/store-test-fixtures';
import { Composer } from './Composer';

let store: AppStore;
afterEach(() => store?.dispose());

function setup(configure?: (store: AppStore) => void) {
  store = new AppStore(testConfig);
  store.sessions.value = [testSession()];
  store.activeSessionId.value = 's1';
  store.draftActive.value = false;
  store.startupDone.value = true;
  configure?.(store);
  const send = vi.spyOn(store.runEngine, 'send').mockResolvedValue(undefined);
  const steer = vi.spyOn(store, 'steer').mockResolvedValue(undefined);
  const invokeSkill = vi.spyOn(store, 'invokeSkill').mockResolvedValue(undefined);
  render(
    <StoreContext.Provider value={store}>
      <Composer />
    </StoreContext.Provider>,
  );
  const input = screen.getByRole<HTMLTextAreaElement>('textbox', { name: 'Message' });
  const type = (value: string) =>
    fireEvent.input(input, {
      target: { value, selectionStart: value.length, selectionEnd: value.length },
    });
  const enter = () => fireEvent.keyDown(input, { key: 'Enter' });
  return { input, send, steer, invokeSkill, type, enter };
}

it('completes /swarm without sending or showing a colliding skill', () => {
  const { input, send, steer, invokeSkill, type, enter } = setup((store) => {
    store.skills.value = [{ name: 'swarm', description: 'Shadowed skill' }];
  });
  type('/swa');
  const options = screen.getAllByRole('option');
  expect(options).toHaveLength(1);
  expect(options[0]).toHaveTextContent('/swarm');
  expect(options[0]).not.toHaveTextContent('Shadowed skill');
  enter();
  expect(input).toHaveValue('/swarm ');
  expect(send).not.toHaveBeenCalled();
  expect(steer).not.toHaveBeenCalled();
  expect(invokeSkill).not.toHaveBeenCalled();
  expect(store.toasts.value).toEqual([]);
});

it('shows local help for bare /swarm even during a response and does not touch attachments', () => {
  const { send, steer, invokeSkill, type, enter } = setup((store) => {
    store.sessions.value = [testSession({ activeRun: true, activeResponseId: 'resp_1' })];
    store.attachments.value = [
      { id: 'notes', name: 'notes.txt', type: 'text/plain', status: 'ready' },
    ];
    store.skills.value = [{ name: 'swarm', execution: 'isolated' }];
  });
  type('/SWARM  ');
  enter();
  const help = store.toasts.value.at(-1)?.message;
  expect(help).toContain('10 workers on your current model by default. Each worker uses tokens.');
  expect(help).toContain('/swarm review this diff');
  expect(help).toContain('/swarm use 20 neon workers to review the frontend');
  expect(store.attachments.value.map(({ id }) => id)).toEqual(['notes']);
  expect(send).not.toHaveBeenCalled();
  expect(steer).not.toHaveBeenCalled();
  expect(invokeSkill).not.toHaveBeenCalled();
});

it('sends the exact multiline invocation with the existing draft attachments, not the skill', () => {
  const attachment = {
    id: 'notes',
    name: 'notes.txt',
    type: 'text/plain',
    status: 'ready',
  } as const;
  const { send, invokeSkill, type, enter } = setup((store) => {
    store.attachments.value = [attachment];
    store.skills.value = [{ name: 'swarm', execution: 'isolated' }];
  });
  const draft = '  /SwArM\tuse "three analysts"\n  Compare "the last 20 commits".  ';
  type(draft);
  enter();
  expect(send).toHaveBeenCalledExactlyOnceWith({ fromComposer: true, swarm: true });
  expect(store.attachments.value).toEqual([attachment]);
  expect(invokeSkill).not.toHaveBeenCalled();
});

it.each(['/swa', '/swarmish review this', '/swarm: review this', 'please /swarm review this'])(
  'does not opt in for %j',
  (draft) => {
    const { send, type, enter, input } = setup();
    type(draft);
    // Dismiss prefix completion before sending the literal text.
    fireEvent.keyDown(input, { key: 'Escape' });
    enter();
    expect(send).toHaveBeenCalledExactlyOnceWith({ fromComposer: true });
  },
);

it('does not infer /swarm from chat history or a file-only draft', () => {
  const { send } = setup((store) => {
    store.sessions.value = [
      testSession({
        messages: [{ id: 'old', role: 'user', content: '/swarm review this diff', created: 1 }],
      }),
    ];
    store.attachments.value = [
      { id: 'notes', name: 'swarm.txt', type: 'text/plain', status: 'ready' },
    ];
  });
  fireEvent.click(screen.getByRole('button', { name: 'Send message' }));
  expect(send).toHaveBeenCalledExactlyOnceWith({ fromComposer: true });
});

it.each<{ label: string; configure: (store: AppStore) => void }>([
  {
    label: 'an active response that accepts steering',
    configure: (store) => {
      store.sessions.value = [testSession({ activeRun: true, activeResponseId: 'resp_1' })];
    },
  },
  {
    label: 'manual compaction',
    configure: (store) => {
      store.sessionStore.activity.observe('s1', {
        id: 'compact_1',
        revision: 1,
        kind: 'compaction',
        status: 'running',
        started_at: 1_000,
      });
    },
  },
  {
    label: 'branch path notes',
    configure: (store) => {
      vi.spyOn(store.branchStore, 'pending').mockReturnValue(true);
    },
  },
  {
    label: 'a pending send',
    configure: (store) => {
      store.sendPending.value = true;
    },
  },
  {
    label: 'a Live connection',
    configure: (store) => {
      store.liveStore.phase.value = 'connecting';
    },
  },
])('keeps a /swarm draft during $label instead of sending or steering', ({ configure }) => {
  const { input, send, steer, type, enter } = setup(configure);
  const sendLive = vi.spyOn(store.liveStore, 'sendText').mockResolvedValue(false);
  const draft = '/swarm review this diff';
  type(draft);
  // Both affordances give the same refusal; neither starts a turn.
  enter();
  const message = '/swarm needs a new turn.';
  expect(store.toasts.value.at(-1)).toMatchObject({ message, kind: 'error' });
  const toast = vi.spyOn(store, 'toast');
  fireEvent.click(screen.getByRole('button', { name: 'Send message' }));
  expect(toast).toHaveBeenCalledWith(message, 'error');
  expect(input).toHaveValue(draft);
  expect(send).not.toHaveBeenCalled();
  expect(steer).not.toHaveBeenCalled();
  expect(sendLive).not.toHaveBeenCalled();
});
