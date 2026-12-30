package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/term-llm/term-llm/internal/config"
	"github.com/term-llm/term-llm/internal/input"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/llm/mockprovider"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestGuardedEditRequestIncludesReadContext(t *testing.T) {
	t.Setenv("TERM_LLM_NO_SPINNER", "1")
	spec, err := input.ParseFileSpec("main.go:45-60")
	must.NoErr(t, err)
	const helper = "func helperOutsideExcerpt() {}"
	lines := make([]string, 150)
	lines[0] = "package main"
	lines[9] = helper
	lines[44] = "func main() { helperOutsideExcerpt() }"
	files := []input.FileContent{{Path: spec.Path, Content: strings.Join(lines, "\n") + "\n"}}

	stop := errors.New("stop after recording the edit request")
	provider := mockprovider.NewMockProvider("test").AddError(stop)
	err = runStreamEdit(t.Context(), &config.Config{}, provider, "update this call to match the helper defined above", files, []input.FileSpec{spec}, nil, "")
	if !errors.Is(err, stop) {
		t.Fatalf("runStreamEdit error = %v, want mock stream error", err)
	}
	requests := provider.RecordedRequests()
	if len(requests) != 1 {
		t.Fatalf("got %d provider requests, want 1", len(requests))
	}
	req := requests[0]
	var prompt strings.Builder
	for _, msg := range req.Messages {
		prompt.WriteString(core.MessageText(msg))
	}
	if !strings.Contains(prompt.String(), "[SHOWING: lines 35-70]") || strings.Contains(prompt.String(), helper) {
		t.Error("provider prompt should show lines 35-70 without the line-10 helper definition")
	}
	if !strings.Contains(prompt.String(), "read_context") {
		t.Error("provider prompt did not advertise read_context")
	}
	if !slices.ContainsFunc(req.Tools, func(tool core.ToolSpec) bool { return tool.Name == "read_context" }) {
		t.Errorf("provider request tools = %v, want read_context", req.Tools)
	}
}

func TestEditBracketPathGuard(t *testing.T) {
	dir := t.TempDir()
	route := filepath.Join(dir, "[slug]", "page.tsx")
	const content = "before\neditable\nafter"
	for _, path := range []string{route, filepath.Join(dir, "s", "page.tsx")} {
		must.NoErr(t, os.MkdirAll(filepath.Dir(path), 0700))
		must.NoErr(t, os.WriteFile(path, []byte(content), 0600))
	}
	files, specs, err := readEditFiles([]string{route + ":2-2"})
	must.NoErr(t, err)
	if len(files) != 1 || files[0].Path != route || files[0].Content != content {
		t.Fatalf("expected full literal file, got %+v", files)
	}
	if guards := editGuards(specs); len(guards) != 1 || guards[route] != [2]int{2, 2} {
		t.Fatalf("expected guard on line 2 of %s, got %v", route, guards)
	}
}

func TestEditRejectsReversedRangeBeforeExpansion(t *testing.T) {
	_, _, err := readEditFiles([]string{filepath.Join(t.TempDir(), "*.go:10-2")})
	if err == nil || !strings.Contains(err.Error(), "invalid line range") {
		t.Fatalf("expected invalid line range for unmatched glob, got %v", err)
	}
}
