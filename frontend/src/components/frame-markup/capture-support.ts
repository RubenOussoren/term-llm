export interface FrameSize {
  width: number;
  height: number;
}

const maxFrameEdge = 1536;
const maxFramePixels = 1_000_000;
export const maxPngBytes = 1 << 20;

export function validSize(width: number, height: number): boolean {
  return Number.isSafeInteger(width) && width > 0 && Number.isSafeInteger(height) && height > 0;
}

export function withinFrameLimits(width: number, height: number): boolean {
  return (
    validSize(width, height) &&
    Math.max(width, height) <= maxFrameEdge &&
    width * height <= maxFramePixels
  );
}

export function boundedFrameSize(width: number, height: number): FrameSize {
  if (!validSize(width, height)) throw new Error('This frame has no usable dimensions.');
  const scale = Math.min(
    1,
    maxFrameEdge / Math.max(width, height),
    Math.sqrt(maxFramePixels / width / height),
  );
  return scaledSize(width, height, scale);
}

export function scaledSize(width: number, height: number, scale: number): FrameSize {
  return {
    width: Math.max(1, Math.floor(width * scale)),
    height: Math.max(1, Math.floor(height * scale)),
  };
}

export function releaseCanvas(canvas: HTMLCanvasElement): void {
  canvas.width = canvas.height = 0;
}

export function drawFrame(
  source: CanvasImageSource,
  { width, height }: FrameSize,
  doc: Document,
): HTMLCanvasElement {
  if (!withinFrameLimits(width, height)) throw new Error('This frame exceeds the pixel limits.');
  const canvas = doc.createElement('canvas');
  canvas.width = width;
  canvas.height = height;
  try {
    const ctx = canvas.getContext('2d');
    if (!ctx) throw new Error('Could not allocate a frame canvas.');
    ctx.imageSmoothingQuality = 'high';
    ctx.drawImage(source, 0, 0, width, height);
    // An origin-unclean draw may succeed and only fail on readback. Check a
    // single pixel now so we don't offer an editor that can never export.
    ctx.getImageData(0, 0, 1, 1);
    return canvas;
  } catch (error) {
    releaseCanvas(canvas);
    throw new Error('Could not read the pixels in this frame. Choose a screenshot instead.', {
      cause: error,
    });
  }
}

export function markedName(name: string, suffix = ''): string {
  const filename = (name.split(/[\\/]/).pop() ?? '').replace(/\.[a-z0-9]{1,10}$/i, '');
  const stem = filename
    .replace(/-marked$/i, '')
    .normalize('NFC')
    .replace(/[^\p{L}\p{N}_-]+/gu, '-')
    .replace(/^[-_]+|[-_]+$/g, '');
  // Cap by code points so even four-byte names fit ordinary filesystem limits.
  const shortStem = Array.from(stem)
    .slice(0, suffix ? 38 : 60)
    .join('');
  return `${shortStem || 'frame'}${suffix}-marked.png`;
}

export const unmarkedName = (name: string) => name.replace(/-marked(?=\.png$)/, '');

/** Stop awaiting (and drop our listener) even when a browser operation can't be canceled. */
export function awaitCapture<T>(
  task: Promise<T>,
  signal: AbortSignal,
  timeoutMessage: string,
): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    const cleanup = () => {
      clearTimeout(timer);
      signal.removeEventListener('abort', abort);
    };
    const fail = (error: unknown) => {
      cleanup();
      reject(error);
    };
    const abort = () => fail(signal.reason);
    const timer = setTimeout(() => fail(new Error(timeoutMessage)), 4000);
    signal.addEventListener('abort', abort, { once: true });
    void task.then((value) => {
      cleanup();
      resolve(value);
    }, fail);
    if (signal.aborted) abort();
  });
}
