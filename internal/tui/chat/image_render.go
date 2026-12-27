package chat

import (
	"fmt"
	"hash/fnv"
	"image/color"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/term-llm/term-llm/internal/llm/core"
	render "github.com/term-llm/term-llm/internal/render/chat"
	"github.com/term-llm/term-llm/internal/termimage"
	"github.com/term-llm/term-llm/internal/ui"
)

const chatImageMaxRows = 30
const viewportImageMarkerPrefix = render.ViewportImageMarkerPrefix

type viewportImageArtifact struct {
	Key         string
	Path        string
	Thumbnail   *render.ImageTrayItem
	Background  color.Color
	ANSI        bool
	Upload      string
	Place       string
	Rows        []string
	WidthCells  int
	HeightCells int
}

func (a viewportImageArtifact) isDirectKitty() bool {
	return !a.ANSI && (a.Path != "" || a.Thumbnail != nil)
}

type viewportImageBlock struct {
	Key         string
	StartLine   int
	Col         int
	WidthCells  int
	HeightCells int
	Inline      bool
}

type postFrameImageState struct {
	ImageID      uint32
	PlacementID  uint32
	WidthCells   int
	HeightCells  int
	CellHeightPx int
	CropStartPx  int
	CropHeightPx int
	ScreenRow    int
	ScreenCol    int
	Upload       string
}

type postFrameImageReceipt struct {
	Generation    uint64
	Reset         bool
	Prefix        string
	LegacyUploads []string
	UploadedIDs   []uint32
	Images        map[string]postFrameImageState
}

func (m *Model) configureImageRenderer() {
	if m == nil || m.chatRenderer == nil {
		return
	}
	if m.altScreen {
		m.chatRenderer.SetImageRenderer(m.renderViewportImageArtifact)
		m.chatRenderer.SetUserImageRenderer(m.renderViewportUserImageSlot)
		return
	}
	m.chatRenderer.SetImageRenderer(nil)
	m.chatRenderer.SetUserImageRenderer(nil)
}

func (m *Model) imageArtifactRenderer() ui.ImageArtifactRenderer {
	if m == nil || !m.altScreen {
		return nil
	}
	return m.renderViewportImageArtifact
}

func (m *Model) renderViewportImageArtifact(path string) ui.ImageArtifact {
	path = strings.TrimSpace(path)
	artifact := ui.ImageArtifact{Caption: ui.ImageArtifactCaptionAtWidth(path, m.width)}
	if path == "" {
		return artifact
	}

	stableKey := m.viewportImageStableKey(path)
	if existing, ok := m.viewportImageArtifacts[render.ViewportImageToken(stableKey)]; ok {
		artifact.Display = render.ViewportImageMarkerGrid(existing.Key, existing.HeightCells)
		artifact.CacheKey = stableKey
		artifact.Height = existing.HeightCells
		return artifact
	}

	result, err := termimage.Render(termimage.Request{
		Path:               path,
		MaxCols:            m.imageMaxCols(),
		MaxRows:            m.imageMaxRows(),
		Mode:               termimage.ModeViewport,
		DirectPlacement:    m.altScreen,
		DeferANSI:          true,
		Protocol:           termimage.ProtocolAuto,
		Background:         m.imageBackground(),
		AllowEscapeUploads: true,
	})
	if err != nil {
		artifact.Warnings = append(artifact.Warnings, err.Error())
		return artifact
	}

	termimage.Debugf(termimage.DefaultEnvironment(), "chat render image path=%s protocol=%s cells=%dx%d viewport=%dx%d model=%dx%d upload=%d display=%d", path, result.Protocol, result.WidthCells, result.HeightCells, m.viewport.Width(), m.viewport.Height(), m.width, m.height, len(result.Upload), len(result.Display))

	artifact.Display = result.Display
	artifact.Upload = result.Upload
	artifact.CacheKey = result.CacheKey
	artifact.Height = result.HeightCells
	artifact.Warnings = append(artifact.Warnings, result.Warnings...)

	if (result.Protocol == termimage.ProtocolKitty || result.Protocol == termimage.ProtocolANSI) && result.HeightCells > 0 {
		key := stableKey
		token := render.ViewportImageToken(key)
		if m.viewportImageArtifacts == nil {
			m.viewportImageArtifacts = make(map[string]viewportImageArtifact)
		}
		m.viewportImageArtifacts[token] = viewportImageArtifact{
			Key:         token,
			Path:        path,
			ANSI:        result.Protocol == termimage.ProtocolANSI,
			WidthCells:  result.WidthCells,
			HeightCells: result.HeightCells,
		}
		artifact.Display = render.ViewportImageMarkerGrid(token, result.HeightCells)
		artifact.Upload = ""
		return artifact
	}

	if artifact.Upload != "" {
		key := artifact.CacheKey
		if key == "" {
			key = fmt.Sprintf("%s|%s|%dx%d", path, result.Protocol, result.WidthCells, result.HeightCells)
		}
		m.queueImageUpload(key, artifact.Upload)
	}

	return artifact
}

