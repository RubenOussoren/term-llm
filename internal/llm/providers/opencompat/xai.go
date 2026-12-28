package opencompat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/term-llm/term-llm/internal/config"
	"github.com/term-llm/term-llm/internal/llm/core/stream"
	"github.com/term-llm/term-llm/internal/providerhttp"
	"github.com/term-llm/term-llm/internal/proxyclient"
	"github.com/term-llm/term-llm/internal/runtimeoutput"
)

const (
	xaiBaseURL = "https://api.x.ai/v1"
)

// XAIProvider implements Provider for the xAI (Grok) API.
// Uses OpenAI-compatible chat completions for tool calling,
// and the Responses API for native web/X search.
type XAIProvider struct {
	apiKey            string
	model             string
	baseURL           string
	configuredHeaders map[string]string
}

// NewXAIProvider creates a new xAI provider.
func NewXAIProvider(apiKey, model string) *XAIProvider {
	if model == "" {
		model = config.DefaultProviderModel("xai")
	}
	return &XAIProvider{
		apiKey:  apiKey,
		model:   model,
		baseURL: xaiBaseURL,
	}
}

func (p *XAIProvider) Name() string {
	return fmt.Sprintf("xAI (%s)", p.model)
}

func (p *XAIProvider) Credential() string {
	return "api_key"
}

func (p *XAIProvider) Capabilities() Capabilities {
	return Capabilities{
		NativeWebSearch:    true,
		NativeWebFetch:     false,
		ToolCalls:          true,
		SupportsToolChoice: true,
	}
}

func (p *XAIProvider) Stream(ctx context.Context, req Request) (Stream, error) {
	req.MaxOutputTokens = ClampOutputTokens(req.MaxOutputTokens, chooseModel(req.Model, p.model))
	if req.Search {
		return p.streamWithSearch(ctx, req)
	}
	return p.streamStandard(ctx, req)
}

// streamStandard uses the OpenAI-compatible chat completions endpoint.
func (p *XAIProvider) streamStandard(ctx context.Context, req Request) (Stream, error) {
	messages := buildCompatMessages(req.Messages)
	if len(messages) == 0 {
		return nil, fmt.Errorf("no messages provided")
	}

	tools, err := buildCompatTools(req.Tools)
	if err != nil {
		return nil, err
	}

	chatReq := oaiChatRequest{
		Model:         chooseModel(req.Model, p.model),
		Messages:      messages,
		Tools:         tools,
		Stream:        true,
		StreamOptions: &oaiStreamOptions{IncludeUsage: true},
	}

	if req.ToolChoice.Mode != "" {
		chatReq.ToolChoice = buildCompatToolChoice(req.ToolChoice)
	}
	if len(tools) > 0 {
		chatReq.ParallelToolCalls = boolPtr(req.ParallelToolCalls)
	}
	if req.TemperatureSet || req.Temperature != 0 {
		v := float64(req.Temperature)
		chatReq.Temperature = &v
	}
	if req.TopPSet || req.TopP != 0 {
		v := float64(req.TopP)
		chatReq.TopP = &v
	}
	if req.MaxOutputTokens > 0 {
		v := req.MaxOutputTokens
		chatReq.MaxTokens = &v
	}

	if req.Debug {
		runtimeoutput.Printf("=== DEBUG: xAI Stream Request ===\nProvider: %s\nURL: %s/chat/completions\nMessages: %d\nTools: %d\n=================================\n", p.Name(), p.baseURL, len(messages), len(tools))
	}

	resp, err := p.makeChatRequest(ctx, chatReq)
	if err != nil {
		return nil, fmt.Errorf("xAI API request failed: %w", err)
	}

	if resp.StatusCode != 200 {
		return nil, newOpenAICompatStatusErrorFromResponse("xAI", resp)
	}

	return newEventStreamWithCancelHook(ctx, func() { _ = resp.Body.Close() }, func(_ context.Context, send eventSender) (retErr error) {
		defer resp.Body.Close()

		decoder := newSSEDecoder(stream.LimitStalls(resp.Body, "xAI SSE"), sseDecoderOptions{RequireDone: false, Transport: "xAI SSE"})
		state := xaiChatStreamState{send: send, tools: newCompatToolState(), tags: newXAITagStripper()}
		defer func() {
			if retErr != nil && state.termination.raw != "" {
				retErr = &terminationError{err: retErr, reason: state.termination.raw}
			}
		}()
		skippedJSONChunks := 0
		for {
			eventType, data, err := decoder.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return fmt.Errorf("xAI streaming error: %w", err)
			}
			var chunk oaiChatResponse
			if err := json.Unmarshal(data, &chunk); err != nil {
				skippedJSONChunks++
				if req.DebugRaw {
					DebugRawSection(req.DebugRaw, "xAI SSE Skipped JSON Chunk", fmt.Sprintf("skipped_chunks: %d\nerror: %v\ndata:\n%s", skippedJSONChunks, err, string(data)))
				}
				continue
			}
			if err := state.consumeChunk(eventType, &chunk); err != nil {
				return err
			}
		}
		if skippedJSONChunks > 0 && req.DebugRaw {
			DebugRawSection(req.DebugRaw, "xAI SSE Skipped JSON Summary", fmt.Sprintf("skipped_chunks: %d", skippedJSONChunks))
		}
		return state.finish(req.MaxOutputTokens)
	}), nil
}

