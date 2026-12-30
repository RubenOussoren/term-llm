import { afterEach, describe, expect, it, vi } from 'vitest';
import { LiveFrames, type FrameMode } from './live-frames';

function setup(mode: FrameMode, interval = 1) {
  vi.useFakeTimers();
  const track = { enabled: true, muted: false, readyState: 'live', stop: vi.fn() };
  const stream = { getVideoTracks: () => [track] } as unknown as MediaStream;
  const video = {
    videoWidth: 1920,
    videoHeight: 1080,
    readyState: 2,
    currentTime: 0,
    play: vi.fn(async () => {}),
    pause: vi.fn(),
  };
  let shade = 20;
  const context = {
    clearRect: vi.fn(),
    drawImage: vi.fn(),
    getImageData: () => ({ data: new Uint8ClampedArray([shade, shade, shade, 255]) }),
  };
  const encode = vi.fn(() => 'data:image/jpeg;base64,' + btoa(String(shade)));
  const createCanvas = () => ({
    width: 0,
    height: 0,
    getContext: () => context,
    toDataURL: encode,
  });
  const canvases: ReturnType<typeof createCanvas>[] = [];
  vi.spyOn(document, 'createElement').mockImplementation((tag) => {
    if (tag === 'video') return video as unknown as HTMLVideoElement;
    const canvas = createCanvas();
    canvases.push(canvas);
    return canvas as unknown as HTMLCanvasElement;
  });
  const frames = new LiveFrames();
  frames.start(stream, mode, interval);
  function scene(value: number, elapsed = 0) {
    shade = value;
    video.currentTime += elapsed / 1000;
    vi.advanceTimersByTime(elapsed);
  }
  return { frames, video, track, stream, encode, canvases, scene };
}

afterEach(() => {
  vi.restoreAllMocks();
  vi.useRealTimers();
});

describe('LiveFrames', () => {
  it('captures only on demand and releases the detached player, not the stream', async () => {
    const { frames, video, stream, track, encode, scene, canvases } = setup('demand');
    expect(video).toMatchObject({ muted: true, playsInline: true, srcObject: stream });
    expect(video.play).toHaveBeenCalledOnce();
    scene(42, 5000);
    expect(encode).not.toHaveBeenCalled();
    expect(await frames.take()).toEqual([btoa('42')]);
    expect(canvases).toContainEqual(expect.objectContaining({ width: 960, height: 540 }));
    video.videoWidth = 1080;
    video.videoHeight = 1920;
    scene(50);
    expect(await frames.take()).toEqual([btoa('50')]);
    expect(canvases).toContainEqual(expect.objectContaining({ width: 540, height: 960 }));
    frames.stop();
    frames.stop();
    expect(video).toMatchObject({ srcObject: null });
    expect(video.pause).toHaveBeenCalledOnce();
    expect(track.stop).not.toHaveBeenCalled();
    expect(await frames.take()).toEqual([]);
  });

  it('keeps the latest distinct changes in order and consumes them once', async () => {
    const { frames, scene, encode } = setup('smart', 2);
    scene(20, 1000);
    expect(encode).not.toHaveBeenCalled();
    for (const value of [20, 21, 60, 90, 60, 120]) scene(value, 2000);
    expect(await frames.take()).toEqual(['90', '60', '120'].map((value) => btoa(value)));
    scene(121, 2000);
    expect(await frames.take()).toEqual([btoa('121')]);
  });

  it('captures a fresh unchanged scene after smart frames are consumed or expire', async () => {
    const { frames, scene, video, encode } = setup('smart');
    expect(await frames.take()).toEqual([btoa('20')]);
    expect(await frames.take()).toEqual([btoa('20')]);
    expect(encode).toHaveBeenCalledTimes(2);
    scene(70, 1000);
    vi.setSystemTime(Date.now() + 13000);
    video.currentTime += 13;
    expect(await frames.take()).toEqual([btoa('70')]);
    expect(encode).toHaveBeenCalledTimes(4);
  });

  it.each(['smart', 'continuous'] as const)(
    'discards %s history on black or failed capture',
    async (mode) => {
      const { frames, scene, encode } = setup(mode);
      scene(40, 1000);
      scene(0);
      expect(await frames.take()).toEqual([]);
      scene(60, 1000);
      scene(90);
      encode.mockImplementationOnce(() => {
        throw new Error('capture failed');
      });
      expect(await frames.take()).toEqual([]);
      expect(await frames.take()).toEqual([btoa('90')]);
    },
  );

  it('rolls continuous samples and expires old images even after timer suspension', async () => {
    const { frames, scene, video } = setup('continuous', 5);
    for (const value of [20, 40, 60, 80]) scene(value, 5000);
    expect(await frames.take()).toEqual(['40', '60', '80'].map((value) => btoa(value)));
    vi.setSystemTime(Date.now() + 2001);
    expect(await frames.take()).toEqual([btoa('60'), btoa('80')]);
    vi.setSystemTime(Date.now() + 13000);
    expect(await frames.take()).toEqual([]);
    video.currentTime++;
    scene(100);
    expect(await frames.take()).toEqual([btoa('100')]);
  });

  it('drops unavailable or black video and refuses buffered frames after track end', async () => {
    const { frames, video, track, scene, encode } = setup('continuous');
    video.readyState = 1;
    expect(await frames.take()).toEqual([]);
    video.readyState = 2;
    track.muted = true;
    expect(await frames.take()).toEqual([]);
    track.muted = false;
    scene(0, 1000);
    expect(await frames.take()).toEqual([]);
    expect(encode).not.toHaveBeenCalled();
    scene(50, 1000);
    track.readyState = 'ended';
    expect(await frames.take()).toEqual([]);
  });

  it('retries large JPEGs, counts decoded bytes including padding and rejects non-JPEG fallback', async () => {
    const { frames, encode } = setup('demand');
    const prefix = 'data:image/jpeg;base64,';
    const exact = btoa('a'.repeat(256 * 1024));
    const oversized = prefix + btoa('a'.repeat(256 * 1024 + 1));
    encode.mockReturnValueOnce(oversized).mockReturnValueOnce(prefix + exact);
    expect(await frames.take()).toEqual([exact]);
    encode.mockReturnValue(oversized);
    expect(await frames.take()).toEqual([]);
    encode.mockReturnValue('data:image/png;base64,AAAA');
    expect(await frames.take()).toEqual([]);
  });

  it('ignores late playback failure from a retired player and cleans up a failed start', async () => {
    const { frames, stream, video } = setup('demand');
    video.play.mockRejectedValueOnce(new Error('interrupted'));
    frames.start(stream, 'continuous', 1);
    frames.start(stream, 'demand', 1);
    expect(await frames.take()).toEqual([btoa('20')]);
    video.play.mockRejectedValueOnce(new Error('blocked'));
    frames.start(stream, 'continuous', 1);
    expect(await frames.take()).toEqual([]);
    expect(vi.getTimerCount()).toBe(0);
  });

  it('invalidates pending requests and timers across source switches and stop', async () => {
    const { frames, stream, scene, encode } = setup('continuous');
    scene(40, 1000);
    const pending = frames.take();
    frames.start(stream, 'smart', 1);
    scene(70, 1000);
    expect(await pending).toEqual([]);
    expect(await frames.take()).toEqual([btoa('70')]);
    const final = frames.take();
    frames.stop();
    scene(90, 5000);
    expect(await final).toEqual([]);
    expect(encode).toHaveBeenCalledTimes(3);
    expect(vi.getTimerCount()).toBe(0);
  });
});
