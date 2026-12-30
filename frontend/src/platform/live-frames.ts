export type FrameMode = 'demand' | 'smart' | 'continuous';

const maxAge = 12_000;
const jpegPrefix = 'data:image/jpeg;base64,';

type Frame = { at: number; jpeg: string; pixels: Uint8ClampedArray };

// Compare a small RGB preview, ignoring alpha and minor camera noise.
function similar(a: Uint8ClampedArray, b: Uint8ClampedArray): boolean {
  let change = 0;
  for (let i = 0; i < a.length; i += 4) {
    change += Math.abs(a[i] - b[i]) + Math.abs(a[i + 1] - b[i + 1]) + Math.abs(a[i + 2] - b[i + 2]);
  }
  return change < (a.length / 4) * 3 * 8;
}

function encode(video: HTMLVideoElement, canvas: HTMLCanvasElement): string | undefined {
  const scale = Math.min(1, 960 / Math.max(video.videoWidth, video.videoHeight));
  canvas.width = Math.max(1, Math.round(video.videoWidth * scale));
  canvas.height = Math.max(1, Math.round(video.videoHeight * scale));
  const context = canvas.getContext('2d');
  if (!context) return;
  context.drawImage(video, 0, 0, canvas.width, canvas.height);
  for (const quality of [0.8, 0.6, 0.4, 0.25]) {
    const url = canvas.toDataURL('image/jpeg', quality);
    if (!url.startsWith(jpegPrefix)) return;
    const jpeg = url.slice(jpegPrefix.length);
    const padding = jpeg.endsWith('==') ? 2 : jpeg.endsWith('=') ? 1 : 0;
    if (jpeg && (jpeg.length * 3) / 4 - padding <= 256 * 1024) return jpeg;
  }
}

// Each start owns a separate sampler. The caller retains ownership of the tracks.
class Sampler {
  readonly video = document.createElement('video');
  readonly preview = document.createElement('canvas');
  readonly canvas = document.createElement('canvas');
  timer?: number;
  frames: Frame[] = [];
  private mediaTime = -1;
  private advancedAt = 0;

  constructor(
    readonly stream: MediaStream,
    readonly mode: FrameMode,
  ) {
    this.preview.width = 32;
    this.preview.height = 24;
    this.video.muted = true;
    this.video.playsInline = true;
    this.video.srcObject = stream;
  }

  sample(requested = false): void {
    const now = Date.now();
    // Never fall back to history when the current view is unavailable.
    if (!this.prepare(now) || !this.capture(now, requested)) this.frames = [];
  }

  private prepare(now: number): boolean {
    this.frames = this.frames.filter((frame) => now - frame.at <= maxAge);
    const { video } = this;
    const [track] = this.stream.getVideoTracks();
    if (
      !track ||
      track.readyState !== 'live' ||
      !track.enabled ||
      track.muted ||
      video.error ||
      video.ended ||
      video.readyState < 2 ||
      !video.videoWidth ||
      !video.videoHeight
    ) {
      return false;
    }
    if (this.mediaTime !== video.currentTime) {
      this.mediaTime = video.currentTime;
      this.advancedAt = now;
    }
    return now - this.advancedAt <= maxAge;
  }

  private capture(now: number, requested: boolean): boolean {
    const { preview, video } = this;
    try {
      const context = preview.getContext('2d', { willReadFrequently: true });
      if (!context) return false;
      context.clearRect(0, 0, preview.width, preview.height);
      context.drawImage(video, 0, 0, preview.width, preview.height);
      const pixels = context.getImageData(0, 0, preview.width, preview.height).data;
      if (!pixels.some((value, i) => i % 4 !== 3 && value > 8)) return false;
      const smart = this.mode === 'smart';
      const latest = this.frames.at(-1);
      const unchanged = latest && similar(latest.pixels, pixels);
      // Deduplicate background samples, but always encode the current view for a question.
      if (smart && !requested && unchanged) return true;
      const jpeg = encode(video, this.canvas);
      if (!jpeg) return false;
      if (smart) {
        this.frames = this.frames.filter(
          (frame) => frame.jpeg !== jpeg && !similar(frame.pixels, pixels),
        );
      } else if (requested && unchanged) {
        this.frames.pop();
      }
      this.frames.push({ at: now, jpeg, pixels });
      if (this.frames.length > 3) this.frames.shift();
      return true;
    } catch {
      // A source may become unavailable between readiness and drawing.
      return false;
    }
  }
}

export class LiveFrames {
  private active?: Sampler;

  start(stream: MediaStream, mode: FrameMode, interval: number): void {
    this.stop();
    const sampler = new Sampler(stream, mode);
    this.active = sampler;
    void sampler.video.play().catch(() => {
      if (this.active === sampler) this.stop();
    });
    if (mode !== 'demand') {
      sampler.timer = window.setInterval(
        () => {
          if (this.active === sampler) sampler.sample();
        },
        (interval === 2 || interval === 5 ? interval : 1) * 1000,
      );
    }
  }

  stop(): void {
    const sampler = this.active;
    if (!sampler) return;
    this.active = undefined;
    window.clearInterval(sampler.timer);
    sampler.video.pause();
    sampler.video.srcObject = null;
    sampler.frames = [];
    sampler.canvas.width = sampler.preview.width = 0;
  }

  async take(): Promise<string[]> {
    const sampler = this.active;
    // Let a synchronous stop or source switch invalidate this request first.
    await Promise.resolve();
    if (!sampler || this.active !== sampler) return [];
    sampler.sample(true);
    const result = sampler.frames.map((frame) => frame.jpeg);
    if (sampler.mode !== 'continuous') sampler.frames = [];
    return result;
  }
}
