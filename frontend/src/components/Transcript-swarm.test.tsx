import { render, screen, within } from '@testing-library/preact';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { StoreContext } from '../app/context';
import type { Message } from '../domain/types';
import { AppStore } from '../stores/app-store';
import { testConfig, testSession } from '../stores/store-test-fixtures';
import { Transcript } from './Transcript';

const stores: AppStore[] = [];
afterEach(() => stores.splice(0).forEach((store) => store.dispose()));

function renderMessages(messages: Message[]) {
  const store = new AppStore(testConfig);
  stores.push(store);
  store.sessions.value = [testSession({ messages })];
  store.activeSessionId.value = 's1';
  store.draftActive.value = false;
  render(
    <StoreContext.Provider value={store}>
      <Transcript />
    </StoreContext.Provider>,
  );
  return store;
}

const label = 'Swarm instructions added';
const heading = 'What the coordinator received';

describe('Swarm instructions in the transcript', () => {
  it('discloses the approved summary per marked user turn without changing its actions', async () => {
    const user = userEvent.setup();
    const content = 'Review `main.go`';
    const store = renderMessages([
      {
        id: 'swarm1',
        role: 'user',
        content,
        created: 1,
        durableRowId: 41,
        swarmInstructions: true,
      },
      {
        id: 'swarm2',
        role: 'user',
        content: 'Explain the changes',
        created: 2,
        swarmInstructions: true,
        interruptState: 'steer',
      },
    ]);
    store.openBranchContext = vi.fn();
    const [first, second] = await screen.findAllByRole('button', { name: label });
    const panel = document.getElementById(first.getAttribute('aria-controls')!)!;
    const otherPanel = document.getElementById(second.getAttribute('aria-controls')!)!;
    const footer = first.closest<HTMLDivElement>('.message-meta')!;
    expect(first).toHaveAttribute('aria-expanded', 'false');
    expect(footer.querySelector('time')).toBeInTheDocument();
    expect(footer).toContainElement(panel);
    expect(
      within(second.closest<HTMLDivElement>('.message-meta')!).getByText('injected'),
    ).toBeVisible();
    expect(panel).not.toBeVisible();
    expect(otherPanel).not.toBeVisible();

    await user.tab();
    expect(first).toHaveFocus();
    await user.keyboard('{Enter}');
    expect(first).toHaveAttribute('aria-expanded', 'true');
    expect(await within(panel).findByRole('heading', { name: heading })).toBeVisible();
    expect(panel).toHaveTextContent('This turn only');
    expect(panel).toHaveTextContent(
      'The swarm.run guide and instructions to split the work, launch the workers, verify their results, and give you one answer.',
    );
    expect(panel).toHaveTextContent(
      'Defaults: 10 workers on the current model in one wave. Your request overrides these defaults.',
    );
    expect(second).toHaveAttribute('aria-expanded', 'false');
    expect(otherPanel).not.toBeVisible();

    await user.keyboard(' ');
    expect(first).toHaveAttribute('aria-expanded', 'false');
    expect(first).toHaveFocus();
    expect(panel).not.toBeVisible();
    await user.click(first);
    await user.click(within(footer).getByRole('button', { name: 'Copy message' }));
    expect(await navigator.clipboard.readText()).toBe(content);
    await user.click(within(footer).getByRole('button', { name: 'Branch after this message' }));
    expect(store.openBranchContext).toHaveBeenCalledWith('41');
  });

  it('does not infer the receipt from text or show it on another role', () => {
    renderMessages([
      { id: 'missing', role: 'user', content: '/swarm something literal', created: 1 },
      { id: 'false', role: 'user', content: '/swarm again', created: 2, swarmInstructions: false },
      {
        id: 'assistant',
        role: 'assistant',
        content: 'Answer',
        created: 3,
        swarmInstructions: true,
      },
    ]);
    expect(screen.queryByRole('button', { name: label })).not.toBeInTheDocument();
    expect(screen.queryByText(heading)).not.toBeInTheDocument();
  });
});
