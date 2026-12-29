import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { createFrameInk, type DragTool } from './frame-ink';
import { constrain } from './frame-marks';

beforeEach(() => {
  const ctx = new Proxy({} as Record<string, unknown>, {
    get: (target, key: string) => target[key] ?? vi.fn(() => ({ width: 40 })),
  });
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockImplementation(
    (() => ctx) as unknown as typeof HTMLCanvasElement.prototype.getContext,
  );
  vi.spyOn(HTMLCanvasElement.prototype, 'getBoundingClientRect').mockReturnValue(
    new DOMRect(0, 0, 800, 400),
  );
});
afterEach(() => vi.restoreAllMocks());

const event = ([clientX, clientY]: [number, number]) =>
  ({
    clientX,
    clientY,
    pointerId: 1,
    pointerType: 'mouse',
    isPrimary: true,
    button: 0,
  }) as PointerEvent;

function setup() {
  const frame = document.createElement('canvas');
  frame.width = 800;
  frame.height = 400;
  const ink = createFrameInk(frame, frame.cloneNode() as HTMLCanvasElement);
  const drag = (tool: DragTool | 'select', from: [number, number], to: [number, number]) => {
    const index = tool === 'select' ? ink.grab(event(from)) : -1;
    if (tool !== 'select') ink.begin(event(from), tool, '#f00');
    ink.sample(event(to));
    ink.finish(event(to));
    return index;
  };
  return { ink, drag };
}

it('moves the mark under the pointer and undoes the move', () => {
  const { ink, drag } = setup();
  drag('rectangle', [100, 100], [200, 160]);
  drag('line', [300, 300], [400, 300]);
  const before = ink.outline(0)!.box;
  expect(drag('select', [150, 130], [160, 140])).toBe(-1);
  expect(drag('select', [100, 130], [150, 150])).toBe(0);
  expect(ink.outline(0)?.box).toMatchObject({
    x: before.x + 50,
    y: before.y + 20,
    width: before.width,
  });
  ink.step('undo');
  expect(ink.outline(0)?.box).toEqual(before);
});

it('erases every mark a stroke touches as one step', () => {
  const { ink, drag } = setup();
  drag('ellipse', [100, 100], [200, 160]);
  drag('arrow', [300, 100], [300, 200]);
  drag('pen', [600, 100], [600, 200]);
  drag('eraser', [100, 130], [100, 130]);
  expect(ink.count).toBe(2);
  drag('eraser', [700, 300], [700, 300]);
  expect(ink.count).toBe(2);
  ink.step('undo');
  expect(ink.count).toBe(3);
  ink.step('redo');
  expect(ink.count).toBe(2);
});

it('does not record a shape from a click or a select without movement', () => {
  const { ink, drag } = setup();
  drag('rectangle', [100, 100], [101, 101]);
  expect(ink.canUndo).toBe(false);
  drag('rectangle', [100, 100], [200, 200]);
  drag('select', [100, 150], [100, 150]);
  ink.step('undo');
  expect(ink.canUndo).toBe(false);
});

it('constrains shapes to equal sides and lines to 45 degrees', () => {
  expect(constrain('rectangle', { x: 10, y: 10 }, { x: 0, y: 50 })).toEqual({ x: -30, y: 50 });
  const { x, y } = constrain('line', { x: 0, y: 0 }, { x: 100, y: 8 });
  expect(y).toBeCloseTo(0);
  expect(x).toBeCloseTo(Math.hypot(100, 8));
});

it.each([
  ['arrow', 0, [180, 260], { from: [180, 260], to: [200, 160] }],
  ['arrow', 1, [300, 90], { from: [100, 100], to: [300, 90] }],
  ['rectangle', 1, [240, 60], { from: [100, 60], to: [240, 160] }],
] as const)('drags one end of a finished %s (handle %i)', (shape, handle, to, ends) => {
  const { ink, drag } = setup();
  drag(shape, [100, 100], [200, 160]);
  const [x, y] = [
    [100, 100],
    [200, shape === 'arrow' ? 160 : 100],
  ][handle];
  ink.grabHandle(event([x, y]), 0, handle);
  ink.finish(event([...to]));
  const points = ink.outline(0)!.handles.map((point) => [point.x, point.y]);
  expect(points).toContainEqual([...ends.from]);
  expect(points).toContainEqual([...ends.to]);
  ink.step('undo');
  expect(ink.outline(0)!.handles[0]).toEqual({ x: 100, y: 100 });
});