func (m *Model) viewportImageStableKey(path string) string {
	if m == nil {
		return path
	}
	meta := ""
	if stat, err := os.Stat(path); err == nil {
		meta = fmt.Sprintf("|mtime:%d|size:%d", stat.ModTime().UnixNano(), stat.Size())
	}
	// A terminal erase can invalidate acknowledgements without changing
	// the layout. The artifact map itself is cleared on a layout reset.
	return fmt.Sprintf("%s%s|%dx%d", path, meta, m.imageMaxCols(), m.imageMaxRows())
}

func (m *Model) postFrameImageCompositionEnabled() bool {
	if m == nil {
		return false
	}
	m.postFrameImageMu.Lock()
	defer m.postFrameImageMu.Unlock()
	return !m.postFrameRetryDisabled || m.postFrameFailureGeneration != m.imageGeneration
}

func (m *Model) beginPostFrameImageComposition() {
	if m == nil || !m.altScreen || m.externalProcessActive || m.quitting {
		return
	}
	m.postFrameImageMu.Lock()
	defer m.postFrameImageMu.Unlock()
	if m.postFrameRenderCache == nil {
		m.postFrameRenderCache = make(map[string]postFrameImageState)
	}
	if m.postFrameKnownImages == nil {
		m.postFrameKnownImages = make(map[string]postFrameImageState)
	}
	if m.postFrameUploadedImages == nil {
		m.postFrameUploadedImages = make(map[uint32]struct{})
	}
	m.postFrameCurrentImages = make(map[string]postFrameImageState)
	m.postFrameImageUploadSeq = ""
	m.postFrameImagePlaceSeq = ""
}

// Cache the viewport's placements alongside its text, before applying panels.
// A cached viewport can outlive a dialog or a full-screen browser; the last
// frame sent to the terminal is not necessarily the underlying viewport.
func (m *Model) syncViewportImageCache(refreshed bool) {
	m.postFrameImageMu.Lock()
	defer m.postFrameImageMu.Unlock()
	if refreshed {
		m.postFrameLastImages = clonePostFrameImageStates(m.postFrameCurrentImages)
	} else {
		m.postFrameCurrentImages = clonePostFrameImageStates(m.postFrameLastImages)
	}
}

// Direct placements sit above the text grid. Hide only images that would
// obscure a panel; keep the uploaded data for reuse.
func (m *Model) hideImagesBehindRect(x, y, width, height int) {
	if width <= 0 || height <= 0 {
		return
	}
	m.postFrameImageMu.Lock()
	defer m.postFrameImageMu.Unlock()
	for key, img := range m.postFrameCurrentImages {
		if x < img.ScreenCol+img.WidthCells && x+width > img.ScreenCol && y < img.ScreenRow+img.HeightCells && y+height > img.ScreenRow {
			delete(m.postFrameCurrentImages, key)
		}
	}
}

