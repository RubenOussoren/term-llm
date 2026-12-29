import type { ComponentType } from 'preact';
import { useLayoutEffect, useState } from 'preact/hooks';
import type { AppStore, LightboxItem } from '../../stores/app-store';
import type { ImageCommentsProps } from './ImageComments';
import type { VideoStill } from './video-still';

const CAPTURE_TIMEOUT_MS = 10_000;

interface Commenting {
  Comments: ComponentType<ImageCommentsProps>;
  still: VideoStill | null;
}

export function useCommenting(store: AppStore) {
  const [commenting, setCommenting] = useState<Commenting | null>(null);
  const still = commenting?.still ?? null;
  useLayoutEffect(() => {
    if (still) return () => URL.revokeObjectURL(still.src);
  }, [still]);

  const start = async (
    item: LightboxItem,
    player: HTMLVideoElement | null,
    current: () => boolean,
  ) => {
    player?.pause();
    const capture = async (video: HTMLVideoElement) => {
      const { videoStill } = await import('./video-still');
      const { maxBytes } = store.attachmentPolicy.peek();
      return videoStill(video, item, maxBytes, AbortSignal.timeout(CAPTURE_TIMEOUT_MS));
    };
    try {
      const [{ ImageComments }, frame] = await Promise.all([
        import('./ImageComments'),
        player && capture(player),
      ]);
      if (current()) setCommenting({ Comments: ImageComments, still: frame });
      else if (frame) URL.revokeObjectURL(frame.src);
    } catch {
      store.toast('Could not load comments. Try again.', 'error');
    }
  };
  return { Comments: commenting?.Comments, still, start, stop: () => setCommenting(null) };
}
