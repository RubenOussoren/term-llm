import type { RefObject } from 'preact';
import { useLayoutEffect, useRef, useState } from 'preact/hooks';
import type { ImageComment } from '../../domain/image-comments';

const TAP_SLOP = 6;

export type Spot = Pick<ImageComment, 'x' | 'y'>;
export const clamp = (value: number) => Math.max(0, Math.min(1, value));

export function useImageSize(image: RefObject<HTMLImageElement | null>, key: string) {
  const [size, setSize] = useState({ width: 0, height: 0 });
  useLayoutEffect(() => {
    const element = image.current;
    const measure = () => {
      const width = element?.offsetWidth ?? 0;
      const height = element?.offsetHeight ?? 0;
      setSize((previous) =>
        previous.width === width && previous.height === height ? previous : { width, height },
      );
    };
    measure();
    if (!element) return;
    element.addEventListener('load', measure);
    const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(measure);
    observer?.observe(element);
    return () => {
      element.removeEventListener('load', measure);
      observer?.disconnect();
    };
  }, [image, key]);
  return size;
}

export function useImageTap(
  surface: RefObject<HTMLElement | null>,
  image: RefObject<HTMLImageElement | null>,
  onTap: (at: Spot) => void,
) {
  const tap = useRef(onTap);
  tap.current = onTap;
  useLayoutEffect(() => {
    const element = surface.current;
    if (!element) return;
    const listeners = new AbortController();
    const listen = <Type extends keyof HTMLElementEventMap>(
      type: Type,
      listener: (event: HTMLElementEventMap[Type]) => void,
    ) => element.addEventListener(type, listener, { signal: listeners.signal });
    const down = new Set<number>();
    let start: { x: number; y: number } | null = null;
    listen('pointerdown', (event) => {
      down.add(event.pointerId);
      start =
        down.size === 1 && event.button === 0 && event.target === image.current
          ? { x: event.clientX, y: event.clientY }
          : null;
      event.preventDefault();
    });
    listen('pointermove', ({ clientX, clientY }) => {
      if (start && Math.hypot(clientX - start.x, clientY - start.y) > TAP_SLOP) start = null;
    });
    listen('pointerup', (event) => down.delete(event.pointerId));
    listen('pointercancel', (event) => down.delete(event.pointerId));
    listen('mousedown', (event) => event.preventDefault());
    listen('click', () => {
      const at = start;
      const box = image.current?.getBoundingClientRect();
      start = null;
      if (at && box?.width && box.height)
        tap.current({
          x: clamp((at.x - box.left) / box.width),
          y: clamp((at.y - box.top) / box.height),
        });
    });
    return () => listeners.abort();
  }, [surface, image]);
}
