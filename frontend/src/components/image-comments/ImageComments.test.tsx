import { act, fireEvent, render, screen, waitFor } from '@testing-library/preact';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { StoreContext } from '../../app/context';
import { withImageComments } from '../../domain/image-comments';
import { AppStore } from '../../stores/app-store';
import { deferred } from '../../stores/store-test-fixtures';
import { Lightbox } from '../Lightbox';
import { openMediaGallery } from '../transcript-media';

vi.mock('./video-still', () => ({
  videoStill: async () => ({
    key: 'still',
    type: 'image',
    name: 'clip_00m03s000.png',
    src: 'blob:still',
    file: new File(['frame'], 'clip_00m03s000.png', { type: 'image/png' }),
    frameCaption: 'Video frame at 00:03.000 — clip.mp4',
  }),
}));

const stores: AppStore[] = [];
const button = (name: string | RegExp) => screen.getByRole('button', { name });
const field = () => screen.getByRole('textbox', { name: 'Comment' });
const pins = () => screen.queryAllByRole('button', { name: /^Comment \d+:/ });

beforeEach(() => {
  vi.spyOn(HTMLElement.prototype, 'offsetWidth', 'get').mockReturnValue(400);
  vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockReturnValue(200);
  vi.spyOn(HTMLImageElement.prototype, 'getBoundingClientRect').mockReturnValue(
    new DOMRect(100, 50, 400, 200),
  );
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  stores.splice(0).forEach((store) => store.dispose());
});

async function open({ draft = true, prompt = '', video = false } = {}) {
  const store = new AppStore({
    prefix: '/ui',
    version: 'test',
    sidebarCategories: ['all'],
    agentName: '',
    agentNames: [],
    title: '',
    locationSharing: false,
    worktrees: false,
    hub: null,
    vapidKey: '',
  });
  stores.push(store);
  store.send = vi.fn().mockResolvedValue(undefined);
  store.prompt.value = prompt;
  const src = '/ui/images/one.png';
  if (draft)
    store.attachments.value = [
      { id: 'notes', name: 'notes.txt', type: 'text/plain' },
      { id: 'one', name: 'one.png', type: 'image/png', status: 'ready' },
    ];
  if (draft)
    store.lightbox.value = {
      src,
      type: 'image',
      items: [{ key: 'one', src, name: 'one.png', type: 'image' }],
      onRemove: vi.fn(),
    };
  else if (video) openMediaGallery(store, '/ui/images/clip.mp4', 'video', 'clip.mp4');
  else openMediaGallery(store, src, 'image', 'one.png');
  render(
    <StoreContext.Provider value={store}>
      <Lightbox />
    </StoreContext.Provider>,
  );
  fireEvent.click(button('Comment'));
  await screen.findByRole('group', { name: 'Image comments' });
  return store;
}

function fakeUploads(store: AppStore) {
  store.composer.addAttachments = (files, details) => {
    const [{ name, type }] = files;
    store.attachments.value = [...store.attachments.value, { ...details, id: name, name, type }];
    return 1;
  };
}

function tap(x: number, y: number, to = { x, y }, name = 'one.png') {
  const image = screen.getByRole('img', { name });
  const at = { pointerId: 1, button: 0, isPrimary: true, clientX: x, clientY: y };
  const end = { ...at, clientX: to.x, clientY: to.y };
  fireEvent.pointerDown(image, at);
  fireEvent.pointerMove(image, end);
  fireEvent.pointerUp(image, end);
  fireEvent.click(image, end);
}

function write(text: string) {
  fireEvent.input(field(), { target: { value: text } });
  fireEvent.keyDown(field(), { key: 'Enter' });
}

