package debug

import (
	"encoding/json"
	"testing"

	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestParseCommandReadPathList(t *testing.T) {
	t.Parallel()

	// Exercise parseCommand directly: the sequence DSL splits on commas first.
	calls := parseCommand("read first.txt,,second.txt, x2", []core.ToolSpec{{Name: "read_file"}})
	want := []string{"first.txt", "first.txt", "second.txt", "second.txt"}
	if len(calls) != len(want) {
		t.Fatalf("got %d calls, want %d", len(calls), len(want))
	}
	for i, call := range calls {
		if call.Name != "read_file" {
			t.Errorf("call %d: got tool %q, want read_file", i, call.Name)
		}
		var args map[string]string
		must.NoErr(t, json.Unmarshal(call.Arguments, &args), "unmarshal read args")
		if args["path"] != want[i] {
			t.Errorf("call %d: got path %q, want %q", i, args["path"], want[i])
		}
	}
}