type xaiChatStreamState struct {
	send           eventSender
	tools          *compatToolState
	tags           *xaiTagStripper
	lastUsage      *Usage
	termination    ChatTermination
	sawVisibleText bool
}

func (s *xaiChatStreamState) consumeChunk(eventType string, chunk *oaiChatResponse) error {
	if chunk.Error != nil {
		return fmt.Errorf("xAI API error: %s", chunk.Error.Message)
	}
	if eventType == "error" {
		return fmt.Errorf("xAI API error: unknown error")
	}
	if usage := chunk.Usage; usage != nil {
		cached := usage.PromptTokensDetails.CachedTokens
		s.lastUsage = &Usage{
			// xAI prompt_tokens includes cached tokens; report them separately.
			InputTokens:            usage.PromptTokens - cached,
			OutputTokens:           usage.CompletionTokens,
			CachedInputTokens:      cached,
			ProviderRawInputTokens: usage.PromptTokens,
			ProviderTotalTokens:    usage.TotalTokens,
			ReasoningTokens:        usage.CompletionTokensDetails.ReasoningTokens,
		}
	}
	for _, choice := range chunk.Choices {
		s.termination.ObserveFinish(choice.FinishReason)
		if err := s.emitMessage(choice.Delta); err != nil {
			return err
		}
		// Only deltas contribute tool calls, even if a choice also has a message.
		if choice.Delta != nil && len(choice.Delta.ToolCalls) > 0 {
			s.tools.Add(choice.Delta.ToolCalls)
		}
		if err := s.emitMessage(choice.Message); err != nil {
			return err
		}
	}
	return nil
}

func (s *xaiChatStreamState) emitMessage(message *oaiMessage) error {
	if message == nil {
		return nil
	}
	content, reasoning := s.termination.ObserveMessage(message)
	if content != "" && !isLeadingReasoningWhitespaceArtifact(content, reasoning, s.sawVisibleText) {
		if text := s.tags.Add(content); text != "" {
			// Count only text released by the tag stripper, not raw or buffered content.
			s.sawVisibleText = s.sawVisibleText || hasVisibleTextDelta(text)
			if err := s.send.Send(Event{Type: EventTextDelta, Text: text}); err != nil {
				return err
			}
		}
	}
	if reasoning != "" {
		return s.send.Send(Event{Type: EventReasoningDelta, Text: reasoning, ReasoningKind: ReasoningKindRaw})
	}
	return nil
}

func (s *xaiChatStreamState) finish(maxOutputTokens int) error {
	// Flush pending text first, but don't count a dangling tag prefix as visible output.
	if remaining := s.tags.Flush(); remaining != "" {
		if err := s.send.Send(Event{Type: EventTextDelta, Text: remaining}); err != nil {
			return err
		}
	}
	hasTools := len(s.tools.order) > 0
	truncated := s.termination.sawLength && (hasTools || !s.sawVisibleText)
	if !truncated {
		for _, call := range s.tools.Calls() {
			if err := s.send.Send(Event{Type: EventToolCall, Tool: &call}); err != nil {
				return err
			}
		}
	}
	if err := emitCompatUsage(s.send, s.lastUsage); err != nil {
		return err
	}
	if truncated {
		return &OutputLimitError{Provider: "xAI", Limit: maxOutputTokens, TruncTool: hasTools}
	}
	return s.send.Send(Event{Type: EventDone, TerminationReason: s.termination.Reason()})
}

