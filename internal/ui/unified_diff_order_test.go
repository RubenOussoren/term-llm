package ui

import (
	"os"
	"testing"
)

func TestUnifiedDiffHunkAndEOFOrder(t *testing.T) {
	out, err := os.CreateTemp(t.TempDir(), "diff")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()

	const middle = "two\nthree\nfour\nfive\nsix\nseven\neight\nnine\n"
	func() {
		oldStdout := os.Stdout
		os.Stdout = out
		defer func() { os.Stdout = oldStdout }()
		PrintUnifiedDiff("example.txt", "old\n"+middle+"ten", "new\n"+middle)
	}()

	output, err := os.ReadFile(out.Name())
	if err != nil {
		t.Fatal(err)
	}
	// The EOF marker is printed as encountered, before the final buffered removal.
	const want = `Edit: example.txt
  1- old
  1+ new
  2  two
  3  three
  4  four
     ...
  7  seven
  8  eight
  9  nine
\ No newline at end of file
 10- ten
`
	if got := StripANSI(string(output)); got != want {
		t.Errorf("printed diff:\n%s\nwant:\n%s", got, want)
	}
}