func (m *Model) resetPostFrameCurrentImages() {
	if m == nil || !m.altScreen {
		return
	}
	m.postFrameImageMu.Lock()
	clear(m.postFrameCurrentImages)
	m.postFrameImageMu.Unlock()
}

func (m *Model) visibleANSIRows(art viewportImageArtifact) []string {
	if m == nil || art.WidthCells <= 0 || art.HeightCells <= 0 {
		return nil
	}
	bg := art.Background
	if bg == nil {
		bg = m.imageBackground()
	}
	var (
		result termimage.Result
		err    error
	)
	if art.Thumbnail != nil {
		if cached, ok := termimage.LookupViewportANSIBytes(art.Thumbnail.ContentKey, art.WidthCells, art.HeightCells, bg); ok && cached.Display != "" {
			return strings.Split(cached.Display, "\n")
		}
		data, key := art.Thumbnail.ThumbnailBytes()
		result, err = termimage.RenderViewportANSIBytes(key, data, art.WidthCells, art.HeightCells, bg)
	} else {
		if art.Path == "" {
			return nil
		}
		result, err = termimage.RenderViewportANSI(art.Path, art.WidthCells, art.HeightCells, bg)
	}
	if err != nil {
		termimage.Debugf(termimage.DefaultEnvironment(), "chat viewport ANSI image render failed path=%s err=%v", art.Path, err)
		return nil
	}
	if result.Display == "" {
		return nil
	}
	return strings.Split(result.Display, "\n")
}

func (m *Model) queuePostFrameViewportImage(art viewportImageArtifact, blockStartLine, startRow, rows, screenRow int) {
	m.queuePostFrameViewportBlock(art, viewportImageBlock{Key: art.Key, StartLine: blockStartLine, WidthCells: art.WidthCells, HeightCells: art.HeightCells, Inline: art.Thumbnail != nil}, startRow, rows, screenRow)
}

func (m *Model) queuePostFrameViewportBlock(art viewportImageArtifact, block viewportImageBlock, startRow, rows, screenRow int) {
	if m == nil || !art.isDirectKitty() || rows <= 0 || screenRow < 0 || screenRow >= m.height {
		return
	}
	var (
		base postFrameImageState
		ok   bool
	)
	if art.Thumbnail != nil {
		base, ok = m.postFrameDirectThumbnailRender(art)
	} else {
		base, ok = m.postFrameDirectRender(art)
	}
	if !ok {
		return
	}
	startRow = max(0, startRow)
	rows = min(rows, base.HeightCells-startRow, m.height-screenRow)
	if rows <= 0 {
		return
	}

	// Repeated references share the raster but not the placement. Keep each
	// occurrence's ID stable as the visible source rectangle changes.
	placementKey := fmt.Sprintf("%s:direct:%d", art.Key, block.StartLine)
	if block.Col > 0 {
		placementKey = fmt.Sprintf("%s:direct:%d:%d", art.Key, block.StartLine, block.Col)
	}
	state := base
	state.PlacementID = postFramePlacementID(placementKey)
	state.HeightCells = rows
	state.ScreenRow = screenRow
	state.ScreenCol = block.Col
	if rows != base.HeightCells {
		state.CropStartPx = startRow * base.CellHeightPx
		state.CropHeightPx = rows * base.CellHeightPx
	}

	m.postFrameImageMu.Lock()
	defer m.postFrameImageMu.Unlock()
	if m.postFrameCurrentImages == nil {
		m.postFrameCurrentImages = make(map[string]postFrameImageState)
	}
	m.postFrameCurrentImages[placementKey] = state
	m.addOwnedKittyImageID(state.ImageID)
}

