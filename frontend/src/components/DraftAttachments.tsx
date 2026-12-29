import type { RefObject } from 'preact';
import { useLayoutEffect, useRef } from 'preact/hooks';
import { useStore } from '../app/context';
import { attachmentIconName } from '../domain/attachment-icons';
import {
  attachmentTypeLabel,
  formatAttachmentSize,
  isNativeImageType,
} from '../domain/attachments';
import type { Attachment } from '../domain/types';
import { Icon } from './Icon';
import { useAttachmentPreview } from './useAttachmentPreview';
import '../styles/features/draft-attachments.css';

function thumbnail({ status, type, previewURL }: Attachment): string {
  const settled = status !== 'preparing' && status !== 'error';
  return (settled && type.startsWith('image/') && previewURL) || '';
}

function Progress({ value = 0 }: { value?: number }) {
  return (
    <span class="att-status" role="status">
      <span class="visually-hidden">Preparing </span>
      {Math.round(value * 100)}%
    </span>
  );
}

function UploadError({ attachment }: { attachment: Attachment }) {
  const store = useStore();
  return (
    <span class="att-error" role="alert">
      <span title={attachment.error}>{attachment.error || 'Preparation failed'}</span>
      {(attachment.file || attachment.blobRef) && (
        <button
          type="button"
          aria-label={`Retry preparing ${attachment.name}`}
          onClick={() => store.retryAttachment(attachment.id)}
        >
          Retry
        </button>
      )}
    </span>
  );
}

function ImageTile({
  attachment,
  src,
  onPreview,
}: {
  attachment: Attachment;
  src: string;
  onPreview: () => void;
}) {
  if (attachment.status === 'preparing')
    return (
      <>
        <img src={src} alt={attachment.name} />
        <Progress value={attachment.progress} />
      </>
    );
  return (
    <button
      class="att-preview"
      type="button"
      aria-label={`Preview ${attachment.name}`}
      onClick={onPreview}
    >
      <img src={src} alt="" />
    </button>
  );
}

function FileTile({ attachment }: { attachment: Attachment }) {
  const { name, type, status, size, progress } = attachment;
  return (
    <>
      <span class="att-type">
        <Icon name={attachmentIconName(type, name)} class="att-icon" />
        <span>{attachmentTypeLabel(name)}</span>
      </span>
      <span class="att-name">{name}</span>
      {status === 'error' ? (
        <UploadError attachment={attachment} />
      ) : status === 'preparing' ? (
        <Progress value={progress} />
      ) : (
        <span class="att-size">{formatAttachmentSize(size)}</span>
      )}
    </>
  );
}

function DraftAttachment({
  attachment,
  onPreview,
  onRemove,
}: {
  attachment: Attachment;
  onPreview: () => void;
  onRemove: (event: MouseEvent) => void;
}) {
  const { name, type, status, file, frameCaption } = attachment;
  const original = status === 'preparing' && isNativeImageType(type) ? file : undefined;
  const preview = useAttachmentPreview(original, thumbnail(attachment));
  const failed = status === 'error';
  const tile = useRef<HTMLLIElement>(null);
  useLayoutEffect(() => {
    if (failed) revealTile(tile.current);
  }, [failed]);
  const src = failed ? '' : preview;
  return (
    <li
      ref={tile}
      class={`attachment-chip${src ? ' is-image' : ''}${failed ? ' is-error' : ''}`}
      title={frameCaption || name}
    >
      {src ? (
        <ImageTile attachment={attachment} src={src} onPreview={onPreview} />
      ) : (
        <FileTile attachment={attachment} />
      )}
      <button class="att-remove" type="button" aria-label={`Remove ${name}`} onClick={onRemove}>
        <Icon name="close" />
      </button>
    </li>
  );
}

function revealTile(tile: HTMLLIElement | null) {
  tile?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
}

function revealKeyboardFocus({ target }: FocusEvent) {
  const button = target as HTMLElement;
  if (button.matches(':focus-visible')) revealTile(button.closest('li'));
}

export function DraftAttachments({ prompt }: { prompt: RefObject<HTMLTextAreaElement | null> }) {
  const store = useStore();
  const strip = useRef<HTMLUListElement>(null);
  const attachments = store.attachments.value;
  const count = attachments.length;
  const previousCount = useRef(count);
  useLayoutEffect(() => {
    if (count > previousCount.current) strip.current!.scrollLeft = strip.current!.scrollWidth;
    previousCount.current = count;
  }, [count]);

  const openPreview = (id?: string) => {
    const items = attachments.filter(thumbnail).map((attachment) => ({
      key: attachment.id!,
      src: attachment.previewURL!,
      type: 'image' as const,
      name: attachment.name,
    }));
    const index = items.findIndex((item) => item.key === id);
    store.lightbox.value = {
      ...items[index],
      items,
      index,
      onRemove: (item) => store.removeAttachment(item.key),
      fallbackFocus: () => prompt.current,
    };
  };
  const remove = (event: MouseEvent, id?: string) => {
    const fromKeyboard = event.detail === 0;
    const tile = (event.currentTarget as HTMLElement).closest('li')!;
    const neighbour = tile.nextElementSibling || tile.previousElementSibling;
    store.removeAttachment(id);
    if (fromKeyboard)
      (neighbour?.querySelector<HTMLElement>('.att-remove') || prompt.current)?.focus();
  };
  return (
    <ul
      id="attachmentsStrip"
      class="attachments"
      aria-label="Uploads"
      ref={strip}
      onFocusIn={revealKeyboardFocus}
    >
      {attachments.map((attachment) => (
        <DraftAttachment
          key={attachment.id}
          attachment={attachment}
          onPreview={() => openPreview(attachment.id)}
          onRemove={(event) => remove(event, attachment.id)}
        />
      ))}
    </ul>
  );
}
