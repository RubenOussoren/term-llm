import { act, fireEvent, render, screen } from '@testing-library/preact';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { StoreContext } from '../app/context';
import { AppStore } from '../stores/app-store';
import { testConfig, testSession } from '../stores/store-test-fixtures';
import { Transcript } from './Transcript';

let store: AppStore;
let resize: (id: string) => void;

beforeEach(() => {
  const observed = new Set<string>();
  vi.stubGlobal(
    'ResizeObserver',
    class {
      constructor(callback: ResizeObserverCallback) {
        resize = (id) => {
          if (observed.has(id)) callback([], this as unknown as ResizeObserver);
        };
      }
      observe(target: Element) {
        observed.add(target.id);
      }
      unobserve() {}
      disconnect() {}
    },
  );
  store = new AppStore(testConfig);
  store.sessions.value = [
    testSession({ messages: [{ id: 'm1', role: 'user', content: 'Question', created: 1 }] }),
  ];
  store.activeSessionId.value = 's1';
  store.draftActive.value = false;
});

afterEach(() => {
  store.dispose();
  vi.unstubAllGlobals();
});

function mount() {
  const { container } = render(
    <StoreContext.Provider value={store}>
      <Transcript />
      <textarea id="promptInput" />
    </StoreContext.Provider>,
  );
  const viewport = container.querySelector<HTMLElement>('#chatScroll')!;
  let scrollHeight = 1_000;
  let clientHeight = 300;
  let scrollTop = 700;
  Object.defineProperties(viewport, {
    clientHeight: { configurable: true, get: () => clientHeight },
    scrollHeight: { configurable: true, get: () => scrollHeight },
    scrollTop: {
      configurable: true,
      get: () => scrollTop,
      set: (value: number) => (scrollTop = Math.min(value, scrollHeight - clientHeight)),
    },
  });
  return {
    viewport,
    scrollTo(top: number) {
      viewport.scrollTop = top;
      fireEvent.scroll(viewport);
    },
    grow(by: number) {
      scrollHeight += by;
      act(() => resize('messages'));
    },
    shrinkViewport(by: number) {
      clientHeight -= by;
      act(() => resize('chatScroll'));
    },
  };
}

const button = () => screen.queryByRole('button', { name: 'Scroll to bottom' });

describe('scroll to bottom button', () => {
  it('appears only while the latest messages are out of view', () => {
    const { scrollTo } = mount();
    expect(button()).toBeNull();
    scrollTo(100);
    expect(button()).toBeInTheDocument();
    scrollTo(700);
    expect(button()).toBeNull();
  });

  it('stays hidden while following a growing reply', () => {
    const { viewport, grow } = mount();
    grow(500);
    expect(viewport.scrollTop).toBe(1_200);
    expect(button()).toBeNull();
  });

  it('appears when a reply grows past a reader who scrolled up slightly, without moving them', () => {
    const { viewport, scrollTo, grow } = mount();
    scrollTo(660);
    expect(button()).toBeNull();
    grow(500);
    expect(viewport.scrollTop).toBe(660);
    expect(button()).toBeInTheDocument();
  });

  it('stays at the bottom when the composer grows', () => {
    const { viewport, shrinkViewport } = mount();
    shrinkViewport(150);
    expect(viewport.scrollTop).toBe(850);
    expect(button()).toBeNull();
  });

  it('leaves an earlier turn opened by a jump for the latest messages', async () => {
    const { viewport } = mount();
    act(() =>
      store.selectionStore.setTranscriptJump({
        sessionId: 's1',
        rev: 1,
        targetId: 1,
        messages: [{ id: 'old', role: 'user', content: 'Earlier question', created: 1 }],
      }),
    );
    expect(screen.getByText('Earlier question')).toBeInTheDocument();
    await userEvent.click(button()!);
    expect(screen.getByText('Question')).toBeInTheDocument();
    expect(viewport.scrollTop).toBe(700);
    expect(button()).toBeNull();
  });

  it('returns to the bottom and follows the reply again', async () => {
    const { viewport, scrollTo, grow } = mount();
    scrollTo(100);
    await userEvent.click(button()!);
    expect(viewport.scrollTop).toBe(700);
    expect(button()).toBeNull();
    grow(500);
    expect(viewport.scrollTop).toBe(1_200);
  });

  it('hands keyboard focus to the composer', async () => {
    const { scrollTo } = mount();
    scrollTo(100);
    button()!.focus();
    await userEvent.keyboard('{Enter}');
    expect(button()).toBeNull();
    expect(document.getElementById('promptInput')).toHaveFocus();
  });
});
