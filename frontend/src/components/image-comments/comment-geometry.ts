import type { View } from '../lightbox-geometry';

interface Size {
  width: number;
  height: number;
}

const EDGE = 8;
const PIN = 28;
const TOP_BAR = 60;
const BOTTOM_BARS = 72;

export function stageRect(size: Size, { zoom, pan }: View) {
  const width = size.width * zoom;
  const height = size.height * zoom;
  return { width, height, left: pan.x - width / 2, top: pan.y - height / 2 };
}

export function popoverPosition(pin: { x: number; y: number }, box: Size, bounds: Size) {
  const within = (value: number, max: number, min = EDGE) => Math.max(min, Math.min(value, max));
  const lowest = bounds.height - BOTTOM_BARS - box.height;
  const beside = within(pin.y - (PIN + box.height) / 2, lowest, TOP_BAR + EDGE);
  const right = pin.x + PIN + EDGE;
  if (right + box.width + EDGE <= bounds.width) return { left: right, top: beside };
  const left = pin.x - EDGE - box.width;
  if (left >= EDGE) return { left, top: beside };
  const below = Math.max(pin.y + EDGE, TOP_BAR + EDGE);
  return {
    left: within(pin.x + PIN / 2 - box.width / 2, bounds.width - box.width - EDGE),
    top: below <= lowest ? below : within(pin.y - PIN - EDGE - box.height, lowest, TOP_BAR + EDGE),
  };
}
