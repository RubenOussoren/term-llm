import '../styles/features/lightbox.css';
import { useLayoutEffect, useRef, useState } from 'preact/hooks';
import { useStore } from '../app/context';
import { formatAttachmentSize } from '../domain/attachments';
import { CopyImage } from './LightboxCopy';
import { overlayManager } from '../platform/overlay-manager';
import { Icon, type IconName } from './Icon';
import { trapOverlayFocus } from './Overlay';
import {
  INITIAL_VIEW,
  MAX_ZOOM,
  anchorGesture,
  boundedView,
  dragView,
  pointerGeometry,
  zoomView,
  type Gesture,
} from './lightbox-geometry';
import type { ImageCommentsHandle } from './image-comments/ImageComments';
import { useCommenting } from './image-comments/use-commenting';
import { mountLightboxMarkup } from './lightbox-markup';
import { canMarkMedia, isMarkableGalleryItem, pauseTranscriptMedia } from './transcript-media';

function ViewerButton({
  label,
  icon,
  text,
  title,
  onClick,
  disabled,
  className = '',
}: {
  label: string;
  icon?: IconName;
  text?: string;
  title?: string;
  onClick: (event: MouseEvent & { currentTarget: HTMLButtonElement }) => void;
  disabled?: boolean;
  className?: string;
}) {
  return (
    <button
      type="button"
      class={`lightbox-btn ${className}`}
      aria-label={label}
      title={title}
      disabled={disabled}
      onClick={onClick}
    >
      {icon ? <Icon class="glyph-icon" name={icon} /> : text}
    </button>
  );
}

function dimensions(width = 0, height = 0) {
  return width > 0 && height > 0 && Number.isFinite(width) && Number.isFinite(height)
    ? `${width}×${height}`
    : '';
}

export interface LightboxProps {
  returnFocus?: HTMLElement | null;
  onMount?: () => void;
}

