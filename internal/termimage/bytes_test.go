package termimage

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func encodeTestPNGBytes(t *testing.T, width, height int, pixel func(x, y int) color.Color) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.Set(x, y, pixel(x, y))
		}
	}
	var buf bytes.Buffer
	must.NoErr(t, png.Encode(&buf, img), "encode test PNG")
	return buf.Bytes()
}

func TestInspectBytesAndBase64(t *testing.T) {
	data := encodeTestPNGBytes(t, 320, 240, func(x, y int) color.Color {
		return color.NRGBA{R: 120, G: 160, B: 200, A: 255}
	})

	info, err := InspectBytes(data)
	must.NoErr(t, err, "InspectBytes")
	if info.Width != 320 || info.Height != 240 || info.Format != "PNG" {
		t.Fatalf("InspectBytes() = %+v, want 320x240 PNG", info)
	}

	b64Info, err := InspectBase64(base64.StdEncoding.EncodeToString(data))
	must.NoErr(t, err, "InspectBase64")
	if b64Info != info {
		t.Fatalf("InspectBase64() = %+v, want %+v", b64Info, info)
	}

	if _, err := InspectBytes([]byte("not an image")); err == nil {
		t.Fatal("expected error for invalid bytes")
	}
	if _, err := InspectBase64("aGVsbG8="); err == nil {
		t.Fatal("expected error for invalid base64 image")
	}
}

func TestFitThumbnailCells(t *testing.T) {
	tests := []struct {
		name               string
		imgW, imgH         int
		maxCols, maxRows   int
		wantCols, wantRows int
	}{
		{name: "4:3 compact 4 rows", imgW: 1024, imgH: 768, maxCols: 16, maxRows: 4, wantCols: 11, wantRows: 4},
		{name: "4:3 inspect 8 rows", imgW: 1024, imgH: 768, maxCols: 24, maxRows: 8, wantCols: 21, wantRows: 8},
		{name: "square compact 4 rows", imgW: 960, imgH: 960, maxCols: 16, maxRows: 4, wantCols: 8, wantRows: 4},
		{name: "square inspect 8 rows", imgW: 960, imgH: 960, maxCols: 24, maxRows: 8, wantCols: 16, wantRows: 8},
		{name: "wide screenshot compact", imgW: 1210, imgH: 592, maxCols: 16, maxRows: 4, wantCols: 16, wantRows: 4},
		{name: "wide screenshot inspect", imgW: 1210, imgH: 592, maxCols: 24, maxRows: 8, wantCols: 24, wantRows: 6},
		{name: "small icon not upscaled", imgW: 20, imgH: 20, maxCols: 16, maxRows: 4, wantCols: 2, wantRows: 1},
		{name: "very wide banner", imgW: 4000, imgH: 200, maxCols: 16, maxRows: 4, wantCols: 16, wantRows: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cols, rows := FitThumbnailCells(tt.imgW, tt.imgH, tt.maxCols, tt.maxRows, 10, 20)
			if cols != tt.wantCols || rows != tt.wantRows {
				t.Fatalf("FitThumbnailCells(%dx%d, max %dx%d) = %dx%d, want %dx%d",
					tt.imgW, tt.imgH, tt.maxCols, tt.maxRows, cols, rows, tt.wantCols, tt.wantRows)
			}
		})
	}
}

func TestRenderKittyDirectBytes_NoTempFilesAndReusesScaledPayload(t *testing.T) {
	ClearCache()
	tmpDir := t.TempDir()
	t.Setenv("TMPDIR", tmpDir)

	data := encodeTestPNGBytes(t, 400, 300, func(x, y int) color.Color {
		return color.NRGBA{R: uint8(x % 255), G: uint8(y % 255), B: 180, A: 255}
	})
	key := ContentKeyForBytes(data)

	first, err := RenderKittyDirectBytes(key, data, 11, 4, 10, 20)
	must.NoErr(t, err, "first RenderKittyDirectBytes")
	if first.Protocol != ProtocolKitty || first.ImageID == 0 {
		t.Fatalf("unexpected result: %+v", first)
	}
	if first.WidthCells != 11 || first.HeightCells != 4 || first.CellHeightPx != 20 {
		t.Fatalf("dimensions = %dx%d cellH=%d, want 11x4 cellH=20", first.WidthCells, first.HeightCells, first.CellHeightPx)
	}
	if !strings.Contains(first.Upload, "a=t,t=d,f=100") {
		t.Fatalf("direct bytes upload should use inline t=d transmission: %q", first.Upload)
	}
	if strings.Contains(first.Upload, "t=f") {
		t.Fatalf("direct bytes upload must not write temp files: %q", first.Upload)
	}
	entries, err := os.ReadDir(tmpDir)
	must.NoErr(t, err, "ReadDir TMPDIR")
	if len(entries) != 0 {
		t.Fatalf("RenderKittyDirectBytes created temp entries in TMPDIR: %d", len(entries))
	}

	second, err := RenderKittyDirectBytes(key, data, 11, 4, 10, 20)
	must.NoErr(t, err, "second RenderKittyDirectBytes")
	if second.ImageID == first.ImageID {
		t.Fatalf("second render reused Kitty image ID %d", first.ImageID)
	}
}

