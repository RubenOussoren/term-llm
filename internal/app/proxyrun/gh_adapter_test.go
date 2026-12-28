package proxyrun

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/term-llm/term-llm/internal/testutil/must"
	"github.com/term-llm/term-llm/internal/testutil/webtest"
)

// Exercise the HTTP boundary independently of the Unix socket, which RunGH
// tests cover. The relay is a real server to exercise the outbound transport.
func ghAdapterForTest(t *testing.T, relay http.HandlerFunc) http.HandlerFunc {
	t.Helper()
	srv := httptest.NewServer(relay)
	t.Cleanup(srv.Close)
	h, cleanup, err := newGHAdapter(srv.URL+"/team/github", testToken)
	must.NoErr(t, err)
	t.Cleanup(cleanup)
	return h.ServeHTTP
}

func TestGHAdapterForwarding(t *testing.T) {
	const path = "/repos/octo/cat/git/refs/heads%2Ffeat%2F1?z=2&a=1&q=repo%3Aocto%2Fcat+is%3Aopen&empty="
	const link = `<https://api.github.com/repositories/1/issues?page=2>; rel="next"`
	var compressed bytes.Buffer
	zw := gzip.NewWriter(&compressed)
	_, err := io.WriteString(zw, `{"ok":true}`)
	must.NoErr(t, err)
	must.NoErr(t, zw.Close())
	serve := ghAdapterForTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != "/team/github"+path || !strings.HasPrefix(r.Host, "127.0.0.1:") {
			t.Errorf("relay target changed: %s %s", r.Host, r.RequestURI)
		}
		if r.Header.Get("Authorization") != "Bearer "+testToken || len(r.Header.Values("Authorization")) != 1 || r.Header.Get("X-Term-LLM-Proxy-App") != "gh" {
			t.Error("wrong relay credentials or attribution")
		}
		if r.Header.Get("Accept") != "application/vnd.github+json" || r.Header.Get("User-Agent") != "GitHub CLI" || r.Header.Get("X-GitHub-Api-Version") != "2022-11-28" || r.Header.Get("Accept-Encoding") != "gzip" {
			t.Error("standard GitHub headers not preserved")
		}
		w.Header().Set("Link", link)
		w.Header().Set("Content-Encoding", "gzip")
		w.Write(compressed.Bytes())
	})
	r := httptest.NewRequest("GET", path, nil)
	r.Host = "API.GitHub.COM:443"
	r.Header.Add("Authorization", "token dummy")
	r.Header.Add("Authorization", "token duplicate")
	r.Header.Set("X-Term-LLM-Proxy-App", "spoofed")
	r.Header.Set("Accept", "application/vnd.github+json")
	r.Header.Set("Accept-Encoding", "gzip")
	r.Header.Set("User-Agent", "GitHub CLI")
	r.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	out := webtest.Serve(serve, r)
	webtest.Status(t, out, 200)
	if out.Header().Get("Link") != link || out.Header().Get("Content-Encoding") != "gzip" || !bytes.Equal(out.Body.Bytes(), compressed.Bytes()) {
		t.Fatal("response compression or pagination changed")
	}
}

func TestGHAdapterStripsCredentialsAndTrailers(t *testing.T) {
	const body = `{"query":"{viewer{login}}"}`
	blocked := []string{
		"Cookie", "Proxy-Authorization", "X-Api-Key", "Api-Key", "X-Goog-Api-Key", "Forwarded",
		"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-IP", "X-Original-URL",
		"X-Rewrite-URL", "X-Term-LLM-Proxy-Admin", "X-Hop-Secret",
	}
	serve := ghAdapterForTest(t, func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil || string(data) != body || r.Method != "POST" || r.URL.Path != "/team/github/graphql" {
			t.Errorf("GraphQL request changed: %s %s, %q, %v", r.Method, r.URL, data, err)
		}
		if len(r.Trailer) > 0 || r.Header.Get("Accept-Encoding") != "" || r.Header.Get("Authorization") != "Bearer "+testToken {
			t.Error("unexpected trailers, compression or credentials")
		}
		for _, k := range blocked {
			if r.Header.Get(k) != "" {
				t.Errorf("request header %s leaked", k)
			}
		}
		w.Header().Set("Set-Cookie", "gh_sess=secret")
		w.Header().Set("Authorization", "Bearer leaked-upstream")
		w.Header().Set("Trailer", "Set-Cookie")
		io.WriteString(w, `{"ok":true}`)
		w.Header().Set(http.TrailerPrefix+"Set-Cookie", "late=secret")
	})
	r := webtest.JSON("POST", "/graphql", body)
	r.Host, r.ContentLength = "api.github.com", -1
	r.Header.Set("Connection", "close, X-Hop-Secret")
	for _, k := range blocked {
		r.Header.Set(k, "secret")
	}
	r.Trailer = http.Header{"X-Smuggled": {"secret"}}
	out := webtest.Serve(serve, r)
	webtest.Status(t, out, 200)
	if out.Header().Get("Set-Cookie") != "" || out.Header().Get("Authorization") != "" || len(out.Result().Trailer) != 0 {
		t.Fatal("response leaked credentials or trailers")
	}
}

