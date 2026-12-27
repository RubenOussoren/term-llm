package chat

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/term-llm/term-llm/internal/ui"
)

func TestViewportImageCaptionWrapAndCopy(t *testing.T) {
	t.Setenv("TERM_LLM_IMAGE_PROTOCOL", "none")
	m := newTestChatModel(true)
	m.width, m.height = 32, 24
	m.viewport.SetWidth(m.width)
	m.syncAltScreenViewportHeight(m.buildFooterLayout().height)
	path := "/tmp/" + strings.Repeat("abc猫", 24) + ".png"
	m.tracker = ui.NewToolTracker()
	m.tracker.AddImageSegment(path)
	m.streaming = true
	m.bumpContentVersion()
	view := ansi.Strip(m.View().Content)
	want := "[Generated image: " + path + "]"
	var rows []string
	for _, line := range strings.Split(view, "\n") {
		if len(rows) == 0 && !strings.HasPrefix(line, "[Generated image:") {
			continue
		}
		rows = append(rows, strings.TrimRight(line, " \r"))
		if strings.HasSuffix(rows[len(rows)-1], "]") {
			break
		}
	}
	if len(rows) < 2 || strings.Join(rows, "") != want {
		t.Fatalf("caption clipped or corrupted in viewport: %q", view)
	}
	if copied := selectViewport(m); !strings.Contains(copied, want) {
		t.Fatalf("copied caption has hard line breaks: %q", copied)
	}
}

func TestCopyWrappedImagePathWithSpaceAtBreak(t *testing.T) {
	const width = 24
	path := "/tmp/ " + strings.Repeat("abc", 30) + ".png"
	m := newTestChatModel(true)
	m.width = width
	m.contentLines = strings.Split(ui.ImageArtifactCaptionAtWidth(path, width)+"\nafter", "\n")
	m.selection = Selection{Active: true, Anchor: ContentPos{Col: len("[Generated image: ")}, Cursor: ContentPos{Line: len(m.contentLines) - 1, Col: 5}}
	if got := m.extractSelectedText(); got != path+"]\nafter" {
		t.Fatalf("copied path or following line changed: %q", got)
	}
}
