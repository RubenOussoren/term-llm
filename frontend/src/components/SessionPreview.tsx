import '../styles/features/session-preview.css';
import { createPortal } from 'preact/compat';
import { useId, useLayoutEffect, useRef, useState } from 'preact/hooks';
import { useStore } from '../app/context';
import { compactModelLabel } from '../domain/runtime';
import { overlayManager } from '../platform/overlay-manager';
import { Icon } from './Icon';
import { trapOverlayFocus } from './Overlay';
import {
  PREVIEW_LEAVE_GRACE_MS,
  type SessionPreviewMode,
  type SessionPreviewProps,
} from './session-preview-controller';
import { sessionRelativeTime, useSessionRowStatus } from './session-row';
import { useSessionExcerpt } from './useSessionExcerpt';

const PREVIEW_MIN_FLOATING_WIDTH = 670;
const PREVIEW_CARD_ID = 'sessionPreviewCard';

interface PreviewPositionInput {
  mode: SessionPreviewMode;
  anchorRect: Pick<DOMRect, 'top' | 'height'> | null;
  sidebarRect: Pick<DOMRect, 'right'> | null;
  cardSize: { width: number; height: number };
  viewport: { left: number; top: number; width: number; height: number };
}

export interface PreviewPosition {
  left: number;
  top: number;
}

const CARD_SIDE_GAP = 7;
const VIEWPORT_MARGIN_X = 12;
const VIEWPORT_MARGIN_TOP = 10;
const VIEWPORT_MARGIN_BOTTOM = 10;
const COMPOSER_CLEARANCE_HEIGHT = 660;
const COMPOSER_CLEARANCE = 134;
const ROW_TITLE_ALIGNMENT_OFFSET = 26;

/**
 * Places the preview card immediately to the right of the sidebar aligned near
 * the active row, clamped to the viewport. Returns null for narrow modal sheets
 * so CSS centers the sheet above the bottom safe area.
 */
export function computeSessionPreviewPosition({
  mode,
  anchorRect,
  sidebarRect,
  cardSize,
  viewport,
}: PreviewPositionInput): PreviewPosition | null {
  if (
    mode === 'modal' &&
    (viewport.width < PREVIEW_MIN_FLOATING_WIDTH || !anchorRect || !sidebarRect)
  )
    return null;
  if (!anchorRect || !sidebarRect) return null;

  const minLeft = viewport.left + VIEWPORT_MARGIN_X;
  const maxLeft = Math.max(
    minLeft,
    viewport.left + viewport.width - cardSize.width - VIEWPORT_MARGIN_X,
  );
  const left = Math.max(minLeft, Math.min(maxLeft, sidebarRect.right + CARD_SIDE_GAP));

  const minTop = viewport.top + VIEWPORT_MARGIN_TOP;
  const bottomClearance =
    viewport.height >= COMPOSER_CLEARANCE_HEIGHT ? COMPOSER_CLEARANCE : VIEWPORT_MARGIN_BOTTOM;
  const maxTopClear = viewport.top + viewport.height - cardSize.height - bottomClearance;
  const maxTopViewport = viewport.top + viewport.height - cardSize.height - VIEWPORT_MARGIN_BOTTOM;
  const maxTop = maxTopClear >= minTop ? maxTopClear : Math.max(minTop, maxTopViewport);
  const idealTop = anchorRect.top + anchorRect.height / 2 - ROW_TITLE_ALIGNMENT_OFFSET;
  const top = Math.max(minTop, Math.min(maxTop, idealTop));

  return { left: Math.round(left), top: Math.round(top) };
}

function formatExactActivity(date: Date): string {
  return new Intl.DateTimeFormat(undefined, {
    month: 'short',
    day: 'numeric',
    year: 'numeric',
    hour: 'numeric',
    minute: '2-digit',
  }).format(date);
}

/**
 * Lazy-loaded rich conversation preview for saved sidebar rows. Supports both
 * desktop floating previews (hover/keyboard focus) and explicit modal previews
 * opened from the row actions menu.
 */
