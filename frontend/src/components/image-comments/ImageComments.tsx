import type { Ref, RefObject } from 'preact';
import { useImperativeHandle, useLayoutEffect, useRef, useState } from 'preact/hooks';
import { useStore } from '../../app/context';
import { withComment, type ImageComment } from '../../domain/image-comments';
import type { LightboxItem } from '../../stores/app-store';
import { uuid } from '../../stores/store-utils';
import { Icon } from '../Icon';
import type { View } from '../lightbox-geometry';
import { CommentForm, type Editing } from './CommentForm';
import { stageRect } from './comment-geometry';
import {
  canSendNow,
  draftCopy,
  saveImageComments,
  sendImageComments,
  type ItemComments,
} from './save-image-comments';
import { clamp, useImageSize, useImageTap, type Spot } from './use-image-surface';
import './image-comments.css';

const focus = (element: HTMLElement | null | undefined) => element?.focus({ preventScroll: true });

export interface ImageCommentsHandle {
  escape: () => void;
  leave: (then: () => void) => void;
}

export interface ImageCommentsProps {
  handle: Ref<ImageCommentsHandle>;
  content: RefObject<HTMLElement | null>;
  image: RefObject<HTMLImageElement | null>;
  view: View;
  items: ItemComments['item'][];
  current: LightboxItem;
  fromDraft: boolean;
  onExit: () => void;
  onDone: () => void;
}

