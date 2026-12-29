import { render, screen, within } from '@testing-library/preact';
import userEvent from '@testing-library/user-event';
import { beforeAll, expect, it, vi } from 'vitest';
import { StoreContext } from '../app/context';
import type { Attachment } from '../domain/types';
import { AppStore } from '../stores/app-store';
import { testConfig } from '../stores/store-test-fixtures';
import { Composer, DraftAttachments } from './Composer';

beforeAll(async () => {
  await DraftAttachments.preload();
});

function renderUploads(attachments: Attachment[]) {
  const store = new AppStore(testConfig);
  store.attachments.value = attachments;
  const view = render(
    <StoreContext.Provider value={store}>
      <Composer />
    </StoreContext.Provider>,
  );
  return { store, ...view };
}

it('shows images without text and files with their type and size in the message box', async () => {
  const { container, store } = renderUploads([
    { id: 'archive', name: 'archive.zip', type: 'application/zip', size: 1234, status: 'ready' },
    {
      id: 'image',
      name: 'one.png',
      type: 'image/png',
      previewURL: 'blob:image-one',
      width: 320,
      height: 240,
      size: 2048,
      status: 'ready',
    },
    { id: 'clip', name: 'clip.mov', type: '', size: 10, status: 'preparing', progress: 0.42 },
  ]);
  const strip = within(container.querySelector<HTMLElement>('.composer-box')!).getByRole('list', {
    name: 'Uploads',
  });
  const [archive, image, clip] = within(strip).getAllByRole('listitem');
  expect(archive).toHaveTextContent('ZIParchive.zip1.2 KB');
  expect(archive.querySelector('svg.att-icon')).toHaveAttribute('data-icon', 'file-archive');
  expect(within(archive).queryByRole('button', { name: /^Preview/ })).toBeNull();
  expect(image).toHaveTextContent('');
  expect(
    within(image).getByRole('button', { name: 'Preview one.png' }).querySelector('img'),
  ).toHaveAttribute('src', 'blob:image-one');
  expect(within(clip).getByRole('status')).toHaveTextContent('Preparing 42%');
  await userEvent.click(within(image).getByRole('button', { name: 'Preview one.png' }));
  expect(store.lightbox.value?.items?.[0]).toMatchObject({ width: 320, height: 240, size: 2048 });
});

it('shows a failed upload with its error and retries it', async () => {
  const { store } = renderUploads([
    {
      id: 'failed',
      name: 'failed.png',
      type: 'image/png',
      file: new Blob(['x'], { type: 'image/png' }),
      status: 'error',
      error: 'Upload failed',
    },
  ]);
  const retry = vi.spyOn(store, 'retryAttachment').mockImplementation(() => undefined);
  expect(screen.getByRole('alert')).toHaveTextContent('Upload failed');
  await userEvent.click(screen.getByRole('button', { name: 'Retry preparing failed.png' }));
  expect(retry).toHaveBeenCalledWith('failed');
});

it('keeps keyboard focus in the uploads while removing them', async () => {
  renderUploads(
    ['a.txt', 'b.txt', 'c.txt'].map((name) => ({
      id: name,
      name,
      type: 'text/plain',
      size: 1,
      status: 'ready' as const,
    })),
  );
  screen.getByRole('button', { name: 'Remove b.txt' }).focus();
  await userEvent.keyboard('{Enter}');
  expect(screen.getByRole('button', { name: 'Remove c.txt' })).toHaveFocus();
  await userEvent.keyboard('{Enter}');
  expect(screen.getByRole('button', { name: 'Remove a.txt' })).toHaveFocus();
  await userEvent.keyboard('{Enter}');
  expect(screen.getByRole('textbox', { name: 'Message' })).toHaveFocus();
});

it.each([
  ['Video frame at 00:03.240 of 00:08.000 — north-head.mp4', '00:03.240'],
  ['Video frame at 1:01:01.500 — Concert', '1:01:01.500'],
  ['Annotated screenshot', ''],
])('shows only the timecode on the tile for %s', (frameCaption, timestamp) => {
  renderUploads([
    {
      id: 'frame',
      name: 'frame.png',
      type: 'image/png',
      previewURL: 'blob:frame',
      frameCaption,
      status: 'ready',
    },
  ]);
  const tile = screen.getByRole('listitem');
  expect(tile).toHaveAttribute('title', frameCaption);
  expect(tile.textContent).toBe(timestamp);
});
