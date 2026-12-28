package core

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

type toolCallRef struct {
	messageIndex int
	partIndex    int
}

// FilterConversationMessages removes durable UI/session event markers and other
// non-conversation rows before context is sent to providers, compaction, handover,
// or token estimation. It returns a shallow copy preserving cache anchors.
func FilterConversationMessages(messages []Message) []Message {
	if len(messages) == 0 {
		return nil
	}
	filtered := make([]Message, 0, len(messages))
	for _, msg := range messages {
		if msg.Role == RoleEvent {
			continue
		}
		filtered = append(filtered, msg)
	}
	return filtered
}

// SanitizeToolHistory removes dangling tool calls and orphan tool results, and
// moves user messages out from between a call and its result.
// It preserves non-tool content while enforcing call/result pair integrity.
func SanitizeToolHistory(messages []Message) []Message {
	if len(messages) == 0 {
		return nil
	}

	filtered := messages
	for _, msg := range messages {
		if msg.Role != RoleEvent {
			continue
		}
		filtered = FilterConversationMessages(messages)
		break
	}
	if len(filtered) == 0 {
		return nil
	}

	if toolHistoryAlreadyValid(filtered) {
		return resultsFirst(filtered[:len(filtered):len(filtered)])
	}

	return resultsFirst(sanitizeToolHistorySlow(filtered))
}

// resultsFirst moves user messages between a tool call and its result behind
// the result, because most APIs reject them there. Another process may save one
// during the call. Developer messages stay: providers place those themselves.
func resultsFirst(messages []Message) []Message {
	var ordered, held []Message // nil unless something has to move
	waiting := 0                // calls without a result so far
	for i, message := range messages {
		if message.Role == RoleUser && waiting > 0 {
			if ordered == nil {
				ordered = slices.Clone(messages[:i])
			}
			held = append(held, message)
			continue
		}
		for _, part := range message.Parts {
			switch part.Type {
			case PartToolCall:
				waiting++
			case PartToolResult:
				waiting--
			}
		}
		if ordered != nil {
			ordered = append(ordered, message)
			if waiting == 0 {
				ordered, held = append(ordered, held...), nil
			}
		}
	}
	if ordered == nil {
		return messages
	}
	return append(ordered, held...)
}

func toolHistoryAlreadyValid(messages []Message) bool {
	var pendingCalls map[string]int

	for _, msg := range messages {
		switch msg.Role {
		case RoleAssistant:
			for _, part := range msg.Parts {
				if !isSanitizablePart(part) {
					return false
				}
				if part.Type != PartToolCall {
					continue
				}

				callID := strings.TrimSpace(part.ToolCall.ID)
				if callID == "" {
					return false
				}
				if pendingCalls == nil {
					pendingCalls = make(map[string]int)
				}
				pendingCalls[callID]++
			}

		case RoleTool:
			for _, part := range msg.Parts {
				if !isSanitizablePart(part) {
					return false
				}
				if part.Type != PartToolResult {
					continue
				}

				resultID := strings.TrimSpace(part.ToolResult.ID)
				if resultID == "" || pendingCalls[resultID] == 0 {
					return false
				}
				pendingCalls[resultID]--
				if pendingCalls[resultID] == 0 {
					delete(pendingCalls, resultID)
				}
			}

		default:
			for _, part := range msg.Parts {
				if !isSanitizablePart(part) {
					return false
				}
			}
		}
	}

	return len(pendingCalls) == 0
}

func isSanitizablePart(part Part) bool {
	switch part.Type {
	case PartToolCall:
		return part.ToolCall != nil
	case PartToolActivity:
		return part.ToolActivity != nil
	case PartToolResult:
		return part.ToolResult != nil
	default:
		return true
	}
}

func sanitizeToolHistorySlow(messages []Message) []Message {
	sanitized := make([]Message, 0, len(messages))
	pendingCalls := make(map[string][]toolCallRef)

	for _, msg := range messages {
		switch msg.Role {
		case RoleAssistant, RoleTool:
			parts := clonePairedToolParts(msg, len(sanitized), pendingCalls)
			if len(parts) > 0 {
				sanitized = append(sanitized, Message{Role: msg.Role, Parts: parts})
			}
		default:
			sanitized = append(sanitized, Message{
				Role:        msg.Role,
				Parts:       CloneParts(msg.Parts),
				CacheAnchor: msg.CacheAnchor,
				RequestOnly: msg.RequestOnly,
			})
		}
	}

	// Calls still pending have no result (e.g. compaction trimmed it). Replace
	// them in place with text so the model knows what it attempted.
	for _, refs := range pendingCalls {
		for _, ref := range refs {
			part := &sanitized[ref.messageIndex].Parts[ref.partIndex]
			call := part.ToolCall
			text := fmt.Sprintf("[tool call interrupted — id:%s name:%s args:%s]",
				call.ID, call.Name, string(call.Arguments))
			*part = Part{Type: PartText, Text: text}
		}
	}

	// Don't retain the preallocated space for dropped messages.
	if len(sanitized) < cap(sanitized) {
		return append(make([]Message, 0, len(sanitized)), sanitized...)
	}
	return sanitized
}

