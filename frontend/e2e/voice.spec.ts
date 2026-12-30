import { expect, test, type Page } from '@playwright/test';

test('records, transcribes, and leaves voice text in the draft', async ({ page }) => {
  await page.addInitScript(() => {
    const mediaTrack = Object.assign(new EventTarget(), { stop() {} });
    Object.defineProperty(navigator, 'mediaDevices', {
      configurable: true,
      value: { getUserMedia: async () => ({ getTracks: () => [mediaTrack] }) },
    });
    class Recorder extends EventTarget {
      static isTypeSupported(type: string) {
        return type.startsWith('audio/mp4') || type.startsWith('audio/webm');
      }
      state: RecordingState = 'inactive';
      mimeType: string;
      constructor(_: MediaStream, options?: MediaRecorderOptions) {
        super();
        this.mimeType = options?.mimeType || 'audio/mp4';
      }
      start() {
        this.state = 'recording';
      }
      requestData() {
        this.dispatchEvent(
          new BlobEvent('dataavailable', {
            data: new Blob(['voice'], { type: this.mimeType }),
          }),
        );
      }
      stop() {
        this.state = 'inactive';
        setTimeout(() => this.dispatchEvent(new Event('stop')), 0);
      }
    }
    Object.defineProperty(window, 'MediaRecorder', { configurable: true, value: Recorder });
  });
  await page.route('**/v1/transcribe', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: '{"text":"webkit voice"}',
    }),
  );
  await page.goto('./');
  const voiceButton = page.locator('#voiceBtn');
  await expect(voiceButton).toBeVisible();
  await expect(voiceButton).toBeEnabled();
  await voiceButton.click();
  await expect(page.locator('#voiceStatus')).toContainText('Recording');
  await page.locator('#voiceStatus').getByRole('button', { name: 'Stop', exact: true }).click();
  await expect(page.locator('#voiceStatus')).toContainText('Transcription inserted');
  await expect(page.locator('#promptInput')).toHaveValue('webkit voice');
  await expect(page.locator('#voiceStatus')).toBeHidden();
  await expect(voiceButton).toBeEnabled();
});

