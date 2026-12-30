import type { AppStore, LightboxItem } from '../stores/app-store';
import { openDraftPreview } from './draft-preview';
import { mediaMarkupButton } from './transcript-media';

/** The slot belongs to this gallery item, and the source is the displayed player. */
export function mountLightboxMarkup(
  store: AppStore,
  slot: HTMLElement | null,
  anchor: HTMLElement | null,
  item: LightboxItem,
  close: () => void,
): void {
  if (!slot || slot.firstChild || !anchor) return;
  const source = anchor.querySelector<HTMLImageElement | HTMLVideoElement>(
    item.type === 'image' ? 'img' : 'video',
  );
  if (!source) return;
  const media = store.lightbox.peek();
  slot.append(
    mediaMarkupButton(
      store,
      {
        source,
        anchor,
        name: item.name || item.type,
        ...(media?.onRemove && {
          draft: { id: item.key, reopen: () => openDraftPreview(store, item.key) },
        }),
        exitViewer: (afterClose) => {
          if (store.lightbox.peek() !== media) return;
          close();
          if (!afterClose) return;
          // Let focus and scroll return to the transcript. A newer reader
          // gesture or a reopened viewer takes priority over delayed reveal.
          const input = new AbortController();
          for (const type of ['pointerdown', 'wheel', 'keydown', 'touchmove'])
            window.addEventListener(type, () => input.abort(), {
              capture: true,
              passive: true,
              signal: input.signal,
            });
          requestAnimationFrame(() => {
            if (!input.signal.aborted && !store.lightbox.peek()) afterClose();
            input.abort();
          });
        },
      },
      'lightbox-btn lightbox-tool',
      'Markup',
    ),
  );
}
