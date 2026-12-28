package opencompat

import (
	"context"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestXAIStreamStandard_OrdersMixedChoiceEvents(t *testing.T) {
	// A single choice can carry both a delta and a message. Only the delta's
	// tools are accumulated, but both contribute text, reasoning, and tags.
	const body = `data: {"choices":[{"delta":{"content":"<has_function","reasoning":"delta reasoning","tool_calls":[{"index":0,"id":"call-1","function":{"name":"lookup","arguments":"{\"query\":"}}]},"message":{"content":"_call>shown<","reasoning_content":"message reasoning","tool_calls":[{"index":1,"id":"ignored","function":{"name":"ignore","arguments":"{}"}}]}}],"usage":{"prompt_tokens":1}}

event: error
data: malformed JSON

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"term\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"prompt_tokens_details":{"cached_tokens":3},"completion_tokens":5,"completion_tokens_details":{"reasoning_tokens":2},"total_tokens":15}}

`
	old := defaultHTTPClient
	t.Cleanup(func() { defaultHTTPClient = old })
	defaultHTTPClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	provider := &XAIProvider{baseURL: "https://example.test/v1", apiKey: "key", model: "grok-test"}
	s, err := provider.Stream(context.Background(), Request{Messages: []Message{UserText("hello")}})
	must.NoErr(t, err)
	defer s.Close()

	want := []Event{
		{Type: EventReasoningDelta, Text: "delta reasoning", ReasoningKind: ReasoningKindRaw},
		{Type: EventTextDelta, Text: "shown"},
		{Type: EventReasoningDelta, Text: "message reasoning", ReasoningKind: ReasoningKindRaw},
		{Type: EventTextDelta, Text: "<"},
		{Type: EventToolCall, Tool: &ToolCall{ID: "call-1", Name: "lookup", Arguments: []byte(`{"query":"term"}`)}},
		{Type: EventUsage, Use: &Usage{
			InputTokens: 7, OutputTokens: 5, CachedInputTokens: 3,
			ProviderRawInputTokens: 10, ProviderTotalTokens: 15, ReasoningTokens: 2,
		}},
		{Type: EventDone, TerminationReason: "tool_calls"},
	}
	for i, expected := range want {
		got, err := s.Recv()
		must.NoErr(t, err)
		if !reflect.DeepEqual(got, expected) {
			t.Fatalf("event %d: got %#v, want %#v", i, got, expected)
		}
	}
	if extra, err := s.Recv(); err != io.EOF {
		t.Fatalf("after done: got event %s, error %v; want EOF", extra.Type, err)
	}
}
