import { LiveFrames, type FrameMode } from './live-frames';

export type VideoSource = 'camera' | 'screen';
export interface LiveVideoState {
  source?: VideoSource;
  stream?: MediaStream;
  canFlip?: boolean;
  error?: string;
  sent?: number;
}

// Reserve an empty sender. In particular, never ask for camera permission on
// the microphone gesture. An audio-only answer is still a successful call.
export function offerVideo(peer: RTCPeerConnection): RTCRtpTransceiver | undefined {
  const codecs = globalThis.RTCRtpSender?.getCapabilities?.('video')?.codecs;
  if (codecs && !codecs.some((codec) => codec.mimeType.toLowerCase() === 'video/h264')) return;
  return peer.addTransceiver?.('video', { direction: 'sendonly' });
}

// One destination, owned by one call. A sampled view never has an RTP sender. A pending permission dialog may
// outlive a stop, a session switch or even the entire peer connection.
export class LiveVideo {
  private generation = 0;
  private disposed = false;
  private track?: MediaStreamTrack;
  private state: LiveVideoState = {};
  private listener?: (state: LiveVideoState) => void;

  readonly frameTarget?: string;
  private readonly sender?: RTCRtpSender;
  private readonly frames?: LiveFrames;
  private capture?: AbortController;
  mode: FrameMode = 'smart';
  interval = 2;

  constructor(
    destination: RTCRtpSender | string,
    private readonly channel: RTCDataChannel,
  ) {
    if (typeof destination === 'string') {
      this.frameTarget = destination;
      this.frames = new LiveFrames();
    } else this.sender = destination;
    channel.addEventListener('open', this.onOpen);
    document.addEventListener('visibilitychange', this.visibilityChanged);
    window.addEventListener('pagehide', this.stop);
    channel.addEventListener('message', this.onMessage);
    channel.addEventListener('close', this.stop);
  }

  subscribe(listener: (state: LiveVideoState) => void): () => void {
    this.listener = listener;
    listener(this.state);
    return () => {
      this.listener = undefined;
    };
  }

  private update(state: LiveVideoState): void {
    this.state = state;
    this.listener?.(state);
  }

  private visibilityChanged = () => {
    // Switching tabs is expected when sharing a screen, not a camera.
    if (document.hidden && this.state.source === 'camera') this.stop();
  };

  private onMessage = (event: MessageEvent) => {
    if (typeof event.data !== 'string') return;
    try {
      if (JSON.parse(event.data)?.type === 'session.resumed') this.report();
    } catch {
      // Other data channel frames do not affect capture.
    }
  };

  private onOpen = () => {
    if (this.state.stream) this.report();
  };

  // A delegation can only use the capture that was active when it queued.
  get captureSignal(): AbortSignal | undefined {
    return this.capture?.signal;
  }

  async sendFrames(
    signal: AbortSignal,
    send: (frames: string[]) => Promise<Response>,
  ): Promise<void> {
    if (signal.aborted || signal !== this.captureSignal || !this.frames) return;
    try {
      const frames = await this.frames.take();
      if (signal.aborted) return;
      const response = await send(frames);
      if (signal.aborted) return;
      if (!response.ok || !frames.length) throw new Error();
      this.update({ ...this.state, sent: frames.length, error: undefined });
    } catch {
      if (!signal.aborted)
        this.update({
          ...this.state,
          sent: undefined,
          error: 'Could not send a fresh view. Try asking again.',
        });
    }
  }

  private report(): void {
    if (this.channel.readyState !== 'open') return;
    const content = this.state.stream
      ? this.frames
        ? `The caller is sharing their ${this.state.source} with the workspace agent. For visual questions delegate with the [view] prefix. You cannot see the images directly.`
        : `The caller is sharing their ${this.state.source}. Use the new view.`
      : 'Sharing stopped. There is no live view. Earlier images are history.';
    try {
      const event = this.frames
        ? {
            type: 'session.context.append',
            channel: 'commentary',
            content: [{ type: 'input_text', text: content }],
          }
        : {
            type: 'session.thinking.append',
            event_id: crypto.randomUUID(),
            delegation_id: null,
            content,
          };
      this.channel.send(JSON.stringify(event));
    } catch {
      // The peer may have closed. Context must never block local cleanup.
    }
  }

  async share(source: VideoSource, flip = false): Promise<void> {
    if (this.disposed || (this.state.source && !flip)) return;
    const facing = this.track?.getSettings().facingMode;
    const facingMode = flip
      ? { exact: facing === 'environment' ? 'user' : 'environment' }
      : { ideal: 'environment' };
    // Some phones require releasing one camera before opening the other.
    if (flip) this.stop();
    const generation = ++this.generation;
    this.update({ source });
    try {
      const stream =
        source === 'screen'
          ? await navigator.mediaDevices.getDisplayMedia({ video: true, audio: false })
          : await navigator.mediaDevices.getUserMedia({ video: { facingMode }, audio: false });
      if (generation !== this.generation) {
        stream.getTracks().forEach((track) => track.stop());
        return;
      }
      const [track] = stream.getVideoTracks();
      if (!track) {
        stream.getTracks().forEach((other) => other.stop());
        throw new Error('Missing video track');
      }
      this.track = track;
      track.onended = this.stop;
      if (this.sender) await this.sender.replaceTrack(track);
      if (generation !== this.generation) return;
      if (track.readyState === 'ended' || (source === 'camera' && document.hidden))
        return this.stop();
      if (this.frames) {
        this.frames.start(stream, this.mode, this.interval);
        this.capture = new AbortController();
      }
      this.update({
        source,
        stream,
        canFlip: source === 'camera' && Boolean(track.getSettings().facingMode),
      });
      this.report();
    } catch {
      if (generation !== this.generation) return;
      this.stop();
      this.update({ error: `Couldn't share the ${source}. You can keep talking.` });
    }
  }

  stop = (): void => {
    this.generation++;
    this.capture?.abort();
    this.capture = undefined;
    this.frames?.stop();
    const shared = Boolean(this.state.stream);
    if (this.track) {
      this.track.onended = null;
      this.track.stop();
      this.track = undefined;
      void this.sender?.replaceTrack(null).catch(() => {});
    }
    this.update({});
    if (shared) this.report();
  };

  dispose(): void {
    this.disposed = true;
    this.stop();
    document.removeEventListener('visibilitychange', this.visibilityChanged);
    window.removeEventListener('pagehide', this.stop);
    this.channel.removeEventListener('open', this.onOpen);
    this.channel.removeEventListener('message', this.onMessage);
    this.channel.removeEventListener('close', this.stop);
  }
}
