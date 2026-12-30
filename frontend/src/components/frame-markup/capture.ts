import {
  awaitCapture,
  boundedFrameSize,
  drawFrame,
  markedName,
  releaseCanvas,
} from './capture-support';
import { drawLocalRaster } from './local-raster';
import { capturePreview } from './snapshot-protocol';

interface CapturedFrame {
  canvas: HTMLCanvasElement;
  name: string;
  frameCaption?: string;
}

async function captureImage(
  image: HTMLImageElement,
  signal: AbortSignal,
): Promise<HTMLCanvasElement> {
  const src = image.currentSrc;
  const attrs = ['src', 'srcset', 'sizes'];
  const before = attrs.map((attr) => image.getAttribute(attr));
  await awaitCapture(image.decode(), signal, 'Could not decode the image in time.');
  signal.throwIfAborted();
  if (
    !image.isConnected ||
    !image.complete ||
    (src && image.currentSrc !== src) ||
    attrs.some((attr, index) => image.getAttribute(attr) !== before[index])
  )
    throw new Error('The image changed before it could be captured.');
  return drawFrame(
    image,
    boundedFrameSize(image.naturalWidth, image.naturalHeight),
    image.ownerDocument,
  );
}

// The shared capture deadline handles timeout and cancellation; the listener
// scope is released on *every* outcome, including a superseded playhead.
async function waitForVideo(
  video: HTMLVideoElement,
  signal: AbortSignal,
  checkCurrent: () => void,
  ready: () => boolean,
): Promise<void> {
  const listeners = new AbortController();
  const options = { signal: listeners.signal };
  const unavailable = 'Could not read this video frame. Choose a screenshot instead.';
  const preload = video.getAttribute('preload');
  const promote = video.readyState < 2 && video.preload !== 'auto';
  try {
    const decoded = new Promise<void>((resolve, reject) => {
      const check = () => {
        try {
          checkCurrent();
          if (ready()) resolve();
        } catch (err) {
          reject(err);
        }
      };
      const fail = () => reject(new Error(unavailable));
      for (const type of ['loadeddata', 'canplay', 'seeked', 'seeking'])
        video.addEventListener(type, check, options);
      for (const type of ['error', 'emptied', 'abort', 'play'])
        video.addEventListener(type, fail, options);
      // A paused metadata-only player need not decode a first frame. Ask for
      // data on this player without reloading its source or moving its playhead.
      if (promote) video.preload = 'auto';
      check();
    });
    await awaitCapture(
      decoded,
      signal,
      'The frame was not ready in time. Play the clip, pause at the frame, and try again, or choose a screenshot.',
    );
  } finally {
    listeners.abort();
    if (promote && video.getAttribute('preload') === 'auto') {
      if (preload === null) video.removeAttribute('preload');
      else video.setAttribute('preload', preload);
    }
  }
}

function timecode(time: number, filename = false): string {
  const ms = Math.floor(time * 1000);
  if (ms < 0 || !Number.isSafeInteger(ms)) throw new Error('Invalid video playhead.');
  const totalMinutes = Math.floor(ms / 60_000);
  const minutes = String(filename ? totalMinutes : totalMinutes % 60).padStart(2, '0');
  const seconds = String(Math.floor(ms / 1000) % 60).padStart(2, '0');
  const millis = String(ms % 1000).padStart(3, '0');
  if (filename) return `${minutes}m${seconds}s${millis}`;
  const hours = Math.floor(totalMinutes / 60);
  return `${hours ? `${hours}:` : ''}${minutes}:${seconds}.${millis}`;
}

