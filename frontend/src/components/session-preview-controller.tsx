import { signal } from '@preact/signals';
import { createContext } from 'preact';
import { useContext, useLayoutEffect, useMemo } from 'preact/hooks';
import { useStore } from '../app/context';
import type { Session } from '../domain/types';
import { lazyComponent } from './lazyComponent';

// Wait for intent on first hover; keep scanning and keyboard navigation quick.
const INITIAL_HOVER_MS = 350;
const SWITCH_OR_FOCUS_MS = 100;
// A short grace period bridges the gap between the sidebar and the card.
export const PREVIEW_LEAVE_GRACE_MS = 300;

export type SessionPreviewMode = 'hover' | 'modal';
interface Preview {
  session: Session;
  mode: SessionPreviewMode;
  anchorEl: HTMLElement;
  returnFocusEl?: HTMLElement | null;
}
export interface SessionPreviewProps extends Preview {
  controller: Controller;
}

function LoadError({ mode, controller }: SessionPreviewProps) {
  const store = useStore();
  useLayoutEffect(() => {
    if (mode === 'modal') store.toast('Preview unavailable. Reload to retry.', 'error');
    controller.dismiss();
  }, [mode, controller, store]);
  return null;
}

export const LazySessionPreview = lazyComponent<SessionPreviewProps>(() =>
  import('./SessionPreview').then((module) => module.SessionPreview).catch(() => LoadError),
);

// Each sidebar has one current intent. Only the host observes it, so passing
// over a row doesn't cause other rows or the sidebar to re-render.
function createController() {
  const active = signal<Preview | null>(null);
  let timer: number | undefined;
  const cancel = () => {
    window.clearTimeout(timer);
    timer = undefined;
  };
  const dismiss = () => {
    cancel();
    active.value = null;
  };
  const schedule = (session: Session, anchorEl: HTMLElement, keyboard?: boolean) => {
    cancel();
    const current = active.peek();
    if (current?.mode === 'modal' || current?.anchorEl === anchorEl) return;
    // Download code in parallel with the delay, but do not mount the card
    // (or request a reply) until both finish and the intent is still current.
    const loaded = LazySessionPreview.preload();
    const id = window.setTimeout(
      async () => {
        await loaded;
        if (timer === id && anchorEl.isConnected)
          active.value = { session, anchorEl, mode: 'hover' };
      },
      keyboard || current ? SWITCH_OR_FOCUS_MS : INITIAL_HOVER_MS,
    );
    timer = id;
  };
  const openModal = (
    session: Session,
    anchorEl: HTMLElement | null,
    returnFocusEl: HTMLElement | null,
  ) => {
    cancel();
    if (anchorEl) active.value = { session, anchorEl, returnFocusEl, mode: 'modal' };
  };
  return { active, cancel, dismiss, schedule, openModal };
}

type Controller = ReturnType<typeof createController>;
export const SessionPreviewContext = createContext<Controller | null>(null);
export const useSessionPreview = () => useContext(SessionPreviewContext)!;

export function useSessionPreviewController() {
  return useMemo(createController, []);
}

export function SessionPreviewHost({ controller }: { controller: Controller }) {
  const current = controller.active.value;
  return (
    current && (
      <LazySessionPreview
        key={current.session.id + current.mode}
        {...current}
        controller={controller}
      />
    )
  );
}
