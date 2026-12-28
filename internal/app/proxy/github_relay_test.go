package proxy

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/term-llm/term-llm/internal/app/proxyrun"
	"github.com/term-llm/term-llm/internal/testutil/must"
	"github.com/term-llm/term-llm/internal/testutil/webtest"
)

const fixtureGitHubPAT = "github_pat_synthetic_server_only"

// Exercise the exact template and UI import flow. Intercept all outbound HTTPS
// in memory so the fixture never needs a GitHub login or network connection.
func githubRelay(t *testing.T) (*Service, Caller, string) {
	t.Helper()
	s := testService(t)
	cookie, csrf := loginAdmin(t, s)
	webtest.Status(t, adminRequest(s, "PUT", "secrets", map[string]any{
		"name": "github-pat", "value": fixtureGitHubPAT,
	}, cookie, csrf), 200)
	template, err := os.ReadFile(filepath.Join("..", "..", "..", "examples", "proxy", "github.yaml"))
	must.NoErr(t, err)
	_, apply := previewImport(t, s, cookie, csrf, "merge", string(template))
	webtest.Status(t, adminRequest(s, "POST", "import", apply, cookie, csrf), 200)
	client, token, err := s.store.createCaller("gh worker", []string{"github"}, s.snap)
	must.NoErr(t, err)
	s.transport.RegisterProtocol("https", demoTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.github.com" || r.Host != r.URL.Host || r.Header.Get("Authorization") != "Bearer "+fixtureGitHubPAT || len(r.Header.Values("Authorization")) != 1 {
			t.Error("GitHub relay did not pin the destination and substitute the stored PAT")
		}
		w := httptest.NewRecorder()
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /", "GET /user":
			io.WriteString(w, `{"login":"test-worker"}`)
		case "POST /graphql":
			body, err := io.ReadAll(r.Body)
			if err != nil || !strings.Contains(string(body), "pullRequests") {
				t.Error("expected pull request query")
			}
			io.WriteString(w, `{"data":{"repository":{"pullRequests":{"nodes":[{"number":42}],"totalCount":1,"pageInfo":{"hasNextPage":false}}}}}`)
		case "GET /repos/example/project/issues":
			w.Header().Set("Link", `<https://api.github.com/repositories/123/issues?page=2>; rel="next"`)
			io.WriteString(w, `[{"number":1}]`)
		case "GET /repositories/123/issues":
			if r.URL.Query().Get("page") != "2" {
				t.Error("expected page 2 from GitHub pagination link")
			}
			io.WriteString(w, `[{"number":2}]`)
		case "GET /repos/example/moved":
			http.Redirect(w, r, "https://example.invalid/other", http.StatusFound)
		default:
			t.Errorf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
		}
		return w.Result(), nil
	}))
	return s, client, token
}

func TestGitHubRelayExample(t *testing.T) {
	s, client, token := githubRelay(t)
	send := func(method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/github"+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		return webtest.Serve(s.ServeHTTP, req)
	}
	webtest.Status(t, send("GET", "/"), 200)
	webtest.Status(t, send("POST", "/user/keys"), 403)
	webtest.Status(t, send("GET", "/repos/example/moved"), 502)
	must.NoErr(t, s.store.revokeCaller(t.Context(), client.ID))
	webtest.Status(t, send("GET", "/user"), 401)
}

// Opt in with the absolute path of a native gh supporting http_unix_socket.
// Never pick up a PATH wrapper, a logged-in profile or a real repository.
func TestGitHubRelayNativeGH(t *testing.T) {
	binary := os.Getenv("TERM_LLM_TEST_GH_BINARY")
	if binary == "" || runtime.GOOS == "windows" {
		t.Skip("set TERM_LLM_TEST_GH_BINARY for Unix GitHub CLI compatibility verification")
	}
	if !filepath.IsAbs(binary) {
		t.Fatal("native test executable must be an absolute path")
	}
	s, client, token := githubRelay(t)
	server := httptest.NewServer(s)
	defer server.Close()
	home := t.TempDir()
	t.Chdir(home)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	run := func(want string, success bool, args ...string) {
		t.Helper()
		var out, stderr bytes.Buffer
		err := proxyrun.RunGH(ctx, proxyrun.GHOptions{
			URL: server.URL + "/github/", Token: token, Command: binary, Args: args,
			In: strings.NewReader(""), Out: &out, Err: &stderr,
			Env: []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "GH_PROMPT_DISABLED=1",
				"HTTP_PROXY=http://127.0.0.1:1", "HTTPS_PROXY=http://127.0.0.1:1"},
		})
		output := out.String() + stderr.String()
		if strings.Contains(output, token) || strings.Contains(output, fixtureGitHubPAT) {
			t.Fatal("credentials appeared in gh output")
		}
		if (err == nil) != success || !strings.Contains(output, want) {
			t.Fatalf("gh %v: %v; output = %q, want %q", args, err, output, want)
		}
	}
	run("test-worker", true, "api", "user", "--jq", ".login")
	run("42", true, "pr", "list", "-R", "example/project", "--json", "number", "--jq", ".[0].number")
	run("1\n2", true, "api", "--paginate", "repos/example/project/issues", "--jq", ".[].number")
	run("403", false, "api", "--include", "-X", "POST", "user/keys")
	run("502", false, "api", "--include", "repos/example/moved")
	must.NoErr(t, s.store.revokeCaller(t.Context(), client.ID))
	run("403", false, "api", "--include", "user")
}
