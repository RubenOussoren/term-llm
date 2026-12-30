import type { AppStore } from '../stores/app-store';

export interface FrameMarkupTarget {
  source: HTMLImageElement | HTMLVideoElement | HTMLIFrameElement;
  name: string;
  /** Replace this surface visually, without disconnecting its player/iframe. */
  anchor: HTMLElement;
  trigger: HTMLButtonElement;
  draft?: { id: string; reopen: () => void };
  /** Leave only this target’s owning viewer, without restoring launcher focus. */
  exitViewer?: (afterClose?: () => void) => void;
}

export interface SwitchIntent {
  target: FrameMarkupTarget;
  valid: () => boolean;
  activate: () => void;
}

type SwitchTo = (next: SwitchIntent) => void;
const open = new WeakMap<AppStore, SwitchTo>();

/** Only the intent and synchronous video freeze live on the eager side. */
export function startFrameMarkup(
  store: AppStore,
  target: FrameMarkupTarget,
  onActivate?: () => () => void,
): void {
  const { trigger, source, anchor } = target;
  const owner = store.composer.storageId();
  const epoch = store.selectionStore.generation;
  const src = source.getAttribute('src');
  const sourceValid = () =>
    trigger.isConnected &&
    anchor.isConnected &&
    source.isConnected &&
    src === source.getAttribute('src') &&
    epoch === store.selectionStore.generation &&
    owner === store.composer.storageId() &&
    store.composer.attachmentsAllowed.peek() &&
    !store.authRequired.peek();
  if (!sourceValid() || trigger.hasAttribute('data-frame-markup-active')) return;
  // Freeze the requested playhead before asking about dirty work. Never seek
  // back (or resume) if the user changes their mind or moves the playhead.
  const video = source instanceof HTMLVideoElement ? source : null;
  video?.pause();
  const time = video?.currentTime;
  const valid = () => sourceValid() && (!video || (video.paused && video.currentTime === time));
  const activate = () => {
    if (!valid()) return;
    const unpin = onActivate?.();
    const owns = () => open.get(store) === switchTo;
    const loaded = () => {
      trigger.removeEventListener('keydown', cancelLoad);
      trigger.removeAttribute('aria-busy');
    };
    const release = () => {
      if (!owns()) return;
      open.delete(store);
      loaded();
      trigger.removeAttribute('data-frame-markup-active');
      unpin?.();
    };
    function cancelLoad(event: KeyboardEvent) {
      if (event.key !== 'Escape') return;
      event.preventDefault();
      event.stopPropagation();
      release();
    }
    let mounted: SwitchTo | undefined;
    const switchTo: SwitchTo = (next) => {
      if (mounted) mounted(next);
      else {
        release();
        next.activate();
      }
    };
    const current = () => owns() && sourceValid();
    open.set(store, switchTo);
    trigger.addEventListener('keydown', cancelLoad);
    trigger.setAttribute('data-frame-markup-active', '');
    trigger.setAttribute('aria-busy', 'true');
    void import('./frame-markup/frame-markup-session')
      .then(({ mountFrameMarkup }) => {
        if (!owns()) return;
        loaded();
        if (valid()) mounted = mountFrameMarkup(store, target, current, release);
        else release();
      })
      .catch(() => {
        if (current()) store.toast('Could not load markup. Try the pencil again.', 'error');
        release();
      });
  };
  const previous = open.get(store);
  if (previous) previous({ target, valid, activate });
  else activate();
}
