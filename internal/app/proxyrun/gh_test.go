package proxyrun

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/term-llm/term-llm/internal/testutil/must"
	"gopkg.in/yaml.v3"
)

func fakeGH(t *testing.T, dir, body string) string {
	t.Helper()
	path := filepath.Join(dir, "gh")
	must.NoErr(t, os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o700))
	return path
}

func dialUnixGET(t *testing.T, sockPath, rawTarget string) (int, string) {
	t.Helper()
	conn, err := net.DialTimeout("unix", sockPath, 2*time.Second)
	must.NoErr(t, err)
	defer conn.Close()
	must.NoErr(t, conn.SetDeadline(time.Now().Add(2*time.Second)))
	_, err = io.WriteString(conn, "GET "+rawTarget+" HTTP/1.1\r\nHost: api.github.com\r\nConnection: close\r\n\r\n")
	must.NoErr(t, err)
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodGet})
	must.NoErr(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	must.NoErr(t, err)
	return resp.StatusCode, string(body)
}

func TestValidateGHArgs(t *testing.T) {
	for _, allowed := range [][]string{
		nil, {"--version"}, {"pr", "list", "--state", "open"},
		{"auth", "status"}, {"auth", "status", "--active"}, {"--", "auth", "status"},
		{"help", "auth"}, {"pr", "list", "--author", "auth"},
		{"-R", "o/r", "pr", "list", "--author", "auth"},
		{"--hostname", "github.com", "auth", "status"},
	} {
		must.NoErr(t, ValidateGHArgs(allowed))
	}
	for _, denied := range [][]string{
		{"auth"}, {"auth", "login"}, {"auth", "logout"}, {"auth", "setup-git"},
		{"auth", "token"}, {"auth", "refresh"}, {"auth", "switch"}, {"auth", "git-credential"},
		{"auth", "--help"}, {"auth", "--", "login"}, {"--", "auth", "login"}, {"-h", "auth", "login"},
		{"--hostname", "github.com", "auth", "setup-git"}, {"-h", "github.com", "auth", "token"},
		{"--hostname=github.com", "auth", "login"}, {"-h", "github.com", "--force", "auth", "setup-git"},
	} {
		if err := ValidateGHArgs(denied); err == nil {
			t.Errorf("ValidateGHArgs(%v) expected error", denied)
		}
	}
}

func TestGHWriteConfigYAMLQuotesSpecialPaths(t *testing.T) {
	dir := t.TempDir()
	for _, sockPath := range []string{
		"/tmp/tlgh-123/gh.sock",
		`/tmp/space & "quote" #c: \x/gh.sock`,
		"/tmp/inject\nfake: true/gh.sock",
	} {
		must.NoErr(t, writeGHConfig(dir, sockPath))
		data, err := os.ReadFile(filepath.Join(dir, "config.yml"))
		must.NoErr(t, err)
		var parsed map[string]string
		must.NoErr(t, yaml.Unmarshal(data, &parsed))
		if len(parsed) != 2 || parsed["version"] != "1" || parsed["http_unix_socket"] != sockPath {
			t.Fatalf("config round-trip for %q = %#v\n%s", sockPath, parsed, data)
		}
	}
}

func TestGHEnvTokenFileAliases(t *testing.T) {
	const file = "/worker/gh-token"
	const path = "/worker/gh-token-bin:/usr/bin"
	env := buildGHEnv([]string{
		"PATH=" + path, "PWD=" + file + "-repo", "TOKEN_ALIAS=" + file,
		"TOKEN_URL=file://" + file, "ENCODED_ALIAS=file:///worker/gh%2Dtoken#key",
	}, "/run/gh", testToken, file)
	if lookupEnv(env, "PATH") != path || lookupEnv(env, "PWD") != file+"-repo" {
		t.Error("unrelated paths sharing the token file's prefix must be preserved")
	}
	for _, key := range []string{"TOKEN_ALIAS", "TOKEN_URL", "ENCODED_ALIAS"} {
		if lookupEnv(env, key) != "" {
			t.Errorf("token file alias %s leaked", key)
		}
	}
}

