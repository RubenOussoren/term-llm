package tools

import (
	"fmt"
	"strings"
	"testing"
)

func TestPendingsToBlocksReindexesAfterBackfill(t *testing.T) {
	pending := []pendingMatch{
		{filePath: "a", lineNumber: 3, matchLine: "three", after: []contextEntry{{4, "four"}}},
		{filePath: "a", lineNumber: 5, matchLine: "five"},
		{filePath: "a", lineNumber: 2, matchLine: "two"},
		{filePath: "a", lineNumber: 4, matchLine: "four"},
		{filePath: "b", lineNumber: 3, matchLine: "other"},
		{filePath: "b", lineNumber: 4, matchLine: "next"},
	}
	blocks := pendingsToBlocks(pending)
	if len(blocks) != 2 {
		t.Fatalf("expected two file blocks, got %v", blocks)
	}
	for i, want := range []string{"> 2: two\n> 3: three\n> 4: four\n> 5: five", "> 3: other\n> 4: next"} {
		if got := blockToGrepMatch(blocks[i]).Context; got != want {
			t.Errorf("block %d: got %q, want %q", i, got, want)
		}
	}
}

func BenchmarkParseRipgrepOutputDense(b *testing.B) {
	var raw strings.Builder
	const count = 2000
	for line := 1; line <= count; line++ {
		fmt.Fprintf(&raw, `{"type":"match","data":{"path":{"text":"dense.go"},"lines":{"text":"needle\n"},"line_number":%d}}`+"\n", line)
	}
	output := []byte(raw.String())
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		matches, err := parseRipgrepOutput(output, count, 2)
		if err != nil || len(matches) != 1 || strings.Count(matches[0].Context, "> ") != count {
			b.Fatal("expected one block containing all matches")
		}
	}
}
