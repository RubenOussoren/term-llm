export type Point = { x: number; y: number };
export type Size = { width: number; height: number };
export type TextLane = Point & { width: number; font: number; pad: number; leading: number };
export type TextMark = TextLane & { type: 'text'; color: string; lines: string[] };
export type Stroke = { type: 'pen'; color: string; width: number; points: Point[] };
export const SHAPES = ['arrow', 'rectangle', 'ellipse', 'line'] as const;
export type Shape = (typeof SHAPES)[number];
export type ShapeMark = {
  type: 'shape';
  shape: Shape;
  color: string;
  width: number;
  from: Point;
  to: Point;
};
export type Mark = Stroke | TextMark | ShapeMark;
export type Box = Point & { width: number; height: number };

export const LABEL_BACKGROUND = '#020405d9';

export function frameUnit({ width, height }: Size) {
  return Math.max(0.4, Math.min(width / 960, height / 480));
}

export function clamp(value: number, max: number) {
  return Math.max(0, Math.min(value, max));
}

export function paintDot(ctx: CanvasRenderingContext2D, mark: Stroke) {
  const { x, y } = mark.points[0];
  ctx.lineCap = 'round';
  ctx.lineWidth = mark.width;
  ctx.strokeStyle = ctx.fillStyle = mark.color;
  ctx.beginPath();
  ctx.arc(x, y, mark.width / 2, 0, 2 * Math.PI);
  ctx.fill();
}
export function paintSegment(
  ctx: CanvasRenderingContext2D,
  points: Point[],
  i: number,
  next: Point,
) {
  const point = points[i];
  const previous = points[i - 1] ?? point;
  const dx = next.x - point.x;
  const dy = next.y - point.y;
  const vx = point.x - previous.x;
  const vy = point.y - previous.y;
  const distance = Math.hypot(dx, dy);
  const priorDistance = Math.hypot(vx, vy);
  const tangent = priorDistance
    ? (Math.min(distance, priorDistance) *
        Math.max(0, (dx * vx + dy * vy) / (distance * priorDistance))) /
      (3 * priorDistance)
    : 0;
  ctx.beginPath();
  ctx.moveTo(point.x, point.y);
  ctx.bezierCurveTo(
    point.x + vx * tangent,
    point.y + vy * tangent,
    next.x - dx / 3,
    next.y - dy / 3,
    next.x,
    next.y,
  );
  ctx.stroke();
}

function layoutText(ctx: CanvasRenderingContext2D, mark: TextMark) {
  const { x, y, font, pad, leading, lines, width } = mark;
  const nominalHeight = 2 * pad + leading * lines.length;
  const fit = Math.min(1, ctx.canvas.height / nominalHeight);
  const h = nominalHeight * fit;
  const top = clamp(y, ctx.canvas.height - h);
  ctx.font = `600 ${font * fit}px system-ui, sans-serif`;
  ctx.textAlign = 'left';
  ctx.textBaseline = 'middle';
  ctx.direction = 'ltr';
  const inset = Math.min(pad * fit, width / 4);
  const inner = Math.min(
    width - 2 * inset,
    Math.max(...lines.map((line) => ctx.measureText(line).width)),
  );
  return { box: { x, y: top, width: inner + 2 * inset, height: h }, fit, inset, inner };
}

function paintText(ctx: CanvasRenderingContext2D, mark: TextMark) {
  const { x, pad, leading, lines, color } = mark;
  const { box, fit, inset, inner } = layoutText(ctx, mark);
  const top = box.y;
  ctx.fillStyle = LABEL_BACKGROUND;
  ctx.fillRect(x, top, box.width, box.height);
  ctx.fillStyle = color;
  lines.forEach((line, i) =>
    ctx.fillText(line, x + inset, top + fit * (pad + leading * (i + 0.5)), inner),
  );
}

export function constrain(shape: Shape, from: Point, to: Point): Point {
  const dx = to.x - from.x;
  const dy = to.y - from.y;
  if (shape === 'rectangle' || shape === 'ellipse') {
    const side = Math.max(Math.abs(dx), Math.abs(dy));
    return { x: from.x + side * (Math.sign(dx) || 1), y: from.y + side * (Math.sign(dy) || 1) };
  }
  const angle = (Math.round(Math.atan2(dy, dx) / (Math.PI / 4)) * Math.PI) / 4;
  const length = Math.hypot(dx, dy);
  return { x: from.x + length * Math.cos(angle), y: from.y + length * Math.sin(angle) };
}

