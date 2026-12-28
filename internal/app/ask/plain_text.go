package ask

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	runtimeguardian "github.com/term-llm/term-llm/internal/app/runtime/guardian"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/terminaltext"
	"github.com/term-llm/term-llm/internal/tools"
	"github.com/term-llm/term-llm/internal/ui"
)

// StreamPlainText streams text directly without formatting
func StreamPlainText(ctx context.Context, events <-chan ui.StreamEvent, suppressToolStatus bool, stderr io.Writer) error {
	if stderr == nil {
		stderr = os.Stderr
	}
	batch := plainTextToolBatch{
		seenStarts: make(map[string]bool),
		seenEnds:   make(map[string]bool),
	}
	printedAny := false
	trailingNewlines := 0
	afterToolBoundary := false
	lastPrintedType := ui.SegmentText
	newlineCompactor := ui.NewStreamingNewlineCompactor(ui.MaxStreamingConsecutiveNewlines)
	var pendingText strings.Builder
	mediaByReference := make(map[string]core.MediaArtifact)

	flushPendingText := func() {
		text := ui.ReplaceMediaMarkdown(pendingText.String(), mediaByReference)
		pendingText.Reset()
		if text == "" {
			return
		}
		if afterToolBoundary {
			fmt.Print(ui.NewlinePadding(trailingNewlines, ui.FinalSpacerTrailingNewlines))
			trailingNewlines = ui.FinalSpacerTrailingNewlines
			text = strings.TrimLeft(text, "\n")
			afterToolBoundary = false
		}
		if text == "" {
			return
		}
		fmt.Print(text)
		printedAny = true
		trailingNewlines = ui.CountTrailingNewlines(text)
		lastPrintedType = ui.SegmentText
	}

	printTools := func() {
		if len(batch.entries) == 0 {
			return
		}
		flushPendingText()
		if printedAny {
			targetTrailing := ui.SegmentBoundaryTrailingNewlines(lastPrintedType, ui.SegmentTool)
			fmt.Print(ui.NewlinePadding(trailingNewlines, targetTrailing))
		}
		for _, t := range batch.entries {
			phase := ui.FormatToolPhase(t.name, t.info)
			if t.success {
				fmt.Printf("%s %s\n", ui.SuccessCircle(), phase.Completed)
			} else {
				fmt.Printf("%s %s\n", ui.ErrorCircle(), phase.Completed)
			}
		}
		batch.entries, batch.unfinished = nil, 0
		printedAny = true
		trailingNewlines = ui.SectionBreakTrailingNewlines
		afterToolBoundary = true
		lastPrintedType = ui.SegmentTool
	}

	ensureFinalSpacer := func() {
		if !printedAny {
			fmt.Println()
			return
		}
		fmt.Print(ui.NewlinePadding(trailingNewlines, ui.FinalSpacerTrailingNewlines))
	}

	for {
		var ev ui.StreamEvent
		var ok bool
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ev, ok = <-events:
		}

		if !ok || ev.Type == ui.StreamEventDone {
			// Done commits buffered text. A bare close only commits it as
			// part of printing an outstanding tool batch.
			if ok {
				flushPendingText()
			}
			printTools()
			ensureFinalSpacer()
			return nil
		}

		switch ev.Type {
		case ui.StreamEventAttemptDiscard:
			fmt.Fprint(stderr, "\nInterrupted response discarded; retrying...\n")
			pendingText.Reset()
			newlineCompactor = ui.NewStreamingNewlineCompactor(ui.MaxStreamingConsecutiveNewlines)
			afterToolBoundary = false
			trailingNewlines = 0

		case ui.StreamEventRetry:
			fmt.Fprintf(stderr, "\r%s\n", ev.RetryStatus("Retrying", 0, "..."))

		case ui.StreamEventPhase:
			if strings.HasPrefix(ev.Phase, core.WarningPhasePrefix) {
				fmt.Fprintf(stderr, "\n%s\n", terminaltext.SanitizeSingleLine(ev.Phase))
			}

		case ui.StreamEventToolEnd:
			if !suppressToolStatus && batch.complete(ev.ToolCallID, ev.ToolSuccess) {
				printTools()
			}

		case ui.StreamEventToolStart:
			flushPendingText()
			if !suppressToolStatus {
				batch.start(ev.ToolCallID, ev.ToolName, ev.ToolInfo)
			}

		case ui.StreamEventGuardian:
			WriteGuardianStatus(stderr, ev.Guardian)

		case ui.StreamEventText:
			if text := newlineCompactor.CompactChunk(terminaltext.Sanitize(ev.Text)); text != "" {
				pendingText.WriteString(text)
			}

		case ui.StreamEventImage:
			flushPendingText()
			if ev.ImagePath == "" {
				continue
			}
			rendered := ui.RenderInlineImage(ev.ImagePath)
			if rendered == "" {
				continue
			}
			fmt.Print(rendered)
			fmt.Print("\r\n") // CR+LF resets the cursor after the image.
			printedAny = true
			trailingNewlines = 1
			lastPrintedType = ui.SegmentImage

		case ui.StreamEventMedia:
			if reference := strings.ToLower(strings.TrimSpace(ev.Media.Reference)); reference != "" {
				mediaByReference[reference] = ev.Media
			}

		case ui.StreamEventError:
			return ev.Err
		}
	}
}

// plainTextToolBatch keeps display order and counts unfinished entries so a
// completion does not need a second scan to decide whether to print the batch.
type plainTextToolBatch struct {
	entries              []plainTextToolEntry
	unfinished           int
	seenStarts, seenEnds map[string]bool
}

type plainTextToolEntry struct {
	callID, name, info string
	success, done      bool
}

func (b *plainTextToolBatch) start(callID, name, info string) {
	if !firstPlainTextToolEvent(b.seenStarts, callID) {
		return
	}
	b.entries = append(b.entries, plainTextToolEntry{callID: callID, name: name, info: info})
	b.unfinished++
}

// complete reports whether this end event completed the last outstanding entry.
func (b *plainTextToolBatch) complete(callID string, success bool) bool {
	if !firstPlainTextToolEvent(b.seenEnds, callID) {
		return false
	}
	// Empty IDs are not unique, so match the first still-pending entry.
	for i := range b.entries {
		entry := &b.entries[i]
		if entry.callID != callID || entry.done {
			continue
		}
		entry.success, entry.done = success, true
		b.unfinished--
		return b.unfinished == 0
	}
	return false
}

func firstPlainTextToolEvent(seen map[string]bool, callID string) bool {
	if callID == "" {
		return true
	}
	if seen[callID] {
		return false
	}
	seen[callID] = true
	return true
}

// WriteGuardianStatus writes a sanitized guardian status line to w.
func WriteGuardianStatus(w io.Writer, event tools.GuardianEvent) {
	runtimeguardian.WriteStatus(w, event)
}
