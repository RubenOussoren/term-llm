import '../styles/features/live-status.css';
import { Icon } from './Icon';
import { useLayoutEffect, useRef, useState } from 'preact/hooks';
import type { LiveVideo, LiveVideoState } from '../platform/live-video';
import type { LiveStore } from '../stores/live-store';

export interface LiveStatusProps {
  live: LiveStore;
  attachPhoto?: () => void;
}

export function LiveStatus({ live, attachPhoto }: LiveStatusProps) {
  const phase = live.phase.value;
  const video = live.video.value;
  const working = live.working.value;
  const error = live.lastError.value;
  const recentTurns = live.recentTurns.value;
  const transcriptTurns = live.transcriptTurns;
  const partialUser = live.partialUser.value;
  const partialAssistant = live.partialAssistant.value;
  const lastTurn = recentTurns.at(-1);
  const text = partialAssistant || partialUser || lastTurn?.text || '';
  const role = partialAssistant ? 'assistant' : partialUser ? 'user' : lastTurn?.role;
  const interrupted = !partialAssistant && !partialUser && lastTurn?.interrupted;
  const [expanded, setExpanded] = useState(false);
  const [following, setFollowing] = useState(true);
  const viewport = useRef<HTMLDivElement>(null);
  const follow = useRef(true);
  // The call owns the transcript, not the session: a switch inside one
  // continuous call must not collapse or re-scroll what the user was reading.
  const owner = live.liveId.value;
  const sessionNumber = live.sessionNumber.value;
  const sessionTitle = live.sessionTitle.value;
  const binding = [sessionNumber > 0 ? `#${sessionNumber}` : '', sessionTitle]
    .filter(Boolean)
    .join(' · ');

  useLayoutEffect(() => {
    follow.current = true;
    setFollowing(true);
    setExpanded(false);
  }, [owner]);
  useLayoutEffect(() => {
    const element = viewport.current;
    if (element && follow.current) element.scrollTop = element.scrollHeight;
  }, [text, expanded, owner, recentTurns, partialUser, partialAssistant]);

  const latest = () => {
    follow.current = true;
    setFollowing(true);
    if (viewport.current) viewport.current.scrollTop = viewport.current.scrollHeight;
  };
  if (phase === 'idle' || phase === 'ended') return null;
  return (
    <section id="liveStatus" class={`live-status live-status-${phase}`} aria-label="Live voice">
      <div class="live-status-header">
        <span
          class={working || phase === 'connecting' ? 'live-status-spinner' : 'live-status-dot'}
          aria-hidden="true"
        />
        <span class="live-status-copy" role="status" aria-live="polite">
          {phase === 'requesting-permission' && 'Requesting microphone access…'}
          {phase === 'connecting' && 'Connecting live voice…'}
          {phase === 'listening' && 'Listening…'}
          {phase === 'speaking' && 'Speaking…'}
          {phase === 'working' && 'Working on your request…'}
          {phase === 'failed' && 'Live voice needs attention.'}
          {/* Inside the polite live region: a move between sessions changes
              this text, which is how a screen reader learns the context did. */}
          {binding && <span class="live-status-binding">Working in {binding}</span>}
        </span>
        {!video && live.liveId.value && attachPhoto && (
          <button
            type="button"
            class="btn live-status-photo"
            title="Attach a photo to the chat draft"
            onClick={attachPhoto}
          >
            <Icon name="camera" class="glyph-icon" /> Attach photo
          </button>
        )}
        {phase === 'failed' && !live.active.value && live.videoEnabled.value && (
          <button type="button" class="btn" onClick={() => void live.start(true)}>
            Retry voice only
          </button>
        )}
        {live.active.value && (
          <button type="button" class="btn live-status-stop" onClick={() => void live.stop()}>
            {video ? 'End call' : 'Stop'}
          </button>
        )}
      </div>
      {video && <VideoControls video={video} />}
      {text && (
        <>
          <div
            id="liveTranscript"
            ref={viewport}
            class={`live-status-transcript${expanded ? ' live-status-transcript-expanded' : ''}`}
            role="region"
            aria-label="Live transcript"
            tabIndex={0}
            onScroll={() => {
              const element = viewport.current;
              if (!element) return;
              const atBottom = element.scrollHeight - element.clientHeight - element.scrollTop <= 8;
              follow.current = atBottom;
              setFollowing(atBottom);
            }}
          >
            {expanded ? (
              <>
                {transcriptTurns.map((turn, index) => (
                  <div class="live-status-turn" key={`${index}-${turn.role}`}>
                    <span class="live-status-speaker">
                      {turn.role === 'user' ? 'You: ' : 'Assistant: '}
                    </span>
                    {turn.text}
                    {turn.interrupted && (
                      <span class="live-status-interrupted"> (Interrupted)</span>
                    )}
                  </div>
                ))}
              </>
            ) : (
              <>
                <span class="live-status-speaker">{role === 'user' ? 'You: ' : 'Assistant: '}</span>
                {text}
                {interrupted && <span class="live-status-interrupted"> (Interrupted)</span>}
              </>
            )}
          </div>
          <div class="live-status-transcript-actions">
            {!following && (
              <button type="button" class="btn" onClick={latest}>
                <Icon class="glyph-icon" name="arrow-down" /> Latest
              </button>
            )}
            <button
              type="button"
              class="btn"
              aria-controls="liveTranscript"
              aria-expanded={expanded}
              onClick={() => setExpanded(!expanded)}
            >
              {expanded ? 'Collapse transcript' : 'Expand transcript'}
            </button>
          </div>
        </>
      )}
      {error && (
        <span class="live-status-error" role="alert">
          {error}
        </span>
      )}
    </section>
  );
}