describe('image comments', () => {
  it('sends numbered positions with the image attached to the draft', async () => {
    const store = await open({ prompt: 'Please check' });
    expect(button('Send')).toBeDisabled();
    tap(200, 100);
    expect(field()).toHaveFocus();
    write('Bigger');
    tap(500, 250);
    fireEvent.input(field(), { target: { value: 'Still open' } });
    fireEvent.click(button('Send'));
    await waitFor(() => expect(store.send).toHaveBeenCalledOnce());
    expect(store.prompt.value).toBe('Please check');
    expect(withImageComments(store.prompt.value, store.attachments.value)).toBe(
      'Please check\n\nComments on image 1, positions from its top left:\n\n1. (x: 25%, y: 25%) Bigger\n2. (x: 100%, y: 100%) Still open',
    );
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('keeps the zoom when commenting starts and stops', async () => {
    await open();
    fireEvent.click(button('Stop commenting'));
    fireEvent.click(button('Zoom in'));
    expect(button('Reset zoom')).toHaveTextContent('200%');
    fireEvent.click(button('Comment'));
    await screen.findByRole('group', { name: 'Image comments' });
    expect(button('Reset zoom')).toHaveTextContent('200%');
    fireEvent.click(button('Stop commenting'));
    expect(button('Reset zoom')).toHaveTextContent('200%');
  });

  it('ignores drags and empty comments', async () => {
    await open();
    tap(200, 100, { x: 240, y: 100 });
    expect(screen.queryByRole('textbox', { name: 'Comment' })).toBeNull();
    tap(200, 100);
    write('  ');
    expect(pins()).toHaveLength(0);
    expect(button('Send')).toBeDisabled();
  });

  it('edits and deletes a comment from its pin', async () => {
    await open();
    tap(200, 100);
    write('First');
    fireEvent.click(button('Comment 1: First'));
    expect(field()).toHaveValue('First');
    write('Second');
    fireEvent.click(button('Comment 1: Second'));
    fireEvent.click(button('Delete comment'));
    expect(pins()).toHaveLength(0);
  });

  it('adds a comment with the keyboard and keeps it when the viewer closes', async () => {
    const store = await open();
    const target = button(/^Add a comment at/);
    expect(target).toHaveFocus();
    fireEvent.keyDown(target, { key: 'ArrowRight', shiftKey: true });
    fireEvent.click(button('Add a comment at 55% across, 50% down'));
    write('Typed');
    expect(target).toHaveFocus();
    fireEvent.keyDown(target, { key: 'Escape' });
    await waitFor(() => expect(button('Comment')).toBeVisible());
    expect(store.attachments.value[1].comments).toMatchObject([{ text: 'Typed' }]);
    fireEvent.click(button('Comment'));
    await waitFor(() => expect(pins()).toHaveLength(1));
    fireEvent.click(button('Close'));
    await waitFor(() => expect(store.lightbox.value).toBeNull());
    expect(store.send).not.toHaveBeenCalled();
  });

  it('finishes adding comments if the viewer is closed during a slow fetch', async () => {
    const image = deferred<Response>();
    vi.stubGlobal(
      'fetch',
      vi.fn(() => image.promise),
    );
    const store = await open({ draft: false });
    fakeUploads(store);
    tap(300, 150);
    write('Crop here');
    fireEvent.click(button('Add to message'));
    fireEvent.click(button('Close'));
    expect(store.lightbox.value).not.toBeNull();
    image.resolve(new Response('png', { headers: { 'Content-Type': 'image/png' } }));
    await waitFor(() => expect(store.lightbox.value).toBeNull());
    expect(store.attachments.value).toMatchObject([{ comments: [{ text: 'Crop here' }] }]);
    expect(store.send).not.toHaveBeenCalled();
  });

  it('joins an unrelated unsent message instead of sending it', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => new Response('png', { headers: { 'Content-Type': 'image/png' } })),
    );
    const store = await open({ draft: false, prompt: 'Unfinished' });
    fakeUploads(store);
    tap(300, 150);
    write('Crop here');
    fireEvent.click(button('Add to message'));
    await waitFor(() => expect(store.lightbox.value).toBeNull());
    expect(store.prompt.value).toBe('Unfinished');
    expect(store.attachments.value).toMatchObject([
      { name: 'one.png', comments: [{ text: 'Crop here' }] },
    ]);
    act(() => openMediaGallery(store, '/ui/images/one.png', 'image', 'one.png'));
    fireEvent.click(button('Comment'));
    await waitFor(() => expect(pins()).toHaveLength(1));
    tap(200, 100);
    write('And here');
    fireEvent.click(button('Close'));
    await waitFor(() => expect(store.lightbox.value).toBeNull());
    expect(store.attachments.value).toMatchObject([
      { comments: [{ text: 'Crop here' }, { text: 'And here' }] },
    ]);
    expect(store.send).not.toHaveBeenCalled();
  });

  it('keeps the comments when the image cannot be attached', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => new Response('', { status: 404 })),
    );
    const store = await open({ draft: false });
    tap(300, 150);
    write('Crop here');
    await act(async () => {
      fireEvent.click(button('Send'));
    });
    expect(await screen.findByText('Could not read this image.')).toHaveRole('alert');
    expect(pins()).toHaveLength(1);
    expect(button('Send')).toBeEnabled();
    fireEvent.click(button('Close'));
    fireEvent.click(await screen.findByRole('button', { name: 'Keep' }));
    expect(pins()).toHaveLength(1);
    fireEvent.click(button('Close'));
    fireEvent.click(await screen.findByRole('button', { name: 'Discard' }));
    expect(store.lightbox.value).toBeNull();
    expect(store.prompt.value).toBe('');
    expect(store.send).not.toHaveBeenCalled();
  });

  it('comments on the frozen frame of a video and returns to its player', async () => {
    vi.spyOn(HTMLMediaElement.prototype, 'pause').mockImplementation(() => {});
    vi.stubGlobal(
      'URL',
      class extends URL {
        static revokeObjectURL = vi.fn();
      },
    );
    const store = await open({ draft: false, prompt: 'Look', video: true });
    const player = document.querySelector('.lightbox video')!;
    expect(player).not.toBeVisible();
    fireEvent.click(button('Stop commenting'));
    expect(player).toBeVisible();
    expect(player).toBeInTheDocument();
    fireEvent.click(button('Comment'));
    await screen.findByRole('group', { name: 'Image comments' });
    fakeUploads(store);
    tap(200, 100, undefined, 'clip_00m03s000.png');
    write('Blurry');
    fireEvent.click(button('Add to message'));
    await waitFor(() => expect(store.lightbox.value).toBeNull());
    expect(store.attachments.value[0]).toMatchObject({
      name: 'clip_00m03s000.png',
      frameCaption: 'Video frame at 00:03.000 — clip.mp4',
    });
  });
});
