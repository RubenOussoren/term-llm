import { expect, it } from 'vitest';
import { popoverPosition, stageRect } from './comment-geometry';

it('places the stage over a zoomed and panned image', () => {
  expect(stageRect({ width: 400, height: 200 }, { zoom: 2, pan: { x: 30, y: -10 } })).toEqual({
    width: 800,
    height: 400,
    left: -370,
    top: -210,
  });
});

it.each([
  ['wide', 1000, 100, 'right'],
  ['wide at the right edge', 1000, 980, 'left'],
  ['phone', 390, 200, 'below'],
])('keeps the comment box clear of its pin and on screen: %s', (_, width, x, side) => {
  const box = { width: 300, height: 50 };
  const pin = { x, y: 300 };
  const { left, top } = popoverPosition(pin, box, { width, height: 800 });
  expect(left).toBeGreaterThanOrEqual(0);
  expect(left + box.width).toBeLessThanOrEqual(width);
  if (side === 'right') expect(left).toBeGreaterThan(pin.x);
  if (side === 'left') expect(left + box.width).toBeLessThan(pin.x);
  if (side === 'below') expect(top).toBeGreaterThan(pin.y);
});

it.each([0, 800])('stays between the bars for a pin at y=%i', (y) => {
  const { top } = popoverPosition(
    { x: 200, y },
    { width: 300, height: 50 },
    { width: 390, height: 800 },
  );
  expect(top).toBeGreaterThanOrEqual(56);
  expect(top + 50).toBeLessThanOrEqual(800 - 72);
});