export function ImageComments({
  handle,
  content,
  image,
  view,
  items,
  current,
  fromDraft,
  onExit,
  onDone,
}: ImageCommentsProps) {
  const store = useStore();
  const layer = useRef<HTMLDivElement>(null);
  const form = useRef<HTMLFormElement>(null);
  const textarea = useRef<HTMLTextAreaElement>(null);
  const targetButton = useRef<HTMLButtonElement>(null);
  const byKeyboard = useRef(true);
  const sending = useRef<AbortController | null>(null);
  const size = useImageSize(image, current.key);
  const [comments, setComments] = useState<Record<string, ImageComment[]>>(() =>
    Object.fromEntries(items.map((item) => [item.key, draftCopy(store, item)?.comments ?? []])),
  );
  const [editing, setEditing] = useState<Editing | null>(null);
  const [target, setTarget] = useState<Spot | null>(null);
  const [leaving, setLeaving] = useState<{ then: () => void } | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const own = comments[current.key] ?? [];
  const total = Object.values(comments).reduce((sum, list) => sum + list.length, 0);
  const isNew = Boolean(editing && !comments[editing.key]?.some(({ id }) => id === editing.id));
  const pending = isNew && editing?.text.trim() ? 1 : 0;
  const count = total + pending;
  const stage = stageRect(size, view);
  const spot = target ?? {
    x: clamp(0.5 - (stage.width ? view.pan.x / stage.width : 0)),
    y: clamp(0.5 - (stage.height ? view.pan.y / stage.height : 0)),
  };
  const sendable = canSendNow(store, fromDraft);

  const returnFocus = () =>
    focus(
      byKeyboard.current ? targetButton.current : layer.current?.closest<HTMLElement>('.lightbox'),
    );
  const commit = (text = editing?.text ?? '') => {
    if (!editing) return comments;
    const { key, ...comment } = editing;
    const next = { ...comments, [key]: withComment(comments[key] ?? [], { ...comment, text }) };
    setComments(next);
    setEditing(null);
    return next;
  };
  const open = (next: Editing) => {
    if (busy || leaving) return;
    commit();
    setEditing(next);
    setError('');
    if (form.current) form.current.hidden = false;
    focus(textarea.current);
  };
  const openNew = (at: Spot, keyboard = false) => {
    byKeyboard.current = keyboard;
    open({ ...at, key: current.key, id: uuid(), text: '' });
  };
  const stay = () => {
    setLeaving(null);
    returnFocus();
  };
  const finish = async (then: () => void, send = false) => {
    const written = commit();
    const entries = items
      .map((item) => ({ item, comments: written[item.key] ?? [] }))
      .filter(({ item, comments }) => comments.length || draftCopy(store, item)?.comments?.length);
    if (!entries.length) return then();
    const controller = new AbortController();
    sending.current = controller;
    setBusy(true);
    setError('');
    try {
      await (send ? sendImageComments : saveImageComments)(store, entries, controller.signal);
      if (!controller.signal.aborted) then();
    } catch (reason) {
      if (controller.signal.aborted) return;
      setError(reason instanceof Error ? reason.message : 'Could not save the comments.');
      setBusy(false);
      if (!send) setLeaving({ then });
    }
  };
  const leave = (then: () => void) => {
    if (!busy) void finish(then);
  };

  useImperativeHandle(handle, () => ({
    leave,
    escape() {
      if (leaving) stay();
      else if (editing) {
        setEditing(null);
        returnFocus();
      } else leave(onExit);
    },
  }));

  useLayoutEffect(() => () => sending.current?.abort(), []);

  const ready = stage.width > 0;
  const focused = useRef(false);
  useLayoutEffect(() => {
    if (!ready || focused.current) return;
    focused.current = true;
    focus(targetButton.current);
  }, [ready]);

  useImageTap(content, image, openNew);

  const place = ({ x, y }: Spot) => ({ left: `${x * 100}%`, top: `${y * 100}%` });
  return (
    <div ref={layer} class="image-comments" role="group" aria-label="Image comments">
      <div
        class="image-comments-stage"
        hidden={!stage.width}
        style={{
          width: `${stage.width}px`,
          height: `${stage.height}px`,
          transform: `translate(${stage.left}px, ${stage.top}px)`,
        }}
      >
        <button
          ref={targetButton}
          type="button"
          class="image-comment-pin image-comment-target"
          style={place(spot)}
          aria-label={`Add a comment at ${Math.round(spot.x * 100)}% across, ${Math.round(spot.y * 100)}% down`}
          disabled={busy}
          onClick={() => openNew(spot, true)}
          onKeyDown={(event) => {
            const dx = Number(event.key === 'ArrowRight') - Number(event.key === 'ArrowLeft');
            const dy = Number(event.key === 'ArrowDown') - Number(event.key === 'ArrowUp');
            if (!dx && !dy) return;
            event.preventDefault();
            event.stopPropagation();
            const step = (event.shiftKey ? 0.05 : 0.01) / view.zoom;
            setTarget({ x: clamp(spot.x + dx * step), y: clamp(spot.y + dy * step) });
          }}
        />
        {own.map((comment, index) => (
          <button
            key={comment.id}
            type="button"
            class={`image-comment-pin ${editing?.id === comment.id ? 'active' : ''}`}
            style={place(comment)}
            aria-label={`Comment ${index + 1}: ${comment.text}`}
            disabled={busy}
            onClick={(event) => {
              byKeyboard.current = event.detail === 0;
              if (editing?.id !== comment.id) open({ ...comment, key: current.key });
            }}
          >
            {index + 1}
          </button>
        ))}
        {isNew && editing?.key === current.key && (
          <span class="image-comment-pin active" style={place(editing)} aria-hidden="true">
            {own.length + 1}
          </span>
        )}
      </div>
      <CommentForm
        form={form}
        textarea={textarea}
        editing={editing}
        isNew={isNew}
        pin={{
          x: stage.left + (editing?.x ?? 0) * stage.width,
          y: stage.top + (editing?.y ?? 0) * stage.height,
        }}
        onText={(text) => setEditing((open) => open && { ...open, text })}
        onSave={() => {
          commit();
          returnFocus();
        }}
        onSend={() => void finish(onDone, sendable)}
        onDelete={() => {
          commit('');
          returnFocus();
        }}
      />
      <div class="lightbox-toolbar image-comment-bar">
        <span class="image-comment-status" role="status">
          {busy
            ? 'Saving comments…'
            : leaving
              ? `Discard ${count === 1 ? 'this comment' : `these ${count} comments`}?`
              : count
                ? ''
                : 'Click on the image to add comments'}
        </span>
        {leaving ? (
          <>
            <button type="button" class="image-comment-button" onClick={stay}>
              Keep
            </button>
            <button
              type="button"
              class="image-comment-button danger"
              ref={focus}
              onClick={leaving.then}
            >
              Discard
            </button>
          </>
        ) : (
          <>
            <button
              type="button"
              class={`image-comment-button ${sendable ? '' : 'primary'}`}
              disabled={!count || busy}
              aria-busy={busy || undefined}
              onClick={() => leave(onDone)}
            >
              Add to message
            </button>
            {sendable && (
              <button
                type="button"
                class="image-comment-button primary"
                disabled={!count || busy}
                onClick={() => void finish(onDone, true)}
              >
                Send
              </button>
            )}
            <button
              type="button"
              class="lightbox-btn"
              aria-label="Stop commenting"
              disabled={busy}
              onClick={() => leave(onExit)}
            >
              <Icon class="glyph-icon" name="close" />
            </button>
          </>
        )}
        {error && (
          <p class="image-comment-error" role="alert">
            {error}
          </p>
        )}
      </div>
    </div>
  );
}
