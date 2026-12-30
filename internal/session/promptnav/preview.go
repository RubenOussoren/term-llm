package promptnav

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/llm/engine"
)

// QueryPreview returns a short reply for a sidebar preview. Bound the physical
// tail before filtering so a hover can't scan a whole transcript. Only one
// bounded payload crosses SQLite, even for tool-heavy conversations.
func QueryPreview(ctx context.Context, db *sql.DB, flags SchemaFlags, sessionID string, notFound error) (string, error) {
	tail, _ := sqlExpressions(flags)
	var raw []byte
	err := db.QueryRowContext(ctx, `
		WITH recent AS (
			SELECT id FROM messages WHERE session_id = ? ORDER BY sequence DESC, id DESC LIMIT 64
		), reply AS (
			SELECT id FROM messages WHERE id IN recent AND role = 'assistant' AND NOT `+tail+`
			AND octet_length(text_content) > 0
			AND (octet_length(text_content) != ? OR text_content != ?)
			ORDER BY sequence DESC, id DESC LIMIT 1
		)
		SELECT (SELECT CASE WHEN octet_length(parts) <= 262144 THEN parts END FROM messages WHERE id IN reply)
		FROM sessions WHERE id = ?`, sessionID, len(engine.CompactionAckText), engine.CompactionAckText, sessionID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", notFound
	}
	if err != nil {
		return "", fmt.Errorf("query transcript preview: %w", err)
	}
	if len(raw) == 0 {
		return "", nil
	}
	// text_content can include file contents. Project only assistant text parts,
	// never attachments, tools or reasoning.
	var parts []partSummary
	if err := json.Unmarshal(raw, &parts); err != nil {
		return "", fmt.Errorf("decode transcript preview: %w", err)
	}
	var text []string
	for _, part := range parts {
		if part.Type == core.PartText {
			text = append(text, part.Text)
		}
	}
	return replySnippet(strings.Join(text, "\n")), nil
}

// Flatten common reply formatting before folding lines and truncating. Keep
// link labels, not destinations; never render markup or load linked media.
var (
	previewFence   = regexp.MustCompile("(?m)^ *```[^\\n]*$")
	previewHeading = regexp.MustCompile(`(?m)^ *#{1,6}[ \t]+([^\n]+?):?[ \t]*\r?$`)
	previewLink    = regexp.MustCompile(`!?\[([^\]\n]*)\]\([^\n)]*\)`)
	previewBold    = regexp.MustCompile(`\*\*([^*\n]+)\*\*`)
	previewCode    = regexp.MustCompile("`([^`\\n]+)`")
)

func replySnippet(text string) string {
	text = previewFence.ReplaceAllString(text, "")
	text = previewHeading.ReplaceAllString(text, "${1}:")
	text = previewLink.ReplaceAllString(text, "$1")
	text = previewBold.ReplaceAllString(text, "$1")
	text = previewCode.ReplaceAllString(text, "$1")
	return normalizeSnippet(text, 200)
}
