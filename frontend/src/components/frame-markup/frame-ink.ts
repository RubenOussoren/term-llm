import type { Mark, Point, Shape, ShapeMark, Stroke } from '../../domain/image-markup';
import {
  clamp,
  constrain,
  frameUnit,
  handles,
  markBox,
  moved,
  paintDot,
  paintMark,
  paintSegment,
  reshaped,
  touches,
  type Box,
  type Size,
} from './frame-marks';

export type DragTool = 'pen' | 'eraser' | Shape;
type Gesture = {
  sample: (event: PointerEvent, bounds: DOMRect) => void;
  result: () => Mark[];
};

export function framePoint(
  event: Pick<MouseEvent, 'clientX' | 'clientY'>,
  box: DOMRect,
  size: Size,
) {
  return {
    x: clamp(((event.clientX - box.left) * size.width) / box.width, size.width),
    y: clamp(((event.clientY - box.top) * size.height) / box.height, size.height),
  };
}

function copyBitmap(ctx: CanvasRenderingContext2D, source: HTMLCanvasElement) {
  ctx.save();
  // Replace even transparent pixels (e.g. in an alpha PNG or when cancelling a stroke).
  ctx.globalCompositeOperation = 'copy';
  ctx.drawImage(source, 0, 0);
  ctx.restore();
}

