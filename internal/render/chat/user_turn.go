package chat

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/termimage"
	"github.com/term-llm/term-llm/internal/ui"
)

// InlineUserTurn formats the one-shot echo printed to terminal scrollback.
// Only this path can emit an upload before a grid of Kitty placeholders.
func InlineUserTurn(text string, images []ImageTrayItem, files []string, width int, theme *ui.Theme) string {
	opts := ImageTrayOptions{Width: width, SelectedIndex: -1, Theme: theme, Background: theme.Background}
	if len(images) > 0 {
		opts.Protocol = termimage.Select(termimage.Request{Mode: termimage.ModeScrollback}, termimage.DefaultEnvironment()).Protocol
		if opts.Protocol == termimage.ProtocolKitty {
			opts.SlotRenderer = scrollbackImageSlot
		}
	}
	text = ansi.Wordwrap(text, max(20, width-2), "")
	text = strings.ReplaceAll(text, "\n", "\n  ")
	result := echoUserTurn(text, images, opts)
	if len(files) > 0 {
		result += "\n" + lipgloss.NewStyle().Foreground(theme.Muted).Render(fmt.Sprintf("[with: %s]", strings.Join(files, ", ")))
	}
	return result
}

func scrollbackImageSlot(req ImageSlotRequest) ImageSlotRender {
	result, err := termimage.RenderKittyPlaceholderBytes(req.Item.ContentKey, req.Item.Data, req.Cols, req.Rows, 0, 0)
	if err != nil {
		return ImageSlotRender{Protocol: termimage.ProtocolNone, Handled: true}
	}
	rows := strings.Split(result.Display, "\n")
	rows[0] = result.Upload + result.Place + rows[0]
	return ImageSlotRender{Protocol: termimage.ProtocolKitty, Rows: rows, Handled: true}
}

// SteeredUserTurn renders a user interruption inside the running response.
func SteeredUserTurn(text string, msg core.Message, width int, theme *ui.Theme, slot UserImageSlotRenderer) string {
	images := ExtractUserImagesFromParts(msg.Parts)
	if len(images) > 0 && strings.TrimSpace(extractTextParts(msg.Parts)) == "" {
		text = ""
	}
	return echoUserTurn(text, images, ImageTrayOptions{Width: width, SelectedIndex: -1, Theme: theme, Background: theme.Background, SlotRenderer: slot}) + "\n\n"
}

func echoUserTurn(text string, images []ImageTrayItem, opts ImageTrayOptions) string {
	prompt := lipgloss.NewStyle().Foreground(opts.Theme.Primary).Bold(true).Render("❯") + " "
	if len(images) == 0 {
		return prompt + text
	}
	prefix := ""
	if strings.TrimSpace(text) == "" {
		opts.FirstRowPrefix = prompt
	} else {
		prefix = prompt + text + "\n"
	}
	return prefix + strings.Join(RenderImageTray(images, opts).Lines, "\n")
}
