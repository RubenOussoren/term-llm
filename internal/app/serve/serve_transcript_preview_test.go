package serve

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/llm/engine"
	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/testutil/must"
	"github.com/term-llm/term-llm/internal/testutil/webtest"
)

func TestTranscriptPreview(t *testing.T) {
	srv, store, sess := newTranscriptHandlerServer(t)
	path := "/v1/sessions/" + sess.ID + "/transcript/preview"
	check := func(want string) {
		t.Helper()
		rr := webtest.Serve(srv.handleSessionByID, httptest.NewRequest(http.MethodGet, path, nil))
		webtest.Status(t, rr, http.StatusOK, "preview")
		var got map[string]string
		must.NoErr(t, json.Unmarshal(rr.Body.Bytes(), &got), "decode preview")
		if len(got) != 1 || got["excerpt"] != want || rr.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("preview: %v, headers: %v", got, rr.Header())
		}
	}
	add := func(msg core.Message, tail bool) {
		t.Helper()
		m := session.NewMessage(sess.ID, msg, -1)
		m.CompactionTail = tail
		must.NoErr(t, store.AddMessage(t.Context(), sess.ID, m), "add message")
	}
	add(core.UserText("private prompt"), false)
	check("")
	add(core.AssistantText("earlier reply"), false)
	add(core.Message{Role: core.RoleAssistant, Parts: []core.Part{
		{Type: core.PartText, Text: " Visible\n reply", ReasoningContent: "hidden reasoning"},
		{Type: core.PartFile, Text: "attachment"},
		{Type: core.PartText, Text: "continued"},
	}}, false)
	add(core.AssistantText(engine.CompactionAckText), false)
	add(core.AssistantText("replayed text"), true)
	add(core.UserText("another prompt"), false)
	check("Visible reply continued")
	add(core.AssistantText("## Result\nThe **new** `preview` uses [plain text](https://example.org).\n```go\nreturn nil\n```"), false)
	check("Result: The new preview uses plain text. return nil")
	add(core.AssistantText(strings.Repeat("界", 220)), false)
	check(strings.Repeat("界", 199) + "…")
	add(core.AssistantText(strings.Repeat("a", 300<<10)), false)
	check("")
	webtest.Status(t, webtest.Serve(srv.handleSessionByID, httptest.NewRequest(http.MethodPost, path, nil)), 405, "POST")
	webtest.Status(t, webtest.Serve(srv.handleSessionByID, httptest.NewRequest(http.MethodGet, "/v1/sessions/missing/transcript/preview", nil)), 404, "missing")
}
