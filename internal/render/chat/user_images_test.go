package chat

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	xansi "github.com/charmbracelet/x/ansi"
	"github.com/term-llm/term-llm/internal/llm"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/termimage"
	"github.com/term-llm/term-llm/internal/testutil/must"
	"github.com/term-llm/term-llm/internal/ui"
	"github.com/term-llm/term-llm/internal/uploadstore"
)

func makeTestPNGBytes(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.Set(x, y, color.NRGBA{R: uint8((x * 3) % 255), G: uint8((y * 5) % 255), B: 180, A: 255})
		}
	}
	var buf bytes.Buffer
	must.NoErr(t, png.Encode(&buf, img), "encode PNG fixture")
	return buf.Bytes()
}

func TestRenderImageTray_SingleANSI(t *testing.T) {
	data := makeTestPNGBytes(t, 400, 300)
	res := RenderImageTray([]ImageTrayItem{{
		MediaType: "image/png",
		Data:      data,
	}}, ImageTrayOptions{
		Width:         80,
		SelectedIndex: -1,
		Protocol:      termimage.ProtocolANSI,
		CellWidthPx:   10,
		CellHeightPx:  20,
	})
	if res.Compact {
		t.Fatal("expected graphical ANSI thumbnail, got compact fallback")
	}
	if len(res.Lines) != 4 {
		t.Fatalf("tray rows = %d, want 4", len(res.Lines))
	}
	joined := ui.StripANSI(strings.Join(res.Lines, "\n"))
	if !strings.Contains(joined, "▀") {
		t.Fatalf("expected ANSI half-block thumbnail in %q", joined)
	}
	for _, want := range []string{"Image 1", "400×300 · PNG"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %q", want, joined)
		}
	}
}

func TestRenderImageTray_MultipleStripAndOverflow(t *testing.T) {
	items := []ImageTrayItem{
		{MediaType: "image/png", Data: makeTestPNGBytes(t, 400, 300)},
		{MediaType: "image/png", Path: "/tmp/lake.png", Data: makeTestPNGBytes(t, 320, 320)},
		{MediaType: "image/png", Data: makeTestPNGBytes(t, 600, 300)},
	}

	wide := RenderImageTray(items, ImageTrayOptions{
		Width:         80,
		SelectedIndex: -1,
		Protocol:      termimage.ProtocolANSI,
		CellWidthPx:   10,
		CellHeightPx:  20,
	})
	if wide.Compact {
		t.Fatal("expected multi-image thumbnail strip at width 80")
	}
	if len(wide.Lines) != 5 {
		t.Fatalf("multi-image strip rows = %d, want 5 (4 image + 1 label)", len(wide.Lines))
	}
	labelRow := ui.StripANSI(wide.Lines[4])
	for _, want := range []string{"[1]", "[2]", "[3]"} {
		if !strings.Contains(labelRow, want) {
			t.Fatalf("label row missing %q: %q", want, labelRow)
		}
	}

	// Many images at a constrained width should bound horizontally with +N overflow.
	many := make([]ImageTrayItem, 6)
	for i := range many {
		many[i] = ImageTrayItem{MediaType: "image/png", Data: makeTestPNGBytes(t, 400, 300)}
	}
	bounded := RenderImageTray(many, ImageTrayOptions{
		Width:         36,
		SelectedIndex: -1,
		Protocol:      termimage.ProtocolANSI,
		CellWidthPx:   10,
		CellHeightPx:  20,
	})
	if bounded.Compact {
		t.Fatal("expected bounded horizontal strip at width 36")
	}
	plainBounded := ui.StripANSI(strings.Join(bounded.Lines, "\n"))
	if !strings.Contains(plainBounded, "+") {
		t.Fatalf("expected +N overflow indicator in bounded strip: %q", plainBounded)
	}
	for i, line := range bounded.Lines {
		if got := xansi.StringWidth(ui.StripANSI(line)); got > 36 {
			t.Fatalf("bounded line %d width = %d, want <= 36", i, got)
		}
	}
}

