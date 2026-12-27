package chat

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/termimage"
	"github.com/term-llm/term-llm/internal/testutil/must"
	"github.com/term-llm/term-llm/internal/ui"
)

func encodeChatTestPNG(t *testing.T, width, height int, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	must.NoErr(t, png.Encode(&buf, img), "encode chat test PNG")
	return buf.Bytes()
}

func TestComposerPastedImageShowsThumbnailAndInspectStatusKeepingFocus(t *testing.T) {
	t.Setenv("TERM_LLM_IMAGE_PROTOCOL", "ansi")
	termimage.ClearCache()

	pngData := encodeChatTestPNG(t, 400, 300, color.NRGBA{R: 180, G: 120, B: 60, A: 255})
	orig := readClipboardImage
	readClipboardImage = func() ([]byte, error) { return pngData, nil }
	defer func() { readClipboardImage = orig }()

	m := newTestChatModel(true)
	m.applyWindowSize(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.setTextareaValue("draft")

	_, _ = m.Update(tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl})
	if len(m.images) != 1 {
		t.Fatalf("attached images = %d, want 1", len(m.images))
	}
	if m.selectedImage != -1 || !m.textarea.Focused() {
		t.Fatalf("paste should keep text focus: selectedImage=%d focused=%t", m.selectedImage, m.textarea.Focused())
	}

	view := m.View()
	if view.Cursor == nil || view.Cursor.Position.Y != m.textareaTopY {
		t.Fatalf("expected composer cursor on textarea row %d after paste, got %+v", m.textareaTopY, view.Cursor)
	}
	plain := ui.StripANSI(view.Content)
	for _, want := range []string{"▀", "Image 1", "400×300 · PNG", "↑ inspect"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("view missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "1 image(s)") {
		t.Fatalf("status line kept redundant image count:\n%s", plain)
	}
}

func TestComposerMultipleImagesStripAndKeyboardInspectFlow(t *testing.T) {
	t.Setenv("TERM_LLM_IMAGE_PROTOCOL", "ansi")
	termimage.ClearCache()

	m := newTestChatModel(true)
	m.applyWindowSize(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.images = []ImageAttachment{
		{MediaType: "image/png", Data: encodeChatTestPNG(t, 400, 300, color.NRGBA{R: 200, G: 80, B: 80, A: 255})},
		{MediaType: "image/png", Path: "/tmp/lake.png", Data: encodeChatTestPNG(t, 320, 320, color.NRGBA{R: 80, G: 140, B: 220, A: 255})},
		{MediaType: "image/png", Data: encodeChatTestPNG(t, 600, 300, color.NRGBA{R: 80, G: 180, B: 100, A: 255})},
	}

	stripView := m.View()
	stripPlain := ui.StripANSI(stripView.Content)
	for _, want := range []string{"[1]", "[2]", "[3]", "↑ inspect"} {
		if !strings.Contains(stripPlain, want) {
			t.Fatalf("multi-image strip missing %q:\n%s", want, stripPlain)
		}
	}

	// Up selects image 1 and expands inspect preview.
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.selectedImage != 0 {
		t.Fatalf("selectedImage = %d, want 0", m.selectedImage)
	}
	// Right switches to lake.png (2/3).
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	if m.selectedImage != 1 {
		t.Fatalf("selectedImage = %d, want 1", m.selectedImage)
	}

	inspectView := m.View()
	if inspectView.Cursor != nil {
		t.Fatalf("expected composer cursor hidden while inspecting image, got %+v", inspectView.Cursor)
	}
	inspectPlain := ui.StripANSI(inspectView.Content)
	for _, want := range []string{"lake.png", "(2/3)", "320×320 · PNG", "← → switch", "Del remove", "Esc back"} {
		if !strings.Contains(inspectPlain, want) {
			t.Fatalf("inspect view missing %q:\n%s", want, inspectPlain)
		}
	}
	if strings.Contains(inspectPlain, "↑ inspect") {
		t.Fatalf("expanded inspect view should not keep ↑ inspect in status line:\n%s", inspectPlain)
	}

	// Delete removes lake.png and keeps inspect active on the remaining image.
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDelete})
	if len(m.images) != 2 || m.selectedImage != 1 {
		t.Fatalf("after delete: images=%d selected=%d, want 2 and 1", len(m.images), m.selectedImage)
	}

	// Left switches to image 1, Esc returns to typing with strip + cursor restored.
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	if m.selectedImage != 0 {
		t.Fatalf("selectedImage after left = %d, want 0", m.selectedImage)
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.selectedImage != -1 {
		t.Fatalf("selectedImage after esc = %d, want -1", m.selectedImage)
	}
	restored := m.View()
	if restored.Cursor == nil {
		t.Fatal("expected composer cursor restored after Esc")
	}
	if !strings.Contains(ui.StripANSI(restored.Content), "↑ inspect") {
		t.Fatalf("expected ↑ inspect restored after Esc:\n%s", ui.StripANSI(restored.Content))
	}
}

func TestComposerImageTrayBoundsNarrowAndShortTerminals(t *testing.T) {
	t.Setenv("TERM_LLM_IMAGE_PROTOCOL", "ansi")
	termimage.ClearCache()

	img := ImageAttachment{MediaType: "image/png", Data: encodeChatTestPNG(t, 400, 300, color.NRGBA{R: 120, G: 180, B: 220, A: 255})}

	// Short terminal collapses to 1-row compact text and exposes Esc back when selected.
	short := newTestChatModel(true)
	short.applyWindowSize(tea.WindowSizeMsg{Width: 60, Height: 10})
	short.images = []ImageAttachment{img}
	short.selectedImage = 0
	shortPlain := ui.StripANSI(short.View().Content)
	if strings.Contains(shortPlain, "▀") {
		t.Fatalf("short terminal should fall back to text instead of multi-row ANSI:\n%s", shortPlain)
	}
	if !strings.Contains(shortPlain, "[1/1]") || !strings.Contains(shortPlain, "Esc back") {
		t.Fatalf("short selected fallback missing badge or status hint:\n%s", shortPlain)
	}

	// Narrow terminal keeps every rendered line within terminal width.
	narrow := newTestChatModel(true)
	narrow.applyWindowSize(tea.WindowSizeMsg{Width: 18, Height: 24})
	narrow.images = []ImageAttachment{img}
	narrowView := narrow.View().Content
	if strings.Contains(ui.StripANSI(narrowView), "▀") {
		t.Fatalf("narrow terminal should fall back to compact text:\n%s", ui.StripANSI(narrowView))
	}
	for i, line := range strings.Split(narrowView, "\n") {
		if got := ansi.StringWidth(ui.StripANSI(line)); got > 18 {
			t.Fatalf("narrow line %d width = %d, want <= 18: %q", i, got, ui.StripANSI(line))
		}
	}
}

func TestAltScreenKittyComposerAndTranscriptImageLifecycle(t *testing.T) {
	t.Setenv("TERM_LLM_IMAGE_PROTOCOL", "kitty")
	termimage.ClearCache()

	m := newTestChatModel(true)
	m.streamRenderMinInterval = 0
	m.applyWindowSize(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.images = []ImageAttachment{
		{MediaType: "image/png", Data: encodeChatTestPNG(t, 400, 300, color.NRGBA{R: 210, G: 140, B: 60, A: 255})},
	}

	// Initial paste in composer: 1 direct upload (t=d) + 1 placement at column 3 (indent 2).
	v := m.View()
	if strings.Contains(v.Content, "\x1b_G") || strings.Contains(v.Content, viewportImageMarkerPrefix) {
		t.Fatalf("Kitty escape or marker leaked into view content: %q", v.Content)
	}
	if !strings.Contains(v.PostFrame, "a=t,t=d,f=100") || !strings.Contains(v.PostFrame, ";3H") {
		t.Fatalf("expected inline Kitty upload and indented placement in PostFrame: %q", v.PostFrame)
	}
	if strings.Contains(v.PostFrame, "t=f") {
		t.Fatalf("pasted thumbnail should not create temp-file Kitty upload: %q", v.PostFrame)
	}
	checkImageFrame(t, m, 1, 1, 0)
	// Unchanged frame converges to empty PostFrame.
	checkImageFrame(t, m, 0, 0, 0)

	// Expand with Up: deletes 4-row placement, uploads and places 8-row inspect preview.
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	checkImageFrame(t, m, 1, 1, 1)
	checkImageFrame(t, m, 0, 0, 0)

	// Collapse with Esc: deletes 8-row placement and reuses already-uploaded 4-row image ID.
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	checkImageFrame(t, m, 0, 1, 1)
	checkImageFrame(t, m, 0, 0, 0)

	// Send message: deletes composer placement and places same thumbnail in transcript
	// during streaming with zero re-upload.
	_, _ = m.sendMessage("check this box")
	sentView := m.View()
	sentPlain := ui.StripANSI(sentView.Content)
	for _, want := range []string{"check this box", "Image 1", "400×300 · PNG"} {
		if !strings.Contains(sentPlain, want) {
			t.Fatalf("transcript during streaming missing %q:\n%s", want, sentPlain)
		}
	}
	if strings.Contains(sentPlain, "[with: image 1]") || strings.Contains(sentPlain, "[image]") {
		t.Fatalf("transcript contained redundant image label:\n%s", sentPlain)
	}
	checkImageFrame(t, m, 0, 1, 1)
	checkImageFrame(t, m, 0, 0, 0)

	// Opening a modal hides the overlapping placement; closing restores it without re-upload.
	m.sideQuestion.Visible = true
	checkImageFrame(t, m, 0, 0, 1)
	m.sideQuestion.Visible = false
	checkImageFrame(t, m, 0, 1, 0)
}

func TestAltScreenKittyUserThumbnailsDoNotInterfereWithGeneratedImages(t *testing.T) {
	t.Setenv("TERM_LLM_IMAGE_PROTOCOL", "kitty")
	termimage.ClearCache()

	m := newTestChatModel(true)
	m.streamRenderMinInterval = 0
	m.applyWindowSize(tea.WindowSizeMsg{Width: 80, Height: 28})
	m.images = []ImageAttachment{
		{MediaType: "image/png", Data: encodeChatTestPNG(t, 400, 300, color.NRGBA{R: 160, G: 100, B: 220, A: 255})},
	}

	_, _ = m.sendMessage("edit this image")
	m.tracker.AddImageSegment(writeChatTestPNGSize(t, 120, 80))

	v := m.View()
	if strings.Contains(v.Content, "\x1b_G") || strings.Contains(v.Content, viewportImageMarkerPrefix) {
		t.Fatalf("controls leaked into viewport content: %q", v.Content)
	}
	if !strings.Contains(v.PostFrame, ";3H") || !strings.Contains(v.PostFrame, ";1H") {
		t.Fatalf("expected both indented user thumbnail (;3H) and col-1 generated image (;1H): %q", v.PostFrame)
	}
	checkImageFrame(t, m, 2, 2, 0)
	checkImageFrame(t, m, 0, 0, 0)
}

func TestInlineScrollbackUserTurnShowsThumbnailAndPreservesFileMetadata(t *testing.T) {
	img := ImageAttachment{
		MediaType: "image/png",
		Path:      "/tmp/lake.png",
		Data:      encodeChatTestPNG(t, 320, 320, color.NRGBA{R: 60, G: 120, B: 200, A: 255}),
	}

	t.Run("ansi with text and file", func(t *testing.T) {
		t.Setenv("TERM_LLM_IMAGE_PROTOCOL", "ansi")
		termimage.ClearCache()
		m := newTestChatModel(false)
		m.width = 80

		out := ui.StripANSI(m.formatInlineScrollbackUserTurn("inspect lake", []ImageAttachment{img}, []string{"notes.txt"}))
		for _, want := range []string{"❯ inspect lake", "▀", "lake.png", "320×320 · PNG", "[with: notes.txt]"} {
			if !strings.Contains(out, want) {
				t.Fatalf("inline scrollback missing %q:\n%s", want, out)
			}
		}
		if strings.Contains(out, "[with: image 1") {
			t.Fatalf("inline scrollback kept legacy image meta:\n%s", out)
		}
	})

	t.Run("kitty scrollback uses U=1 placeholders without temp files", func(t *testing.T) {
		t.Setenv("TERM_LLM_IMAGE_PROTOCOL", "kitty")
		termimage.ClearCache()
		m := newTestChatModel(false)
		m.width = 80

		raw := m.formatInlineScrollbackUserTurn("", []ImageAttachment{img}, nil)
		if !strings.Contains(raw, "a=t,t=d,f=100") || !strings.Contains(raw, "a=p,U=1") || !strings.Contains(raw, "\U0010eeee") {
			t.Fatalf("expected inline Kitty U=1 thumbnail in scrollback: %q", raw)
		}
		if strings.Contains(raw, "t=f") {
			t.Fatalf("inline scrollback Kitty thumbnail must not use temp files: %q", raw)
		}
		plain := ui.StripANSI(raw)
		if !strings.Contains(plain, "❯ ") || !strings.Contains(plain, "lake.png") || strings.Contains(plain, "[image]") {
			t.Fatalf("unexpected image-only Kitty scrollback text:\n%s", plain)
		}
	})

	t.Run("text fallback image-only omits redundant labels", func(t *testing.T) {
		t.Setenv("TERM_LLM_IMAGE_PROTOCOL", "none")
		m := newTestChatModel(false)
		m.width = 80

		out := ui.StripANSI(m.formatInlineScrollbackUserTurn("", []ImageAttachment{img}, []string{"spec.md"}))
		for _, want := range []string{"❯ [lake.png · 320×320 · PNG]", "[with: spec.md]"} {
			if !strings.Contains(out, want) {
				t.Fatalf("text fallback missing %q:\n%s", want, out)
			}
		}
		if strings.Contains(out, "[image]") || strings.Contains(out, "[with: image 1") {
			t.Fatalf("text fallback contained redundant label:\n%s", out)
		}
	})
}

func TestRepeatedAttachmentKeepsTwoKittyPlacementsAcrossSend(t *testing.T) {
	t.Setenv("TERM_LLM_IMAGE_PROTOCOL", "kitty")
	m := newTestChatModel(true)
	m.applyWindowSize(tea.WindowSizeMsg{Width: 72, Height: 24})
	img := ImageAttachment{MediaType: "image/png", Data: encodeChatTestPNG(t, 120, 120, color.NRGBA{G: 160, A: 255})}
	m.images = []ImageAttachment{img, img}
	checkImageFrame(t, m, 1, 2, 0)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	checkImageFrame(t, m, 0, 2, 2)
	checkImageFrame(t, m, 0, 0, 0)
	v := m.View()
	if strings.Contains(v.Content, viewportImageMarkerPrefix) || !strings.Contains(v.Content, "[2]") {
		t.Fatalf("expected two numbered user images: %q", ui.StripANSI(v.Content))
	}
}

func TestSteeredImageSurvivesViewportReset(t *testing.T) {
	for _, proto := range []string{"kitty", "ansi", "iterm2", "sixel"} {
		t.Run(proto, func(t *testing.T) {
			m := newImageStream(t)
			t.Setenv("TERM_LLM_IMAGE_PROTOCOL", proto)
			img := encodeChatTestPNG(t, 400, 300, color.NRGBA{R: 170, B: 150, A: 255})
			m.images = []ImageAttachment{{MediaType: "image/png", Data: img}}
			msg := core.Message{Role: core.RoleUser, Parts: append(m.imagePartList(), core.Part{Type: core.PartText, Text: "another one"})}
			m.images = nil
			m.Update(streamEventMsg{event: ui.SteeringEventWithMessage("another one", "s1", msg)})
			for _, size := range [][2]int{{60, 20}, {60, 22}, {50, 22}, {75, 22}} {
				m.applyWindowSize(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				v := m.View()
				body := ansi.Strip(v.Content)
				if !strings.Contains(body, "400×300") || strings.Contains(body, viewportImageMarkerPrefix) || strings.Contains(v.PostFrame, "a=p,") != (proto == "kitty") || proto != "kitty" && !strings.Contains(body, "▀") {
					t.Fatalf("lost steering thumbnail at %v: %q", size, strings.TrimSpace(body))
				}
				if v.PostFrameMsg != nil {
					m.Update(v.PostFrameMsg(nil))
				}
			}
		})
	}
}

func TestImageTrayRespectsDialogKeys(t *testing.T) {
	m := newTestChatModel(true)
	m.images = []ImageAttachment{{MediaType: "image/png"}}
	m.dialog.ShowContent("Help", "body")
	for _, code := range []rune{tea.KeyUp, tea.KeyDelete, tea.KeyEsc} {
		m.Update(tea.KeyPressMsg{Code: code})
	}
	if len(m.images) != 1 || m.selectedImage != -1 || m.dialog.IsOpen() {
		t.Fatalf("dialog did not own the keys: attachments=%d, selection=%d, open=%t", len(m.images), m.selectedImage, m.dialog.IsOpen())
	}
}

func TestImageTrayCleansUpOnCollapseAndSwitch(t *testing.T) {
	for _, action := range []string{"collapse", "switch"} {
		t.Run(action, func(t *testing.T) {
			t.Setenv("TERM_LLM_IMAGE_PROTOCOL", "kitty")
			m := newTestChatModel(true)
			m.images = []ImageAttachment{{MediaType: "image/png", Data: encodeChatTestPNG(t, 400, 300, color.NRGBA{R: 155, A: 255})}}
			m.applyWindowSize(tea.WindowSizeMsg{Width: 80, Height: 14})
			checkImageFrame(t, m, 1, 1, 0)
			cleanup := m.imageCleanupSequence()
			if action == "collapse" {
				before := m.viewport.Height()
				m.applyWindowSize(tea.WindowSizeMsg{Width: 80, Height: 11})
				if before != m.viewport.Height() || !m.imageTrayCompact {
					t.Fatalf("expected tray collapse at unchanged viewport height: %d -> %d, compact=%t", before, m.viewport.Height(), m.imageTrayCompact)
				}
			} else {
				next := newTestChatModel(true)
				m.handleSessionSwitched(sessionSwitchedMsg{model: next})
				m = next
			}
			if frame := m.View().PostFrame; cleanup == "" || !strings.Contains(frame, cleanup) {
				t.Fatalf("first frame did not remove previous image: want %q, frame length %d", cleanup, len(frame))
			}
		})
	}
}

func TestKittyThumbnailCacheReclaimsInactiveUploads(t *testing.T) {
	m := newImageStream(t)
	var first string
	for i := 0; i < idleImageCacheLimit+2; i++ {
		m.images = []ImageAttachment{{MediaType: "image/png", Data: encodeChatTestPNG(t, 64, 48, color.NRGBA{G: 80, R: uint8(i), A: 255})}}
		v := m.View()
		if i == 0 {
			first = m.imageCleanupSequence()
		}
		if i == idleImageCacheLimit+1 && (first == "" || !strings.Contains(v.PostFrame, first) || !strings.Contains(v.PostFrame, "a=p,")) {
			t.Fatal("cache trim did not release first upload and retain visible placement")
		}
		if v.PostFrameMsg == nil {
			t.Fatalf("missing image receipt for frame %d", i)
		}
		m.Update(v.PostFrameMsg(nil))
	}
	checkImageFrame(t, m, 0, 0, 0)
	if len(m.postFrameRenderCache) > idleImageCacheLimit+1 || len(m.ownedKittyImageIDs) > idleImageCacheLimit+1 {
		t.Fatal("retained inactive images beyond cache budget")
	}
}

func TestCompletedSteeredImageReturnsAfterCompactResize(t *testing.T) {
	m := newImageStream(t)
	m.images = []ImageAttachment{{MediaType: "image/png", Data: encodeChatTestPNG(t, 320, 200, color.NRGBA{R: 80, A: 255})}}
	msg := core.Message{Role: core.RoleUser, Parts: m.imagePartList()}
	m.images = nil
	m.Update(streamEventMsg{event: ui.SteeringEventWithMessage("[image]", "s1", msg)})
	m.streaming = false
	m.viewCache.completedStream = m.renderCompletedSegments(m.tracker.CompletedSegments())
	checkImageFrame(t, m, 1, 1, 0)
	m.applyWindowSize(tea.WindowSizeMsg{Width: 18, Height: 20})
	checkImageFrame(t, m, 0, 0, 0)
	m.applyWindowSize(tea.WindowSizeMsg{Width: 65, Height: 20})
	checkImageFrame(t, m, 1, 1, 0)
}
