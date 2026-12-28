package wire

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/term-llm/term-llm/internal/app/uploads"
	"github.com/term-llm/term-llm/internal/llm/core"
)

// AnthropicMessagesRequest is the request body for the Messages API.
type AnthropicMessagesRequest struct {
	Model       string             `json:"model"`
	MaxTokens   int                `json:"max_tokens"`
	Messages    []AnthropicMessage `json:"messages"`
	System      json.RawMessage    `json:"system,omitempty"`
	Tools       []anthropicToolDef `json:"tools,omitempty"`
	ToolChoice  json.RawMessage    `json:"tool_choice,omitempty"`
	Stream      bool               `json:"stream,omitempty"`
	Temperature *float32           `json:"temperature,omitempty"`
	TopP        *float32           `json:"top_p,omitempty"`
	Metadata    json.RawMessage    `json:"metadata,omitempty"`
}

// AnthropicMessage accepts either a text string or a list of content blocks.
type AnthropicMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type anthropicContentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
	Source    *struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type"`
		Data      string `json:"data"`
	} `json:"source,omitempty"`
}

type anthropicToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"input_schema"`
}

// ParseAnthropicMessages converts Anthropic-format messages to core.Message.
func ParseAnthropicMessages(msgs []AnthropicMessage) ([]core.Message, error) {
	result := make([]core.Message, 0, len(msgs))
	for _, msg := range msgs {
		role := core.Role(strings.ToLower(strings.TrimSpace(msg.Role)))
		parts, toolParts, err := parseAnthropicMessageParts(role, msg.Content)
		if err != nil {
			return nil, err
		}
		if len(toolParts) > 0 {
			result = append(result, core.Message{Role: core.RoleTool, Parts: toolParts})
		}
		if len(parts) == 0 {
			continue
		}
		// Validate the role after decoding so empty block arrays are ignored
		// and content errors take precedence over unsupported roles.
		if role != core.RoleUser && role != core.RoleAssistant {
			return nil, fmt.Errorf("unsupported message role: %s", role)
		}
		result = append(result, core.Message{Role: role, Parts: parts})
	}
	return result, nil
}

// Only a user message can produce separate tool parts, which precede its user parts.
func parseAnthropicMessageParts(role core.Role, content json.RawMessage) ([]core.Part, []core.Part, error) {
	// Shorthand always produces a text part, even for an empty string or null.
	var text string
	if json.Unmarshal(content, &text) == nil {
		return []core.Part{{Type: core.PartText, Text: text}}, nil, nil
	}
	var blocks []anthropicContentBlock
	if json.Unmarshal(content, &blocks) != nil {
		return nil, nil, fmt.Errorf("invalid content for %s message", role)
	}

	var parts, toolParts []core.Part
	attachmentCount := 0
	for _, block := range blocks {
		var part core.Part
		switch block.Type {
		case "text":
			if block.Text == "" {
				continue
			}
			part = core.Part{Type: core.PartText, Text: block.Text}
		case "image":
			attachmentCount++
			image, err := parseAnthropicImagePart(&block, attachmentCount)
			if err != nil {
				return nil, nil, err
			}
			part = image
		case "tool_use":
			args := block.Input
			if len(args) == 0 {
				args = json.RawMessage("{}")
			}
			part = core.Part{Type: core.PartToolCall, ToolCall: &core.ToolCall{
				ID: block.ID, Name: block.Name, Arguments: args,
			}}
		case "tool_result":
			part = core.Part{Type: core.PartToolResult, ToolResult: &core.ToolResult{
				ID: block.ToolUseID, Content: parseAnthropicToolResultText(block.Content), IsError: block.IsError,
			}}
			if role == core.RoleUser {
				toolParts = append(toolParts, part)
				continue
			}
		default:
			continue
		}
		parts = append(parts, part)
	}
	return parts, toolParts, nil
}

func parseAnthropicImagePart(block *anthropicContentBlock, attachmentCount int) (core.Part, error) {
	if block.Source == nil || strings.TrimSpace(block.Source.Data) == "" {
		return core.Part{}, fmt.Errorf("image attachment source is required")
	}
	mediaType := strings.ToLower(strings.TrimSpace(block.Source.MediaType))
	if !uploads.IsLLMImageType(mediaType) {
		return core.Part{}, fmt.Errorf("unsupported attachment type %q for image", mediaType)
	}
	if attachmentCount > uploads.MaxAttachments {
		return core.Part{}, fmt.Errorf("too many attachments (max %d)", uploads.MaxAttachments)
	}
	raw, err := uploads.DecodeFile("image", block.Source.Data)
	if err != nil {
		return core.Part{}, fmt.Errorf("decode image attachment: %w", err)
	}
	filename := uploads.FilenameForMediaType("image", mediaType)
	path, err := uploads.SaveBytes(filename, raw)
	if err != nil {
		return core.Part{}, fmt.Errorf("save image attachment: %w", err)
	}
	return core.Part{
		Type:      core.PartImage,
		ImageData: &core.ToolImageData{MediaType: mediaType, Base64: block.Source.Data},
		ImagePath: path,
	}, nil
}

func parseAnthropicToolResultText(content json.RawMessage) string {
	if len(content) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(content, &text) == nil {
		return text
	}
	var blocks []anthropicContentBlock
	if json.Unmarshal(content, &blocks) != nil {
		return ""
	}
	var b strings.Builder
	for _, block := range blocks {
		if block.Type == "text" {
			b.WriteString(block.Text)
		}
	}
	return b.String()
}

// ParseAnthropicSystem extracts system text from the system field (string or array).
func ParseAnthropicSystem(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &blocks); err == nil {
		var b strings.Builder
		for _, bl := range blocks {
			if bl.Type == "text" {
				b.WriteString(bl.Text)
			}
		}
		return b.String()
	}
	return ""
}

// ToolSpecs converts Anthropic tool definitions to core.ToolSpec.
// This allows clients (e.g. Claude Code) to pass their own tool definitions
// through to the backend model.
func (r *AnthropicMessagesRequest) ToolSpecs() []core.ToolSpec {
	tools := r.Tools
	specs := make([]core.ToolSpec, 0, len(tools))
	for _, t := range tools {
		if t.Name == "" {
			continue
		}
		specs = append(specs, core.ToolSpec{
			Name:        t.Name,
			Description: t.Description,
			Schema:      t.InputSchema,
		})
	}
	return specs
}

// RequestedToolNames returns the set of server tool names requested by the client.
func (r *AnthropicMessagesRequest) RequestedToolNames() map[string]bool {
	tools := r.Tools
	requested := make(map[string]bool, len(tools))
	for _, t := range tools {
		name := strings.TrimSpace(t.Name)
		if name == "" {
			continue
		}
		requested[name] = true
	}
	return requested
}

// ParseAnthropicToolChoice parses Anthropic-format tool_choice into core.ToolChoice.
func ParseAnthropicToolChoice(raw json.RawMessage) core.ToolChoice {
	if len(raw) == 0 {
		return core.ToolChoice{Mode: core.ToolChoiceAuto}
	}
	var obj struct {
		Type string `json:"type"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return core.ToolChoice{Mode: core.ToolChoiceAuto}
	}
	switch obj.Type {
	case "any":
		return core.ToolChoice{Mode: core.ToolChoiceRequired}
	case "tool":
		return core.ToolChoice{Mode: core.ToolChoiceName, Name: obj.Name}
	case "none":
		return core.ToolChoice{Mode: core.ToolChoiceNone}
	default:
		return core.ToolChoice{Mode: core.ToolChoiceAuto}
	}
}