export function SessionPreview(props: SessionPreviewProps) {
  const { controller, anchorEl, mode } = props;
  const store = useStore();
  const sidebar = anchorEl.closest('.sidebar');
  useLayoutEffect(
    () => () => {
      if (
        controller.active.peek()?.anchorEl === anchorEl &&
        controller.active.peek()?.mode === mode
      )
        controller.dismiss();
    },
    [
      controller,
      anchorEl,
      mode,
      store.activeSessionId.value,
      store.sidebarCollapsed.value,
      store.sidebarOpen.value,
      store.sidebarView.value,
      store.sidebarSearch.value,
      store.modal.value,
      store.authRequired.value,
    ],
  );
  const blocked =
    mode === 'hover' &&
    (!anchorEl.isConnected ||
      window.innerWidth < PREVIEW_MIN_FLOATING_WIDTH ||
      window.matchMedia('(hover: none), (pointer: coarse)').matches ||
      anchorEl.closest('[inert],[hidden],.collapsed,.is-reordering') ||
      sidebar?.querySelector('.is-dragging, .menu-open, [role="menu"]'));
  useLayoutEffect(() => {
    if (blocked) controller.dismiss();
  }, [controller, blocked]);
  return blocked ? null : <PreviewCard {...props} />;
}

function PreviewCard({ session, mode, anchorEl, returnFocusEl, controller }: SessionPreviewProps) {
  const store = useStore();
  const excerpt = useSessionExcerpt(session);
  const [showExact, setShowExact] = useState(false);
  const [position, setPosition] = useState<PreviewPosition | null>(null);
  const exactId = useId();
  const backdropRef = useRef<HTMLDivElement>(null);
  const cardRef = useRef<HTMLElement>(null);
  const closeBtnRef = useRef<HTMLButtonElement>(null);
  const overlayToken = useRef<symbol | null>(null);
  const restoreFocusOnRelease = useRef(true);
  const onClose = controller.dismiss;
  const isModal = mode === 'modal';

  useLayoutEffect(() => {
    if (isModal) return;
    const card = cardRef.current!;
    let timer: number | undefined;
    const hold = () => window.clearTimeout(timer);
    const leave = () => {
      hold();
      // Close this card only. Another row may already be counting down.
      timer = window.setTimeout(() => {
        controller.active.value = null;
      }, PREVIEW_LEAVE_GRACE_MS);
    };
    const events = new AbortController();
    const { signal } = events;
    document.addEventListener(
      'pointerdown',
      (event) => {
        if (!card.contains(event.target as Node)) onClose();
      },
      { capture: true, signal },
    );
    document.addEventListener('visibilitychange', onClose, { signal });
    window.addEventListener('resize', onClose, { signal });
    window.addEventListener('blur', onClose, { signal });
    anchorEl.closest('.sidebar')?.addEventListener('scroll', onClose, { capture: true, signal });
    anchorEl.addEventListener(
      'keydown',
      (event) => {
        if (event.key === 'ArrowRight' && !event.altKey && !event.metaKey && !event.ctrlKey) {
          event.preventDefault();
          card.querySelector('button')?.focus({ preventScroll: true });
        }
      },
      { signal },
    );
    for (const element of [anchorEl, card]) {
      element.addEventListener(
        'focusout',
        (event) => {
          const next = event.relatedTarget as Node | null;
          if (!card.contains(next) && !anchorEl.contains(next)) onClose();
        },
        { signal },
      );
      element.addEventListener('pointerenter', hold, { signal });
      element.addEventListener('pointerleave', leave, { signal });
      element.addEventListener('focusin', hold, { signal });
    }
    const button = anchorEl.querySelector('.session-btn');
    anchorEl.classList.add('is-previewing');
    button?.setAttribute('aria-describedby', PREVIEW_CARD_ID);
    return () => {
      events.abort();
      hold();
      anchorEl.classList.remove('is-previewing');
      button?.removeAttribute('aria-describedby');
    };
  }, [anchorEl, controller, isModal, onClose]);

  // Acquire the app overlay stack for explicit modal previews (touch / actions menu).
  useLayoutEffect(() => {
    if (!isModal) return;
    restoreFocusOnRelease.current = true;
    overlayToken.current = overlayManager.acquire(returnFocusEl, backdropRef.current);
    const frame = requestAnimationFrame(() => {
      if (cardRef.current?.contains(document.activeElement)) return;
      (closeBtnRef.current || cardRef.current)?.focus({ preventScroll: true });
    });
    return () => {
      cancelAnimationFrame(frame);
      if (overlayToken.current) {
        overlayManager.release(overlayToken.current, {
          restoreFocus: restoreFocusOnRelease.current,
        });
        overlayToken.current = null;
      }
    };
  }, [isModal, returnFocusEl]);

  // Catch Escape even if focus hasn't moved into the modal yet. Restore focus
  // only if the user interacted with the floating card, not on passive hover.
  useLayoutEffect(() => {
    const escape = (event: KeyboardEvent) => {
      if (
        event.key !== 'Escape' ||
        (overlayToken.current && !overlayManager.isTop(overlayToken.current))
      )
        return;
      event.preventDefault();
      event.stopPropagation();
      if (!isModal && cardRef.current?.contains(document.activeElement))
        anchorEl.querySelector<HTMLElement>('.session-btn')?.focus({ preventScroll: true });
      onClose();
    };
    window.addEventListener('keydown', escape, true);
    return () => window.removeEventListener('keydown', escape, true);
  }, [anchorEl, isModal, onClose]);

  // Resolve full session metadata only while this lazy preview is mounted:
  // sidebarSessionProjection strips activeModel, fileChangeSummary and messages.
  const fullSession = store.sessions.value.find((entry) => entry.id === session.id);
  const live = fullSession || session;

  const fullTitle =
    live.longTitle ||
    session.longTitle ||
    live.title ||
    session.title ||
    live.name ||
    session.name ||
    'New chat';

  const { needsInput, running, attentionLabel, fork, messageCount } = useSessionRowStatus(live);
  const tone = needsInput ? 'waiting' : running ? 'running' : 'unseen';
  const activityAt = live.lastMessageAt || session.lastMessageAt || live.created || session.created;
  const hasActivity = Number.isFinite(activityAt) && activityAt > 0;
  const activityDate =
    hasActivity && Number.isFinite(new Date(activityAt).getTime()) ? new Date(activityAt) : null;
  const relativeAge = activityDate ? sessionRelativeTime(activityAt) : '';
  const exactTimestamp = activityDate ? formatExactActivity(activityDate) : '';
  const exactLabel = exactTimestamp ? `Last activity: ${exactTimestamp}` : '';

  const messageLabel = `${messageCount} ${messageCount === 1 ? 'message' : 'messages'}`;

  const projectId = live.projectId ?? session.projectId;
  const project = projectId
    ? store.projects.value.find((entry) => entry.id === projectId)
    : undefined;
  const projectName = store.projectsEnabled.value
    ? project?.name || live.projectName || session.projectName || ''
    : '';

  const rawModel = session.activeModel || fullSession?.activeModel || '';
  const providerId = session.activeProvider || fullSession?.activeProvider || '';
  const modelInfo = rawModel ? store.runtime.modelFor(providerId, rawModel) : undefined;
  const modelLabel = rawModel ? compactModelLabel(modelInfo?.name || rawModel) : '';

  const loadedDiff =
    store.diff.value.sessionId === session.id && store.diff.value.files.length > 0
      ? store.diff.value.files
      : null;
  const diffSummary =
    (session.fileChangeSummary?.fileCount ? session.fileChangeSummary : undefined) ??
    fullSession?.fileChangeSummary ??
    session.fileChangeSummary;
  const diffFileCount = loadedDiff?.length ?? diffSummary?.fileCount ?? 0;
  const diffAdds =
    loadedDiff?.reduce((sum, file) => sum + (file.additions || 0), 0) ??
    diffSummary?.additions ??
    0;
  const diffDels =
    loadedDiff?.reduce((sum, file) => sum + (file.deletions || 0), 0) ??
    diffSummary?.deletions ??
    0;
  const hasDiff = diffFileCount > 0;
  const trimmedExcerpt = excerpt.trim();

  // Compute and maintain clamped viewport position when content or viewport changes.
  useLayoutEffect(() => {
    const place = () => {
      const card = cardRef.current;
      if (!card) return;
      const rect = card.getBoundingClientRect();
      const vv = window.visualViewport;
      const next = computeSessionPreviewPosition({
        mode,
        anchorRect: anchorEl?.isConnected ? anchorEl.getBoundingClientRect() : null,
        sidebarRect: anchorEl.closest('.sidebar')?.getBoundingClientRect() ?? null,
        cardSize: { width: rect.width || 354, height: rect.height },
        viewport: {
          left: vv?.offsetLeft || 0,
          top: vv?.offsetTop || 0,
          width: vv?.width || window.innerWidth,
          height: vv?.height || window.innerHeight,
        },
      });
      setPosition((previous) =>
        previous?.left === next?.left && previous?.top === next?.top ? previous : next,
      );
    };
    place();
    const resizeObserver = typeof ResizeObserver === 'function' ? new ResizeObserver(place) : null;
    if (cardRef.current) resizeObserver?.observe(cardRef.current);
    const vv = window.visualViewport;
    if (isModal) {
      window.addEventListener('resize', place);
      vv?.addEventListener('resize', place);
      vv?.addEventListener('scroll', place);
    }
    return () => {
      resizeObserver?.disconnect();
      if (isModal) {
        window.removeEventListener('resize', place);
        vv?.removeEventListener('resize', place);
        vv?.removeEventListener('scroll', place);
      }
    };
  }, [anchorEl, isModal, mode, session.id, showExact, trimmedExcerpt]);

  const dismissModal = () => {
    restoreFocusOnRelease.current = true;
    onClose();
  };

  const openChat = () => {
    restoreFocusOnRelease.current = false;
    onClose();
    void store.selectSession(session);
    store.sidebarOpen.value = false;
  };

  const isSheet = isModal && position === null;
  const cardStyle = position ? { left: `${position.left}px`, top: `${position.top}px` } : undefined;

  const card = (
    <section
      ref={cardRef}
      id={PREVIEW_CARD_ID}
      class={`session-preview ${isModal ? 'session-preview-modal' : ''} ${isSheet ? 'session-preview-sheet' : ''}`.trim()}
      style={cardStyle}
      role={isModal ? 'dialog' : 'region'}
      aria-modal={isModal || undefined}
      aria-label="Conversation preview"
      tabIndex={isModal ? -1 : undefined}
      onKeyDown={isModal ? trapOverlayFocus : undefined}
    >
      <div class="session-preview-copy">
        {attentionLabel && (
          <div class={`session-preview-state session-preview-state-${tone}`}>{attentionLabel}</div>
        )}
        <div class="session-preview-top">
          <h2>{fullTitle}</h2>
          {activityDate && (
            <button
              type="button"
              class="session-preview-when"
              aria-expanded={showExact}
              aria-controls={showExact ? exactId : undefined}
              aria-label={exactLabel}
              title={exactLabel}
              onClick={() => setShowExact((open) => !open)}
            >
              <time dateTime={activityDate.toISOString()}>{relativeAge}</time>
            </button>
          )}
        </div>
        {showExact && exactTimestamp && (
          <div id={exactId} class="session-preview-exact">
            {exactTimestamp}
          </div>
        )}
        {trimmedExcerpt && <p class="session-preview-excerpt">{trimmedExcerpt}</p>}
      </div>

      <div class="session-preview-facts">
        <div class="session-preview-fact">
          {projectName ? (
            <>
              <span class="session-preview-item">
                <Icon name="folder" />
                <span class="session-preview-value">{projectName}</span>
              </span>
              <span class="session-preview-pair">
                <Icon name="message-square-text" />
                <span>{messageLabel}</span>
              </span>
            </>
          ) : (
            <span class="session-preview-item">
              <Icon name="message-square-text" />
              <span class="session-preview-value">{messageLabel}</span>
            </span>
          )}
        </div>

        {(modelLabel || hasDiff) && (
          <div class="session-preview-fact">
            {modelLabel && (
              <span class="session-preview-item">
                <Icon name="bot" />
                <span class="session-preview-value">{modelLabel}</span>
              </span>
            )}
            {hasDiff && (
              <span class={modelLabel ? 'session-preview-pair' : 'session-preview-item'}>
                {!modelLabel && <Icon name="diff" />}
                <span>
                  {diffFileCount} {diffFileCount === 1 ? 'file' : 'files'}
                </span>
                {diffAdds > 0 && <span class="session-preview-plus">+{diffAdds}</span>}
                {diffDels > 0 && <span class="session-preview-minus">−{diffDels}</span>}
              </span>
            )}
          </div>
        )}

        {fork && (
          <div class="session-preview-fact">
            <span class="session-preview-item">
              <Icon name="fork" />
              <span class="session-preview-value">{fork}</span>
            </span>
          </div>
        )}
      </div>

      {isModal && (
        <div class="session-preview-actions">
          <button
            ref={closeBtnRef}
            type="button"
            class="session-preview-action"
            onClick={dismissModal}
          >
            Close
          </button>
          <button
            type="button"
            class="session-preview-action session-preview-action-primary"
            onClick={openChat}
          >
            Open chat
          </button>
        </div>
      )}
    </section>
  );

  const layer = isModal ? (
    <div
      ref={backdropRef}
      class={`session-preview-backdrop ${isSheet ? 'session-preview-backdrop-sheet' : ''}`.trim()}
      role="presentation"
      onPointerDown={(event) => {
        event.currentTarget.dataset.pointerInside = event.target === event.currentTarget ? '' : '1';
      }}
      onClick={(event) => {
        const startedInside = event.currentTarget.dataset.pointerInside === '1';
        delete event.currentTarget.dataset.pointerInside;
        if (
          !startedInside &&
          event.target === event.currentTarget &&
          overlayToken.current &&
          overlayManager.isTop(overlayToken.current)
        )
          dismissModal();
      }}
      onPointerCancel={(event) => {
        delete event.currentTarget.dataset.pointerInside;
      }}
    >
      {card}
    </div>
  ) : (
    card
  );

  return createPortal(layer, document.body);
}