func TestRenderImageTray_InspectSelectedUpTo8Rows(t *testing.T) {
	items := []ImageTrayItem{
		{MediaType: "image/png", Data: makeTestPNGBytes(t, 400, 300)},
		{MediaType: "image/png", Path: "/tmp/lake.png", Data: makeTestPNGBytes(t, 320, 320)},
		{MediaType: "image/png", Data: makeTestPNGBytes(t, 600, 300)},
	}

	res := RenderImageTray(items, ImageTrayOptions{
		Width:         80,
		MaxHeight:     12,
		SelectedIndex: 1,
		Protocol:      termimage.ProtocolANSI,
		CellWidthPx:   10,
		CellHeightPx:  20,
	})
	if res.Compact {
		t.Fatal("expected expanded inspect preview")
	}
	if len(res.Lines) != 8 {
		t.Fatalf("inspect rows = %d, want 8", len(res.Lines))
	}
	plain := ui.StripANSI(strings.Join(res.Lines, "\n"))
	for _, want := range []string{"▎", "lake.png", "(2/3)", "320×320 · PNG", "← → switch", "Del remove", "Esc back"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("inspect preview missing %q: %q", want, plain)
		}
	}

	// Short height budget bounds inspect preview cleanly.
	short := RenderImageTray(items, ImageTrayOptions{
		Width:         80,
		MaxHeight:     5,
		SelectedIndex: 1,
		Protocol:      termimage.ProtocolANSI,
		CellWidthPx:   10,
		CellHeightPx:  20,
	})
	if len(short.Lines) > 5 {
		t.Fatalf("short inspect rows = %d, want <= 5", len(short.Lines))
	}
}

func TestRenderImageTray_TextNarrowAndShortFallbacks(t *testing.T) {
	items := []ImageTrayItem{
		{MediaType: "image/png", Data: makeTestPNGBytes(t, 400, 300)},
		{MediaType: "image/png", Path: "/tmp/lake.png", Data: makeTestPNGBytes(t, 320, 320)},
	}

	textSingle := RenderImageTray(items[:1], ImageTrayOptions{Width: 80, SelectedIndex: -1, Protocol: termimage.ProtocolNone})
	if !textSingle.Compact || len(textSingle.Lines) != 1 || ui.StripANSI(textSingle.Lines[0]) != "[Image 1 · 400×300 · PNG]" {
		t.Fatalf("unexpected text single fallback: %+v", textSingle)
	}

	textMulti := RenderImageTray(items, ImageTrayOptions{Width: 80, SelectedIndex: -1, Protocol: termimage.ProtocolNone})
	if !textMulti.Compact || len(textMulti.Lines) != 1 || ui.StripANSI(textMulti.Lines[0]) != "[1 400×300] [2 320×320]" {
		t.Fatalf("unexpected text multi fallback: %+v", textMulti)
	}

	textSelected := RenderImageTray(items, ImageTrayOptions{Width: 80, SelectedIndex: 1, Protocol: termimage.ProtocolNone})
	if !textSelected.Compact || len(textSelected.Lines) != 1 || ui.StripANSI(textSelected.Lines[0]) != "[2/2] lake.png · 320×320 · PNG" {
		t.Fatalf("unexpected text selected fallback: %+v", textSelected)
	}

	narrow := RenderImageTray(items[:1], ImageTrayOptions{Width: 16, SelectedIndex: -1, Protocol: termimage.ProtocolANSI})
	if !narrow.Compact || len(narrow.Lines) != 1 || xansi.StringWidth(ui.StripANSI(narrow.Lines[0])) > 16 {
		t.Fatalf("unexpected narrow fallback: %+v", narrow)
	}

	short := RenderImageTray(items[:1], ImageTrayOptions{Width: 80, MaxHeight: 3, SelectedIndex: -1, Protocol: termimage.ProtocolANSI})
	if !short.Compact || len(short.Lines) != 1 {
		t.Fatalf("unexpected short fallback: %+v", short)
	}
}

