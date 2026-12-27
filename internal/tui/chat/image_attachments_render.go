package chat

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/term-llm/term-llm/internal/llm/core"
	render "github.com/term-llm/term-llm/internal/render/chat"
	"github.com/term-llm/term-llm/internal/termimage"
)

type composerImagePlacement = render.ImageSlotRequest

type viewportImageActiveKey struct {
	token string
	col   int
}

func (m *Model) composerImageProtocol() termimage.Protocol {
	strategy := termimage.Select(termimage.Request{
		Mode:            termimage.ModeViewport,
		DirectPlacement: m.altScreen,
		Protocol:        termimage.ProtocolAuto,
	}, termimage.DefaultEnvironment())
	if strategy.Protocol == termimage.ProtocolKitty && !m.altScreen {
		return termimage.ProtocolANSI
	}
	return strategy.Protocol
}

func (m *Model) thumbnailCellSize() (int, int) {
	if m.imageCellW == 0 || m.imageCellH == 0 {
		m.imageCellW, m.imageCellH = termimage.ResolveCellSize(0, 0)
	}
	return m.imageCellW, m.imageCellH
}

func (m *Model) composerImageTrayMaxHeight(baseFooterRows int) int {
	if m == nil || m.height <= 0 {
		return 0
	}
	minAbove := 3
	if m.altScreen {
		minAbove = 4
	}
	textareaRows := max(1, m.textarea.Height())
	avail := m.height - (baseFooterRows + textareaRows + 2 + minAbove)
	if avail < 1 {
		return 1
	}
	return avail
}

func (m *Model) renderComposerImageTray(trayRelRow int) ([]string, []composerImagePlacement) {
	items := imageTrayItemsFromAttachments(m.images)
	if len(items) == 0 {
		return nil, nil
	}
	protocol := m.composerImageProtocol()
	maxHeight := m.composerImageTrayMaxHeight(trayRelRow)

	var placements []composerImagePlacement
	var slotRenderer render.UserImageSlotRenderer
	if m.altScreen && protocol == termimage.ProtocolKitty {
		slotRenderer = func(req render.ImageSlotRequest) render.ImageSlotRender {
			req.RelRow += trayRelRow
			placements = append(placements, req)
			blank := strings.Repeat(" ", req.Cols)
			rows := make([]string, req.Rows)
			for i := range rows {
				rows[i] = blank
			}
			return render.ImageSlotRender{Rows: rows, Protocol: termimage.ProtocolKitty, Handled: true}
		}
	}

	cellW, cellH := m.thumbnailCellSize()
	res := render.RenderImageTray(items, render.ImageTrayOptions{
		CellWidthPx:   cellW,
		CellHeightPx:  cellH,
		Width:         m.width,
		MaxHeight:     maxHeight,
		SelectedIndex: m.selectedImage,
		Background:    m.imageBackground(),
		Theme:         m.styles.Theme(),
		Protocol:      protocol,
		SlotRenderer:  slotRenderer,
	})
	m.imageTrayCompact = res.Compact
	if res.Compact {
		placements = nil
	}
	return res.Lines, placements
}

func (m *Model) statusLineImageSegment(styles statusLineStyles) (statusSegment, bool) {
	if len(m.images) == 0 {
		return statusSegment{}, false
	}
	if m.selectedImage < 0 {
		return newStatusSegment(styles.primary.Render("↑ inspect"), 55, false), true
	}
	if !m.imageTrayCompact {
		return statusSegment{}, false
	}
	seg := newStatusSegment(styles.muted.Render("Del remove · Esc back"), 55, false)
	seg.compact = styles.muted.Render("Esc back")
	return seg, true
}