async function cameraFixture(page: Page, sampled = false) {
  await page.addInitScript(() => {
    const tracks: MediaStreamTrack[] = [];
    Object.assign(window, { liveTracks: tracks });
    navigator.mediaDevices.getUserMedia = async (constraints) => {
      const stream = new MediaStream();
      if (constraints?.audio) {
        const mic = new AudioContext().createMediaStreamDestination();
        stream.addTrack(mic.stream.getAudioTracks()[0]);
      }
      if (constraints?.video) {
        const canvas = document.createElement('canvas');
        canvas.width = 640;
        canvas.height = 360;
        const ctx = canvas.getContext('2d')!;
        const camera = canvas.captureStream();
        ctx.fillStyle = '#17495c';
        ctx.fillRect(0, 0, canvas.width, canvas.height);
        ctx.fillStyle = 'white';
        ctx.font = 'bold 42px sans-serif';
        ctx.fillText('Synthetic camera', 130, 195);
        stream.addTrack(camera.getVideoTracks()[0]);
      }
      tracks.push(...stream.getTracks());
      return stream;
    };
    // Keep negotiation independent of the Chromium build's bundled codecs.
    Object.defineProperty(RTCRtpSender, 'getCapabilities', {
      value: () => ({ codecs: [{ mimeType: 'video/H264' }] }),
    });
    class Peer {
      iceGatheringState = 'complete';
      createDataChannel() {
        return Object.assign(new EventTarget(), { readyState: 'open', send() {}, close() {} });
      }
      addTrack() {}
      addTransceiver() {
        return { currentDirection: 'sendonly', sender: { async replaceTrack() {} } };
      }
      async createOffer() {
        return { sdp: 'offer' };
      }
      async setLocalDescription() {}
      async setRemoteDescription() {}
      close() {}
    }
    Object.assign(window, { RTCPeerConnection: Peer });
  });
  await page.route('**/v1/sessions', (route) =>
    route.fulfill({ json: { session: { id: 'chat', title: 'Camera test' } } }),
  );
  await page.route('**/v1/capabilities', (route) =>
    route.fulfill({
      json: { live: { enabled: true, provider: sampled ? 'chatgpt' : 'openai', video: !sampled } },
    }),
  );
  await page.route('**/v1/live/sessions', (route) =>
    route.fulfill({
      json: {
        live_id: 'call',
        session_id: 'chat',
        sdp: 'answer',
        ...(sampled && route.request().postDataJSON().frame_handover
          ? { frame_target: 'claude-bin:opus' }
          : {}),
      },
    }),
  );
  let question = false;
  const uploads: string[][] = [];
  await page.route('**/v1/live/sessions/call/frames', (route) => {
    uploads.push(route.request().postDataJSON().frames);
    return route.fulfill({ status: 204 });
  });
  await page.route('**/v1/live/sessions/call/events*', (route) =>
    route.fulfill({
      contentType: 'text/event-stream',
      body:
        'id: 1\nevent: live.started\ndata: {}\n\n' +
        (question
          ? 'id: 2\nevent: live.delegation\ndata: {"session_id":"chat","delegation_id":"turn","state":"queued"}\n\n' +
            'id: 3\nevent: live.frames_requested\ndata: {"session_id":"chat","delegation_id":"turn","request_id":"token","frame_target":"claude-bin:opus"}\n\n' +
            'id: 4\nevent: live.delegation\ndata: {"session_id":"chat","delegation_id":"turn","state":"done"}\n\n'
          : ''),
    }),
  );
  await page.route('**/v1/live/sessions/call', (route) =>
    route.fulfill({ json: { live_id: 'call' } }),
  );

  await page.goto('./');
  const tracks = () =>
    page.evaluate(() =>
      (window as typeof window & { liveTracks: MediaStreamTrack[] }).liveTracks.map(
        (t) => `${t.kind}:${t.readyState}`,
      ),
    );
  const start = page.getByRole('button', { name: 'Start live voice' });
  const live = page.getByRole('region', { name: 'Live voice' });
  const share = live.getByRole('button', { name: 'Share camera' });
  const preview = live.getByLabel('Camera preview');

  return {
    start,
    live,
    share,
    preview,
    tracks,
    uploads,
    ask: () => {
      question = true;
    },
  };
}

test('Live camera sharing is opt-in and stops without ending voice', async ({ page }) => {
  const { start, live, share, preview, tracks } = await cameraFixture(page);
  await start.click();
  await expect(share).toBeVisible();
  expect(await tracks()).toEqual(['audio:live']);

  await share.click();
  await expect(preview).toBeVisible();
  await expect(preview).toHaveJSProperty('videoWidth', 640);
  await expect(live).toContainText('Sharing camera with OpenAI');

  await live.getByRole('button', { name: 'Stop sharing' }).click();
  await expect(preview).toBeHidden();
  await expect(live).toContainText('Listening');
  expect(await tracks()).toEqual(['audio:live', 'video:ended']);

  await live.getByRole('button', { name: 'End call' }).click();
  await expect(live).toBeHidden();
  await expect(start).toBeVisible();
  expect(await tracks()).toEqual(['audio:ended', 'video:ended']);
});

test('ChatGPT Live sends local snapshots only on visual delegations', async ({ page }) => {
  const { start, live, share, preview, tracks, uploads, ask } = await cameraFixture(page, true);
  await start.click();
  await expect(live).toContainText('Share snapshots with claude-bin:opus');
  const mode = live.getByLabel('Snapshot mode');
  const interval = live.getByLabel('Local sampling interval');
  await expect(mode).toHaveValue('smart');
  await expect(interval).toHaveValue('2');
  await mode.selectOption('continuous');
  await interval.selectOption('1');
  await mode.selectOption('demand');
  await expect(interval).toBeHidden();
  await mode.selectOption('smart');
  await share.click();
  await expect(preview).toHaveJSProperty('videoWidth', 640);
  expect(uploads).toHaveLength(0);
  ask();
  await expect(live).toContainText('Sent 1 snapshot');
  expect(uploads).toHaveLength(1);
  expect(uploads[0][0]).toMatch(/^\/9j\//);
  await live.getByRole('button', { name: 'Stop sharing' }).click();
  expect(await tracks()).toEqual(['audio:live', 'video:ended']);
  await live.getByRole('button', { name: 'End call' }).click();
});
