package chat

import (
	"encoding/base64"
	"fmt"
	"image/color"
	"path/filepath"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/termimage"
	"github.com/term-llm/term-llm/internal/terminaltext"
	"github.com/term-llm/term-llm/internal/ui"
	"github.com/term-llm/term-llm/internal/uploadstore"
)

const (
	// ThumbMaxRows is the standard compact thumbnail height in terminal rows.
	ThumbMaxRows = 4
	// ThumbMaxCols is the horizontal bound for compact 4-row thumbnails.
	ThumbMaxCols = 16
	// InspectMaxRows is the expanded inspect preview height in terminal rows.
	InspectMaxRows = 8
	// InspectMaxCols is the horizontal bound for expanded inspect previews.
	InspectMaxCols = 24

	minThumbTerminalWidth = 20
	minStripSlotCols      = 5
)

// ImageTrayItem represents one attached image rendered in the composer or a
// user transcript message.
type ImageTrayItem struct {
	Label      string
	MediaType  string
	Path       string
	Data       []byte
	Base64     string
	ContentKey string
	Width      int
	Height     int
	Format     string
	MetaLoaded bool
}

// ImageSlotRequest asks a surface-specific renderer to reserve or render one
// thumbnail cell rectangle inside an image tray.
type ImageSlotRequest struct {
	Item       ImageTrayItem
	Cols       int
	Rows       int
	RelRow     int
	Col        int
	Background color.Color
}

// ImageSlotRender is the row-by-row string output for a single thumbnail slot.
type ImageSlotRender struct {
	Rows     []string
	Protocol termimage.Protocol
	Handled  bool
}

// UserImageSlotRenderer renders or reserves thumbnail slots for a specific
// output surface (for example alt-screen Kitty markers or composer direct
// placements).
type UserImageSlotRenderer func(req ImageSlotRequest) ImageSlotRender

// ImageTrayOptions configures RenderImageTray.
type ImageTrayOptions struct {
	Width          int
	MaxHeight      int // 0 means unbounded (scrollable transcript or scrollback)
	SelectedIndex  int // < 0 means no image is selected
	FillWidth      bool
	FirstRowPrefix string
	Background     color.Color
	Theme          *ui.Theme
	Protocol       termimage.Protocol
	SlotRenderer   UserImageSlotRenderer
	CellWidthPx    int
	CellHeightPx   int
}

// ImageTrayResult holds the rendered lines of an image attachment tray.
type ImageTrayResult struct {
	Lines   []string
	Compact bool
}

// UserImageLabel returns the user-facing name for an attached image. Named
// files use their basename; pasted or auto-generated upload names fall back to
// 1-based paste order ("Image 1", "Image 2", ...).
func UserImageLabel(index int, path string) string {
	path = strings.TrimSpace(path)
	if path != "" {
		base := terminaltext.SanitizeSingleLine(filepath.Base(path))
		if base != "" && base != "." && base != "/" && !strings.HasPrefix(base, "pasted_image_") {
			return base
		}
	}
	return fmt.Sprintf("Image %d", index+1)
}

// FormatImageMeta formats pixel dimensions and format type as "1024×768 · PNG",
// gracefully omitting either component when unknown.
func FormatImageMeta(width, height int, format, mediaType string) string {
	dims := ""
	if width > 0 && height > 0 {
		dims = fmt.Sprintf("%d×%d", width, height)
	}
	kind := strings.TrimSpace(format)
	if kind == "" {
		kind = imageFormatFromMediaType(mediaType)
	}
	switch {
	case dims != "" && kind != "":
		return dims + " · " + kind
	case dims != "":
		return dims
	default:
		return kind
	}
}

func imageFormatFromMediaType(mediaType string) string {
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if !strings.HasPrefix(mediaType, "image/") {
		return ""
	}
	sub := strings.TrimPrefix(mediaType, "image/")
	if idx := strings.IndexByte(sub, ';'); idx >= 0 {
		sub = strings.TrimSpace(sub[:idx])
	}
	switch sub {
	case "":
		return ""
	case "jpg", "jpeg":
		return "JPEG"
	case "png":
		return "PNG"
	case "gif":
		return "GIF"
	case "webp":
		return "WEBP"
	default:
		return terminaltext.SanitizeSingleLine(strings.ToUpper(sub))
	}
}

