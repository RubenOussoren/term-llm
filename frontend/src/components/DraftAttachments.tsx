import type { RefObject } from 'preact';
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'preact/hooks';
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

const OVERFLOW_EPSILON = 1;
const FRAME_TIME = /^Video frame at ((?:\d+:)?\d{2}:\d{2}(?:\.\d+)?)(?=\s|$)/;

function thumbnail({ status, type, previewURL }: Attachment): string {
  const settled = status !== 'preparing' && status !== 'error';
  return (settled && type.startsWith('image/') && previewURL) || '';
}

function frameTimestamp(caption?: string): string {
  return caption?.match(FRAME_TIME)?.[1] ?? '';
}

function isTileVisible(list: HTMLElement, tile: HTMLElement): boolean {
  const listRect = list.getBoundingClientRect();
  const tileRect = tile.getBoundingClientRect();
  if (listRect.width <= 0 || tileRect.width <= 0) return false;
  return tileRect.left >= listRect.left - 1 && tileRect.right <= listRect.right + 1;
}

function preventFocusSteal(event: MouseEvent): void {
  event.preventDefault();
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
          onMouseDown={preventFocusSteal}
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
  const src = failed ? '' : preview;
  const timestamp = src && status !== 'preparing' ? frameTimestamp(frameCaption) : '';
  return (
    <li
      class={`attachment-chip${src ? ' is-image' : ''}${failed ? ' is-error' : ''}`}
      title={frameCaption || name}
    >
      {src ? (
        <ImageTile attachment={attachment} src={src} onPreview={onPreview} />
      ) : (
        <FileTile attachment={attachment} />
      )}
      {timestamp && <span class="att-frame-time">{timestamp}</span>}
      <button
        class="att-remove"
        type="button"
        aria-label={`Remove ${name}`}
        onMouseDown={preventFocusSteal}
        onClick={onRemove}
      >
        <Icon name="close" />
      </button>
    </li>
  );
}

function ScrollButton({
  direction,
  buttonRef,
  onClick,
}: {
  direction: 'prev' | 'next';
  buttonRef: RefObject<HTMLButtonElement | null>;
  onClick: () => void;
}) {
  const prev = direction === 'prev';
  return (
    <button
      ref={buttonRef}
      type="button"
      class={`att-scroll-btn is-${direction}`}
      aria-label={prev ? 'Previous uploads' : 'Next uploads'}
      aria-controls="attachmentsStrip"
      onMouseDown={preventFocusSteal}
      onClick={onClick}
    >
      <Icon name={prev ? 'chevron-left' : 'chevron-right'} />
    </button>
  );
}

function revealTile(tile: HTMLLIElement | null, inline: ScrollLogicalPosition = 'nearest') {
  tile?.scrollIntoView?.({ block: 'nearest', inline });
}

function revealKeyboardFocus({ target }: FocusEvent) {
  const button = target as HTMLElement;
  if (button.matches(':focus-visible')) revealTile(button.closest('li'));
}

