import { act, fireEvent, render, screen, within } from '@testing-library/preact';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { StoreContext } from '../app/context';
import type { Session } from '../domain/types';
import { overlayManager } from '../platform/overlay-manager';
import { AppStore } from '../stores/app-store';
import { testConfig, testSession } from '../stores/store-test-fixtures';
import { computeSessionPreviewPosition } from './SessionPreview';
import { LazySessionPreview } from './session-preview-controller';
import { Sidebar } from './Sidebar';

const excerptMock = vi.hoisted(() => vi.fn<(session: Session) => string>(() => ''));
vi.mock('./useSessionExcerpt', () => ({
  useSessionExcerpt: excerptMock,
}));

const NOW = new Date('2026-12-30T16:00:00Z').getTime();

let store: AppStore;

function makeStore(sessions: Session[]): AppStore {
  const next = new AppStore(testConfig);
  next.sessions.value = sessions;
  next.activeSessionId.value = sessions[0]?.id ?? '';
  next.draftActive.value = false;
  next.selectSession = vi.fn(async (session) => {
    next.activeSessionId.value = session.id;
  });
  return next;
}

function mountSidebar() {
  return render(
    <StoreContext.Provider value={store}>
      <Sidebar />
    </StoreContext.Provider>,
  );
}

function mockMatchMedia(matchingQueries: readonly string[] = []) {
  vi.mocked(window.matchMedia).mockImplementation(
    (query) =>
      ({
        matches: matchingQueries.includes(query),
        media: query,
        onchange: null,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        addListener: vi.fn(),
        removeListener: vi.fn(),
        dispatchEvent: vi.fn(),
      }) as unknown as MediaQueryList,
  );
}

async function advance(ms: number) {
  await act(async () => {
    vi.advanceTimersByTime(ms);
    await Promise.resolve();
  });
}

beforeEach(async () => {
  excerptMock.mockReset();
  excerptMock.mockReturnValue('');
  overlayManager.reset();
  mockMatchMedia([]);
  Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1280 });
  Object.defineProperty(window, 'innerHeight', { configurable: true, value: 800 });
  // Ensure the lazy module is resolved cleanly in fake-timer tests where dynamic import
  // microtasks run alongside explicit timing assertions.
  await LazySessionPreview.preload();
});

afterEach(() => {
  vi.useRealTimers();
  overlayManager.reset();
  store?.dispose();
});

