package session

import (
	"testing"

	"github.com/term-llm/term-llm/internal/llm/core"
)

func BenchmarkMarkCompactionDisplayTailsLargeCompactedTranscript(b *testing.B) {
	const tailLen = 2000

	messages := make([]Message, 0, tailLen*2+2)
	for i := 0; i < tailLen; i++ {
		messages = append(messages, *NewMessage("s", core.UserText("same repeated message"), i))
	}
	messages = append(messages, *NewMessage("s", core.UserText("[Context Compaction]\n\n<SUMMARY_AND_NEXT_ACTIONS>\ncontinue\n</SUMMARY_AND_NEXT_ACTIONS>"), len(messages)))
	ackIdx := len(messages)
	messages = append(messages, *NewMessage("s", core.AssistantText("I've reviewed the context summary. I'll continue from where we left off."), ackIdx))
	for i := 0; i < tailLen; i++ {
		messages = append(messages, *NewMessage("s", core.UserText("same repeated message"), len(messages)))
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		marked := MarkCompactionDisplayTails(messages)
		if !marked[ackIdx].CompactionTail || !marked[len(marked)-1].CompactionTail {
			b.Fatalf("expected ack and duplicate tail rows to be hidden from display")
		}
	}
}

func BenchmarkMarkCompactionDisplayTailsInitialScrollback(b *testing.B) {
	messages := []Message{
		*NewMessage("s", core.UserText("[Context Compaction]\n\n<SUMMARY_AND_NEXT_ACTIONS>\ncontinue\n</SUMMARY_AND_NEXT_ACTIONS>"), 0),
		*NewMessage("s", core.AssistantText(syntheticCompactionAckText), 1),
	}
	for i := 0; i < 4000; i++ {
		messages = append(messages, *NewMessage("s", core.UserText("message after compaction"), len(messages)))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		marked := MarkCompactionDisplayTails(messages)
		if !marked[1].CompactionTail || marked[2].CompactionTail || messages[1].CompactionTail {
			b.Fatal("expected only the acknowledgement to be marked, without mutating input")
		}
	}
}
