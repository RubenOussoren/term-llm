package grepsearch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestScanCancellationStopsExpansionWithinFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "matches.txt")
	must.NoErr(t, os.WriteFile(path, []byte("needle\nneedle\nneedle\n"), 0600))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	err := Scan(ctx, path, regexp.MustCompile("needle"), 150, func(lines []string, index int) error {
		calls++
		if index != 0 || len(lines) != 3 {
			t.Fatalf("unexpected source lines/index %d %d", len(lines), index)
		}
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestScanPlainContextAndCapUnchanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "matches.txt")
	must.NoErr(t, os.WriteFile(path, []byte("before\nneedle\nafter\nneedle\n"), 0600))
	calls := 0
	must.NoErr(t, Scan(nil, path, regexp.MustCompile("needle"), 1, func(lines []string, index int) error {
		calls++
		if index != 1 || len(lines) != 4 || lines[0] != "before" || lines[2] != "after" {
			t.Fatalf("source=%v index=%d", lines, index)
		}
		return nil
	}))
	if calls != 1 {
		t.Fatalf("visited %d matches", calls)
	}
}

func TestScanRetainedLinesSurviveLaterScans(t *testing.T) {
	dir := t.TempDir()
	first, second := filepath.Join(dir, "first.txt"), filepath.Join(dir, "second.txt")
	long := strings.Repeat("x", scanBufferSize+1)
	must.NoErr(t, os.WriteFile(first, []byte("needle original\r\n"+long), 0600))
	must.NoErr(t, os.WriteFile(second, []byte("needle replaced\n"), 0600))
	re := regexp.MustCompile("needle")
	var retained []string
	must.NoErr(t, Scan(nil, first, re, 1, func(lines []string, _ int) error {
		retained = lines
		return nil
	}))
	must.NoErr(t, Scan(nil, second, re, 1, func([]string, int) error { return nil }))
	if len(retained) != 2 || retained[0] != "needle original" || retained[1] != long {
		t.Fatal("retained source context changed after a later scan")
	}
}

func BenchmarkScan(b *testing.B) {
	re := regexp.MustCompile("rare needle")
	for _, tc := range []struct {
		name  string
		lines int
	}{
		{"small", 4},
		{"medium", 1024},
	} {
		b.Run(tc.name, func(b *testing.B) {
			path := filepath.Join(b.TempDir(), "source.txt")
			data := []byte(strings.Repeat("typical source line without a match\n", tc.lines))
			must.NoErr(b, os.WriteFile(path, data, 0600))
			ctx := context.Background()
			visit := func([]string, int) error { b.Fatal("unexpected match"); return nil }
			b.SetBytes(int64(len(data)))
			b.ReportAllocs()
			for b.Loop() {
				must.NoErr(b, Scan(ctx, path, re, 1, visit))
			}
		})
	}
}
