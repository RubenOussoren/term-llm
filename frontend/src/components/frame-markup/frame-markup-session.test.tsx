import { signal } from '@preact/signals';
import { fireEvent, waitFor, within } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { deferred } from '../../stores/store-test-fixtures';
import type { AppStore } from '../../stores/app-store';
import { DEFAULT_ATTACHMENT_POLICY } from '../../domain/attachments';
import { startFrameMarkup, type FrameMarkupTarget } from '../frame-markup-launcher';
import type { RefObject } from 'preact';
import type { EditState } from './FrameMarkup';
import * as capture from './capture';

vi.mock('./capture', () => ({
  captureFrame: vi.fn(),
  captureScreenshot: vi.fn(),
  exportFrame: vi.fn(),
  encodeOriginal: vi.fn(),
}));
const editor = vi.hoisted(() => ({
  state: 'clean' as ReturnType<EditState>,
  focusOnOpen: true,
  confirm: false,
  save: null as ((canvas: HTMLCanvasElement) => Promise<void>) | null,
}));
vi.mock('./FrameMarkup', () => ({
  FrameMarkup: (props: {
    stateRef: RefObject<EditState | null>;
    onSave: typeof editor.save;
    onClose: () => void;
    focusOnOpen: boolean;
  }) => {
    editor.focusOnOpen = props.focusOnOpen;
    editor.save = props.onSave;
    props.stateRef.current = () => editor.state;
    return (
      <>
        <button type="button" onClick={props.onClose}>
          Close editor
        </button>
        {editor.confirm ? (
          <button type="button" data-markup-focus="">
            Keep edits in this frame
          </button>
        ) : (
          <canvas tabIndex={0} aria-label="Frozen frame" data-markup-focus="" />
        )}
      </>
    );
  },
}));

function setup() {
  const source = document.createElement('img'),
    trigger = document.createElement('button');
  const card = document.createElement('div');
  card.append(source, trigger);
  document.body.append(card);
  const session = signal('original');
  const add = vi.fn().mockReturnValue(1),
    exitViewer = vi.fn();
  const policy = signal({ ...DEFAULT_ATTACHMENT_POLICY });
  const store = {
    toast: vi.fn(),
    selectionStore: { generation: 1 },
    activeSessionId: session,
    draftActive: signal(false),
    authRequired: signal(false),
    composer: {
      storageId: () => session.peek(),
      attachmentsAllowed: signal(true),
      addAttachments: add,
    },
    attachmentPolicy: policy,
    attachments: signal([]),
    sendPending: signal(false),
  };
  const launch = (anchor: HTMLElement = source) =>
    startFrameMarkup(store as unknown as AppStore, {
      source,
      anchor,
      name: 'original.png',
      trigger,
      exitViewer,
    });
  const canvas = document.createElement('canvas');
  return { source, trigger, card, session, add, exitViewer, policy, store, launch, canvas };
}

// Exercise the other surface shape too: a pencil in the header of an open,
// nonmodal HTML preview, rather than a pencil inside the original image row.
function preview(f: ReturnType<typeof setup>, exitViewer?: FrameMarkupTarget['exitViewer']) {
  const dialog = document.createElement('dialog');
  dialog.open = true;
  const header = document.createElement('div');
  header.className = 'html-preview-header';
  const trigger = document.createElement('button');
  const source = document.createElement('iframe');
  header.append(trigger);
  dialog.append(header, source);
  document.body.append(dialog);
  const activate = vi.fn(() => vi.fn());
  const launch = () =>
    startFrameMarkup(
      f.store as unknown as AppStore,
      {
        trigger,
        source,
        anchor: source,
        name: 'preview',
        exitViewer,
      },
      activate,
    );
  return { dialog, trigger, source, launch, activate };
}
function captureCanvases() {
  vi.mocked(capture.captureFrame).mockImplementation(async () => ({
    canvas: document.createElement('canvas'),
    name: 'frame.png',
  }));
}

afterEach(() => {
  document.body.replaceChildren();
  vi.resetAllMocks();
  editor.save = null;
  editor.state = 'clean';
  editor.confirm = false;
});

