//go:build !windows && !plan9 && !js && !wasip1

package shell

import (
	"slices"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestProcessReportsPixelSize(t *testing.T) {
	t.Setenv("SHELL", "/bin/cat")
	process, err := startProcess(t.TempDir(), Size{Cols: 80, Rows: 24, WidthPx: 640, HeightPx: 408}, func([]byte) {})
	must.NoErr(t, err)
	t.Cleanup(process.Close)
	check := func(want unix.Winsize) {
		t.Helper()
		got, err := unix.IoctlGetWinsize(int(process.(*unixProcess).file.Fd()), unix.TIOCGWINSZ)
		must.NoErr(t, err)
		if *got != want {
			t.Fatalf("winsize = %+v, want %+v", *got, want)
		}
	}
	check(unix.Winsize{Col: 80, Row: 24, Xpixel: 640, Ypixel: 408})
	must.NoErr(t, process.Resize(Size{Cols: 100, Rows: 30, WidthPx: 800, HeightPx: 510}))
	check(unix.Winsize{Col: 100, Row: 30, Xpixel: 800, Ypixel: 510})
}

func TestShellEnvironDropsHostTerminalIdentity(t *testing.T) {
	got := shellEnviron([]string{"PATH=/bin", "TMUX=/tmp/tmux,1,0", "KITTY_WINDOW_ID=3", "LC_TERMINAL=iTerm2", "LC_ALL=C"})
	if want := []string{"PATH=/bin", "LC_ALL=C"}; !slices.Equal(got, want) {
		t.Fatalf("environ = %q, want %q", got, want)
	}
}

func TestSizeValidRejectsPixelOverflow(t *testing.T) {
	size := Size{Cols: 80, Rows: 24, WidthPx: 1 << 16}
	if size.Valid() {
		t.Fatal("pixel width that overflows the PTY field was accepted")
	}
}
