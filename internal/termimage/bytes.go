package termimage

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	stdimage "image"
	"image/color"
	"image/png"
	"io"
	"math"
	"strings"
	"sync"

	"golang.org/x/image/draw"
)

const (
	decodedBytesCacheLimit     = 16
	decodedBytesCacheMaxMemory = 32 << 20
)

// ImageInfo describes image pixel dimensions and normalized format decoded from
// header metadata without decoding full pixel buffers.
type ImageInfo struct {
	Width  int
	Height int
	Format string
}

type decodedBytesEntry struct {
	img   stdimage.Image
	bytes int64
}

var (
	decodedBytesMu    sync.Mutex
	decodedBytesCache = make(map[string]decodedBytesEntry)
	decodedBytesOrder []string
	decodedBytesTotal int64
)

func clearBytesCaches() {
	decodedBytesMu.Lock()
	decodedBytesCache = make(map[string]decodedBytesEntry)
	decodedBytesOrder = nil
	decodedBytesTotal = 0
	decodedBytesMu.Unlock()
}

// ContentKeyForBytes returns a compact content-addressed cache key for raw
// image bytes.
func ContentKeyForBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%x", sum[:16])
}

// ResolveCellSize resolves terminal cell pixel dimensions using explicit
// overrides when positive, TTY ioctl detection otherwise, and default fallbacks.
func ResolveCellSize(cellW, cellH int) (int, int) {
	return resolveCellSize(Request{CellWidthPx: cellW, CellHeightPx: cellH})
}

// InspectBytes decodes image dimensions and format from header bytes only.
func InspectBytes(data []byte) (ImageInfo, error) {
	return InspectHeader(bytes.NewReader(data))
}

// InspectBase64 decodes image dimensions and format from a streaming base64
// prefix without decoding the entire payload into memory.
func InspectBase64(b64 string) (ImageInfo, error) {
	return InspectHeader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(strings.TrimSpace(b64))))
}

// InspectHeader reads only enough bytes to identify a supported thumbnail source.
func InspectHeader(src io.Reader) (ImageInfo, error) {
	cfg, format, err := stdimage.DecodeConfig(src)
	if err != nil {
		return ImageInfo{}, fmt.Errorf("decode image config: %w", err)
	}
	// A small compressed clipboard payload may still expand into an enormous
	// raster. Limit both the area and the longest edge before allocating it.
	const maxPixels = 50_000_000
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 32768 || cfg.Height > 32768 || cfg.Height > maxPixels/cfg.Width {
		return ImageInfo{}, fmt.Errorf("unsupported thumbnail source dimensions: %dx%d", cfg.Width, cfg.Height)
	}
	return ImageInfo{Width: cfg.Width, Height: cfg.Height, Format: strings.ToUpper(format)}, nil
}

// FitThumbnailCells computes aspect-preserving terminal cell dimensions for an
// image of imgW x imgH pixels inside maxCols x maxRows cells without upscaling
// small images beyond 1:1 native pixels.
func FitThumbnailCells(imgW, imgH, maxCols, maxRows, cellW, cellH int) (int, int) {
	if imgW <= 0 || imgH <= 0 {
		return 0, 0
	}
	maxCols = min(max(1, maxCols), len(rowColDiacritics))
	maxRows = min(max(1, maxRows), len(rowColDiacritics))
	if cellW <= 0 {
		cellW = DefaultCellWidthPx
	}
	if cellH <= 0 {
		cellH = DefaultCellHeightPx
	}
	maxPxW := float64(maxCols * cellW)
	maxPxH := float64(maxRows * cellH)
	scale := 1.0
	if float64(imgW) > maxPxW || float64(imgH) > maxPxH {
		scale = math.Min(maxPxW/float64(imgW), maxPxH/float64(imgH))
	}
	cols := int(math.Round(float64(imgW) * scale / float64(cellW)))
	rows := int(math.Round(float64(imgH) * scale / float64(cellH)))
	return max(1, min(cols, maxCols)), max(1, min(rows, maxRows))
}

