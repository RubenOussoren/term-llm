import type { Attachment } from '../domain/types';
import type { AppStore } from '../stores/app-store';

export function draftThumbnail({ status, type, previewURL }: Attachment): string {
  const settled = status !== 'preparing' && status !== 'error';
  return (settled && type.startsWith('image/') && previewURL) || '';
}

export function openDraftPreview(store: AppStore, id?: string): void {
  const items = store.attachments
    .peek()
    .filter(draftThumbnail)
    .map((attachment) => ({
      key: attachment.id!,
      src: attachment.previewURL!,
      type: 'image' as const,
      name: attachment.name,
      width: attachment.width,
      height: attachment.height,
      size: attachment.size,
    }));
  const index = items.findIndex((item) => item.key === id);
  store.lightbox.value = {
    ...items[index],
    items,
    index,
    onRemove: (item) => store.removeAttachment(item.key),
    fallbackFocus: () => document.getElementById('promptInput'),
  };
}