// clonePairedToolParts retains assistant calls with nonblank IDs, and only tool
// results that can consume an earlier call. Duplicate IDs are paired FIFO.
func clonePairedToolParts(msg Message, messageIndex int, pendingCalls map[string][]toolCallRef) []Part {
	parts := make([]Part, 0, len(msg.Parts))
	for _, part := range msg.Parts {
		cloned, ok := ClonePart(part)
		if !ok {
			continue
		}

		switch {
		case msg.Role == RoleAssistant && cloned.Type == PartToolCall:
			callID := strings.TrimSpace(cloned.ToolCall.ID)
			if callID == "" {
				continue
			}
			pendingCalls[callID] = append(pendingCalls[callID], toolCallRef{
				messageIndex: messageIndex,
				partIndex:    len(parts),
			})
		case msg.Role == RoleTool && cloned.Type == PartToolResult:
			resultID := strings.TrimSpace(cloned.ToolResult.ID)
			refs := pendingCalls[resultID]
			if len(refs) == 0 { // A blank ID cannot have a pending call.
				continue
			}
			if len(refs) == 1 {
				delete(pendingCalls, resultID)
			} else {
				pendingCalls[resultID] = refs[1:]
			}
		}
		parts = append(parts, cloned)
	}

	// Compact filtered assistant parts, leaving tool parts' capacity unchanged.
	if msg.Role == RoleAssistant && len(parts) < cap(parts) {
		return append(make([]Part, 0, len(parts)), parts...)
	}
	return parts
}

// CloneParts deep-copies parts, dropping malformed entries.
func CloneParts(parts []Part) []Part {
	cloned := make([]Part, 0, len(parts))
	for _, part := range parts {
		clone, ok := ClonePart(part)
		if !ok {
			continue
		}
		cloned = append(cloned, clone)
	}
	return cloned
}

// ClonePart deep-copies a part; ok is false when it is malformed and must be dropped.
func ClonePart(part Part) (Part, bool) {
	cloned := part
	if part.ReasoningDisplay != nil {
		display := *part.ReasoningDisplay
		display.SummaryParts = append([]string(nil), display.SummaryParts...)
		cloned.ReasoningDisplay = &display
	}

	switch part.Type {
	case PartImage:
		if part.ImageData != nil {
			imageCopy := *part.ImageData
			cloned.ImageData = &imageCopy
		}
	case PartToolCall:
		if part.ToolCall == nil {
			return Part{}, false
		}
		call := *part.ToolCall
		if len(call.Arguments) > 0 {
			call.Arguments = append([]byte(nil), call.Arguments...)
		}
		if len(call.ThoughtSig) > 0 {
			call.ThoughtSig = append([]byte(nil), call.ThoughtSig...)
		}
		call.InvalidArguments = CloneInvalidToolArguments(call.InvalidArguments)
		cloned.ToolCall = &call

	case PartToolActivity:
		if part.ToolActivity == nil {
			return Part{}, false
		}
		cloned.ToolActivity = CloneToolActivity(part.ToolActivity)

	case PartProviderReplay:
		if part.ProviderReplay == nil || len(part.ProviderReplay.Raw) == 0 {
			return Part{}, false
		}
		cloned.ProviderReplay = CloneProviderReplayItem(part.ProviderReplay)

	case PartDiscoveryCall:
		if part.DiscoveryCall == nil {
			return Part{}, false
		}
		call := *part.DiscoveryCall
		call.Arguments = append(json.RawMessage(nil), part.DiscoveryCall.Arguments...)
		cloned.DiscoveryCall = &call

	case PartDiscoveryOutput:
		if part.DiscoveryOutput == nil {
			return Part{}, false
		}
		cloned.DiscoveryOutput = CloneToolDiscoveryOutput(part.DiscoveryOutput)

	case PartToolResult:
		if part.ToolResult == nil {
			return Part{}, false
		}
		result := *part.ToolResult
		if len(result.ContentParts) > 0 {
			result.ContentParts = CloneToolContentParts(result.ContentParts)
		}
		if len(result.Diffs) > 0 {
			result.Diffs = append([]DiffData(nil), result.Diffs...)
		}
		if len(result.Images) > 0 {
			result.Images = append([]string(nil), result.Images...)
		}
		if len(result.Media) > 0 {
			result.Media = append([]MediaArtifact(nil), result.Media...)
		}
		if len(result.ThoughtSig) > 0 {
			result.ThoughtSig = append([]byte(nil), result.ThoughtSig...)
		}
		cloned.ToolResult = &result
	}

	return cloned, true
}

// CloneToolContentParts deep-copies structured tool content parts.
func CloneToolContentParts(parts []ToolContentPart) []ToolContentPart {
	cloned := make([]ToolContentPart, 0, len(parts))
	for _, part := range parts {
		copyPart := part
		if part.ImageData != nil {
			imageCopy := *part.ImageData
			copyPart.ImageData = &imageCopy
		}
		if part.AudioData != nil {
			audioCopy := *part.AudioData
			copyPart.AudioData = &audioCopy
		}
		cloned = append(cloned, copyPart)
	}
	return cloned
}
