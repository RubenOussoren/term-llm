import { act, render, waitFor } from '@testing-library/preact';
import { afterEach, expect, it, vi } from 'vitest';
import { StoreContext } from '../app/context';
import { AppStore } from '../stores/app-store';
import { deferred, testConfig, testSession } from '../stores/store-test-fixtures';
import { useSessionExcerpt } from './useSessionExcerpt';

let store: AppStore;
afterEach(() => store.dispose());

function Preview({ id }: { id: string }) {
  return <span>{useSessionExcerpt(testSession({ id }))}</span>;
}

const card = (id: string) => (
  <StoreContext.Provider value={store}>
    <Preview id={id} />
  </StoreContext.Provider>
);

it('does not show an old reply while switching cards, even if a request finishes late', async () => {
  store = new AppStore(testConfig);
  const first = deferred<{ excerpt: string }>();
  const second = deferred<{ excerpt: string }>();
  const fetch = vi
    .spyOn(store.endpoints, 'transcriptPreview')
    .mockReturnValueOnce(first.promise)
    .mockReturnValueOnce(second.promise)
    .mockRejectedValueOnce(new Error('offline'));
  const { container, rerender, unmount } = render(card('a'));
  rerender(card('b'));
  expect(fetch.mock.calls[0][1]?.aborted).toBe(true);
  await act(async () => second.resolve({ excerpt: 'Second' }));
  await act(async () => first.resolve({ excerpt: 'First' }));
  expect(container.textContent).toBe('Second');
  rerender(card('c'));
  expect(container.textContent).toBe('');
  unmount();
  await waitFor(() => expect(fetch.mock.calls[2][1]?.aborted).toBe(true));
});

it('clears preview text and stops requests when login is required', async () => {
  store = new AppStore(testConfig);
  const fetch = vi
    .spyOn(store.endpoints, 'transcriptPreview')
    .mockResolvedValue({ excerpt: 'Reply' });
  const { container, findByText, rerender } = render(card('a'));
  await findByText('Reply');
  act(() => {
    store.authRequired.value = true;
  });
  rerender(card('b'));
  expect(container.textContent).toBe('');
  expect(fetch).toHaveBeenCalledOnce();
  expect(fetch.mock.calls[0][1]?.aborted).toBe(true);
});