/** Local drawing/history state. The source is only ever read. */
export function createFrameInk(
  frame: HTMLCanvasElement,
  surface: HTMLCanvasElement,
  saved: Mark[] = [],
) {
  const committed = surface.ownerDocument.createElement('canvas');
  committed.width = frame.width;
  committed.height = frame.height;
  const brush = surface.getContext('2d');
  const cache = committed.getContext('2d');
  if (!brush || !cache) throw new Error('Could not open the drawing surface.');
  let marks = saved;
  let shown = marks;
  const past: Mark[][] = [];
  let future: Mark[][] = [];
  let active: { pointer: number; gesture: Gesture } | undefined;

  const release = () => {
    const pointer = active?.pointer;
    active = undefined;
    if (pointer !== undefined && surface.hasPointerCapture?.(pointer))
      surface.releasePointerCapture(pointer);
  };
  const cancel = () => {
    if (!active) return false;
    release();
    shown = marks;
    copyBitmap(brush, committed);
    return true;
  };
  const paint = (next: Mark[]) => {
    shown = next;
    copyBitmap(brush, frame);
    for (const mark of next) paintMark(brush, mark);
  };
  const record = (next: Mark[]) => {
    past.push(marks);
    future = [];
    marks = shown = next;
    copyBitmap(cache, surface);
  };
  const change = (next: Mark[]) => {
    cancel();
    paint(next);
    record(next);
  };

  const samples = (event: PointerEvent, bounds: DOMRect) =>
    [...(event.getCoalescedEvents?.() ?? []), event].map((e) => framePoint(e, bounds, frame));

  const drawStroke = (color: string, width: number, from: Point): Gesture => {
    const mark: Stroke = { type: 'pen', color, width, points: [from] };
    paintDot(brush, mark);
    return {
      sample(event, bounds) {
        for (const point of samples(event, bounds)) {
          const i = mark.points.length - 1;
          if (mark.points[i].x === point.x && mark.points[i].y === point.y) continue;
          paintSegment(brush, mark.points, i, point);
          mark.points.push(point);
        }
      },
      result: () => [...marks, mark],
    };
  };
  const drawShape = (
    shape: Shape,
    color: string,
    width: number,
    from: Point,
    shortest: number,
  ): Gesture => {
    let mark: ShapeMark = { type: 'shape', shape, color, width, from, to: from };
    return {
      sample(event, bounds) {
        const to = framePoint(event, bounds, frame);
        mark = { ...mark, to: event.shiftKey ? constrain(shape, from, to) : to };
        copyBitmap(brush, committed);
        paintMark(brush, mark);
      },
      result: () =>
        Math.hypot(mark.to.x - from.x, mark.to.y - from.y) < shortest ? marks : [...marks, mark],
    };
  };
  const erase = (reach: number): Gesture => ({
    sample(event, bounds) {
      const points = samples(event, bounds);
      const kept = shown.filter(
        (mark) => !points.some((point) => touches(brush, mark, point, reach)),
      );
      if (kept.length !== shown.length) paint(kept);
    },
    result: () => shown,
  });
  const edit = (index: number, change: (mark: Mark) => Mark) =>
    marks.map((mark, i) => (i === index ? change(mark) : mark));
  const adjust = (
    index: number,
    from: Point,
    change: (mark: Mark, to: Point, even: boolean) => Mark,
  ): Gesture => ({
    sample(event, bounds) {
      const to = framePoint(event, bounds, frame);
      const still = to.x === from.x && to.y === from.y;
      paint(still ? marks : edit(index, (mark) => change(mark, to, event.shiftKey)));
    },
    result: () => shown,
  });

  const sample = (event: PointerEvent) => {
    if (active?.pointer !== event.pointerId) return;
    const bounds = surface.getBoundingClientRect();
    if (bounds.width && bounds.height) active.gesture.sample(event, bounds);
  };
  const reachOf = (event: PointerEvent, scale: number) =>
    (event.pointerType === 'touch' ? 14 : 7) * scale;
  const start = (event: PointerEvent, create: (point: Point, scale: number) => Gesture) => {
    if (active || !event.isPrimary || event.button !== 0) return;
    const bounds = surface.getBoundingClientRect();
    if (!bounds.width || !bounds.height) return;
    const gesture = create(framePoint(event, bounds, frame), frame.width / bounds.width);
    surface.setPointerCapture?.(event.pointerId);
    active = { pointer: event.pointerId, gesture };
  };
  const hit = (event: PointerEvent) => {
    const bounds = surface.getBoundingClientRect();
    if (!bounds.width || !bounds.height) return -1;
    const point = framePoint(event, bounds, frame);
    const reach = reachOf(event, frame.width / bounds.width);
    let index = marks.length - 1;
    while (index >= 0 && !touches(brush, marks[index], point, reach)) index--;
    return index;
  };
  paint(marks);
  copyBitmap(cache, surface);

  return {
    hit,
    get canUndo() {
      return past.length > 0;
    },
    get canRedo() {
      return future.length > 0;
    },
    get drawing() {
      return active !== undefined;
    },
    get marks() {
      return marks;
    },
    get count() {
      return marks.length;
    },
    outline(index: number): { box: Box; handles: Point[] } | undefined {
      const mark = shown[index];
      return mark && { box: markBox(brush, mark), handles: handles(mark) };
    },
    grab(event: PointerEvent): number {
      const index = hit(event);
      if (index >= 0)
        start(event, (point) =>
          adjust(index, point, (mark, to) => moved(mark, to.x - point.x, to.y - point.y)),
        );
      return index;
    },
    grabHandle(event: PointerEvent, index: number, handle: number) {
      const at = marks[index] && handles(marks[index])[handle];
      if (!at) return;
      start(event, (grabbed) =>
        adjust(index, grabbed, (mark, to, even) =>
          reshaped(mark, handle, { x: at.x + to.x - grabbed.x, y: at.y + to.y - grabbed.y }, even),
        ),
      );
    },
    begin(event: PointerEvent, tool: DragTool, color: string) {
      start(event, (point, scale) => {
        if (tool === 'eraser') return erase(reachOf(event, scale));
        const width = Math.max(
          3 * frameUnit(frame),
          (event.pointerType === 'touch' ? 1.75 : 1.25) * scale,
        );
        return tool === 'pen'
          ? drawStroke(color, width, point)
          : drawShape(tool, color, width * 1.6, point, 4 * scale);
      });
      if (tool === 'eraser') sample(event);
    },
    sample,
    finish(event: PointerEvent) {
      if (active?.pointer !== event.pointerId) return false;
      sample(event);
      const next = active.gesture.result();
      if (next === marks) {
        cancel();
        return false;
      }
      release();
      record(next);
      return true;
    },
    cancelPointer(pointer: number) {
      if (active?.pointer === pointer) cancel();
    },
    cancel,
    add(mark: Mark) {
      change([...marks, mark]);
    },
    move(index: number, dx: number, dy: number) {
      change(edit(index, (mark) => moved(mark, dx, dy)));
    },
    moveHandle(index: number, handle: number, dx: number, dy: number) {
      change(
        edit(index, (mark) => {
          const { x, y } = handles(mark)[handle];
          return reshaped(mark, handle, { x: x + dx, y: y + dy }, false);
        }),
      );
    },
    remove(index: number) {
      change(marks.filter((_, i) => i !== index));
    },
    step(direction: 'undo' | 'redo') {
      cancel();
      const from = direction === 'undo' ? past : future;
      const to = direction === 'undo' ? future : past;
      const next = from.pop();
      if (!next) return;
      to.push(marks);
      marks = next;
      paint(marks);
      copyBitmap(cache, surface);
    },
    snapshot() {
      const result = surface.ownerDocument.createElement('canvas');
      result.width = frame.width;
      result.height = frame.height;
      const target = result.getContext('2d');
      if (!target) throw new Error('Could not flatten this frame.');
      copyBitmap(target, committed);
      return result;
    },
    dispose() {
      release();
      committed.width = committed.height = 1;
    },
  };
}
