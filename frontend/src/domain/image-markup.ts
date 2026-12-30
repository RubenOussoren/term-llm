export type Point = { x: number; y: number };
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

export interface ImageMarkup {
  original: Blob;
  marks: Mark[];
}
