import type { JSX, Ref } from 'preact';
import { useId, useImperativeHandle, useLayoutEffect, useRef, useState } from 'preact/hooks';
import { createFrameInk, framePoint } from './frame-ink';
import type { Mark, Point, Shape } from '../../domain/image-markup';
import { clamp, LABEL_BACKGROUND, shapeAt } from './frame-marks';
import { INKS, MarkupToolbar, ToolButton, type Menu, type Tool } from './MarkupToolbar';
import { useStageZoom } from './stage-zoom';
import { useTextLane } from './text-lane';
import './frame-markup.css';

const NO_SCROLL = { preventScroll: true };

type FrameInk = ReturnType<typeof createFrameInk>;
type Selection = { index: number } & NonNullable<ReturnType<FrameInk['outline']>>;

export type EditState = () => 'clean' | 'dirty' | 'saving';

/** In-place editor for one immutable capture. onSave may read its output until it settles. */
export function FrameMarkup({
  frame,
  marks,
  name,
  onSave,
  onClose,
  focusOnOpen = true,
  stateRef,
}: {
  frame: HTMLCanvasElement;
  marks?: Mark[];
  focusOnOpen?: boolean;
  stateRef?: Ref<EditState>;
  name: string;
  onSave: (canvas: HTMLCanvasElement, marks: Mark[]) => Promise<void>;
  onClose: () => void;
}): JSX.Element {
  const nameId = useId();
  const discardId = useId();
  const root = useRef<HTMLElement>(null);
  const canvas = useRef<HTMLCanvasElement>(null);
  const undoButton = useRef<HTMLButtonElement>(null);
  const redoButton = useRef<HTMLButtonElement>(null);
  const stage = useRef<HTMLDivElement>(null);
  const discard = useRef<HTMLDialogElement>(null);
  const previousFocus = useRef<HTMLElement | null>(null);
  const ink = useRef<FrameInk | null>(null);
  const saveLock = useRef(false);
  const [mode, setMode] = useState<Tool>('pen');
  const [shape, setShape] = useState<Shape>('arrow');
  const [selection, setSelection] = useState<Selection | null>(null);
  const [inkIndex, setInkIndex] = useState(0);
  const [menu, setMenu] = useState<Menu | null>(null);
  const [confirm, setConfirm] = useState(false);
  const [saving, setSaving] = useState(false);
  const [unavailable, setUnavailable] = useState(false);
  const [error, setError] = useState('');
  const [history, setHistory] = useState({ undo: false, redo: false });
  const [anchor, setAnchor] = useState<Point | null>(null);
  const target = anchor ?? { x: frame.width / 2, y: frame.height / 2 };
  const { color } = INKS[inkIndex];
  const label = useTextLane(frame, canvas);
  const view = useStageZoom(stage);
  const dirty = () =>
    ink.current?.drawing || ink.current?.canUndo || ink.current?.canRedo || label.hasText();
  // Read at the switch decision itself: pointer capture and textarea input can
  // change without rendering, and a save locks before the first await.
  useImperativeHandle(
    stateRef ?? null,
    () => () => (saveLock.current ? 'saving' : dirty() ? 'dirty' : 'clean'),
  );
  const idle = !saving && !confirm && !unavailable;

  useLayoutEffect(() => {
    const surface = canvas.current;
    if (!surface) return;
    try {
      const controller = createFrameInk(frame, surface, marks);
      ink.current = controller;
      if (focusOnOpen) surface.focus(NO_SCROLL);
      return () => {
        ink.current = null;
        controller.dispose();
      };
    } catch {
      setUnavailable(true);
      setError('Could not open the drawing surface.');
      if (focusOnOpen) root.current?.focus(NO_SCROLL);
    }
  }, [frame, marks, focusOnOpen]);

  useLayoutEffect(() => {
    if (confirm) discard.current?.showModal();
    else if (previousFocus.current) {
      const previous = previousFocus.current;
      previousFocus.current = null;
      (previous.isConnected ? previous : canvas.current)?.focus(NO_SCROLL);
    }
  }, [confirm]);

  const focusFrame = () => canvas.current?.focus(NO_SCROLL);
  const updateHistory = () => {
    const undo = !!ink.current?.canUndo;
    const redo = !!ink.current?.canRedo;
    const active = document.activeElement;
    if ((!undo && active === undoButton.current) || (!redo && active === redoButton.current))
      focusFrame();
    setHistory({ undo, redo });
  };
  const select = (index: number) => {
    const outline = ink.current?.outline(index);
    setSelection(outline ? { index, ...outline } : null);
  };
  const commitLabel = () => {
    const mark = label.take(color);
    if (mark && ink.current) {
      ink.current.add(mark);
      updateHistory();
    }
  };
  const openLabel = (point: Point, width: number) => {
    commitLabel();
    setAnchor(point);
    label.start(point, width);
  };
  const setTool = (next: Tool) => {
    if (!idle || saveLock.current) return;
    ink.current?.cancel();
    if (next !== 'text' && label.active) commitLabel();
    setMode(next);
    setSelection(null);
    if (next !== 'pen' && !label.active) focusFrame();
  };
  const step = (direction: 'undo' | 'redo') => {
    if (!idle || saveLock.current) return;
    setSelection(null);
    ink.current?.step(direction);
    updateHistory();
  };
  const requestClose = () => {
    if (saveLock.current || confirm) return;
    if (dirty()) {
      const active = root.current?.ownerDocument.activeElement;
      previousFocus.current =
        active instanceof HTMLElement && root.current?.contains(active) ? active : canvas.current;
      setMenu(null);
      setConfirm(true);
    } else onClose();
  };
  const closeMenu = () => {
    root.current?.querySelector<HTMLElement>('[aria-expanded="true"]')?.focus(NO_SCROLL);
    setMenu(null);
  };
  const removeSelected = () => {
    if (!selection) return;
    ink.current?.remove(selection.index);
    setSelection(null);
    updateHistory();
    focusFrame();
  };
  const save = async () => {
    const controller = ink.current;
    if (!idle || !controller || saveLock.current || controller.drawing) return;
    saveLock.current = true;
    setMenu(null);
    setSaving(true);
    setError('');
    let output: HTMLCanvasElement | undefined;
    try {
      if (label.active) commitLabel();
      output = controller.snapshot();
      await onSave(output, controller.marks);
      // Acceptance closes the editor in the host. Keep the lock until then.
    } catch (reason) {
      if (ink.current !== controller) return;
      setError(
        `${reason instanceof Error && reason.message ? reason.message : 'Could not add this frame to the draft.'} Your marks are still here.`,
      );
      saveLock.current = false;
      setSaving(false);
    } finally {
      if (output) output.width = output.height = 0;
    }
  };

  const selectKey = (key: string, by: Point | null) => {
    const controller = ink.current;
    if (!controller) return false;
    const { count } = controller;
    if (key === 'Enter' && count) select(((selection?.index ?? count) + count - 1) % count);
    else if (by && selection) {
      controller.move(selection.index, by.x, by.y);
      select(selection.index);
      updateHistory();
    } else return by !== null;
    return true;
  };
  const placeKey = (key: string, by: Point | null) => {
    if (by) {
      setAnchor((point) => {
        const { x, y } = point ?? target;
        return { x: clamp(x + by.x, frame.width), y: clamp(y + by.y, frame.height) };
      });
    } else if (key !== 'Enter') return false;
    else if (mode === 'text') openLabel(target, canvas.current!.getBoundingClientRect().width);
    else {
      ink.current?.add(shapeAt(frame, shape, target, color));
      select((ink.current?.count ?? 0) - 1);
      updateHistory();
    }
    return true;
  };
  const arrowKey = ({ key, shiftKey }: KeyboardEvent): Point | null => {
    const fraction = shiftKey ? 0.05 : 0.01;
    const x = Number(key === 'ArrowRight') - Number(key === 'ArrowLeft');
    const y = Number(key === 'ArrowDown') - Number(key === 'ArrowUp');
    return x || y ? { x: x * fraction * frame.width, y: y * fraction * frame.height } : null;
  };
  const canvasKey = (event: KeyboardEvent) => {
    const by = arrowKey(event);
    if (mode === 'select') return selectKey(event.key, by);
    return (mode === 'text' || mode === 'shape') && placeKey(event.key, by);
  };
  const handleKey = (event: KeyboardEvent, handle: number) => {
    const by = arrowKey(event);
    if (!by || !selection || !idle) return;
    event.preventDefault();
    event.stopPropagation();
    ink.current?.moveHandle(selection.index, handle, by.x, by.y);
    select(selection.index);
    updateHistory();
  };
  const keyboard = (event: KeyboardEvent) => {
    if (event.isComposing || label.composing.current || event.keyCode === 229) {
      if (event.key === 'Escape') event.stopPropagation();
      return;
    }
    const inLabel = event.target === label.textarea.current;
    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      if (saveLock.current) return;
      if (confirm) setConfirm(false);
      else if (menu) closeMenu();
      else if (label.active) {
        label.reset();
        focusFrame();
      } else if (ink.current?.cancel()) select(selection?.index ?? -1);
      else if (selection) setSelection(null);
      else requestClose();
      return;
    }
    if (!idle || saveLock.current) return;
    if (inLabel) {
      if (event.key === 'Enter' && !event.shiftKey) {
        event.preventDefault();
        commitLabel();
        focusFrame();
      }
      // Let the owning dialog keep its Tab focus trap while the input is open.
      if (event.key !== 'Tab') event.stopPropagation();
      return;
    }
    if ((event.ctrlKey || event.metaKey) && !event.altKey) {
      const key = event.key.toLowerCase();
      if (key === 'z' || key === 'y') {
        event.preventDefault();
        event.stopPropagation();
        step(key === 'y' || event.shiftKey ? 'redo' : 'undo');
        return;
      }
    }
    if (selection && (event.key === 'Delete' || event.key === 'Backspace')) {
      event.preventDefault();
      event.stopPropagation();
      removeSelected();
      return;
    }
    if (event.target === canvas.current && canvasKey(event)) {
      event.preventDefault();
      event.stopPropagation();
    }
  };

  const place = ({ x, y }: Point) => ({
    left: `${(x * 100) / frame.width}%`,
    top: `${(y * 100) / frame.height}%`,
  });
  return (
    <section
      ref={root}
      class="frame-markup"
      aria-label="Mark up frame"
      aria-describedby={nameId}
      tabIndex={-1}
      style={{
        '--markup-frame-width': `${frame.width}px`,
        '--markup-frame-ratio': frame.width / frame.height,
        '--markup-ink': color,
        '--markup-zoom': view.zoom,
      }}
      onKeyDown={keyboard}
      onPointerDown={(event) => {
        event.stopPropagation();
        if (!(event.target as Element).closest('.frame-markup-popup')) setMenu(null);
      }}
      onPointerMove={(event) => event.stopPropagation()}
      onPointerUp={(event) => event.stopPropagation()}
      onDblClick={(event) => event.stopPropagation()}
      onWheel={(event) => {
        event.stopPropagation();
        if (idle && (event.ctrlKey || event.metaKey)) view.wheel(event);
      }}
    >
      <div class="frame-markup-body" inert={confirm || undefined}>
        <span id={nameId} class="frame-markup-name" title={name}>
          {name}
        </span>
        <div ref={stage} class="frame-markup-stage">
          <div class="frame-markup-bitmap">
            <canvas
              ref={canvas}
              class="frame-markup-canvas"
              data-tool={mode}
              data-markup-focus={!confirm && !unavailable ? '' : undefined}
              width={frame.width}
              height={frame.height}
              tabIndex={idle ? 0 : -1}
              aria-label="Frozen frame"
              onPointerDown={(event) => {
                if (!idle || saveLock.current) return;
                if (mode === 'select') {
                  const index = ink.current?.grab(event) ?? -1;
                  select(index);
                  if (index < 0) view.startPan(event);
                } else if (mode !== 'text') {
                  setSelection(null);
                  ink.current?.begin(event, mode === 'shape' ? shape : mode, color);
                } else if (event.isPrimary && event.button === 0) {
                  // Do not wait for a compatibility click: touch browsers can suppress it
                  // after a drag. Preserve the textarea's focus instead of focusing canvas.
                  event.preventDefault();
                  const box = event.currentTarget.getBoundingClientRect();
                  if (box.width && box.height) openLabel(framePoint(event, box, frame), box.width);
                }
              }}
              onPointerMove={(event) => {
                if (view.pan(event)) return;
                ink.current?.sample(event);
                if (selection && ink.current?.drawing) select(selection.index);
              }}
              onPointerUp={(event) => {
                view.endPan();
                const editor = ink.current;
                if (!editor?.drawing) return;
                const changed = editor.finish(event);
                if (changed) updateHistory();
                if (mode === 'shape' && !selection)
                  select(changed ? editor.count - 1 : editor.hit(event));
              }}
              onPointerCancel={(event) => {
                view.endPan();
                ink.current?.cancelPointer(event.pointerId);
                if (selection) select(selection.index);
              }}
              onLostPointerCapture={(event) => {
                view.endPan();
                ink.current?.cancelPointer(event.pointerId);
                if (selection) select(selection.index);
              }}
            />
            {(mode === 'text' || mode === 'shape') && !label.active && (
              <span class="frame-markup-target" aria-hidden="true" style={place(target)} />
            )}
            {selection && !selection.handles.length && (
              <span
                class="frame-markup-selection"
                aria-hidden="true"
                style={{
                  ...place(selection.box),
                  width: `${(selection.box.width * 100) / frame.width}%`,
                  height: `${(selection.box.height * 100) / frame.height}%`,
                }}
              />
            )}
            {selection?.handles.map((point, handle) => (
              <button
                key={handle}
                type="button"
                class="frame-markup-handle"
                aria-label={
                  selection.handles.length > 2
                    ? `Move corner ${handle + 1}`
                    : handle
                      ? 'Move end'
                      : 'Move start'
                }
                style={place(point)}
                disabled={!idle}
                onPointerDown={(event) => {
                  if (!saveLock.current) ink.current?.grabHandle(event, selection.index, handle);
                }}
                onKeyDown={(event) => handleKey(event, handle)}
              />
            ))}
            <div
              ref={label.entry}
              class="frame-markup-label"
              style={{ background: LABEL_BACKGROUND }}
              hidden={!label.active}
            >
              <span ref={label.mirror} class="frame-markup-mirror" aria-hidden="true" />
              <textarea
                ref={label.textarea}
                aria-label="Frame label"
                rows={1}
                maxLength={90}
                autoComplete="off"
                enterkeyhint="done"
                onInput={label.syncMirror}
                onCompositionStart={() => {
                  label.composing.current = true;
                }}
                onCompositionEnd={() => {
                  label.composing.current = false;
                  label.syncMirror();
                }}
              />
            </div>
          </div>
        </div>
        <MarkupToolbar
          tool={mode}
          shape={shape}
          inkIndex={inkIndex}
          menu={menu}
          disabled={!idle}
          onTool={setTool}
          onMenu={setMenu}
          onShape={(choice) => {
            setShape(choice);
            setMenu(null);
            focusFrame();
          }}
          onInk={(index) => {
            setInkIndex(index);
            closeMenu();
          }}
        >
          <span class="frame-markup-divider" />
          <ToolButton
            ref={undoButton}
            label="Undo"
            icon="undo"
            aria-keyshortcuts="Control+Z Meta+Z"
            disabled={!idle || !history.undo}
            onClick={() => step('undo')}
          />
          <ToolButton
            ref={redoButton}
            label="Redo"
            icon="redo"
            aria-keyshortcuts="Control+Shift+Z Meta+Shift+Z Control+Y"
            disabled={!idle || !history.redo}
            onClick={() => step('redo')}
          />
          <button
            type="button"
            class="frame-markup-save"
            disabled={unavailable}
            aria-disabled={saving || undefined}
            onClick={() => void save()}
          >
            Save
          </button>
          <ToolButton
            data-markup-focus={unavailable && !confirm ? '' : undefined}
            label="Close editor"
            icon="close"
            title="Close"
            aria-disabled={saving || undefined}
            onClick={requestClose}
          />
        </MarkupToolbar>
        <div class="frame-markup-zoom" role="group" aria-label="Zoom">
          <ToolButton
            label="Zoom out"
            icon="minus"
            disabled={!idle || !view.canZoomOut}
            onClick={() => view.zoomBy(1 / 1.5)}
          />
          <span aria-live="polite">{Math.round(view.zoom * 100)}%</span>
          <ToolButton
            label="Zoom in"
            icon="add"
            disabled={!idle || !view.canZoomIn}
            onClick={() => view.zoomBy(1.5)}
          />
        </div>
      </div>
      {saving && (
        <span class="visually-hidden" role="status">
          Adding frame to draft…
        </span>
      )}
      {error && (
        <p class="frame-markup-error" role="alert">
          {error}
        </p>
      )}
      {confirm && (
        <dialog ref={discard} aria-labelledby={discardId} onCancel={() => setConfirm(false)}>
          <strong id={discardId}>Discard your marks?</strong>
          <button type="button" data-markup-focus="" onClick={() => setConfirm(false)}>
            Keep editing
          </button>
          <button type="button" class="frame-markup-discard" onClick={onClose}>
            Discard
          </button>
        </dialog>
      )}
    </section>
  );
}