func TestMessageBlockRenderer_UserMessageWithPNGAndFilePreservesFileMetadata(t *testing.T) {
	t.Setenv("TERM_LLM_IMAGE_PROTOCOL", "ansi")
	pngBytes := makeTestPNGBytes(t, 320, 240)
	b64 := base64.StdEncoding.EncodeToString(pngBytes)

	text := "review this\n\n" + llm.EmbeddedFileIntro + "\n\n" + llm.FormatEmbeddedFileText("notes.txt", "text/plain", "secret body\n")
	msg := &session.Message{
		ID:          1,
		Role:        core.RoleUser,
		TextContent: text,
		Parts: []core.Part{
			{Type: core.PartImage, ImagePath: "/tmp/uploads/pasted_image_12345.png", ImageData: &core.ToolImageData{MediaType: "image/png", Base64: b64}},
			{Type: core.PartText, Text: text},
		},
	}

	const width = 64
	renderer := NewMessageBlockRenderer(width, nil, false)
	block := renderer.Render(msg)
	plain := ui.StripANSI(block.Rendered)

	for _, want := range []string{"review this", "▀", "Image 1", "320×240 · PNG", "[with: notes.txt]"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("rendered user message missing %q:\n%s", want, plain)
		}
	}
	for _, unwanted := range []string{"pasted_image_", "[with: image 1", "secret body"} {
		if strings.Contains(plain, unwanted) {
			t.Fatalf("rendered user message contained unwanted %q:\n%s", unwanted, plain)
		}
	}

	lines := strings.Split(block.Rendered, "\n")
	for i, line := range lines[:len(lines)-2] {
		if got := xansi.StringWidth(ui.StripANSI(line)); got != width {
			t.Fatalf("user message row %d width = %d, want %d: %q", i, got, width, ui.StripANSI(line))
		}
	}

	// Image-only + file preserves file metadata without redundant [image] or [attachments].
	fileText := llm.FormatEmbeddedFileText("notes.txt", "text/plain", "secret body\n")
	imageOnlyMsg := &session.Message{
		ID:          2,
		Role:        core.RoleUser,
		TextContent: "[image 1]",
		Parts: []core.Part{
			{Type: core.PartImage, ImagePath: "/tmp/lake.png", ImageData: &core.ToolImageData{MediaType: "image/png", Base64: b64}},
			{Type: core.PartFile, Text: fileText, FileData: &core.ToolFileData{Filename: "notes.txt"}},
		},
	}
	imageOnlyBlock := renderer.Render(imageOnlyMsg)
	imageOnlyPlain := ui.StripANSI(imageOnlyBlock.Rendered)
	for _, want := range []string{"❯ ", "lake.png", "320×240 · PNG", "[with: notes.txt]"} {
		if !strings.Contains(imageOnlyPlain, want) {
			t.Fatalf("image-only+file message missing %q:\n%s", want, imageOnlyPlain)
		}
	}
	for _, unwanted := range []string{"[image]", "[attachments]", "[with: image 1"} {
		if strings.Contains(imageOnlyPlain, unwanted) {
			t.Fatalf("image-only+file message contained redundant %q:\n%s", unwanted, imageOnlyPlain)
		}
	}
	if !strings.Contains(imageOnlyBlock.UserPreview, "lake.png") {
		t.Fatalf("image-only UserPreview = %q, want lake.png summary", imageOnlyBlock.UserPreview)
	}
}

func TestUserImageHistoryDoesNotOpenArbitraryPaths(t *testing.T) {
	t.Setenv("TERM_LLM_IMAGE_PROTOCOL", "ansi")
	path := filepath.Join(t.TempDir(), "reference.png")
	must.NoErr(t, os.WriteFile(path, makeTestPNGBytes(t, 100, 80), 0600))
	msg := &session.Message{Role: core.RoleUser, Parts: []core.Part{{Type: core.PartImage, ImagePath: path}}}
	plain := ui.StripANSI(NewMessageBlockRenderer(62, nil, false).Render(msg).Rendered)
	if !strings.Contains(plain, "reference.png") || strings.Contains(plain, "100×80") || strings.Contains(plain, "▀") {
		t.Fatalf("expected filename without reading a non-upload path, got %q", plain)
	}
}

func TestUserImageUploadDefersPixelsUntilVisible(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("TERM_LLM_IMAGE_PROTOCOL", "ansi")
	data := makeTestPNGBytes(t, 300, 200)
	path, ok := uploadstore.SaveImageDataToUploads(&core.ToolImageData{MediaType: "image/png", Base64: base64.StdEncoding.EncodeToString(data)})
	if !ok {
		t.Fatal("could not save test upload")
	}
	msg := &session.Message{Role: core.RoleUser, Parts: []core.Part{{Type: core.PartImage, ImagePath: path}}}
	r := NewMessageBlockRenderer(72, nil, false)
	var reserved ImageTrayItem
	r.SetUserImageRenderer(func(req ImageSlotRequest) ImageSlotRender {
		reserved = req.Item
		return ImageSlotRender{Handled: true, Rows: make([]string, req.Rows)}
	})
	r.Render(msg)
	if reserved.Width != 300 || reserved.Height != 200 || reserved.Data != nil || reserved.Base64 != "" {
		t.Fatalf("wanted header-only slot, got %dx%d with %d bytes", reserved.Width, reserved.Height, len(reserved.Data))
	}
	pixels, key := reserved.ThumbnailBytes()
	if !bytes.Equal(pixels, data) || key != termimage.ContentKeyForBytes(data) || reserved.Data != nil {
		t.Fatal("visible upload did not resolve to original bytes and key")
	}
	must.NoErr(t, os.Remove(path))
	if pixels, _ := reserved.ThumbnailBytes(); len(pixels) > 0 {
		t.Fatal("kept pixels for removed upload")
	}
}