// ExtractUserImages builds ImageTrayItems for all PartImage parts in msg.
func ExtractUserImages(msg *session.Message) []ImageTrayItem {
	if msg == nil {
		return nil
	}
	return ExtractUserImagesFromParts(msg.Parts)
}

// ExtractUserImagesFromParts builds ImageTrayItems for all PartImage parts.
func ExtractUserImagesFromParts(parts []core.Part) []ImageTrayItem {
	var items []ImageTrayItem
	for _, part := range parts {
		if part.Type != core.PartImage {
			continue
		}
		item := ImageTrayItem{
			Label: UserImageLabel(len(items), part.ImagePath),
			Path:  strings.TrimSpace(part.ImagePath),
		}
		if part.ImageData != nil {
			item.MediaType = part.ImageData.MediaType
			item.Base64 = part.ImageData.Base64
		}
		items = append(items, item)
	}
	return items
}

// ThumbnailBytes resolves pixels only for visible slots. Retain the raw byte
// key, but never pin decoded base64 or upload contents in transcript history.
func (item *ImageTrayItem) ThumbnailBytes() ([]byte, string) {
	data := item.Data
	if len(data) == 0 {
		if item.Base64 != "" {
			var err error
			data, err = base64.StdEncoding.DecodeString(strings.TrimSpace(item.Base64))
			if err != nil {
				return nil, ""
			}
		} else if item.Path != "" {
			data, _ = uploadstore.ReadUploadImage(item.Path)
		}
		item.ContentKey = ""
	}
	if len(data) > 0 && item.ContentKey == "" {
		item.ContentKey = termimage.ContentKeyForBytes(data)
	}
	return data, item.ContentKey
}

// FormatImageSummaryPreview formats a concise single-line summary for sticky
// user-prompt navigation when a user message contains only images.
func FormatImageSummaryPreview(items []ImageTrayItem, fileCount int) string {
	if len(items) == 0 {
		return ""
	}
	if len(items) == 1 {
		item := ensureImageTrayItemMeta(items[0], 0)
		if fileCount > 0 {
			return fmt.Sprintf("%s + %d file(s)", item.Label, fileCount)
		}
		if meta := FormatImageMeta(item.Width, item.Height, item.Format, item.MediaType); meta != "" {
			return item.Label + " · " + meta
		}
		return item.Label
	}
	if fileCount > 0 {
		return fmt.Sprintf("%d images + %d file(s)", len(items), fileCount)
	}
	return fmt.Sprintf("%d images", len(items))
}

func ensureImageTrayItemMeta(item ImageTrayItem, index int) ImageTrayItem {
	if item.Label == "" {
		item.Label = UserImageLabel(index, item.Path)
	}
	if item.MetaLoaded {
		if item.Format == "" {
			item.Format = imageFormatFromMediaType(item.MediaType)
		}
		return item
	}
	var (
		info termimage.ImageInfo
		err  error
	)
	switch {
	case len(item.Data) > 0:
		info, err = termimage.InspectBytes(item.Data)
	case strings.TrimSpace(item.Base64) != "":
		info, err = termimage.InspectBase64(item.Base64)
	case item.Path != "":
		// Session paths are not arbitrary local file read requests.
		if src, ok := uploadstore.OpenUploadImage(item.Path); ok {
			defer src.Close()
			info, err = termimage.InspectHeader(src)
		} else {
			err = fmt.Errorf("unavailable image upload")
		}
	default:
		err = fmt.Errorf("no image source")
	}
	if err == nil {
		item.Width = info.Width
		item.Height = info.Height
		item.Format = info.Format
	}
	if item.Format == "" {
		item.Format = imageFormatFromMediaType(item.MediaType)
	}
	item.MetaLoaded = true
	return item
}