func TestRenderKittyPlaceholderBytes_ScrollbackGrid(t *testing.T) {
	ClearCache()
	data := encodeTestPNGBytes(t, 200, 200, func(x, y int) color.Color {
		return color.NRGBA{R: 200, G: 100, B: 50, A: 255}
	})

	res, err := RenderKittyPlaceholderBytes("", data, 8, 4, 10, 20)
	must.NoErr(t, err, "RenderKittyPlaceholderBytes")
	if !strings.Contains(res.Upload, "a=t,t=d,f=100") || !strings.Contains(res.Place, "a=p,U=1") {
		t.Fatalf("unexpected placeholder upload/place: upload=%q place=%q", res.Upload, res.Place)
	}
	lines := strings.Split(res.Display, "\n")
	if len(lines) != 4 {
		t.Fatalf("placeholder rows = %d, want 4", len(lines))
	}
	for i, line := range lines {
		if got := ansi.StringWidth(line); got != 8 {
			t.Fatalf("row %d width = %d, want 8", i, got)
		}
		if !strings.Contains(line, "\U0010eeee") {
			t.Fatalf("row %d missing placeholder rune: %q", i, line)
		}
	}
}

func TestRenderViewportANSIBytes_CompositesBackgroundAndCaches(t *testing.T) {
	ClearCache()
	data := encodeTestPNGBytes(t, 16, 16, func(x, y int) color.Color {
		return color.NRGBA{R: 0, G: 0, B: 0, A: 0}
	})
	bg := color.NRGBA{R: 60, G: 56, B: 54, A: 255}

	first, err := RenderViewportANSIBytes("", data, 6, 4, bg)
	must.NoErr(t, err, "first RenderViewportANSIBytes")
	if first.WidthCells != 6 || first.HeightCells != 4 {
		t.Fatalf("cells = %dx%d, want 6x4", first.WidthCells, first.HeightCells)
	}
	if !strings.Contains(first.Display, "\x1b[38;2;60;56;54m") {
		t.Fatalf("transparent pixels should composite against provided background: %q", first.Display)
	}
	lines := strings.Split(first.Display, "\n")
	if len(lines) != 4 {
		t.Fatalf("ANSI lines = %d, want 4", len(lines))
	}
	for i, line := range lines {
		if got := ansi.StringWidth(line); got != 6 {
			t.Fatalf("row %d width = %d, want 6", i, got)
		}
	}

	second, err := RenderViewportANSIBytes("", data, 6, 4, bg)
	must.NoErr(t, err, "second RenderViewportANSIBytes")
	if second.Display != first.Display || second.CacheKey != first.CacheKey {
		t.Fatalf("expected cached ANSI result on repeated call")
	}
}

func TestThumbnailRefusesExcessiveImageDimensions(t *testing.T) {
	// Reject an extreme edge from the header, before scaling or allocating a decoded source.
	data := encodeTestPNGBytes(t, 32769, 1, func(x, y int) color.Color { return color.Black })
	if _, err := InspectBytes(data); err == nil {
		t.Fatal("oversized thumbnail source accepted")
	}
	if _, err := RenderKittyDirectBytes("", data, 12, 4, 10, 20); err == nil {
		t.Fatal("rendered oversized thumbnail source")
	}
}

func TestLargeThumbnailReusesBoundedSourceAcrossSizes(t *testing.T) {
	ClearCache()
	t.Cleanup(ClearCache)
	var encoded bytes.Buffer
	must.NoErr(t, png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 2048, 1200))))
	key := ContentKeyForBytes(encoded.Bytes())
	_, err := RenderKittyDirectBytes(key, encoded.Bytes(), 14, 4, 10, 20)
	must.NoErr(t, err)
	// A different output size must be rendered from the cached proxy, even
	// if the caller no longer holds the multi-megapixel original.
	_, err = RenderKittyDirectBytes(key, nil, 24, 8, 10, 20)
	must.NoErr(t, err)
	img, ok := getDecodedBytes(resolveSourceKey(key, nil))
	if !ok || img.Bounds().Dx() != 1024 || img.Bounds().Dy() != 600 {
		t.Fatal("expected a bounded, proportional source proxy")
	}
}
