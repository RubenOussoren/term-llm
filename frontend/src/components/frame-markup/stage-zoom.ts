import type { RefObject } from 'preact';
import { useLayoutEffect, useRef, useState } from 'preact/hooks';

const MAX_ZOOM = 8;

export function useStageZoom(stage: RefObject<HTMLElement | null>) {
  const [zoom, setZoom] = useState(1);
  const anchor = useRef<{ x: number; y: number; across: number; down: number } | null>(null);
  const panning = useRef<{ pointer: number; x: number; y: number } | null>(null);

  useLayoutEffect(() => {
    const at = anchor.current;
    const bitmap = stage.current?.firstElementChild?.getBoundingClientRect();
    anchor.current = null;
    if (at && bitmap)
      stage.current?.scrollBy(
        bitmap.left + at.across * bitmap.width - at.x,
        bitmap.top + at.down * bitmap.height - at.y,
      );
  }, [stage, zoom]);

  const zoomAt = (factor: number, x: number, y: number) => {
    const bitmap = stage.current?.firstElementChild?.getBoundingClientRect();
    const next = Math.max(1, Math.min(MAX_ZOOM, zoom * factor));
    if (!bitmap?.width || !bitmap.height || next === zoom) return;
    anchor.current = {
      x,
      y,
      across: (x - bitmap.left) / bitmap.width,
      down: (y - bitmap.top) / bitmap.height,
    };
    setZoom(next);
  };

  return {
    zoom,
    canZoomIn: zoom < MAX_ZOOM,
    canZoomOut: zoom > 1,
    zoomBy(factor: number) {
      const view = stage.current?.getBoundingClientRect();
      if (view) zoomAt(factor, view.left + view.width / 2, view.top + view.height / 2);
    },
    wheel(event: WheelEvent) {
      if (!stage.current?.contains(event.target as Node)) return;
      event.preventDefault();
      zoomAt(2 ** (-event.deltaY / 150), event.clientX, event.clientY);
    },
    startPan(event: PointerEvent) {
      if (!event.isPrimary || event.button !== 0) return;
      panning.current = { pointer: event.pointerId, x: event.clientX, y: event.clientY };
      (event.target as Element).setPointerCapture?.(event.pointerId);
    },
    pan(event: PointerEvent) {
      const from = panning.current;
      if (from?.pointer !== event.pointerId) return false;
      stage.current?.scrollBy(from.x - event.clientX, from.y - event.clientY);
      panning.current = { ...from, x: event.clientX, y: event.clientY };
      return true;
    },
    endPan() {
      panning.current = null;
    },
  };
}

export type StageZoom = ReturnType<typeof useStageZoom>;
