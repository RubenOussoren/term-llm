import type { RefObject } from 'preact';
import { useLayoutEffect } from 'preact/hooks';
import { useStore } from '../../app/context';
import type { ImageComment } from '../../domain/image-comments';
import { Icon } from '../Icon';
import { popoverPosition } from './comment-geometry';
import { useDictation } from './use-dictation';

const NO_SCROLL = { preventScroll: true };

export interface Editing extends ImageComment {
  key: string;
}

interface Props {
  form: RefObject<HTMLFormElement | null>;
  textarea: RefObject<HTMLTextAreaElement | null>;
  editing: Editing | null;
  isNew: boolean;
  pin: { x: number; y: number };
  onText: (text: string) => void;
  onSave: () => void;
  onSend: () => void;
  onDelete: () => void;
}

export function CommentForm({
  form,
  textarea,
  editing,
  isNew,
  pin,
  onText,
  onSave,
  onSend,
  onDelete,
}: Props) {
  const text = editing?.text ?? '';
  const id = editing?.id;
  const dictation = useDictation(useStore(), (spoken) => {
    const field = textarea.current;
    if (!field || !editing) return;
    const { selectionStart: start, selectionEnd: end } = field;
    const space = start && !/\s/.test(field.value[start - 1]) ? ' ' : '';
    field.setRangeText(space + spoken.trim(), start, end, 'end');
    onText(field.value);
    field.focus(NO_SCROLL);
  });
  const { voice } = dictation;
  useLayoutEffect(() => () => voice.cancel(), [voice, id]);

  useLayoutEffect(() => {
    const field = textarea.current;
    if (!field) return;
    field.style.height = 'auto';
    if (field.scrollHeight) field.style.height = `${field.scrollHeight}px`;
  }, [textarea, text, id]);

  useLayoutEffect(() => {
    const box = form.current;
    const bounds = box?.parentElement;
    if (!editing || !box || !bounds) return;
    const { left, top } = popoverPosition(
      { x: bounds.clientWidth / 2 + pin.x, y: bounds.clientHeight / 2 + pin.y },
      { width: box.offsetWidth, height: box.offsetHeight },
      { width: bounds.clientWidth, height: bounds.clientHeight },
    );
    box.style.left = `${left}px`;
    box.style.top = `${top}px`;
  });

  return (
    <form
      ref={form}
      class="image-comment-form"
      hidden={!editing}
      onSubmit={(event) => {
        event.preventDefault();
        onSave();
      }}
    >
      <textarea
        ref={textarea}
        rows={1}
        maxLength={2000}
        aria-label="Comment"
        placeholder="Add a comment…"
        enterkeyhint="done"
        value={text}
        onInput={(event) => onText(event.currentTarget.value)}
        onKeyDown={(event) => {
          if (event.isComposing || event.keyCode === 229) {
            event.stopPropagation();
            return;
          }
          if (event.key === 'Enter' && !event.shiftKey) {
            event.preventDefault();
            if (event.metaKey || event.ctrlKey) onSend();
            else onSave();
          }
          if (event.key !== 'Escape' && event.key !== 'Tab') event.stopPropagation();
        }}
      />
      {editing && !isNew && (
        <button
          type="button"
          class="image-comment-action"
          aria-label="Delete comment"
          title="Delete comment"
          onClick={onDelete}
        >
          <Icon name="trash" />
        </button>
      )}
      {dictation.available && (
        <button
          type="button"
          class={`image-comment-action ${dictation.recording ? 'recording' : ''}`}
          aria-label={dictation.recording ? 'Stop dictation' : 'Dictate comment'}
          title={dictation.recording ? 'Stop dictation' : 'Dictate comment'}
          aria-busy={dictation.busy || undefined}
          disabled={dictation.busy}
          onClick={dictation.toggle}
        >
          <Icon name={dictation.recording ? 'stop' : 'microphone'} />
        </button>
      )}
      <button
        type="submit"
        class="image-comment-action image-comment-save"
        aria-label="Save comment"
        title="Save comment"
        disabled={!text.trim() && (!editing || isNew)}
      >
        <Icon name="check" />
      </button>
      {dictation.error && <p role="alert">{dictation.error}</p>}
    </form>
  );
}
