package clibin

import (
	"encoding/json"
	"strings"

	"github.com/term-llm/term-llm/internal/llm/core"
)

// claudeLineOutput tracks what has been emitted or buffered for this run.
type claudeLineOutput struct {
	send                  eventSender
	sawTextDelta          *bool
	assistantFallbackText *string
	lastUsage             **core.Usage
	handledTerminalResult *bool
}

func (out claudeLineOutput) sendTextDelta(text string) error {
	if text == "" {
		return nil
	}
	if err := out.send.Send(core.Event{Type: core.EventTextDelta, Text: text}); err != nil {
		return err
	}
	if out.sawTextDelta != nil {
		*out.sawTextDelta = true
	}
	return nil
}

func (out claudeLineOutput) handleStreamEvent(line string, thinking *claudeThinkingStream) error {
	var msg claudeStreamEvent
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		return nil
	}
	if msg.Event.Type == "content_block_delta" && msg.Event.Delta.Type == "text_delta" {
		if err := out.sendTextDelta(msg.Event.Delta.Text); err != nil {
			return err
		}
	}
	return handleClaudeThinking(msg.Event, thinking, out.send)
}

func (p *ClaudeBinProvider) handleClaudeResultLine(line string, out claudeLineOutput) error {
	var msg claudeResultMessage
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		return nil
	}
	permissionDenied := msg.hasPermissionDenial()
	nativeInterrupted := msg.Subtype == claudeResultSubtypeInterrupted && p.interruptSent.Swap(false)
	maxTurnsReached := msg.Subtype == claudeResultSubtypeMaxTurns
	if (nativeInterrupted || maxTurnsReached) && out.handledTerminalResult != nil {
		*out.handledTerminalResult = true
	}
	// Claude Code owns the tool loop. Like the engine, warn on an exhausted
	// budget but let the turn complete so we don't strand the resume boundary.
	if maxTurnsReached {
		if err := out.send.Send(core.Event{Type: core.EventPhase, Text: maxTurnsExceededWarning}); err != nil {
			return err
		}
	}
	// Surface permission denials as model-visible text, not API errors.
	if err := msg.failure(permissionDenied || maxTurnsReached || nativeInterrupted); err != nil {
		return err
	}
	if permissionDenied && out.handledTerminalResult != nil {
		*out.handledTerminalResult = true
	}
	if out.sawTextDelta != nil && !*out.sawTextDelta {
		if err := out.sendTextDelta(msg.fallbackText(permissionDenied, out.assistantFallbackText)); err != nil {
			return err
		}
	}
	*out.lastUsage = &core.Usage{
		InputTokens:       msg.Usage.InputTokens,
		OutputTokens:      msg.Usage.OutputTokens,
		CachedInputTokens: msg.Usage.CacheReadInputTokens,
		CacheWriteTokens:  msg.Usage.CacheCreationInputTokens,
	}
	return nil
}

func (m claudeResultMessage) fallbackText(permissionDenied bool, assistantText *string) string {
	if permissionDenied {
		return m.permissionDenialText()
	}
	if assistantText != nil {
		if text := strings.TrimSpace(*assistantText); text != "" {
			return text
		}
	}
	return strings.TrimSpace(m.Result)
}