// LookupViewportANSIBytes returns a cached ANSI thumbnail for key, cell
// dimensions, and background without decoding raw or base64 image payloads.
func LookupViewportANSIBytes(key string, cols, rows int, background color.Color) (Result, bool) {
	if strings.TrimSpace(key) == "" || cols < 1 || rows < 1 {
		return Result{}, false
	}
	bg := normalizeBackground(background)
	cacheKey := fmt.Sprintf("viewport-ansi-bytes\x00bytes:%s\x00%dx%d\x00%d,%d,%d,%d", key, cols, rows, bg.R, bg.G, bg.B, bg.A)
	return getCached(cacheKey)
}

// RenderViewportANSIBytes renders an ANSI half-block thumbnail for exact cell
// dimensions from in-memory bytes, reusing bounded decoded-source and render caches without writing temp files.
func RenderViewportANSIBytes(key string, data []byte, cols, rows int, background color.Color) (Result, error) {
	if cols < 1 || rows < 1 {
		return Result{Protocol: ProtocolANSI}, fmt.Errorf("invalid ANSI dimensions: %dx%d", cols, rows)
	}
	resolvedKey := resolveSourceKey(key, data)
	bg := normalizeBackground(background)
	cacheKey := fmt.Sprintf("viewport-ansi-bytes\x00%s\x00%dx%d\x00%d,%d,%d,%d", resolvedKey, cols, rows, bg.R, bg.G, bg.B, bg.A)
	if cached, ok := getCached(cacheKey); ok {
		return cached, nil
	}
	img, err := decodeCachedSource(resolvedKey, data)
	if err != nil {
		return Result{Protocol: ProtocolANSI, CacheKey: cacheKey}, err
	}
	result := renderANSICells(img, cols, rows, bg, cacheKey)
	putCached(cacheKey, result)
	return result, nil
}

// RenderKittyDirectBytes renders a direct-placement Kitty thumbnail transmitted
// inline via t=d (avoiding temporary files) with a fresh Kitty image ID and
// cached scaled PNG payload.
func RenderKittyDirectBytes(key string, data []byte, cols, rows, cellW, cellH int) (Result, error) {
	return renderKittyThumbnail(key, data, cols, rows, cellW, cellH, false)
}

// RenderKittyPlaceholderBytes creates a scrollback-safe placeholder grid.
func RenderKittyPlaceholderBytes(key string, data []byte, cols, rows, cellW, cellH int) (Result, error) {
	return renderKittyThumbnail(key, data, cols, rows, cellW, cellH, true)
}

func renderKittyThumbnail(key string, data []byte, cols, rows, cellW, cellH int, placeholder bool) (Result, error) {
	cellW, cellH = ResolveCellSize(cellW, cellH)
	if cols < 1 || rows < 1 || cols > len(rowColDiacritics) || rows > len(rowColDiacritics) || cellW > 2048/cols || cellH > 2048/rows {
		return Result{}, fmt.Errorf("invalid Kitty thumbnail dimensions: %dx%d", cols, rows)
	}
	resolvedKey, b64Data, err := encodedKittyThumbnailBase64(key, data, cols, rows, cellW, cellH)
	if err != nil {
		return Result{}, err
	}
	id := nextImageID()
	var upload bytes.Buffer
	upload.WriteString(KittyDeleteImageSequence(id))
	writeKittyPNG(&upload, fmt.Sprintf("a=t,t=d,f=100,i=%d,q=2,", id), "", b64Data)
	res := Result{Protocol: ProtocolKitty, Upload: upload.String(), ImageID: id, WidthCells: cols, HeightCells: rows, CellHeightPx: cellH, CacheKey: fmt.Sprintf("%s|%dx%d|kitty-id=%d", resolvedKey, cols, rows, id)}
	if placeholder {
		res.Place = KittyPlaceSequence(id, cols, rows)
		res.Display = kittyPlaceholderGrid(id, cols, rows)
	} else {
		res.Place = KittyDirectPlaceSequence(id, 0, cols, rows)
	}
	res.Full = res.Upload + res.Place + res.Display
	return res, nil
}

