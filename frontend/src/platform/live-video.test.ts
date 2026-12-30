import { afterEach, describe, expect, it, vi } from 'vitest';
import { LiveVideo, type LiveVideoState, offerVideo } from './live-video';

function camera(facingMode = 'environment') {
  const track = {
    stop: vi.fn(),
    getSettings: () => ({ facingMode }),
    onended: null as (() => void) | null,
  };
  const tracks = () => [track];
  return { track, stream: { getTracks: tracks, getVideoTracks: tracks } as unknown as MediaStream };
}

function setup() {
  const replaceTrack = vi.fn(async (_track: MediaStreamTrack | null) => {});
  const channel = Object.assign(new EventTarget(), { readyState: 'open', send: vi.fn() });
  const video = new LiveVideo(
    { replaceTrack } as unknown as RTCRtpSender,
    channel as unknown as RTCDataChannel,
  );
  const getUserMedia = vi.fn<MediaDevices['getUserMedia']>();
  const getDisplayMedia = vi.fn<MediaDevices['getDisplayMedia']>();
  vi.stubGlobal('navigator', { mediaDevices: { getUserMedia, getDisplayMedia } });
  let state: LiveVideoState = {};
  video.subscribe((next) => {
    state = next;
  });
  return { video, getUserMedia, getDisplayMedia, replaceTrack, channel, state: () => state };
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe('Live video', () => {
  it('leaves the offer audio-only without H.264', () => {
    vi.stubGlobal('RTCRtpSender', {
      getCapabilities: () => ({ codecs: [{ mimeType: 'video/VP8' }] }),
    });
    const addTransceiver = vi.fn();
    expect(offerVideo({ addTransceiver } as unknown as RTCPeerConnection)).toBeUndefined();
    expect(addTransceiver).not.toHaveBeenCalled();
  });

  it('attaches only after consent, releases the old camera before flipping and stops on hide', async () => {
    const { video, getUserMedia, replaceTrack, channel, state } = setup();
    const rear = camera(),
      front = camera('user');
    getUserMedia.mockResolvedValueOnce(rear.stream).mockResolvedValueOnce(front.stream);
    expect(getUserMedia).not.toHaveBeenCalled();
    await video.share('camera');
    expect(getUserMedia).toHaveBeenCalledWith({
      audio: false,
      video: { facingMode: { ideal: 'environment' } },
    });
    expect(replaceTrack).toHaveBeenCalledWith(rear.track);
    expect(state().stream).toBe(rear.stream);
    expect(JSON.parse(channel.send.mock.calls[0][0])).toMatchObject({
      type: 'session.thinking.append',
      content: expect.stringContaining('camera'),
    });
    await video.share('camera', true);
    expect(rear.track.stop).toHaveBeenCalledOnce();
    expect(getUserMedia).toHaveBeenLastCalledWith({
      audio: false,
      video: { facingMode: { exact: 'user' } },
    });
    expect(replaceTrack).toHaveBeenLastCalledWith(front.track);
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(true);
    document.dispatchEvent(new Event('visibilitychange'));
    expect(front.track.stop).toHaveBeenCalledOnce();
    expect(replaceTrack).toHaveBeenLastCalledWith(null);
    expect(state().stream).toBeUndefined();
    video.dispose();
  });

  it('shares a display without audio and follows the browser stop button', async () => {
    const { video, getDisplayMedia, replaceTrack, channel, state } = setup();
    const { track, stream } = camera();
    getDisplayMedia.mockResolvedValue(stream);
    await video.share('screen');
    expect(getDisplayMedia).toHaveBeenCalledWith({ video: true, audio: false });
    expect(state().canFlip).toBe(false);
    channel.dispatchEvent(new MessageEvent('message', { data: '{"type":"session.resumed"}' }));
    expect(channel.send).toHaveBeenCalledTimes(2);
    expect(JSON.parse(channel.send.mock.calls[1][0])).toMatchObject({
      type: 'session.thinking.append',
      content: expect.stringContaining('screen'),
    });
    track.onended?.();
    expect(replaceTrack).toHaveBeenLastCalledWith(null);
    expect(channel.send).toHaveBeenLastCalledWith(expect.stringContaining('no live view'));
    video.dispose();
  });

  it('discards late grants after cancellation, even during a new capture', async () => {
    const { video, getUserMedia, replaceTrack, state } = setup();
    const old = camera(),
      next = camera();
    let grant!: (value: MediaStream) => void;
    getUserMedia
      .mockReturnValueOnce(
        new Promise((resolve) => {
          grant = resolve;
        }),
      )
      .mockResolvedValueOnce(next.stream);
    const pending = video.share('camera');
    await video.share('camera');
    expect(getUserMedia).toHaveBeenCalledOnce();
    video.stop();
    await video.share('camera');
    grant(old.stream);
    await pending;
    expect(old.track.stop).toHaveBeenCalledOnce();
    expect(replaceTrack).toHaveBeenCalledTimes(1);
    expect(state().stream).toBe(next.stream);
    video.dispose();
    expect(next.track.stop).toHaveBeenCalledOnce();
  });

  it('allows retry after permission denial and releases a failed sender', async () => {
    const { video, getUserMedia, replaceTrack, state } = setup();
    const { track, stream } = camera();
    getUserMedia
      .mockRejectedValueOnce(new DOMException('denied', 'NotAllowedError'))
      .mockResolvedValueOnce(stream);
    await video.share('camera');
    expect(state().error).toContain('keep talking');
    expect(replaceTrack).not.toHaveBeenCalled();
    replaceTrack.mockRejectedValueOnce(new Error('sender failed'));
    await video.share('camera');
    expect(track.stop).toHaveBeenCalledOnce();
    expect(state().stream).toBeUndefined();
    video.dispose();
  });
});