type trayLayoutStyles struct {
	bg       lipgloss.Style
	text     lipgloss.Style
	muted    lipgloss.Style
	accent   lipgloss.Style
	selected lipgloss.Style
	hasBg    bool
}

func newTrayLayoutStyles(theme *ui.Theme, bg color.Color, hasBg bool) trayLayoutStyles {
	if theme == nil {
		theme = sharedTheme
	}
	bgStyle := lipgloss.NewStyle()
	textStyle := lipgloss.NewStyle().Foreground(theme.Text)
	mutedStyle := lipgloss.NewStyle().Foreground(theme.Muted)
	accentStyle := lipgloss.NewStyle().Foreground(theme.Primary)
	selectedStyle := lipgloss.NewStyle().Foreground(theme.Primary).Bold(true).Underline(true)
	if hasBg && bg != nil {
		bgStyle = bgStyle.Background(bg)
		textStyle = textStyle.Background(bg)
		mutedStyle = mutedStyle.Background(bg)
		accentStyle = accentStyle.Background(bg)
		selectedStyle = selectedStyle.Background(bg)
	}
	return trayLayoutStyles{
		bg:       bgStyle,
		text:     textStyle,
		muted:    mutedStyle,
		accent:   accentStyle,
		selected: selectedStyle,
		hasBg:    hasBg && bg != nil,
	}
}

func (s trayLayoutStyles) spaces(n int) string {
	if n <= 0 {
		return ""
	}
	raw := strings.Repeat(" ", n)
	if s.hasBg {
		return s.bg.Render(raw)
	}
	return raw
}

func trayIndentAndGap(width int, firstRowPrefix string) (indent, gap int) {
	indent, gap = 2, 2
	if width < 40 {
		indent, gap = 1, 1
	}
	if firstRowPrefix != "" {
		if pw := ansi.StringWidth(firstRowPrefix); pw > 0 {
			indent = pw
		}
	}
	return indent, gap
}

// RenderImageTray renders one or more attached images using the shared TUI
// thumbnail layout: 4-row single thumbnail + metadata, numbered horizontal
// strip for multiple images, expanded up-to-8-row inspect view when selected,
// and compact 1-row metadata fallback for text mode or narrow/short terminals.
func RenderImageTray(items []ImageTrayItem, opts ImageTrayOptions) ImageTrayResult {
	if len(items) == 0 {
		return ImageTrayResult{}
	}
	width := max(1, opts.Width)
	opts.Width = width
	if opts.Theme == nil {
		opts.Theme = sharedTheme
	}
	if opts.SelectedIndex >= len(items) {
		opts.SelectedIndex = len(items) - 1
	}
	if opts.SelectedIndex < -1 {
		opts.SelectedIndex = -1
	}

	resolved := make([]ImageTrayItem, len(items))
	for i, item := range items {
		resolved[i] = ensureImageTrayItemMeta(item, i)
		if len(item.Data) > 0 && item.ContentKey == "" {
			resolved[i].ContentKey = termimage.ContentKeyForBytes(item.Data)
		}
	}

	protocol := opts.Protocol
	if protocol == "" || protocol == termimage.ProtocolAuto {
		protocol = termimage.Select(termimage.Request{
			Mode:     termimage.ModeViewport,
			Protocol: termimage.ProtocolAuto,
		}, termimage.DefaultEnvironment()).Protocol
	}

	styles := newTrayLayoutStyles(opts.Theme, opts.Background, opts.FillWidth)
	if protocol == termimage.ProtocolNone || width < minThumbTerminalWidth {
		return renderCompactImageTray(resolved, opts, styles)
	}
	if opts.SelectedIndex >= 0 || len(resolved) == 1 {
		return renderSingleImageTray(resolved, opts, styles, protocol)
	}
	return renderMultiImageTray(resolved, opts, styles, protocol)
}