// streamWithSearch uses the xAI Responses API for native web and X search.
func (p *XAIProvider) streamWithSearch(ctx context.Context, req Request) (Stream, error) {
	input := buildXAIInput(req.Messages)
	if len(input) == 0 {
		return nil, fmt.Errorf("no messages provided")
	}

	// Build search tools - include both web_search and x_search
	tools := []xaiResponsesTool{
		{Type: "web_search"},
		{Type: "x_search"},
	}

	responsesReq := xaiResponsesRequest{
		Model:  chooseModel(req.Model, p.model),
		Input:  input,
		Tools:  tools,
		Stream: true,
	}

	if req.Debug {
		runtimeoutput.Printf("=== DEBUG: xAI Responses API Request ===\nProvider: %s\nURL: %s/responses\nInput items: %d\nTools: web_search, x_search\n========================================\n", p.Name(), p.baseURL, len(input))
	}

	resp, err := p.makeResponsesRequest(ctx, responsesReq)
	if err != nil {
		return nil, fmt.Errorf("xAI Responses API request failed: %w", err)
	}

	if resp.StatusCode != 200 {
		return nil, newHTTPStatusErrorMessageFromResponsef(resp, "xAI Responses API error (status %d): %s")
	}

	return newEventStreamWithCancelHook(ctx, func() { _ = resp.Body.Close() }, func(ctx context.Context, send eventSender) error {
		defer resp.Body.Close()

		decoder := newSSEDecoder(stream.LimitStalls(resp.Body, "xAI Responses SSE"), sseDecoderOptions{RequireDone: false, Transport: "xAI Responses SSE"})

		var lastUsage *Usage
		var searchStarted bool
		skippedJSONChunks := 0

		for {
			_, data, err := decoder.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return fmt.Errorf("xAI Responses streaming error: %w", err)
			}

			var event xaiResponsesEvent
			if err := json.Unmarshal(data, &event); err != nil {
				skippedJSONChunks++
				if req.DebugRaw {
					DebugRawSection(req.DebugRaw, "xAI Responses SSE Skipped JSON Chunk", fmt.Sprintf("skipped_chunks: %d\nerror: %v\ndata:\n%s", skippedJSONChunks, err, string(data)))
				}
				continue
			}

			switch event.Type {
			case "response.output_item.added":
				// Check if this is a search tool being invoked
				if event.Item != nil && (event.Item.Type == "web_search_call" || event.Item.Type == "x_search_call") {
					if !searchStarted {
						searchStarted = true
						if err := send.Send(Event{Type: EventToolExecStart, ToolName: event.Item.Type}); err != nil {
							return err
						}
					}
				}

			case "response.output_item.done":
				// Search tool completed
				if event.Item != nil && (event.Item.Type == "web_search_call" || event.Item.Type == "x_search_call") {
					if err := send.Send(Event{Type: EventToolExecEnd, ToolName: event.Item.Type}); err != nil {
						return err
					}
				}

			case "response.output_text.delta":
				if event.Delta != "" {
					if err := send.Send(Event{Type: EventTextDelta, Text: event.Delta}); err != nil {
						return err
					}
				}

			case "response.completed":
				if event.Response != nil && event.Response.Usage != nil {
					lastUsage = &Usage{
						InputTokens:  event.Response.Usage.InputTokens,
						OutputTokens: event.Response.Usage.OutputTokens,
					}
				}

			case "error":
				return fmt.Errorf("xAI Responses API error: %s", event.Error)
			}
		}

		if skippedJSONChunks > 0 && req.DebugRaw {
			DebugRawSection(req.DebugRaw, "xAI Responses SSE Skipped JSON Summary", fmt.Sprintf("skipped_chunks: %d", skippedJSONChunks))
		}

		if lastUsage != nil {
			if err := send.Send(Event{Type: EventUsage, Use: lastUsage}); err != nil {
				return err
			}
		}
		return send.Send(Event{Type: EventDone})
	}), nil
}

func (p *XAIProvider) makeChatRequest(ctx context.Context, req oaiChatRequest) (*http.Response, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	return p.makeHTTPRequest(ctx, p.baseURL+"/chat/completions", body)
}

func (p *XAIProvider) makeResponsesRequest(ctx context.Context, req xaiResponsesRequest) (*http.Response, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	return p.makeHTTPRequest(ctx, p.baseURL+"/responses", body)
}

func (p *XAIProvider) makeHTTPRequest(ctx context.Context, url string, body []byte) (*http.Response, error) {
	httpReq, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)
	return p.doRequest(httpReq)
}

// SetConfiguredHeaders installs extras for xAI inference and discovery.
func (p *XAIProvider) SetConfiguredHeaders(headers map[string]string) error {
	normalized, err := providerhttp.NormalizeHeaders(headers, "Authorization", "Content-Type", "Accept")
	if err == nil {
		p.configuredHeaders = normalized
	}
	return err
}

func (p *XAIProvider) doRequest(req *http.Request) (*http.Response, error) {
	client := httpClient()
	if _, bound := proxyclient.Lookup(req.URL.String()); !bound {
		client = providerhttp.WithHeaders(client, p.baseURL, false, p.configuredHeaders)
	}
	return proxyclient.Do(client, req)
}

