package swarmcommand

import (
	"testing"

	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestSwarmProjectionRetiresCompactedInvocation(t *testing.T) {
	invocation := core.UserText("/swarm inspect this change")
	var turn Turn
	messages := []core.Message{invocation}
	turn.Start(messages, 7, "test:current")
	must.NoErr(t, turn.Anchor(messages))
	first := core.Request{Messages: []core.Message{invocation}}
	must.NoErr(t, turn.Project(&first))
	if len(first.Messages) != 2 || !first.Messages[0].RequestOnly {
		t.Fatal("missing launch instruction")
	}
	// A summary or later user prompt can take the same position in the
	// compacted history. Even an identical follow-up must not revive it.
	for _, msg := range []core.Message{core.UserText("continue after compaction"), invocation} {
		req := core.Request{Messages: []core.Message{msg}}
		must.NoErr(t, turn.Project(&req))
		if len(req.Messages) != 1 || req.IncludeDeveloperInContinuation {
			t.Fatal("compacted launch instruction moved to a later prompt")
		}
	}
}