async function captureVideo(
  video: HTMLVideoElement,
  name: string,
  signal: AbortSignal,
): Promise<CapturedFrame> {
  // Pause the selected player now, not at the end of an async decode/seek.
  video.pause();
  const targetTime = video.currentTime;
  const targetSrc = video.currentSrc;
  const src = video.getAttribute('src');
  const srcObject = video.srcObject;
  const wasSeeking = video.seeking;
  function checkCurrent(): void {
    signal.throwIfAborted();
    if (
      !video.isConnected ||
      video.error ||
      !video.paused ||
      video.currentTime !== targetTime ||
      (!wasSeeking && video.seeking) ||
      (targetSrc && video.currentSrc !== targetSrc) ||
      video.getAttribute('src') !== src ||
      video.srcObject !== srcObject
    )
      throw new Error('The video or playhead changed before it could be captured.');
  }
  const ready = () => !video.seeking && video.readyState >= 2;
  checkCurrent();
  if (!ready()) await waitForVideo(video, signal, checkCurrent, ready);
  checkCurrent();
  if (!ready()) throw new Error('The paused video frame is not decoded.');
  // Only label pixels we actually captured; a user-picked screenshot has no known playhead.
  const basename = name.split(/[?#]/, 1)[0].split(/[\\/]/).pop() || '';
  const title = basename
    .replace(/[\p{Cc}\p{Cf}\s]+/gu, ' ')
    .trim()
    .slice(0, 100);
  const filename = markedName(title, `_${timecode(targetTime, true)}`);
  const duration = video.duration;
  const total =
    duration >= targetTime && duration > 0 && Number.isSafeInteger(Math.floor(duration * 1000))
      ? ` of ${timecode(duration)}`
      : '';
  const frameCaption = `Video frame at ${timecode(targetTime)}${total}${title ? ` — ${title}` : ''}`;
  const size = boundedFrameSize(video.videoWidth, video.videoHeight);
  return { canvas: drawFrame(video, size, video.ownerDocument), name: filename, frameCaption };
}

function checkedFrame(frame: CapturedFrame, signal: AbortSignal): CapturedFrame {
  if (signal.aborted) {
    releaseCanvas(frame.canvas);
    signal.throwIfAborted();
  }
  return frame;
}

/** Capture from the live surface; call before hiding the iframe or releasing the player. */
export async function captureFrame(
  source: HTMLImageElement | HTMLVideoElement | HTMLIFrameElement,
  name: string,
  signal: AbortSignal,
): Promise<CapturedFrame> {
  signal.throwIfAborted();
  if (!source.isConnected) throw new Error('This media is no longer available.');
  if (source instanceof HTMLVideoElement)
    return checkedFrame(await captureVideo(source, name, signal), signal);
  const canvas =
    source instanceof HTMLIFrameElement
      ? await capturePreview(source, signal)
      : await captureImage(source, signal);
  return checkedFrame({ canvas, name: markedName(name) }, signal);
}

export async function captureScreenshot(file: File, signal: AbortSignal): Promise<CapturedFrame> {
  signal.throwIfAborted();
  const { inspectScreenshot, maxScreenshotBytes } = await import('./screenshot-preflight');
  signal.throwIfAborted();
  if (!file.size || file.size > maxScreenshotBytes)
    throw new Error('Choose a screenshot of at most 8 MiB.');
  const bytes = await awaitCapture(
    file.arrayBuffer(),
    signal,
    'Could not read the screenshot in time.',
  );
  signal.throwIfAborted();
  const header = inspectScreenshot(bytes);
  // Decode the actual sniffed type, not the filename or supplied MIME.
  const canvas = await drawLocalRaster(
    new Blob([bytes], { type: header.type }),
    header,
    document,
    signal,
  );
  return checkedFrame({ canvas, name: markedName(file.name) }, signal);
}

export async function encodeOriginal(
  canvas: HTMLCanvasElement,
  signal: AbortSignal,
): Promise<Blob> {
  const encoder = await import('./encode-marked-frame');
  return encoder.encodePng(canvas, signal);
}

export async function exportFrame(
  canvas: HTMLCanvasElement,
  name: string,
  maxBytes: number,
  signal: AbortSignal,
): Promise<File> {
  const encoder = await import('./encode-marked-frame');
  return encoder.exportFrame(canvas, name, maxBytes, signal);
}