func (m *Model) postFrameDirectRender(art viewportImageArtifact) (postFrameImageState, bool) {
	m.postFrameImageMu.Lock()
	state, cached := m.postFrameRenderCache[art.Key]
	m.postFrameImageMu.Unlock()
	if cached {
		return state, true
	}

	result, err := termimage.Render(termimage.Request{
		Path:               art.Path,
		MaxCols:            m.imageMaxCols(),
		MaxRows:            m.imageMaxRows(),
		Mode:               termimage.ModeOneShot,
		DirectPlacement:    true,
		Protocol:           termimage.ProtocolKitty,
		Background:         m.imageBackground(),
		AllowEscapeUploads: true,
		SourceCache:        &m.imageSourceCache,
	})
	if err != nil || result.ImageID == 0 || result.WidthCells <= 0 || result.HeightCells <= 0 {
		if err != nil {
			termimage.Debugf(termimage.DefaultEnvironment(), "chat post-frame image render failed path=%s err=%v", art.Path, err)
		}
		return postFrameImageState{}, false
	}

	state = postFrameImageState{
		ImageID:      result.ImageID,
		WidthCells:   result.WidthCells,
		HeightCells:  result.HeightCells,
		CellHeightPx: result.CellHeightPx,
		Upload:       result.Upload,
	}
	m.postFrameImageMu.Lock()
	if m.postFrameRenderCache == nil {
		m.postFrameRenderCache = make(map[string]postFrameImageState)
	}
	m.postFrameRenderCache[art.Key] = state
	m.postFrameImageMu.Unlock()
	return state, true
}

func postFramePlacementID(key string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	id := h.Sum32()
	if id == 0 {
		return 1
	}
	return id
}

// Allow a working set for scrolling and inspect toggles, not a permanent
// terminal upload for every image the user ever pasted. Called under the
// post-frame lock. Keep cached viewport placements even behind open panels.
const idleImageCacheLimit = 64

func (m *Model) trimPostFrameImageCache() {
	if len(m.postFrameRenderCache) <= idleImageCacheLimit+len(m.postFrameCurrentImages)+len(m.postFrameLastImages) {
		return
	}
	keep := make(map[uint32]struct{})
	for _, images := range []map[string]postFrameImageState{m.postFrameCurrentImages, m.postFrameLastImages} {
		for _, state := range images {
			keep[state.ImageID] = struct{}{}
		}
	}
	// A prefix is an acknowledged reset: delete only our own IDs and replay
	// visible placements in the same frame. A replaced frame retries it.
	if len(m.ownedKittyImageIDs) > 0 {
		m.postFrameImagePrefixSeq += m.imageCleanupSequence()
	}
	for key, state := range m.postFrameRenderCache {
		if _, exists := keep[state.ImageID]; !exists {
			delete(m.postFrameRenderCache, key)
		}
	}
	m.ownedKittyImageIDs = keep
	m.imageCleanupSeqValid = false
}

