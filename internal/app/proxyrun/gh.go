package proxyrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/term-llm/term-llm/internal/fileprivacy"
	"github.com/term-llm/term-llm/internal/pathutil"
	"github.com/term-llm/term-llm/internal/proxyclient"
	"github.com/term-llm/term-llm/internal/proxyprofile"
)

const (
	EnvGHProxyURL       = "TERM_LLM_GH_PROXY_URL"
	EnvGHProxyToken     = "TERM_LLM_GH_PROXY_TOKEN"
	EnvGHProxyTokenFile = "TERM_LLM_GH_PROXY_TOKEN_FILE"

	envGHProxyActive       = "TERM_LLM_GH_PROXY_ACTIVE"
	ghDummyToken           = "term-llm-gh-proxy-dummy"
	maxGHUnixSocketPathLen = 92 // safely below macOS sun_path (104 incl. NUL, even with /private)
)

// GHOptions configures one proxied GitHub CLI (gh) invocation.
type GHOptions struct {
	URL       string
	Token     string
	TokenFile string
	Command   string
	Args      []string
	In        io.Reader
	Out, Err  io.Writer
	Env       []string
}

var ghRelay = relaySpec{
	label:        "GitHub",
	loginHint:    "direct GitHub login is disabled",
	envURL:       EnvGHProxyURL,
	envTokenFile: EnvGHProxyTokenFile,
	envToken:     EnvGHProxyToken,
	validateURL:  proxyclient.ValidateGHProxyURL,
	validateTok:  proxyclient.ValidateGHProxyToken,
}

var ghStrippedEnv = map[string]bool{
	"GH_TOKEN": true, "GITHUB_TOKEN": true,
	"GH_ENTERPRISE_TOKEN": true, "GITHUB_ENTERPRISE_TOKEN": true, "GITHUB_OAUTH_TOKEN": true,
	"GH_CONFIG_DIR": true, "GH_HOST": true,
	"GH_PATH": true, "GH_EXTENSION": true, "GH_REFRESH_LOG_PATH": true,
	"GH_NO_UPDATE_NOTIFIER": true, "GH_NO_EXTENSION_UPDATE_NOTIFIER": true,
	"GH_TELEMETRY": true, "DO_NOT_TRACK": true,
	"XDG_CACHE_HOME": true, "XDG_STATE_HOME": true, "XDG_DATA_HOME": true,
	"APPDATA": true, "LOCALAPPDATA": true,
	"HTTP_PROXY": true, "HTTPS_PROXY": true, "ALL_PROXY": true, "NO_PROXY": true,
}

// RunGH launches installed GitHub CLI (gh) behind a private Unix-socket HTTP
// adapter targeting a scoped term-llm GitHub relay route. Config, cache, state,
// and data directories are isolated per call and removed on exit.
func RunGH(ctx context.Context, opts GHOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	baseEnv := opts.Env
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	if lookupEnv(baseEnv, envGHProxyActive) != "" {
		return errors.New("detected recursive gh wrapper invocation; pass --gh-command with the real gh binary path (for example /usr/bin/gh)")
	}
	if err := ValidateGHArgs(opts.Args); err != nil {
		return err
	}
	if host := strings.TrimSpace(lookupEnv(baseEnv, "GH_HOST")); host != "" && !strings.EqualFold(host, "github.com") {
		return errors.New("conflicting GH_HOST; GitHub proxy only targets github.com")
	}
	root, token, tokenFile, err := ghRelay.resolve(opts.URL, opts.Token, opts.TokenFile, baseEnv)
	if err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return errors.New("GitHub proxy launcher requires Unix domain sockets and is not supported on Windows")
	}

	runDir, err := createGHRunDir()
	if err != nil {
		return err
	}
	defer os.RemoveAll(runDir)

	sockPath := filepath.Join(runDir, "gh.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return errors.New("could not bind temporary GitHub proxy Unix socket")
	}
	defer ln.Close()
	if err := os.Chmod(sockPath, fileprivacy.FileMode); err != nil {
		return errors.New("could not protect temporary GitHub proxy Unix socket")
	}

	if err := writeGHConfig(filepath.Join(runDir, "config"), sockPath); err != nil {
		return err
	}

	handler, adapterCleanup, err := newGHAdapter(root, token)
	if err != nil {
		return fmt.Errorf("prepare GitHub proxy adapter: %w", err)
	}
	defer adapterCleanup()

	serverCtx, cancelRequests := context.WithCancel(ctx)
	srv := &http.Server{
		Handler:           handler, // Serve directly without http.ServeMux path rewriting.
		BaseContext:       func(net.Listener) context.Context { return serverCtx },
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    1 << 20,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = srv.Serve(ln)
	}()
	defer closeGHServer(ctx, srv, serveDone)
	defer cancelRequests() // Stop in-flight requests before draining the server on child exit.

	env := buildGHEnv(baseEnv, runDir, token, tokenFile)
	cmd := nativeCommand(ctx, Options{
		Command: opts.Command, Args: opts.Args,
		In: opts.In, Out: opts.Out, Err: opts.Err,
	}, env, "gh", "")
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	return runNativeCommand(ctx, cmd, "gh")
}