// The selected and idle layouts share the same cell geometry. Compute positions
// before rendering: a Kitty reservation marker is wider than its on-screen slot.
func renderSingleImageTray(items []ImageTrayItem, opts ImageTrayOptions, styles trayLayoutStyles, protocol termimage.Protocol) ImageTrayResult {
	idx := max(0, opts.SelectedIndex)
	selected := opts.SelectedIndex >= 0
	item := items[idx]
	indent, gap := trayIndentAndGap(opts.Width, opts.FirstRowPrefix)
	avail := opts.Width - indent
	maxCols, maxRows := min(ThumbMaxCols, avail/2), ThumbMaxRows
	if selected {
		maxCols, maxRows = min(InspectMaxCols, avail-gap-15), InspectMaxRows
	}
	if opts.MaxHeight > 0 {
		maxRows = min(maxRows, opts.MaxHeight)
	}
	if item.Width <= 0 || item.Height <= 0 || maxRows < ThumbMaxRows || maxCols < 6 {
		return renderCompactImageTray(items, opts, styles)
	}
	cellW, cellH := termimage.ResolveCellSize(opts.CellWidthPx, opts.CellHeightPx)
	w, h := termimage.FitThumbnailCells(item.Width, item.Height, maxCols, maxRows, cellW, cellH)
	infoWidth := avail - w - gap
	var info []string
	if selected {
		info = buildInspectInfoLines(item, idx, len(items), infoWidth, maxRows, styles)
	} else {
		info = buildSingleInfoLines(item, infoWidth, styles)
	}
	height := max(h, len(info))
	imageY, infoY := (height-h)/2, (height-len(info))/2
	rows, ok := renderImageSlot(opts, ImageSlotRequest{Item: item, Cols: w, Rows: h, RelRow: imageY, Col: indent, Background: opts.Background}, protocol)
	if !ok {
		return renderCompactImageTray(items, opts, styles)
	}
	lines := make([]string, height)
	for y := range lines {
		prefix, pixels := styles.spaces(indent), styles.spaces(w)
		if y == 0 && opts.FirstRowPrefix != "" {
			prefix = opts.FirstRowPrefix
		}
		if i := y - imageY; i >= 0 && i < h {
			pixels = rows[i]
			if selected {
				prefix = styles.accent.Render("▎") + styles.spaces(indent-1)
			}
		}
		detail := ""
		if i := y - infoY; i >= 0 && i < len(info) {
			detail = styles.spaces(gap) + info[i]
		}
		lines[y] = prefix + pixels + detail
		if opts.FillWidth {
			lines[y] += styles.spaces(avail - w - ansi.StringWidth(detail))
		}
	}
	return ImageTrayResult{Lines: lines}
}

func buildSingleInfoLines(item ImageTrayItem, width int, styles trayLayoutStyles) []string {
	return []string{styles.text.Render(ansi.Truncate(item.Label, width, "…")), styles.muted.Render(ansi.Truncate(FormatImageMeta(item.Width, item.Height, item.Format, item.MediaType), width, "…"))}
}

func buildInspectInfoLines(item ImageTrayItem, idx, total, width, maxRows int, styles trayLayoutStyles) []string {
	lines := buildSingleInfoLines(item, width, styles)
	counter := ""
	if total > 1 {
		counter = fmt.Sprintf(" (%d/%d)", idx+1, total)
	}
	lines[0] = styles.accent.Render(ansi.Truncate(item.Label, width-len(counter), "…")) + styles.muted.Render(counter)
	hints := []string{styles.accent.Render("Del") + styles.muted.Render(" remove"), styles.accent.Render("Esc") + styles.muted.Render(" back")}
	compact := "Del remove · Esc back"
	if total > 1 {
		hints = append([]string{styles.accent.Render("← →") + styles.muted.Render(" switch")}, hints...)
		compact = "← → · Del · Esc"
	}
	if len(lines)+len(hints)+1 > maxRows {
		return append(lines, styles.muted.Render(ansi.Truncate(compact, width, "…")))
	}
	return append(append(lines, ""), hints...)
}

type multiStripSlot struct {
	index   int
	imgCols int
	imgRows int
	slotW   int
	label   string
	rows    []string
}