func (m *Model) renderViewportUserImageSlot(req render.ImageSlotRequest) render.ImageSlotRender {
	if m == nil || !m.altScreen {
		return render.ImageSlotRender{}
	}
	protocol := m.composerImageProtocol()
	dataKey := req.Item.ContentKey
	if protocol != termimage.ProtocolANSI && protocol != termimage.ProtocolKitty {
		return render.ImageSlotRender{}
	}
	if dataKey == "" {
		dataKey = "upload:" + req.Item.Path
		if req.Item.Base64 != "" {
			dataKey = "base64:" + termimage.ContentKeyForBytes([]byte(req.Item.Base64))
		}
	}
	stableKey := fmt.Sprintf("thumb:%s|%s|%dx%d|%v", protocol, dataKey, req.Cols, req.Rows, req.Background)
	token := render.ViewportImageToken(stableKey)
	if m.viewportImageArtifacts == nil {
		m.viewportImageArtifacts = make(map[string]viewportImageArtifact)
	}
	if _, exists := m.viewportImageArtifacts[token]; !exists {
		m.viewportImageArtifacts[token] = viewportImageArtifact{
			Key:         token,
			Thumbnail:   &req.Item,
			Background:  req.Background,
			ANSI:        protocol == termimage.ProtocolANSI,
			WidthCells:  req.Cols,
			HeightCells: req.Rows,
		}
	}
	rows := strings.Split(render.ViewportImageMarkerGrid(token, req.Rows), "\n")
	return render.ImageSlotRender{Rows: rows, Protocol: protocol, Handled: true}
}

func (m *Model) stripViewportImageLine(line string, lineIdx int, blocks *[]viewportImageBlock, active map[viewportImageActiveKey]int) string {
	if !strings.Contains(line, viewportImageMarkerPrefix) {
		return line
	}
	var out strings.Builder
	rest := line
	replaced := false
	for {
		idx := strings.Index(rest, viewportImageMarkerPrefix)
		if idx < 0 {
			out.WriteString(rest)
			break
		}
		afterPrefix := rest[idx+len(viewportImageMarkerPrefix):]
		endIdx := strings.Index(afterPrefix, "@@")
		if endIdx < 0 {
			out.WriteString(rest)
			break
		}
		token, row, art, ok := m.parseViewportImageMarker(afterPrefix[:endIdx])
		if !ok {
			out.WriteString(rest[:idx+len(viewportImageMarkerPrefix)+endIdx+2])
			rest = afterPrefix[endIdx+2:]
			continue
		}
		if art.Thumbnail == nil {
			recordViewportImageBlock(blocks, active, token, lineIdx, 0, row, art, false)
			fill := " "
			if art.ANSI {
				fill = "▀"
			}
			return strings.Repeat(fill, max(1, art.WidthCells))
		}
		out.WriteString(rest[:idx])
		col := ansi.StringWidth(out.String())
		recordViewportImageBlock(blocks, active, token, lineIdx, col, row, art, true)
		placeholder := strings.Repeat(" ", max(1, art.WidthCells))
		if art.Background != nil {
			placeholder = lipgloss.NewStyle().Background(art.Background).Render(placeholder)
		}
		out.WriteString(placeholder)
		rest = afterPrefix[endIdx+2:]
		replaced = true
	}
	if !replaced {
		return line
	}
	return out.String()
}

func (m *Model) parseViewportImageMarker(body string) (string, int, viewportImageArtifact, bool) {
	token, row, ok := render.ParseViewportImageMarkerBody(body)
	if !ok {
		return "", 0, viewportImageArtifact{}, false
	}
	art, exists := m.viewportImageArtifacts[token]
	return token, row, art, exists
}

func recordViewportImageBlock(blocks *[]viewportImageBlock, active map[viewportImageActiveKey]int, token string, lineIdx, col, row int, art viewportImageArtifact, inline bool) {
	key := viewportImageActiveKey{token: token, col: col}
	if row == 0 {
		active[key] = len(*blocks)
		*blocks = append(*blocks, viewportImageBlock{
			Key:         token,
			StartLine:   lineIdx,
			Col:         col,
			WidthCells:  art.WidthCells,
			HeightCells: art.HeightCells,
			Inline:      inline,
		})
		return
	}
	if bi, exists := active[key]; exists {
		(*blocks)[bi].HeightCells = max((*blocks)[bi].HeightCells, row+1)
	}
}

func (m *Model) applyVisibleANSIBlock(visible []string, widths *[]int, block viewportImageBlock, art viewportImageArtifact, screenTop, sliceStart, sliceRows int) {
	rows := m.visibleANSIRows(art)
	if !block.Inline {
		dst := visible[screenTop : screenTop+sliceRows]
		if sliceStart+sliceRows <= len(rows) {
			copy(dst, rows[sliceStart:])
			if *widths == nil {
				*widths = make([]int, len(visible))
			}
			for j := range dst {
				(*widths)[screenTop+j] = art.WidthCells
			}
		} else {
			clear(dst)
		}
		return
	}
	if sliceStart+sliceRows > len(rows) {
		return
	}
	lineWidth := max(m.viewport.Width(), block.Col+block.WidthCells)
	for j := 0; j < sliceRows; j++ {
		rowIdx := screenTop + j
		left := ansi.Cut(visible[rowIdx], 0, block.Col)
		right := ansi.Cut(visible[rowIdx], block.Col+block.WidthCells, lineWidth)
		visible[rowIdx] = left + rows[sliceStart+j] + right
	}
}

