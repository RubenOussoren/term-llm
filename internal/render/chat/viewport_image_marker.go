package chat

import (
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"
)

// ViewportImageMarkerPrefix identifies a placeholder for a terminal image row.
const ViewportImageMarkerPrefix = "@@TERM_LLM_IMAGE:"

// ViewportImageToken derives a compact, stable marker token from an image key.
func ViewportImageToken(key string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	return strconv.FormatUint(h.Sum64(), 16)
}

// ViewportImageMarkerGrid reserves one placeholder line per image row.
func ViewportImageMarkerGrid(token string, height int) string {
	var b strings.Builder
	for row := range max(1, height) {
		if row > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%s%s:%d@@", ViewportImageMarkerPrefix, token, row)
	}
	return b.String()
}

// ParseViewportImageMarkerBody reads the token and row between the marker delimiters.
func ParseViewportImageMarkerBody(body string) (string, int, bool) {
	token, rowStr, ok := strings.Cut(body, ":")
	if !ok {
		return "", 0, false
	}
	row, err := strconv.Atoi(rowStr)
	return token, row, err == nil
}
