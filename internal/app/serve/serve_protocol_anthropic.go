package serve

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

func writeAnthropicError(w http.ResponseWriter, status int, errType, message string) {
	writeJSON(w, status, map[string]any{
		"type": "error",
		"error": map[string]any{
			"type":    errType,
			"message": message,
		},
	})
}

func writeAnthropicSSE(w io.Writer, eventType string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventType, b)
	return err
}

// anthropicMessagesFinalResponse builds the non-streaming Anthropic response body.
func anthropicMessagesFinalResponse(result serveRunResult, model string) map[string]any {
	content := []map[string]any{}
	if result.Text.Len() > 0 {
		content = append(content, map[string]any{
			"type": "text",
			"text": result.Text.String(),
		})
	}
	for _, call := range result.ToolCalls {
		var input any
		if err := json.Unmarshal(call.Arguments, &input); err != nil {
			input = map[string]any{}
		}
		content = append(content, map[string]any{
			"type":  "tool_use",
			"id":    call.ID,
			"name":  call.Name,
			"input": input,
		})
	}
	stopReason := "end_turn"
	if len(result.ToolCalls) > 0 {
		stopReason = "tool_use"
	}
	return map[string]any{
		"id":            "msg_" + randomSuffix(),
		"type":          "message",
		"role":          "assistant",
		"content":       content,
		"model":         model,
		"stop_reason":   stopReason,
		"stop_sequence": nil,
		"usage": map[string]any{
			"input_tokens":                result.Usage.InputTokens,
			"output_tokens":               result.Usage.OutputTokens,
			"cache_creation_input_tokens": result.Usage.CacheWriteTokens,
			"cache_read_input_tokens":     result.Usage.CachedInputTokens,
		},
	}
}
