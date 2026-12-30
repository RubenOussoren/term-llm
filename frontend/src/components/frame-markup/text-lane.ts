import type { RefObject } from 'preact';
import { useLayoutEffect, useRef, useState } from 'preact/hooks';
import type { Point, TextLane, TextMark } from '../../domain/image-markup';
import { clamp, frameUnit, type Size } from './frame-marks';

export function placeTextLane(size: Size, anchor: Point, scale: number): TextLane {
  const font = Math.max(24 * frameUnit(size), 16 / scale);
  const leading = font * 1.24;
  const pad = font * 0.3;
  const width = Math.min(
    size.width,
    Math.max(font * 7.5, Math.min(font * 14, size.width - anchor.x)),
  );
  return {
    x: clamp(anchor.x, size.width - width),
    y: clamp(anchor.y - pad - leading / 2, size.height - 2 * leading - 2 * pad),
    width,
    font,
    pad,
    leading,
  };
}

// The mirror and the textarea share a native line box. Ask the browser where the
// lines broke instead of reimplementing word breaking in the canvas renderer.
function readLines(mirror: HTMLElement, value: string, lineHeight: number) {
  const lines = [''];
  const node = mirror.firstChild;
  if (!node) return lines;
  const range = mirror.ownerDocument.createRange();
  let row: number | null = null;
  let offset = 0;
  for (const char of value.trimEnd()) {
    range.setStart(node, offset);
    offset += char.length;
    range.setEnd(node, offset);
    if (char === '\n') {
      lines.push('');
      row = null;
      continue;
    }
    // Fallback glyphs can have a somewhat different box on the same baseline.
    const top = range.getBoundingClientRect?.().top ?? 0;
    if (row !== null && Math.abs(top - row) > lineHeight / 2) lines.push('');
    lines[lines.length - 1] += char;
    row = top;
  }
  return lines;
}

export function useTextLane(frame: Size, canvas: RefObject<HTMLCanvasElement | null>) {
  const entry = useRef<HTMLDivElement>(null);
  const textarea = useRef<HTMLTextAreaElement>(null);
  const mirror = useRef<HTMLSpanElement>(null);
  const lane = useRef<TextLane | null>(null);
  const composing = useRef(false);
  const [active, setActive] = useState(false);

  const syncMirror = () => {
    if (mirror.current && textarea.current)
      mirror.current.textContent = textarea.current.value + '\u200b';
  };

  useLayoutEffect(() => {
    const surface = canvas.current;
    const overlay = entry.current;
    if (!surface || !overlay || typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(([size]) => {
      if (size.contentRect.width > 0) {
        overlay.style.setProperty(
          '--markup-text-scale',
          String(size.contentRect.width / frame.width),
        );
      }
    });
    observer.observe(surface);
    return () => observer.disconnect();
  }, [canvas, frame]);

  const reset = () => {
    lane.current = null;
    composing.current = false;
    if (textarea.current) textarea.current.value = '';
    if (mirror.current) mirror.current.textContent = '';
    if (entry.current) entry.current.hidden = true;
    setActive(false);
  };

  return {
    active,
    entry,
    textarea,
    mirror,
    composing,
    syncMirror,
    reset,
    hasText: () => !!textarea.current?.value.trim(),
    start(anchor: Point, displayWidth: number) {
      if (!entry.current || !textarea.current || displayWidth <= 0) return;
      const scale = displayWidth / frame.width;
      const next = placeTextLane(frame, anchor, scale);
      lane.current = next;
      const overlay = entry.current;
      overlay.style.setProperty('--markup-text-scale', String(scale));
      overlay.style.setProperty('--markup-label-font', `${next.font}px`);
      overlay.style.setProperty('--markup-label-leading', `${next.leading}px`);
      overlay.style.setProperty('--markup-label-pad', `${next.pad}px`);
      overlay.style.left = `${(100 * next.x) / frame.width}%`;
      overlay.style.top = `${(100 * next.y) / frame.height}%`;
      overlay.style.width = `${(100 * next.width) / frame.width}%`;
      overlay.style.maxHeight = `${100 - (100 * next.y) / frame.height}%`;
      syncMirror();
      // Keep focus in the initiating tap/keypress so touch browsers can open
      // their software keyboard. Preact's render owns the subsequent UI state.
      overlay.hidden = false;
      setActive(true);
      textarea.current.focus({ preventScroll: true });
    },
    take(color: string): TextMark | undefined {
      const current = lane.current;
      const value = textarea.current?.value;
      let mark: TextMark | undefined;
      if (current && value?.trim() && mirror.current && canvas.current) {
        syncMirror();
        const scale = canvas.current.getBoundingClientRect().width / frame.width;
        mark = {
          ...current,
          type: 'text',
          color,
          lines: readLines(mirror.current, value, current.leading * scale),
        };
      }
      reset();
      return mark;
    },
  };
}