func TestRunGHEnvConfigSocketAndCleanup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket launcher test")
	}
	var seenAuth, seenPath atomic.Value
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth.Store(r.Header.Get("Authorization"))
		seenPath.Store(r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"login":"octocat"}`)
	}))
	defer relay.Close()

	home, work := t.TempDir(), t.TempDir()
	userGH := filepath.Join(home, ".config", "gh")
	must.NoErr(t, os.MkdirAll(userGH, 0o700))
	hostsBefore := []byte("github.com:\n    oauth_token: real-user-login\n")
	must.NoErr(t, os.WriteFile(filepath.Join(userGH, "hosts.yml"), hostsBefore, 0o600))

	const tagged = testToken + ".worker"
	tokFile := filepath.Join(work, "gh-token")
	must.NoErr(t, os.WriteFile(tokFile, []byte(tagged+"\n"), 0o600))
	envFile := filepath.Join(work, "env")
	cwdFile := filepath.Join(work, "cwd")

	command := fakeGH(t, work, `set -eu
env > "$ENV_FILE"
pwd > "$CWD_FILE"
printf '%s\n' "$GH_CONFIG_DIR"
IFS= read -r _ || true
`)

	inR, inW, err := os.Pipe()
	must.NoErr(t, err)
	defer inR.Close()
	defer inW.Close()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		defer outW.Close()
		done <- RunGH(context.Background(), GHOptions{
			URL: relay.URL + "/github/", TokenFile: tokFile, Command: command,
			Args: []string{"auth", "status"}, In: inR, Out: outW, Err: io.Discard,
			Env: []string{
				"PATH=" + os.Getenv("PATH"), "HOME=" + home, "GH_REPO=octocat/hello-world", "GH_HOST=GITHUB.COM",
				"GH_TOKEN=ghp_real", "GITHUB_TOKEN=ghp_real2", "GH_ENTERPRISE_TOKEN=ghp_ent", "GITHUB_ENTERPRISE_TOKEN=ghp_ent2",
				"GH_CONFIG_DIR=" + userGH, "XDG_CACHE_HOME=" + filepath.Join(home, ".cache"),
				"XDG_STATE_HOME=" + filepath.Join(home, ".local", "state"), "XDG_DATA_HOME=" + filepath.Join(home, ".local", "share"),
				EnvGHProxyURL + "=" + relay.URL + "/github/", EnvGHProxyToken + "=" + testToken, EnvGHProxyTokenFile + "=" + tokFile,
				"TERM_LLM_PROXY_ADMIN_TOKEN=sk-tlpadm-secret", "ALIAS_TOK=" + testToken, "ALIAS_FILE=" + tokFile,
				"HTTP_PROXY=http://ambient:8080", "HTTPS_PROXY=http://ambient:8080", "GH_TELEMETRY=enabled", "DO_NOT_TRACK=0",
				"ENV_FILE=" + envFile, "CWD_FILE=" + cwdFile,
			},
		})
	}()

	cfgDir, err := bufio.NewReader(outR).ReadString('\n')
	must.NoErr(t, err)
	cfgDir = strings.TrimSpace(cfgDir)

	cfgBytes, err := os.ReadFile(filepath.Join(cfgDir, "config.yml"))
	must.NoErr(t, err)
	var cfg map[string]string
	must.NoErr(t, yaml.Unmarshal(cfgBytes, &cfg))
	sockPath := cfg["http_unix_socket"]
	if cfg["version"] != "1" || sockPath == "" {
		t.Fatalf("unexpected config.yml: %s", cfgBytes)
	}
	for _, check := range []struct {
		p    string
		want os.FileMode
	}{
		{filepath.Dir(cfgDir), 0o700}, {cfgDir, 0o700},
		{filepath.Join(cfgDir, "config.yml"), 0o600}, {sockPath, 0o600},
	} {
		st, err := os.Stat(check.p)
		must.NoErr(t, err)
		if st.Mode().Perm() != check.want {
			t.Fatalf("%s mode = %04o, want %04o", check.p, st.Mode().Perm(), check.want)
		}
	}

	status, body := dialUnixGET(t, sockPath, "/user")
	badStatus, _ := dialUnixGET(t, sockPath, "/user/..")
	must.NoErr(t, inW.Close())
	must.NoErr(t, <-done)
	if status != http.StatusOK || body != `{"login":"octocat"}` || seenAuth.Load() != "Bearer "+tagged || seenPath.Load() != "/github/user" {
		t.Fatalf("adapter/relay mismatch: status=%d body=%q auth=%v path=%v", status, body, seenAuth.Load(), seenPath.Load())
	}
	if badStatus != http.StatusBadRequest {
		t.Fatalf("traversal status = %d, want 400 directly from adapter (not ServeMux 301)", badStatus)
	}

	// Verify env isolation, preservation, and complete temp cleanup.
	values := envMap(t, envFile)
	rawEnv, err := os.ReadFile(envFile)
	must.NoErr(t, err)
	if strings.Contains(string(rawEnv), testToken) || strings.Contains(string(rawEnv), tokFile) || strings.Contains(string(rawEnv), "ghp_") {
		t.Fatalf("secret leaked to child env:\n%s", rawEnv)
	}
	cwdBytes, err := os.ReadFile(cwdFile)
	must.NoErr(t, err)
	wantCWD, err := os.Getwd()
	must.NoErr(t, err)
	if strings.TrimSpace(string(cwdBytes)) != wantCWD || values["HOME"] != home || values["GH_REPO"] != "octocat/hello-world" {
		t.Fatalf("HOME/GH_REPO/cwd not preserved: cwd=%q home=%q repo=%q", strings.TrimSpace(string(cwdBytes)), values["HOME"], values["GH_REPO"])
	}
	if values["GH_HOST"] != "github.com" || values["GH_TOKEN"] != ghDummyToken ||
		values["GH_NO_UPDATE_NOTIFIER"] != "1" || values["GH_NO_EXTENSION_UPDATE_NOTIFIER"] != "1" ||
		values["GH_TELEMETRY"] != "false" || values["DO_NOT_TRACK"] != "1" || values[envGHProxyActive] != "1" {
		t.Fatalf("unexpected forced env: %#v", values)
	}
	for _, key := range []string{"XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME"} {
		if !strings.HasPrefix(values[key], filepath.Dir(cfgDir)+string(os.PathSeparator)) {
			t.Fatalf("%s = %q not isolated in run dir", key, values[key])
		}
	}
	for _, stripped := range []string{"GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "TERM_LLM_PROXY_ADMIN_TOKEN", "ALIAS_TOK", "ALIAS_FILE", "HTTPS_PROXY", EnvGHProxyURL, EnvGHProxyToken, EnvGHProxyTokenFile} {
		if _, ok := values[stripped]; ok {
			t.Fatalf("stripped env %s leaked", stripped)
		}
	}
	if _, err := os.Stat(filepath.Dir(cfgDir)); !os.IsNotExist(err) {
		t.Fatalf("run dir not removed: %s", filepath.Dir(cfgDir))
	}
	hostsAfter, err := os.ReadFile(filepath.Join(userGH, "hosts.yml"))
	must.NoErr(t, err)
	if !bytes.Equal(hostsBefore, hostsAfter) {
		t.Fatal("user ~/.config/gh/hosts.yml modified")
	}
}

func TestRunGHLongTMPDIRAndCancellationAndExitCodes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket launcher test")
	}
	// Long TMPDIR falls back to a short private /tmp/tlgh-* directory for the entire run dir.
	longTmp := filepath.Join(t.TempDir(), strings.Repeat("long-tmpdir-segment-", 6))
	must.NoErr(t, os.MkdirAll(longTmp, 0o700))
	t.Setenv("TMPDIR", longTmp)

	work := t.TempDir()
	inR, inW, err := os.Pipe()
	must.NoErr(t, err)
	defer inR.Close()
	defer inW.Close()
	// Let the child exit while a relay request is still pending. The launcher
	// must cancel that request even though the caller's context is still live.
	relay := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_ = inW.Close()
		<-r.Context().Done()
	}))
	defer relay.Close()
	defer relay.CloseClientConnections()
	outR, outW := io.Pipe()
	command := fakeGH(t, work, "printf '%s\\n' \"$GH_CONFIG_DIR\"\nIFS= read -r _ || true\n")
	done := make(chan error, 1)
	go func() {
		defer outW.Close()
		done <- RunGH(t.Context(), GHOptions{
			URL: relay.URL + "/github", Token: testToken, Command: command,
			Args: []string{"pr", "list"}, In: inR, Out: outW, Err: io.Discard,
			Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + work},
		})
	}()
	cfgDir, err := bufio.NewReader(outR).ReadString('\n')
	must.NoErr(t, err)
	runDir := filepath.Dir(strings.TrimSpace(cfgDir))
	sockPath := filepath.Join(runDir, "gh.sock")
	if !strings.HasPrefix(runDir, "/tmp/tlgh-") || len(sockPath) > maxGHUnixSocketPathLen {
		t.Fatalf("expected short /tmp/tlgh-* fallback, got %q (len=%d)", sockPath, len(sockPath))
	}
	status, body := dialUnixGET(t, sockPath, "/user")
	must.NoErr(t, <-done)
	if status != http.StatusServiceUnavailable || !strings.Contains(body, "canceled") {
		t.Fatalf("pending request on child exit: %d %s", status, body)
	}
	if _, err := os.Stat(runDir); !os.IsNotExist(err) {
		t.Fatalf("fallback run dir survived exit: %s", runDir)
	}

	// Non-zero exit code preserved quietly as ChildExitError.
	var childExit *ChildExitError
	err = RunGH(context.Background(), GHOptions{
		URL: relay.URL + "/github", Token: testToken, Command: fakeGH(t, work, "exit 4\n"),
		Out: io.Discard, Err: io.Discard, Env: []string{"PATH=" + os.Getenv("PATH")},
	})
	if !errors.As(err, &childExit) || childExit.Code != 4 {
		t.Fatalf("got err=%v, want ChildExitError 4", err)
	}

	// Context cancellation terminates child via SIGTERM and cleans up immediately (no sleep).
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	inR2, inW2, err := os.Pipe()
	must.NoErr(t, err)
	defer inR2.Close()
	defer inW2.Close()
	outR2, outW2 := io.Pipe()
	command = fakeGH(t, work, "printf '%s\\n' \"$GH_CONFIG_DIR\"\nexec cat\n")
	done2 := make(chan error, 1)
	go func() {
		defer outW2.Close()
		done2 <- RunGH(ctx, GHOptions{
			URL: relay.URL + "/github", Token: testToken, Command: command,
			In: inR2, Out: outW2, Err: io.Discard, Env: []string{"PATH=" + os.Getenv("PATH")},
		})
	}()
	cancelCfgDir, err := bufio.NewReader(outR2).ReadString('\n')
	must.NoErr(t, err)
	cancelRunDir := filepath.Dir(strings.TrimSpace(cancelCfgDir))
	cancel()
	err = <-done2
	if !errors.As(err, &childExit) || childExit.Code != 130 {
		t.Fatalf("cancel err = %v, want ChildExitError 130", err)
	}
	if _, err := os.Stat(cancelRunDir); !os.IsNotExist(err) {
		t.Fatalf("run dir survived cancellation: %s", cancelRunDir)
	}
}

func TestRunGHInvalidSettingsTokenRefsAndRecursionGuard(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix launcher test")
	}
	work := t.TempDir()
	marker := filepath.Join(work, "executed")
	command := fakeGH(t, work, "printf ran > \"$EXEC_MARKER\"\nexit 0\n")
	goodTokFile := filepath.Join(work, "good-tok")
	must.NoErr(t, os.WriteFile(goodTokFile, []byte(testToken+"\n"), 0o600))
	openTokFile := filepath.Join(work, "open-tok")
	must.NoErr(t, os.WriteFile(openTokFile, []byte(testToken+"\n"), 0o644))
	must.NoErr(t, os.Chmod(openTokFile, 0o644))

	baseEnv := []string{"PATH=" + os.Getenv("PATH"), "EXEC_MARKER=" + marker}
	for _, tc := range []struct {
		name    string
		opts    GHOptions
		wantSub string
	}{
		{"missing URL", GHOptions{Token: testToken, Env: baseEnv}, EnvGHProxyURL},
		{"missing token", GHOptions{URL: "https://proxy.example.test/github", Env: baseEnv}, EnvGHProxyTokenFile},
		{"both token flags", GHOptions{URL: "https://proxy.example.test/github", Token: testToken, TokenFile: goodTokFile, Env: baseEnv}, "not both"},
		{"non-private token file", GHOptions{URL: "https://proxy.example.test/github", TokenFile: openTokFile, Env: baseEnv}, "private"},
		{"non-loopback HTTP", GHOptions{URL: "http://proxy.example.test/github", Token: testToken, Env: baseEnv}, "HTTPS"},
		{"root mount", GHOptions{URL: "https://proxy.example.test/", Token: testToken, Env: baseEnv}, "mount"},
		{"ws scheme", GHOptions{URL: "wss://proxy.example.test/github", Token: testToken, Env: baseEnv}, "HTTPS"},
		{"traversal mount", GHOptions{URL: "https://proxy.example.test/github/../other", Token: testToken, Env: baseEnv}, "canonical"},
		{"PAT token", GHOptions{URL: "https://proxy.example.test/github", Token: "ghp_secret", Env: baseEnv}, "sk-tlp-"},
		{"admin token", GHOptions{URL: "https://proxy.example.test/github", Token: "sk-tlpadm-123", Env: baseEnv}, "sk-tlp-"},
		{"conflicting GH_HOST", GHOptions{URL: "https://proxy.example.test/github", Token: testToken, Env: append(append([]string(nil), baseEnv...), "GH_HOST=ghe.example.com")}, "GH_HOST"},
		{"denied gh auth login", GHOptions{URL: "https://proxy.example.test/github", Token: testToken, Args: []string{"auth", "login"}, Env: baseEnv}, "disabled"},
		{"recursion sentinel", GHOptions{Env: append(append([]string(nil), baseEnv...), envGHProxyActive+"=1")}, "--gh-command"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := tc.opts
			opts.Command, opts.Out, opts.Err = command, io.Discard, io.Discard
			err := RunGH(context.Background(), opts)
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("err = %v, want substring %q", err, tc.wantSub)
			}
			if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
				t.Fatal("gh executed despite invalid settings")
			}
		})
	}

	// Token references (file://, ${VAR}) and env fallbacks succeed cleanly.
	t.Setenv("TEST_GH_TOKEN_REF", testToken)
	okCmd := fakeGH(t, work, "exit 0\n")
	for _, opts := range []GHOptions{
		{URL: "https://proxy.example.test/github", Token: "file://" + goodTokFile, Command: okCmd, Env: []string{"PATH=" + os.Getenv("PATH")}},
		{URL: "https://proxy.example.test/github", Token: "${TEST_GH_TOKEN_REF}", Command: okCmd, Env: []string{"PATH=" + os.Getenv("PATH")}},
		{Command: okCmd, Env: []string{"PATH=" + os.Getenv("PATH"), EnvGHProxyURL + "=https://proxy.example.test/github", EnvGHProxyToken + "=" + testToken}},
		{Command: okCmd, Env: []string{"PATH=" + os.Getenv("PATH"), EnvGHProxyURL + "=https://proxy.example.test/github", EnvGHProxyTokenFile + "=" + goodTokFile}},
	} {
		opts.Out, opts.Err = io.Discard, io.Discard
		must.NoErr(t, RunGH(context.Background(), opts))
	}
}