func renderMultiImageTray(items []ImageTrayItem, opts ImageTrayOptions, styles trayLayoutStyles, protocol termimage.Protocol) ImageTrayResult {
	if opts.MaxHeight > 0 && opts.MaxHeight < ThumbMaxRows+1 {
		return renderCompactImageTray(items, opts, styles)
	}
	for _, item := range items {
		if item.Width <= 0 || item.Height <= 0 {
			return renderCompactImageTray(items, opts, styles)
		}
	}
	indent, gap := trayIndentAndGap(opts.Width, opts.FirstRowPrefix)
	avail := max(1, opts.Width-indent)
	cellW, cellH := termimage.ResolveCellSize(opts.CellWidthPx, opts.CellHeightPx)

	slots, shown := planMultiStripSlots(items, avail, gap, cellW, cellH)
	if shown == 0 {
		return renderCompactImageTray(items, opts, styles)
	}

	stripImgRows := 1
	cursorCol := indent
	for i := 0; i < shown; i++ {
		if i > 0 {
			cursorCol += gap
		}
		slot := &slots[i]
		leftPad := (slot.slotW - slot.imgCols) / 2
		rendered, ok := renderImageSlot(opts, ImageSlotRequest{

			Item:       items[slot.index],
			Cols:       slot.imgCols,
			Rows:       slot.imgRows,
			RelRow:     0,
			Col:        cursorCol + leftPad,
			Background: opts.Background,
		}, protocol)
		if !ok {
			return renderCompactImageTray(items, opts, styles)
		}
		slot.rows = rendered
		if slot.imgRows > stripImgRows {
			stripImgRows = slot.imgRows
		}
		cursorCol += slot.slotW
	}

	overflowText := ""
	if hidden := len(items) - shown; hidden > 0 {
		overflowText = fmt.Sprintf("+%d", hidden)
	}
	overflowRow := stripImgRows / 2

	lines := make([]string, stripImgRows+1)
	for r := 0; r < stripImgRows; r++ {
		overflow := ""
		if r == overflowRow {
			overflow = overflowText
		}
		lines[r] = composeMultiStripImageRow(slots[:shown], r, indent, gap, overflow, opts, styles)
	}
	lines[stripImgRows] = composeMultiStripLabelRow(slots[:shown], indent, gap, opts, styles)
	return ImageTrayResult{Lines: lines}
}

func composeMultiStripImageRow(slots []multiStripSlot, row, indent, gap int, overflow string, opts ImageTrayOptions, styles trayLayoutStyles) string {
	var b strings.Builder
	if row == 0 && opts.FirstRowPrefix != "" {
		b.WriteString(opts.FirstRowPrefix)
	} else {
		b.WriteString(styles.spaces(indent))
	}
	usedWidth := indent
	for i, slot := range slots {
		if i > 0 {
			b.WriteString(styles.spaces(gap))
			usedWidth += gap
		}
		leftPad := (slot.slotW - slot.imgCols) / 2
		rightPad := slot.slotW - slot.imgCols - leftPad
		b.WriteString(styles.spaces(leftPad))
		if row < slot.imgRows {
			b.WriteString(slot.rows[row])
		} else {
			b.WriteString(styles.spaces(slot.imgCols))
		}
		b.WriteString(styles.spaces(rightPad))
		usedWidth += slot.slotW
	}
	if overflow != "" {
		b.WriteString(styles.spaces(gap))
		b.WriteString(styles.muted.Render(overflow))
		usedWidth += gap + len(overflow)
	}
	if opts.FillWidth {
		b.WriteString(styles.spaces(opts.Width - usedWidth))
	}
	return b.String()
}

