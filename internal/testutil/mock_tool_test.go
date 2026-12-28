package testutil

import (
	"sync"
	"testing"
)

func TestMockToolConcurrentInvocations(t *testing.T) {
	tool := NewMockTool("parallel", "ok")
	const calls = 16
	var wg sync.WaitGroup
	for range calls {
		wg.Go(func() {
			if _, err := tool.Execute(t.Context(), []byte(`{}`)); err != nil {
				t.Error(err)
			}
			if tool.InvocationCount() == 0 || string(tool.LastArgs()) != "{}" {
				t.Error("missing invocation after Execute returned")
			}
		})
	}
	wg.Wait()
	if got := tool.InvocationCount(); got != calls {
		t.Fatalf("recorded %d invocations, want %d", got, calls)
	}
}
