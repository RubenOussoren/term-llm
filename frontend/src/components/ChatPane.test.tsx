import { createEvent, fireEvent, render, screen } from '@testing-library/preact';
import { afterEach, expect, it } from 'vitest';
import { StoreContext } from '../app/context';
import type { Session } from '../domain/types';
import { AppStore } from '../stores/app-store';
import { testConfig } from '../stores/store-test-fixtures';
import { ChatPane } from './ChatPane';

let store: AppStore;
afterEach(() => store?.dispose());

const file = new File(['test'], 'note.txt');
const files = { types: ['Files'], files: [file] };
const attachedNames = () => store.attachments.value.map((attachment) => attachment.name);
const overlay = () => screen.queryByRole('status');

function setup(config: Partial<typeof testConfig> = {}, session?: Session) {
  store = new AppStore({ ...testConfig, ...config });
  if (session) {
    store.sessions.value = [session];
    store.activeSessionId.value = session.id;
  }
  render(
    <StoreContext.Provider value={store}>
      <ChatPane>
        <p>A message</p>
        <p>Another message</p>
      </ChatPane>
    </StoreContext.Provider>,
  );
  return screen.getByText('A message');
}

it('attaches files dropped on a message', () => {
  const message = setup();
  fireEvent.dragEnter(message, { dataTransfer: files });
  expect(overlay()).toBeInTheDocument();
  const drop = createEvent.drop(message, { dataTransfer: files });
  fireEvent(message, drop);
  expect(drop.defaultPrevented).toBe(true);
  expect(attachedNames()).toEqual(['note.txt']);
  expect(overlay()).toBeNull();
});

it('keeps the target when the overlay takes over from a message and clears it on the way out', () => {
  const message = setup();
  fireEvent.dragEnter(message, { dataTransfer: files });
  fireEvent.dragLeave(message);
  expect(overlay()).toBeInTheDocument();
  fireEvent.dragLeave(screen.getByRole('status'));
  expect(overlay()).toBeNull();
});

it('clears a target left behind by a drag that ended unseen', () => {
  const message = setup();
  fireEvent.dragEnter(message, { dataTransfer: files });
  fireEvent.pointerMove(screen.getByRole('status'));
  expect(overlay()).toBeNull();
});

it('attaches a file released just as the overlay clears', () => {
  const message = setup();
  fireEvent.dragEnter(message, { dataTransfer: files });
  const released = screen.getByRole('status');
  fireEvent.pointerMove(released);
  expect(overlay()).toBeNull();
  expect(fireEvent.drop(released, { dataTransfer: files })).toBe(false);
  expect(attachedNames()).toEqual(['note.txt']);
});

it('leaves text drags to the browser', () => {
  const message = setup();
  const text = { types: ['text/plain'], files: [] };
  fireEvent.dragEnter(message, { dataTransfer: text });
  expect(overlay()).toBeNull();
  const drop = createEvent.drop(message, { dataTransfer: text });
  fireEvent(message, drop);
  expect(drop.defaultPrevented).toBe(false);
  expect(attachedNames()).toEqual([]);
});

it('blocks the drop without attaching when uploads are not granted', () => {
  const message = setup({ linkedDevicesScope: 'web-v1' });
  fireEvent.dragEnter(message, { dataTransfer: files });
  expect(overlay()).toBeNull();
  const drop = createEvent.drop(message, { dataTransfer: files });
  fireEvent(message, drop);
  expect(drop.defaultPrevented).toBe(true);
  expect(attachedNames()).toEqual([]);
});

it('blocks the drop in an idle delegated session, which has no composer', () => {
  const message = setup({}, {
    id: 'child',
    title: 'Child',
    parentSessionId: 'parent',
    delegated: true,
    messages: [],
  } as unknown as Session);
  expect(store.activeSession.value?.id).toBe('child');
  fireEvent.dragEnter(message, { dataTransfer: files });
  expect(overlay()).toBeNull();
  const drop = createEvent.drop(message, { dataTransfer: files });
  fireEvent(message, drop);
  expect(drop.defaultPrevented).toBe(true);
  expect(attachedNames()).toEqual([]);
});

it('ignores an image dragged from the page, then accepts files again', () => {
  const message = setup();
  fireEvent.dragStart(message, { dataTransfer: files });
  fireEvent.dragEnter(message, { dataTransfer: files });
  expect(overlay()).toBeNull();
  fireEvent.drop(message, { dataTransfer: files });
  expect(attachedNames()).toEqual([]);
  fireEvent.dragEnd(message);
  fireEvent.drop(message, { dataTransfer: files });
  expect(attachedNames()).toEqual(['note.txt']);
});

it('accepts files after a page drag whose source was removed', () => {
  const message = setup();
  const source = document.body.appendChild(document.createElement('img'));
  fireEvent.dragStart(source, { dataTransfer: files });
  source.remove();
  fireEvent.drop(message, { dataTransfer: files });
  expect(attachedNames()).toEqual(['note.txt']);
});