// ValidateGHArgs allows only status under gh auth. gh accepts subcommand flags
// before the command. For a flag without '=', check both possible readings of
// the next word (command or flag value), then stop at the first definite command.
func ValidateGHArgs(args []string) error {
	mayBeValue := false
	for i, arg := range args {
		if strings.HasPrefix(arg, "-") {
			mayBeValue = arg != "--" && !strings.Contains(arg, "=")
			continue
		}
		if arg == "auth" && (i+1 == len(args) || args[i+1] != "status") {
			return errors.New("gh auth subcommands other than `gh auth status` are disabled behind the proxy")
		}
		if !mayBeValue {
			break
		}
		mayBeValue = false
	}
	return nil
}

func createGHRunDir() (string, error) {
	dir, err := os.MkdirTemp("", "term-llm-gh-*")
	if err != nil {
		return "", errors.New("could not create temporary GitHub proxy directory")
	}
	if len(filepath.Join(dir, "gh.sock")) > maxGHUnixSocketPathLen {
		_ = os.RemoveAll(dir)
		dir, err = os.MkdirTemp("/tmp", "tlgh-*")
		if err != nil {
			return "", errors.New("could not create short temporary GitHub proxy directory")
		}
	}
	if err := os.Chmod(dir, fileprivacy.DirMode); err != nil {
		_ = os.RemoveAll(dir)
		return "", errors.New("could not protect temporary GitHub proxy directory")
	}
	for _, sub := range []string{"config", "cache", "state", "data"} {
		if err := os.Mkdir(filepath.Join(dir, sub), fileprivacy.DirMode); err != nil {
			_ = os.RemoveAll(dir)
			return "", errors.New("could not prepare isolated GitHub proxy directories")
		}
	}
	return dir, nil
}

func writeGHConfig(configDir, sockPath string) error {
	quoted, err := json.Marshal(sockPath)
	if err != nil {
		return errors.New("could not encode temporary GitHub CLI configuration")
	}
	content := fmt.Sprintf("version: \"1\"\nhttp_unix_socket: %s\n", quoted)
	if err := os.WriteFile(filepath.Join(configDir, "config.yml"), []byte(content), fileprivacy.FileMode); err != nil {
		return errors.New("could not write temporary GitHub CLI configuration")
	}
	return nil
}

func closeGHServer(ctx context.Context, srv *http.Server, serveDone <-chan struct{}) {
	grace := 500 * time.Millisecond
	if ctx.Err() != nil {
		grace = 200 * time.Millisecond
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		_ = srv.Close()
	}
	<-serveDone
}

// Compare whole paths, not substrings: a sibling like gh-token-bin on PATH
// must not be mistaken for a reference to the gh-token file.
func ghTokenFileAlias(value, cleanFile, absFile string) bool {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "file://") {
		var err error
		value, _, err = pathutil.ParseLocalFileURL(value)
		if err != nil {
			return false
		}
	}
	path := filepath.Clean(value)
	return path == cleanFile || path == absFile
}

func buildGHEnv(base []string, runDir, token, tokenFile string) []string {
	cleanFile, absFile := "", ""
	if tokenFile != "" {
		cleanFile = filepath.Clean(tokenFile)
		if abs, err := filepath.Abs(tokenFile); err == nil {
			absFile = abs
		}
	}
	secret, _ := proxyprofile.SplitCallerToken(token)
	env := make([]string, 0, len(base)+11)
	for _, entry := range base {
		key, val, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(key)
		if ghStrippedEnv[upper] ||
			strings.HasPrefix(upper, "TERM_LLM_GH_PROXY_") ||
			strings.HasPrefix(upper, "TERM_LLM_COLAB_PROXY_") ||
			strings.HasPrefix(upper, "TERM_LLM_PROXY_") {
			continue
		}
		if secret != "" && strings.Contains(entry, secret) {
			continue
		}
		if tokenFile != "" && ghTokenFileAlias(val, cleanFile, absFile) {
			continue
		}
		env = append(env, entry)
	}
	return append(env,
		"GH_CONFIG_DIR="+filepath.Join(runDir, "config"),
		"XDG_CACHE_HOME="+filepath.Join(runDir, "cache"),
		"XDG_STATE_HOME="+filepath.Join(runDir, "state"),
		"XDG_DATA_HOME="+filepath.Join(runDir, "data"),
		"GH_HOST=github.com",
		"GH_TOKEN="+ghDummyToken,
		"GH_NO_UPDATE_NOTIFIER=1",
		"GH_NO_EXTENSION_UPDATE_NOTIFIER=1",
		"GH_TELEMETRY=false",
		"DO_NOT_TRACK=1",
		envGHProxyActive+"=1",
	)
}