func composeMultiStripLabelRow(slots []multiStripSlot, indent, gap int, opts ImageTrayOptions, styles trayLayoutStyles) string {
	var b strings.Builder
	b.WriteString(styles.spaces(indent))
	usedWidth := indent
	for i, slot := range slots {
		if i > 0 {
			b.WriteString(styles.spaces(gap))
			usedWidth += gap
		}
		leftPad := (slot.slotW - len(slot.label)) / 2
		rightPad := slot.slotW - len(slot.label) - leftPad
		b.WriteString(styles.spaces(leftPad))
		b.WriteString(styles.muted.Render(slot.label))
		b.WriteString(styles.spaces(rightPad))
		usedWidth += slot.slotW
	}
	if opts.FillWidth {
		b.WriteString(styles.spaces(opts.Width - usedWidth))
	}
	return b.String()
}

func planMultiStripSlots(items []ImageTrayItem, avail, gap, cellW, cellH int) ([]multiStripSlot, int) {
	fitAll := func(maxCols int) ([]multiStripSlot, int) {
		slots := make([]multiStripSlot, len(items))
		total := 0
		for i, item := range items {
			c, r := termimage.FitThumbnailCells(item.Width, item.Height, maxCols, ThumbMaxRows, cellW, cellH)
			lbl := "[" + strconv.Itoa(i+1) + "]"
			slotW := max(c, len(lbl))
			slots[i] = multiStripSlot{index: i, imgCols: c, imgRows: r, slotW: slotW, label: lbl}
			if i > 0 {
				total += gap
			}
			total += slotW
		}
		return slots, total
	}

	slots, total := fitAll(ThumbMaxCols)
	if total <= avail {
		return slots, len(slots)
	}
	if len(items) <= 4 {
		shrunk := (avail - gap*(len(items)-1)) / len(items)
		if shrunk >= minStripSlotCols {
			slots, total = fitAll(min(ThumbMaxCols, shrunk))
			if total <= avail {
				return slots, len(slots)
			}
		}
	}
	used := 0
	shown := 0
	for i, slot := range slots {
		extra := slot.slotW
		if i > 0 {
			extra += gap
		}
		remaining := len(slots) - (i + 1)
		overflowReserve := 0
		if remaining > 0 {
			overflowReserve = gap + len(fmt.Sprintf("+%d", remaining))
		}
		if used+extra+overflowReserve > avail {
			break
		}
		used += extra
		shown++
	}
	return slots, shown
}

func renderCompactImageTray(items []ImageTrayItem, opts ImageTrayOptions, styles trayLayoutStyles) ImageTrayResult {
	indent := 0
	if opts.FirstRowPrefix != "" {
		indent = ansi.StringWidth(opts.FirstRowPrefix)
	} else if opts.FillWidth {
		indent = 2
	}
	avail := max(1, opts.Width-indent)

	var body string
	var bodyWidth int
	if opts.SelectedIndex >= 0 {
		idx := opts.SelectedIndex
		item := items[idx]
		tag := fmt.Sprintf("[%d/%d]", idx+1, len(items))
		detail := formatCompactItemFull(item)
		tagW := ansi.StringWidth(tag)
		if avail > tagW+2 {
			detail = ansi.Truncate(detail, avail-tagW-1, "…")
			body = styles.selected.Render(tag) + styles.spaces(1) + styles.muted.Render(detail)
			bodyWidth = tagW + 1 + ansi.StringWidth(detail)
		} else {
			trunc := ansi.Truncate(tag+" "+detail, avail, "…")
			body = styles.selected.Render(trunc)
			bodyWidth = ansi.StringWidth(trunc)
		}
	} else {
		var parts []string
		for i, item := range items {
			if len(items) == 1 {
				parts = append(parts, "["+formatCompactItemFull(item)+"]")
			} else {
				parts = append(parts, formatCompactMultiBadge(i, item))
			}
		}
		joined := ansi.Truncate(strings.Join(parts, " "), avail, "…")
		body = styles.muted.Render(joined)
		bodyWidth = ansi.StringWidth(joined)
	}

	var b strings.Builder
	if opts.FirstRowPrefix != "" {
		b.WriteString(opts.FirstRowPrefix)
	} else if indent > 0 {
		b.WriteString(styles.spaces(indent))
	}
	b.WriteString(body)
	if opts.FillWidth {
		b.WriteString(styles.spaces(opts.Width - indent - bodyWidth))
	}
	return ImageTrayResult{Lines: []string{b.String()}, Compact: true}
}

