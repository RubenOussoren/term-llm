import { expect, it, vi } from 'vitest';
import { sessionActivityBoard } from './activity-swarm-board';

it('requests board detail with encoded session and board segments and forwards the abort signal', async () => {
  const detail = {
    id: 'board/#?',
    label: 'Build',
    workers: 2,
    post_count: 0,
    started_at: 1,
    posts: [],
  };
  const get = vi.fn().mockResolvedValue(detail);
  const { signal } = new AbortController();

  await expect(sessionActivityBoard({ get }, 'session/one', detail.id, signal)).resolves.toEqual(
    detail,
  );
  expect(get).toHaveBeenCalledExactlyOnceWith(
    '/v1/sessions/session%2Fone/activity/swarm-boards/board%2F%23%3F',
    signal,
  );
});
