package serve

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/testutil"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestHandleMessage_SteeringPastFinalBoundaryStartsNewTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		h := testutil.NewEngineHarness()
		h.Provider.AddTextResponse("first answer").AddTextResponse("follow-up answer")
		mgr, sess := newTestMgrAndSession(h)
		mgr.sessions[42] = sess
		mgr.allowedUserIDs = map[int64]struct{}{7: {}}
		mgr.interruptGracePeriod = time.Millisecond
		bot := &fakeBotSender{}
		must.NoErr(t, mgr.streamReply(ctx, bot, sess, 42, core.UserText("first request")), "stream first reply")

		// The engine is past its final boundary, but the Telegram reply still
		// looks active (for example, while delivering its final message).
		cancelled := false
		sess.streamCancel = func() { cancelled = true }
		sess.replyDone = make(chan struct{})
		msg := &tgbotapi.Message{
			From: &tgbotapi.User{ID: 7},
			Chat: &tgbotapi.Chat{ID: 42},
			Text: "please include an example",
		}
		admission := mgr.admitMessage(msg)
		mgr.handleMessageWithAdmission(ctx, bot, msg, admission)

		if cancelled {
			t.Error("steering should not cancel an already finished engine run")
		}
		if got := bot.lastText(); got != "follow-up answer" {
			t.Errorf("last reply = %q, want follow-up answer", got)
		}
		select {
		case <-admission.done:
		default:
			t.Error("follow-up did not release admission")
		}
	})
}