func (m *Model) finishPostFrameImageComposition() {
	if m == nil || !m.altScreen || m.externalProcessActive || m.quitting {
		return
	}
	m.postFrameImageMu.Lock()
	defer m.postFrameImageMu.Unlock()

	m.trimPostFrameImageCache()
	prefix := m.postFrameImagePrefixSeq
	reset := prefix != ""
	knownImages := m.postFrameKnownImages
	uploadedImages := m.postFrameUploadedImages
	if reset {
		knownImages = nil
		uploadedImages = nil
	}

	knownKeys := slices.Sorted(maps.Keys(knownImages))
	for _, key := range knownKeys {
		previous := knownImages[key]
		current, stillVisible := m.postFrameCurrentImages[key]
		if (!stillVisible || previous.ImageID != current.ImageID || previous.PlacementID != current.PlacementID) && previous.ImageID != 0 {
			m.postFrameImagePlaceSeq += termimage.KittyDeletePlacementSequence(previous.ImageID, previous.PlacementID)
		}
	}

	currentKeys := slices.Sorted(maps.Keys(m.postFrameCurrentImages))
	queuedUploads := make(map[uint32]struct{}, len(currentKeys))
	uploadedIDs := make([]uint32, 0, len(currentKeys))
	for _, key := range currentKeys {
		current := m.postFrameCurrentImages[key]
		if _, acknowledged := uploadedImages[current.ImageID]; !acknowledged {
			if _, queued := queuedUploads[current.ImageID]; !queued {
				m.postFrameImageUploadSeq += current.Upload
				queuedUploads[current.ImageID] = struct{}{}
				uploadedIDs = append(uploadedIDs, current.ImageID)
			}
		}
		if previous, acknowledged := knownImages[key]; !acknowledged || !samePostFramePlacement(previous, current) {
			place := termimage.KittyDirectCropSequence(current.ImageID, current.PlacementID, current.WidthCells, current.HeightCells, current.CropStartPx, current.CropHeightPx)
			m.postFrameImagePlaceSeq += fmt.Sprintf("\x1b[%d;%dH%s", current.ScreenRow+1, current.ScreenCol+1, place)
		}
	}

	legacyUploads := append([]string(nil), m.pendingImageUploads...)
	legacySeq := strings.Join(legacyUploads, "")
	if legacySeq != "" {
		// Legacy inline protocols (notably iTerm2 and sixel) render at and may
		// advance the current cursor. Keep their upload transaction from changing
		// Bubble Tea's retained cursor position.
		legacySeq = "\x1b[s" + legacySeq + "\x1b[u"
	}
	m.postFrameImageSeq = legacySeq + prefix + m.postFrameImageUploadSeq
	if m.postFrameImagePlaceSeq != "" {
		m.postFrameImageSeq += "\x1b[s" + m.postFrameImagePlaceSeq + "\x1b[u"
	}
	if m.postFrameImageSeq != "" {
		m.postFrameReceipt = &postFrameImageReceipt{
			Generation:    m.imageGeneration,
			Reset:         reset,
			Prefix:        prefix,
			LegacyUploads: legacyUploads,
			UploadedIDs:   uploadedIDs,
			Images:        m.postFrameCurrentImages,
		}
	} else {
		m.postFrameReceipt = nil
	}
	m.postFrameCurrentImages = nil
	m.postFrameImageUploadSeq = ""
	m.postFrameImagePlaceSeq = ""
}

func samePostFramePlacement(a, b postFrameImageState) bool {
	return a.ImageID == b.ImageID &&
		a.PlacementID == b.PlacementID &&
		a.WidthCells == b.WidthCells &&
		a.HeightCells == b.HeightCells &&
		a.ScreenRow == b.ScreenRow &&
		a.ScreenCol == b.ScreenCol &&
		a.CropStartPx == b.CropStartPx &&
		a.CropHeightPx == b.CropHeightPx
}

func clonePostFrameImageStates(src map[string]postFrameImageState) map[string]postFrameImageState {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]postFrameImageState, len(src))
	for key, state := range src {
		dst[key] = state
	}
	return dst
}

func (m *Model) postFrameImagePayloadForView() (string, *postFrameImageReceipt) {
	if m == nil || !m.altScreen || m.externalProcessActive {
		return "", nil
	}
	m.postFrameImageMu.Lock()
	defer m.postFrameImageMu.Unlock()
	if m.quitting || (m.postFrameRetryDisabled && m.postFrameFailureGeneration == m.imageGeneration) {
		return "", nil
	}
	return m.postFrameImageSeq, clonePostFrameImageReceipt(m.postFrameReceipt)
}

func clonePostFrameImageReceipt(receipt *postFrameImageReceipt) *postFrameImageReceipt {
	if receipt == nil {
		return nil
	}
	clone := *receipt
	clone.LegacyUploads = append([]string(nil), receipt.LegacyUploads...)
	clone.UploadedIDs = append([]uint32(nil), receipt.UploadedIDs...)
	clone.Images = clonePostFrameImageStates(receipt.Images)
	return &clone
}

func (m *Model) queuePostFrameImagePrefix(seq string) {
	if m == nil || seq == "" {
		return
	}
	m.postFrameImageMu.Lock()
	m.postFrameImagePrefixSeq += seq
	m.postFrameImageMu.Unlock()
}

func (m *Model) hasPostFrameImageActivity() bool {
	return m != nil && (len(m.pendingImageUploads) > 0 || len(m.ownedKittyImageIDs) > 0 || len(m.postFrameKnownImages) > 0)
}