function paintShape(ctx: CanvasRenderingContext2D, mark: ShapeMark) {
  const { shape, from, to, width, color } = mark;
  ctx.strokeStyle = color;
  ctx.lineWidth = width;
  ctx.lineCap = ctx.lineJoin = 'round';
  ctx.beginPath();
  if (shape === 'rectangle') {
    ctx.rect(from.x, from.y, to.x - from.x, to.y - from.y);
  } else if (shape === 'ellipse') {
    ctx.ellipse(
      (from.x + to.x) / 2,
      (from.y + to.y) / 2,
      Math.abs(to.x - from.x) / 2,
      Math.abs(to.y - from.y) / 2,
      0,
      0,
      2 * Math.PI,
    );
  } else {
    ctx.moveTo(from.x, from.y);
    ctx.lineTo(to.x, to.y);
    if (shape === 'arrow') {
      const angle = Math.atan2(to.y - from.y, to.x - from.x);
      const head = Math.min(width * 5, Math.hypot(to.x - from.x, to.y - from.y) / 2);
      for (const side of [-1, 1]) {
        const turn = angle + side * (Math.PI / 6);
        ctx.moveTo(to.x, to.y);
        ctx.lineTo(to.x - head * Math.cos(turn), to.y - head * Math.sin(turn));
      }
    }
  }
  ctx.stroke();
}

function outline(mark: Stroke | ShapeMark): Point[] {
  if (mark.type === 'pen') return mark.points;
  const { shape, from, to } = mark;
  if (shape === 'rectangle')
    return [from, { x: to.x, y: from.y }, to, { x: from.x, y: to.y }, from];
  if (shape !== 'ellipse') return [from, to];
  return Array.from({ length: 33 }, (_, i) => ({
    x: (from.x + to.x + (to.x - from.x) * Math.cos((i * Math.PI) / 16)) / 2,
    y: (from.y + to.y + (to.y - from.y) * Math.sin((i * Math.PI) / 16)) / 2,
  }));
}

function distance(point: Point, a: Point, b: Point) {
  const dx = b.x - a.x;
  const dy = b.y - a.y;
  const length = dx * dx + dy * dy;
  const at = length
    ? Math.max(0, Math.min(1, ((point.x - a.x) * dx + (point.y - a.y) * dy) / length))
    : 0;
  return Math.hypot(point.x - a.x - at * dx, point.y - a.y - at * dy);
}

export function markBox(ctx: CanvasRenderingContext2D, mark: Mark): Box {
  if (mark.type === 'text') return layoutText(ctx, mark).box;
  const points = outline(mark);
  const xs = points.map(({ x }) => x);
  const ys = points.map(({ y }) => y);
  const x = Math.min(...xs) - mark.width / 2;
  const y = Math.min(...ys) - mark.width / 2;
  return {
    x,
    y,
    width: Math.max(...xs) + mark.width / 2 - x,
    height: Math.max(...ys) + mark.width / 2 - y,
  };
}

export function touches(
  ctx: CanvasRenderingContext2D,
  mark: Mark,
  point: Point,
  slop: number,
): boolean {
  if (mark.type === 'text') {
    const { x, y, width, height } = markBox(ctx, mark);
    return point.x >= x && point.x <= x + width && point.y >= y && point.y <= y + height;
  }
  const points = outline(mark);
  const reach = mark.width / 2 + slop;
  return points.some((to, i) => distance(point, points[Math.max(0, i - 1)], to) <= reach);
}

export function moved(mark: Mark, dx: number, dy: number): Mark {
  const shift = ({ x, y }: Point) => ({ x: x + dx, y: y + dy });
  if (mark.type === 'pen') return { ...mark, points: mark.points.map(shift) };
  if (mark.type === 'shape') return { ...mark, from: shift(mark.from), to: shift(mark.to) };
  return { ...mark, ...shift(mark) };
}

export function handles(mark: Mark): Point[] {
  if (mark.type !== 'shape') return [];
  const { shape, from, to } = mark;
  return shape === 'arrow' || shape === 'line'
    ? [from, to]
    : [from, { x: to.x, y: from.y }, to, { x: from.x, y: to.y }];
}

export function reshaped(mark: Mark, handle: number, point: Point, even: boolean): Mark {
  const points = handles(mark);
  if (mark.type !== 'shape' || !points[handle]) return mark;
  const fixed = points[(handle + points.length / 2) % points.length];
  const end = even ? constrain(mark.shape, fixed, point) : point;
  return handle ? { ...mark, from: fixed, to: end } : { ...mark, from: end, to: fixed };
}

export function shapeAt(frame: Size, shape: Shape, center: Point, color: string): ShapeMark {
  const dx = frame.width / 10;
  const dy = Math.min(frame.height / 10, dx);
  return {
    type: 'shape',
    shape,
    color,
    width: 5 * frameUnit(frame),
    from: { x: center.x - dx, y: center.y - dy },
    to: { x: center.x + dx, y: center.y + dy },
  };
}

export function paintMark(ctx: CanvasRenderingContext2D, mark: Mark) {
  if (mark.type === 'text') paintText(ctx, mark);
  else if (mark.type === 'shape') paintShape(ctx, mark);
  else {
    paintDot(ctx, mark);
    for (let i = 1; i < mark.points.length; i++)
      paintSegment(ctx, mark.points, i - 1, mark.points[i]);
  }
}