func formatCompactItemFull(item ImageTrayItem) string {
	meta := FormatImageMeta(item.Width, item.Height, item.Format, item.MediaType)
	if meta == "" {
		return item.Label
	}
	return item.Label + " · " + meta
}

func formatCompactMultiBadge(index int, item ImageTrayItem) string {
	num := strconv.Itoa(index + 1)
	if item.Width > 0 && item.Height > 0 {
		return fmt.Sprintf("[%s %d×%d]", num, item.Width, item.Height)
	}
	defaultLabel := fmt.Sprintf("Image %d", index+1)
	if item.Label != "" && item.Label != defaultLabel {
		return fmt.Sprintf("[%s %s]", num, item.Label)
	}
	if kind := FormatImageMeta(0, 0, item.Format, item.MediaType); kind != "" {
		return fmt.Sprintf("[%s %s]", num, kind)
	}
	return "[" + num + "]"
}

func renderImageSlot(opts ImageTrayOptions, req ImageSlotRequest, protocol termimage.Protocol) ([]string, bool) {
	if opts.SlotRenderer != nil {
		res := opts.SlotRenderer(req)
		if res.Handled {
			if res.Protocol == termimage.ProtocolNone || len(res.Rows) != req.Rows {
				return nil, false
			}
			return res.Rows, true
		}
	}
	if protocol == termimage.ProtocolNone {
		return nil, false
	}
	data, key := req.Item.ThumbnailBytes()
	result, err := termimage.RenderViewportANSIBytes(key, data, req.Cols, req.Rows, req.Background)
	if err != nil || result.Display == "" {
		return nil, false
	}
	rows := strings.Split(result.Display, "\n")
	if len(rows) != req.Rows {
		return nil, false
	}
	return rows, true
}

func (r *MessageBlockRenderer) renderUserMessage(msg *session.Message) string {
	text, _ := r.userMessageBlock(msg)
	return text
}

func (r *MessageBlockRenderer) userMessageBlock(msg *session.Message) (string, string) {
	var b strings.Builder
	userMsgBg := r.userMessageBackground()
	displayContent, attachmentMeta, images, fileCount := r.userDisplayPartsDetailed(msg)
	preview := strings.Join(strings.Fields(displayContent), " ")
	if preview == "" && len(images) > 0 {
		if len(images) == 1 {
			images[0] = ensureImageTrayItemMeta(images[0], 0)
		}
		preview = FormatImageSummaryPreview(images, fileCount)
	}
	userMsgStyle := lipgloss.NewStyle().Background(userMsgBg)
	userMetaStyle := lipgloss.NewStyle().Foreground(r.theme.Muted).Background(userMsgBg)

	hasText := strings.TrimSpace(displayContent) != ""
	if hasText || len(images) == 0 {
		b.WriteString(RenderUserTextBlock(displayContent, r.width, r.theme))
		b.WriteString("\n")
	}
	if len(images) > 0 {
		firstRowPrefix := ""
		if !hasText {
			promptStyle := lipgloss.NewStyle().Foreground(r.theme.Primary).Bold(true).Background(userMsgBg)
			firstRowPrefix = promptStyle.Render("❯ ")
		}
		tray := RenderImageTray(images, ImageTrayOptions{
			Width:          r.width,
			SelectedIndex:  -1,
			FillWidth:      true,
			FirstRowPrefix: firstRowPrefix,
			Background:     userMsgBg,
			Theme:          r.theme,
			SlotRenderer:   r.userImageRenderer,
		})
		for _, line := range tray.Lines {
			b.WriteString(line)
			b.WriteString("\n")
		}
	}
	if attachmentMeta != "" {
		b.WriteString(renderUserMessageLine("  ", userMsgStyle, attachmentMeta, userMetaStyle, r.width))
		b.WriteString("\n")
	}
	b.WriteString("\n") // Extra blank line after user messages
	return b.String(), ansi.Truncate(preview, max(1, r.width-2), "…")
}