func (m *Model) queuePostFrameImageCleanupIfActive() {
	if m == nil || !m.hasPostFrameImageActivity() {
		return
	}
	m.queuePostFrameImagePrefix(m.imageCleanupSequence())
}

func (m *Model) handlePostFrameImageResult(receipt *postFrameImageReceipt, err error) tea.Cmd {
	if m == nil || m.quitting || receipt == nil || receipt.Generation != m.imageGeneration {
		return nil
	}
	if err != nil {
		// Disable automatic retries for this generation. The terminal may have
		// consumed an arbitrary payload prefix, so acknowledged image state stays
		// unchanged; a resize/manual image reset advances the generation and
		// deliberately recomposes the complete transition.
		m.postFrameImageMu.Lock()
		alreadySurfaced := m.postFrameRetryDisabled && m.postFrameFailureGeneration == receipt.Generation
		m.postFrameRetryDisabled = true
		m.postFrameFailureGeneration = receipt.Generation
		m.postFrameImageMu.Unlock()
		if alreadySurfaced {
			return nil
		}
		_, cmd := m.showFooterError(fmt.Sprintf("Terminal image update failed; image retries paused until refresh: %v", err))
		return cmd
	}

	m.postFrameImageMu.Lock()
	defer m.postFrameImageMu.Unlock()
	if receipt.Reset {
		m.postFrameKnownImages = make(map[string]postFrameImageState)
		m.postFrameUploadedImages = make(map[uint32]struct{})
	}
	if m.postFrameUploadedImages == nil {
		m.postFrameUploadedImages = make(map[uint32]struct{})
	}
	for _, id := range receipt.UploadedIDs {
		if id != 0 {
			m.postFrameUploadedImages[id] = struct{}{}
		}
	}
	m.postFrameKnownImages = clonePostFrameImageStates(receipt.Images)
	if m.postFrameKnownImages == nil {
		m.postFrameKnownImages = make(map[string]postFrameImageState)
	}
	if receipt.Prefix != "" && m.postFrameImagePrefixSeq == receipt.Prefix {
		m.postFrameImagePrefixSeq = ""
	}
	if postFrameLegacyPrefixMatches(m.pendingImageUploads, receipt.LegacyUploads) {
		m.pendingImageUploads = m.pendingImageUploads[len(receipt.LegacyUploads):]
		if len(m.pendingImageUploads) == 0 {
			m.pendingImageUploadKeys = make(map[string]struct{})
			m.pendingImagePlaceKeys = make(map[string]struct{})
			m.imageCleanupQueued = false
		}
	}
	return nil
}

func postFrameLegacyPrefixMatches(pending, acknowledged []string) bool {
	if len(acknowledged) > len(pending) {
		return false
	}
	for i := range acknowledged {
		if pending[i] != acknowledged[i] {
			return false
		}
	}
	return true
}

func (m *Model) viewportImageUploadKey(token string) string {
	if m == nil {
		return token
	}
	return fmt.Sprintf("gen:%d:%s", m.imageGeneration, token)
}

func (m *Model) extractViewportImageBlocks(content string) (string, []viewportImageBlock) {
	if content == "" || !strings.Contains(content, viewportImageMarkerPrefix) {
		m.viewportImageBlocks = nil
		return content, nil
	}
	lines := strings.Split(content, "\n")
	m.viewportImageBlocks = m.stripViewportImageMarkers(lines)
	return strings.Join(lines, "\n"), m.viewportImageBlocks
}

// A continuation on the final reserved row must be parsed with its marker.
func (m *Model) extendsImageRow(lineCount int, delta string) bool {
	if len(m.viewportImageBlocks) == 0 || delta == "" || delta[0] == '\n' {
		return false
	}
	last := m.viewportImageBlocks[len(m.viewportImageBlocks)-1]
	return last.StartLine+last.HeightCells >= lineCount
}

