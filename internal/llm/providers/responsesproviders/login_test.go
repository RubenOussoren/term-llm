package responsesproviders

import (
	"bytes"
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"github.com/term-llm/term-llm/internal/credentials"
	"github.com/term-llm/term-llm/internal/oauth"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func isolateNoLoginEnv(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", root+"/config")
	t.Setenv("XDG_DATA_HOME", root+"/data")
	t.Setenv("XDG_CACHE_HOME", root+"/cache")
}

func captureFileOutput(t *testing.T, target **os.File, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	must.NoErr(t, err, "create pipe")
	orig := *target
	*target = w
	done := make(chan string, 1)
	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, r)
		done <- buf.String()
	}()
	defer func() {
		*target = orig
		_ = w.Close()
		_ = r.Close()
	}()
	fn()
	*target = orig
	must.NoErr(t, w.Close(), "close pipe writer")
	out := <-done
	must.NoErr(t, r.Close(), "close pipe reader")
	return out
}

func TestNoLoginReturnsErrSignInRequiredWithoutPromptOrOutput(t *testing.T) {
	t.Run("chatgpt missing credentials", func(t *testing.T) {
		isolateNoLoginEnv(t)
		var err error
		stderr := captureFileOutput(t, &os.Stderr, func() {
			_, err = NewChatGPTProviderWithOptions("", ChatGPTProviderOptions{NoLogin: true})
		})
		if !errors.Is(err, ErrSignInRequired) {
			t.Fatalf("err = %v, want ErrSignInRequired", err)
		}
		if stderr != "" {
			t.Fatalf("stderr = %q, want empty", stderr)
		}
	})

	t.Run("chatgpt rejected refresh token", func(t *testing.T) {
		isolateNoLoginEnv(t)
		must.NoErr(t, credentials.SaveChatGPTCredentials(&credentials.ChatGPTCredentials{
			AccessToken:  "expired",
			RefreshToken: "rejected",
			AccountID:    "acct_1",
			ExpiresAt:    time.Now().Add(-time.Hour).Unix(),
		}))
		oldRefresh := refreshChatGPTCreds
		t.Cleanup(func() { refreshChatGPTCreds = oldRefresh })
		refreshChatGPTCreds = func(*credentials.ChatGPTCredentials) error {
			return oauth.ErrChatGPTRefreshTokenInvalid
		}
		var err error
		stderr := captureFileOutput(t, &os.Stderr, func() {
			_, err = NewChatGPTProviderWithOptions("", ChatGPTProviderOptions{NoLogin: true})
		})
		if !errors.Is(err, ErrSignInRequired) {
			t.Fatalf("err = %v, want ErrSignInRequired", err)
		}
		if stderr != "" {
			t.Fatalf("stderr = %q, want empty (no re-authentication message)", stderr)
		}
	})

	t.Run("chatgpt transient refresh failure stays refresh error", func(t *testing.T) {
		isolateNoLoginEnv(t)
		must.NoErr(t, credentials.SaveChatGPTCredentials(&credentials.ChatGPTCredentials{
			AccessToken:  "expired",
			RefreshToken: "valid",
			AccountID:    "acct_1",
			ExpiresAt:    time.Now().Add(-time.Hour).Unix(),
		}))
		oldRefresh := refreshChatGPTCreds
		t.Cleanup(func() { refreshChatGPTCreds = oldRefresh })
		refreshErr := errors.New("upstream 503")
		refreshChatGPTCreds = func(*credentials.ChatGPTCredentials) error { return refreshErr }
		_, err := NewChatGPTProviderWithOptions("", ChatGPTProviderOptions{NoLogin: true})
		if errors.Is(err, ErrSignInRequired) || !errors.Is(err, refreshErr) {
			t.Fatalf("err = %v, want wrapped %v (not ErrSignInRequired)", err, refreshErr)
		}
	})

	t.Run("grok missing credentials", func(t *testing.T) {
		isolateNoLoginEnv(t)
		oldOutput := grokAuthOutput
		var out bytes.Buffer
		grokAuthOutput = &out
		t.Cleanup(func() { grokAuthOutput = oldOutput })
		_, err := NewGrokProviderWithOptions("", GrokProviderOptions{NoLogin: true})
		if !errors.Is(err, ErrSignInRequired) {
			t.Fatalf("err = %v, want ErrSignInRequired", err)
		}
		if out.Len() != 0 {
			t.Fatalf("output = %q, want empty", out.String())
		}
	})

	t.Run("grok rejected refresh token", func(t *testing.T) {
		isolateNoLoginEnv(t)
		must.NoErr(t, credentials.SaveGrokCredentials(&credentials.GrokCredentials{
			AccessToken:  "expired",
			RefreshToken: "rejected",
			AccountID:    "acct_1",
			ExpiresAt:    time.Now().Add(-time.Hour).Unix(),
		}))
		oldClient, oldInteractive, oldOutput := grokOAuthClient, grokInteractiveTerminal, grokAuthOutput
		t.Cleanup(func() {
			grokOAuthClient, grokInteractiveTerminal, grokAuthOutput = oldClient, oldInteractive, oldOutput
		})
		grokOAuthClient = &fakeGrokOAuthAPI{refreshErr: oauth.ErrGrokRefreshTokenInvalid}
		grokInteractiveTerminal = func() bool { return true }
		var out bytes.Buffer
		grokAuthOutput = &out

		_, err := NewGrokProviderWithOptions("", GrokProviderOptions{NoLogin: true})
		if !errors.Is(err, ErrSignInRequired) {
			t.Fatalf("err = %v, want ErrSignInRequired", err)
		}
		if out.Len() != 0 {
			t.Fatalf("output = %q, want empty", out.String())
		}
	})

	t.Run("copilot missing credentials", func(t *testing.T) {
		isolateNoLoginEnv(t)
		var err error
		stdout := captureFileOutput(t, &os.Stdout, func() {
			_, err = NewCopilotProviderWithBaseURL("", "", true)
		})
		if !errors.Is(err, ErrSignInRequired) {
			t.Fatalf("err = %v, want ErrSignInRequired", err)
		}
		if stdout != "" {
			t.Fatalf("stdout = %q, want empty", stdout)
		}
	})

	t.Run("copilot expired credentials", func(t *testing.T) {
		isolateNoLoginEnv(t)
		must.NoErr(t, credentials.SaveCopilotCredentials(&credentials.CopilotCredentials{
			AccessToken: "expired",
			ExpiresAt:   1,
		}))
		var err error
		stdout := captureFileOutput(t, &os.Stdout, func() {
			_, err = NewCopilotProviderWithBaseURL("", "", true)
		})
		if !errors.Is(err, ErrSignInRequired) {
			t.Fatalf("err = %v, want ErrSignInRequired", err)
		}
		if stdout != "" {
			t.Fatalf("stdout = %q, want empty (no re-authentication message)", stdout)
		}
	})
}
