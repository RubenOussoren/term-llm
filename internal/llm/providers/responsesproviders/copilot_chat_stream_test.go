package responsesproviders

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestCopilotChatStreamToolFinalization(t *testing.T) {
	const callStart = `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_0","function":{"name":"lookup","arguments":"{\"key\":"}}]}}],"usage":{"prompt_tokens":10}}` + "\n\n"
	const callFinish = `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"7}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n"
	const lateUsage = `data: {"choices":[],"usage":{"prompt_tokens":13,"prompt_tokens_details":{"cached_tokens":4},"completion_tokens":5,"total_tokens":18}}` + "\n\n"

	for _, tc := range []struct {
		name      string
		extraCall string
		wantErr   string
	}{
		{name: "complete tool call"},
		{
			name:      "second call missing its name",
			extraCall: `data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_1","function":{"arguments":"{}"}}]}}]}` + "\n\n",
			wantErr:   "missing tool name",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Copilot Chat Completions permits EOF without a [DONE] sentinel.
			setCopilotCatalogTransport(t, func(*http.Request) (*http.Response, error) {
				body := callStart + tc.extraCall + callFinish + lateUsage
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			p := &CopilotProvider{apiBaseURL: "https://example.invalid"}
			s, err := p.streamChatCompletions(t.Context(), Request{Messages: []Message{UserText("hello")}}, "gpt-4.1")
			must.NoErr(t, err)
			defer s.Close()

			recv := func(want EventType) Event {
				t.Helper()
				event, err := s.Recv()
				must.NoErr(t, err)
				if event.Type != want {
					t.Fatalf("event = %v (error: %v), want %v", event.Type, event.Err, want)
				}
				return event
			}
			if tc.wantErr == "" {
				call := recv(EventToolCall).Tool
				if call == nil || call.ID != "call_0" || call.Name != "lookup" || string(call.Arguments) != `{"key":7}` {
					t.Fatalf("unexpected assembled tool call: %+v", call)
				}
			}
			// Even when a sibling tool call is invalid, preserve final usage but do not publish any calls.
			usage := recv(EventUsage).Use
			if usage == nil || usage.InputTokens != 9 || usage.CachedInputTokens != 4 || usage.OutputTokens != 5 ||
				usage.ProviderRawInputTokens != 13 || usage.ProviderTotalTokens != 18 {
				t.Fatalf("unexpected final usage: %+v", usage)
			}
			if tc.wantErr != "" {
				if err := recv(EventError).Err; err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("stream error = %v, want %q", err, tc.wantErr)
				}
			} else if got := recv(EventDone).TerminationReason; got != "tool_calls" {
				t.Fatalf("termination reason = %q, want tool_calls", got)
			}
			if event, err := s.Recv(); err != io.EOF {
				t.Fatalf("after terminal event got %v, %v; want EOF", event.Type, err)
			}
		})
	}
}