func checkGHError(t *testing.T, out *httptest.ResponseRecorder, status int, hint string) {
	t.Helper()
	webtest.Status(t, out, status)
	var payload struct{ Message string }
	must.NoErr(t, json.Unmarshal(out.Body.Bytes(), &payload))
	if payload.Message == "" || !strings.Contains(payload.Message, hint) || strings.Contains(out.Body.String(), testToken) || out.Header().Get("Location") != "" || out.Header().Get("WWW-Authenticate") != "" {
		t.Fatalf("unexpected proxy error: %v %q", out.Header(), out.Body)
	}
}

func TestGHAdapterRejectsInvalidRequestsLocally(t *testing.T) {
	serve := ghAdapterForTest(t, func(http.ResponseWriter, *http.Request) { t.Error("blocked request reached relay") })
	for _, tc := range []struct {
		method, target, host, upgrade string
		status                        int
	}{
		{"GET", "/assets", "uploads.github.com", "", 403},
		{"GET", "/user", "github.com", "", 403},
		{"GET", "/user", "api.github.com:80", "", 403},
		{"CONNECT", "api.github.com:443", "api.github.com", "", 405},
		{"TRACE", "/user", "api.github.com", "", 405},
		{"GET", "/user", "api.github.com", "Upgrade", 400},
		{"GET", "/user", "api.github.com", "Connection", 400},
		{"GET", "https://api.github.com/user", "api.github.com", "", 400},
		{"GET", "http://other.example/user", "api.github.com", "", 400},
		{"GET", "//other.example/user", "api.github.com", "", 400},
		{"GET", "/%2fother.example/user", "api.github.com", "", 400},
		{"GET", "/repos/../admin", "api.github.com", "", 400},
		{"GET", "/repos/%252e%252e/admin", "api.github.com", "", 400},
		{"GET", "/repos/a%5Cb", "api.github.com", "", 400},
	} {
		t.Run(tc.method+" "+tc.host+tc.target+tc.upgrade, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, tc.target, nil)
			r.Host = tc.host
			if tc.upgrade != "" {
				r.Header.Set(tc.upgrade, "upgrade")
			}
			checkGHError(t, webtest.Serve(serve, r), tc.status, "")
		})
	}
}

func TestGHAdapterRelayErrors(t *testing.T) {
	const githubBody = `{"message":"Bad credentials"}`
	serve := ghAdapterForTest(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/team/github/proxy-401":
			w.Header().Set("WWW-Authenticate", `Bearer realm="proxy"`)
			http.Error(w, "unauthorized or route not granted", 401)
		case "/team/github/github-401":
			w.Header().Set("X-Term-LLM-Proxy-Request-ID", "px_gh401")
			w.Header().Set("X-RateLimit-Remaining", "59")
			w.WriteHeader(401)
			io.WriteString(w, githubBody)
		case "/team/github/refused":
			w.Header().Set("X-Term-LLM-Proxy-Redirect", "refused")
			w.WriteHeader(502)
		case "/team/github/redirect":
			http.Redirect(w, r, "/must-not-follow", 307)
		case "/team/github/not-modified":
			w.Header().Set("ETag", `"v1"`)
			w.WriteHeader(304)
		default:
			t.Errorf("unexpected relay request: %s", r.URL.Path)
		}
	})
	get := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		r.Host = "api.github.com"
		return webtest.Serve(serve, r)
	}
	checkGHError(t, get("/proxy-401"), 403, "grant")
	checkGHError(t, get("/redirect"), 502, "redirect")
	checkGHError(t, get("/refused"), 502, "redirect")
	out := get("/github-401")
	webtest.Status(t, out, 401)
	if out.Body.String() != githubBody || out.Header().Get("X-RateLimit-Remaining") != "59" {
		t.Error("GitHub error was not preserved")
	}
	out = get("/not-modified")
	webtest.Status(t, out, 304)
	if out.Header().Get("ETag") != `"v1"` || out.Body.Len() != 0 {
		t.Error("304 was treated as a redirect")
	}
}

func TestGHAdapterCancellationAndUnavailableRelay(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	}))
	defer relay.Close()
	h, cleanup, err := newGHAdapter(relay.URL+"/github", testToken)
	must.NoErr(t, err)
	defer cleanup()
	r := httptest.NewRequestWithContext(ctx, "GET", "/user", nil)
	r.Host = "api.github.com"
	checkGHError(t, webtest.Serve(h.ServeHTTP, r), 503, "canceled")
	relay.Close()
	out := webtest.Serve(h.ServeHTTP, r.WithContext(t.Context()))
	checkGHError(t, out, 502, "reach")
	if strings.Contains(out.Body.String(), relay.URL) {
		t.Error("disclosed relay URL")
	}
}