describe('frame markup session', () => {
  it.each(['import', 'capture', 'clean', 'missing'])(
    'switches away from %s without focusing the old pencil',
    async (phase) => {
      const f = setup(),
        next = preview(f);
      const oldFocus = vi.spyOn(f.trigger, 'focus');
      captureCanvases();
      const late = deferred<{ canvas: HTMLCanvasElement; name: string }>();
      if (phase === 'capture') vi.mocked(capture.captureFrame).mockReturnValueOnce(late.promise);
      f.launch(f.card);
      if (phase === 'capture') await within(f.card).findByText('Preparing frame…');
      if (phase === 'clean' || phase === 'missing') await within(f.card).findByText('Close editor');
      if (phase === 'missing') {
        editor.state = 'dirty';
        f.card.remove();
      }
      next.launch();
      next.launch();
      expect(next.activate).toHaveBeenCalledOnce();
      await within(next.dialog).findByText('Close editor');
      expect(f.trigger).not.toHaveAttribute('data-frame-markup-active');
      expect(oldFocus).not.toHaveBeenCalled();
      if (phase === 'missing')
        expect(f.store.toast).toHaveBeenCalledWith(
          expect.stringContaining('draft changed'),
          'error',
        );
      else expect(f.store.toast).not.toHaveBeenCalled();
      if (phase === 'capture') {
        late.resolve({ canvas: f.canvas, name: 'late' });
        await waitFor(() => expect(f.canvas.width).toBe(0));
      }
      expect(f.add).not.toHaveBeenCalled();
    },
  );

  it('keeps the decision at the new pencil, preserves work on Escape, and only discards explicitly', async () => {
    const f = setup(),
      next = preview(f);
    captureCanvases();
    f.launch(f.card);
    const oldControl = await within(f.card).findByText('Close editor');
    oldControl.focus();
    editor.state = 'dirty';
    next.launch();
    const keep = within(next.dialog).getByRole('button', { name: 'Keep editing' });
    expect(keep).toHaveFocus();
    next.launch();
    expect(keep).toHaveFocus();
    expect(next.activate).not.toHaveBeenCalled();
    fireEvent.keyDown(keep, { key: 'Escape' });
    expect(oldControl).toHaveFocus();
    expect(keep).not.toBeInTheDocument();
    next.launch();
    next.dialog.setAttribute('aria-modal', 'true');
    fireEvent.click(within(next.dialog).getByText('Keep editing'));
    expect(next.trigger).toHaveFocus();
    expect(oldControl).toBeInTheDocument();
    next.launch();
    fireEvent.click(within(next.dialog).getByText('Discard and switch'));
    await within(next.dialog).findByText('Close editor');
    expect(oldControl).not.toBeInTheDocument();
    expect(next.activate).toHaveBeenCalledOnce();
    expect(f.add).not.toHaveBeenCalled();
    expect(f.exitViewer).not.toHaveBeenCalled();
  });

  it.each([false, true])(
    'focuses and scrolls a live editor control on Keep (confirm: %s)',
    async (confirm) => {
      const f = setup(),
        next = preview(f);
      editor.confirm = confirm;
      captureCanvases();
      f.launch(f.card);
      const control = await within(f.card).findByText<HTMLButtonElement>('Close editor');
      const fallback = confirm
        ? within(f.card).getByText('Keep edits in this frame')
        : within(f.card).getByLabelText('Frozen frame');
      fallback.scrollIntoView = vi.fn();
      control.focus();
      control.disabled = true;
      editor.state = 'dirty';
      next.launch();
      fireEvent.click(within(next.dialog).getByText('Keep editing'));
      expect(fallback).toHaveFocus();
      expect(fallback.scrollIntoView).toHaveBeenCalledWith({ block: 'nearest', inline: 'nearest' });
      expect(next.activate).not.toHaveBeenCalled();
    },
  );

  it('rechecks a clean editor before refocusing a prompt at the same pencil', async () => {
    const f = setup(),
      next = preview(f);
    captureCanvases();
    f.launch(f.card);
    const old = await within(f.card).findByText('Close editor');
    editor.state = 'dirty';
    next.launch();
    expect(within(next.dialog).getByText('Keep editing')).toBeInTheDocument();
    editor.state = 'clean';
    next.launch();
    await within(next.dialog).findByText('Close editor');
    expect(old).not.toBeInTheDocument();
    expect(within(next.dialog).queryByText('Keep editing')).not.toBeInTheDocument();
    expect(next.activate).toHaveBeenCalledOnce();
  });

  it('only exits the requester on explicit Keep and waits for its close before revealing the original', async () => {
    const f = setup(),
      exit = vi.fn<NonNullable<FrameMarkupTarget['exitViewer']>>(),
      next = preview(f, exit);
    captureCanvases();
    f.launch(f.card);
    const old = await within(f.card).findByText('Close editor');
    old.focus();
    editor.state = 'dirty';
    next.dialog.setAttribute('aria-modal', 'true');
    next.launch();
    fireEvent.keyDown(within(next.dialog).getByText('Keep editing'), { key: 'Escape' });
    expect(next.trigger).toHaveFocus();
    expect(exit).not.toHaveBeenCalled();
    const unrelated = document.createElement('div');
    unrelated.setAttribute('aria-modal', 'true');
    document.body.append(unrelated);
    next.launch();
    fireEvent.click(within(next.dialog).getByText('Keep editing'));
    expect(exit).not.toHaveBeenCalled();
    expect(old).not.toHaveFocus();
    unrelated.remove();
    next.launch();
    fireEvent.click(within(next.dialog).getByText('Keep editing'));
    expect(exit).toHaveBeenCalledOnce();
    expect(old).not.toHaveFocus();
    next.dialog.remove();
    exit.mock.calls[0][0]!();
    expect(old).toHaveFocus();
    expect(f.add).not.toHaveBeenCalled();
    expect(next.activate).not.toHaveBeenCalled();
  });

  it('invalidates superseded, detached and cross-session confirmations without opening stale targets', async () => {
    const f = setup(),
      a = preview(f),
      b = preview(f);
    captureCanvases();
    f.launch();
    const old = await within(f.card).findByText('Close editor');
    editor.state = 'dirty';
    a.launch();
    const stale = within(a.dialog).getByText('Discard and switch');
    b.launch();
    fireEvent.click(stale);
    expect(stale).not.toBeInTheDocument();
    const detached = within(b.dialog).getByText('Discard and switch');
    b.trigger.remove();
    fireEvent.click(detached);
    expect(old).toBeInTheDocument();
    expect(detached).not.toBeInTheDocument();
    a.launch();
    const choice = within(a.dialog).getByText('Discard and switch');
    f.session.value = 'different';
    fireEvent.click(choice);
    expect(choice).not.toBeInTheDocument();
    expect(a.activate).not.toHaveBeenCalled();
    expect(b.activate).not.toHaveBeenCalled();
    expect(f.add).not.toHaveBeenCalled();
  });

  it.each(['play', 'seeking', 'seeked', 'timeupdate'])(
    'dismisses only the pending video switch on %s',
    async (event) => {
      const f = setup();
      const video = document.createElement('video');
      const trigger = document.createElement('button');
      const anchor = document.createElement('div');
      anchor.append(video, trigger);
      document.body.append(anchor);
      let paused = true;
      vi.spyOn(video, 'paused', 'get').mockImplementation(() => paused);
      vi.spyOn(video, 'pause').mockImplementation(() => {
        paused = true;
      });
      const remove = vi.spyOn(video, 'removeEventListener');
      const activate = vi.fn(() => vi.fn());
      captureCanvases();
      f.launch(f.card);
      const old = await within(f.card).findByText('Close editor');
      editor.state = 'dirty';
      startFrameMarkup(
        f.store as unknown as AppStore,
        { source: video, anchor, trigger, name: 'candidate.mp4' },
        activate,
      );
      const discard = within(anchor).getByText('Discard and switch');
      if (event === 'play') paused = false;
      else video.currentTime = 2;
      fireEvent(video, new Event(event));
      expect(discard).not.toBeInTheDocument();
      expect(trigger).toHaveFocus();
      expect(remove).toHaveBeenCalledWith('play', expect.any(Function));
      expect(remove).toHaveBeenCalledWith('seeking', expect.any(Function));
      expect(old).toBeInTheDocument();
      expect(f.trigger).toHaveAttribute('data-frame-markup-active');
      expect(activate).not.toHaveBeenCalled();
      expect(f.add).not.toHaveBeenCalled();
    },
  );

  it('never offers to discard an ongoing save or automatically switches after it settles', async () => {
    const f = setup(),
      next = preview(f),
      encoded = deferred<File>();
    captureCanvases();
    vi.mocked(capture.exportFrame).mockReturnValue(encoded.promise);
    f.launch();
    await within(f.card).findByText('Close editor');
    editor.state = 'saving';
    const saving = editor.save!(f.canvas);
    next.launch();
    expect(within(next.dialog).queryByText('Discard and switch')).toBeNull();
    const keep = within(next.dialog).getByText('Keep editing');
    expect(keep).toHaveFocus();
    encoded.reject(new Error('Encoding failed'));
    await expect(saving).rejects.toThrow('Encoding failed');
    expect(keep).not.toBeInTheDocument();
    expect(next.trigger).toHaveFocus();
    expect(next.activate).not.toHaveBeenCalled();
    expect(f.add).not.toHaveBeenCalled();
    expect(f.trigger).toHaveAttribute('data-frame-markup-active');
  });

  it.each(['requester', 'composer', 'newer modal'])(
    'respects %s focus when a pending save succeeds',
    async (owner) => {
      const f = setup(),
        next = preview(f),
        encoded = deferred<File>();
      const outside = document.createElement('textarea');
      document.body.append(outside);
      captureCanvases();
      vi.mocked(capture.exportFrame).mockReturnValue(encoded.promise);
      f.launch();
      await within(f.card).findByText('Close editor');
      editor.state = 'saving';
      const saving = editor.save!(f.canvas);
      next.launch();
      const keep = within(next.dialog).getByText('Keep editing');
      expect(keep).toHaveFocus();
      if (owner === 'composer') outside.focus();
      if (owner === 'newer modal') outside.setAttribute('aria-modal', 'true');
      encoded.resolve(new File(['png'], 'marked.png', { type: 'image/png' }));
      await saving;
      expect(keep).not.toBeInTheDocument();
      expect(
        owner === 'requester' ? next.trigger : owner === 'composer' ? outside : document.body,
      ).toHaveFocus();
      expect(next.activate).not.toHaveBeenCalled();
    },
  );

  it('still reveals the original after a rejected save if Keep is waiting for a viewer to close', async () => {
    const f = setup(),
      exit = vi.fn<NonNullable<FrameMarkupTarget['exitViewer']>>(),
      next = preview(f, exit),
      encoded = deferred<File>();
    captureCanvases();
    vi.mocked(capture.exportFrame).mockReturnValue(encoded.promise);
    f.launch(f.card);
    const old = await within(f.card).findByText('Close editor');
    old.focus();
    editor.state = 'saving';
    const saving = editor.save!(f.canvas);
    next.dialog.setAttribute('aria-modal', 'true');
    next.launch();
    fireEvent.click(within(next.dialog).getByText('Keep editing'));
    expect(exit).toHaveBeenCalledOnce();
    encoded.reject(new Error('Encoding failed'));
    await expect(saving).rejects.toThrow('Encoding failed');
    next.dialog.remove();
    exit.mock.calls[0][0]!();
    expect(old).toHaveFocus();
    expect(next.activate).not.toHaveBeenCalled();
    expect(f.add).not.toHaveBeenCalled();
  });

  it('drops an intent invalidated while loading, and will not open when attachments are disabled', async () => {
    const f = setup();
    f.launch();
    expect(f.trigger).toHaveAttribute('aria-busy');
    f.store.selectionStore.generation++;
    await waitFor(() => expect(f.trigger).not.toHaveAttribute('aria-busy'));
    f.store.composer.attachmentsAllowed.value = false;
    f.launch();
    expect(f.trigger).not.toHaveAttribute('data-frame-markup-active');
    expect(capture.captureFrame).not.toHaveBeenCalled();
  });

  it('cancels an outstanding import with Escape and permits a new intent', async () => {
    const f = setup();
    f.launch();
    fireEvent.keyDown(f.trigger, { key: 'Escape' });
    expect(f.trigger).not.toHaveAttribute('data-frame-markup-active');
    vi.mocked(capture.captureFrame).mockResolvedValue({ canvas: f.canvas, name: 'frame.png' });
    f.launch();
    await waitFor(() => expect(editor.save).not.toBeNull());
    expect(capture.captureFrame).toHaveBeenCalledTimes(1);
    fireEvent.click(within(f.card).getByText('Close editor'));
  });

  it('keeps the original connected, abandons a pending capture and drops late pixels', async () => {
    const f = setup(),
      result = deferred<{ canvas: HTMLCanvasElement; name: string }>();
    vi.mocked(capture.captureFrame).mockReturnValue(result.promise);
    f.launch();
    await waitFor(() => expect(capture.captureFrame).toHaveBeenCalledTimes(1));
    expect(f.source).not.toHaveAttribute('data-frame-markup-hidden');
    fireEvent.click(within(f.card).getByText('Cancel'));
    expect(f.trigger).toHaveFocus();
    expect(vi.mocked(capture.captureFrame).mock.calls[0][2].aborted).toBe(true);
    result.resolve({ canvas: f.canvas, name: 'original' });
    await waitFor(() => expect(f.canvas.width).toBe(0));
    expect(f.add).not.toHaveBeenCalled();
    expect(f.card.querySelector('.frame-markup-host')).toBeNull();
  });

  it('overlays a pending inline capture, reserves the original height and leaves an outside focus alone', async () => {
    const f = setup();
    const outside = document.createElement('button');
    document.body.append(outside);
    vi.spyOn(f.card, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 300, 250));
    const result = deferred<{ canvas: HTMLCanvasElement; name: string }>();
    vi.mocked(capture.captureFrame).mockReturnValue(result.promise);
    vi.mocked(capture.exportFrame).mockResolvedValue(
      new File(['png'], 'image.png', { type: 'image/png' }),
    );
    f.launch(f.card);
    await within(f.card).findByText('Preparing frame…');
    const host = f.card.querySelector<HTMLElement>(':scope > .frame-markup-host')!;
    expect(host).toBeInTheDocument();
    expect(f.card).not.toHaveAttribute('data-frame-markup-hidden');
    outside.focus();
    result.resolve({ canvas: f.canvas, name: 'image.png' });
    await waitFor(() => expect(editor.save).not.toBeNull());
    expect(editor.focusOnOpen).toBe(false);
    expect(host.style.minHeight).toBe('250px');
    expect(f.source.parentElement).toBe(f.card);
    expect(outside).toHaveFocus();
    await editor.save!(f.canvas);
    expect(outside).toHaveFocus();
    expect(host).not.toBeInTheDocument();
    expect(f.card).not.toHaveAttribute('data-frame-markup-hidden');
  });

  it.each(['capture', 'timeout'])(
    'does not grab focus in a nonmodal preview during %s',
    async (phase) => {
      const f = setup(),
        next = preview(f),
        result = deferred<{ canvas: HTMLCanvasElement; name: string }>();
      const composer = document.createElement('textarea');
      composer.id = 'promptInput';
      document.body.append(composer);
      vi.mocked(capture.captureFrame).mockReturnValue(result.promise);
      if (phase === 'timeout') next.trigger.focus();
      else composer.focus();
      next.launch();
      await within(next.dialog).findByText('Preparing frame…');
      if (phase === 'timeout') {
        expect(within(next.dialog).getByRole('button', { name: 'Cancel' })).toHaveFocus();
        composer.focus();
        result.reject(new Error('Preview has no snapshot.'));
        await within(next.dialog).findByLabelText('Choose screenshot');
      } else {
        expect(composer).toHaveFocus();
        result.resolve({ canvas: f.canvas, name: 'original.png' });
        await within(next.dialog).findByText('Close editor');
        expect(editor.focusOnOpen).toBe(false);
      }
      expect(composer).toHaveFocus();
    },
  );

  it('keeps unrelated focus when a nonmodal preview saves', async () => {
    const f = setup(),
      next = preview(f),
      encoded = deferred<File>();
    const composer = document.createElement('textarea'),
      outside = document.createElement('button');
    composer.id = 'promptInput';
    document.body.append(composer, outside);
    captureCanvases();
    vi.mocked(capture.exportFrame).mockReturnValue(encoded.promise);
    next.trigger.focus();
    next.launch();
    const control = await within(next.dialog).findByText('Close editor');
    expect(editor.focusOnOpen).toBe(true);
    control.focus();
    const saving = editor.save!(f.canvas);
    outside.focus();
    encoded.resolve(new File(['png'], 'marked.png', { type: 'image/png' }));
    await saving;
    expect(outside).toHaveFocus();
    expect(f.add).toHaveBeenCalledOnce();
  });

  it('keeps marks on a policy refusal and admits one file on retry', async () => {
    const f = setup();
    const png = new File(['png'], 'original-marked.png', { type: 'image/png' });
    vi.mocked(capture.captureFrame).mockResolvedValue({ canvas: f.canvas, name: png.name });
    vi.mocked(capture.exportFrame).mockResolvedValue(png);
    f.launch();
    await waitFor(() => expect(editor.save).not.toBeNull());
    expect(f.source).toBeInTheDocument();
    expect(f.source).toHaveAttribute('data-frame-markup-hidden');
    f.policy.value = { ...f.policy.peek(), maxCount: 0 };
    await expect(editor.save!(f.canvas)).rejects.toThrow('attachment limit');
    expect(f.add).not.toHaveBeenCalled();
    expect(f.source).toHaveAttribute('data-frame-markup-hidden');
    f.policy.value = { ...DEFAULT_ATTACHMENT_POLICY };
    await editor.save!(f.canvas);
    expect(f.exitViewer).toHaveBeenCalledTimes(1);
    expect(f.add).toHaveBeenCalledExactlyOnceWith([png], expect.anything());
    expect(f.source).not.toHaveAttribute('data-frame-markup-hidden');
  });

  it('prevents a late encode entering a new draft', async () => {
    const f = setup(),
      result = deferred<File>();
    vi.mocked(capture.captureFrame).mockResolvedValue({ canvas: f.canvas, name: 'original' });
    vi.mocked(capture.exportFrame).mockReturnValue(result.promise);
    f.launch();
    await waitFor(() => expect(editor.save).not.toBeNull());
    editor.state = 'saving';
    const saving = editor.save!(f.canvas);
    f.session.value = 'different';
    result.resolve(new File(['png'], 'marked.png', { type: 'image/png' }));
    await expect(saving).rejects.toThrow('original draft');
    expect(f.store.toast).toHaveBeenCalledWith(expect.stringContaining('draft changed'), 'error');
    expect(f.add).not.toHaveBeenCalled();
    expect(f.source).not.toHaveAttribute('data-frame-markup-hidden');
  });

  it('offers a screenshot after capture failure and remains cancellable after a bad file', async () => {
    const f = setup();
    vi.mocked(capture.captureFrame).mockRejectedValue(new Error('Preview has no snapshot.'));
    vi.mocked(capture.captureScreenshot).mockRejectedValue(new Error('Crop the image.'));
    f.launch();
    const picker = await within(f.card).findByLabelText('Choose screenshot');
    fireEvent.change(picker, { target: { files: [new File(['bad'], 'large.png')] } });
    expect(await within(f.card).findByRole('alert')).toHaveTextContent('Crop the image.');
    fireEvent.click(within(f.card).getByText('Cancel'));
    expect(f.trigger).toHaveFocus();
    expect(f.add).not.toHaveBeenCalled();
  });
});
