package serve

import (
	"slices"
	"testing"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/testutil"
	"github.com/term-llm/term-llm/internal/testutil/must"
	"github.com/term-llm/term-llm/internal/testutil/sessiontest"
)

type telegramResumeBoundaryBot struct {
	*fakeBotSender
	editIDs []int
}

func (b *telegramResumeBoundaryBot) Send(c tgbotapi.Chattable) (tgbotapi.Message, error) {
	if edit, ok := c.(tgbotapi.EditMessageTextConfig); ok {
		b.editIDs = append(b.editIDs, edit.MessageID)
	}
	return b.fakeBotSender.Send(c)
}

func TestStreamReplyContinuation_ResumesAfterClosedMessage(t *testing.T) {
	const chatID, closedID, newID = 42, 101, 102
	const sent, buffered, generated = "Déjà delivered.\n", "Buffered", " and finished."
	h := testutil.NewEngineHarness()
	h.Provider.AddTextResponse(generated)
	mgr, sess := newTestMgrAndSession(h)
	mgr.tickerInterval = time.Hour // Check final delivery without depending on live edits.
	mgr.store = sessiontest.New(t)
	ctx := t.Context()
	sess.meta = &session.Session{ID: session.NewID(), Provider: "mock", Model: "test", Origin: session.OriginTelegram}
	must.NoErr(t, mgr.store.Create(ctx, sess.meta))
	sess.history = []core.Message{core.UserText("Continue the story"), core.AssistantText(sent + buffered)}
	for _, msg := range sess.history {
		must.NoErr(t, mgr.store.AddMessage(ctx, sess.meta.ID, session.NewMessage(sess.meta.ID, msg, -1)))
	}
	must.NoErr(t, mgr.store.IncrementUserTurns(ctx, sess.meta.ID))

	// The prior process filled one Telegram message, leaving the next part
	// buffered but not yet delivered. Seed that boundary without live timers
	// or a long reply. The delivered text contains multibyte characters.
	resume := &telegramContinuation{
		Engine: &core.Continuation{
			Request:          core.Request{SessionID: sess.meta.ID, Messages: slices.Clone(sess.history), MaxTurns: 5},
			BaseMessageCount: 1,
			Turn:             1,
		},
		MessageID: closedID, MessageStart: len(sent), NeedNewMessage: true, Text: sent + buffered,
	}
	bot := &telegramResumeBoundaryBot{fakeBotSender: &fakeBotSender{nextID: newID}}
	must.NoErr(t, mgr.streamReplyContinuation(ctx, bot, sess, chatID, core.Message{}, nil, resume))

	if got, want := bot.allTexts(), []string{"⏳", buffered + generated}; !slices.Equal(got, want) {
		t.Errorf("Telegram delivery = %q, want %q", got, want)
	}
	if !slices.Equal(bot.editIDs, []int{newID}) {
		t.Errorf("edited message IDs = %v, want only the new message %d", bot.editIDs, newID)
	}
	msgs, err := mgr.store.GetMessages(ctx, sess.meta.ID, 0, 0)
	must.NoErr(t, err)
	var transcript []string
	for _, msg := range msgs {
		transcript = append(transcript, string(msg.Role)+": "+msg.TextContent)
	}
	if want := []string{"user: Continue the story", "assistant: " + sent + buffered, "assistant: " + generated}; !slices.Equal(transcript, want) {
		t.Errorf("durable transcript = %q, want %q", transcript, want)
	}
	meta, err := mgr.store.Get(ctx, sess.meta.ID)
	must.NoErr(t, err)
	if meta.UserTurns != 1 {
		t.Errorf("user turns = %d, want 1 after resuming the accepted turn", meta.UserTurns)
	}
}