// ListModels returns available models from the xAI API.
func (p *XAIProvider) ListModels(ctx context.Context) ([]ModelInfo, error) {
	httpReq, err := http.NewRequestWithContext(ctx, "GET", p.baseURL+"/models", nil)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)

	resp, err := p.doRequest(httpReq)
	if err != nil {
		return nil, fmt.Errorf("failed to list models: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	if resp.StatusCode != 200 {
		return nil, newHTTPStatusError("xAI", resp, body)
	}

	// Decode only the metadata used here. xAI pricing is not part of the
	// shared OpenAI-compatible schema and may be an array rather than an object.
	var modelsResp struct {
		Data []struct {
			ID      string `json:"id"`
			Created int64  `json:"created"`
			OwnedBy string `json:"owned_by"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &modelsResp); err != nil {
		return nil, fmt.Errorf("failed to parse models response: %w", err)
	}

	models := make([]ModelInfo, len(modelsResp.Data))
	for i, m := range modelsResp.Data {
		models[i] = ModelInfo{
			ID:         m.ID,
			Created:    m.Created,
			OwnedBy:    m.OwnedBy,
			InputLimit: InputLimitForModel(m.ID),
		}
	}
	return models, nil
}

// xAI Responses API types

type xaiResponsesRequest struct {
	Model       string              `json:"model"`
	Input       []xaiResponsesInput `json:"input"`
	Tools       []xaiResponsesTool  `json:"tools,omitempty"`
	Stream      bool                `json:"stream,omitempty"`
	Temperature *float64            `json:"temperature,omitempty"`
}

type xaiResponsesInput struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type xaiResponsesTool struct {
	Type string `json:"type"` // "web_search" or "x_search"
}

type xaiResponsesEvent struct {
	Type     string                  `json:"type"`
	Delta    string                  `json:"delta,omitempty"`
	Item     *xaiResponsesItem       `json:"item,omitempty"`
	Response *xaiResponsesCompletion `json:"response,omitempty"`
	Error    string                  `json:"error,omitempty"`
}

type xaiResponsesItem struct {
	Type string `json:"type"`
	ID   string `json:"id,omitempty"`
}

type xaiResponsesCompletion struct {
	Usage *xaiResponsesUsage `json:"usage,omitempty"`
}

type xaiResponsesUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

func buildXAIInput(messages []Message) []xaiResponsesInput {
	var result []xaiResponsesInput
	for _, msg := range messages {
		var text string
		for _, part := range msg.Parts {
			if part.Type == PartText || part.Type == PartFile {
				text += part.Text
			}
		}
		if text == "" {
			continue
		}
		role := string(msg.Role)
		if role == "tool" {
			role = "user" // Responses API doesn't have tool role, use user
		}
		result = append(result, xaiResponsesInput{
			Role:    role,
			Content: text,
		})
	}
	return result
}

// xaiTagStripper buffers streaming content to strip xAI internal tags
// that may be split across multiple stream chunks.
type xaiTagStripper struct {
	buffer string
	tags   []string
}

func newXAITagStripper() *xaiTagStripper {
	return &xaiTagStripper{
		tags: []string{
			"<has_function_call>",
			"</has_function_call>",
			"<xai:function_call>",
			"</xai:function_call>",
		},
	}
}

// Add adds content to the buffer and returns any content safe to emit.
// Content is held back if it might be the start of a tag.
func (s *xaiTagStripper) Add(content string) string {
	s.buffer += content

	// Strip any complete tags
	for _, tag := range s.tags {
		s.buffer = strings.ReplaceAll(s.buffer, tag, "")
	}

	// Find the longest potential tag prefix at the end of the buffer
	holdBack := 0
	for _, tag := range s.tags {
		for i := 1; i < len(tag) && i <= len(s.buffer); i++ {
			suffix := s.buffer[len(s.buffer)-i:]
			if strings.HasPrefix(tag, suffix) {
				if i > holdBack {
					holdBack = i
				}
			}
		}
	}

	// Emit everything except potential tag prefix
	if holdBack >= len(s.buffer) {
		return ""
	}
	emit := s.buffer[:len(s.buffer)-holdBack]
	s.buffer = s.buffer[len(s.buffer)-holdBack:]
	return emit
}

// Flush returns any remaining buffered content.
func (s *xaiTagStripper) Flush() string {
	result := s.buffer
	s.buffer = ""
	// Final strip in case buffer contains partial tag that never completed
	for _, tag := range s.tags {
		result = strings.ReplaceAll(result, tag, "")
	}
	return result
}

// SetBaseURL overrides the xAI API root.
func (p *XAIProvider) SetBaseURL(baseURL string) {
	if strings.TrimSpace(baseURL) != "" {
		p.baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	}
}
