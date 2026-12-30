import { effect } from '@preact/signals';
import { createRef, render } from 'preact';
import type { AppStore } from '../../stores/app-store';
import { validateAttachmentFile } from '../../domain/attachments';
import type { FrameMarkupTarget, SwitchIntent } from '../frame-markup-launcher';
import { trapOverlayFocus } from '../Overlay';
import { switchPrompt } from './switch-prompt';
import { FrameMarkup, type EditState } from './FrameMarkup';
import { attachmentReady } from '../../stores/attachment-ready';
import { captureFrame, captureScreenshot, encodeOriginal, exportFrame } from './capture';
import './session.css';

const MODAL = ':modal, [aria-modal="true"]';
const UNFOCUSABLE = ':disabled, [aria-disabled="true"], [hidden], [inert]';
const modalBlockers = (element: HTMLElement) =>
  [...document.querySelectorAll(MODAL)].filter((modal) => !modal.contains(element));
const PLAYHEAD_EVENTS = ['play', 'seeking', 'seeked', 'timeupdate'];
const NO_SCROLL = { preventScroll: true };

/** A detached Preact root local to the active media surface. Never move the source
 * itself: even a temporary reparent would reset an interactive preview iframe. */
export function mountFrameMarkup(
  store: AppStore,
  target: FrameMarkupTarget,
  current: () => boolean,
  release: () => void,
): ((next: SwitchIntent) => void) | undefined {
  const { source, anchor, trigger, draft } = target;
  const host = document.createElement('section');
  host.className = 'frame-markup-host';
  host.setAttribute('aria-label', 'Frame markup');
  const sourceURL =
    source instanceof HTMLImageElement ? (source.getAttribute('src') ?? undefined) : undefined;
  const inline = anchor.contains(trigger);
  const lifetime = new AbortController();
  const blocked: HTMLElement[] = [];
  let frozen: HTMLCanvasElement | undefined;
  let pending: AbortController | undefined;
  let unsubscribe = () => {};
  const valid = () => !lifetime.signal.aborted && current() && host.isConnected;

  const ownsFocus = () => {
    const active = document.activeElement;
    return active === trigger || host.contains(active) || active === host.closest(MODAL);
  };

  const editor = createRef<EditState>();
  let candidate: SwitchIntent | undefined;
  let prompt: ReturnType<typeof switchPrompt> | undefined;
  let revision = 0;
  let previousControl: HTMLElement | undefined;
  host.addEventListener('focusin', (event) => {
    if (event.target instanceof HTMLElement) previousControl = event.target;
  });
  function clearPrompt(restore = false) {
    revision++;
    const { source, trigger: requester } = candidate?.target ?? {};
    const hadFocus = restore && prompt?.host.contains(document.activeElement);
    if (source) for (const event of PLAYHEAD_EVENTS) source.removeEventListener(event, check);
    candidate = undefined;
    prompt?.remove();
    prompt = undefined;
    if (
      hadFocus &&
      document.activeElement === document.body &&
      requester?.isConnected &&
      !requester.closest(UNFOCUSABLE) &&
      !modalBlockers(requester).length
    )
      requester.focus(NO_SCROLL);
  }
  function requestSwitch(next: SwitchIntent) {
    const state = editor.current?.();
    const live = valid();
    if (!live || !state || state === 'clean') {
      finish(live ? undefined : 'invalidated');
      next.activate();
      return;
    }
    if (
      candidate?.target.trigger === next.target.trigger &&
      candidate.valid() &&
      prompt?.host.isConnected
    ) {
      prompt.focus();
      return;
    }
    clearPrompt();
    candidate = next;
    const keep = (explicit: boolean) => {
      if (candidate !== next) return;
      clearPrompt();
      const version = revision;
      const { trigger: pencil, exitViewer } = next.target;
      const blockers = () => modalBlockers(host);
      const reveal = () => {
        if (revision !== version || !valid()) return;
        if (!blockers().length && !host.closest('[inert]')) {
          if (
            previousControl &&
            host.contains(previousControl) &&
            !previousControl.closest(UNFOCUSABLE)
          ) {
            previousControl.focus(NO_SCROLL);
          }
          if (!host.contains(document.activeElement))
            host.querySelector<HTMLElement>('[data-markup-focus]')?.focus(NO_SCROLL);
          if (host.contains(document.activeElement)) {
            document.activeElement?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
            return;
          }
        }
        if (blockers().every((modal) => modal.contains(pencil)) && !pencil.closest('[inert]'))
          pencil.focus(NO_SCROLL);
      };
      const blocking = blockers();
      if (
        explicit &&
        next.valid() &&
        valid() &&
        exitViewer &&
        blocking.length === 1 &&
        blocking[0].contains(pencil) &&
        !pencil.closest('[inert]')
      ) {
        // Only a registered requester may release its own viewer. Native close
        // and Preact unmount must give the transcript back before we reveal it.
        exitViewer(reveal);
      } else reveal();
    };
    prompt = switchPrompt(
      next.target.trigger,
      state === 'saving'
        ? null
        : () => {
            if (candidate !== next || !next.valid() || !valid()) {
              check();
              return;
            }
            if (editor.current?.() === 'saving') {
              clearPrompt();
              requestSwitch(next);
              return;
            }
            finish(); // Never focus the old pencil when relinquishing the row.
            next.activate();
          },
      keep,
    );
    const video = next.target.source;
    if (video instanceof HTMLVideoElement)
      for (const event of PLAYHEAD_EVENTS) video.addEventListener(event, check);
  }
  function finish(reason?: 'cancel' | 'added' | 'invalidated'): void {
    if (lifetime.signal.aborted) return;
    const restoreFocus = ownsFocus();
    const returnToComposer = reason === 'added' && target.exitViewer && host.closest(MODAL);
    const state = editor.current?.();
    clearPrompt(!!reason);
    lifetime.abort();
    pending?.abort();
    observer.disconnect();
    unsubscribe();
    for (const element of blocked) element.inert = false;
    anchor.removeAttribute('data-frame-markup-hidden');
    anchor.classList.remove('frame-markup-inline');
    render(null, host);
    host.remove();
    release();
    if (frozen) frozen.width = frozen.height = 0;
    if (reason === 'added' && draft) {
      draft.reopen();
      return;
    }
    if (reason === 'added') {
      target.exitViewer?.();
      store.toast('Marked frame added to draft.', 'success');
      if (restoreFocus && returnToComposer) {
        const active = document.activeElement;
        queueMicrotask(() => {
          if (document.activeElement === active || document.activeElement === document.body)
            document.getElementById('promptInput')?.focus(NO_SCROLL);
        });
        return;
      }
    } else if (reason === 'invalidated' && state && state !== 'clean') {
      store.toast('Frame markup closed because the original media or draft changed.', 'error');
    }
    if (restoreFocus && (reason === 'cancel' || reason === 'added')) trigger.focus(NO_SCROLL);
  }
  const check = () => {
    if (!valid()) finish('invalidated');
    else if (candidate && (!candidate.valid() || !prompt?.host.isConnected)) clearPrompt(true);
  };
  const observer = new MutationObserver(check);
  const guard = () => {
    if (!valid()) {
      finish('invalidated');
      throw new Error('The original draft is no longer open.');
    }
    if (store.sendPending.peek())
      throw new Error('Wait for the pending send, then add this frame.');
  };

  function panel(message: string, file = false, error = ''): void {
    render(
      <div
        class="frame-markup-notice"
        onKeyDown={(event) => {
          if (event.key === 'Escape') {
            event.preventDefault();
            event.stopPropagation();
            finish('cancel');
          }
        }}
      >
        <span role="status">{message}</span>
        {file && (
          <label class="btn">
            Choose screenshot
            <input
              aria-label="Choose screenshot"
              type="file"
              accept="image/png,image/jpeg,image/webp"
              onChange={(event) => {
                const input = event.currentTarget,
                  picked = input.files?.[0];
                input.value = '';
                if (picked) void prepare(picked);
              }}
            />
          </label>
        )}
        <button type="button" class="btn" onClick={() => finish('cancel')}>
          Cancel
        </button>
        {error && <p role="alert">{error}</p>}
      </div>,
      host,
    );
  }

  async function prepare(file?: File, takeFocus = ownsFocus()): Promise<void> {
    pending?.abort();
    const request = new AbortController();
    pending = request;
    try {
      // Read the actual frame/viewport before status UI can affect layout.
      const saved = file
        ? undefined
        : store.attachments.peek().find(({ id }) => id === draft?.id)?.markup;
      const picture = file ?? (saved && new File([saved.original], target.name));
      const result = picture
        ? captureScreenshot(picture, request.signal)
        : captureFrame(source, target.name, request.signal);
      panel(file ? 'Opening screenshot…' : 'Preparing frame…');
      if (takeFocus) host.querySelector('button')?.focus(NO_SCROLL);
      const { canvas, name, frameCaption } = await result;
      if (!valid() || request.signal.aborted) {
        canvas.width = canvas.height = 0;
        check();
        return;
      }
      frozen = canvas;
      if (inline) host.style.minHeight = `${anchor.getBoundingClientRect().height}px`;
      const focusOnOpen = ownsFocus();
      anchor.setAttribute('data-frame-markup-hidden', '');
      render(
        <FrameMarkup
          stateRef={editor}
          frame={canvas}
          marks={saved?.marks}
          focusOnOpen={focusOnOpen}
          name={frameCaption ?? name}
          onClose={() => finish('cancel')}
          onSave={async (marked, marks) => {
            clearPrompt(true);
            try {
              guard();
              const [output, original] = await Promise.all([
                exportFrame(marked, name, store.attachmentPolicy.peek().maxBytes, lifetime.signal),
                saved?.original ?? encodeOriginal(canvas, lifetime.signal),
              ]);
              guard();
              const invalid = validateAttachmentFile(
                output,
                store.attachments.peek().length - (draft ? 1 : 0),
                store.attachmentPolicy.peek(),
              );
              if (invalid) throw new Error(invalid.message);
              const markup = { original, marks };
              if (draft) {
                store.composer.replaceImage(draft.id, output, markup);
                await attachmentReady(store, draft.id, lifetime.signal);
              } else if (
                !store.composer.addAttachments([output], { frameCaption, markup, sourceURL })
              )
                throw new Error('Could not add this frame to the draft.');
              finish('added');
            } finally {
              // A Keep decision awaiting its viewer's close no longer has a candidate.
              if (candidate) clearPrompt(true);
            }
          }}
        />,
        host,
      );
    } catch (err) {
      if (!valid() || request.signal.aborted) {
        check();
        return;
      }
      const message = err instanceof Error ? err.message : 'Could not read the frame.';
      const focusPicker = ownsFocus();
      panel(
        file ? 'Choose a cropped screenshot of the visible area.' : message,
        true,
        file ? message : '',
      );
      if (focusPicker) host.querySelector('input')?.focus(NO_SCROLL);
    }
  }

  if (inline) {
    // Overlay the status inside the original box. Following the image with an
    // in-flow panel briefly stacks both heights while decode() is pending.
    anchor.classList.add('frame-markup-inline');
    anchor.append(host);
  } else anchor.after(host);
  // Initial activation can come from a pointer on browsers that don't focus buttons.
  const focusOnStart = ownsFocus() || document.activeElement === document.body;
  if (host.parentElement?.classList.contains('lightbox')) {
    // Only the local editor owns focus/gestures until we give the viewer back.
    // Keep the actual paused/zoomed media connected and preserve prior inert state.
    for (const sibling of host.parentElement.children) {
      if (sibling !== host && sibling instanceof HTMLElement && !sibling.inert) {
        sibling.inert = true;
        blocked.push(sibling);
      }
    }
    host.addEventListener('keydown', (event) => trapOverlayFocus(event), {
      signal: lifetime.signal,
    });
  }
  // Only observe while editing. A rerender, gallery navigation, session switch
  // or removed tool output cannot deliver late pixels into a different draft.
  observer.observe(document.body, {
    subtree: true,
    childList: true,
    attributes: true,
    attributeFilter: ['src'],
  });
  unsubscribe = effect(() => {
    void store.activeSessionId.value;
    void store.draftActive.value;
    void store.composer.attachmentsAllowed.value;
    void store.authRequired.value;
    check();
  });
  if (!valid()) {
    unsubscribe();
    finish();
    return;
  }
  window.addEventListener('pagehide', () => finish(), { signal: lifetime.signal });
  if (source instanceof HTMLIFrameElement)
    source.addEventListener('load', () => finish('invalidated'), { signal: lifetime.signal });
  void prepare(undefined, focusOnStart);
  return requestSwitch;
}
