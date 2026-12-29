import { effect } from '@preact/signals';
import { loadImageFile } from '../../api/image-file';
import { formatImageComments, type ImageComment } from '../../domain/image-comments';
import type { Attachment } from '../../domain/types';
import type { AppStore, LightboxItem } from '../../stores/app-store';
import { requestTranscriptScrollToTail } from '../transcript-scroll';
import type { VideoStill } from './video-still';

export interface ItemComments {
  item: LightboxItem | VideoStill;
  comments: ImageComment[];
}

const isImage = (attachment: Attachment) => attachment.type.startsWith('image/');

export function sendsImmediately(store: AppStore, fromDraft: boolean): boolean {
  const prompt = store.prompt.value.trim();
  const unrelated = !fromDraft && Boolean(prompt || store.attachments.value.length);
  return (
    !unrelated &&
    !prompt.startsWith('/') &&
    !store.sendBlocked.value &&
    (store.canSteer.value || !store.runActive.value) &&
    !store.liveStore.active.value
  );
}

function attachmentReady(store: AppStore, id: string, signal: AbortSignal): Promise<void> {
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

async function attachItems(
  store: AppStore,
  entries: ItemComments[],
  signal: AbortSignal,
): Promise<string[]> {
  const owner = store.composer.storageId();
  const { maxBytes } = store.attachmentPolicy.peek();
  const files = await Promise.all(
    entries.map(({ item }) =>
      'file' in item ? item.file : loadImageFile(item.src, item.name || '', maxBytes, signal),
    ),
  );
  if (store.composer.storageId() !== owner)
    throw new Error('The conversation changed before the image was attached.');
  const start = store.attachments.peek().length;
  for (const [index, file] of files.entries()) {
    const { item } = entries[index];
    store.composer.addAttachments([file], 'file' in item ? item.frameCaption : undefined);
  }
  const added = store.attachments
    .peek()
    .slice(start)
    .map(({ id }) => id!);
  try {
    if (added.length < files.length) throw new Error('Could not attach this image.');
    await Promise.all(added.map((id) => attachmentReady(store, id, signal)));
    return added;
  } catch (error) {
    for (const id of added) store.removeAttachment(id);
    throw error;
  }
}

export async function sendImageComments(
  store: AppStore,
  entries: ItemComments[],
  fromDraft: boolean,
  signal: AbortSignal,
): Promise<void> {
  const immediate = sendsImmediately(store, fromDraft);
  const ids = fromDraft
    ? entries.map(({ item }) => item.key)
    : await attachItems(store, entries, signal);
  const images = store.attachments.peek().filter(isImage);
  const text = formatImageComments(
    entries.map(({ comments }, index) => {
      const position = images.findIndex(({ id }) => id === ids[index]);
      if (position < 0) throw new Error('This image is no longer attached to your message.');
      return { number: position + 1, comments };
    }),
  );
  const prompt = store.prompt.peek().trim();
  store.prompt.value = prompt ? `${prompt}\n\n${text}` : text;
  if (!immediate || !sendsImmediately(store, true) || store.warnIfPathNotesPending()) {
    store.toast('Comments added to your message.', 'success');
    return;
  }
  requestTranscriptScrollToTail();
  if (store.canSteer.peek()) void store.steer(store.prompt.peek());
  else void store.send({ fromComposer: true });
}