func (m *Model) queueComposerPostFrameImages(footerStartY int, placements []composerImagePlacement) {
	if m == nil || !m.altScreen || len(placements) == 0 || m.height <= 0 {
		return
	}
	for i, p := range placements {
		key := fmt.Sprintf("composer:%d:%s:%dx%d", i, p.Item.ContentKey, p.Cols, p.Rows)
		art := viewportImageArtifact{Key: key, Thumbnail: &p.Item, WidthCells: p.Cols, HeightCells: p.Rows}
		m.queuePostFrameViewportBlock(art, viewportImageBlock{Col: p.Col}, 0, p.Rows, footerStartY+p.RelRow)
	}
}

// Share uploads between composer and transcript. Decode and scale outside
// the acknowledgement lock, just like postFrameDirectRender.
func (m *Model) postFrameDirectThumbnailRender(art viewportImageArtifact) (postFrameImageState, bool) {
	key := art.Thumbnail.ContentKey
	var data []byte
	if key == "" {
		data, key = art.Thumbnail.ThumbnailBytes()
	}
	if key == "" {
		return postFrameImageState{}, false
	}
	shared := fmt.Sprintf("thumb:%s:%dx%d", key, art.WidthCells, art.HeightCells)
	m.postFrameImageMu.Lock()
	state, ok := m.postFrameRenderCache[shared]
	m.postFrameImageMu.Unlock()
	if ok {
		return state, true
	}
	if data == nil {
		data, key = art.Thumbnail.ThumbnailBytes()
		if key == "" {
			return postFrameImageState{}, false
		}
		shared = fmt.Sprintf("thumb:%s:%dx%d", key, art.WidthCells, art.HeightCells)
	}
	cellW, cellH := m.thumbnailCellSize()
	result, err := termimage.RenderKittyDirectBytes(key, data, art.WidthCells, art.HeightCells, cellW, cellH)
	if err != nil {
		return postFrameImageState{}, false
	}
	state = postFrameImageState{ImageID: result.ImageID, WidthCells: result.WidthCells, HeightCells: result.HeightCells, CellHeightPx: result.CellHeightPx, Upload: result.Upload}
	m.postFrameImageMu.Lock()
	defer m.postFrameImageMu.Unlock()
	if m.postFrameRenderCache == nil {
		m.postFrameRenderCache = make(map[string]postFrameImageState)
	}
	m.postFrameRenderCache[shared] = state
	return state, true
}

func (m *Model) cropPostFrameImagesBelowRow(minRow int) {
	if m == nil || !m.altScreen || minRow <= 0 {
		return
	}
	m.postFrameImageMu.Lock()
	defer m.postFrameImageMu.Unlock()
	for key, img := range m.postFrameCurrentImages {
		if img.ScreenRow >= minRow {
			continue
		}
		overlap := minRow - img.ScreenRow
		if overlap >= img.HeightCells || img.CellHeightPx <= 0 {
			delete(m.postFrameCurrentImages, key)
			continue
		}
		img.ScreenRow = minRow
		img.HeightCells -= overlap
		img.CropStartPx += overlap * img.CellHeightPx
		img.CropHeightPx = img.HeightCells * img.CellHeightPx
		m.postFrameCurrentImages[key] = img
	}
}

func (m *Model) formatInlineScrollbackUserTurn(content string, images []ImageAttachment, fileNames []string) string {
	return render.InlineUserTurn(content, imageTrayItemsFromAttachments(images), fileNames, m.width, m.styles.Theme())
}

func (m *Model) renderSteeredUserMessage(text string, msg core.Message) string {
	var slot render.UserImageSlotRenderer
	if m.altScreen {
		slot = m.renderViewportUserImageSlot
	}
	return render.SteeredUserTurn(text, msg, m.width, m.styles.Theme(), slot)
}