export function Lightbox({ returnFocus, onMount }: LightboxProps = {}) {
  const store = useStore();
  const media = store.lightbox.value;
  const markupAllowed = canMarkMedia(store);
  const allItems = media?.items?.length
    ? media.items
    : media
      ? [
          {
            key: media.src,
            src: media.src,
            type: media.type,
            name: media.name,
            width: media.width,
            height: media.height,
            size: media.size,
            ownsObjectURL: media.ownsObjectURL,
          },
        ]
      : [];
  const [removed, setRemoved] = useState<{ media: typeof media; keys: Set<string> }>({
    media: null,
    keys: new Set(),
  });
  const gallery =
    removed.media === media ? allItems.filter((item) => !removed.keys.has(item.key)) : allItems;
  const { Comments, still, start, stop } = useCommenting(store);
  const items = still ? [still] : gallery;
  const [index, setIndex] = useState(media?.index || 0);
  const [maximized, setMaximized] = useState(false);
  const [view, setView] = useState(INITIAL_VIEW);
  const { zoom, pan } = view;
  const zoomLabel = `${Math.round(zoom * 100)}%`;
  // Pointer events may arrive before Preact commits a render (especially on finger lift).
  const liveView = useRef(INITIAL_VIEW);
  const viewFrame = useRef<number | null>(null);
  const image = useRef<HTMLImageElement>(null);
  const content = useRef<HTMLDivElement>(null);
  const [error, setError] = useState('');
  const [retryKey, setRetryKey] = useState(0);
  const [measured, setMeasured] = useState<{ src: string; dimensions: string } | null>(null);
  const dialog = useRef<HTMLDivElement>(null);
  const token = useRef<symbol | null>(null);
  const fallbackOnRelease = useRef(false);
  const comments = useRef<ImageCommentsHandle>(null);
  const commentButton = useRef<HTMLButtonElement>(null);
  const editing = () =>
    dialog.current?.querySelector('[data-frame-markup-active],.frame-markup-switch');
  const video = useRef<HTMLVideoElement>(null);
  const pointers = useRef(new Map<number, { x: number; y: number }>());
  const gesture = useRef<Gesture | null>(null);
  const revoked = useRef(new Set<string>());
  const commentAt = useRef<number | undefined>(undefined);
  const opened = gallery[Math.max(0, Math.min(gallery.length - 1, index))];
  const current = still ?? opened;
  useLayoutEffect(() => {
    if (current?.type === 'video') pauseTranscriptMedia();
  }, [media, current?.key, current?.type]);

  const updateView = (next: typeof INITIAL_VIEW, deferred = false) => {
    liveView.current = next;
    if (deferred) {
      // Coalesce both fingers' updates into a single render per animation frame.
      if (viewFrame.current === null) {
        viewFrame.current = requestAnimationFrame(() => {
          viewFrame.current = null;
          setView(liveView.current);
        });
      }
    } else {
      if (viewFrame.current !== null) cancelAnimationFrame(viewFrame.current);
      viewFrame.current = null;
      setView(next);
    }
  };
  useLayoutEffect(() => updateView(INITIAL_VIEW), [still]);
  const releaseVideo = () => {
    video.current?.pause();
    video.current?.removeAttribute('src');
    video.current?.load();
  };
  const releaseURLs = () => {
    for (const item of items) {
      if (!item.ownsObjectURL || !item.src.startsWith('blob:') || revoked.current.has(item.src))
        continue;
      revoked.current.add(item.src);
      URL.revokeObjectURL(item.src);
    }
  };
  useLayoutEffect(() => {
    if (!media) return;
    commentAt.current = media.commentAt;
    const activePointers = pointers.current;
    activePointers.clear();
    gesture.current = null;
    setIndex(Math.max(0, Math.min(items.length - 1, media.index || 0)));
    updateView(INITIAL_VIEW);
    setError('');
    setMeasured(null);
    fallbackOnRelease.current = false;
    const surface = dialog.current;
    onMount?.();
    token.current = overlayManager.acquire(returnFocus, surface);
    surface?.focus({ preventScroll: true });
    const resize = () => {
      const { zoom, pan } = liveView.current;
      updateView(
        boundedView(zoom, pan, image.current?.offsetWidth || 0, image.current?.offsetHeight || 0),
      );
      rebaseGesture();
    };
    window.addEventListener('resize', resize);
    return () => {
      window.removeEventListener('resize', resize);
      if (viewFrame.current !== null) cancelAnimationFrame(viewFrame.current);
      viewFrame.current = null;
      activePointers.clear();
      gesture.current = null;
      releaseVideo();
      releaseURLs();
      if (token.current) overlayManager.release(token.current);
      token.current = null;
      if (fallbackOnRelease.current) {
        const fallback = media.fallbackFocus?.();
        const active = document.activeElement;
        if (
          fallback?.isConnected &&
          (!active ||
            active === document.body ||
            !active.isConnected ||
            Boolean(surface?.contains(active)))
        )
          fallback.focus({ preventScroll: true });
      }
      fallbackOnRelease.current = false;
    };
    // The gallery snapshot is stable for the lifetime of one open modal.
    // oxlint-disable-next-line react/exhaustive-deps
  }, [media]);
  if (!media || !current) return null;
  const fromDraft = Boolean(media.onRemove);
  const showDraftMeta = fromDraft && current.type === 'image';
  const pixels =
    dimensions(current.width, current.height) ||
    (!error && measured?.src === current.src ? measured.dimensions : '');
  const metaDetails = showDraftMeta
    ? [pixels, formatAttachmentSize(current.size)].filter(Boolean).join(' · ')
    : '';
  const displayName = current.name || 'Media preview';
  const annotatable = markupAllowed && !error && (fromDraft || isMarkableGalleryItem(opened));
  const startCommenting = () => {
    if (editing()) return;
    const player = opened.type === 'video' ? video.current : null;
    void start(
      opened,
      player,
      () =>
        !!dialog.current &&
        store.lightbox.peek() === media &&
        !editing() &&
        (!player || player === video.current),
    );
  };
  const stopCommenting = () => {
    stop();
    requestAnimationFrame(() => (commentButton.current ?? dialog.current)?.focus());
  };

  const resetView = () => {
    pointers.current.clear();
    gesture.current = null;
    updateView(INITIAL_VIEW);
    setError('');
  };
  const navigate = (next: number) => {
    if (editing() || next < 0 || next >= items.length || next === index) return;
    releaseVideo();
    setIndex(next);
    resetView();
    setRetryKey((value) => value + 1);
  };
  const close = (afterMarkup = false) => {
    releaseVideo();
    fallbackOnRelease.current = !afterMarkup;
    if (afterMarkup && token.current) {
      overlayManager.release(token.current, { restoreFocus: false });
      token.current = null;
    }
    store.lightbox.value = null;
    setRemoved({ media: null, keys: new Set() });
    setMeasured(null);
    setMaximized(false);
    stop();
    resetView();
  };
  const removeCurrent = () => {
    if (!media.onRemove) return;
    const keys = new Set(removed.media === media ? removed.keys : []);
    keys.add(current.key);
    const remaining = allItems.length - keys.size;
    media.onRemove(current);
    if (remaining <= 0) {
      close();
      return;
    }
    setRemoved({ media, keys });
    if (index >= remaining) setIndex(remaining - 1);
    resetView();
    setRetryKey((value) => value + 1);
  };
  const changeZoom = (next: number, focus = { x: 0, y: 0 }, deferred = false) => {
    if (editing()) return;
    updateView(
      zoomView(
        liveView.current,
        next,
        focus,
        image.current?.offsetWidth || 0,
        image.current?.offsetHeight || 0,
      ),
      deferred,
    );
    rebaseGesture();
  };
  const rebaseGesture = () => {
    const rect = content.current?.getBoundingClientRect();
    gesture.current = rect
      ? anchorGesture(
          pointers.current.values(),
          rect,
          liveView.current,
          image.current?.offsetWidth || 0,
          image.current?.offsetHeight || 0,
        )
      : null;
  };
  const endPointer = (id: number) => {
    // pointerup is followed by lostpointercapture; only rebase once.
    if (pointers.current.delete(id)) {
      updateView(liveView.current);
      rebaseGesture();
    }
  };
  return (
    <div
      ref={dialog}
      class={`lightbox active ${maximized ? 'lightbox-maximized' : ''}`}
      role="dialog"
      aria-modal="true"
      aria-label="Media preview"
      tabIndex={-1}
      onClickCapture={(event) => {
        if (event.target instanceof Element && event.target.closest('[inert]')) {
          event.preventDefault();
          event.stopPropagation();
        }
      }}
      onKeyDown={(event) => {
        if (editing()) {
          if (event.currentTarget.querySelector('.frame-markup-switch')) {
            if (event.key.startsWith('Arrow')) {
              event.preventDefault();
              event.stopPropagation();
            }
            trapOverlayFocus(event);
          }
          return;
        }
        if (event.key === 'Escape' && token.current && overlayManager.isTop(token.current)) {
          event.preventDefault();
          event.stopPropagation();
          if (comments.current) comments.current.escape();
          else close();
          return;
        }
        if (event.key === 'ArrowLeft') {
          event.preventDefault();
          navigate(index - 1);
          return;
        }
        if (event.key === 'ArrowRight') {
          event.preventDefault();
          navigate(index + 1);
          return;
        }
        trapOverlayFocus(event);
      }}
    >
      <button
        class="lightbox-backdrop"
        aria-label="Close media preview"
        onClick={() => {
          if (editing() || Comments) return;
          if (token.current && overlayManager.isTop(token.current)) close();
        }}
      />
      <div
        ref={content}
        class={`lightbox-content ${current.type === 'image' && !error ? 'lightbox-image-content' : ''}`}
        onDblClick={() => {
          if (!Comments) changeZoom(liveView.current.zoom > 1 ? 1 : 2);
        }}
        onWheel={(event) => {
          if (editing() || current.type !== 'image' || error || !event.deltaY) return;
          event.preventDefault();
          event.stopPropagation();
          const rect = event.currentTarget.getBoundingClientRect();
          // Wheel deltas may be pixels, lines, or pages depending on the device/browser.
          const unit = event.deltaMode === 1 ? 16 : event.deltaMode === 2 ? rect.height : 1;
          changeZoom(
            liveView.current.zoom * 2 ** ((-event.deltaY * unit) / 300),
            {
              x: event.clientX - rect.left - rect.width / 2,
              y: event.clientY - rect.top - rect.height / 2,
            },
            true,
          );
        }}
        onPointerDown={(event) => {
          if (editing() || current.type !== 'image' || error) return;
          if (!image.current?.offsetWidth || !image.current.offsetHeight) return;
          if (event.pointerType !== 'touch' && event.button !== 0) return;
          if (pointers.current.size >= 2) return;
          pointers.current.set(event.pointerId, { x: event.clientX, y: event.clientY });
          rebaseGesture();
          event.currentTarget.setPointerCapture?.(event.pointerId);
        }}
        onPointerMove={(event) => {
          if (editing() || !pointers.current.has(event.pointerId)) return;
          pointers.current.set(event.pointerId, { x: event.clientX, y: event.clientY });
          const active = gesture.current;
          const geometry = pointerGeometry(pointers.current.values());
          if (!active || !geometry) return;
          updateView(dragView(active, geometry, pointers.current.size === 2), true);
        }}
        onPointerUp={(event) => endPointer(event.pointerId)}
        onPointerCancel={(event) => endPointer(event.pointerId)}
        onLostPointerCapture={(event) => endPointer(event.pointerId)}
      >
        {error ? (
          <div class="lightbox-error" role="alert">
            <strong>Media could not be loaded.</strong>
            <button
              class="btn"
              type="button"
              onClick={() => {
                setError('');
                setRetryKey((value) => value + 1);
              }}
            >
              Retry
            </button>
            <a class="btn" href={current.src} target="_blank" rel="noreferrer">
              Open original
            </a>
          </div>
        ) : (
          opened.type === 'video' && (
            <video
              key={`${opened.key}-${retryKey}`}
              ref={video}
              src={opened.src}
              aria-label={opened.name || 'Video preview'}
              hidden={Boolean(still)}
              controls
              autoPlay={media.commentAt === undefined}
              playsInline
              onLoadedMetadata={(event) => {
                if (commentAt.current === undefined) return;
                event.currentTarget.currentTime = commentAt.current;
                commentAt.current = undefined;
                startCommenting();
              }}
              onError={() => setError('video')}
            />
          )
        )}
        {!error && current.type === 'image' && (
          <img
            ref={image}
            key={`${current.key}-${retryKey}`}
            src={current.src}
            draggable={false}
            alt={current.name || 'Full size preview'}
            style={{ transform: `translate(${pan.x}px, ${pan.y}px) scale(${zoom})` }}
            onLoad={(event) => {
              if (!showDraftMeta || pixels) return;
              const { naturalWidth, naturalHeight } = event.currentTarget;
              setMeasured({
                src: current.src,
                dimensions: dimensions(naturalWidth, naturalHeight),
              });
            }}
            onError={() => setError('image')}
          />
        )}
      </div>
      <div class="lightbox-toolbar lightbox-actions">
        {showDraftMeta ? (
          <div
            class="lightbox-name lightbox-meta"
            title={[current.name, metaDetails].filter(Boolean).join(' · ')}
          >
            <span class="lightbox-meta-name">{displayName}</span>
            {metaDetails && <span class="lightbox-meta-details">{metaDetails}</span>}
          </div>
        ) : (
          <span class="lightbox-name" title={current.name}>
            {displayName}
          </span>
        )}
        {current.type === 'image' && (
          <div class="lightbox-zoom-controls">
            <ViewerButton
              label="Zoom out"
              icon="minus"
              disabled={zoom <= 1}
              onClick={() => changeZoom(liveView.current.zoom / 2)}
            />
            <ViewerButton
              label="Reset zoom"
              className="lightbox-zoom"
              text={zoomLabel}
              title={`Current zoom: ${zoomLabel}. Reset to 100%`}
              disabled={zoom === 1 && !pan.x && !pan.y}
              onClick={resetView}
            />
            <ViewerButton
              label="Zoom in"
              icon="add"
              disabled={zoom >= MAX_ZOOM}
              onClick={() => changeZoom(liveView.current.zoom * 2)}
            />
          </div>
        )}
        {media.onRemove && (
          <ViewerButton
            className="lightbox-remove"
            label={`Remove ${current.name || 'attachment'}`}
            icon="trash"
            onClick={removeCurrent}
          />
        )}
        <a
          class="lightbox-btn"
          aria-label="Download"
          href={current.src}
          download={current.name || ''}
        >
          <Icon class="glyph-icon" name="download" />
        </a>
        {current.type === 'image' && !error && <CopyImage key={current.src} image={image} />}
        <ViewerButton
          label={maximized ? 'Collapse' : 'Expand'}
          icon={maximized ? 'restore' : 'expand'}
          onClick={() => {
            resetView();
            setMaximized(!maximized);
          }}
        />
        <ViewerButton
          label="Close"
          className="close-button"
          icon="close"
          onClick={() => (comments.current ? comments.current.leave(close) : close())}
        />
      </div>
      {(items.length > 1 || (annotatable && !Comments)) && (
        <div class="lightbox-toolbar lightbox-view-controls">
          {items.length > 1 && (
            <div class="lightbox-gallery-controls">
              <ViewerButton
                label="Previous media"
                icon="chevron-left"
                disabled={index <= 0}
                onClick={() => navigate(index - 1)}
              />
              <span class="lightbox-position" aria-live="polite">
                {index + 1} / {items.length}
              </span>
              <ViewerButton
                label="Next media"
                icon="chevron-right"
                disabled={index >= items.length - 1}
                onClick={() => navigate(index + 1)}
              />
            </div>
          )}
          {annotatable && !Comments && (
            <>
              <span
                key={`${current.key}-${retryKey}`}
                ref={(slot) =>
                  mountLightboxMarkup(store, slot, content.current, current, () => close(true))
                }
              />
              <button
                ref={commentButton}
                type="button"
                class="lightbox-btn lightbox-tool"
                aria-label="Comment"
                onClick={startCommenting}
              >
                <Icon name="point-at" />
                <span>Comment</span>
              </button>
            </>
          )}
        </div>
      )}
      {Comments && (
        <Comments
          handle={comments}
          content={content}
          image={image}
          view={view}
          items={items}
          current={current}
          fromDraft={fromDraft}
          onExit={stopCommenting}
          onDone={() => close()}
        />
      )}
    </div>
  );
}
