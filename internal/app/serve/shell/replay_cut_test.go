//go:build !windows && !plan9 && !js && !wasip1

package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestReplayCutPrelude(t *testing.T) {
	for name, tc := range map[string]struct{ dropped, want string }{
		"text":                 {"plain \x1b[31mred\x1b[0m", ""},
		"modes":                {"\x1b[?1049h\x1b[?25l\x1b[?1002;1006h", "\x1b[?1049h\x1b[?25l\x1b[?1002h\x1b[?1006h"},
		"latest mode wins":     {"\x1b[?1049h\x1b[?25l\x1b[?1049l", "\x1b[?25l\x1b[?1049l"},
		"full reset":           {"\x1b[?1049h\x1bc", ""},
		"inside image upload":  {"\x1b[?25l\x1b_Ga=t,m=1;AAAA", "\x1b[?25l\x1b_x"},
		"after image upload":   {"\x1b_Ga=t,m=1;AAAA\x1b\\", ""},
		"string ends at cut":   {"\x1b_Ga=t;AAAA\x1b", "\x1b"},
		"inside title":         {"\x1b]0;name", "\x1b]x"},
		"title ended by bell":  {"\x1b]0;name\x07", ""},
		"modes inside strings": {"\x1b_G[?1049h\x1b\\", ""},
		"inside mode change":   {"\x1b[?10", "\x1b[?10"},
		"cancelled title":      {"\x1b]0;name\x18text", ""},
		"substituted upload":   {"\x1b_Ga=t;AAAA\x1atext", ""},
		"control in sequence":  {"\x1b[?10\x0049\x7fh", "\x1b[?1049h"},
		"other exit mode":      {"\x1b[?47h\x1b[?1049l", "\x1b[?1049l"},
		"charset":              {"\x1b(B", ""},
	} {
		t.Run(name, func(t *testing.T) {
			var whole, bytewise replayCut
			whole.feed([]byte(tc.dropped))
			for i := range len(tc.dropped) {
				bytewise.feed([]byte{tc.dropped[i]})
			}
			if got := string(whole.prelude()); got != tc.want {
				t.Errorf("prelude = %q, want %q", got, tc.want)
			}
			if got := string(bytewise.prelude()); got != tc.want {
				t.Errorf("bytewise prelude = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReplayCutKeepsAlternateScreenAtModeLimit(t *testing.T) {
	var noise strings.Builder
	for mode := 3000; mode < 3000+2*maxCutModes; mode++ {
		fmt.Fprintf(&noise, "\x1b[?%dh", mode)
	}
	for name, output := range map[string]string{
		"entered after":  noise.String() + "\x1b[?1049h",
		"entered before": "\x1b[?1049h" + noise.String(),
	} {
		t.Run(name, func(t *testing.T) {
			var cut replayCut
			cut.feed([]byte(output))
			if len(cut.modes) != maxCutModes || !cut.alternateScreen() {
				t.Fatalf("tracked %d modes, alternate screen %t", len(cut.modes), cut.alternateScreen())
			}
		})
	}
}

func TestSnapshotResetRestoresStateAtCut(t *testing.T) {
	setup := "\x1b[?1049h\x1b_Ga=t,m=0;"
	upload := strings.Repeat("A", ReplayBytes)
	for name, writes := range map[string][]string{
		"small writes": {setup, upload[:ReplayBytes/2], upload[ReplayBytes/2:]},
		"large write":  {setup + upload},
	} {
		t.Run(name, func(t *testing.T) {
			shell := NewShell("sh_test", "session", t.TempDir())
			for _, data := range writes {
				shell.AppendOutput([]byte(data))
			}
			snapshot := shell.Snapshot(0)
			if got, want := string(snapshot.Prelude), "\x1b[?1049h\x1b_x"; !snapshot.Reset || got != want {
				t.Fatalf("reset = %t, prelude = %q, want %q", snapshot.Reset, got, want)
			}
			if again := shell.Snapshot(snapshot.BaseOffset); again.Reset || again.Prelude != nil {
				t.Fatalf("continued replay = reset %t, prelude %q", again.Reset, again.Prelude)
			}
		})
	}
}

func TestRepaintAlternateScreenSignalsForegroundProgram(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "app.sh")
	must.NoErr(t, os.WriteFile(script, []byte("#!/bin/sh\ntrap 'echo repainted' WINCH\necho main\nread line\nprintf '\\033[?1049halt\\n'\nwhile :; do sleep 0.05; done\n"), 0o755))
	t.Setenv("SHELL", script)
	manager := NewManager(time.Minute, nil)
	t.Cleanup(manager.Close)
	shell, _, err := manager.Create("session", dir, Size{Cols: 80, Rows: 24})
	must.NoErr(t, err)
	waitFor := func(want string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !strings.Contains(string(shell.Snapshot(0).Data), want) {
			if time.Now().After(deadline) {
				t.Fatalf("output = %q, want %q", shell.Snapshot(0).Data, want)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	waitFor("main")
	shell.RepaintAlternateScreen()
	must.NoErr(t, shell.writeFrom(writeBrowser, []byte("\n")))
	waitFor("alt")
	if output := string(shell.Snapshot(0).Data); strings.Contains(output, "repainted") {
		t.Fatalf("main-screen program was asked to repaint: %q", output)
	}
	shell.RepaintAlternateScreen()
	waitFor("repainted")
}