func resolveSourceKey(key string, data []byte) string {
	if key == "" {
		key = ContentKeyForBytes(data)
	}
	return "bytes:" + key
}

func decodeCachedSource(resolvedKey string, data []byte) (stdimage.Image, error) {
	if img, ok := getDecodedBytes(resolvedKey); ok {
		return img, nil
	}
	if _, err := InspectBytes(data); err != nil {
		return nil, err
	}
	img, _, err := stdimage.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode image: %w", err)
	}
	// Large screenshots exceed the per-source budget. Keep a bounded proxy
	// so switching between compact and inspect does not decode them twice.
	if size, ok := sourcePixelBytes(img); !ok || size > maxSourceCacheBytes {
		b := img.Bounds()
		const edge = 1024
		scale := max(b.Dx(), b.Dy(), edge)
		proxy := stdimage.NewRGBA(stdimage.Rect(0, 0, max(1, b.Dx()*edge/scale), max(1, b.Dy()*edge/scale)))
		draw.ApproxBiLinear.Scale(proxy, proxy.Bounds(), img, b, draw.Src, nil)
		img = proxy
	}
	putDecodedBytes(resolvedKey, img)
	return img, nil
}

func getDecodedBytes(key string) (stdimage.Image, bool) {
	decodedBytesMu.Lock()
	defer decodedBytesMu.Unlock()
	entry, ok := decodedBytesCache[key]
	if !ok {
		return nil, false
	}
	return entry.img, true
}

func putDecodedBytes(key string, img stdimage.Image) {
	n, ok := sourcePixelBytes(img)
	if !ok || n <= 0 || n > maxSourceCacheBytes {
		return
	}
	decodedBytesMu.Lock()
	defer decodedBytesMu.Unlock()
	if prev, exists := decodedBytesCache[key]; exists {
		decodedBytesTotal -= prev.bytes
		decodedBytesCache[key] = decodedBytesEntry{img: img, bytes: n}
		decodedBytesTotal += n
		return
	}
	for (len(decodedBytesCache) >= decodedBytesCacheLimit || decodedBytesTotal+n > decodedBytesCacheMaxMemory) && len(decodedBytesOrder) > 0 {
		oldest := decodedBytesOrder[0]
		decodedBytesOrder = decodedBytesOrder[1:]
		if evicted, ok := decodedBytesCache[oldest]; ok {
			decodedBytesTotal -= evicted.bytes
			delete(decodedBytesCache, oldest)
		}
	}
	decodedBytesCache[key] = decodedBytesEntry{img: img, bytes: n}
	decodedBytesOrder = append(decodedBytesOrder, key)
	decodedBytesTotal += n
}

func encodedKittyThumbnailBase64(key string, data []byte, cols, rows, cellW, cellH int) (string, string, error) {
	resolvedKey := resolveSourceKey(key, data)
	thumbKey := fmt.Sprintf("thumbnail-png\x00%s\x00%dx%d\x00%dx%d", resolvedKey, cols, rows, cellW, cellH)
	if cached, ok := getCached(thumbKey); ok {
		return resolvedKey, cached.Upload, nil
	}
	img, err := decodeCachedSource(resolvedKey, data)
	if err != nil {
		return "", "", err
	}
	scaled := scaledForCells(img, cols, rows, cellW, cellH)
	var pngBuf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&pngBuf, scaled); err != nil {
		return "", "", fmt.Errorf("encode thumbnail PNG: %w", err)
	}
	b64Data := base64.StdEncoding.EncodeToString(pngBuf.Bytes())
	// Cache only PNG data, never the session-specific identifiers or placements.
	putCached(thumbKey, Result{Upload: b64Data})
	return resolvedKey, b64Data, nil
}
