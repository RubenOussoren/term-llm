// PNG export is needed only when the user chooses Add to draft.
import {
  awaitCapture,
  drawFrame,
  maxPngBytes,
  releaseCanvas,
  scaledSize,
  withinFrameLimits,
} from './capture-support';

export function encodePng(canvas: HTMLCanvasElement, signal: AbortSignal): Promise<Blob> {
  return awaitCapture(
    new Promise<Blob>((resolve, reject) => {
      canvas.toBlob((blob) => {
        if (blob?.size && blob.type === 'image/png') resolve(blob);
        else reject(new Error('PNG encoding failed.'));
      }, 'image/png');
    }),
    signal,
    'PNG encoding did not finish in time.',
  );
}

export async function exportFrame(
  canvas: HTMLCanvasElement,
  name: string,
  maxBytes: number,
  signal: AbortSignal,
): Promise<File> {
  signal.throwIfAborted();
  if (!Number.isSafeInteger(maxBytes) || maxBytes <= 0)
    throw new Error('No bytes are available for this attachment.');
  const budget = Math.min(maxBytes, maxPngBytes);
  const { width, height } = canvas;
  if (!withinFrameLimits(width, height))
    throw new Error('The marked frame exceeds the pixel limits.');
  let output = canvas;
  try {
    for (let attempt = 0; attempt < 4; attempt++) {
      const blob = await encodePng(output, signal);
      signal.throwIfAborted();
      if (canvas.width !== width || canvas.height !== height)
        throw new Error('The marked frame changed while it was being exported.');
      if (blob.size <= budget) return new File([blob], name, { type: 'image/png' });
      if (attempt === 3) break;
      const size = scaledSize(
        output.width,
        output.height,
        Math.min(0.8, 0.93 * Math.sqrt(budget / blob.size)),
      );
      if (output.width === size.width && output.height === size.height) break;
      if (output !== canvas) releaseCanvas(output);
      // Always sample the original marked canvas, not already downsampled pixels.
      output = drawFrame(canvas, size, canvas.ownerDocument);
    }
  } finally {
    if (output !== canvas) releaseCanvas(output);
  }
  throw new Error('The marked frame still exceeds the attachment size limit.');
}
