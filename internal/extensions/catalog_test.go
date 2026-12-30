package extensions

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/term-llm/term-llm/internal/testutil/must"
)

const catalogEntry = `{"id":"glow","source":"someone/term-llm-glow","title":"Glow","description":"A theme"}`
const catalogJSON = `{"version":1,"extensions":[` + catalogEntry + `]}`

func TestGitHubCatalog(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != catalogEndpoint || r.Header.Get("Accept") != "application/vnd.github.raw+json" {
			t.Errorf("unexpected request: %s %s", r.URL, r.Header.Get("Accept"))
		}
		fmt.Fprint(w, catalogJSON)
	}))
	defer srv.Close()
	fetcher := GitHubFetcher{HTTP: srv.Client(), BaseURL: srv.URL}
	c, err := fetcher.FetchCatalog(t.Context())
	must.NoErr(t, err)
	if len(c.Extensions) != 1 || c.Extensions[0].Source != "someone/term-llm-glow" {
		t.Fatalf("catalog = %+v", c)
	}
}

func TestCatalogRefusesRedirectsAndOversizeResponses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case catalogEndpoint:
			http.Redirect(w, r, "/other", http.StatusMovedPermanently)
		case "/large" + catalogEndpoint:
			fmt.Fprint(w, catalogJSON, strings.Repeat(" ", maxCatalogBytes))
		default:
			t.Error("followed redirect")
		}
	}))
	defer srv.Close()
	for _, prefix := range []string{"", "/large"} {
		f := GitHubFetcher{HTTP: srv.Client(), BaseURL: srv.URL + prefix}
		if _, err := f.FetchCatalog(t.Context()); err == nil {
			t.Errorf("accepted invalid response from %q", prefix)
		}
	}
}

func TestCatalogAllowsAdditiveMetadata(t *testing.T) {
	data := strings.Replace(catalogJSON, `"id":`, `"category":"theme","id":`, 1)
	c, err := parseCatalog([]byte(data))
	must.NoErr(t, err)
	if c.Extensions[0].ID != "glow" {
		t.Fatalf("catalog = %+v", c)
	}
}

func TestCatalogValidation(t *testing.T) {
	for _, bad := range []string{
		`{"version":1,"extensions":[]}`,
		`{"version":1,"extensions":[` + catalogEntry + `,` + catalogEntry + `]}`,
		strings.Replace(catalogJSON, `"version":1`, `"version":2`, 1),
		strings.Replace(catalogJSON, "Glow", `Gl\u202eow`, 1),
		strings.Replace(catalogJSON, `"id":`, `"id":"other","id":`, 1),
		strings.Replace(catalogJSON, "A theme", `A\ntheme`, 1),
		strings.Replace(catalogJSON, "Glow", strings.Repeat("x", 101), 1),
	} {
		if _, err := parseCatalog([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	for _, src := range []string{"glow", "owner/other", "owner/glow@v1", "owner//glow", "owner/repo/.hidden/glow", "owner/repo/a b/glow", "owner/repo.git/glow", "https://github.com/owner/glow"} {
		if _, err := parseCatalog([]byte(strings.Replace(catalogJSON, "someone/term-llm-glow", src, 1))); err == nil {
			t.Errorf("accepted %q", src)
		}
	}
}

func (f *fakeFetcher) FetchCatalog(context.Context) (Catalog, error) {
	f.catalogCalls++
	return parseCatalog([]byte(catalogJSON))
}

func TestCatalogInstallRecordsResolvedSource(t *testing.T) {
	in, f := newTestInstaller(t)
	if _, err := in.PlanInstall(t.Context(), "Glow", ""); err == nil || !strings.Contains(err.Error(), "lowercase") {
		t.Fatalf("invalid ID: %v", err)
	}
	plan, err := in.PlanInstall(t.Context(), "glow", "custom")
	must.NoErr(t, err)
	if plan.ID != "custom" || plan.Official || plan.Source.String() != "someone/term-llm-glow" {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	must.NoErr(t, in.Apply(plan))
	f.head = commitB
	update, err := in.PlanUpdate(t.Context(), "custom", "")
	must.NoErr(t, err)
	if update.Source != plan.Source || update.Commit != commitB || f.catalogCalls != 1 {
		t.Fatalf("update did not follow the original source: %+v, lookups: %d", update, f.catalogCalls)
	}
	if _, err := in.PlanInstall(t.Context(), "not-listed", ""); err == nil || !strings.Contains(err.Error(), "not in the catalog") {
		t.Fatalf("unknown ID: %v", err)
	}
}

func TestExplicitSourceSkipsCatalog(t *testing.T) {
	in, f := newTestInstaller(t)
	plan, err := in.PlanInstall(t.Context(), "term-llm/term-llm-contrib/extensions/glow", "")
	must.NoErr(t, err)
	must.NoErr(t, in.Apply(plan))
	if _, err := in.PlanInstall(t.Context(), "glow", ""); err == nil {
		t.Fatal("catalog install replaced an existing source")
	}
	update, err := in.PlanUpdate(t.Context(), "glow", "")
	must.NoErr(t, err)
	if !plan.Official || update.Source != plan.Source || f.catalogCalls != 1 {
		t.Fatalf("unexpected source change or lookup: %+v, %d", update.Source, f.catalogCalls)
	}
}