// Strip in place on newly built lines, including animation-only frames.
func (m *Model) stripViewportImageMarkers(lines []string) []viewportImageBlock {
	if len(m.viewportImageArtifacts) == 0 {
		return nil
	}
	var blocks []viewportImageBlock
	active := make(map[viewportImageActiveKey]int)
	for i, line := range lines {
		lines[i] = m.stripViewportImageLine(line, i, &blocks, active)
	}
	return blocks
}

func (m *Model) imageMaxCols() int {
	if m == nil || m.width <= 0 {
		return termimage.DefaultMaxCols
	}
	cols := m.width - 2
	if cols < 1 {
		cols = 1
	}
	return cols
}

func (m *Model) imageMaxRows() int {
	rows := chatImageMaxRows
	if m != nil && m.altScreen {
		viewportRows := m.viewport.Height()
		if viewportRows <= 0 {
			viewportRows = m.viewportRows
		}
		// Reserve room for the caption, spacing and streaming status line.
		if limit := viewportRows - 4; limit > 0 && limit < rows {
			rows = limit
		}
	}
	if rows < 1 {
		rows = 1
	}
	return rows
}

func (m *Model) imageBackground() color.Color {
	if m == nil || m.styles == nil || m.styles.Theme() == nil {
		return nil
	}
	return m.styles.Theme().Background
}

// queueImageUpload retains upload bytes in replacement-capable Views until the
// exact PostFrame attempt is acknowledged.
func (m *Model) queueImageUpload(key, upload string) {
	if m == nil || key == "" || upload == "" {
		return
	}
	if m.pendingImageUploadKeys == nil {
		m.pendingImageUploadKeys = make(map[string]struct{})
	}
	if _, ok := m.pendingImageUploadKeys[key]; ok {
		return
	}
	firstImageUpload := len(m.pendingImageUploadKeys) == 0 && len(m.pendingImageUploads) == 0
	m.pendingImageUploadKeys[key] = struct{}{}
	termimage.Debugf(termimage.DefaultEnvironment(), "chat queue image upload key=%s bytes=%d first=%t", key, len(upload), firstImageUpload)
	if firstImageUpload {
		m.queueImageCleanup()
	}
	m.pendingImageUploads = append(m.pendingImageUploads, upload)
}

func (m *Model) queueImagePlacement(key, place string) {
	if m == nil || key == "" || place == "" {
		return
	}
	if m.pendingImagePlaceKeys == nil {
		m.pendingImagePlaceKeys = make(map[string]struct{})
	}
	if _, ok := m.pendingImagePlaceKeys[key]; ok {
		return
	}
	m.pendingImagePlaceKeys[key] = struct{}{}
	m.pendingImageUploads = append(m.pendingImageUploads, place)
	termimage.Debugf(termimage.DefaultEnvironment(), "chat queue image placement key=%s bytes=%d", key, len(place))
}

func (m *Model) addOwnedKittyImageID(id uint32) {
	if m == nil || id == 0 {
		return
	}
	if m.ownedKittyImageIDs == nil {
		m.ownedKittyImageIDs = make(map[uint32]struct{})
	}
	if _, exists := m.ownedKittyImageIDs[id]; exists {
		return
	}
	m.ownedKittyImageIDs[id] = struct{}{}
	m.imageCleanupSeqValid = false
}

func (m *Model) clearOwnedKittyImageIDs() {
	if m == nil || len(m.ownedKittyImageIDs) == 0 {
		return
	}
	m.ownedKittyImageIDs = make(map[uint32]struct{})
	m.imageCleanupSeqValid = false
}

func (m *Model) imageCleanupSequence() string {
	if m == nil {
		return ""
	}
	if m.imageCleanupSeqValid {
		return m.imageCleanupSeq
	}
	seq := ""
	if len(m.ownedKittyImageIDs) > 0 {
		ids := slices.Sorted(maps.Keys(m.ownedKittyImageIDs))
		seq = termimage.KittyDeleteImageSequence(ids...)
	}
	if seq == "" {
		seq = termimage.CleanupSequence(termimage.DefaultEnvironment())
	}
	m.imageCleanupSeq = seq
	m.imageCleanupSeqValid = true
	return seq
}