describe('session hover and modal preview', () => {
  it('waits 350ms before opening, cancels rapid passes without calling useSessionExcerpt, and preloads on enter', async () => {
    vi.useFakeTimers();
    vi.setSystemTime(NOW);
    const preloadSpy = vi.spyOn(LazySessionPreview, 'preload');
    const alpha1 = testSession({
      id: 'alpha-1',
      title: 'Alpha task 1',
      projectId: 'p1',
      projectName: 'Alpha project',
      lastMessageAt: NOW - 10 * 60_000,
    });
    const alpha2 = testSession({
      id: 'alpha-2',
      title: 'Alpha task 2',
      longTitle: 'Alpha task 2 with full unclipped title',
      projectId: 'p1',
      projectName: 'Alpha project',
      activeModel: 'openai/gpt-5.4-2026-01-01',
      messageCount: 14,
      fileChangeSummary: { fileCount: 3, additions: 42, deletions: 17, git: true },
      lastMessageAt: NOW - 35 * 60_000,
    });
    store = makeStore([alpha1, alpha2]);
    store.projectsEnabled.value = true;
    store.setSidebarView('projects');
    store.projects.value = [{ id: 'p1', name: 'Alpha project', sessions: [alpha1, alpha2] }];
    excerptMock.mockImplementation((s) => `Latest reply for ${s.id}`);

    const { container } = mountSidebar();
    const row1 = container.querySelector<HTMLElement>('[data-session-id="alpha-1"]')!;
    const row2 = container.querySelector<HTMLElement>('[data-session-id="alpha-2"]')!;

    // Entering row 1 immediately preloads the lazy bundle without mounting or fetching excerpt.
    fireEvent.pointerEnter(row1, { pointerType: 'mouse', buttons: 0 });
    expect(preloadSpy).toHaveBeenCalled();
    await advance(350 - 10);
    expect(screen.queryByRole('region', { name: 'Conversation preview' })).toBeNull();
    expect(excerptMock).not.toHaveBeenCalled();

    // Rapid pass onto row 2 cancels row 1's timer and resets the initial delay.
    fireEvent.pointerLeave(row1, { pointerType: 'mouse' });
    fireEvent.pointerEnter(row2, { pointerType: 'mouse', buttons: 0 });
    await advance(350 - 10);
    expect(screen.queryByRole('region', { name: 'Conversation preview' })).toBeNull();
    expect(excerptMock).not.toHaveBeenCalled();

    // Settling for 350ms mounts the preview for row 2 and resolves full store metadata.
    await advance(10);
    const card = screen.getByRole('region', { name: 'Conversation preview' });
    expect(card).toHaveClass('session-preview');
    expect(row2).toHaveClass('is-previewing');
    expect(row2.querySelector('.session-btn')).toHaveAttribute('aria-describedby', card.id);
    expect(excerptMock).toHaveBeenCalledWith(expect.objectContaining({ id: 'alpha-2' }));
    expect(card).toHaveTextContent('Alpha task 2 with full unclipped title');
    expect(card).toHaveTextContent('Latest reply for alpha-2');
    expect(card).toHaveTextContent('35m ago');
    expect(card).toHaveTextContent('Alpha project');
    expect(card).toHaveTextContent('14 messages');
    expect(card).toHaveTextContent('gpt-5.4');
    expect(card).toHaveTextContent('3 files');
    expect(card).toHaveTextContent('+42');
    expect(card).toHaveTextContent('−17');

    // Leaving the row gives brief grace so the pointer can move onto the card.
    fireEvent.pointerLeave(row2, { pointerType: 'mouse' });
    await advance(300 - 40);
    expect(screen.getByRole('region', { name: 'Conversation preview' })).toBeInTheDocument();
    fireEvent.pointerEnter(card, { pointerType: 'mouse' });
    await advance(300 + 50);
    expect(screen.getByRole('region', { name: 'Conversation preview' })).toBeInTheDocument();

    // Leaving the card dismisses after the grace period and clears row decoration.
    fireEvent.pointerLeave(card, { pointerType: 'mouse' });
    await advance(300);
    expect(screen.queryByRole('region', { name: 'Conversation preview' })).toBeNull();
    expect(row2).not.toHaveClass('is-previewing');
    expect(row2.querySelector('.session-btn')).not.toHaveAttribute('aria-describedby');
  });

  it('switches in 100ms while previewing and returns to 350ms after dismissal', async () => {
    vi.useFakeTimers();
    store = makeStore(['First', 'Second'].map((title) => testSession({ id: title, title })));
    const { container } = mountSidebar();
    const [first, second] = container.querySelectorAll('.session-row');
    const pointer = { pointerType: 'mouse', buttons: 0 };
    const card = () => screen.queryByRole('region', { name: 'Conversation preview' });
    fireEvent.pointerEnter(first, pointer);
    await advance(350);
    fireEvent.pointerLeave(first, pointer);
    fireEvent.pointerEnter(second, pointer);
    await advance(99);
    expect(first).toHaveClass('is-previewing');
    await advance(1);
    expect(second).toHaveClass('is-previewing');
    fireEvent.pointerLeave(second, pointer);
    await advance(299);
    expect(card()).toBeInTheDocument();
    await advance(1);
    expect(card()).toBeNull();
    fireEvent.pointerEnter(first, pointer);
    await advance(349);
    expect(card()).toBeNull();
    await advance(1);
    expect(first).toHaveClass('is-previewing');
  });

  it('does not cancel the next row when an earlier card times out', async () => {
    vi.useFakeTimers();
    vi.setSystemTime(NOW);
    store = makeStore(
      ['First', 'Second', 'Third'].map((title) => testSession({ id: title, title })),
    );
    const { container } = mountSidebar();
    const [first, second, third] = container.querySelectorAll('.session-row');
    const pointer = { pointerType: 'mouse', buttons: 0 };
    fireEvent.pointerEnter(first, pointer);
    await advance(350);
    fireEvent.pointerLeave(first, pointer);
    await advance(150);
    fireEvent.pointerEnter(second, pointer);
    await advance(90);
    fireEvent.pointerLeave(second, pointer);
    fireEvent.pointerEnter(third, pointer);
    await advance(100);
    expect(screen.getByRole('region', { name: 'Conversation preview' })).toHaveTextContent(
      third.querySelector('.session-title')!.textContent!,
    );
  });

  it('supports keyboard focus, exact timestamp disclosure, and Escape restoration', async () => {
    vi.useFakeTimers();
    vi.setSystemTime(NOW);
    const session = testSession({
      id: 's1',
      title: 'Keyboard focus chat',
      lastMessageAt: NOW - 12 * 60_000,
      interactionRequired: true,
      pendingInteractionCount: 2,
      branchParentSessionId: 'parent-1',
      branchParentNumber: 7,
      messageCount: 5,
    });
    store = makeStore([session]);
    excerptMock.mockReturnValue('');

    const { container } = mountSidebar();
    const btn = container.querySelector<HTMLButtonElement>('[data-session-id="s1"] .session-btn')!;
    btn.focus();
    fireEvent.focus(btn);
    await advance(100 - 5);
    expect(screen.queryByRole('region', { name: 'Conversation preview' })).toBeNull();

    await advance(5);
    const card = screen.getByRole('region', { name: 'Conversation preview' });
    expect(card).toHaveTextContent('2 decisions waiting');
    expect(card).toHaveTextContent('Fork of #7');
    expect(card.querySelector('.session-preview-excerpt')).toBeNull();

    // Toggle exact timestamp disclosure inside the card and dismiss via Escape.
    const timeBtn = within(card).getByRole('button', { name: /^Last activity:/ });
    expect(timeBtn).toHaveAttribute('aria-expanded', 'false');
    timeBtn.focus();
    fireEvent.click(timeBtn);
    expect(timeBtn).toHaveAttribute('aria-expanded', 'true');
    expect(card.querySelector('.session-preview-exact')).not.toBeNull();

    fireEvent.keyDown(document, { key: 'Escape' });
    expect(screen.queryByRole('region', { name: 'Conversation preview' })).toBeNull();
    expect(btn).toHaveFocus();
  });

  it('resolves direct metadata on search/recent rows absent from store.sessions and previews all saved row types', async () => {
    vi.useFakeTimers();
    vi.setSystemTime(NOW);
    const pinned = testSession({
      id: 'pin-1',
      title: 'Pinned session',
      pinned: true,
      activeModel: 'claude-sonnet',
      lastMessageAt: NOW - 5 * 60_000,
    });
    const searchOnly = testSession({
      id: 'search-only',
      title: 'Historical search match',
      projectId: 'p-hist',
      projectName: 'Archive Repo',
      activeModel: 'anthropic/claude-opus-2026-02-01',
      messageCount: 9,
      fileChangeSummary: { fileCount: 1, additions: 10, deletions: 2, git: true },
      lastMessageAt: NOW - 2 * 3_600_000,
    });
    store = makeStore([pinned]);
    store.projectsEnabled.value = true;
    store.searchResults.value = [searchOnly];
    excerptMock.mockReturnValue('Found in archived search result.');

    const { container } = mountSidebar();
    const row = container.querySelector<HTMLElement>('[data-session-id="search-only"]')!;
    expect(row.querySelector('.session-meta')).not.toBeNull();

    fireEvent.pointerEnter(row, { pointerType: 'mouse', buttons: 0 });
    await advance(350);
    const card = screen.getByRole('region', { name: 'Conversation preview' });
    expect(card).toHaveTextContent('Archive Repo');
    expect(card).toHaveTextContent('claude-opus');
    expect(card).toHaveTextContent('1 file');
    expect(card).toHaveTextContent('+10');
    expect(card).toHaveTextContent('−2');
    expect(card).toHaveTextContent('Found in archived search result.');
  });

  it('dismisses on sidebar scroll, session selection, and row unmount without leaving stale cards', async () => {
    vi.useFakeTimers();
    vi.setSystemTime(NOW);
    const s1 = testSession({ id: 's1', title: 'First chat', lastMessageAt: NOW - 60_000 });
    const s2 = testSession({ id: 's2', title: 'Second chat', lastMessageAt: NOW - 120_000 });
    store = makeStore([s1, s2]);

    const { container } = mountSidebar();
    const scroller = container.querySelector<HTMLElement>('#sidebarContent')!;
    const row2 = container.querySelector<HTMLElement>('[data-session-id="s2"]')!;

    // Dismiss on scroll.
    fireEvent.pointerEnter(row2, { pointerType: 'mouse', buttons: 0 });
    await advance(350);
    expect(screen.getByRole('region', { name: 'Conversation preview' })).toBeInTheDocument();
    fireEvent.scroll(scroller);
    expect(screen.queryByRole('region', { name: 'Conversation preview' })).toBeNull();

    // Dismiss on selection.
    fireEvent.pointerEnter(row2, { pointerType: 'mouse', buttons: 0 });
    await advance(350);
    expect(screen.getByRole('region', { name: 'Conversation preview' })).toBeInTheDocument();
    fireEvent.click(row2.querySelector('.session-btn')!);
    expect(screen.queryByRole('region', { name: 'Conversation preview' })).toBeNull();
    expect(store.selectSession).toHaveBeenCalledWith(expect.objectContaining({ id: 's2' }));

    // Dismiss immediately when the anchored row unmounts.
    fireEvent.pointerEnter(row2, { pointerType: 'mouse', buttons: 0 });
    await advance(350);
    expect(screen.getByRole('region', { name: 'Conversation preview' })).toBeInTheDocument();
    await act(async () => {
      store.sessions.value = [s1];
      await Promise.resolve();
    });
    expect(screen.queryByRole('region', { name: 'Conversation preview' })).toBeNull();
  });

  it('never opens hover previews from touch pointers, coarse devices, or active drags', async () => {
    vi.useFakeTimers();
    vi.setSystemTime(NOW);
    const s1 = testSession({ id: 's1', title: 'Row 1', pinned: true, lastMessageAt: NOW - 60_000 });
    const s2 = testSession({
      id: 's2',
      title: 'Row 2',
      pinned: true,
      lastMessageAt: NOW - 120_000,
    });
    store = makeStore([s1, s2]);

    const { container } = mountSidebar();
    const row1 = container.querySelector<HTMLElement>('[data-session-id="s1"]')!;
    const row2 = container.querySelector<HTMLElement>('[data-session-id="s2"]')!;

    // Touch pointer enter must not open hover preview.
    fireEvent.pointerEnter(row1, { pointerType: 'touch', buttons: 0 });
    await advance(350 + 50);
    expect(screen.queryByRole('region', { name: 'Conversation preview' })).toBeNull();

    // Dragging (active button pressed or .is-reordering class) must not open hover preview.
    await advance(800);
    fireEvent.pointerEnter(row2, { pointerType: 'mouse', buttons: 1 });
    await advance(350 + 50);
    expect(screen.queryByRole('region', { name: 'Conversation preview' })).toBeNull();

    const list = container.querySelector<HTMLElement>('.pinned-session-list')!;
    list.classList.add('is-reordering');
    fireEvent.pointerEnter(row2, { pointerType: 'mouse', buttons: 0 });
    await advance(350 + 50);
    expect(screen.queryByRole('region', { name: 'Conversation preview' })).toBeNull();
    list.classList.remove('is-reordering');

    // Coarse / no-hover media query blocks hover previews.
    mockMatchMedia(['(hover: none), (pointer: coarse)']);
    fireEvent.pointerEnter(row2, { pointerType: 'mouse', buttons: 0 });
    await advance(350 + 50);
    expect(screen.queryByRole('region', { name: 'Conversation preview' })).toBeNull();
  });

  it('opens an accessible modal preview from the ellipsis menu with Close, Open chat, Escape and outside dismissal', async () => {
    vi.useFakeTimers();
    vi.setSystemTime(NOW);
    mockMatchMedia(['(hover: none), (pointer: coarse)', '(max-width: 767px)']);
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 390 });
    Object.defineProperty(window, 'innerHeight', { configurable: true, value: 800 });

    const s1 = testSession({
      id: 's1',
      title: 'First chat',
      projectId: 'p1',
      projectName: 'Alpha',
      lastMessageAt: NOW - 60_000,
    });
    const s2 = testSession({
      id: 's2',
      title: 'Touch chat',
      projectId: 'p1',
      projectName: 'Alpha',
      activeModel: 'gpt-5.4',
      messageCount: 8,
      lastMessageAt: NOW - 15 * 60_000,
    });
    store = makeStore([s1, s2]);
    store.projectsEnabled.value = true;
    store.setSidebarView('projects');
    store.projects.value = [{ id: 'p1', name: 'Alpha', sessions: [s1, s2] }];
    store.sidebarOpen.value = true;
    excerptMock.mockReturnValue('Touch preview excerpt');

    const { container } = mountSidebar();
    const trigger = screen.getByRole('button', { name: 'Actions for Touch chat' });
    fireEvent.click(trigger);
    const previewItem = screen.getByRole('menuitem', { name: 'Preview' });
    fireEvent.click(previewItem);

    // Opens immediately without a hover delay, as a modal dialog outside the sidebar inert root.
    const dialog = screen.getByRole('dialog', { name: 'Conversation preview' });
    expect(dialog).toHaveClass('session-preview', 'session-preview-modal', 'session-preview-sheet');
    expect(dialog).toHaveTextContent('Touch preview excerpt');
    expect(dialog).toHaveTextContent('gpt-5.4');
    expect(container.querySelector('.sidebar-overlay-root')).toHaveProperty('inert', true);

    // Close button dismisses preview, keeps sidebar open, and restores focus to trigger.
    fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }));
    expect(screen.queryByRole('dialog', { name: 'Conversation preview' })).toBeNull();
    expect(store.sidebarOpen.value).toBe(true);
    expect(trigger).toHaveFocus();

    // Backdrop click outside dismisses modal preview.
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole('menuitem', { name: 'Preview' }));
    const backdrop = document.body.querySelector<HTMLElement>('.session-preview-backdrop')!;
    fireEvent.pointerDown(backdrop);
    fireEvent.click(backdrop);
    expect(screen.queryByRole('dialog', { name: 'Conversation preview' })).toBeNull();

    // Escape dismisses modal preview without closing mobile sidebar.
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole('menuitem', { name: 'Preview' }));
    expect(screen.getByRole('dialog', { name: 'Conversation preview' })).toBeInTheDocument();
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.queryByRole('dialog', { name: 'Conversation preview' })).toBeNull();
    expect(store.sidebarOpen.value).toBe(true);

    // Open chat selects the conversation, closes the mobile drawer, and dismisses the preview.
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole('menuitem', { name: 'Preview' }));
    fireEvent.click(
      within(screen.getByRole('dialog', { name: 'Conversation preview' })).getByRole('button', {
        name: 'Open chat',
      }),
    );
    expect(screen.queryByRole('dialog', { name: 'Conversation preview' })).toBeNull();
    expect(store.selectSession).toHaveBeenCalledWith(expect.objectContaining({ id: 's2' }));
    expect(store.sidebarOpen.value).toBe(false);
  });

  it('clamps desktop placement to the viewport and uses sheet layout for narrow modals', () => {
    expect(
      computeSessionPreviewPosition({
        mode: 'hover',
        anchorRect: { top: 200, height: 36 },
        sidebarRect: { right: 280 },
        cardSize: { width: 354, height: 220 },
        viewport: { left: 0, top: 0, width: 1080, height: 750 },
      }),
    ).toEqual({ left: 287, top: 192 });

    // Clamps vertically above bottom composer on tall viewports and horizontally for wide sidebars.
    expect(
      computeSessionPreviewPosition({
        mode: 'hover',
        anchorRect: { top: 700, height: 36 },
        sidebarRect: { right: 500 },
        cardSize: { width: 354, height: 220 },
        viewport: { left: 0, top: 0, width: 720, height: 750 },
      }),
    ).toEqual({ left: 354, top: 396 });

    // Clamps at top edge when hovering near the top of the viewport.
    expect(
      computeSessionPreviewPosition({
        mode: 'hover',
        anchorRect: { top: 4, height: 36 },
        sidebarRect: { right: 280 },
        cardSize: { width: 354, height: 220 },
        viewport: { left: 0, top: 0, width: 1080, height: 750 },
      }),
    ).toEqual({ left: 287, top: 10 });

    // Narrow modal falls back to CSS bottom sheet placement.
    expect(
      computeSessionPreviewPosition({
        mode: 'modal',
        anchorRect: { top: 200, height: 44 },
        sidebarRect: { right: 280 },
        cardSize: { width: 354, height: 240 },
        viewport: { left: 0, top: 0, width: 390, height: 800 },
      }),
    ).toBeNull();
  });
});
