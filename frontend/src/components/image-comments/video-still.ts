import type { LightboxItem } from '../../stores/app-store';
import { captureFrame, exportFrame } from '../frame-markup/capture';
import { releaseCanvas, unmarkedName } from '../frame-markup/capture-support';

export interface VideoStill extends LightboxItem {
  file: File;
  frameCaption?: string;
}

export async function videoStill(
  video: HTMLVideoElement,
  item: LightboxItem,
  maxBytes: number,
  signal: AbortSignal,
): Promise<VideoStill> {
  const { canvas, name, frameCaption } = await captureFrame(video, item.name || 'video', signal);
  try {
    const file = await exportFrame(canvas, unmarkedName(name), maxBytes, signal);
    return {
      key: `${item.key}-still`,
      type: 'image',
      name: file.name,
      src: URL.createObjectURL(file),
      file,
      frameCaption,
    };
  } finally {
    releaseCanvas(canvas);
  }
}