function VideoControls({ video }: { video: LiveVideo }) {
  const [mode, setMode] = useState(video.mode);
  const target = video.frameTarget;
  const [{ source, stream, canFlip, error, sent }, setState] = useState<LiveVideoState>({});
  const preview = useRef<HTMLVideoElement>(null);
  useLayoutEffect(() => {
    const unsubscribe = video.subscribe(setState);
    return () => {
      unsubscribe();
      video.stop();
    };
  }, [video]);
  useLayoutEffect(() => {
    const element = preview.current;
    if (!element || !stream) return;
    element.srcObject = stream;
    return () => {
      element.srcObject = null;
    };
  }, [stream]);
  return (
    <div class="live-video">
      {stream && source === 'camera' && (
        <video
          ref={preview}
          class="live-video-preview"
          muted
          autoPlay
          playsInline
          aria-label="Camera preview"
        />
      )}
      <div class="live-video-controls">
        <span class="live-video-status" role="status">
          {source
            ? stream
              ? target
                ? `${source === 'camera' ? 'Camera' : 'Screen'} snapshots for ${target}`
                : `Sharing ${source} with OpenAI`
              : `Waiting for ${source} access…`
            : target
              ? `Share snapshots with ${target}`
              : 'Share with OpenAI'}
          {target && (
            <small>
              {sent
                ? `Sent ${sent} ${sent === 1 ? 'snapshot' : 'snapshots'} for the last question.`
                : 'Images are sent only for visual questions.'}
            </small>
          )}
        </span>
        {target && !source && (
          <div class="live-video-sampling">
            <select
              class="btn"
              aria-label="Snapshot mode"
              value={mode}
              onChange={(e) => {
                video.mode = e.currentTarget.value as typeof mode;
                setMode(video.mode);
              }}
            >
              <option value="demand">On demand</option>
              <option value="smart">Smart</option>
              <option value="continuous">Continuous</option>
            </select>
            {mode !== 'demand' && (
              <select
                class="btn"
                aria-label="Local sampling interval"
                value={video.interval}
                onChange={(e) => {
                  video.interval = Number(e.currentTarget.value);
                }}
              >
                <option value="1">Every second</option>
                <option value="2">Every 2 seconds</option>
                <option value="5">Every 5 seconds</option>
              </select>
            )}
            <small>
              {mode === 'demand'
                ? 'Take one snapshot when asked.'
                : mode === 'smart'
                  ? 'Keep up to 3 different views locally.'
                  : 'Keep the last 3 snapshots locally.'}
            </small>
          </div>
        )}
        {source ? (
          <>
            {canFlip && (
              <button class="btn" type="button" onClick={() => void video.share('camera', true)}>
                Flip camera
              </button>
            )}
            <button class="btn" type="button" onClick={video.stop}>
              {stream ? 'Stop sharing' : 'Cancel'}
            </button>
          </>
        ) : (
          <>
            <button class="btn" type="button" onClick={() => void video.share('camera')}>
              <Icon class="glyph-icon" name="camera" /> Share camera
            </button>
            {typeof navigator.mediaDevices?.getDisplayMedia === 'function' && (
              <button class="btn" type="button" onClick={() => void video.share('screen')}>
                Share screen
              </button>
            )}
          </>
        )}
      </div>
      {error && (
        <span class="live-status-error" role="alert">
          {error}
        </span>
      )}
    </div>
  );
}
