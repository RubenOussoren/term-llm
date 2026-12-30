import { effect } from '@preact/signals';
import type { AppStore } from './app-store';

export function attachmentReady(store: AppStore, id: string, signal: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    let stop = () => {};
    let settled = false;
    const settle = (finish: () => void) => {
      if (settled) return;
      settled = true;
      signal.removeEventListener('abort', abort);
      queueMicrotask(() => stop());
      finish();
    };
    const abort = () => settle(() => reject(signal.reason));
    signal.addEventListener('abort', abort, { once: true });
    stop = effect(() => {
      const entry = store.attachments.value.find((attachment) => attachment.id === id);
      if (!entry) settle(() => reject(new Error('The image is no longer attached.')));
      else if (entry.status === 'error')
        settle(() => reject(new Error(entry.error || 'Could not attach this image.')));
      else if (!entry.status || entry.status === 'ready') settle(resolve);
    });
    if (signal.aborted) abort();
  });
}
