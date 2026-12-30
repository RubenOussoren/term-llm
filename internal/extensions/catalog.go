package extensions

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// Catalog is the directory published on term-llm-contrib's default branch.
// Entries describe what to preview. Only the downloaded manifest and commit
// determine what gets installed and which approvals it needs.
type Catalog struct {
	Version    int            `json:"version"`
	Extensions []CatalogEntry `json:"extensions"`
}

// CatalogEntry describes a listing, not a publisher trust decision.
type CatalogEntry struct {
	ID          string `json:"id"`
	Source      string `json:"source"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Database    bool   `json:"database,omitempty"`
}

const (
	catalogEndpoint = "/repos/term-llm/term-llm-contrib/contents/extensions/catalog.json"
	maxCatalogBytes = 256 << 10
)

// FetchCatalog reads one bounded file. Browsing never contacts listed repositories.
func (f *GitHubFetcher) FetchCatalog(ctx context.Context) (Catalog, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	// A renamed or transferred repo must not silently become the directory.
	client := *f.HTTP
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := f.getWith(ctx, &client, catalogEndpoint, "application/vnd.github.raw+json")
	if err != nil {
		return Catalog{}, fmt.Errorf("fetch extension catalog: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCatalogBytes+1))
	if err != nil {
		return Catalog{}, fmt.Errorf("read extension catalog: %w", err)
	}
	return parseCatalog(data)
}

func parseCatalog(data []byte) (Catalog, error) {
	if len(data) > maxCatalogBytes {
		return Catalog{}, fmt.Errorf("extension catalog exceeds %d bytes", maxCatalogBytes)
	}
	var c Catalog
	// Allow new display metadata. Changes to source semantics require a new version.
	if err := json.Unmarshal(data, &c); err != nil {
		return Catalog{}, fmt.Errorf("invalid extension catalog: %w", err)
	}
	if c.Version != 1 {
		return Catalog{}, fmt.Errorf("unsupported extension catalog version %d; update term-llm or install with owner/repo", c.Version)
	}
	if len(c.Extensions) == 0 || len(c.Extensions) > 500 {
		return Catalog{}, fmt.Errorf("invalid extension catalog entry count")
	}
	seen := make(map[string]bool, len(c.Extensions))
	for i, e := range c.Extensions {
		if !ValidID(e.ID) || seen[e.ID] {
			return Catalog{}, fmt.Errorf("invalid or duplicate ID at extension catalog entry %d", i+1)
		}
		seen[e.ID] = true
		if !catalogText(e.Title, 100) || !catalogText(e.Description, 300) {
			return Catalog{}, fmt.Errorf("invalid catalog title or description for %s", e.ID)
		}
		if !e.validSource() {
			return Catalog{}, fmt.Errorf("invalid catalog source for %s", e.ID)
		}
	}
	return c, nil
}

func catalogText(s string, limit int) bool {
	return s != "" && len(s) <= limit && s == strings.TrimSpace(s) && strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

var catalogSegment = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_.-]*$`)

func (e CatalogEntry) validSource() bool {
	src, err := ParseSource(e.Source)
	if err != nil || src.Ref != "" || src.String() != e.Source || src.DefaultID() != e.ID || len(e.Source) > 256 {
		return false
	}
	for part := range strings.SplitSeq(e.Source, "/") {
		if !catalogSegment.MatchString(part) || strings.HasSuffix(strings.ToLower(part), ".git") {
			return false
		}
	}
	return true
}

// Resolve a short name only for new installs. The plan and lock file always
// carry a concrete GitHub source, so catalog edits cannot redirect updates.
func (in *Installer) installSource(ctx context.Context, raw string) (Source, error) {
	id := strings.TrimSpace(raw)
	if strings.Contains(id, "/") {
		return ParseSource(raw)
	}
	if !ValidID(id) {
		return Source{}, fmt.Errorf("use a lowercase catalog ID or a GitHub source (owner/repo)")
	}
	if in.Fetcher == nil {
		return Source{}, fmt.Errorf("no extension fetcher configured")
	}
	catalog, err := in.Fetcher.FetchCatalog(ctx)
	if err != nil {
		return Source{}, err
	}
	for _, entry := range catalog.Extensions {
		if entry.ID == id {
			return ParseSource(entry.Source)
		}
	}
	return Source{}, fmt.Errorf("extension %q is not in the catalog; use owner/repo to install directly", id)
}
