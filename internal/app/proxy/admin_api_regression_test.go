package proxy

import (
	"net/http"
	"testing"

	"github.com/term-llm/term-llm/internal/testutil/must"
	"github.com/term-llm/term-llm/internal/testutil/webtest"
)

func TestAdminAPIConfigAndExportWhenMoneySettingsUnavailable(t *testing.T) {
	s := testService(t)
	cookie, csrf := loginAdmin(t, s)
	revision := func() int64 {
		return proxyResponse[struct {
			Revision int64 `json:"revision"`
		}](t, adminRequest(s, http.MethodGet, "state", nil, cookie, csrf), http.StatusOK).Revision
	}
	before := revision()
	var settings string
	must.NoErr(t, s.store.db.QueryRow(`SELECT data FROM money_settings WHERE id=1`).Scan(&settings))
	execProxySQL(t, s.store, `UPDATE money_settings SET data='{' WHERE id=1`)

	// A malformed request is rejected before consulting the settings store.
	bad := rawAdminRequest(s, http.MethodPut, "config", `{"routes":[]} {}`, cookie, csrf)
	webtest.Status(t, bad, http.StatusBadRequest)

	// An explicit money override must not bypass the failed settings read.
	body := map[string]any{"revision": before, "routes": []Route{}, "money": MoneySettings{Timezone: "UTC"}}
	webtest.Status(t, adminRequest(s, http.MethodPut, "config", body, cookie, csrf), http.StatusServiceUnavailable)

	export := adminRequest(s, http.MethodGet, "export", nil, cookie, csrf)
	webtest.Status(t, export, http.StatusServiceUnavailable)
	if got := export.Header().Get("Content-Disposition"); got != "" {
		t.Fatalf("failed export advertised an attachment: %q", got)
	}

	execProxySQL(t, s.store, `UPDATE money_settings SET data=? WHERE id=1`, settings)
	if got := revision(); got != before {
		t.Fatalf("revision after failed config update = %d, want %d", got, before)
	}
	webtest.Status(t, adminRequest(s, http.MethodPut, "config", body, cookie, csrf), http.StatusOK, "retry with settings restored")
}

func TestAdminAPISpendLimitRejectsProviderDelete(t *testing.T) {
	s := testService(t)
	cookie, csrf := loginAdmin(t, s)
	body := map[string]int64{"revision": s.snap.revision}
	// DELETE is allowed for provider edits, but the spend-limit subresource
	// owns the path and must reject it even if the provider does not exist.
	webtest.Status(t, adminRequest(s, http.MethodDelete, "providers/missing/spend-limit", body, cookie, csrf), http.StatusMethodNotAllowed)
	webtest.Status(t, adminRequest(s, http.MethodDelete, "providers/missing", body, cookie, csrf), http.StatusNotFound)
}
