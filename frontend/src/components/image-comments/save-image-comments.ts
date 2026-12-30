import { loadImageFile } from '../../api/image-file';
import type { ImageComment } from '../../domain/image-comments';
import type { AppStore, LightboxItem } from '../../stores/app-store';
import { attachmentReady } from '../../stores/attachment-ready';
import { requestTranscriptScrollToTail } from '../transcript-scroll';
import type { VideoStill } from './video-still';

export interface ItemComments {
  item: LightboxItem | VideoStill;
  comments: ImageComment[];
}

export function draftCopy(store: AppStore, { key, src }: LightboxItem) {
  return store.attachments.value.find(({ id, sourceURL }) => id === key || sourceURL === src);
}

export function canSendNow(store: AppStore, fromDraft: boolean): boolean {
  const prompt = store.prompt.value.trim();
  const unrelated =
    !fromDraft &&
    Boolean(prompt || store.attachments.value.some(({ comments }) => !comments?.length));
  return (
    !unrelated &&
    !prompt.startsWith('/') &&
    !store.sendBlocked.value &&
    (store.canSteer.value || !store.runActive.value) &&
    !store.liveStore.active.value
  );
}

export async function saveImageComments(
  store: AppStore,
  entries: ItemComments[],
  signal: AbortSignal,
): Promise<string[]> {
  const owner = store.composer.storageId();
  const { maxBytes } = store.attachmentPolicy.peek();
  const missing = entries.filter(
    ({ item, comments }) => comments.length && !draftCopy(store, item),
  );
  const files = await Promise.all(
    missing.map(({ item }) =>
      'file' in item ? item.file : loadImageFile(item.src, item.name || '', maxBytes, signal),
    ),
  );
  signal.throwIfAborted();
  if (store.composer.storageId() !== owner)
    throw new Error('The conversation changed before the image was attached.');
  for (const { item, comments } of entries) {
    const copy = draftCopy(store, item);
    if (copy?.id) store.composer.setImageComments(copy.id, comments);
  }
  const start = store.attachments.peek().length;
  for (const [index, file] of files.entries()) {
    const { item, comments } = missing[index];
    store.composer.addAttachments(
      [file],
      'file' in item
        ? { frameCaption: item.frameCaption, comments }
        : { sourceURL: item.src, comments },
    );
  }
  const added = store.attachments
    .peek()
    .slice(start)
    .map(({ id }) => id!);
  if (added.length === files.length) return added;
  for (const id of added) store.removeAttachment(id);
  throw new Error('Could not attach this image.');
}

export async function sendImageComments(
  store: AppStore,
  entries: ItemComments[],
  signal: AbortSignal,
): Promise<string[]> {
  const added = await saveImageComments(store, entries, signal);
  try {
    await Promise.all(added.map((id) => attachmentReady(store, id, signal)));
  } catch (error) {
    for (const id of added) store.removeAttachment(id);
    throw error;
  }
  if (!canSendNow(store, true) || store.warnIfPathNotesPending()) return added;
  requestTranscriptScrollToTail();
  if (store.canSteer.peek()) void store.steer(store.prompt.peek());
  else void store.send({ fromComposer: true });
  return added;
}
