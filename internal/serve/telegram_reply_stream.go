package serve

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/llm/engine"
	"github.com/term-llm/term-llm/internal/session"
)

// telegramReplyStream owns the interrupt registration and bounded cleanup of
// one reply. A detached stream leaves the runtime stale until it is reset.
type telegramReplyStream struct {
	sess                    *telegramSession
	chatID                  int64
	cancel                  context.CancelFunc
	token, replyDone        chan struct{}
	stream                  core.Stream
	runnerDone              <-chan struct{}
	consumerDone, closeDone chan struct{}
	closeOnce               sync.Once
	detached                bool
}

func beginTelegramReplyStream(sess *telegramSession, chatID int64, cancel context.CancelFunc) *telegramReplyStream {
	r := &telegramReplyStream{sess: sess, chatID: chatID, cancel: cancel, token: make(chan struct{}), replyDone: make(chan struct{}), closeDone: make(chan struct{})}
	sess.cancelMu.Lock()
	sess.streamCancel = cancel
	sess.replyDone = r.replyDone
	sess.streamToken = r.token
	sess.cancelMu.Unlock()
	return r
}

func (r *telegramReplyStream) clear() {
	sess := r.sess
	sess.cancelMu.Lock()
	if sess.streamToken == r.token {
		sess.streamCancel = nil
		sess.replyDone = nil
		sess.streamEngine = nil
		sess.streamToken = nil
		sess.currentTask = ""
		sess.toolsRanNames = nil
		sess.streamProseLen.Store(0)
		sess.streamToolCnt.Store(0)
		sess.streamToolName.Store("")
	}
	sess.cancelMu.Unlock()
	close(r.replyDone)
}

func (r *telegramReplyStream) exposeRunnerDone(done <-chan struct{}) {
	r.sess.cancelMu.Lock()
	if r.sess.streamToken == r.token {
		r.sess.runnerDone = done
	}
	r.sess.cancelMu.Unlock()
}

func (r *telegramReplyStream) prepareConsumer() chan struct{} {
	consumerDone := make(chan struct{})
	r.consumerDone = consumerDone
	if r.runnerDone == nil {
		// Without a runner, runtime cleanup must still wait for both the
		// consumer and Close to stop using the direct engine stream.
		streamCleanupDone, closeDone := make(chan struct{}), r.closeDone
		go func() {
			<-consumerDone
			<-closeDone
			close(streamCleanupDone)
		}()
		r.exposeRunnerDone(streamCleanupDone)
	}
	return consumerDone
}

func (r *telegramReplyStream) waitForCleanup(ctx context.Context) bool {
	for _, done := range []<-chan struct{}{r.closeDone, r.consumerDone, r.runnerDone} {
		if done == nil {
			continue
		}
		select {
		case <-done:
		case <-ctx.Done():
			if !r.detached {
				r.detached = true
				r.sess.runtimeStale.Store(true)
				log.Printf("[telegram] stream for chat %d did not stop after cancellation; detaching and resetting runtime before reuse", r.chatID)
			}
			return false
		}
	}
	return true
}

func (r *telegramReplyStream) stopWithTimeout() bool {
	ctx, cancel := context.WithTimeout(context.Background(), telegramCleanupTimeout())
	defer cancel()
	r.cancel()
	startTelegramStreamClose(r.stream, r.closeDone, &r.closeOnce)
	return r.waitForCleanup(ctx)
}

func (r *telegramReplyStream) cleanup() {
	r.cancel()
	startTelegramStreamClose(r.stream, r.closeDone, &r.closeOnce)
	if !r.detached {
		ctx, cancel := context.WithTimeout(context.Background(), telegramCleanupTimeout())
		defer cancel()
		r.waitForCleanup(ctx)
	}
}

func (f *telegramReplyFinalizer) awaitStream(ctx, streamCtx context.Context, ticks <-chan time.Time, done <-chan error, watchdogTimedOut *atomic.Bool, watchdogTimeout time.Duration) error {
	for {
		select {
		case err := <-done:
			// A Recv error caused by a user interrupt is not a stream failure.
			if ctx.Err() == nil && !watchdogTimedOut.Load() && streamCtx.Err() != nil {
				return f.finishInterrupt(streamCtx)
			}
			return f.finishStream(ctx, streamCtx, err)
		case <-ticks:
			snapshot := f.events.Snapshot()
			f.presentation.renderTick(snapshot.Text, snapshot.ToolDisplay, snapshot.Phase)
		case <-streamCtx.Done():
			if ctx.Err() != nil {
				// Reconcile only after the stream and its callbacks have stopped.
				if f.stopStreamWithCleanupTimeout() {
					f.salvagePartialHistory(streamCtx, "AddMessage(assistant_shutdown_fallback)")
				}
				if f.manager.store != nil && f.sess.meta != nil {
					status := session.StatusInterrupted
					if ctx.Err() != context.Canceled {
						status = session.StatusError
					}
					f.manager.runStoreOpWithTimeout(f.sess.meta.ID, "UpdateStatus(done)", func(storeCtx context.Context) error {
						return f.manager.store.UpdateStatus(storeCtx, f.sess.meta.ID, status)
					})
				}
				return ctx.Err()
			}
			if watchdogTimedOut.Load() {
				var err error
				select {
				case err = <-done:
				default:
					err = fmt.Errorf("stream timed out: no events for %s", watchdogTimeout)
				}
				return f.finishStream(ctx, streamCtx, err)
			}
			return f.finishInterrupt(streamCtx)
		}
	}
}

func (f *telegramReplyFinalizer) finishStream(ctx, streamCtx context.Context, err error) error {
	var suspended *engine.SuspendedError
	if errors.As(err, &suspended) {
		return f.finishSuspension(ctx, suspended)
	}
	if err != nil {
		return f.finishStreamError(streamCtx, err)
	}
	return f.finishSuccess(ctx)
}
