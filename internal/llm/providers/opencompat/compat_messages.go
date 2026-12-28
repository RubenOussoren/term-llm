package opencompat

import "strings"

func buildCompatMessages(messages []Message) []oaiMessage {
	var result []oaiMessage
	var pendingDev string
	var pendingToolImages []oaiContentPart
	// Keep tool results contiguous: vLLM's DeepSeek renderer only merges and
	// orders contiguous tool messages. Replay their images in one turn after them.
	flushToolImages := func() {
		if len(pendingToolImages) == 0 {
			return
		}
		result = append(result, oaiMessage{Role: "user", Content: pendingToolImages})
		pendingToolImages = nil
	}

	for _, msg := range sanitizeToolHistory(messages) {
		if msg.Role == RoleTool {
			result, pendingToolImages = appendCompatToolResults(result, pendingToolImages, msg.Parts)
			continue
		}
		flushToolImages()
		switch msg.Role {
		case RoleDeveloper:
			text, _, _ := splitParts(msg.Parts)
			if text == "" {
				continue
			}
			if pendingDev != "" {
				pendingDev += "\n\n"
			}
			pendingDev += text
		case RoleUser:
			// Developer text belongs to the next real user turn, never a tool-image turn.
			result = appendCompatTurn(result, msg, pendingDev)
			pendingDev = ""
		case RoleSystem, RoleAssistant:
			result = appendCompatTurn(result, msg, "")
		}
	}
	flushToolImages()
	if pendingDev != "" {
		result = append(result, oaiMessage{Role: "user", Content: "<developer>\n" + pendingDev + "\n</developer>"})
	}
	return result
}

func appendCompatTurn(result []oaiMessage, msg Message, developer string) []oaiMessage {
	text, toolCalls, reasoning := splitParts(msg.Parts)
	if msg.Role == RoleUser {
		if developer != "" {
			text = "<developer>\n" + developer + "\n</developer>\n\n" + text
		}
		if content := compatUserImageContent(msg.Parts, text); len(content) > 0 {
			return append(result, oaiMessage{Role: "user", Content: content})
		}
	}
	if msg.Role != RoleAssistant {
		toolCalls = nil
	}
	if text == "" && reasoning == "" && len(toolCalls) == 0 {
		return result
	}
	return append(result, oaiMessage{Role: string(msg.Role), Content: text, ToolCalls: toolCalls, ReasoningContent: reasoning})
}

// compatUserImageContent returns nil for text-only turns, without allocating
// a content slice. Multimodal turns put the combined text before the images.
func compatUserImageContent(parts []Part, text string) []oaiContentPart {
	var content []oaiContentPart
	for _, part := range parts {
		image := part.ImageData
		if part.Type != PartImage || image == nil || strings.TrimSpace(image.Base64) == "" {
			continue
		}
		if len(content) == 0 && text != "" {
			content = append(content, oaiContentPart{Type: "text", Text: text})
		}
		dataURL := "data:" + image.MediaType + ";base64," + image.Base64
		content = append(content, oaiContentPart{Type: "image_url", ImageURL: &oaiImageURL{URL: dataURL, Detail: imageDetail(image.Detail)}})
		if part.ImagePath != "" {
			content = append(content, oaiContentPart{Type: "text", Text: "[image saved at: " + part.ImagePath + "]"})
		}
	}
	return content
}

func appendCompatToolResults(result []oaiMessage, images []oaiContentPart, parts []Part) ([]oaiMessage, []oaiContentPart) {
	for _, part := range parts {
		toolResult := part.ToolResult
		if part.Type != PartToolResult || toolResult == nil {
			continue
		}
		result = append(result, oaiMessage{Role: "tool", Content: toolResultTextContent(toolResult), ToolCallID: toolResult.ID})

		// Legacy string content is already included above; only structured image
		// parts belong in the synthetic user turn.
		for _, contentPart := range toolResult.ContentParts {
			if contentPart.Type != ToolContentPartImageData {
				continue
			}
			mimeType, base64Data, ok := toolResultImageData(contentPart)
			if !ok {
				continue
			}
			dataURL := "data:" + mimeType + ";base64," + base64Data
			images = append(images, oaiContentPart{Type: "image_url", ImageURL: &oaiImageURL{URL: dataURL, Detail: imageDetailWithDefault(contentPart.ImageData.Detail, "auto")}})
		}
	}
	return result, images
}