func (m *Model) queueImageCleanup() {
	if m == nil || !m.altScreen || m.imageCleanupQueued {
		return
	}
	seq := m.imageCleanupSequence()
	if seq == "" {
		return
	}
	m.pendingImageUploads = append([]string{seq}, m.pendingImageUploads...)
	termimage.Debugf(termimage.DefaultEnvironment(), "chat queue image cleanup bytes=%d", len(seq))
	m.imageCleanupQueued = true
}

func (m *Model) invalidateImageViewportContent() {
	if m == nil {
		return
	}
	if m.chatRenderer != nil {
		m.chatRenderer.InvalidateCache()
	}
	m.viewCache.lastViewportView = ""
	m.viewCache.lastSetContentAt = time.Time{}
	m.streamView.InvalidateCompleted()
	m.resetAltScreenStreamingAppendCache()
	m.bumpContentVersion()
}

func (m *Model) resetImageUploadState() {
	if m == nil {
		return
	}
	m.resetViewportImages()
	m.imageSourceCache.Clear()
}

// An erase invalidates terminal state, including any in-flight receipts, but
// not necessarily the viewport's image geometry or its cached upload bytes.
func (m *Model) resetImageAcknowledgements() {
	m.imageGeneration++
	m.postFrameImageMu.Lock()
	m.postFrameRetryDisabled = false
	m.postFrameFailureGeneration = 0
	m.postFrameKnownImages = make(map[string]postFrameImageState)
	m.postFrameUploadedImages = make(map[uint32]struct{})
	m.postFrameReceipt = nil
	m.postFrameImageMu.Unlock()
}

// Compact steering rows have no markers. Keep the original turn so that
// widening the terminal can restore its thumbnails.
func (m *Model) retainedStreamHasImages() bool {
	if m.viewCache.completedStream == "" || m.tracker == nil {
		return false
	}
	if strings.Contains(m.viewCache.completedStream, viewportImageMarkerPrefix) {
		return true
	}
	for i := range m.tracker.Segments {
		if source := m.tracker.Segments[i].Steering; source != nil {
			for _, part := range source.Message.Parts {
				if part.Type == core.PartImage {
					return true
				}
			}
		}
	}
	return false
}

func (m *Model) resetViewportImages() {
	m.viewCache.steeringStale = true
	m.streamView.InvalidateCompleted()
	// Even a resize back to the original width must rebuild history: its
	// cached marker rows are useless once the artifact map is discarded.
	if len(m.viewportImageArtifacts) > 0 {
		m.invalidateHistoryCache()
	}
	m.viewCache.completedImagesStale = m.retainedStreamHasImages()
	m.queuePostFrameImageCleanupIfActive()
	m.resetImageAcknowledgements()
	m.pendingImageUploads = nil
	m.pendingImageUploadKeys = make(map[string]struct{})
	m.pendingImagePlaceKeys = make(map[string]struct{})
	m.clearOwnedKittyImageIDs()
	m.postFrameCurrentImages = nil
	m.postFrameLastImages = make(map[string]postFrameImageState)
	m.postFrameRenderCache = make(map[string]postFrameImageState)
	m.viewportImageArtifacts = make(map[string]viewportImageArtifact)
	m.viewportImageBlocks = nil
	m.imageCleanupQueued = false
}

func (m *Model) quitCmd(cmds ...tea.Cmd) tea.Cmd {
	// Bubble Tea can call View again for commands sequenced before Quit and once
	// more during its final renderer flush. Disable normal image composition so
	// none of those Views can recreate a placement. View.TerminalCleanup remains
	// armed for every renderer shutdown path.
	m.quitting = true

	seq := make([]tea.Cmd, 0, len(cmds)+1)
	for _, cmd := range cmds {
		if cmd != nil {
			seq = append(seq, cmd)
		}
	}
	seq = append(seq, tea.Quit)
	return tea.Sequence(seq...)
}