export function DraftAttachments({ prompt }: { prompt: RefObject<HTMLTextAreaElement | null> }) {
  const store = useStore();
  const strip = useRef<HTMLUListElement>(null);
  const prevBtn = useRef<HTMLButtonElement>(null);
  const nextBtn = useRef<HTMLButtonElement>(null);
  const [overflow, setOverflow] = useState({ prev: false, next: false });
  const pendingNavFocus = useRef<'prev' | 'next' | null>(null);
  const attachments = store.attachments.value;
  const count = attachments.length;
  const failedCount = attachments.filter((item) => item.status === 'error').length;
  const previousCount = useRef(count);
  const failures = useRef<HTMLLIElement[]>([]);
  const activeFailure = useRef<HTMLLIElement | null>(null);

  const syncOverflow = useCallback(() => {
    const list = strip.current;
    if (!list) return;
    const prev = list.scrollLeft > OVERFLOW_EPSILON;
    const next = list.scrollLeft + list.clientWidth < list.scrollWidth - OVERFLOW_EPSILON;
    if (!prev && document.activeElement === prevBtn.current) pendingNavFocus.current = 'next';
    else if (!next && document.activeElement === nextBtn.current) pendingNavFocus.current = 'prev';
    setOverflow((current) =>
      current.prev === prev && current.next === next ? current : { prev, next },
    );
  }, []);

  useEffect(() => {
    const list = strip.current;
    if (!list) return;
    if (typeof ResizeObserver === 'undefined') {
      window.addEventListener('resize', syncOverflow);
      return () => window.removeEventListener('resize', syncOverflow);
    }
    const observer = new ResizeObserver(syncOverflow);
    observer.observe(list);
    return () => observer.disconnect();
  }, [syncOverflow]);

  useLayoutEffect(() => {
    const target = pendingNavFocus.current;
    if (!target) return;
    pendingNavFocus.current = null;
    const button = target === 'prev' ? prevBtn.current : nextBtn.current;
    (button ?? prompt.current)?.focus({ preventScroll: true });
  }, [overflow.prev, overflow.next, prompt]);

  useLayoutEffect(() => {
    const list = strip.current;
    if (!list) return;

    if (count > previousCount.current) list.scrollLeft = list.scrollWidth;
    previousCount.current = count;

    // Keyed tiles survive progress updates. Only reveal a new failure or a
    // remaining one after retry/removal; don't undo the user's own scrolling.
    const previous = failures.current;
    const current = Array.from(list.querySelectorAll<HTMLLIElement>('li.is-error'));
    failures.current = current;
    const added = current.find((tile) => !previous.includes(tile));
    if (added) {
      activeFailure.current = added;
      revealTile(added);
    } else if (current.length < previous.length) {
      const visible = current.find((tile) => isTileVisible(list, tile));
      activeFailure.current = visible ?? current[0] ?? null;
      // Keyboard removal has already moved focus to a neighbouring button.
      if (!visible && !list.contains(document.activeElement)) revealTile(activeFailure.current);
    }
    syncOverflow();
  }, [attachments, count, syncOverflow]);

  const scrollStrip = (direction: -1 | 1) => {
    const list = strip.current!;
    list.scrollBy({
      left: direction * list.clientWidth * 0.75,
      behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth',
    });
  };

  const jumpToNextFailure = (event: MouseEvent) => {
    const tiles = failures.current;
    const index = activeFailure.current ? tiles.indexOf(activeFailure.current) : -1;
    const ordered = [...tiles.slice(index + 1), ...tiles.slice(0, index + 1)];
    const tile = ordered.find((item) => !isTileVisible(strip.current!, item)) ?? ordered[0];
    if (!tile) return;
    activeFailure.current = tile;
    revealTile(tile, 'center');
    if (event.detail === 0) tile.querySelector('button')?.focus({ preventScroll: true });
  };

  const openPreview = (id?: string) => {
    const items = attachments.filter(thumbnail).map((attachment) => ({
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
    <div class="attachments-area">
      <div
        class={`attachments-viewport${overflow.prev ? ' can-scroll-prev' : ''}${overflow.next ? ' can-scroll-next' : ''}`}
      >
        {overflow.prev && (
          <ScrollButton direction="prev" buttonRef={prevBtn} onClick={() => scrollStrip(-1)} />
        )}
        <ul
          id="attachmentsStrip"
          class="attachments"
          aria-label="Uploads"
          ref={strip}
          onScroll={syncOverflow}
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
        {overflow.next && (
          <ScrollButton direction="next" buttonRef={nextBtn} onClick={() => scrollStrip(1)} />
        )}
      </div>
      {failedCount > 0 && (
        <button
          type="button"
          class="attachments-failures"
          aria-controls="attachmentsStrip"
          title={failedCount === 1 ? 'Jump to failed upload' : 'Jump to next failed upload'}
          onMouseDown={preventFocusSteal}
          onClick={jumpToNextFailure}
        >
          <Icon name="alert-circle" class="att-failures-icon" />
          <span>{failedCount === 1 ? '1 upload failed' : `${failedCount} uploads failed`}</span>
        </button>
      )}
    </div>
  );
}
